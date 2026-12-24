// 运行在 af 求职看板页面（/job）：负责与看板前端握手并完成“一键绑定扩展”（免手工复制 URL 和 Token）。
(function () {
  function announceReady() {
    chrome.runtime.sendMessage({ type: "GET_BINDING_STATUS" }, (res) => {
      window.postMessage(
        {
          source: "af-boss-ext",
          type: "EXT_READY",
          boundServerUrl: (res && res.serverUrl) || "",
          hasToken: Boolean(res && res.hasToken)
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
    }
  });

  announceReady();
})();
