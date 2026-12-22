// 结构化页面动作（第 21.10.2 节，ADR-471）：读取 / 截图 / 等待 / 点击 / 输入 / 选择 / 按键 / 滚动 / 后退 / 关闭。
const test = require("node:test");
const assert = require("node:assert/strict");
const ZKBridge = require("../src/protocol.js");
const ZKPage = require("../src/page-actions.js");
const { connected, settle, waitFrame, fakeJpegBase64 } = require("./fake-env.cjs");

const ORIGIN = "https://crm.example.com";
const DIGEST = "a".repeat(64);
let seq = 0;

function act(env, action, args, extra, rounds) {
  const requestId = "p" + (++seq);
  env.ws.deliver({ type: "pageAction", requestId, tabId: 7, expectedOrigin: ORIGIN, action, args: args || {}, ...(extra || {}) });
  return waitFrame(env, requestId, rounds);
}

function cmds(env, method) {
  return env.commands.filter((c) => c[1] === method);
}

const OUTLINE = { title: "客户列表", url: ORIGIN + "/list", elements: [{ ref: "e1", role: "button", name: "提交" }, { ref: "e2", role: "textbox", name: "客户名称" }], total: 2 };

function page(handlers) {
  return (op) => {
    const h = handlers[op.op];
    if (typeof h === "function") return h(op);
    if (h !== undefined) return h;
    return {};
  };
}

// ---------------- 协议校验 ----------------

test("pageAction 指令校验：必须带 tabId、expectedOrigin、已知动作，ref / key 格式受限", () => {
  const base = { type: "pageAction", requestId: "r1", tabId: 7, expectedOrigin: ORIGIN };
  assert.equal(ZKBridge.validateCommand({ ...base, action: "read", args: { mode: "outline" } }), null);
  assert.equal(ZKBridge.validateCommand({ ...base, action: "click", args: { ref: "e12" }, digest: DIGEST }), null);
  assert.match(ZKBridge.validateCommand({ ...base, action: "click", args: { ref: "e12" } }), /digest/);
  assert.match(ZKBridge.validateCommand({ ...base, action: "evaluate" }), /动作/);
  assert.match(ZKBridge.validateCommand({ ...base, tabId: 0, action: "read" }), /tabId/);
  assert.match(ZKBridge.validateCommand({ ...base, expectedOrigin: "", action: "read" }), /expectedOrigin/);
  assert.match(ZKBridge.validateCommand({ ...base, action: "click", args: { ref: "body" }, digest: DIGEST }), /ref/);
  assert.match(ZKBridge.validateCommand({ ...base, action: "press", args: { key: "F12" }, digest: DIGEST }), /key/);
  assert.match(ZKBridge.validateCommand({ ...base, action: "type", args: { ref: "e1", text: "x".repeat(ZKPage.MAX_TYPE_CHARS + 1) }, digest: DIGEST }), /text/);
  assert.match(ZKBridge.validateCommand({ ...base, action: "wait", args: { for: "ref" } }), /ref/);
  assert.equal(ZKPage.isWriteAction("click"), true);
  assert.equal(ZKPage.isWriteAction("scroll"), false);
});

test("截图尺寸：输出长边不超过 1600 像素，整页高度有上限；能从 JPEG 头读出宽高", () => {
  const m = { cssVisualViewport: { pageX: 0, pageY: 120, clientWidth: 2560, clientHeight: 1600 }, cssContentSize: { width: 2560, height: 50000 } };
  const v = ZKPage.screenshotPlan(m, false);
  assert.deepEqual(v.clip, { x: 0, y: 120, width: 2560, height: 1600, scale: 0.625 });
  const f = ZKPage.screenshotPlan(m, true);
  assert.equal(f.clip.height, ZKPage.MAX_FULLPAGE_CSS_HEIGHT);
  assert.ok(Math.max(f.clip.width, f.clip.height) * f.clip.scale <= 1600);
  assert.equal(ZKPage.screenshotPlan({ cssVisualViewport: { clientWidth: 1280, clientHeight: 800 } }, false).clip.scale, 1);
  assert.deepEqual(ZKPage.jpegSize(Buffer.from(fakeJpegBase64(640, 480), "base64")), { width: 640, height: 480 });
});

