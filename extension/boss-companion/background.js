// Service Worker：统一负责与云端 Go 看板（/job/api/*）通信及受控低频投递循环，
// 所有请求从扩展后台发出，彻底避免 BOSS 页面 CSP 限制；绝不读取或传输 BOSS Cookie。

let runnerActive = false;
let runnerStatus = "空闲";

async function getConfig() {
  const data = await chrome.storage.local.get(["serverUrl", "apiToken"]);
  return {
    serverUrl: String(data.serverUrl || "http://47.108.56.177").replace(/\/+$/, ""),
    apiToken: String(data.apiToken || "").trim()
  };
}

async function callBackend(path, method = "GET", body = null) {
  const { serverUrl, apiToken } = await getConfig();
  const headers = { "Content-Type": "application/json" };
  if (apiToken) headers["X-API-Token"] = apiToken;
  const resp = await fetch(`${serverUrl}${path}`, {
    method,
    headers,
    body: body ? JSON.stringify(body) : undefined
  });
  const json = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    throw new Error(json.error || `HTTP ${resp.status}`);
  }
  return json;
}

async function getActiveBossTab() {
  const tabs = await chrome.tabs.query({ active: true, currentWindow: true });
  const tab = tabs[0];
  if (!tab || !tab.url || !tab.url.startsWith("https://www.zhipin.com/")) {
    throw new Error("请先切换到已打开的 BOSS 直聘网页标签页");
  }
  return tab;
}

chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  handleMessage(msg)
    .then((res) => sendResponse(res))
    .catch((err) => sendResponse({ ok: false, error: err.message || String(err) }));
  return true;
});

async function handleMessage(msg) {
  switch (msg.type) {
    case "GET_BINDING_STATUS": {
      const { serverUrl, apiToken } = await getConfig();
      return { ok: true, serverUrl, hasToken: Boolean(apiToken) };
    }
    case "SAVE_BINDING": {
      const serverUrl = String(msg.serverUrl || "").trim().replace(/\/+$/, "");
      const apiToken = String(msg.apiToken || "").trim();
      if (!serverUrl) throw new Error("missing_server_url");
      await chrome.storage.local.set({ serverUrl, apiToken });
      const stats = await callBackend("/job/api/stats");
      return { ok: true, serverUrl, stats };
    }
    case "TEST_CONNECTION": {
      const stats = await callBackend("/job/api/stats");
      return { ok: true, stats, runnerActive, runnerStatus };
    }
    case "SYNC_JOBS_NOW": {
      const tab = await getActiveBossTab();
      const collected = await chrome.tabs.sendMessage(tab.id, { type: "COLLECT_JOBS" });
      if (!collected || !collected.ok) {
        if (collected && collected.risk) {
          await callBackend("/job/api/circuit/trip", "POST", { reason: collected.risk }).catch(() => {});
        }
        throw new Error((collected && collected.risk) || "未采集到岗位数据，请刷新 BOSS 列表页后重试");
      }
      const res = await callBackend("/job/api/sync/jobs", "POST", { jobs: collected.jobs || [] });
      return { ok: true, collected: (collected.jobs || []).length, server: res };
    }
    case "SYNC_CHATS_NOW": {
      const tab = await getActiveBossTab();
      const collected = await chrome.tabs.sendMessage(tab.id, { type: "COLLECT_CHATS" });
      if (!collected || !collected.ok) {
        if (collected && collected.risk) {
          await callBackend("/job/api/circuit/trip", "POST", { reason: collected.risk }).catch(() => {});
        }
        throw new Error((collected && collected.risk) || "未采集到沟通/约面数据，请切换到 BOSS 沟通或面试页后重试");
      }
      const res = await callBackend("/job/api/sync/chats", "POST", { chats: collected.chats || [] });
      return { ok: true, collected: (collected.chats || []).length, server: res };
    }
    case "AUTO_SYNC_JOBS": {
      const { apiToken } = await getConfig();
      if (!apiToken || !Array.isArray(msg.jobs) || msg.jobs.length === 0) return { ok: true, skipped: true };
      const res = await callBackend("/job/api/sync/jobs", "POST", { jobs: msg.jobs });
      return { ok: true, server: res };
    }
    case "AUTO_SYNC_CHATS": {
      const { apiToken } = await getConfig();
      if (!apiToken || !Array.isArray(msg.chats) || msg.chats.length === 0) return { ok: true, skipped: true };
      const res = await callBackend("/job/api/sync/chats", "POST", { chats: msg.chats });
      return { ok: true, server: res };
    }
    case "START_RUNNER": {
      if (runnerActive) return { ok: true, runnerActive, runnerStatus };
      const tab = await getActiveBossTab();
      runnerActive = true;
      runnerStatus = "运行中：准备领取云端已审批任务...";
      runQueueLoop(tab.id);
      return { ok: true, runnerActive, runnerStatus };
    }
    case "STOP_RUNNER": {
      runnerActive = false;
      runnerStatus = "已手动停止";
      return { ok: true, runnerActive, runnerStatus };
    }
    case "GET_RUNNER_STATUS": {
      return { ok: true, runnerActive, runnerStatus };
    }
    default:
      return { ok: false, error: "unknown_message" };
  }
}

