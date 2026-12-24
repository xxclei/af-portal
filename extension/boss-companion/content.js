// 运行在隔离世界（ISOLATED world）：
// 1. 接收 page-hook.js 捕获的官方只读结构化数据（岗位列表/详情 + 已沟通/已交换/约面会话）；
// 2. 结合 DOM 兜底解析，统一严格类型清洗后同步到云端 Go 看板（支持浏览时自动防抖同步 + 手动一键同步）；
// 3. 在严格风控熔断保护下，执行单条经人工审批的打招呼任务（遇验证码立即熔断，不绕过任何验证）。

const cachedJobs = new Map();
const cachedChats = new Map();

let autoSyncJobsTimer = null;
let autoSyncChatsTimer = null;

function decodeBossPUA(text) {
  if (!text) return "";
  let out = "";
  for (let i = 0; i < text.length; i++) {
    const cp = text.charCodeAt(i);
    if (cp >= 0xE031 && cp <= 0xE03A) {
      out += String(cp - 0xE031);
    } else {
      out += text[i];
    }
  }
  return out;
}

function str(v) {
  if (v === null || v === undefined) return "";
  if (typeof v === "string") return decodeBossPUA(v).trim();
  if (typeof v === "number" || typeof v === "boolean") return String(v);
  return "";
}

function fmtBossTime(v) {
  if (v === null || v === undefined || v === "") return "";
  if (typeof v === "number" || (typeof v === "string" && /^\d{10,13}$/.test(v.trim()))) {
    const num = Number(v);
    const ms = String(Math.trunc(num)).length >= 12 ? num : num * 1000;
    const d = new Date(ms);
    if (!isNaN(d.getTime())) {
      const p = (n) => String(n).padStart(2, "0");
      return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
    }
  }
  return str(v);
}

function scheduleAutoSync(kind) {
  if (kind === "jobs") {
    clearTimeout(autoSyncJobsTimer);
    autoSyncJobsTimer = setTimeout(() => {
      if (cachedJobs.size === 0 || detectRiskOrCaptcha()) return;
      chrome.runtime.sendMessage({
        type: "AUTO_SYNC_JOBS",
        jobs: Array.from(cachedJobs.values())
      }).catch(() => {});
    }, 2500);
  } else if (kind === "chats") {
    clearTimeout(autoSyncChatsTimer);
    autoSyncChatsTimer = setTimeout(() => {
      if (cachedChats.size === 0 || detectRiskOrCaptcha()) return;
      chrome.runtime.sendMessage({
        type: "AUTO_SYNC_CHATS",
        chats: Array.from(cachedChats.values())
      }).catch(() => {});
    }, 2500);
  }
}

// ---------- 1. 监听页面主世界传来的结构化响应 ----------
window.addEventListener("message", (event) => {
  if (event.origin !== "https://www.zhipin.com") return;
  const msg = event.data;
  if (!msg || msg.source !== "af-boss-hook" || !msg.data) return;

  const url = str(msg.url);
  const zp = msg.data.zpData || msg.data;
  if (!zp || typeof zp !== "object") return;

  // 岗位列表（搜索页 / 推荐页）
  const jobArr = zp.jobList || zp.result || (Array.isArray(zp) ? zp : null);
  if ((url.includes("joblist") || url.includes("recommend/job/list")) && Array.isArray(jobArr)) {
    let added = 0;
    jobArr.forEach((item) => {
      if (ingestJobObject(item)) added++;
    });
    if (added > 0) scheduleAutoSync("jobs");
  }

  // 岗位详情（补充完整 JD 描述）
  if (url.includes("job/detail") && zp.jobInfo) {
    const ji = zp.jobInfo;
    const bi = zp.bossInfo || {};
    const br = zp.brandComInfo || {};
    if (ingestJobObject({
      encryptJobId: ji.encryptId,
      jobName: ji.jobName,
      salaryDesc: ji.salaryDesc,
      cityName: ji.locationName,
      jobExperience: ji.experienceName,
      jobDegree: ji.degreeName,
      brandName: br.brandName,
      brandScaleName: br.scaleName,
      bossName: bi.name,
      bossTitle: bi.title,
      bossActiveTimeDesc: bi.activeTimeDesc,
      postDescription: ji.postDescription,
      skills: ji.showSkills
    })) {
      scheduleAutoSync("jobs");
    }
  }

  // 沟通列表（已沟通 / 已交换）—— 仅处理 getGeekFriendList，避免 geekFilterByLabel 的纯 uid 精简列表造成重复空行
  if (url.includes("getGeekFriendList")) {
    const list = zp.result || zp.friendList || [];
    if (Array.isArray(list)) {
      let added = 0;
      list.forEach((item) => {
        if (ingestChatObject(item)) added++;
      });
      if (added > 0) scheduleAutoSync("chats");
    }
  }

  // 面试列表（已约面）
  if (url.includes("interview/list")) {
    const list = zp.interviewList || zp.result || [];
    if (Array.isArray(list)) {
      let added = 0;
      list.forEach((item) => {
        if (ingestInterviewObject(item)) added++;
      });
      if (added > 0) scheduleAutoSync("chats");
    }
  }
});