// ---------------- 读取与调试会话复用 ----------------

test("browser_read：在隔离环境中读取；同一标签页复用调试会话与隔离环境，不重复附加", async () => {
  const env = await connected({ page: page({ outline: OUTLINE, text: { text: "你好", totalChars: 2 } }) });
  const r = await act(env, "read", { mode: "outline" });
  assert.equal(r.type, "pageActionResult");
  assert.equal(r.ok, true);
  assert.deepEqual(r.data.elements, OUTLINE.elements);
  assert.equal(r.url, ORIGIN + "/list");
  const r2 = await act(env, "read", { mode: "text", maxChars: 100 });
  assert.equal(r2.data.text, "你好");
  assert.deepEqual(env.attachCalls, [7], "同一标签页只附加一次调试器");
  assert.equal(cmds(env, "Page.createIsolatedWorld").length, 1, "隔离环境复用");
  for (const [, , p] of cmds(env, "Runtime.evaluate")) assert.ok(p.contextId > 0, "页面库只在隔离环境中执行");
  assert.equal(cmds(env, "Fetch.enable").length, 0, "只读动作不开启请求拦截");
  const op = env.commands.filter((c) => c[1] === "Runtime.evaluate").map((c) => c[2].expression).at(-1);
  assert.ok(op.includes('"maxChars":100'));
});

test("页面导航后隔离环境失效：下一次动作重建；引用不存在时提示重新读取", async () => {
  const env = await connected({ page: page({ outline: OUTLINE, resolve: { error: "ref_not_found" } }) });
  await act(env, "read", { mode: "outline" });
  env.core.onTabUpdated(7, { status: "loading" }, {});
  env.core.onTabUpdated(7, { status: "complete" }, {});
  const r = await act(env, "click", { ref: "e1" }, { digest: DIGEST });
  assert.equal(r.type, "error");
  assert.equal(r.code, "ref_not_found");
  assert.match(r.message, /browser_read/);
  assert.equal(cmds(env, "Page.createIsolatedWorld").length, 2);
  assert.equal(cmds(env, "Input.dispatchMouseEvent").length, 0);
});

test("站点禁止 / 来源不一致 / 标签页不存在：不附加调试器", async () => {
  const env = await connected({ tabs: { 7: { id: 7, url: "https://bank.example.com/", title: "网银", status: "complete" } } });
  const r = await act(env, "read", { mode: "text" });
  assert.equal(r.code, "site_forbidden");
  env.tabs.set(7, { id: 7, url: "https://other.example.com/", title: "其他", status: "complete" });
  assert.equal((await act(env, "read", {})).code, "origin_mismatch");
  env.tabs.delete(7);
  assert.equal((await act(env, "read", {})).code, "tab_unavailable");
  assert.deepEqual(env.attachCalls, []);
});

// ---------------- 写操作：点击 / 输入 / 选择 / 按键 ----------------

test("browser_click：滚动到元素中心并用 CDP 鼠标事件点击；点击引发的提交请求走逐次确认，结果带确认结论", async () => {
  let env;
  env = await connected({
    page: page({ resolve: { x: 100, y: 200, role: "button", name: "提交" } }),
    onCommand: (tabId, method, params) => {
      if (method === "Input.dispatchMouseEvent" && params.type === "mouseReleased") {
        // 点击触发表单提交（POST）
        setImmediate(() => env.core.onDebuggerEvent({ tabId }, "Fetch.requestPaused", { requestId: "F1", request: { method: "POST", url: ORIGIN + "/api/save" }, resourceType: "XHR", frameId: "MAIN" }));
      }
      return undefined;
    }
  });
  const requestId = "click-1";
  env.ws.deliver({ type: "pageAction", requestId, tabId: 7, expectedOrigin: ORIGIN, action: "click", args: { ref: "e1" }, digest: DIGEST });
  let confirm;
  for (let i = 0; i < 200 && !confirm; i++) { await settle(1); confirm = env.ws.frames("confirm_request")[0]; }
  assert.ok(confirm, "应发出逐次确认");
  assert.equal(confirm.requestId, requestId);
  assert.equal(confirm.scriptSha256, DIGEST);
  assert.equal(env.ws.sent.find((m) => m.requestId === requestId && m.type === "pageActionResult"), undefined, "确认前不返回结果");
  env.ws.deliver({ type: "confirm_result", approvalId: confirm.approvalId, allow: true });
  const r = await waitFrame(env, requestId);
  assert.equal(r.ok, true, JSON.stringify(r));
  assert.deepEqual(r.data.confirmations, [{ method: "POST", url: ORIGIN + "/api/save", allow: true }]);
  const mouse = cmds(env, "Input.dispatchMouseEvent").map((c) => [c[2].type, c[2].x, c[2].y]);
  assert.deepEqual(mouse, [["mouseMoved", 100, 200], ["mousePressed", 100, 200], ["mouseReleased", 100, 200]]);
  assert.equal(cmds(env, "Fetch.enable").length, 1, "写操作开启请求拦截（第二道闸）");
  assert.deepEqual(env.commands.filter((c) => c[1] === "Fetch.continueRequest").map((c) => c[2].requestId), ["F1"]);
  assert.equal(env.core.snapshot().guardedTabs, 1, "点击后进入保护期，直到页面导航");
});

