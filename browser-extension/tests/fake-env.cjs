// 测试用的假 chrome / WebSocket（结构化页面动作的单测共用；不以 .test.cjs 结尾，不会被当作测试文件执行）。
const crypto = require("node:crypto");
const ZKBridge = require("../src/protocol.js");
const ZKPage = require("../src/page-actions.js");
const Core = require("../src/bridge-core.js");

// pageOp 从 Runtime.evaluate 的表达式里取出页面操作（表达式形如 `(<页面库>)(<JSON>)`）。
function pageOp(expression) {
  const i = String(expression).lastIndexOf(ZKPage.OP_MARK);
  if (i < 0) return null;
  return JSON.parse(String(expression).slice(i + ZKPage.OP_MARK.length, -1));
}

// makeEnv 构造一个已注入假依赖的核心。opts.page(op, tabId) 模拟页面库在隔离环境中的返回值。
function makeEnv(opts) {
  const o = opts || {};
  const store = { local: { ...(o.local || {}) }, session: { ...(o.session || {}) } };
  const area = (name) => ({
    get: async (keys) => { const out = {}; for (const k of keys) if (k in store[name]) out[k] = store[name][k]; return out; },
    set: async (obj) => { Object.assign(store[name], JSON.parse(JSON.stringify(obj))); },
    remove: async (keys) => { for (const k of keys) delete store[name][k]; }
  });
  const tabs = new Map(Object.entries(o.tabs || { 7: { id: 7, url: "https://crm.example.com/list", title: "客户列表", active: true, status: "complete" } }).map(([k, v]) => [Number(k), v]));
  const commands = []; // [tabId, method, params]
  const attached = new Set();
  const attachCalls = [];
  const reloaded = [];
  const removed = [];
  const wentBack = [];
  const badges = [];
  const created = [];
  // 标签组（chrome.tabGroups）：groupId -> { id, windowId, title, color, collapsed }；tabs 的 groupId 随之更新。
  const groups = new Map();
  const groupCalls = [];
  let nextGroupId = 900;
  let nextTabId = 100;
  let worldSeq = 0;
  const chrome = {
    runtime: { lastError: null, getManifest: () => ({ version: "0.3.0" }) },
    action: { setBadgeText: (b, cb) => { badges.push(b.text); cb && cb(); }, setBadgeBackgroundColor: (_b, cb) => { cb && cb(); } },
    storage: {
      local: area("local"), session: area("session"),
      ...(o.managed !== undefined ? { managed: { get: async (keys) => { if (o.managed instanceof Error) throw o.managed; const out = {}; for (const k of keys) if (k in o.managed) out[k] = o.managed[k]; return out; } } } : {})
    },
    ...(o.noGroups ? {} : {
      tabGroups: {
        get: (id, cb) => { const g = groups.get(id); chrome.runtime.lastError = g ? null : { message: "No group with id: " + id }; cb(g); chrome.runtime.lastError = null; },
        update: (id, props, cb) => { groupCalls.push(["update", id, props]); const g = groups.get(id); if (g) Object.assign(g, props); cb && cb(g); }
      }
    }),
    tabs: {
      get: (id, cb) => { const t = tabs.get(id); chrome.runtime.lastError = t ? null : { message: "No tab with id: " + id }; cb(t); chrome.runtime.lastError = null; },
      query: (_q, cb) => cb(Array.from(tabs.values())),
      create: (p, cb) => { const t = { id: nextTabId++, url: p.url, title: "新页面", status: "complete", windowId: 1, groupId: -1 }; tabs.set(t.id, t); created.push(p); cb(t); },
      group: (opts, cb) => {
        groupCalls.push(["group", opts]);
        let gid = opts.groupId;
        if (gid === undefined) { gid = nextGroupId++; groups.set(gid, { id: gid, windowId: (opts.createProperties && opts.createProperties.windowId) || 1, title: "", color: "grey", collapsed: false }); }
        else if (!groups.has(gid)) { chrome.runtime.lastError = { message: "No group with id: " + gid }; cb(); chrome.runtime.lastError = null; return; }
        for (const id of opts.tabIds) { const t = tabs.get(id); if (t) t.groupId = gid; }
        cb(gid);
      },
      reload: (id, _p, cb) => {
        reloaded.push(id);
        const t = tabs.get(id);
        if (t) { t.discarded = false; if (o.reloadUrl) t.url = o.reloadUrl; } // 重新加载后可能跳到别的网站（如会话过期转到登录页）
        if (o.onReload) o.onReload(id);
        cb && cb();
      },
      update: (id, props, cb) => { const t = tabs.get(id); if (t) Object.assign(t, props); cb && cb(t); },
      remove: (id, cb) => { removed.push(id); tabs.delete(id); cb && cb(); },
      goBack: (id, cb) => {
        wentBack.push(id);
        const t = tabs.get(id);
        if (o.noHistory) { chrome.runtime.lastError = { message: "Cannot find a next page in history." }; cb(); chrome.runtime.lastError = null; return; }
        if (t) t.url = o.backUrl || "https://crm.example.com/home";
        cb();
      }
    },
    debugger: {
      attach: (t, _v, cb) => {
        attachCalls.push(t.tabId);
        if (o.attachError) { chrome.runtime.lastError = { message: o.attachError }; cb(); chrome.runtime.lastError = null; return; }
        attached.add(t.tabId); cb();
      },
      detach: (t, cb) => { attached.delete(t.tabId); commands.push([t.tabId, "detach"]); cb(); },
      sendCommand: (t, method, params, cb) => {
        commands.push([t.tabId, method, params]);
        if (!attached.has(t.tabId)) {
          chrome.runtime.lastError = { message: "Debugger is not attached to the tab with id: " + t.tabId };
          cb(); chrome.runtime.lastError = null; return;
        }
        if (o.hang && o.hang(t.tabId, method, params)) return; // 模拟休眠标签页：命令永远没有回应
        if (o.onCommand) {
          const r = o.onCommand(t.tabId, method, params);
          if (r !== undefined) return setImmediate(() => cb(r));
        }
        if (method === "Runtime.evaluate" && params.contextId) {
          const op = pageOp(params.expression);
          if (!op) return setImmediate(() => cb({ result: { type: "number", value: 1 } })); // 唤醒探测（ADR-506）
          const value = o.page ? o.page(op, t.tabId) : {};
          return setImmediate(() => cb({ result: { type: "object", value } }));
        }
        if (method === "Runtime.evaluate") return setImmediate(() => cb(o.evalResult || { result: { type: "string", value: "ok" } }));
        if (method === "Page.getFrameTree") return cb({ frameTree: { frame: { id: "MAIN" } } });
        if (method === "Page.createIsolatedWorld") return cb({ executionContextId: 500 + (++worldSeq) });
        if (method === "Page.getLayoutMetrics") return cb({ cssVisualViewport: { pageX: 0, pageY: 0, clientWidth: 1280, clientHeight: 800 }, cssContentSize: { width: 1280, height: 3000 } });
        if (method === "Page.captureScreenshot") return cb({ data: o.screenshotData || fakeJpegBase64(1280, 800) });
        cb({});
      }
    }
  };
  const sockets = [];
  class FakeWS {
    constructor(url) { this.url = url; this.readyState = 0; this.sent = []; sockets.push(this); }
    send(s) { this.sent.push(JSON.parse(s)); }
    close() { this.readyState = 3; }
    open() { this.readyState = 1; this.onopen && this.onopen(); }
    deliver(obj) { this.onmessage && this.onmessage({ data: JSON.stringify(obj) }); }
    drop() { this.readyState = 3; this.onclose && this.onclose({ reason: "" }); }
    frames(type) { return this.sent.filter((m) => m.type === type); }
  }
  FakeWS.OPEN = 1; FakeWS.CONNECTING = 0;
  const timers = [];
  const core = Core.create({
    chrome, WebSocket: FakeWS, ZKBridge, ZKPage,
    sha256Hex: async (t) => crypto.createHash("sha256").update(t).digest("hex"),
    deviceInfo: () => ({ name: "Chrome · Linux", browser: "chrome" }),
    sleep: o.sleep || (() => new Promise((r) => setImmediate(r))),
    setTimeout: (fn, ms) => { const t = setTimeout(fn, typeof o.fastTimers === "function" ? o.fastTimers(ms) : o.fastTimers ? Math.min(ms, 5) : ms); t.unref(); timers.push(t); return t; },
    setInterval: (fn, ms) => { const t = setInterval(fn, ms); t.unref(); return t; }
  });
  return { core, chrome, store, tabs, commands, attached, attachCalls, reloaded, removed, wentBack, sockets, badges, groups, groupCalls, created };
}

