// 端到端：插件核心经真实 Chromium 的 CDP 操作本地测试页（打开 → 读取 → 输入 → 选择 → 点击（提交请求逐次确认）→ 等待 → 截图）。
// 只把 chrome.tabs / chrome.debugger 换成 Playwright 驱动的 Chromium（CDP 会话），页面库、按键、鼠标事件、截图与请求拦截都是真实执行。
// 本机没有 Playwright 或 Chromium 时跳过（test/e2e/playwright 下 pnpm install 并安装浏览器后可运行）。
const test = require("node:test");
const assert = require("node:assert/strict");
const http = require("node:http");
const path = require("node:path");
const crypto = require("node:crypto");
const ZKBridge = require("../src/protocol.js");
const ZKPage = require("../src/page-actions.js");
const Core = require("../src/bridge-core.js");

function loadChromium() {
  try {
    const pw = require(path.join(__dirname, "../../test/e2e/playwright/node_modules/@playwright/test"));
    return pw.chromium;
  } catch (_) {
    return null;
  }
}

const PAGE = `<!doctype html><html><head><meta charset="utf-8"><title>客户登记</title>
<style>body{font-family:sans-serif;margin:24px} .spacer{height:1600px}</style></head><body>
<h1>客户登记</h1>
<form id="f" onsubmit="return false">
  <label for="name">客户名称</label><input id="name" placeholder="请输入">
  <label for="city">城市</label><select id="city"><option value="">请选择</option><option value="bj">北京</option><option value="sh">上海</option></select>
  <button id="save" type="button">提交</button>
</form>
<p id="status">未保存</p>
<div class="spacer"></div><p>页面底部</p>
<script>
  document.getElementById("save").addEventListener("click", async () => {
    const body = JSON.stringify({ name: document.getElementById("name").value, city: document.getElementById("city").value });
    try {
      const r = await fetch("/api/save", { method: "POST", headers: { "content-type": "application/json" }, body });
      document.getElementById("status").textContent = r.ok ? "保存成功：" + document.getElementById("name").value : "保存失败";
    } catch (e) {
      document.getElementById("status").textContent = "保存被拦截";
    }
  });
</script></body></html>`;

function startServer() {
  const posts = [];
  const server = http.createServer((req, res) => {
    if (req.method === "POST" && req.url === "/api/save") {
      let data = "";
      req.on("data", (c) => { data += c; });
      req.on("end", () => { posts.push(JSON.parse(data)); res.writeHead(200, { "content-type": "application/json" }); res.end("{}"); });
      return;
    }
    res.writeHead(200, { "content-type": "text/html; charset=utf-8" });
    res.end(PAGE);
  });
  return new Promise((resolve) => server.listen(0, "127.0.0.1", () => resolve({ server, posts, origin: "http://127.0.0.1:" + server.address().port })));
}