test("browser_click：元素被遮挡或禁用时不点击", async () => {
  const env = await connected({ page: page({ resolve: { error: "obscured", by: "div.modal-mask" } }) });
  const r = await act(env, "click", { ref: "e1" }, { digest: DIGEST });
  assert.equal(r.code, "element_not_interactable");
  assert.match(r.message, /遮挡/);
  assert.equal(cmds(env, "Input.dispatchMouseEvent").length, 0);
});

test("browser_type：聚焦并选中原内容后逐字符输入（换行按回车）；密码框不回传内容", async () => {
  const env = await connected({ page: page({ focusEdit: { ok: true, password: false }, value: { value: "ab中", length: 3 } }) });
  const r = await act(env, "type", { ref: "e2", text: "ab中" }, { digest: DIGEST });
  assert.equal(r.ok, true, JSON.stringify(r));
  const downs = cmds(env, "Input.dispatchKeyEvent").filter((c) => c[2].type === "keyDown").map((c) => c[2].text);
  assert.deepEqual(downs, ["a", "b", "中"]);
  assert.equal(cmds(env, "Input.dispatchKeyEvent").filter((c) => c[2].type === "keyUp").length, 3);
  assert.equal(r.data.value, "ab中");

  const env2 = await connected({ page: page({ focusEdit: { ok: true, password: true }, value: { value: "secret", length: 6 } }) });
  const r2 = await act(env2, "type", { ref: "e2", text: "x\ny" }, { digest: DIGEST });
  assert.equal(r2.data.value, undefined);
  assert.equal(r2.data.length, 6);
  const enter = cmds(env2, "Input.dispatchKeyEvent").find((c) => c[2].key === "Enter");
  assert.equal(enter[2].windowsVirtualKeyCode, 13);

  const env3 = await connected({ page: page({ focusEdit: { error: "not_editable" } }) });
  assert.equal((await act(env3, "type", { ref: "e1", text: "x" }, { digest: DIGEST })).code, "element_not_interactable");
});

test("browser_select / browser_press：选择下拉选项；按键只允许白名单", async () => {
  const env = await connected({ page: page({ select: (op) => (op.value === "上海" ? { value: "sh", label: "上海" } : { error: "option_not_found", options: ["北京", "上海"] }), focus: { ok: true } }) });
  const r = await act(env, "select", { ref: "e3", value: "上海" }, { digest: DIGEST });
  assert.deepEqual(r.data.selected, { value: "sh", label: "上海" });
  const bad = await act(env, "select", { ref: "e3", value: "广州" }, { digest: DIGEST });
  assert.equal(bad.code, "option_not_found");
  assert.match(bad.message, /北京/);
  const p = await act(env, "press", { key: "Tab", ref: "e2" }, { digest: DIGEST });
  assert.equal(p.ok, true);
  const tab = cmds(env, "Input.dispatchKeyEvent").filter((c) => c[2].key === "Tab");
  assert.deepEqual(tab.map((c) => c[2].type), ["rawKeyDown", "keyUp"]);
});