async function runQueueLoop(tabId) {
  try {
    while (runnerActive) {
      const claim = await callBackend("/job/api/tasks/claim", "POST");
      if (claim.blocked) {
        runnerStatus = `已暂停：${claim.blocked} (${claim.reason || "达到每日配额或风控熔断"})`;
        runnerActive = false;
        break;
      }
      if (!claim.task) {
        runnerStatus = "队列已清空，自动停止";
        runnerActive = false;
        break;
      }

      const task = claim.task;
      runnerStatus = `正在处理：${task.company} · ${task.job_title}`;
      if (!task.job_url) {
        await callBackend(`/job/api/tasks/${task.id}/report`, "POST", {
          status: "failed",
          note: "缺少岗位 URL"
        });
        continue;
      }

      await chrome.tabs.update(tabId, { url: task.job_url });
      await waitTabComplete(tabId, 18000);
      await sleep(2500);

      const execRes = await chrome.tabs.sendMessage(tabId, { type: "EXECUTE_APPLY", task });
      const status = (execRes && execRes.status) || "failed";
      const note = (execRes && execRes.note) || "未知结果";
      await callBackend(`/job/api/tasks/${task.id}/report`, "POST", { status, note });

      if (status === "risk_paused") {
        runnerStatus = `⚠ 触发风控熔断：${note}`;
        runnerActive = false;
        break;
      }

      const minSec = Math.max(5, Number(claim.min_delay_sec) || 15);
      const maxSec = Math.max(minSec, Number(claim.max_delay_sec) || 35);
      const waitSec = Math.floor(minSec + Math.random() * (maxSec - minSec + 1));
      runnerStatus = `完成「${task.job_title}」(${status})，安全等待 ${waitSec}s 后继续...`;
      for (let i = 0; i < waitSec && runnerActive; i++) {
        await sleep(1000);
      }
    }
  } catch (err) {
    runnerStatus = "执行中断：" + (err.message || String(err));
    runnerActive = false;
  }
}

function waitTabComplete(tabId, timeoutMs) {
  return new Promise((resolve) => {
    let done = false;
    const timer = setTimeout(() => {
      if (!done) {
        done = true;
        chrome.tabs.onUpdated.removeListener(onUpd);
        resolve();
      }
    }, timeoutMs);
    function onUpd(id, info) {
      if (id === tabId && info.status === "complete" && !done) {
        done = true;
        clearTimeout(timer);
        chrome.tabs.onUpdated.removeListener(onUpd);
        resolve();
      }
    }
    chrome.tabs.onUpdated.addListener(onUpd);
  });
}

function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}
