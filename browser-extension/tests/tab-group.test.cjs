// 助理专用标签组、页内横幅与叫停（第 21.10.5 节，ADR-475）；企业托管配置（chrome.storage.managed）。
const test = require("node:test");
const assert = require("node:assert/strict");
const ZKPage = require("../src/page-actions.js");
const { connected, makeEnv, settle, waitFrame, DEVICE } = require("./fake-env.cjs");

const ORIGIN = "https://crm.example.com";
const AUTH = { assistantName: "小智助理", features: ["user_stop"] };
let seq = 0;

function act(env, action, args, extra, tabId) {
  const requestId = "g" + (++seq);
  env.ws.deliver({ type: "pageAction", requestId, tabId: tabId || 7, expectedOrigin: ORIGIN, action, args: args || {}, ...(extra || {}) });
  return { requestId, done: waitFrame(env, requestId, 2000) };
}

async function openTab(env, url) {
  const requestId = "o" + (++seq);
  env.ws.deliver({ type: "openTab", requestId, url });
  for (let i = 0; i < 200; i++) {
    const f = env.ws.sent.find((m) => m.requestId === requestId);
    if (f) return f;
    for (const t of env.tabs.values()) if (t.id >= 100) env.core.onTabUpdated(t.id, { status: "complete" }, t);
    await new Promise((r) => setTimeout(r, 1));
  }
  throw new Error("openTab 无结果");
}

function bannerOps(env, tabId) {
  // 只看页面库操作（跳过动作前的唤醒探测 "1"，ADR-506）。
  return env.commands.filter((c) => c[0] === (tabId || 7) && c[1] === "Runtime.evaluate" && c[2].contextId && c[2].expression.includes(ZKPage.OP_MARK))
    .map((c) => JSON.parse(c[2].expression.slice(c[2].expression.lastIndexOf(ZKPage.OP_MARK) + ZKPage.OP_MARK.length, -1)))
    .filter((op) => /^banner/.test(op.op));
}

// ---------------- 标签组 ----------------

test("browser_open：新标签页放进助理标签组（标题「<助理名> 正在工作」、固定颜色），同一窗口复用同一个组，员工的标签页不动", async () => {
  const env = await connected({ authExtra: AUTH, tabs: { 7: { id: 7, url: ORIGIN + "/list", title: "客户列表", windowId: 1, groupId: -1 } } });
  const a = await openTab(env, "https://a.example.com/");
  const b = await openTab(env, "https://b.example.com/");
  assert.equal(a.ok, true);
  const gid = env.tabs.get(a.tab.tabId).groupId;
  assert.ok(gid > 0, "助理打开的标签页应在组内");
  assert.equal(env.tabs.get(b.tab.tabId).groupId, gid, "同一窗口复用同一个组");
  const g = env.groups.get(gid);
  assert.equal(g.title, "小智助理 正在工作");
  assert.equal(g.color, ZKPage.GROUP_COLOR);
  assert.equal(env.tabs.get(7).groupId, -1, "员工自己的标签页不放进组");
  for (const c of env.groupCalls.filter((x) => x[0] === "group")) assert.ok(!c[1].tabIds.includes(7));
  assert.equal(env.created[0].active, false, "后台打开，不抢员工的焦点");
});

test("助理标签组被员工关闭后再打开：新建一个组；没有 tabGroups 的浏览器照常打开", async () => {
  const env = await connected({ authExtra: AUTH });
  const a = await openTab(env, "https://a.example.com/");
  const gid = env.tabs.get(a.tab.tabId).groupId;
  env.groups.delete(gid);
  env.core.onTabGroupRemoved({ id: gid });
  const b = await openTab(env, "https://b.example.com/");
  const gid2 = env.tabs.get(b.tab.tabId).groupId;
  assert.ok(gid2 > 0 && gid2 !== gid);
  const plain = await connected({ authExtra: AUTH, noGroups: true });
  const c = await openTab(plain, "https://c.example.com/");
  assert.equal(c.ok, true);
});