// ---------------- 截图 / 滚动 / 等待 / 后退 / 关闭 ----------------

test("browser_screenshot：JPEG，返回宽高与 base64；过大时降质量重试，仍超限则报错", async () => {
  const env = await connected({ page: page({}) });
  const r = await act(env, "screenshot", {});
  assert.equal(r.ok, true, JSON.stringify(r));
  assert.equal(r.data.mediaType, "image/jpeg");
  assert.equal(r.data.width, 1280);
  assert.equal(r.data.height, 800);
  const shot = cmds(env, "Page.captureScreenshot")[0][2];
  assert.equal(shot.format, "jpeg");
  assert.equal(shot.clip.scale, 1);

  const big = fakeJpegBase64(1280, 800, ZKPage.MAX_SCREENSHOT_BYTES + 10);
  const env2 = await connected({ page: page({}), screenshotData: big });
  const r2 = await act(env2, "screenshot", { fullPage: true });
  assert.equal(r2.code, "result_too_large");
  const qs = cmds(env2, "Page.captureScreenshot").map((c) => c[2].quality);
  assert.ok(qs.length >= 2 && qs[0] > qs.at(-1), "应逐步降低质量重试: " + qs);
  assert.equal(cmds(env2, "Page.captureScreenshot")[0][2].captureBeyondViewport, true);
});

test("browser_scroll 用鼠标滚轮事件滚动；browser_wait 轮询直到出现文字或超时", async () => {
  let checks = 0;
  const env = await connected({ page: page({ scrollState: { y: 640, height: 3000, viewport: 800 }, check: () => ({ ok: ++checks >= 3 }) }) });
  const s = await act(env, "scroll", { direction: "down" });
  assert.equal(s.data.y, 640);
  const wheel = cmds(env, "Input.dispatchMouseEvent").find((c) => c[2].type === "mouseWheel");
  assert.ok(wheel[2].deltaY > 0);
  const w = await act(env, "wait", { for: "text", text: "保存成功", timeoutMs: 5000 });
  assert.equal(w.ok, true);
  assert.equal(checks, 3);

  const env2 = await connected({ page: page({ check: { ok: false } }) });
  const t = await act(env2, "wait", { for: "text", text: "永远不会出现", timeoutMs: 1000 }, undefined, 3000);
  assert.equal(t.code, "timeout");
});

test("browser_back 后退并等待加载；browser_close 只能关闭助理打开的标签页", async () => {
  const env = await connected();
  const b = await act(env, "back", {});
  assert.equal(b.ok, true);
  assert.deepEqual(env.wentBack, [7]);
  assert.equal(b.url, "https://crm.example.com/home");

  const c = await act(env, "close", {});
  assert.equal(c.code, "site_forbidden");
  assert.match(c.message, /助理打开/);
  assert.deepEqual(env.removed, []);
  env.ws.deliver({ type: "openTab", requestId: "o1", url: "https://crm.example.com/new" });
  await settle();
  env.core.onTabUpdated(100, { status: "complete" }, { id: 100 });
  await settle();
  env.ws.deliver({ type: "pageAction", requestId: "close-100", tabId: 100, expectedOrigin: ORIGIN, action: "close", args: {} });
  const ok = await waitFrame(env, "close-100");
  assert.equal(ok.ok, true, JSON.stringify(ok));
  assert.deepEqual(env.removed, [100]);
});

// ---------------- 调试器会话管理 ----------------

test("员工点了提示条上的「取消」：进行中的动作给出明确错误；下一次动作重新附加", async () => {
  let env;
  env = await connected({
    page: page({ check: () => { setImmediate(() => env.core.onDebuggerDetach({ tabId: 7 }, "canceled_by_user")); return { ok: false }; } })
  });
  const r = await act(env, "wait", { for: "text", text: "x", timeoutMs: 5000 });
  assert.equal(r.code, "debugger_detached");
  assert.match(r.message, /正在调试此浏览器/);
  const env2 = env;
  env2.attached.delete(7);
  const again = await act(env2, "screenshot", {});
  assert.equal(again.ok, true, JSON.stringify(again));
  assert.deepEqual(env2.attachCalls, [7, 7]);
});

