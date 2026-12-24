// 运行在 af 求职看板页面（/job）：负责与看板前端握手并完成“一键绑定扩展”（免手工复制 URL 和 Token）。
const BRIDGE_VERSION = "0.3.12";

(function () {
  function announceReady() {
    chrome.runtime.sendMessage({ type: "GET_BINDING_STATUS" }, (res) => {
      if (chrome.runtime.lastError) return;
      window.postMessage(
        {
          source: "af-boss-ext",
          type: "EXT_READY",
          extVersion: BRIDGE_VERSION,
          boundServerUrl: (res && res.serverUrl) || "",
          hasToken: Boolean(res && res.hasToken),
          hasIntervalMin: Boolean(res && res.hasIntervalMin),
          intervalMin: res && typeof res.intervalMin === "number" ? res.intervalMin : undefined
        },
        location.origin
      );
    });
  }

  window.addEventListener("message", (event) => {
    if (event.origin !== location.origin) return;
    const msg = event.data;
    if (!msg || msg.source !== "af-job-portal") return;

    if (msg.type === "PING_EXT") {
      announceReady();
      return;
    }

    if (msg.type === "BIND_EXTENSION") {
      chrome.runtime.sendMessage(
        {
          type: "SAVE_BINDING",
          serverUrl: msg.serverUrl || location.origin,
          apiToken: msg.apiToken || ""
        },
        (res) => {
          window.postMessage(
            {
              source: "af-boss-ext",
              type: "BIND_RESULT",
              ok: Boolean(res && res.ok),
              error: (res && res.error) || ""
            },
            location.origin
          );
        }
      );
      return;
    }

    if (msg.type === "START_SEARCH_SYNC") {
      chrome.runtime.sendMessage(
        {
          type: "START_SEARCH_SYNC",
          cityName: msg.cityName,
          cityCode: msg.cityCode,
          jobType: msg.jobType,
          keywords: msg.keywords,
          maxJobs: msg.maxJobs
        },
        (res) => {
          window.postMessage(
            {
              source: "af-boss-ext",
              type: "SEARCH_STATUS",
              active: Boolean(res && res.active),
              status: (res && (res.status || res.error)) || "",
              totalSynced: (res && res.totalSynced) || 0
            },
            location.origin
          );
        }
      );
      return;
    }

    if (msg.type === "STOP_SEARCH_SYNC" || msg.type === "GET_SEARCH_STATUS") {
      chrome.runtime.sendMessage({ type: msg.type }, (res) => {
        window.postMessage(
          {
            source: "af-boss-ext",
            type: "SEARCH_STATUS",
            active: Boolean(res && res.active),
            status: (res && res.status) || "",
            totalSynced: (res && res.totalSynced) || 0
          },
          location.origin
        );
      });
      return;
    }

    if (msg.type === "START_AUTO_CHAT_SYNC" || msg.type === "SET_AUTO_CHAT_POLL" || msg.type === "GET_AUTO_CHAT_STATUS") {
      chrome.runtime.sendMessage(msg, (res) => {
        const hasInterval = Boolean(res && res.ok !== false && res.hasIntervalMin && typeof res.intervalMin === "number");
        window.postMessage(
          {
            source: "af-boss-ext",
            type: "CHAT_SYNC_STATUS",
            ok: Boolean(res && res.ok !== false),
            active: Boolean(res && res.active),
            status: (res && (res.status || res.error)) || "",
            hasIntervalMin: hasInterval,
            intervalMin: hasInterval ? res.intervalMin : undefined,
            lastSyncedAt: (res && res.lastSyncedAt) || ""
          },
          location.origin
        );
      });
      return;
    }

    if (msg.type === "START_FOLLOWUP_READ" || msg.type === "STOP_FOLLOWUP_READ" || msg.type === "GET_FOLLOWUP_STATUS") {
      chrome.runtime.sendMessage(msg, (res) => {
        window.postMessage(
          {
            source: "af-boss-ext",
            type: "FOLLOWUP_STATUS",
            ok: Boolean(res && res.ok !== false),
            active: Boolean(res && res.active),
            status: (res && (res.status || res.error)) || ""
          },
          location.origin
        );
      });
    }
  });

  announceReady();
})();