test("员工关闭助理标签组 = 叫停：进行中的动作以 user_stopped 结束并通知平台（group_closed）；助理自己关闭最后一个标签页不算", async () => {
  let release;
  const env = await connected({ authExtra: AUTH, page: (op) => (op.op === "check" ? new Promise((r) => { release = r; }).then(() => ({ ok: false })) : {}) });
  const opened = await openTab(env, "https://crm.example.com/a");
  const tabId = opened.tab.tabId;
  const gid = env.tabs.get(tabId).groupId;
  const running = act(env, "wait", { for: "text", text: "完成", timeoutMs: 30000 }, {}, tabId);
  await settle(20);
  env.core.onTabGroupRemoved({ id: gid });
  release && release();
  const r = await running.done;
  assert.equal(r.type, "error");
  assert.equal(r.code, "user_stopped");
  const stops = env.ws.frames("user_stop");
  assert.equal(stops.length, 1);
  assert.equal(stops[0].reason, "group_closed");

  // 助理用 browser_close 关闭组里最后一个标签页：组随之消失，不是员工叫停。
  const env2 = await connected({ authExtra: AUTH });
  const o2 = await openTab(env2, "https://crm.example.com/b");
  const g2 = env2.tabs.get(o2.tab.tabId).groupId;
  const closed = await act(env2, "close", {}, {}, o2.tab.tabId).done;
  assert.equal(closed.ok, true);
  env2.core.onTabGroupRemoved({ id: g2 });
  assert.equal(env2.ws.frames("user_stop").length, 0);
});

test("员工把标签页拖出助理标签组：视为员工接管，助理不能再关闭它", async () => {
  const env = await connected({ authExtra: AUTH });
  const o = await openTab(env, "https://crm.example.com/a");
  const tabId = o.tab.tabId;
  env.tabs.get(tabId).groupId = -1;
  env.core.onTabUpdated(tabId, { groupId: -1 }, env.tabs.get(tabId));
  const r = await act(env, "close", {}, {}, tabId).done;
  assert.equal(r.code, "site_forbidden");
});

// ---------------- 页内横幅与叫停 ----------------

test("页内横幅：动作期间在隔离环境中显示「<助理名>正在操作此页面 · 停止」，结束后移除；停止通道只暴露给隔离环境", async () => {
  const env = await connected({ authExtra: AUTH, fastTimers: true, page: () => ({ text: "你好", totalChars: 2 }) });
  const r = await act(env, "read", { mode: "text" }).done;
  assert.equal(r.ok, true);
  const binding = env.commands.find((c) => c[1] === "Runtime.addBinding");
  assert.ok(binding, "应注册停止通道");
  const world = env.commands.find((c) => c[1] === "Page.createIsolatedWorld");
  assert.equal(world[2].worldName, ZKPage.WORLD_NAME);
  const ctxId = env.commands.find((c) => c[1] === "Runtime.evaluate" && c[2].contextId)[2].contextId;
  assert.equal(binding[2].executionContextId, ctxId, "只装进隔离环境，页面脚本调用不到");
  assert.equal(binding[2].name, ZKPage.BANNER_BINDING);
  await new Promise((res) => setTimeout(res, 30));
  await settle(10);
  const ops = bannerOps(env);
  assert.equal(ops[0].op, "bannerShow");
  assert.equal(ops[0].text, "小智助理正在操作此页面");
  assert.equal(ops[0].stop, "停止");
  assert.equal(ops[0].binding, ZKPage.BANNER_BINDING);
  assert.equal(ops.at(-1).op, "bannerHide", "动作结束后移除横幅");
});

test("横幅上的「停止」：进行中的动作以 user_stopped 结束，通知平台（banner），横幅移除；页面伪造的调用（不是隔离环境）忽略", async () => {
  let release;
  const env = await connected({ authExtra: AUTH, page: (op) => (op.op === "check" ? new Promise((r) => { release = r; }).then(() => ({ ok: false })) : {}) });
  const running = act(env, "wait", { for: "text", text: "完成", timeoutMs: 30000 });
  await settle(30);
  const ctx = env.commands.filter((c) => c[1] === "Runtime.evaluate" && c[2].contextId).at(-1)[2].contextId;
  env.core.onDebuggerEvent({ tabId: 7 }, "Runtime.bindingCalled", { name: ZKPage.BANNER_BINDING, payload: "stop", executionContextId: ctx + 1000 });
  assert.equal(env.ws.frames("user_stop").length, 0, "不是隔离环境发来的调用不算");
  env.core.onDebuggerEvent({ tabId: 7 }, "Runtime.bindingCalled", { name: ZKPage.BANNER_BINDING, payload: "stop", executionContextId: ctx });
  release && release();
  const r = await running.done;
  assert.equal(r.code, "user_stopped");
  assert.match(r.message, /停止/);
  const stop = env.ws.frames("user_stop")[0];
  assert.equal(stop.reason, "banner");
  assert.equal(stop.tabId, 7);
  await settle(10);
  assert.equal(bannerOps(env).at(-1).op, "bannerHide");
});

