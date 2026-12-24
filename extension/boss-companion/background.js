// Service Worker：统一负责与云端 Go 看板（/job/api/*）通信及受控低频投递循环，
// 所有请求从扩展后台发出，彻底避免 BOSS 页面 CSP 限制；绝不读取或传输 BOSS Cookie。

let runnerActive = false;
let runnerStatus = "空闲";

let searchActive = false;
let searchStatus = "空闲";
let searchTotalSynced = 0;

let chatSyncActive = false;
let chatSyncStatus = "空闲";
let chatLastSyncedAt = "";
const CHAT_POLL_ALARM = "af-auto-chat-sync";

// 定时自动巡检闹钟触发器（Chrome MV3 Alarms API，休眠也会按时唤醒）
chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm && alarm.name === CHAT_POLL_ALARM) {
    runAutoChatSync({ maxScrolls: 3, trigger: "定时自动巡检" });
  }
});

// 扩展启动时自动恢复用户开启的定时同步闹钟
chrome.storage.local.get(["autoChatPollMin"], (d) => {
  const mins = Number(d && d.autoChatPollMin) || 0;
  if (mins >= 5) {
    chrome.alarms.create(CHAT_POLL_ALARM, { periodInMinutes: mins });
  }
});

const BOSS_CITY_CODES = {
  "全国": "100010000", "北京": "101010100", "上海": "101020100", "广州": "101280100",
  "深圳": "101280600", "杭州": "101210100", "成都": "101270100", "南京": "101190100",
  "武汉": "101200100", "西安": "101110100", "苏州": "101190400", "重庆": "101040100",
  "天津": "101030100", "长沙": "101250100", "郑州": "101180100", "合肥": "101220100",
  "厦门": "101230200", "青岛": "101120200", "大连": "101070200"
};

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
    case "START_SEARCH_SYNC": {
      if (searchActive) {
        return { ok: true, active: searchActive, status: searchStatus, totalSynced: searchTotalSynced };
      }
      let cityName = String(msg.cityName || "").trim();
      let cityCode = String(msg.cityCode || "").trim();
      let keywords = Array.isArray(msg.keywords) ? msg.keywords.map((s) => String(s).trim()).filter(Boolean) : [];
      let maxPages = Math.min(5, Math.max(1, Number(msg.maxPages) || 2));

      // 如果从弹窗触发且未传参，则自动拉取云端看板保存的地区与关键词配置
      if (keywords.length === 0) {
        const pf = await callBackend("/job/api/profile");
        cityName = cityName || pf.search_city || "成都";
        maxPages = Math.min(5, Math.max(1, Number(pf.search_pages) || 2));
        keywords = String(pf.target_keywords || "")
          .replace(/，/g, ",")
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean);
      }
      if (!cityName) cityName = "成都";
      if (!cityCode) cityCode = BOSS_CITY_CODES[cityName] || "100010000";
      if (keywords.length === 0) throw new Error("未配置岗位关键词，请先在看板填入关键词");

      searchActive = true;
      searchTotalSynced = 0;
      searchStatus = `已启动搜索：${cityName} · ${keywords.join(" / ")}（每词最多 ${maxPages} 页）`;
      runSearchSyncLoop({ cityName, cityCode, keywords, maxPages });
      return { ok: true, active: searchActive, status: searchStatus, totalSynced: searchTotalSynced };
    }
    case "STOP_SEARCH_SYNC": {
      searchActive = false;
      searchStatus = `已手动停止搜索（累计同步 ${searchTotalSynced} 个岗位）`;
      return { ok: true, active: false, status: searchStatus, totalSynced: searchTotalSynced };
    }
    case "GET_SEARCH_STATUS": {
      return { ok: true, active: searchActive, status: searchStatus, totalSynced: searchTotalSynced };
    }
    case "START_AUTO_CHAT_SYNC": {
      if (chatSyncActive) {
        return { ok: true, active: true, status: chatSyncStatus, lastSyncedAt: chatLastSyncedAt };
      }
      const maxScrolls = Math.min(12, Math.max(2, Number(msg.maxScrolls) || 8));
      chatSyncStatus = "正在后台打开 BOSS 沟通与面试页并自动滚动采集...";
      runAutoChatSync({ maxScrolls, trigger: "一键全量同步" });
      return { ok: true, active: true, status: chatSyncStatus, lastSyncedAt: chatLastSyncedAt };
    }
    case "SET_AUTO_CHAT_POLL": {
      const mins = Number(msg.intervalMin) || 0;
      await chrome.storage.local.set({ autoChatPollMin: mins });
      await chrome.alarms.clear(CHAT_POLL_ALARM);
      if (mins >= 5) {
        chrome.alarms.create(CHAT_POLL_ALARM, { periodInMinutes: mins });
        chatSyncStatus = `已开启每 ${mins} 分钟自动同步沟通与约面进度`;
      } else {
        chatSyncStatus = "已关闭定时自动同步";
      }
      return { ok: true, intervalMin: mins, status: chatSyncStatus, lastSyncedAt: chatLastSyncedAt };
    }
    case "GET_AUTO_CHAT_STATUS": {
      const d = await chrome.storage.local.get(["autoChatPollMin"]);
      return {
        ok: true,
        active: chatSyncActive,
        status: chatSyncStatus,
        intervalMin: Number(d && d.autoChatPollMin) || 0,
        lastSyncedAt: chatLastSyncedAt
      };
    }
    default:
      return { ok: false, error: "unknown_message" };
  }
}

