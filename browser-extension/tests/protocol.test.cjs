const test = require("node:test");
const assert = require("node:assert/strict");
const ZK = require("../src/protocol.js");

test("允许 http/https，拒绝内部页面、本地文件与黑名单", () => {
  assert.equal(ZK.isAllowedUrl("https://crm.example.com/contracts"), true);
  assert.equal(ZK.isAllowedUrl("http://localhost:8080/"), true);
  assert.equal(ZK.isAllowedUrl("  https://crm.example.com/x  "), true);
  assert.equal(ZK.isAllowedUrl("chrome://extensions"), false);
  assert.equal(ZK.isAllowedUrl("chrome-extension://abc/popup.html"), false);
  assert.equal(ZK.isAllowedUrl("devtools://devtools/bundled/inspector.html"), false);
  assert.equal(ZK.isAllowedUrl("file:///etc/passwd"), false);
  assert.equal(ZK.isAllowedUrl("about:blank"), false);
  assert.equal(ZK.isAllowedUrl("javascript:alert(1)"), false);
  assert.equal(ZK.isAllowedUrl("data:text/html,hi"), false);
  assert.equal(ZK.isAllowedUrl("https://bank.example.com/pay", ["bank.example.com"]), false);
  assert.equal(ZK.isAllowedUrl("https://sub.bank.example.com/pay", ["bank.example.com"]), false);
  assert.equal(ZK.isAllowedUrl("https://bank.example.com./pay", ["bank.example.com"]), false);
  assert.equal(ZK.isAllowedUrl("https://bank.example.com%2e/pay", ["bank.example.com"]), false);
  assert.equal(ZK.isAllowedUrl("https://notbank.example.com/pay", ["bank.example.com"]), true);
  assert.equal(ZK.isAllowedUrl("", []), false);
});

test("黑名单条目归一化与非法策略拒绝", () => {
  assert.deepEqual(ZK.normalizeBlockedHosts(["Bank.COM", " *.gov.cn ", "pay.example.com."]), ["bank.com", "gov.cn", "pay.example.com"]);
  assert.equal(ZK.normalizeBlockedHosts(["https://pay.gov.cn"]), null);
  assert.equal(ZK.normalizeBlockedHosts(["bank.com:443"]), null);
  assert.equal(ZK.normalizeBlockedHosts("bank.com"), null);
  assert.equal(ZK.normalizeBlockedHosts([42]), null);
});

test("命令校验：evaluate 必须绑定 tabId 与 expectedOrigin", () => {
  assert.match(ZK.validateCommand(null), /对象/);
  assert.match(ZK.validateCommand({ type: "evaluate", requestId: "1", script: "" }), /script/);
  assert.match(ZK.validateCommand({ type: "evaluate", requestId: "1", script: "1+1" }), /tabId/);
  assert.match(ZK.validateCommand({ type: "evaluate", requestId: "1", script: "1+1", tabId: 7 }), /expectedOrigin/);
  assert.match(ZK.validateCommand({ type: "evaluate", requestId: "1", script: "1+1", tabId: 7, expectedOrigin: "https://crm.example.com/path" }), /expectedOrigin/);
  assert.match(ZK.validateCommand({ type: "evaluate", requestId: 1, script: "1+1", tabId: 7, expectedOrigin: "https://crm.example.com" }), /requestId/);
  assert.match(ZK.validateCommand({ type: "evaluate", requestId: "1", script: "1+1", tabId: 7, expectedOrigin: "https://crm.example.com", timeoutMs: 99999 }), /timeoutMs/);
  assert.match(ZK.validateCommand({ type: "evaluate", requestId: "1", script: "1+1", tabId: 0, expectedOrigin: "https://crm.example.com" }), /tabId/);
  assert.equal(ZK.validateCommand({ type: "evaluate", requestId: "1", script: "1+1", tabId: 7, expectedOrigin: "https://crm.example.com" }), null);
  assert.equal(ZK.validateCommand({ type: "evaluate", requestId: "1", script: "1+1", tabId: 7, expectedOrigin: "https://crm.example.com/" }), null);
  assert.equal(ZK.normalizeOrigin("https://crm.example.com/"), "https://crm.example.com");
  assert.equal(ZK.normalizeOrigin("https://crm.example.com/path"), "");
  assert.equal(ZK.originOf("https://crm.example.com/a"), "https://crm.example.com");
  assert.equal(ZK.validateCommand({ type: "ping" }), null);
  assert.equal(ZK.validateCommand({ type: "activeTab", requestId: "a-1" }), null);
  assert.match(ZK.validateCommand({ type: "activeTab" }), /requestId/);
  assert.equal(ZK.validateCommand({ type: "unknown", requestId: "3" }), "未知消息类型: unknown");
  assert.equal(ZK.originOf("chrome://extensions"), "");
});

test("超时钳制与认证消息", () => {
  assert.equal(ZK.clampTimeout(1000), 1000);
  assert.equal(ZK.clampTimeout(999999), 30000);
  assert.equal(ZK.clampTimeout(undefined), 30000);
  const auth = JSON.parse(ZK.buildAuthMessage("tok", "0.1.0"));
  assert.deepEqual(auth, { type: "auth", protocol: 1, token: "tok", version: "0.1.0" });
});