// makeChromeShim 用 Playwright 的页面与 CDP 会话实现插件用到的 chrome.tabs / chrome.debugger 子集。
function makeChromeShim(context, getCore) {
  const pages = new Map(); // tabId -> page
  const sessions = new Map(); // tabId -> CDPSession
  let nextId = 1;
  const chrome = {
    runtime: { lastError: null, getManifest: () => ({ version: "0.3.0" }) },
    action: { setBadgeText: (_b, cb) => cb && cb(), setBadgeBackgroundColor: (_b, cb) => cb && cb() },
    storage: (() => {
      const mk = () => { const s = {}; return { get: async (keys) => { const o = {}; for (const k of keys) if (k in s) o[k] = s[k]; return o; }, set: async (o) => { Object.assign(s, o); }, remove: async (keys) => { for (const k of keys) delete s[k]; } }; };
      return { local: mk(), session: mk() };
    })(),
    tabs: {},
    debugger: {}
  };
  const done = (cb, err, value) => {
    chrome.runtime.lastError = err ? { message: String(err.message || err) } : null;
    try { cb(value); } finally { chrome.runtime.lastError = null; }
  };
  const info = async (id) => {
    const p = pages.get(id);
    if (!p || p.isClosed()) throw new Error("No tab with id: " + id);
    return { id, url: p.url(), title: await p.title(), status: "complete", active: true };
  };
  chrome.tabs.get = (id, cb) => { info(id).then((t) => done(cb, null, t), (e) => done(cb, e)); };
  chrome.tabs.query = (_q, cb) => { Promise.all(Array.from(pages.keys()).map(info)).then((l) => cb(l)); };
  chrome.tabs.create = (p, cb) => {
    (async () => {
      const page = await context.newPage();
      const id = nextId++;
      pages.set(id, page);
      await page.goto(p.url);
      return { id, url: p.url, title: await page.title() };
    })().then((t) => { done(cb, null, t); setTimeout(() => getCore().onTabUpdated(t.id, { status: "complete" }, t), 50); }, (e) => done(cb, e));
  };
  chrome.tabs.reload = (id, _p, cb) => { pages.get(id).reload().then(() => cb && done(cb)); };
  chrome.tabs.remove = (id, cb) => { pages.get(id).close().then(() => { pages.delete(id); done(cb); }); };
  chrome.tabs.goBack = (id, cb) => { pages.get(id).goBack().then((r) => done(cb, r ? null : new Error("Cannot find a next page in history."))); };
  chrome.debugger.attach = (t, _v, cb) => {
    (async () => {
      if (sessions.has(t.tabId)) throw new Error("Another debugger is already attached to the tab with id: " + t.tabId);
      const s = await context.newCDPSession(pages.get(t.tabId));
      s.on("Fetch.requestPaused", (params) => getCore().onDebuggerEvent({ tabId: t.tabId }, "Fetch.requestPaused", params));
      s.on("Runtime.bindingCalled", (params) => getCore().onDebuggerEvent({ tabId: t.tabId }, "Runtime.bindingCalled", params));
      sessions.set(t.tabId, s);
    })().then(() => done(cb), (e) => done(cb, e));
  };
  chrome.debugger.detach = (t, cb) => {
    const s = sessions.get(t.tabId);
    sessions.delete(t.tabId);
    (s ? s.detach().catch(() => {}) : Promise.resolve()).then(() => done(cb));
  };
  chrome.debugger.sendCommand = (t, method, params, cb) => {
    const s = sessions.get(t.tabId);
    if (!s) return done(cb, new Error("Debugger is not attached to the tab with id: " + t.tabId));
    s.send(method, params || {}).then((r) => done(cb, null, r), (e) => done(cb, e));
  };
  return { chrome, pages, sessions, addPage: (page) => { const id = nextId++; pages.set(id, page); return id; } };
}

const chromium = loadChromium();