function ingestJobObject(raw) {
  if (!raw || typeof raw !== "object") return false;
  const extId = str(raw.encryptJobId || raw.encryptId || raw.jobId);
  if (!extId) return false;
  const prev = cachedJobs.get(extId) || {};
  const skills = Array.isArray(raw.skills)
    ? raw.skills.map(str).filter(Boolean).join(",")
    : (Array.isArray(raw.jobLabels) ? raw.jobLabels.map(str).filter(Boolean).join(",") : "");

  cachedJobs.set(extId, {
    external_id: extId,
    title: str(raw.jobName) || prev.title || "",
    company: str(raw.brandName) || prev.company || "",
    company_scale: str(raw.brandScaleName) || prev.company_scale || "",
    salary_text: str(raw.salaryDesc) || prev.salary_text || "",
    city: str(raw.cityName) || prev.city || "",
    experience: str(raw.jobExperience) || prev.experience || "",
    degree: str(raw.jobDegree) || prev.degree || "",
    hr_name: str(raw.bossName) || prev.hr_name || "",
    hr_title: str(raw.bossTitle) || prev.hr_title || "",
    hr_active: str(raw.bossActiveTimeDesc) || (raw.bossOnline ? "在线" : "") || prev.hr_active || "",
    job_url: `https://www.zhipin.com/job_detail/${extId}.html`,
    description: str(raw.postDescription) || prev.description || "",
    tags: skills || prev.tags || "",
    already_chatted: Boolean(raw.contact || raw.isChatted || prev.already_chatted)
  });
  return true;
}

function ingestChatObject(raw) {
  if (!raw || typeof raw !== "object") return false;
  const company = str(raw.brandName || raw.companyName);
  const hrName = str(raw.name || raw.bossName);
  const jobTitle = str(raw.jobName);
  const rawLastMsg = str(raw.lastText || raw.lastMsg || raw.lastMessage);
  // 跳过仅有 uid / lastTS 而无任何公司、HR、职位或消息内容的精简索引项（避免产生 2x 幽灵重复行）
  if (!company && !hrName && !jobTitle && !rawLastMsg) return false;
  const key = str(raw.encryptBossId || raw.securityId || raw.friendId || raw.uid);
  if (!key) return false;
  const prev = cachedChats.get(key) || {};

  const lastMsg = rawLastMsg || prev.last_message || "";
  const msgStatus = Number(
    raw.lastMsgStatus ??
    (raw.lastMessageInfo && raw.lastMessageInfo.status) ??
    raw.readStatus ??
    raw.lastMessageStatus ??
    0
  );
  const isRead = Boolean(
    msgStatus === 2 ||
    raw.isRead === true ||
    raw.bothRead === true ||
    raw.readFlag === 1 ||
    (raw.lastMessageInfo && (raw.lastMessageInfo.read === true || raw.lastMessageInfo.status === 2)) ||
    /\[已读\]/.test(lastMsg)
  );
  // 严格判定已交换联系/发简历（不再误用 relationType === 2，该值在 BOSS 中仅代表普通沟通关系）
  const hasWechatOrPhone = Boolean(
    raw.bothExchange === true ||
    raw.wechatExchange === true ||
    raw.phoneExchange === true ||
    raw.exchangeWechat === 1 ||
    raw.exchangePhone === 1 ||
    /已交换微信|已交换电话|同意了.*微信|同意了.*电话|微信号[:：]/.test(lastMsg)
  );
  const resumeSent = Boolean(
    raw.resumeSent === true ||
    raw.hasSendResume === true ||
    /已发送.*简历|发送了附件简历|附件简历已发送/.test(lastMsg)
  );
  const hasInterview = Boolean(
    raw.hasInterview === true ||
    (raw.interviewId && Number(raw.interviewId) > 0) ||
    /面试邀请|已接受面试|待面试/.test(lastMsg)
  );

  const lastIsSelfFlag = Boolean(
    raw.lastIsSelf === true || raw.lastIsSelf === 1 || raw.lastIsSelf === "1" ||
    raw.lastMsgFromSelf === true || raw.lastMsgFromSelf === 1 ||
    (raw.lastMessageInfo && (raw.lastMessageInfo.fromSelf === true || raw.lastMessageInfo.fromSelf === 1)) ||
    msgStatus === 1 || msgStatus === 2 ||
    /^\[(已读|送达)\]/.test(lastMsg)
  );
  const lastSender = lastIsSelfFlag
    ? "me"
    : (lastMsg ? (prev.last_sender === "me" && lastMsg === prev.last_message ? "me" : "hr") : (prev.last_sender || "unknown"));

  let stage = prev.stage || "communicated";
  if (hasInterview) stage = "interview";
  else if (hasWechatOrPhone || resumeSent) stage = "exchanged";
  else if (/不太合适|已结束/.test(lastMsg)) stage = "rejected";
  else if (isRead) stage = "read";

  const jobId = str(raw.encryptJobId) || prev.job_external_id || "";
  cachedChats.set(key, {
    thread_key: key,
    job_external_id: jobId,
    job_title: str(raw.jobName) || prev.job_title || "",
    company: str(raw.brandName || raw.companyName) || prev.company || "",
    salary_text: str(raw.salaryDesc) || prev.salary_text || "",
    city: str(raw.cityName) || prev.city || "",
    job_url: jobId ? `https://www.zhipin.com/job_detail/${jobId}.html` : (prev.job_url || ""),
    hr_name: str(raw.name || raw.bossName) || prev.hr_name || "",
    hr_title: str(raw.title || raw.bossTitle) || prev.hr_title || "",
    stage: stage,
    exchanged_contact: hasWechatOrPhone || Boolean(prev.exchanged_contact),
    resume_sent: resumeSent || Boolean(prev.resume_sent),
    interview_time: fmtBossTime(raw.interviewTime) || prev.interview_time || "",
    last_message: lastMsg,
    last_sender: lastSender,
    unread_count: Math.max(0, parseInt(raw.unreadMsgCount ?? raw.unreadCount ?? 0, 10) || 0),
    last_time_text: fmtBossTime(raw.lastTS || raw.updateTime || raw.lastMsgTime) || prev.last_time_text || ""
  });
  return true;
}