test("标签页已被开发者工具占用：附加失败给出可操作的说明", async () => {
  const env = await connected({ attachError: "Another debugger is already attached to the tab with id: 7." });
  const r = await act(env, "read", {});
  assert.equal(r.code, "attach_failed");
  assert.match(r.message, /开发者工具/);
});

test("只读动作结束后空闲一段时间自动解除调试（提示条消失）；保护期内的标签页不解除", async () => {
  const env = await connected({ fastTimers: true, page: page({ outline: OUTLINE, resolve: { x: 1, y: 1 } }) });
  await act(env, "read", { mode: "outline" });
  for (let i = 0; i < 50 && env.attached.has(7); i++) await new Promise((r) => setTimeout(r, 2));
  assert.equal(env.attached.has(7), false, "空闲后应解除调试");

  const env2 = await connected({ fastTimers: false, page: page({ resolve: { x: 1, y: 1 } }) });
  await act(env2, "click", { ref: "e1" }, { digest: DIGEST });
  assert.equal(env2.attached.has(7), true);
});

test("同一标签页同时只执行一个动作", async () => {
  const env = await connected({ page: page({ check: { ok: false } }) });
  env.ws.deliver({ type: "pageAction", requestId: "slow", tabId: 7, expectedOrigin: ORIGIN, action: "wait", args: { for: "load", timeoutMs: 1000 } });
  await settle(3);
  const r = await act(env, "read", {});
  assert.equal(r.code, "tab_busy");
  assert.equal((await waitFrame(env, "slow", 2000)).code, "timeout");
});

// ---------------- 休眠 / 丢弃的后台标签页（ADR-499） ----------------

test("页面没有回应（如被浏览器休眠）：插件按时限返回 timeout 并释放标签页，下一次动作不报 tab_busy", async () => {
  let hang = true;
  const env = await connected({ fastTimers: true, hang: (_t, m, p) => hang && m === "Runtime.evaluate" && p.contextId > 0, page: page({ text: { text: "你好", totalChars: 2 } }) });
  const r = await act(env, "read", {}, undefined, 400);
  assert.equal(r.type, "error", JSON.stringify(r));
  assert.equal(r.code, "timeout");
  assert.match(r.message, /没有响应/);
  hang = false;
  const r2 = await act(env, "read", {}, undefined, 400);
  assert.equal(r2.ok, true, JSON.stringify(r2));
  assert.equal(r2.data.text, "你好");
});

test("浏览器冻结的后台标签页：动作前先唤醒（Page.setWebLifecycleState active）", async () => {
  const env = await connected({
    tabs: { 7: { id: 7, url: "https://crm.example.com/list", title: "客户列表", active: false, frozen: true, status: "complete" } },
    page: page({ text: { text: "你好", totalChars: 2 } })
  });
  const r = await act(env, "read", {});
  assert.equal(r.ok, true, JSON.stringify(r));
  const i = env.commands.findIndex((c) => c[1] === "Page.setWebLifecycleState");
  assert.ok(i >= 0, "应唤醒冻结的标签页");
  assert.deepEqual(env.commands[i][2], { state: "active" });
  assert.ok(i < env.commands.findIndex((c) => c[1] === "Runtime.evaluate" && c[2].contextId > 0), "唤醒应在读取页面之前");
});

// 探测时限（3 秒）缩成 5 毫秒，动作总时限缩成 300 毫秒：验证是探测发现无响应，而不是等到动作时限。
const probeTimers = (ms) => (ms === 3000 ? 5 : ms >= 20000 ? 300 : Math.min(ms, 5));

test("Edge 睡眠标签页（不报 discarded / frozen，页面命令一直没有回应）：探测到无响应后主动唤醒再执行", async () => {
  let asleep = true;
  const env = await connected({
    fastTimers: probeTimers,
    tabs: { 7: { id: 7, url: "https://crm.example.com/list", title: "客户列表", active: false, status: "complete" } },
    hang: (_t, m) => asleep && m === "Runtime.evaluate",
    onCommand: (_t, m, p) => { if (m === "Page.setWebLifecycleState" && p.state === "active") { asleep = false; return {}; } },
    page: page({ text: { text: "你好", totalChars: 2 } })
  });
  const r = await act(env, "read", {}, undefined, 400);
  assert.equal(r.ok, true, JSON.stringify(r));
  assert.equal(r.data.text, "你好");
  assert.ok(cmds(env, "Page.setWebLifecycleState").length >= 1, "应主动唤醒");
  assert.deepEqual(env.reloaded, [], "员工自己的标签页不重新加载");
});

