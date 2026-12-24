// 运行在页面主世界（MAIN world）：仅被动只读监听 BOSS 页面自身已发出的接口响应，
// 绝不额外自造请求、绝不篡改签名、绝不读取或外传 Cookie。
(function () {
  if (window.__afBossHooked) return;
  window.__afBossHooked = true;

  const WATCH_PATTERNS = [
    "/wapi/zpgeek/search/joblist",
    "/wapi/zpgeek/pc/recommend/job/list",
    "/wapi/zpgeek/job/detail",
    "/wapi/zprelation/friend/getGeekFriendList",
    "/wapi/zprelation/friend/geekFilterByLabel",
    "/wapi/zpchat/geek/historyMsg",
    "/wapi/zpgeek/interview/list",
    "/wapi/zpgeek/geek/deliver/list"
  ];

  function shouldWatch(url) {
    if (!url || typeof url !== "string") return false;
    return WATCH_PATTERNS.some((p) => url.includes(p));
  }

  function emit(url, data) {
    try {
      window.postMessage(
        { source: "af-boss-hook", url: String(url), data: data },
        "https://www.zhipin.com"
      );
    } catch (_) {}
  }

  // 1. 监听 fetch 响应
  const origFetch = window.fetch;
  if (typeof origFetch === "function") {
    window.fetch = async function (...args) {
      const resp = await origFetch.apply(this, args);
      try {
        const reqUrl = typeof args[0] === "string" ? args[0] : (args[0] && args[0].url) || "";
        if (shouldWatch(reqUrl)) {
          resp.clone().json().then((json) => emit(reqUrl, json)).catch(() => {});
        }
      } catch (_) {}
      return resp;
    };
  }

  // 2. 监听 XMLHttpRequest 响应
  const origOpen = XMLHttpRequest.prototype.open;
  const origSend = XMLHttpRequest.prototype.send;
  XMLHttpRequest.prototype.open = function (method, url, ...rest) {
    this.__afUrl = url;
    return origOpen.call(this, method, url, ...rest);
  };
  XMLHttpRequest.prototype.send = function (...args) {
    if (shouldWatch(this.__afUrl)) {
      this.addEventListener("load", function () {
        try {
          if (this.responseText) {
            emit(this.__afUrl, JSON.parse(this.responseText));
          }
        } catch (_) {}
      });
    }
    return origSend.apply(this, args);
  };
})();