function ingestInterviewObject(raw) {
  if (!raw || typeof raw !== "object") return false;
  const key = str(raw.encryptBossId || raw.interviewId || raw.encryptJobId);
  if (!key) return false;
  const prev = cachedChats.get(key) || {};
  const jobId = str(raw.encryptJobId) || prev.job_external_id || "";
  const timeText = fmtBossTime(raw.startTimeDesc || raw.interviewTime || raw.timeDesc) || "已约面试";
  cachedChats.set(key, {
    thread_key: key,
    job_external_id: jobId,
    job_title: str(raw.jobName) || prev.job_title || "",
    company: str(raw.brandName || raw.companyName) || prev.company || "",
    salary_text: str(raw.salaryDesc) || prev.salary_text || "",
    city: str(raw.cityName) || prev.city || "",
    job_url: jobId ? `https://www.zhipin.com/job_detail/${jobId}.html` : (prev.job_url || ""),
    hr_name: str(raw.bossName) || prev.hr_name || "",
    hr_title: str(raw.bossTitle) || prev.hr_title || "",
    stage: "interview",
    exchanged_contact: true,
    resume_sent: true,
    interview_time: timeText,
    last_message: raw.address ? `面试地点/方式：${str(raw.address)}` : (prev.last_message || "已收到面试安排"),
    last_sender: "hr",
    unread_count: prev.unread_count || 0,
    last_time_text: timeText || prev.last_time_text || ""
  });
  return true;
}

// ---------- 2. DOM 兜底提取（确保打开已加载页面也能立刻抓取） ----------
function scrapeJobsFromDOM() {
  const results = [];
  const cards = document.querySelectorAll(".job-card-wrapper, .job-card-box, li.job-card-left");
  cards.forEach((card) => {
    const link = card.querySelector('a[href*="/job_detail/"]');
    const href = link ? str(link.href) : "";
    const m = href.match(/\/job_detail\/([^./?]+)/);
    const extId = m ? m[1] : "";
    const title = str(card.querySelector(".job-name, .job-title")?.textContent);
    const company = str(card.querySelector(".company-name, .boss-name")?.textContent);
    const salary = str(card.querySelector(".salary, .job-salary")?.textContent);
    const city = str(card.querySelector(".job-area, .company-location")?.textContent);
    const hrText = str(card.querySelector(".info-public, .boss-info")?.textContent);
    const cardText = str(card.textContent);
    if (!title && !extId) return;
    results.push({
      external_id: extId,
      title,
      company,
      salary_text: salary,
      city,
      hr_name: hrText,
      job_url: href || (extId ? `https://www.zhipin.com/job_detail/${extId}.html` : ""),
      already_chatted: cardText.includes("继续沟通")
    });
  });

  const detailMatch = location.pathname.match(/\/job_detail\/([^./?]+)/);
  if (detailMatch) {
    const extId = detailMatch[1];
    const desc = str(document.querySelector(".job-sec-text, .job-detail-section")?.textContent);
    const title = str(document.querySelector(".name h1, .job-banner .name")?.textContent);
    const salary = str(document.querySelector(".salary")?.textContent);
    const company = str(document.querySelector(".company-info a, .sider-company .company-info")?.textContent);
    const active = str(document.querySelector(".boss-active-time")?.textContent);
    const alreadyChatted = str(document.querySelector(".btn-startchat")?.textContent).includes("继续沟通");
    if (title || desc) {
      results.push({
        external_id: extId,
        title,
        company,
        salary_text: salary,
        hr_active: active,
        job_url: location.href,
        description: desc,
        already_chatted: alreadyChatted
      });
    }
  }
  return results;
}

function scrapeChatsFromDOM() {
  const results = [];
  const items = document.querySelectorAll(".friend-content, .geek-item, li[role='listitem']");
  items.forEach((el) => {
    const text = str(el.textContent).replace(/\s+/g, " ");
    if (!text || text.length < 3) return;
    const hrName = str(el.querySelector(".name-text, .friend-name, .name")?.textContent);
    const company = str(el.querySelector(".company-name, .brand-name, .name-box span:nth-child(2)")?.textContent);
    const lastMsg = str(el.querySelector(".last-msg-text, .msg-text, .text")?.textContent);
    const timeText = str(el.querySelector(".time, .time-text")?.textContent);
    const unreadEl = el.querySelector(".notice-badge, .unread-num, .badge");
    const unread = unreadEl ? (parseInt(unreadEl.textContent, 10) || 1) : 0;

    let stage = "communicated";
    let exchanged = false;
    let resumeSent = false;
    let interviewTime = "";
    if (/约面|面试|待面试/.test(text)) {
      stage = "interview";
      interviewTime = timeText || "待确认";
    } else if (/已交换|微信|电话|手机号|已发简历|附件简历/.test(text)) {
      stage = "exchanged";
      exchanged = /已交换|微信|电话|手机号/.test(text);
      resumeSent = /简历/.test(text);
    } else if (/不合适|已结束/.test(text)) {
      stage = "rejected";
    } else if (/\[已读\]/.test(text) || el.querySelector(".status-read")) {
      stage = "read";
    }

    if (!hrName && !company && !lastMsg) return;
    results.push({
      thread_key: "",
      company: company || hrName,
      hr_name: hrName,
      stage,
      exchanged_contact: exchanged,
      resume_sent: resumeSent,
      interview_time: interviewTime,
      last_message: lastMsg || text.slice(0, 80),
      last_sender: /\[已读\]|\[送达\]/.test(text) ? "me" : "hr",
      unread_count: unread,
      last_time_text: timeText
    });
  });

  const interviewCards = document.querySelectorAll(".interview-item, .interview-card");
  interviewCards.forEach((card) => {
    const text = str(card.textContent).replace(/\s+/g, " ");
    if (!text) return;
    const title = str(card.querySelector(".job-name, .position-name")?.textContent);
    const company = str(card.querySelector(".company-name, .brand-name")?.textContent);
    const timeDesc = str(card.querySelector(".interview-time, .time")?.textContent);
    results.push({
      thread_key: "",
      job_title: title,
      company: company || "面试记录",
      stage: "interview",
      exchanged_contact: true,
      resume_sent: true,
      interview_time: timeDesc || "已约面试",
      last_message: text.slice(0, 140),
      last_sender: "hr",
      unread_count: 0,
      last_time_text: timeDesc
    });
  });

  return results;
}