test("唤醒后仍没有回应的员工标签页：不重新加载（可能丢失员工填写的内容），尽快报 timeout", async () => {
  const startedAt = Date.now();
  const env = await connected({
    fastTimers: probeTimers,
    tabs: { 7: { id: 7, url: "https://crm.example.com/list", title: "客户列表", active: false, status: "complete" } },
    hang: (_t, m) => m === "Runtime.evaluate",
    page: page({ text: { text: "你好", totalChars: 2 } })
  });
  const r = await act(env, "read", {}, undefined, 400);
  assert.equal(r.type, "error", JSON.stringify(r));
  assert.equal(r.code, "timeout");
  assert.match(r.message, /没有响应/);
  assert.deepEqual(env.reloaded, []);
  assert.equal(cmds(env, "Runtime.evaluate").filter((c) => c[2].expression.includes(ZKPage.OP_MARK)).length, 0, "无响应时不再发页面动作");
  assert.ok(Date.now() - startedAt < 250, "探测失败即报错，不等到动作时限");
});

test("丢弃的标签页重新加载后跳到了别的网站：不读取，报 origin_mismatch", async () => {
  const env = await connected({
    tabs: { 7: { id: 7, url: "https://crm.example.com/list", title: "客户列表", active: false, discarded: true, status: "complete" } },
    reloadUrl: "https://sso.example.org/login",
    page: page({ text: { text: "登录页", totalChars: 3 } })
  });
  const r = await act(env, "read", {});
  assert.equal(r.type, "error", JSON.stringify(r));
  assert.equal(r.code, "origin_mismatch");
  assert.equal(cmds(env, "Runtime.evaluate").filter((c) => c[2].expression.includes(ZKPage.OP_MARK)).length, 0, "不应读取跳转后的页面");
});

test("执行脚本前同样唤醒睡眠标签页", async () => {
  let asleep = true;
  const env = await connected({
    fastTimers: probeTimers,
    tabs: { 7: { id: 7, url: "https://crm.example.com/list", title: "客户列表", active: false, status: "complete" } },
    hang: (_t, m, p) => asleep && m === "Runtime.evaluate" && p.expression === "1", // 只有探测挂起：说明唤醒发生在执行脚本之前
    onCommand: (_t, m, p) => { if (m === "Page.setWebLifecycleState" && p.state === "active") { asleep = false; return {}; } }
  });
  env.ws.deliver({ type: "evaluate", requestId: "s1", tabId: 7, expectedOrigin: ORIGIN, script: "return document.title" });
  let f;
  for (let i = 0; i < 400 && !f; i++) {
    f = env.ws.sent.find((m) => m.requestId === "s1" && (m.type === "result" || m.type === "error"));
    if (!f) await new Promise((r) => setTimeout(r, 1));
  }
  assert.ok(f, "应有脚本结果");
  assert.equal(f.type, "result", JSON.stringify(f));
  const wake = env.commands.findIndex((c) => c[1] === "Page.setWebLifecycleState");
  const script = env.commands.findIndex((c) => c[1] === "Runtime.evaluate" && c[2].expression === "return document.title");
  assert.ok(wake >= 0 && wake < script, "唤醒应在执行脚本之前");
});

test("浏览器丢弃的后台标签页：动作前先重新加载", async () => {
  const env = await connected({
    tabs: { 7: { id: 7, url: "https://crm.example.com/list", title: "客户列表", active: false, discarded: true, status: "complete" } },
    page: page({ text: { text: "你好", totalChars: 2 } })
  });
  const r = await act(env, "read", {});
  assert.equal(r.ok, true, JSON.stringify(r));
  assert.deepEqual(env.reloaded, [7]);
});