test("真实 Chromium：打开本地测试页 → 读取 → 输入 → 选择 → 点击提交（逐次确认）→ 等待 → 截图", { skip: chromium ? false : "未安装 Playwright（test/e2e/playwright）", timeout: 120000 }, async (t) => {
  let browser;
  try {
    browser = await chromium.launch({ headless: true });
  } catch (err) {
    t.skip("无法启动 Chromium：" + String(err.message).split("\n")[0]);
    return;
  }
  const srv = await startServer();
  try {
    const context = await browser.newContext({ viewport: { width: 1280, height: 800 }, deviceScaleFactor: 2 });
    let core;
    const shim = makeChromeShim(context, () => core);
    const sent = [];
    class WS {
      constructor() { this.readyState = 0; WS.last = this; setImmediate(() => { this.readyState = 1; this.onopen && this.onopen(); }); }
      send(s) { sent.push(JSON.parse(s)); }
      close() { this.readyState = 3; }
    }
    WS.OPEN = 1; WS.CONNECTING = 0;
    core = Core.create({
      chrome: shim.chrome, WebSocket: WS, ZKBridge, ZKPage,
      sha256Hex: async (s) => crypto.createHash("sha256").update(s).digest("hex"),
      setTimeout: (fn, ms) => { const h = setTimeout(fn, ms); h.unref(); return h; },
      setInterval: (fn, ms) => { const h = setInterval(fn, ms); h.unref(); return h; }
    });
    await shim.chrome.storage.local.set({ bridgeDevice: { deviceId: "d", deviceToken: "zbd_x", bridgeUrl: "wss://paas.example.com/browser/bridge", userName: "张三", host: "paas.example.com" } });
    await core.start();
    await new Promise((r) => setTimeout(r, 20));
    const deliver = (m) => WS.last.onmessage({ data: JSON.stringify(m) });
    deliver({ type: "auth_ok", protocol: 1, blockedHosts: ["paas.example.com"] });
    await new Promise((r) => setTimeout(r, 50));

    const waitFor = async (pred, ms) => {
      const end = Date.now() + (ms || 20000);
      for (;;) {
        const f = sent.find(pred);
        if (f) return f;
        if (Date.now() > end) throw new Error("等待插件消息超时：" + JSON.stringify(sent.slice(-3)));
        await new Promise((r) => setTimeout(r, 10));
      }
    };
    let n = 0;
    const act = async (tabId, action, args, extra) => {
      const requestId = "e2e-" + (++n);
      deliver({ type: "pageAction", requestId, tabId, expectedOrigin: srv.origin, action, args: args || {}, ...(extra || {}) });
      return waitFor((m) => m.requestId === requestId && (m.type === "pageActionResult" || m.type === "error"), 30000);
    };
    const digest = crypto.createHash("sha256").update("e2e").digest("hex");

    // 打开（openTab）
    deliver({ type: "openTab", requestId: "open-1", url: srv.origin + "/form" });
    const opened = await waitFor((m) => m.type === "tabOpened" && m.requestId === "open-1");
    const tabId = opened.tab.tabId;
    const page = shim.pages.get(tabId);

    // 读取（outline）：带元素引用；页面脚本看不到引用表（隔离环境）
    const outline = await act(tabId, "read", { mode: "outline" });
    assert.equal(outline.ok, true, JSON.stringify(outline));
    const els = outline.data.elements;
    const byName = (role, name) => els.find((e) => e.role === role && e.name === name);
    const nameBox = byName("textbox", "客户名称");
    const city = byName("combobox", "城市");
    const save = byName("button", "提交");
    assert.ok(nameBox && city && save, JSON.stringify(els));
    assert.ok(els.some((e) => e.role === "heading" && e.name === "客户登记"));
    assert.equal(await page.evaluate(() => typeof window.__zk), "undefined", "页面脚本不能访问隔离环境中的引用表");

    // 输入、选择
    const typed = await act(tabId, "type", { ref: nameBox.ref, text: "张三 Co." }, { digest });
    assert.equal(typed.ok, true, JSON.stringify(typed));
    assert.equal(typed.data.value, "张三 Co.");
    assert.equal(await page.inputValue("#name"), "张三 Co.");
    const sel = await act(tabId, "select", { ref: city.ref, value: "上海" }, { digest });
    assert.equal(sel.ok, true, JSON.stringify(sel));
    assert.equal(await page.inputValue("#city"), "sh");

    // 点击提交：POST 被拦截并请求确认；允许后才发出
    const clickId = "e2e-" + (++n);
    deliver({ type: "pageAction", requestId: clickId, tabId, expectedOrigin: srv.origin, action: "click", args: { ref: save.ref }, digest });
    const confirm = await waitFor((m) => m.type === "confirm_request" && m.requestId === clickId);
    assert.equal(confirm.method, "POST");
    assert.equal(confirm.scriptSha256, digest);
    assert.equal(srv.posts.length, 0, "确认前请求不得发出");
    deliver({ type: "confirm_result", approvalId: confirm.approvalId, allow: true });
    const clicked = await waitFor((m) => m.requestId === clickId && (m.type === "pageActionResult" || m.type === "error"));
    assert.equal(clicked.ok, true, JSON.stringify(clicked));
    assert.deepEqual(clicked.data.confirmations.map((c) => c.allow), [true]);
    assert.deepEqual(srv.posts, [{ name: "张三 Co.", city: "sh" }]);

    // 等待文字出现
    const waited = await act(tabId, "wait", { for: "text", text: "保存成功", timeoutMs: 10000 });
    assert.equal(waited.ok, true, JSON.stringify(waited));

    // 再次点击并拒绝：请求不发出
    const click2 = "e2e-" + (++n);
    deliver({ type: "pageAction", requestId: click2, tabId, expectedOrigin: srv.origin, action: "click", args: { ref: save.ref }, digest });
    const confirm2 = await waitFor((m) => m.type === "confirm_request" && m.requestId === click2);
    deliver({ type: "confirm_result", approvalId: confirm2.approvalId, allow: false });
    const denied = await waitFor((m) => m.requestId === click2 && (m.type === "pageActionResult" || m.type === "error"));
    assert.deepEqual(denied.data.confirmations.map((c) => c.allow), [false]);
    assert.equal(srv.posts.length, 1);
    await act(tabId, "wait", { for: "text", text: "保存被拦截", timeoutMs: 10000 });

    // 按键、滚动
    const pressed = await act(tabId, "press", { ref: nameBox.ref, key: "End" }, { digest });
    assert.equal(pressed.ok, true, JSON.stringify(pressed));
    const scrolled = await act(tabId, "scroll", { direction: "down" });
    assert.equal(scrolled.ok, true, JSON.stringify(scrolled));
    assert.ok(scrolled.data.y > 0, "滚轮应让页面向下滚动: " + JSON.stringify(scrolled.data));

    // 截图：JPEG，长边 ≤ 1600（设备像素比 2 时仍按 CSS 像素输出）
    const shot = await act(tabId, "screenshot", {});
    assert.equal(shot.ok, true, JSON.stringify(shot).slice(0, 300));
    const bytes = Buffer.from(shot.data.data, "base64");
    assert.equal(bytes[0], 0xff);
    assert.equal(bytes[1], 0xd8);
    assert.ok(Math.max(shot.data.width, shot.data.height) <= 1600, shot.data.width + "x" + shot.data.height);
    assert.equal(shot.data.width, 1280, "视口 1280 CSS 像素不缩放");
    assert.ok(bytes.length <= ZKPage.MAX_SCREENSHOT_BYTES);

    // 读取文字
    const text = await act(tabId, "read", { mode: "text" });
    assert.match(text.data.text, /保存被拦截/);

    // 员工自己打开的标签页不能关闭；助理打开的可以
    const own = shim.addPage(await context.newPage());
    await shim.pages.get(own).goto(srv.origin + "/own");
    const refuse = await act(own, "close", {});
    assert.equal(refuse.code, "site_forbidden");
    const closed = await act(tabId, "close", {});
    assert.equal(closed.ok, true, JSON.stringify(closed));
    assert.equal(page.isClosed(), true);
  } finally {
    await browser.close();
    srv.server.close();
  }
});