// ---------- 3. 风控与验证码哨兵（遇到验证立刻中止并报告，绝不绕过） ----------
function detectRiskOrCaptcha() {
  const url = location.href.toLowerCase();
  if (url.includes("verify-slider") || url.includes("safe/verify") || url.includes("security-check")) {
    return "页面跳转至安全验证/滑块校验页：" + location.pathname;
  }
  const bodyText = (document.body && document.body.innerText) || "";
  const riskKeywords = ["请完成安全验证", "向右滑动完成拼图", "账号存在异常", "今日沟通已达上限", "操作过于频繁"];
  for (const kw of riskKeywords) {
    if (bodyText.includes(kw)) {
      return "页面检测到风控或验证提示：" + kw;
    }
  }
  return "";
}

let jobScrollAborted = false;

// ---------- 4. 响应 popup / background 指令 ----------
chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  if (!msg || !msg.type) return;

  if (msg.type === "COLLECT_JOBS") {
    const risk = detectRiskOrCaptcha();
    if (risk) {
      sendResponse({ ok: false, risk });
      return;
    }
    sendResponse({ ok: true, jobs: collectMergedJobs() });
    return;
  }

  if (msg.type === "AUTO_SCROLL_COLLECT_JOBS") {
    jobScrollAborted = false;
    autoScrollAndCollectJobs({
      maxJobs: Math.min(500, Math.max(10, Number(msg.maxJobs) || 60)),
      keyword: str(msg.keyword),
      cityName: str(msg.cityName)
    }).then(sendResponse);
    return true;
  }

  if (msg.type === "STOP_SCROLL_JOBS") {
    jobScrollAborted = true;
    sendResponse({ ok: true });
    return;
  }

  if (msg.type === "COLLECT_CHATS") {
    const risk = detectRiskOrCaptcha();
    if (risk) {
      sendResponse({ ok: false, risk });
      return;
    }
    sendResponse({ ok: true, chats: collectMergedChats() });
    return;
  }

  if (msg.type === "AUTO_SCROLL_AND_COLLECT_CHATS") {
    autoScrollAndCollectChats(Number(msg.maxScrolls) || 8).then(sendResponse);
    return true;
  }

  if (msg.type === "PING_CONTENT") {
    sendResponse({ ok: true });
    return;
  }

  if (msg.type === "SEND_CHAT_FOLLOWUP") {
    sendFollowupToChatTarget({
      company: str(msg.company),
      hrName: str(msg.hrName),
      message: str(msg.message)
    })
      .then(sendResponse)
      .catch((err) => sendResponse({ ok: false, reason: "脚本异常: " + ((err && err.message) || String(err)) }));
    return true;
  }

  if (msg.type === "EXECUTE_APPLY") {
    executeSingleApply(msg.task).then(sendResponse);
    return true;
  }
});

function collectMergedJobs() {
  const merged = new Map(cachedJobs);
  scrapeJobsFromDOM().forEach((j) => {
    const k = j.external_id || `${j.company}|${j.title}`;
    const old = merged.get(k) || {};
    merged.set(k, Object.assign({}, old, j, {
      description: (j.description && j.description.length > (old.description || "").length) ? j.description : (old.description || j.description || "")
    }));
  });
  return Array.from(merged.values());
}

function findJobScrollContainers() {
  const containers = [];
  const add = (el) => {
    if (el && !containers.includes(el)) containers.push(el);
  };
  // 1) 优先探测职位列表卡片所在的最近独立可滚动父容器（兼容 BOSS 新版双栏无限下拉）
  const sample = document.querySelector(".job-card-wrapper, .job-card-box, li.job-card-left");
  let cur = sample && sample.parentElement;
  while (cur && cur !== document.body) {
    const style = window.getComputedStyle(cur);
    if ((style.overflowY === "auto" || style.overflowY === "scroll") && cur.scrollHeight > cur.clientHeight + 30) {
      add(cur);
    }
    cur = cur.parentElement;
  }
  // 2) 常见显式容器 + 整页滚动兜底
  [".job-list-container", ".search-job-result", ".rec-job-list", ".job-list-box"].forEach((sel) => {
    const el = document.querySelector(sel);
    if (el && el.scrollHeight > el.clientHeight + 30) add(el);
  });
  add(document.scrollingElement || document.documentElement);
  return containers;
}

