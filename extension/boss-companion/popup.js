const logEl = document.getElementById("log");
const serverEl = document.getElementById("serverUrl");
const tokenEl = document.getElementById("apiToken");

function setLog(text) {
  logEl.textContent = text;
}

function renderStats(st) {
  if (!st) return;
  document.getElementById("s-comm").textContent = st.communicated_count ?? 0;
  document.getElementById("s-read").textContent = st.read_count ?? 0;
  document.getElementById("s-exch").textContent = st.exchanged_count ?? 0;
  document.getElementById("s-intv").textContent = st.interview_count ?? 0;
}

async function init() {
  const cfg = await chrome.storage.local.get(["serverUrl", "apiToken"]);
  serverEl.value = cfg.serverUrl || "http://47.108.56.177";
  tokenEl.value = cfg.apiToken || "";
  const res = await chrome.runtime.sendMessage({ type: "TEST_CONNECTION" });
  if (res && res.ok) {
    renderStats(res.stats);
    const c = res.stats.circuit && res.stats.circuit.open ? " | ⚠ 熔断暂停中" : "";
    setLog(`已连接 (${res.stats.storage_backend}) · 今日配额 ${res.stats.applied_today}/${res.stats.daily_limit} · 待投 ${res.stats.queued_tasks}${c}\n状态：${res.runnerStatus}`);
  } else {
    setLog("未连接云端看板：" + ((res && res.error) || "请填入看板地址与 API Token"));
  }
}

document.getElementById("btnSave").addEventListener("click", async () => {
  await chrome.storage.local.set({
    serverUrl: serverEl.value.trim().replace(/\/+$/, ""),
    apiToken: tokenEl.value.trim()
  });
  setLog("配置已保存，正在测试连接...");
  await init();
});

document.getElementById("btnOpen").addEventListener("click", () => {
  const base = (serverEl.value.trim() || "http://47.108.56.177").replace(/\/+$/, "");
  chrome.tabs.create({ url: `${base}/job` });
});

document.getElementById("btnSyncJobs").addEventListener("click", async () => {
  setLog("正在采集当前 BOSS 页面的岗位与 JD...");
  const res = await chrome.runtime.sendMessage({ type: "SYNC_JOBS_NOW" });
  if (res && res.ok) {
    setLog(`✓ 同步完成：采集 ${res.collected} 条，新增 ${res.server.inserted} 条，更新 ${res.server.updated} 条`);
    init();
  } else {
    setLog("✕ 同步失败：" + ((res && res.error) || "未知错误"));
  }
});

document.getElementById("btnSyncChats").addEventListener("click", async () => {
  setLog("正在采集当前 BOSS 页面的「已沟通 / 已交换 / 约面」记录...");
  const res = await chrome.runtime.sendMessage({ type: "SYNC_CHATS_NOW" });
  if (res && res.ok) {
    setLog(`✓ 同步完成：采集 ${res.collected} 条会话，已入库 ${res.server.synced} 条，触发人工提醒 ${res.server.alerted} 条`);
    init();
  } else {
    setLog("✕ 同步失败：" + ((res && res.error) || "未知错误"));
  }
});

document.getElementById("btnAutoSearch").addEventListener("click", async () => {
  setLog("正在读取云端看板的地区与关键词，启动 BOSS 自动搜岗...");
  const res = await chrome.runtime.sendMessage({ type: "START_SEARCH_SYNC" });
  if (res && res.ok) {
    setLog("▶ " + res.status);
  } else {
    setLog("✕ 启动搜岗失败：" + ((res && res.error) || "未知错误"));
  }
});

document.getElementById("btnStart").addEventListener("click", async () => {
  const res = await chrome.runtime.sendMessage({ type: "START_RUNNER" });
  if (res && res.ok) {
    setLog("▶ " + res.runnerStatus);
  } else {
    setLog("✕ 启动失败：" + ((res && res.error) || "未知错误"));
  }
});

document.getElementById("btnStop").addEventListener("click", async () => {
  await chrome.runtime.sendMessage({ type: "STOP_SEARCH_SYNC" });
  const res = await chrome.runtime.sendMessage({ type: "STOP_RUNNER" });
  setLog("■ 已停止搜索与投递任务 (" + ((res && res.runnerStatus) || "空闲") + ")");
});

init();