// 页内横幅（第 21.10.5 节，ADR-475）：closed Shadow DOM、顶层显示、页面移除后恢复、页面伪造点击无效；员工真实点击「停止」中止动作并通知平台。
test("真实 Chromium：页内横幅与「停止」", { skip: chromium ? false : "未安装 Playwright（test/e2e/playwright）", timeout: 120000 }, async (t) => {
  let browser;
  try {
    browser = await chromium.launch({ headless: true });
  } catch (err) {
    t.skip("无法启动 Chromium：" + String(err.message).split("\n")[0]);
    return;
  }
  const srv = await startServer();
  try {
    const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    let core;
    const shim = makeChromeShim(context, () => core);
    const sent = [];
    class WS {
      constructor() { this.readyState = 0; WS.last = this; setImmediate(() => { this.readyState = 1; this.onopen && this.onopen(); }); }
      send(s) { sent.push(JSON.parse(s)); }
      close() { this.readyState = 3; }
    }
    WS.OPEN = 1; WS.CONNECTING = 0;
    core = Core.create({
      chrome: shim.chrome, WebSocket: WS, ZKBridge, ZKPage,
      sha256Hex: async (s) => crypto.createHash("sha256").update(s).digest("hex"),
      setTimeout: (fn, ms) => { const h = setTimeout(fn, ms); h.unref(); return h; },
      setInterval: (fn, ms) => { const h = setInterval(fn, ms); h.unref(); return h; }
    });
    await shim.chrome.storage.local.set({ bridgeDevice: { deviceId: "d", deviceToken: "zbd_x", bridgeUrl: "wss://paas.example.com/browser/bridge", userName: "张三", host: "paas.example.com" } });
    await core.start();
    await new Promise((r) => setTimeout(r, 20));
    const deliver = (m) => WS.last.onmessage({ data: JSON.stringify(m) });
    deliver({ type: "auth_ok", protocol: 1, blockedHosts: ["paas.example.com"], assistantName: "小智助理", features: ["user_stop"] });
    await new Promise((r) => setTimeout(r, 50));
    const waitFor = async (pred, ms) => {
      const end = Date.now() + (ms || 20000);
      for (;;) {
        const f = sent.find(pred);
        if (f) return f;
        if (Date.now() > end) throw new Error("等待插件消息超时：" + JSON.stringify(sent.slice(-3)));
        await new Promise((r) => setTimeout(r, 10));
      }
    };
    deliver({ type: "openTab", requestId: "open-b", url: srv.origin + "/form" });
    const opened = await waitFor((m) => m.type === "tabOpened" && m.requestId === "open-b");
    const tabId = opened.tab.tabId;
    const page = shim.pages.get(tabId);

    // 一个长时间等待的动作：横幅在动作期间显示
    deliver({ type: "pageAction", requestId: "wait-b", tabId, expectedOrigin: srv.origin, action: "wait", args: { for: "text", text: "永远不会出现", timeoutMs: 30000 } });
    await page.waitForFunction(() => document.querySelector("zk-agent-banner") !== null, null, { timeout: 10000 });
    const info = await page.evaluate(() => {
      const host = document.querySelector("zk-agent-banner");
      return { shadow: host.shadowRoot, top: host.matches(":popover-open"), inBody: document.body.contains(host), text: document.body.innerText.includes("正在操作") };
    });
    assert.equal(info.shadow, null, "页面脚本拿不到 closed Shadow DOM");
    assert.equal(info.top, true, "横幅在顶层显示");
    assert.equal(info.inBody, false, "横幅不在 <body> 内（读取页面时不包含）");
    assert.equal(info.text, false);

    // 页面移除横幅：立即恢复
    await page.evaluate(() => document.querySelector("zk-agent-banner").remove());
    await page.waitForFunction(() => document.querySelector("zk-agent-banner") !== null, null, { timeout: 3000 });
    // 页面伪造点击：无效
    await page.evaluate(() => document.querySelector("zk-agent-banner").dispatchEvent(new MouseEvent("click", { bubbles: true, composed: true })));
    await new Promise((r) => setTimeout(r, 200));
    assert.equal(sent.filter((m) => m.type === "user_stop").length, 0);

    // 找到 closed Shadow DOM 里的「停止」按钮位置（测试用独立 CDP 会话穿透，页面脚本做不到）
    const probe = await context.newCDPSession(page);
    const doc = await probe.send("DOM.getDocument", { depth: -1, pierce: true });
    const find = (n) => {
      if (n.nodeName === "BUTTON" && (n.attributes || []).join(" ").includes("stop")) return n;
      for (const c of [...(n.children || []), ...(n.shadowRoots || [])]) { const r = find(c); if (r) return r; }
      return null;
    };
    const btn = find(doc.root);
    assert.ok(btn, "横幅里应有「停止」按钮");
    // v3 浮动控制条（ADR-554）：居中、白底、12px 圆角；停止按钮 8px 圆角 / 28px 高，不再是整行黑色调试条。
    await probe.send("DOM.enable");
    await probe.send("CSS.enable");
    const findClass = (n, cls) => {
      if (n.nodeName === "DIV" && (n.attributes || []).join(" ").includes(cls)) return n;
      for (const c of [...(n.children || []), ...(n.shadowRoots || [])]) { const r = findClass(c, cls); if (r) return r; }
      return null;
    };
    const bar = findClass(doc.root, "bar");
    assert.ok(bar, "横幅里应有浮动控制条");
    const computed = async (node) => Object.fromEntries((await probe.send("CSS.getComputedStyleForNode", { nodeId: node.nodeId })).computedStyle.map((v) => [v.name, v.value]));
    const barStyle = await computed(bar);
    assert.equal(barStyle["border-top-left-radius"], "12px");
    assert.equal(barStyle["background-color"], "rgb(255, 255, 255)");
    assert.equal(barStyle["margin-top"], "12px");
    assert.ok(parseFloat(barStyle.width) < 600, "横幅应为紧凑浮动条，不铺满整行：" + barStyle.width);
    const stopStyle = await computed(btn);
    assert.equal(stopStyle["border-top-left-radius"], "8px");
    assert.equal(stopStyle["height"], "28px");
    assert.equal(stopStyle["background-color"], "rgb(200, 50, 47)");
    const box = await probe.send("DOM.getBoxModel", { backendNodeId: btn.backendNodeId });
    const q = box.model.content;
    const x = (q[0] + q[2]) / 2, y = (q[1] + q[5]) / 2;
    await probe.detach();

    // 页面在顶部打开自己的顶层浮层（popover）盖住横幅：横幅每秒重新置顶，仍在最上层
    await page.evaluate(() => { const d = document.createElement("div"); d.setAttribute("popover", "manual"); d.style.cssText = "width:100vw;height:100px;margin:0;inset:0 auto auto 0;z-index:2147483647;background:#fff"; d.textContent = "页面浮层"; document.body.appendChild(d); d.showPopover(); });
    assert.equal(await page.evaluate(([px, py]) => document.elementFromPoint(px, py).textContent, [x, y]), "页面浮层", "页面浮层刚打开时盖住横幅");
    await new Promise((r) => setTimeout(r, 1300));
    const topHit = await page.evaluate(([px, py]) => document.elementFromPoint(px, py) === document.querySelector("zk-agent-banner"), [x, y]);
    assert.equal(topHit, true, "横幅应压过页面之后打开的顶层元素");

    // 员工真实点击「停止」
    await page.mouse.click(x, y);
    const stopped = await waitFor((m) => m.requestId === "wait-b" && (m.type === "error" || m.type === "pageActionResult"), 10000);
    assert.equal(stopped.code, "user_stopped", JSON.stringify(stopped));
    const frame = await waitFor((m) => m.type === "user_stop");
    assert.equal(frame.reason, "banner");
    assert.equal(frame.tabId, tabId);
    await page.waitForFunction(() => document.querySelector("zk-agent-banner") === null, null, { timeout: 5000 });
  } finally {
    await browser.close();
    srv.server.close();
  }
});