function updateFloatingHUD(text, showStop) {
  let hud = document.getElementById("af-boss-hud");
  if (!hud) {
    hud = document.createElement("div");
    hud.id = "af-boss-hud";
    hud.style.cssText =
      "position:fixed;right:20px;bottom:20px;z-index:999999;background:rgba(11,16,27,0.94);color:#f1f5f9;" +
      "border:1px solid #38bdf8;border-radius:12px;padding:12px 16px;font-size:13px;line-height:1.5;" +
      "box-shadow:0 12px 32px rgba(0,0,0,0.45);max-width:360px;font-family:-apple-system,BlinkMacSystemFont,'PingFang SC',sans-serif;";
    document.body.appendChild(hud);
  }
  hud.innerHTML = `<div style="font-weight:700;color:#38bdf8;margin-bottom:4px;">af 求职助手 · 自动滚屏采集中</div>` +
    `<div>${text}</div>` +
    (showStop ? `<button id="af-boss-hud-stop" style="margin-top:8px;padding:4px 10px;border-radius:6px;border:1px solid #f87171;background:rgba(248,113,113,0.2);color:#fca5a5;cursor:pointer;font-weight:600;">停止采集</button>` : "");
  const stopBtn = document.getElementById("af-boss-hud-stop");
  if (stopBtn) {
    stopBtn.onclick = () => {
      jobScrollAborted = true;
      chrome.runtime.sendMessage({ type: "STOP_SEARCH_SYNC" }).catch(() => {});
      updateFloatingHUD("已手动停止采集", false);
    };
  }
}

async function autoScrollAndCollectJobs({ maxJobs, keyword, cityName }) {
  const uploadedKeys = new Set();
  const allCollected = new Map();
  let noGrowthRounds = 0;
  let round = 0;
  const maxRounds = Math.min(120, Math.max(20, Math.ceil(maxJobs / 10) + 15));

  updateFloatingHUD(`正在搜索 ${cityName} ·「${keyword}」（目标上限 ${maxJobs} 岗）...`, true);

  const absorbNow = () => {
    let added = 0;
    const freshBatch = [];
    for (const j of collectMergedJobs()) {
      const k = j.external_id || `${j.company}|${j.title}`;
      if (!k) continue;
      if (!allCollected.has(k) && allCollected.size < maxJobs) {
        allCollected.set(k, j);
        added++;
      }
      if (allCollected.has(k) && !uploadedKeys.has(k)) {
        uploadedKeys.add(k);
        freshBatch.push(j);
      }
    }
    return { added, freshBatch };
  };

  const harvestAndFlush = async () => {
    const { added, freshBatch } = absorbNow();
    const staleHint = noGrowthRounds > 0 ? ` · 无新增 ${noGrowthRounds}/3` : "";
    updateFloatingHUD(`${cityName} ·「${keyword}」第 ${round} 轮 · 已入库 <b>${allCollected.size} / ${maxJobs}</b> 岗${staleHint}`, true);
    if (freshBatch.length > 0) {
      try {
        const ack = await chrome.runtime.sendMessage({
          type: "SEARCH_BATCH_UPLOAD",
          jobs: freshBatch,
          keyword,
          cityName,
          collectedCount: allCollected.size,
          maxJobs,
          round
        });
        if (ack && ack.stop) {
          jobScrollAborted = true;
        }
      } catch (_) {}
    }
    return added;
  };

  const scrollToBottomNow = (nudge) => {
    const containers = findJobScrollContainers();
    containers.forEach((el) => {
      const maxTop = Math.max(0, el.scrollHeight - el.clientHeight);
      if (nudge && maxTop > 220) {
        el.scrollTop = Math.max(0, maxTop - 260);
        el.dispatchEvent(new Event("scroll", { bubbles: true }));
      }
      el.scrollTop = el.scrollHeight;
      el.dispatchEvent(new Event("scroll", { bubbles: true }));
      el.dispatchEvent(new WheelEvent("wheel", { deltaY: 600, bubbles: true }));
    });
    const docEl = document.scrollingElement || document.documentElement;
    if (nudge && docEl.scrollHeight > window.innerHeight + 220) {
      window.scrollTo({ top: Math.max(0, docEl.scrollHeight - window.innerHeight - 260), behavior: "auto" });
    }
    window.scrollTo({ top: docEl.scrollHeight, behavior: "auto" });
    window.dispatchEvent(new Event("scroll"));

    const cards = document.querySelectorAll(".job-card-wrapper, .job-card-box, li.job-card-left");
    if (cards.length > 0) {
      try {
        cards[cards.length - 1].scrollIntoView({ block: "end", behavior: "auto" });
      } catch (_) {}
    }
  };

  const waitForNewJobs = async (beforeCount, maxWaitMs) => {
    const start = Date.now();
    // 至少间隔 650ms，兼顾速度与低风控；一旦新一批岗位到达立即返回继续下一轮
    while (!jobScrollAborted && Date.now() - start < maxWaitMs) {
      await sleep(250);
      const curCount = collectMergedJobs().length;
      if (curCount > beforeCount && Date.now() - start >= 650) {
        return true;
      }
    }
    return collectMergedJobs().length > beforeCount;
  };

  await harvestAndFlush();

  while (!jobScrollAborted && allCollected.size < maxJobs && round < maxRounds) {
    const risk = detectRiskOrCaptcha();
    if (risk) return { ok: false, risk, collected: allCollected.size };

    round++;
    const beforeCount = allCollected.size;

    // 每次直接滚到当前列表最底部，立刻触发 BOSS 无限下拉加载下一批
    scrollToBottomNow(noGrowthRounds > 0);
    await waitForNewJobs(beforeCount, noGrowthRounds > 0 ? 2200 : 1600);
    await harvestAndFlush();

    if (allCollected.size >= maxJobs) break;

    if (allCollected.size > beforeCount) {
      noGrowthRounds = 0;
      continue;
    }

    // 尝试点击传统“下一页”按钮（部分城市/页面仍使用分页条）
    const nextBtn = document.querySelector(".options-pages a.next:not(.disabled), .ui-icon-arrow-right");
    if (nextBtn) {
      nextBtn.click();
      await waitForNewJobs(beforeCount, 2400);
      await harvestAndFlush();
      if (allCollected.size > beforeCount) {
        noGrowthRounds = 0;
        continue;
      }
    }

    // 严格按「连续 3 轮无新增岗位」跳过当前关键词并继续下一个
    noGrowthRounds++;
    updateFloatingHUD(`${cityName} ·「${keyword}」第 ${round} 轮 · 已入库 <b>${allCollected.size} / ${maxJobs}</b> 岗 · 无新增 ${noGrowthRounds}/3`, true);
    const bodyText = (document.body && document.body.innerText) || "";
    const hitBottomText = /没有更多了|已经到底了|暂无更多职位|到底啦/.test(bodyText);
    if (noGrowthRounds >= 3 || (hitBottomText && noGrowthRounds >= 2)) {
      break;
    }
  }

  updateFloatingHUD(`✓「${keyword}」采集结束（本词 ${allCollected.size} 岗），准备继续下一个...`, false);
  return {
    ok: true,
    aborted: jobScrollAborted,
    collected: allCollected.size,
    jobs: Array.from(allCollected.values())
  };
}