async function runAutoChatSync({ maxScrolls = 8, trigger = "自动同步" } = {}) {
  if (chatSyncActive) return;
  const { apiToken } = await getConfig();
  if (!apiToken) {
    chatSyncStatus = "未绑定云端 API Token，已跳过自动同步";
    return;
  }

  chatSyncActive = true;
  let totalSynced = 0;
  let totalAlerted = 0;
  try {
    // 1. 优先复用已有 BOSS 沟通标签页，否则后台静默打开一个（不打断当前工作）
    let chatTabId = null;
    let createdTemp = false;
    const chatTabs = await chrome.tabs.query({ url: "https://www.zhipin.com/web/geek/chat*" });
    if (chatTabs.length > 0) {
      chatTabId = chatTabs[0].id;
      chatSyncStatus = `${trigger}：正在刷新已有 BOSS 沟通页并平缓滚动采集...`;
      await chrome.tabs.reload(chatTabId);
    } else {
      chatSyncStatus = `${trigger}：正在后台打开 BOSS 沟通页...`;
      const t = await chrome.tabs.create({ url: "https://www.zhipin.com/web/geek/chat", active: false });
      chatTabId = t.id;
      createdTemp = true;
    }

    await waitTabComplete(chatTabId, 20000);
    await sleep(4000);

    let resChat = null;
    try {
      resChat = await chrome.tabs.sendMessage(chatTabId, { type: "AUTO_SCROLL_AND_COLLECT_CHATS", maxScrolls });
    } catch (_) {
      await sleep(2500);
      resChat = await chrome.tabs.sendMessage(chatTabId, { type: "AUTO_SCROLL_AND_COLLECT_CHATS", maxScrolls });
    }

    if (!resChat || !resChat.ok) {
      if (resChat && resChat.risk) {
        chatSyncStatus = `⚠ ${trigger}暂停（安全验证）：${resChat.risk}`;
        await chrome.tabs.update(chatTabId, { active: true }).catch(() => {});
        await chrome.alarms.clear(CHAT_POLL_ALARM).catch(() => {});
        await callBackend("/job/api/circuit/trip", "POST", { reason: resChat.risk }).catch(() => {});
        return;
      }
      throw new Error("沟通页未采集到数据，请确认 BOSS 已登录");
    }

    if (Array.isArray(resChat.chats) && resChat.chats.length > 0) {
      const up = await callBackend("/job/api/sync/chats", "POST", { chats: resChat.chats });
      totalSynced += Number(up.synced || 0);
      totalAlerted += Number(up.alerted || 0);
    }

    // 2. 顺手静默拉取一次「面试页」确保全部约面记录同步到位
    chatSyncStatus = `${trigger}：已同步 ${totalSynced} 条沟通，正在核对约面列表...`;
    let intTabId = createdTemp ? chatTabId : null;
    if (!intTabId) {
      const t2 = await chrome.tabs.create({ url: "https://www.zhipin.com/web/geek/interview", active: false });
      intTabId = t2.id;
      createdTemp = true;
    } else {
      await chrome.tabs.update(intTabId, { url: "https://www.zhipin.com/web/geek/interview" });
    }
    await waitTabComplete(intTabId, 16000);
    await sleep(3000);
    try {
      const resInt = await chrome.tabs.sendMessage(intTabId, { type: "COLLECT_CHATS" });
      if (resInt && resInt.ok && Array.isArray(resInt.chats) && resInt.chats.length > 0) {
        const up2 = await callBackend("/job/api/sync/chats", "POST", { chats: resInt.chats });
        totalSynced += Number(up2.synced || 0);
        totalAlerted += Number(up2.alerted || 0);
      }
    } catch (_) {}

    if (createdTemp && intTabId) {
      await chrome.tabs.remove(intTabId).catch(() => {});
    }

    const now = new Date();
    const p = (n) => String(n).padStart(2, "0");
    chatLastSyncedAt = `${p(now.getHours())}:${p(now.getMinutes())}:${p(now.getSeconds())}`;
    chatSyncStatus = `✓ ${trigger}完成 (${chatLastSyncedAt})：共同步 ${totalSynced} 条沟通/交换/约面，需人工关注 ${totalAlerted} 条`;
  } catch (err) {
    chatSyncStatus = `✕ ${trigger}失败：${err.message || String(err)}`;
  } finally {
    chatSyncActive = false;
  }
}

