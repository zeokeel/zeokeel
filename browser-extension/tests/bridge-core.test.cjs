const test = require("node:test");
const assert = require("node:assert/strict");
const crypto = require("node:crypto");
const ZKBridge = require("../src/protocol.js");
const Core = require("../src/bridge-core.js");

// ---------------- 假 chrome / WebSocket ----------------

function makeEnv(opts) {
  const o = opts || {};
  const store = { local: { ...(o.local || {}) }, session: { ...(o.session || {}) } };
  const area = (name) => ({
    get: async (keys) => { const out = {}; for (const k of keys) if (k in store[name]) out[k] = store[name][k]; return out; },
    set: async (obj) => { Object.assign(store[name], JSON.parse(JSON.stringify(obj))); },
    remove: async (keys) => { for (const k of keys) delete store[name][k]; }
  });
  const tabs = new Map(Object.entries(o.tabs || { 7: { id: 7, url: "https://crm.example.com/list", title: "客户列表", active: true } }).map(([k, v]) => [Number(k), v]));
  const commands = []; // [tabId, method, params]
  const attached = new Set();
  const reloaded = [];
  const badges = [];
  let nextTabId = 100;
  const chrome = {
    runtime: { lastError: null, getManifest: () => ({ version: "0.2.0" }) },
    action: { setBadgeText: (b, cb) => { badges.push(b.text); cb && cb(); }, setBadgeBackgroundColor: (_b, cb) => { cb && cb(); } },
    storage: { local: area("local"), session: area("session") },
    tabs: {
      get: (id, cb) => { const t = tabs.get(id); chrome.runtime.lastError = t ? null : { message: "No tab with id" }; cb(t); chrome.runtime.lastError = null; },
      query: (_q, cb) => cb(Array.from(tabs.values())),
      create: (p, cb) => { const t = { id: nextTabId++, url: p.url, title: "新页面" }; tabs.set(t.id, t); cb(t); },
      reload: (id, _p, cb) => { reloaded.push(id); cb && cb(); },
      update: (id, props, cb) => { const t = tabs.get(id); if (t) Object.assign(t, props); cb && cb(t); }
    },
    debugger: {
      attach: (t, _v, cb) => { attached.add(t.tabId); cb(); },
      detach: (t, cb) => { attached.delete(t.tabId); commands.push([t.tabId, "detach"]); cb(); },
      sendCommand: (t, method, params, cb) => {
        commands.push([t.tabId, method, params]);
        if (method === "Runtime.evaluate") return setImmediate(() => cb(o.evalResult || { result: { type: "string", value: "ok" } }));
        if (method === "Page.getFrameTree") return cb({ frameTree: { frame: { id: "MAIN" } } });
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
  const core = Core.create({
    chrome, WebSocket: FakeWS, ZKBridge,
    sha256Hex: async (t) => crypto.createHash("sha256").update(t).digest("hex"),
    deviceInfo: () => ({ name: "Chrome · Linux", browser: "chrome" }),
    // 定时器 unref：心跳/确认超时不阻止测试进程退出。
    setTimeout: (fn, ms) => { const t = setTimeout(fn, ms); t.unref(); return t; },
    setInterval: (fn, ms) => { const t = setInterval(fn, ms); t.unref(); return t; }
  });
  return { core, chrome, store, tabs, commands, attached, reloaded, badges, sockets };
}

const tick = () => new Promise((r) => setImmediate(r));
async function settle(n) { for (let i = 0; i < (n || 5); i++) await tick(); }

const DEVICE = { deviceId: "dev-1", deviceToken: "zbd_secret", bridgeUrl: "wss://paas.example.com/browser/bridge", userName: "张三", host: "paas.example.com" };

async function connected(opts) {
  const env = makeEnv({ ...(opts || {}), local: { bridgeDevice: DEVICE, ...((opts && opts.local) || {}) } });
  await env.core.start();
  const ws = env.sockets[0];
  ws.open();
  ws.deliver({ type: "auth_ok", protocol: 1, sessionId: "s1", blockedHosts: ["bank.example.com", "paas.example.com"] });
  await settle();
  return { ...env, ws };
}

async function evaluate(env, requestId) {
  env.ws.deliver({ type: "evaluate", requestId, tabId: 7, expectedOrigin: "https://crm.example.com", script: "setTimeout(()=>fetch('/api',{method:'POST'}),1000); return 'ok'" });
  await settle(10);
}

function paused(env, requestId, method, url, resourceType, frameId) {
  env.core.onDebuggerEvent({ tabId: 7 }, "Fetch.requestPaused", { requestId, request: { method, url }, resourceType, frameId: frameId || "MAIN" });
}

function fetchResponses(env, id) {
  return env.commands.filter((c) => (c[1] === "Fetch.continueRequest" || c[1] === "Fetch.failRequest") && c[2].requestId === id).map((c) => c[1]);
}

// ---------------- 配对 ----------------

test("手动输入连接码配对：pair 首帧 → paired 保存设备凭据 → auth_ok 已连接；重启后用设备凭据认证", async () => {
  const env = makeEnv();
  await env.core.start();
  assert.equal(env.sockets.length, 0, "未配对时不应自动连接");
  const done = env.core.handlePopupMessage({ type: "pair", code: "abcd efgh", platform: "https://paas.example.com" });
  await settle();
  const ws = env.sockets[0];
  assert.equal(ws.url, "wss://paas.example.com/browser/bridge");
  ws.open();
  assert.deepEqual(ws.sent[0], { type: "pair", protocol: 1, code: "ABCD-EFGH", device: { name: "Chrome · Linux", browser: "chrome", version: "0.2.0" } });
  ws.deliver({ type: "paired", deviceId: "dev-9", deviceToken: "zbd_new", userName: "张三" });
  await settle();
  ws.deliver({ type: "auth_ok", protocol: 1, blockedHosts: [] });
  const res = await done;
  assert.equal(res.ok, true);
  assert.equal(res.status.state, "connected");
  assert.equal(res.status.userName, "张三");
  assert.equal(env.store.local.bridgeDevice.deviceToken, "zbd_new");
  await settle();
  assert.equal(ws.frames("ready").length, 1);

  // Service Worker 重启：用保存的设备凭据自动连接。
  const env2 = makeEnv({ local: env.store.local });
  await env2.core.start();
  env2.sockets[0].open();
  assert.deepEqual(env2.sockets[0].sent[0], { type: "auth", protocol: 1, deviceToken: "zbd_new", version: "0.2.0" });
});

test("平台页面经地址栏传递连接码：徽标提示，员工在弹窗确认后配对；他站伪造的连接码被忽略", async () => {
  const env = makeEnv();
  await env.core.start();
  env.core.onTabUpdated(3, { url: "https://evil.example.com/#zk-pair=ABCD-EFGH&zk-bridge=" + encodeURIComponent("wss://paas.example.com/browser/bridge") }, {});
  assert.equal(env.core.snapshot().pendingPair, null);
  env.core.onTabUpdated(3, { url: "https://paas.example.com/me/browser#zk-pair=WXYZ-2345&zk-bridge=" + encodeURIComponent("wss://paas.example.com/browser/bridge") }, {});
  assert.deepEqual(env.core.snapshot().pendingPair, { code: "WXYZ-2345", host: "paas.example.com" });
  assert.equal(env.badges.at(-1), "连接");
  const done = env.core.handlePopupMessage({ type: "pair" });
  await settle();
  env.sockets[0].open();
  assert.equal(env.sockets[0].sent[0].code, "WXYZ-2345");
  env.sockets[0].deliver({ type: "auth_error", code: "not_authenticated", message: "连接码无效或已过期" });
  const res = await done;
  assert.equal(res.ok, false);
  assert.match(res.error, /连接码无效/);
});

test("设备凭据被平台移除：认证失败后忘记本地凭据并提示", async () => {
  const env = makeEnv({ local: { bridgeDevice: DEVICE } });
  await env.core.start();
  env.sockets[0].open();
  env.sockets[0].deliver({ type: "auth_error", code: "not_authenticated", message: "这台浏览器的连接已被移除" });
  await settle();
  assert.equal(env.store.local.bridgeDevice, undefined);
  const st = env.core.snapshot();
  assert.equal(st.paired, false);
  assert.match(st.lastError, /已被移除/);
});

// ---------------- 保护期（review-sandbox 第 2 项） ----------------

test("脚本结束后延迟发出的写请求仍被拦截：确认请求带原 requestId，平台拒绝则请求失败；不解除调试", async () => {
  const env = await connected();
  await evaluate(env, "r1");
  const result = env.ws.frames("result")[0];
  assert.equal(result.requestId, "r1");
  assert.ok(env.attached.has(7), "脚本结束后仍保持调试（保护期）");
  assert.equal(env.commands.filter((c) => c[1] === "detach").length, 0);
  assert.equal(env.core.snapshot().guardedTabs, 1);
  assert.deepEqual(env.store.session.guardedTabs, [7]);

  // setTimeout 中发出的 POST
  paused(env, "F1", "POST", "https://crm.example.com/api/orders", "XHR");
  const confirm = env.ws.frames("confirm_request")[0];
  assert.equal(confirm.requestId, "r1");
  assert.equal(confirm.method, "POST");
  assert.equal(confirm.scriptSha256.length, 64);
  assert.deepEqual(fetchResponses(env, "F1"), [], "等待确认期间不得放行");
  env.ws.deliver({ type: "confirm_result", approvalId: confirm.approvalId, allow: false });
  await settle();
  assert.deepEqual(fetchResponses(env, "F1"), ["Fetch.failRequest"]);

  // sendBeacon / 跨源 fetch 读取也需确认；普通图片放行；黑名单写请求直接失败。
  paused(env, "F2", "POST", "https://crm.example.com/beacon", "Ping");
  paused(env, "F3", "GET", "https://evil.example.com/leak?d=1", "Fetch");
  paused(env, "F4", "GET", "https://cdn.example.com/logo.png", "Image");
  paused(env, "F5", "POST", "https://bank.example.com/pay", "Fetch");
  assert.equal(env.ws.frames("confirm_request").length, 3);
  assert.deepEqual(fetchResponses(env, "F4"), ["Fetch.continueRequest"]);
  assert.deepEqual(fetchResponses(env, "F5"), ["Fetch.failRequest"]);
  const c2 = env.ws.frames("confirm_request")[1];
  env.ws.deliver({ type: "confirm_result", approvalId: c2.approvalId, allow: true });
  await settle();
  assert.deepEqual(fetchResponses(env, "F2"), ["Fetch.continueRequest"]);
});

test("主框架导航结束保护期：放行导航并解除调试", async () => {
  const env = await connected();
  await evaluate(env, "r1");
  paused(env, "N1", "GET", "https://other.example.com/", "Document", "MAIN");
  await settle();
  assert.deepEqual(fetchResponses(env, "N1"), ["Fetch.continueRequest"]);
  assert.equal(env.attached.has(7), false);
  assert.equal(env.core.snapshot().guardedTabs, 0);
  assert.deepEqual(env.store.session.guardedTabs, []);
});

test("页面刷新（tabs.onUpdated loading）与关闭标签页结束保护期；挂起的确认一并失败", async () => {
  const env = await connected();
  await evaluate(env, "r1");
  paused(env, "F1", "POST", "https://crm.example.com/api", "XHR");
  env.core.onTabUpdated(7, { status: "loading" }, {});
  await settle();
  assert.deepEqual(fetchResponses(env, "F1"), ["Fetch.failRequest"]);
  assert.equal(env.attached.has(7), false);
});

test("断线后旧保护期：需要确认的请求本地拒绝，不发确认", async () => {
  const env = await connected();
  await evaluate(env, "r1");
  env.ws.drop();
  await settle();
  paused(env, "F1", "POST", "https://crm.example.com/api", "XHR");
  paused(env, "F2", "GET", "https://crm.example.com/api", "XHR");
  assert.deepEqual(fetchResponses(env, "F1"), ["Fetch.failRequest"]);
  assert.deepEqual(fetchResponses(env, "F2"), ["Fetch.continueRequest"]);
  assert.equal(env.ws.frames("confirm_request").length, 0);
});

test("员工从提示条取消调试：刷新页面清除脚本残留；Service Worker 重启后刷新上次保护中的页面", async () => {
  const env = await connected();
  await evaluate(env, "r1");
  env.core.onDebuggerDetach({ tabId: 7 }, "canceled_by_user");
  await settle();
  assert.deepEqual(env.reloaded, [7]);
  assert.equal(env.core.snapshot().guardedTabs, 0);

  const env2 = makeEnv({ session: { guardedTabs: [7, 9] } });
  await env2.core.start();
  assert.deepEqual(env2.reloaded, [7, 9]);
  assert.deepEqual(env2.store.session.guardedTabs, []);
});

test("同一标签页再次执行复用保护期（不重复附加调试）；脚本执行中写请求被拒绝则终止脚本", async () => {
  const env = await connected();
  await evaluate(env, "r1");
  await evaluate(env, "r2");
  assert.equal(env.commands.filter((c) => c[1] === "Fetch.enable").length, 1);
  assert.equal(env.ws.frames("result").length, 2);
  paused(env, "F1", "POST", "https://crm.example.com/api", "XHR");
  assert.equal(env.ws.frames("confirm_request")[0].requestId, "r2", "保护期确认使用最近一次脚本");
});

// ---------------- 标签页 ----------------

test("listTabs 只返回允许的网页；openTab 在后台打开并等待加载", async () => {
  const env = await connected({
    tabs: {
      7: { id: 7, url: "https://crm.example.com/list", title: "客户列表", active: true },
      8: { id: 8, url: "chrome://settings", title: "设置" },
      9: { id: 9, url: "https://bank.example.com/", title: "网银" },
      10: { id: 10, url: "https://paas.example.com/me", title: "平台" }
    }
  });
  env.ws.deliver({ type: "listTabs", requestId: "t1" });
  await settle();
  const r = env.ws.frames("tabsResult")[0];
  assert.deepEqual(r.tabs, [{ tabId: 7, url: "https://crm.example.com/list", title: "客户列表", active: true }]);

  env.ws.deliver({ type: "openTab", requestId: "o1", url: "https://erp.example.com/orders" });
  await settle();
  env.core.onTabUpdated(100, { status: "complete" }, { id: 100, url: "https://erp.example.com/orders" });
  await settle();
  const opened = env.ws.frames("tabOpened")[0];
  assert.equal(opened.tab.tabId, 100);
  assert.equal(env.tabs.get(100).autoDiscardable, false, "助理打开的标签页不让浏览器自动丢弃（ADR-506）");
  env.ws.deliver({ type: "openTab", requestId: "o2", url: "https://bank.example.com/" });
  await settle();
  assert.equal(env.ws.frames("error").at(-1).code, "site_forbidden");
});