function stageWeight(s) {
  return { interview: 5, exchanged: 4, read: 3, communicated: 2, rejected: 1 }[s] || 0;
}

function detectDOMReadMarkers(list) {
  // 不依赖 BOSS 固定容器 class：同时扫描文本含 [已读]/[送达] 的节点以及 class 含 read 的状态标签，
  // 向上溯源到所在好友项卡片文本，与 list 中的 HR 姓名/公司精准匹配！
  const readCards = [];
  const deliveredCards = [];
  const exchangedCards = [];
  const nodes = document.querySelectorAll("span, em, i, b, p, div");
  for (const el of nodes) {
    if (el.children.length > 3) continue;
    const t = str(el.textContent);
    const cls = String(el.className || "").toLowerCase();
    const isReadNode =
      t.includes("[已读]") ||
      t === "已读" ||
      (cls.includes("read") && !cls.includes("unread") && !t.includes("未读") && t.length <= 12);
    const isDeliveredNode = t.includes("[送达]") || t === "送达";
    const isExchangedNode = /已交换微信|已交换电话|同意了.*微信|同意了.*电话/.test(t);
    if (!isReadNode && !isDeliveredNode && !isExchangedNode) continue;

    let box = el.parentElement;
    for (let depth = 0; depth < 7 && box && box !== document.body; depth++) {
      const boxText = str(box.textContent);
      if (boxText.length >= 12 && boxText.length <= 500) {
        if (isExchangedNode) exchangedCards.push(boxText);
        else if (isReadNode) readCards.push(boxText);
        else deliveredCards.push(boxText);
        break;
      }
      box = box.parentElement;
    }
  }

  for (const c of list) {
    if (!c.hr_name) continue;
    const matchCard = (cards) => cards.some((txt) => txt.includes(c.hr_name) && (!c.company || txt.includes(c.company.slice(0, 3))));
    if (matchCard(exchangedCards)) {
      if (stageWeight("exchanged") > stageWeight(c.stage)) c.stage = "exchanged";
      c.exchanged_contact = true;
    } else if (matchCard(readCards)) {
      if (stageWeight("read") > stageWeight(c.stage)) c.stage = "read";
      c.last_sender = "me";
    } else if (matchCard(deliveredCards)) {
      c.last_sender = "me";
    }
  }
}

function collectMergedChats() {
  const list = Array.from(cachedChats.values()).map((c) => Object.assign({}, c));
  const domList = scrapeChatsFromDOM();
  const bySig = new Map();
  list.forEach((c) => bySig.set(`${c.company}|${c.hr_name}`, c));

  domList.forEach((d) => {
    const sig = `${d.company}|${d.hr_name}`;
    const hit = bySig.get(sig) || list.find((x) => d.hr_name && x.hr_name === d.hr_name && (!d.company || x.company.includes(d.company) || d.company.includes(x.company)));
    if (hit) {
      if (stageWeight(d.stage) > stageWeight(hit.stage)) hit.stage = d.stage;
      if (d.last_sender === "me") hit.last_sender = "me";
      if (d.exchanged_contact) hit.exchanged_contact = true;
      if (d.resume_sent) hit.resume_sent = true;
      if (d.interview_time && !hit.interview_time) hit.interview_time = d.interview_time;
      if (d.unread_count > hit.unread_count) hit.unread_count = d.unread_count;
    } else {
      list.push(d);
      bySig.set(sig, d);
    }
  });

  detectDOMReadMarkers(list);
  return list;
}

function findChatScrollContainer() {
  const selectors = [".user-list", ".chat-user", ".friend-list", ".geek-list", ".user-list-content"];
  for (const sel of selectors) {
    const el = document.querySelector(sel);
    if (el && el.scrollHeight > el.clientHeight + 20) return el;
  }
  const sample = document.querySelector(".friend-content, .geek-item, li[role='listitem']");
  let cur = sample && sample.parentElement;
  while (cur && cur !== document.body) {
    const style = window.getComputedStyle(cur);
    if ((style.overflowY === "auto" || style.overflowY === "scroll") && cur.scrollHeight > cur.clientHeight + 20) {
      return cur;
    }
    cur = cur.parentElement;
  }
  return document.scrollingElement || document.documentElement;
}

