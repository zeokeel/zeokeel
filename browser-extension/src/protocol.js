/*
 * BrowserBridge 协议 v1 的纯函数部分。
 * 用 UMD 写法：Service Worker 通过 importScripts 加载，Node 测试通过 require 加载。
 */
(function (root, factory) {
  if (typeof module === "object" && module.exports) {
    module.exports = factory();
  } else {
    root.ZKBridge = factory();
  }
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  const PROTOCOL_VERSION = 1;
  const MAX_SCRIPT_BYTES = 2 * 1024 * 1024;
  const MAX_TIMEOUT_MS = 30000;
  const MAX_REQUEST_ID_LENGTH = 128;
  const MAX_BLOCKED_HOSTS = 1000;
  const MAX_RESULT_BYTES = 1024 * 1024;

  // 硬禁止：浏览器自身页面、本地文件、可执行/可脚本协议。
  const FORBIDDEN_PREFIXES = [
    "chrome://",
    "chrome-extension://",
    "chrome-untrusted://",
    "chrome-search://",
    "devtools://",
    "edge://",
    "view-source:",
    "file://",
    "about:",
    "javascript:",
    "data:",
    "blob:"
  ];

  function hostnameOf(value) {
    const raw = String(value || "").trim().toLowerCase();
    if (!raw) return "";
    let host = raw;
    if (host.startsWith("*.")) host = host.slice(2);
    if (!host || host.includes("://") || host.includes("/") || host.includes("@") || host.includes("?") || host.includes("#") || host.includes(":")) {
      return "";
    }
    try {
      const u = new URL("http://" + host);
      // URL 会归一化 IDN（punycode）与尾点；再去掉所有尾点。
      return u.hostname.toLowerCase().replace(/\.+$/, "");
    } catch (_) {
      return "";
    }
  }

  // 返回 null 表示列表非法（调用方必须拒绝更新，不能清空现有策略）。
  function normalizeBlockedHosts(value) {
    if (!Array.isArray(value)) return null;
    const out = [];
    for (const item of value) {
      if (typeof item !== "string") return null;
      const host = hostnameOf(item);
      if (!host) return null;
      out.push(host);
      if (out.length > MAX_BLOCKED_HOSTS) return null;
    }
    return out;
  }

  function isAllowedUrl(url, blockedHosts) {
    if (typeof url !== "string" || url.trim() === "") return false;
    const trimmed = url.trim();
    const lower = trimmed.toLowerCase();
    for (const prefix of FORBIDDEN_PREFIXES) {
      if (lower.startsWith(prefix)) return false;
    }
    let parsed;
    try {
      parsed = new URL(trimmed);
    } catch (_) {
      return false;
    }
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return false;
    const host = parsed.hostname.toLowerCase().replace(/\.+$/, "");
    if (!host) return false;
    if (Array.isArray(blockedHosts)) {
      for (const raw of blockedHosts) {
        const item = hostnameOf(raw);
        if (!item) continue;
        if (host === item || host.endsWith("." + item)) return false;
      }
    }
    return true;
  }

  function originOf(url) {
    try {
      const u = new URL(url);
      if (u.protocol !== "http:" && u.protocol !== "https:") return "";
      return u.origin;
    } catch (_) {
      return "";
    }
  }

  function validateScript(script) {
    if (typeof script !== "string" || script.length === 0) {
      return "script 必须是非空字符串";
    }
    const bytes = typeof TextEncoder !== "undefined"
      ? new TextEncoder().encode(script).length
      : script.length;
    if (bytes > MAX_SCRIPT_BYTES) {
      return "script 超过 2MB 上限";
    }
    return null;
  }

  function validateRequestId(value) {
    if (typeof value !== "string" || value.length === 0) return "缺少 requestId（必须是非空字符串）";
    if (value.length > MAX_REQUEST_ID_LENGTH) return "requestId 超过 " + MAX_REQUEST_ID_LENGTH + " 字符";
    return null;
  }

  function normalizeOrigin(value) {
    if (typeof value !== "string") return "";
    const trimmed = value.trim().replace(/\/+$/, "");
    const origin = originOf(trimmed);
    return origin && origin === trimmed ? origin : "";
  }

  function validateExpectedOrigin(value) {
    if (typeof value !== "string" || value.trim() === "") return "缺少 expectedOrigin（平台授权的来源）";
    if (!normalizeOrigin(value)) {
      return "expectedOrigin 必须是 http(s) 来源（不带路径），例如 https://crm.example.com";
    }
    return null;
  }

  function validateCommand(msg) {
    if (!msg || typeof msg !== "object" || Array.isArray(msg)) return "消息必须是对象";
    if (typeof msg.type !== "string" || msg.type === "") return "缺少消息类型";
    if (msg.type === "ping" || msg.type === "close") return null;
    if (msg.type === "activeTab") {
      const err = validateRequestId(msg.requestId);
      return err || null;
    }
    if (msg.type === "listTabs") {
      return validateRequestId(msg.requestId) || null;
    }
    if (msg.type === "openTab") {
      const err = validateRequestId(msg.requestId);
      if (err) return err;
      if (typeof msg.url !== "string" || !/^https?:\/\//i.test(msg.url.trim())) return "url 必须是 http/https 网址";
      return null;
    }
    if (msg.type === "pageAction") {
      const err = validateRequestId(msg.requestId);
      if (err) return err;
      if (!Number.isInteger(msg.tabId) || msg.tabId <= 0) return "tabId 必须是正整数（不允许回退到活动标签页）";
      const originErr = validateExpectedOrigin(msg.expectedOrigin);
      if (originErr) return originErr;
      return pageActions().validateArgs(msg.action, msg.args, msg.digest);
    }
    if (msg.type !== "evaluate") return "未知消息类型: " + msg.type;
    const err = validateRequestId(msg.requestId);
    if (err) return err;
    const scriptErr = validateScript(msg.script);
    if (scriptErr) return scriptErr;
    if (!Number.isInteger(msg.tabId) || msg.tabId <= 0) return "tabId 必须是正整数（不允许回退到活动标签页）";
    const originErr = validateExpectedOrigin(msg.expectedOrigin);
    if (originErr) return originErr;
    if (msg.timeoutMs !== undefined && msg.timeoutMs !== null) {
      const t = Number(msg.timeoutMs);
      if (!Number.isFinite(t) || t <= 0 || t > MAX_TIMEOUT_MS) return "timeoutMs 必须在 1–30000 之间";
    }
    return null;
  }

  // pageActions 返回结构化页面动作模块（Service Worker 中为全局 ZKPage，Node 中 require）。
  function pageActions() {
    if (typeof globalThis !== "undefined" && globalThis.ZKPage) return globalThis.ZKPage;
    return require("./page-actions.js");
  }

  function clampTimeout(value) {
    const n = Number(value);
    if (!Number.isFinite(n) || n <= 0) return MAX_TIMEOUT_MS;
    return Math.min(Math.round(n), MAX_TIMEOUT_MS);
  }

  function buildAuthMessage(token, version) {
    return JSON.stringify({
      type: "auth",
      protocol: PROTOCOL_VERSION,
      token: typeof token === "string" ? token : "",
      version: typeof version === "string" ? version : ""
    });
  }

  // ---- 长期配对（ADR-191） ----
  const PAIR_CODE_RE = /^[ABCDEFGHJKMNPQRSTUVWXYZ23456789]{4}-[ABCDEFGHJKMNPQRSTUVWXYZ23456789]{4}$/;

  function normalizePairCode(value) {
    const raw = String(value || "").toUpperCase().replace(/[^A-Z0-9]/g, "");
    if (raw.length !== 8) return "";
    const code = raw.slice(0, 4) + "-" + raw.slice(4);
    return PAIR_CODE_RE.test(code) ? code : "";
  }

  // bridgeUrlFromPlatform 把员工输入的平台地址（https://host[:port]，可省略协议）换算为 wss://host/browser/bridge。
  function bridgeUrlFromPlatform(value) {
    let raw = String(value || "").trim();
    if (!raw) return "";
    if (!/^[a-z]+:\/\//i.test(raw)) raw = "https://" + raw;
    let u;
    try { u = new URL(raw); } catch (_) { return ""; }
    if (u.protocol !== "https:" || u.username || u.password || !u.hostname) return "";
    return "wss://" + u.host + "/browser/bridge";
  }

  // parsePairHash 解析平台 /me/browser 页面写入地址栏的 #zk-pair=<code>&zk-bridge=<wss 地址>；
  // 桥地址必须是 wss 且与页面同主机（防止任意网页把插件引到别的平台）。
  function parsePairHash(pageUrl) {
    let u;
    try { u = new URL(String(pageUrl || "")); } catch (_) { return null; }
    if ((u.protocol !== "https:" && u.protocol !== "http:") || !u.hash || u.hash.indexOf("zk-pair=") < 0) return null;
    const params = new URLSearchParams(u.hash.slice(1));
    const code = normalizePairCode(params.get("zk-pair"));
    const bridge = params.get("zk-bridge") || "";
    if (!code || code !== String(params.get("zk-pair") || "").trim().toUpperCase()) return null;
    let b;
    try { b = new URL(bridge); } catch (_) { return null; }
    if (b.protocol !== "wss:" || b.username || b.password || b.hostname.toLowerCase() !== u.hostname.toLowerCase()) return null;
    return { code, bridgeUrl: b.toString(), host: u.hostname.toLowerCase() };
  }

  function buildPairMessage(code, device, replaces) {
    const d = device || {};
    const msg = {
      type: "pair", protocol: PROTOCOL_VERSION, code: String(code || ""),
      device: { name: String(d.name || ""), browser: d.browser === "edge" ? "edge" : "chrome", version: String(d.version || "") }
    };
    if (replaces) msg.replaces = String(replaces);
    return JSON.stringify(msg);
  }

  function buildDeviceAuthMessage(deviceToken, version) {
    return JSON.stringify({ type: "auth", protocol: PROTOCOL_VERSION, deviceToken: String(deviceToken || ""), version: String(version || "") });
  }

  // ---- 请求拦截判定（ADR-192 保护期） ----
  // phase: "script"（脚本执行中）| "guard"（脚本已结束，保护期内）；stale: 保护期属于已断开的连接。
  // 返回 allow | confirm | fail | abort（终止当前脚本并阻断）| allow_end（放行并结束保护期：主框架导航）。
  const GUARD_CONFIRM_READ_TYPES = { Fetch: true, XHR: true, EventSource: true, WebSocket: true, Ping: true, Other: true };

  function decideRequest(o) {
    const method = String(o.method || "GET").toUpperCase();
    const url = String(o.url || "");
    const isRead = method === "GET" || method === "HEAD" || method === "OPTIONS";
    const crossOrigin = originOf(url) !== o.expectedOrigin;
    const allowed = isAllowedUrl(url, o.blockedHosts);
    if (o.resourceType === "Document" && isRead) {
      if (o.phase === "script") return (!allowed || crossOrigin) && o.mainFrame ? "abort" : (!allowed || crossOrigin ? "fail" : "allow");
      return o.mainFrame ? "allow_end" : (allowed ? "allow" : "fail");
    }
    let needConfirm;
    if (o.phase === "script") {
      needConfirm = !isRead || crossOrigin;
    } else {
      needConfirm = !isRead || (crossOrigin && GUARD_CONFIRM_READ_TYPES[o.resourceType] === true);
    }
    if (!needConfirm) return "allow";
    if (!allowed) return "fail";
    if (o.stale) return "fail";
    return "confirm";
  }

  return {
    normalizePairCode,
    bridgeUrlFromPlatform,
    parsePairHash,
    buildPairMessage,
    buildDeviceAuthMessage,
    decideRequest,
    PROTOCOL_VERSION,
    MAX_SCRIPT_BYTES,
    MAX_TIMEOUT_MS,
    MAX_REQUEST_ID_LENGTH,
    MAX_RESULT_BYTES,
    isAllowedUrl,
    originOf,
    normalizeOrigin,
    normalizeBlockedHosts,
    validateScript,
    validateCommand,
    clampTimeout,
    buildAuthMessage
  };
});