test("弹窗「停止助理」：中止全部进行中的动作并通知平台（popup）；平台不支持 user_stop 时只在本地中止", async () => {
  let release;
  const env = await connected({ authExtra: AUTH, page: (op) => (op.op === "check" ? new Promise((r) => { release = r; }).then(() => ({ ok: false })) : {}) });
  const running = act(env, "wait", { for: "text", text: "完成", timeoutMs: 30000 });
  await settle(30);
  const st = env.core.snapshot();
  assert.equal(st.working, 1, "弹窗能看到助理正在操作");
  assert.ok(env.badges.includes("工作"), "工具栏图标显示工作中徽标");
  const resp = await env.core.handlePopupMessage({ type: "stopAssistant" });
  assert.equal(resp.ok, true);
  release && release();
  assert.equal((await running.done).code, "user_stopped");
  assert.equal(env.ws.frames("user_stop")[0].reason, "popup");

  let release2;
  const old = await connected({ page: (op) => (op.op === "check" ? new Promise((r) => { release2 = r; }).then(() => ({ ok: false })) : {}) });
  const r2 = act(old, "wait", { for: "text", text: "完成", timeoutMs: 30000 });
  await settle(30);
  await old.core.handlePopupMessage({ type: "stopAssistant" });
  release2 && release2();
  assert.equal((await r2.done).code, "user_stopped");
  assert.equal(old.ws.frames("user_stop").length, 0, "旧平台不认识 user_stop，不发送（否则会被断开）");
});

test("点击时临时隐藏横幅，避免挡住页面顶部的元素", async () => {
  const env = await connected({ authExtra: AUTH, page: (op) => (op.op === "resolve" ? { x: 10, y: 5, role: "button", name: "菜单" } : {}) });
  const r = await act(env, "click", { ref: "e1" }, { digest: "a".repeat(64) }).done;
  assert.equal(r.ok, true, JSON.stringify(r));
  const ops = env.commands.filter((c) => c[1] === "Runtime.evaluate" && c[2].contextId && c[2].expression.includes(ZKPage.OP_MARK)).map((c) => JSON.parse(c[2].expression.slice(c[2].expression.lastIndexOf(ZKPage.OP_MARK) + ZKPage.OP_MARK.length, -1)).op);
  const iResolve = ops.indexOf("resolve");
  const iResume = ops.indexOf("bannerResume");
  const iMouse = env.commands.findIndex((c) => c[1] === "Input.dispatchMouseEvent");
  assert.ok(iResolve >= 0 && iResume > iResolve, ops.join(","));
  assert.ok(iMouse > 0);
});

// ---------------- 企业托管配置 ----------------

test("托管配置 platformUrl：弹窗显示企业预置的平台，只接受该平台的连接码，可一键打开平台的连接页面", async () => {
  const env = makeEnv({ managed: { platformUrl: "https://paas.corp.example/" } });
  await env.core.start();
  let st = env.core.snapshot();
  assert.equal(st.managedPlatform, "paas.corp.example");
  env.core.onTabUpdated(1, { url: "https://evil.example/#zk-pair=ABCD-EFGH&zk-bridge=wss%3A%2F%2Fevil.example%2Fbrowser%2Fbridge" }, {});
  assert.equal(env.core.snapshot().pendingPair, null, "其他平台的连接码忽略");
  env.core.onTabUpdated(1, { url: "https://paas.corp.example/me/browser#zk-pair=ABCD-EFGH&zk-bridge=wss%3A%2F%2Fpaas.corp.example%2Fbrowser%2Fbridge" }, {});
  assert.equal(env.core.snapshot().pendingPair.host, "paas.corp.example");
  const bad = await env.core.handlePopupMessage({ type: "pair", code: "ABCD-EFGH", platform: "https://other.example" });
  assert.equal(bad.ok, false);
  assert.match(bad.error, /企业/);
  const open = await env.core.handlePopupMessage({ type: "openPlatform" });
  assert.equal(open.ok, true);
  assert.equal(env.created.at(-1).url, "https://paas.corp.example/me/browser");
  // 手动输入连接码时不必填平台地址：用托管的地址。
  const p = env.core.handlePopupMessage({ type: "pair", code: "ABCD-EFGH" });
  await settle();
  assert.equal(env.sockets.at(-1).url, "wss://paas.corp.example/browser/bridge");
  env.sockets.at(-1).drop();
  await p;
  st = env.core.snapshot();
  assert.equal(st.managedPlatform, "paas.corp.example");
});

test("托管配置非法（非 https）或读取失败：按未托管处理", async () => {
  for (const managed of [{ platformUrl: "http://paas.corp.example" }, { platformUrl: 3 }, new Error("not managed")]) {
    const env = makeEnv({ managed });
    await env.core.start();
    assert.equal(env.core.snapshot().managedPlatform, "");
  }
  const env = makeEnv({ local: { bridgeDevice: DEVICE } });
  await env.core.start();
  assert.equal(env.core.snapshot().managedPlatform, "");
});