async function autoScrollAndCollectChats(maxScrolls) {
  const risk0 = detectRiskOrCaptcha();
  if (risk0) return { ok: false, risk: risk0 };

  const scroller = findChatScrollContainer();
  const allByKey = new Map();
  const absorb = () => {
    collectMergedChats().forEach((c) => {
      const k = c.thread_key || `${c.company}|${c.hr_name}|${c.job_title}`;
      allByKey.set(k, Object.assign({}, allByKey.get(k) || {}, c));
    });
  };

  absorb();
  let staleRounds = 0;
  for (let i = 0; i < maxScrolls; i++) {
    const risk = detectRiskOrCaptcha();
    if (risk) return { ok: false, risk };

    const beforeTop = scroller.scrollTop;
    const beforeSize = allByKey.size;
    scroller.scrollTop = beforeTop + Math.max(700, Math.floor((scroller.clientHeight || 600) * 1.15));
    await sleep(550);
    absorb();

    if (scroller.scrollTop === beforeTop && allByKey.size === beforeSize) {
      staleRounds++;
      if (staleRounds >= 2) break;
    } else {
      staleRounds = 0;
    }
  }
  try {
    scroller.scrollTop = 0;
  } catch (_) {}

  return { ok: true, chats: Array.from(allByKey.values()) };
}

function setNativeInputValue(el, value) {
  const proto = el.tagName === "TEXTAREA" ? window.HTMLTextAreaElement.prototype : window.HTMLInputElement.prototype;
  const setter = Object.getOwnPropertyDescriptor(proto, "value")?.set;
  if (setter) setter.call(el, value);
  else el.value = value;
  el.dispatchEvent(new Event("input", { bubbles: true }));
  el.dispatchEvent(new Event("change", { bubbles: true }));
}

function findChatCardElement(company, hrName) {
  const coKey = company ? company.slice(0, Math.min(3, company.length)).toLowerCase() : "";
  const hrKey = hrName ? hrName.toLowerCase() : "";
  const matches = [];
  const all = document.querySelectorAll("li, div, a");
  for (const el of all) {
    if (el.id === "af-boss-hud" || el.closest("#af-boss-hud")) continue;
    const rect = el.getBoundingClientRect();
    if (rect.width < 150 || rect.width > 560 || rect.height < 42 || rect.height > 150) continue;
    if (rect.left > 480) continue; // 仅匹配左侧联系人列表区域
    const txt = str(el.textContent);
    if (txt.length < 6 || txt.length > 360) continue;
    const low = txt.toLowerCase();
    if (hrKey && !low.includes(hrKey)) continue;
    if (coKey && !low.includes(coKey)) continue;
    matches.push({ el, area: rect.width * rect.height, len: txt.length });
  }
  if (!matches.length) return null;
  // 选尺寸最小、最精准的单个联系人卡片
  matches.sort((a, b) => a.area - b.area || a.len - b.len);
  return matches[0].el;
}

function findChatEditorInput() {
  const preferred = [
    "#chat-input",
    ".chat-input[contenteditable='true']",
    "[contenteditable='true'].input-area",
    ".chat-editor [contenteditable='true']",
    ".message-controls [contenteditable='true']",
    "textarea.input-area",
    ".chat-input"
  ];
  for (const sel of preferred) {
    const el = document.querySelector(sel);
    if (el) {
      const r = el.getBoundingClientRect();
      if (r.width >= 100 && r.height >= 20) return el;
    }
  }
  // 几何兜底：右侧聊天区中任意可见的 contenteditable 或 textarea
  const all = document.querySelectorAll("[contenteditable='true'], textarea");
  for (const el of all) {
    const r = el.getBoundingClientRect();
    if (r.left > 240 && r.width >= 140 && r.height >= 24) return el;
  }
  return null;
}