// fakeJpegBase64 生成只含 SOI + SOF0 的最小 JPEG 头（足够让插件读出宽高）。
function fakeJpegBase64(w, h, padBytes) {
  const sof = Buffer.from([0xff, 0xd8, 0xff, 0xc0, 0x00, 0x11, 0x08, (h >> 8) & 0xff, h & 0xff, (w >> 8) & 0xff, w & 0xff, 0x03, 1, 0x22, 0, 2, 0x11, 1, 3, 0x11, 1, 0xff, 0xd9]);
  return Buffer.concat([sof, Buffer.alloc(padBytes || 0)]).toString("base64");
}

const tick = () => new Promise((r) => setImmediate(r));
async function settle(n) { for (let i = 0; i < (n || 5); i++) await tick(); }

const DEVICE = { deviceId: "dev-1", deviceToken: "zbd_secret", bridgeUrl: "wss://paas.example.com/browser/bridge", userName: "张三", host: "paas.example.com" };

async function connected(opts) {
  const env = makeEnv({ ...(opts || {}), local: { bridgeDevice: DEVICE, ...((opts && opts.local) || {}) } });
  await env.core.start();
  const ws = env.sockets[0];
  ws.open();
  ws.deliver({ type: "auth_ok", protocol: 1, sessionId: "s1", blockedHosts: ["bank.example.com", "paas.example.com"], ...((opts && opts.authExtra) || {}) });
  await settle();
  return { ...env, ws };
}

// waitFrame 等待某类帧出现（requestId 匹配），最多 n 轮事件循环。
async function waitFrame(env, requestId, n) {
  for (let i = 0; i < (n || 200); i++) {
    const f = env.ws.sent.find((m) => m.requestId === requestId && (m.type === "pageActionResult" || m.type === "error"));
    if (f) return f;
    await new Promise((r) => setTimeout(r, 1));
  }
  throw new Error("等待 " + requestId + " 的结果超时");
}

module.exports = { makeEnv, connected, settle, tick, waitFrame, pageOp, fakeJpegBase64, DEVICE };
