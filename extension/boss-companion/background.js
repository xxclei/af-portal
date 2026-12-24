// Service Worker：统一负责与云端 Go 看板（/job/api/*）通信及受控低频投递循环，
// 所有请求从扩展后台发出，彻底避免 BOSS 页面 CSP 限制；绝不读取或传输 BOSS Cookie。

let runnerActive = false;
let runnerStatus = "空闲";

let searchActive = false;
let searchStatus = "空闲";
let searchTotalSynced = 0;
let searchMaxJobsCap = 500;
const searchWorkerTabs = new Set();
const searchWorkerProgress = new Map();

let chatSyncActive = false;
let chatSyncStatus = "空闲";
let chatLastSyncedAt = "";
const CHAT_POLL_ALARM = "af-auto-chat-sync";

let followupActive = false;
let followupStatus = "空闲";

// 定时自动巡检闹钟触发器（Chrome MV3 Alarms API，休眠也会按时唤醒；安全判空避免旧权限报错）
if (chrome.alarms && chrome.alarms.onAlarm) {
  chrome.alarms.onAlarm.addListener((alarm) => {
    if (alarm && alarm.name === CHAT_POLL_ALARM) {
      if (followupActive) return; // 正在执行追问发消息时跳过本轮定时同步，避免刷新沟通页打断发送
      runAutoChatSync({ maxScrolls: 3, trigger: "定时自动巡检" });
    }
  });
  chrome.storage.local.get(["autoChatPollMin"], (d) => {
    const mins = Number(d && d.autoChatPollMin) || 0;
    if (mins >= 1) {
      chrome.alarms.create(CHAT_POLL_ALARM, { periodInMinutes: mins });
    }
  });
}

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
      const d = await chrome.storage.local.get(["autoChatPollMin"]);
      return {
        ok: true,
        serverUrl,
        hasToken: Boolean(apiToken),
        hasIntervalMin: d && d.autoChatPollMin !== undefined,
        intervalMin: Number(d && d.autoChatPollMin) || 0
      };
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
      let jobType = String(msg.jobType || "").trim();
      let keywords = Array.isArray(msg.keywords) ? msg.keywords.map((s) => String(s).trim()).filter(Boolean) : [];
      let maxJobs = Math.min(500, Math.max(10, Number(msg.maxJobs) || 0));

      if (keywords.length === 0 || maxJobs === 0 || !jobType) {
        const pf = await callBackend("/job/api/profile");
        cityName = cityName || pf.search_city || "成都";
        jobType = jobType || pf.search_job_type || "all";
        if (maxJobs === 0) maxJobs = Math.min(500, Math.max(10, Number(pf.search_limit) || 60));
        if (keywords.length === 0) {
          keywords = String(pf.target_keywords || "")
            .replace(/，/g, ",")
            .split(",")
            .map((s) => s.trim())
            .filter(Boolean);
        }
      }
      if (!cityName) cityName = "成都";
      if (!cityCode) cityCode = BOSS_CITY_CODES[cityName] || "100010000";
      if (!jobType) jobType = "all";
      if (keywords.length === 0) throw new Error("未配置岗位关键词，请先在看板填入关键词");

      const typeLabel = jobType === "fulltime" ? "正职" : (jobType === "intern" ? "实习" : "不限");
      const conc = Math.min(2, keywords.length);
      searchActive = true;
      searchTotalSynced = 0;
      searchMaxJobsCap = maxJobs;
      searchWorkerProgress.clear();
      searchStatus = `已启动并行滚屏搜岗（并发 ${conc} 网页）：${cityName} · ${typeLabel} · ${keywords.join(" / ")}（目标上限 ${maxJobs} 岗）`;
      runSearchSyncLoop({ cityName, cityCode, jobType, keywords, maxJobs });
      return { ok: true, active: searchActive, status: searchStatus, totalSynced: searchTotalSynced };
    }
    case "SEARCH_BATCH_UPLOAD": {
      const jobs = Array.isArray(msg.jobs) ? msg.jobs : [];
      if (jobs.length === 0) return { ok: true, stop: !searchActive || searchTotalSynced >= searchMaxJobsCap };
      const res = await callBackend("/job/api/sync/jobs", "POST", { jobs });
      searchTotalSynced += Number(res.received || jobs.length);
      if (msg.keyword) {
        searchWorkerProgress.set(msg.keyword, `${msg.keyword}(${msg.collectedCount || 0}岗)`);
      }
      const progList = Array.from(searchWorkerProgress.values()).join(" | ");
      searchStatus = `并行搜岗中（${msg.cityName || ""}）：${progList} · 累计入库 ${searchTotalSynced}/${searchMaxJobsCap} 岗`;
      return { ok: true, server: res, stop: !searchActive || searchTotalSynced >= searchMaxJobsCap };
    }
    case "STOP_SEARCH_SYNC": {
      searchActive = false;
      const tabIds = new Set(searchWorkerTabs);
      const tabs = await chrome.tabs.query({ url: "https://www.zhipin.com/web/geek/job*" });
      for (const t of tabs) tabIds.add(t.id);
      for (const id of tabIds) {
        chrome.tabs.sendMessage(id, { type: "STOP_SCROLL_JOBS" }).catch(() => {});
      }
      searchStatus = `已手动停止搜索（累计同步 ${searchTotalSynced} 个岗位）`;
      return { ok: true, active: false, status: searchStatus, totalSynced: searchTotalSynced };
    }
    case "GET_SEARCH_STATUS": {
      return { ok: true, active: searchActive, status: searchStatus, totalSynced: searchTotalSynced };
    }
    case "START_AUTO_CHAT_SYNC": {
      const d = await chrome.storage.local.get(["autoChatPollMin"]);
      const curMin = Number(d && d.autoChatPollMin) || 0;
      const hasMin = Boolean(d && d.autoChatPollMin !== undefined);
      if (chatSyncActive) {
        return { ok: true, active: true, status: chatSyncStatus, intervalMin: curMin, hasIntervalMin: hasMin, lastSyncedAt: chatLastSyncedAt };
      }
      const maxScrolls = Math.min(12, Math.max(2, Number(msg.maxScrolls) || 8));
      chatSyncStatus = "正在后台打开 BOSS 沟通与面试页并自动滚动采集...";
      runAutoChatSync({ maxScrolls, trigger: "一键全量同步" });
      return { ok: true, active: true, status: chatSyncStatus, intervalMin: curMin, hasIntervalMin: hasMin, lastSyncedAt: chatLastSyncedAt };
    }
    case "SET_AUTO_CHAT_POLL": {
      const mins = Number(msg.intervalMin) || 0;
      await chrome.storage.local.set({ autoChatPollMin: mins });
      if (chrome.alarms) {
        await chrome.alarms.clear(CHAT_POLL_ALARM);
        if (mins >= 1) {
          chrome.alarms.create(CHAT_POLL_ALARM, { periodInMinutes: mins });
        }
      }
      if (mins >= 1) {
        chatSyncStatus = `已开启每 ${mins} 分钟自动同步沟通与约面进度`;
      } else {
        chatSyncStatus = "已关闭定时自动同步";
      }
      return { ok: true, intervalMin: mins, hasIntervalMin: true, status: chatSyncStatus, lastSyncedAt: chatLastSyncedAt };
    }
    case "GET_AUTO_CHAT_STATUS": {
      const d = await chrome.storage.local.get(["autoChatPollMin"]);
      return {
        ok: true,
        active: chatSyncActive,
        status: chatSyncStatus,
        hasIntervalMin: Boolean(d && d.autoChatPollMin !== undefined),
        intervalMin: Number(d && d.autoChatPollMin) || 0,
        lastSyncedAt: chatLastSyncedAt
      };
    }
    case "START_FOLLOWUP_READ": {
      if (followupActive) {
        return { ok: true, active: true, status: followupStatus };
      }
      const targets = Array.isArray(msg.targets) ? msg.targets : [];
      const message = String(msg.message || "").trim();
      if (!message) throw new Error("请先填写追问消息内容");
      if (targets.length === 0) throw new Error("没有已读未回的目标联系人");
      followupActive = true;
      followupStatus = `正在打开 BOSS 沟通页，准备向 ${targets.length} 位已读未回 HR 发送消息...`;
      runFollowupReadLoop({ targets, message });
      return { ok: true, active: true, status: followupStatus };
    }
    case "STOP_FOLLOWUP_READ": {
      followupActive = false;
      followupStatus = "已手动停止追问发送";
      return { ok: true, active: false, status: followupStatus };
    }
    case "GET_FOLLOWUP_STATUS": {
      return { ok: true, active: followupActive, status: followupStatus };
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

    await waitTabComplete(chatTabId, 16000);
    await sleep(1800);

    // 并行在后台拉取「面试页」，节省串行等待时间
    const interviewPromise = (async () => {
      let intTabId = null;
      try {
        const t2 = await chrome.tabs.create({ url: "https://www.zhipin.com/web/geek/interview", active: false });
        intTabId = t2.id;
        await waitTabComplete(intTabId, 14000);
        await sleep(1600);
        const resInt = await chrome.tabs.sendMessage(intTabId, { type: "COLLECT_CHATS" }).catch(() => null);
        if (resInt && resInt.ok && Array.isArray(resInt.chats) && resInt.chats.length > 0) {
          const up2 = await callBackend("/job/api/sync/chats", "POST", { chats: resInt.chats });
          return { synced: Number(up2.synced || 0), alerted: Number(up2.alerted || 0) };
        }
      } catch (_) {
      } finally {
        if (intTabId) await chrome.tabs.remove(intTabId).catch(() => {});
      }
      return { synced: 0, alerted: 0 };
    })();

    let resChat = null;
    try {
      resChat = await chrome.tabs.sendMessage(chatTabId, { type: "AUTO_SCROLL_AND_COLLECT_CHATS", maxScrolls });
    } catch (_) {
      await sleep(1500);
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

    const intRes = await interviewPromise;
    totalSynced += intRes.synced;
    totalAlerted += intRes.alerted;

    if (createdTemp && chatTabId) {
      await chrome.tabs.remove(chatTabId).catch(() => {});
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

async function ensureChatTabAlive(tabId) {
  let alive = false;
  try {
    const pong = await chrome.tabs.sendMessage(tabId, { type: "PING_CONTENT" });
    alive = Boolean(pong && pong.ok);
  } catch (_) {}
  if (!alive) {
    await chrome.tabs.reload(tabId);
    await waitTabComplete(tabId, 16000);
    await sleep(1800);
  }
}

async function runFollowupReadLoop({ targets, message }) {
  let sent = 0;
  let skipped = 0;
  let lastSkipReason = "";
  let hitRisk = false;
  const createdTempTabs = [];
  const concurrency = Math.min(2, targets.length);
  const activeLabels = new Map();

  const updateStatusText = () => {
    const running = Array.from(activeLabels.values()).join(" | ");
    const reasonHint = lastSkipReason ? ` · 最近跳过：${lastSkipReason}` : "";
    followupStatus = `并行追问中（${concurrency} 并发 · 已发 ${sent}/${targets.length}，跳过 ${skipped}${reasonHint}）${running ? "：" + running : ""}`;
  };

  try {
    const existing = await chrome.tabs.query({ url: "https://www.zhipin.com/web/geek/chat*" });
    const workerTabIds = [];
    for (let w = 0; w < concurrency; w++) {
      if (w < existing.length) {
        const tid = existing[w].id;
        workerTabIds.push(tid);
        if (w === 0) await chrome.tabs.update(tid, { active: true }).catch(() => {});
      } else {
        const t = await chrome.tabs.create({ url: "https://www.zhipin.com/web/geek/chat", active: w === 0 });
        workerTabIds.push(t.id);
        if (w > 0) createdTempTabs.push(t.id);
      }
    }

    followupStatus = `正在准备 ${concurrency} 个 BOSS 沟通页并发发送（共 ${targets.length} 位已读未回）...`;
    await Promise.all(
      workerTabIds.map(async (tid, idx) => {
        if (idx >= existing.length) {
          await waitTabComplete(tid, 16000);
          await sleep(1800);
        } else {
          await ensureChatTabAlive(tid);
        }
      })
    );

    let nextIdx = 0;
    const runWorker = async (workerIdx) => {
      const tabId = workerTabIds[workerIdx];
      while (followupActive) {
        const myIdx = nextIdx++;
        if (myIdx >= targets.length) break;
        const target = targets[myIdx];
        const label = `${target.company || "未知"}·${target.hrName || "HR"}`;
        activeLabels.set(workerIdx, label);
        updateStatusText();

        let res = null;
        try {
          res = await chrome.tabs.sendMessage(tabId, {
            type: "SEND_CHAT_FOLLOWUP",
            company: target.company || "",
            hrName: target.hrName || "",
            message
          });
        } catch (_) {
          await sleep(1500);
          res = await chrome.tabs.sendMessage(tabId, {
            type: "SEND_CHAT_FOLLOWUP",
            company: target.company || "",
            hrName: target.hrName || "",
            message
          }).catch(() => null);
        }

        if (res && res.risk) {
          hitRisk = true;
          followupActive = false;
          followupStatus = `⚠ 触发安全验证已熔断（已发 ${sent}/${targets.length}）：${res.risk}，请手动处理验证`;
          await chrome.tabs.update(tabId, { active: true }).catch(() => {});
          await callBackend("/job/api/circuit/trip", "POST", { reason: res.risk }).catch(() => {});
          return;
        }

        if (res && res.ok) {
          sent++;
          if (target.id) {
            await callBackend(`/job/api/chats/${target.id}/followup-sent`, "POST", { message }).catch(() => {});
          }
        } else {
          skipped++;
          lastSkipReason = (res && res.reason) || "页面脚本未响应";
        }
        activeLabels.delete(workerIdx);
        updateStatusText();

        if (nextIdx < targets.length && followupActive) {
          const waitMs = 1200 + Math.floor(Math.random() * 1000);
          await sleep(waitMs);
        }
      }
    };

    await Promise.all(Array.from({ length: concurrency }, (_, i) => runWorker(i)));

    if (!hitRisk && followupActive) {
      const reasonHint = skipped > 0 && lastSkipReason ? `（跳过原因：${lastSkipReason}）` : "";
      followupStatus = `✓ 已读未回并行追问完成：成功发送 ${sent} 位，跳过 ${skipped} 位${reasonHint}（共 ${targets.length} 位）`;
    }
  } catch (err) {
    followupStatus = `✕ 追问中断：${err.message || String(err)}`;
  } finally {
    followupActive = false;
    if (!hitRisk) {
      for (const tid of createdTempTabs) {
        await chrome.tabs.remove(tid).catch(() => {});
      }
    }
  }
}

function buildBossSearchURL(kw, cityCode, jobType) {
  let url = `https://www.zhipin.com/web/geek/job?query=${encodeURIComponent(kw)}&city=${encodeURIComponent(cityCode)}`;
  if (jobType === "intern") {
    // BOSS 直聘网页版“求职类型：实习”对应 jobType=1902
    url += "&jobType=1902";
  } else if (jobType === "fulltime") {
    // BOSS 直聘网页版“求职类型：全职（正职）”对应 jobType=1901
    url += "&jobType=1901";
  }
  return url;
}

async function runSearchSyncLoop({ cityName, cityCode, jobType, keywords, maxJobs }) {
  const createdTempTabs = [];
  let hitRisk = false;
  try {
    const typeLabel = jobType === "fulltime" ? "正职" : (jobType === "intern" ? "实习" : "不限");
    // 最多同时开 2 个 BOSS 搜索网页并行采集
    const concurrency = Math.min(2, keywords.length);
    const existing = await chrome.tabs.query({ url: "https://www.zhipin.com/web/geek/job*" });

    const workerTabIds = [];
    for (let w = 0; w < concurrency; w++) {
      if (w < existing.length) {
        const tid = existing[w].id;
        workerTabIds.push(tid);
        searchWorkerTabs.add(tid);
        if (w === 0) await chrome.tabs.update(tid, { active: true }).catch(() => {});
      } else {
        const created = await chrome.tabs.create({ url: "https://www.zhipin.com/web/geek/job", active: w === 0 });
        workerTabIds.push(created.id);
        searchWorkerTabs.add(created.id);
        if (w > 0) createdTempTabs.push(created.id);
      }
    }

    let nextKwIdx = 0;
    const runWorker = async (workerIdx) => {
      const tabId = workerTabIds[workerIdx];
      while (searchActive && searchTotalSynced < maxJobs) {
        const myIdx = nextKwIdx++;
        if (myIdx >= keywords.length) break;
        const kw = keywords[myIdx];
        const remaining = Math.max(10, maxJobs - searchTotalSynced);

        searchWorkerProgress.set(kw, `${kw}(加载中)`);
        const progList = Array.from(searchWorkerProgress.values()).join(" | ");
        searchStatus = `并行搜岗中（${cityName} · ${typeLabel} · ${concurrency} 网页）：${progList} · 累计入库 ${searchTotalSynced}/${maxJobs} 岗`;

        const targetUrl = buildBossSearchURL(kw, cityCode, jobType);
        await chrome.tabs.update(tabId, { url: targetUrl });
        await waitTabComplete(tabId, 20000);
        await sleep(3200);
        if (!searchActive || searchTotalSynced >= maxJobs) break;

        let res = null;
        try {
          res = await chrome.tabs.sendMessage(tabId, {
            type: "AUTO_SCROLL_COLLECT_JOBS",
            maxJobs: remaining,
            keyword: kw,
            cityName
          });
        } catch (_) {
          await sleep(2000);
          res = await chrome.tabs.sendMessage(tabId, {
            type: "AUTO_SCROLL_COLLECT_JOBS",
            maxJobs: remaining,
            keyword: kw,
            cityName
          }).catch(() => null);
        }

        if (!res || !res.ok) {
          if (res && res.risk) {
            hitRisk = true;
            searchActive = false;
            searchStatus = `⚠ 搜索暂停（触发安全验证）：${res.risk}，请切换到 BOSS 标签页手动完成验证`;
            for (const tid of searchWorkerTabs) {
              if (tid !== tabId) chrome.tabs.sendMessage(tid, { type: "STOP_SCROLL_JOBS" }).catch(() => {});
            }
            await chrome.tabs.update(tabId, { active: true }).catch(() => {});
            await callBackend("/job/api/circuit/trip", "POST", { reason: res.risk }).catch(() => {});
            return;
          }
        } else {
          searchWorkerProgress.set(kw, `${kw}(✓${res.collected || 0}岗)`);
        }

        if (nextKwIdx < keywords.length && searchActive && searchTotalSynced < maxJobs) {
          await sleep(1500 + Math.floor(Math.random() * 1000));
        }
      }
    };

    await Promise.all(Array.from({ length: concurrency }, (_, i) => runWorker(i)));

    if (!hitRisk && searchActive) {
      searchStatus = `✓ 并行滚屏搜索完成（${cityName} · ${typeLabel} · ${keywords.join(" / ")}，累计同步 ${searchTotalSynced} 岗，上限 ${maxJobs}）`;
    }
  } catch (err) {
    searchStatus = `搜索中断：${err.message || String(err)}`;
  } finally {
    searchActive = false;
    searchWorkerTabs.clear();
    if (!hitRisk) {
      for (const tid of createdTempTabs) {
        await chrome.tabs.remove(tid).catch(() => {});
      }
    }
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