async function sendFollowupToChatTarget({ company, hrName, message }) {
  const risk0 = detectRiskOrCaptcha();
  if (risk0) return { ok: false, risk: risk0 };
  if (!message) return { ok: false, reason: "消息为空" };

  updateFloatingHUD(`正在定位「${company} · ${hrName}」...`, false);

  const searchIpt = document.querySelector('input[placeholder*="搜索"], .search-input input, .chat-search input');
  const clearSearch = async () => {
    if (searchIpt && searchIpt.value) {
      setNativeInputValue(searchIpt, "");
      await sleep(220);
    }
  };
  const pollFindCard = async (maxMs) => {
    const t0 = Date.now();
    while (Date.now() - t0 < maxMs) {
      const hit = findChatCardElement(company, hrName);
      if (hit) return hit;
      await sleep(140);
    }
    return findChatCardElement(company, hrName);
  };

  // 1) 先在当前列表找
  let card = findChatCardElement(company, hrName);

  // 2) 找不到则用左侧“搜索联系人”输入公司名（比姓氏更精准）定位，找到立刻继续不死等
  if (!card && searchIpt && (company || hrName)) {
    const q = company || hrName;
    searchIpt.focus();
    setNativeInputValue(searchIpt, q);
    searchIpt.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", code: "Enter", keyCode: 13, bubbles: true }));
    card = await pollFindCard(750);
    if (!card && hrName && q !== hrName) {
      setNativeInputValue(searchIpt, hrName);
      card = await pollFindCard(700);
    }
  }

  // 3) 若搜索框没搜出，清空搜索框并从列表顶部快速向下滚屏查找
  if (!card) {
    await clearSearch();
    const scroller = findChatScrollContainer();
    scroller.scrollTop = 0;
    await sleep(220);
    card = findChatCardElement(company, hrName);
    for (let s = 0; s < 14 && !card; s++) {
      const prev = scroller.scrollTop;
      scroller.scrollTop = prev + Math.max(560, Math.floor((scroller.clientHeight || 550) * 1.0));
      await sleep(240);
      card = findChatCardElement(company, hrName);
      if (scroller.scrollTop === prev) break;
    }
  }

  if (!card) {
    await clearSearch();
    return { ok: false, reason: "未在左侧列表找到联系人" };
  }

  // 检查卡片：若明显出现未读红点说明对方刚发新消息，跳过避免打扰
  const hasUnreadBadge = Boolean(card.querySelector(".notice-badge, [class*='unread-num'], [class*='badge-count']"));
  if (hasUnreadBadge) {
    await clearSearch();
    return { ok: false, reason: "对方已有未读新回复" };
  }

  card.scrollIntoView({ block: "center", behavior: "auto" });
  card.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
  card.dispatchEvent(new MouseEvent("mouseup", { bubbles: true }));
  card.click();

  // 轮询等待右侧输入框就绪（最多 900ms，就绪立刻写入）
  let input = null;
  for (let w = 0; w < 8; w++) {
    await sleep(120);
    input = findChatEditorInput();
    if (input && w >= 2) break;
  }

  const risk1 = detectRiskOrCaptcha();
  if (risk1) return { ok: false, risk: risk1 };

  // 4) 找到右侧聊天输入框并写入自定义追问消息
  if (!input) {
    await clearSearch();
    return { ok: false, reason: "未找到右侧聊天输入框" };
  }

  updateFloatingHUD(`正在发送给「${company} · ${hrName}」...`, false);
  input.focus();
  if (input.tagName === "TEXTAREA" || input.tagName === "INPUT") {
    setNativeInputValue(input, message);
  } else {
    input.textContent = "";
    try {
      const sel = window.getSelection();
      const range = document.createRange();
      range.selectNodeContents(input);
      sel.removeAllRanges();
      sel.addRange(range);
      document.execCommand("insertText", false, message);
    } catch (_) {}
    if (!str(input.textContent)) {
      input.innerText = message;
    }
    input.dispatchEvent(new InputEvent("input", { bubbles: true, data: message, inputType: "insertText" }));
    input.dispatchEvent(new Event("input", { bubbles: true }));
    input.dispatchEvent(new KeyboardEvent("keyup", { key: " ", bubbles: true }));
  }
  await sleep(220);

  // 5) 点击发送按钮（或按 Enter 兜底）
  let sendBtn = document.querySelector("button.btn-send:not([disabled]), .btn-send:not(.disabled), button.send-btn:not([disabled]), .chat-op .btn-send");
  if (!sendBtn) {
    sendBtn = Array.from(document.querySelectorAll("button, span, div, a")).find((el) => {
      if (str(el.textContent) !== "发送" || el.disabled) return false;
      const r = el.getBoundingClientRect();
      return r.left > 240 && r.width > 20 && r.height > 16;
    });
  }
  if (sendBtn) {
    sendBtn.click();
  } else {
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", code: "Enter", keyCode: 13, which: 13, bubbles: true }));
    input.dispatchEvent(new KeyboardEvent("keyup", { key: "Enter", code: "Enter", keyCode: 13, which: 13, bubbles: true }));
  }
  await sleep(320);

  // 若点击发送按钮后输入框仍有残余文字，再补一次 Enter
  const remainingText = str(input.tagName === "TEXTAREA" || input.tagName === "INPUT" ? input.value : input.textContent);
  if (remainingText === message) {
    input.focus();
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", code: "Enter", keyCode: 13, which: 13, bubbles: true }));
    await sleep(300);
  }

  await clearSearch();
  const risk2 = detectRiskOrCaptcha();
  if (risk2) return { ok: false, risk: risk2 };
  return { ok: true };
}

async function executeSingleApply(task) {
  const risk = detectRiskOrCaptcha();
  if (risk) {
    return { status: "risk_paused", note: risk };
  }
  const btn = document.querySelector(".btn-startchat, a.btn-startchat");
  if (!btn) {
    return { status: "failed", note: "未找到「立即沟通」按钮（页面可能未加载完成或岗位已下线）" };
  }
  const btnText = str(btn.textContent);
  if (btnText.includes("继续沟通")) {
    return { status: "skipped", note: "页面显示「继续沟通」，跳过防重复投递" };
  }

  btn.click();
  await sleep(2200);

  const riskAfter = detectRiskOrCaptcha();
  if (riskAfter) {
    return { status: "risk_paused", note: riskAfter };
  }

  if (task && task.greeting) {
    const input = document.querySelector(".chat-input, textarea.input-area, #chat-input");
    const sendBtn = document.querySelector(".btn-send, button.send-btn");
    if (input && sendBtn) {
      input.focus();
      if ("value" in input) {
        input.value = task.greeting;
        input.dispatchEvent(new Event("input", { bubbles: true }));
      } else {
        input.textContent = task.greeting;
        input.dispatchEvent(new Event("input", { bubbles: true }));
      }
      await sleep(800);
      sendBtn.click();
      return { status: "success", note: "已点击立即沟通并发送定制招呼语" };
    }
  }
  return { status: "success", note: "已点击立即沟通（使用 BOSS 默认开场白）" };
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}