async function runSearchSyncLoop({ cityName, cityCode, keywords, maxPages }) {
  let tabId = null;
  try {
    // 优先复用已打开的 BOSS 职位标签页，否则在后台安静新开一个（不抢用户当前焦点）
    const existing = await chrome.tabs.query({ url: "https://www.zhipin.com/web/geek/job*" });
    if (existing.length > 0) {
      tabId = existing[0].id;
    } else {
      const created = await chrome.tabs.create({ url: "https://www.zhipin.com/web/geek/job", active: false });
      tabId = created.id;
    }

    for (let kIdx = 0; kIdx < keywords.length && searchActive; kIdx++) {
      const kw = keywords[kIdx];
      for (let page = 1; page <= maxPages && searchActive; page++) {
        searchStatus = `正在搜索 ${cityName} ·「${kw}」(${kIdx + 1}/${keywords.length}) 第 ${page}/${maxPages} 页 · 累计同步 ${searchTotalSynced} 岗`;
        const targetUrl = `https://www.zhipin.com/web/geek/job?query=${encodeURIComponent(kw)}&city=${encodeURIComponent(cityCode)}&page=${page}`;
        await chrome.tabs.update(tabId, { url: targetUrl });
        await waitTabComplete(tabId, 20000);
        // 等待 BOSS SPA 异步拉取职位列表并渲染完成
        await sleep(4500);
        if (!searchActive) break;

        let collected = null;
        try {
          collected = await chrome.tabs.sendMessage(tabId, { type: "COLLECT_JOBS" });
        } catch (err) {
          // 页面可能仍在加载，稍等一次重试
          await sleep(2500);
          collected = await chrome.tabs.sendMessage(tabId, { type: "COLLECT_JOBS" });
        }

        if (!collected || !collected.ok) {
          if (collected && collected.risk) {
            searchStatus = `⚠ 搜索暂停（触发安全验证）：${collected.risk}，请切换到 BOSS 标签页手动完成验证`;
            await chrome.tabs.update(tabId, { active: true }).catch(() => {});
            await callBackend("/job/api/circuit/trip", "POST", { reason: collected.risk }).catch(() => {});
            searchActive = false;
            return;
          }
          break;
        }

        const jobs = collected.jobs || [];
        if (jobs.length === 0) {
          // 该关键词本页已无更多结果，跳到下一个关键词
          break;
        }

        const res = await callBackend("/job/api/sync/jobs", "POST", { jobs });
        searchTotalSynced += Number(res.received || jobs.length);
        searchStatus = `✓ ${cityName} ·「${kw}」第 ${page} 页同步完成（新增 ${res.inserted} / 更新 ${res.updated}）· 累计 ${searchTotalSynced} 岗`;

        // 礼貌随机间隔 3~6 秒，避免高频翻页风控
        const waitSec = 3 + Math.floor(Math.random() * 4);
        for (let s = 0; s < waitSec && searchActive; s++) {
          await sleep(1000);
        }
      }
    }

    if (searchActive) {
      searchStatus = `✓ 全部搜索同步完成（${cityName} · ${keywords.join("/")}，累计同步 ${searchTotalSynced} 岗）`;
    }
  } catch (err) {
    searchStatus = `搜索中断：${err.message || String(err)}`;
  } finally {
    searchActive = false;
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
