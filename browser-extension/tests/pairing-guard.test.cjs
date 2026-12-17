const test = require("node:test");
const assert = require("node:assert/strict");
const ZK = require("../src/protocol.js");

test("解析平台页面传递的连接码（#zk-pair），桥地址必须与页面同主机且为 wss", () => {
  const ok = ZK.parsePairHash("https://paas.example.com/me/browser#zk-pair=ABCD-EFGH&zk-bridge=" + encodeURIComponent("wss://paas.example.com/browser/bridge"));
  assert.deepEqual(ok, { code: "ABCD-EFGH", bridgeUrl: "wss://paas.example.com/browser/bridge", host: "paas.example.com" });
  assert.equal(ZK.parsePairHash("https://paas.example.com/me/browser"), null);
  assert.equal(ZK.parsePairHash("https://evil.example.com/#zk-pair=ABCD-EFGH&zk-bridge=" + encodeURIComponent("wss://paas.example.com/browser/bridge")), null);
  assert.equal(ZK.parsePairHash("https://paas.example.com/#zk-pair=ABCD-EFGH&zk-bridge=" + encodeURIComponent("ws://paas.example.com/browser/bridge")), null);
  assert.equal(ZK.parsePairHash("https://paas.example.com/#zk-pair=bad!&zk-bridge=" + encodeURIComponent("wss://paas.example.com/browser/bridge")), null);
});

test("手动输入：平台地址换算桥地址，连接码归一化", () => {
  assert.equal(ZK.bridgeUrlFromPlatform("https://paas.example.com/"), "wss://paas.example.com/browser/bridge");
  assert.equal(ZK.bridgeUrlFromPlatform("paas.example.com:8443"), "wss://paas.example.com:8443/browser/bridge");
  assert.equal(ZK.bridgeUrlFromPlatform("http://paas.example.com"), "");
  assert.equal(ZK.normalizePairCode(" abcd efgh "), "ABCD-EFGH");
  assert.equal(ZK.normalizePairCode("abcdefgh"), "ABCD-EFGH");
  assert.equal(ZK.normalizePairCode("ABC"), "");
});

test("配对与设备认证首帧", () => {
  const pair = JSON.parse(ZK.buildPairMessage("ABCD-EFGH", { name: "Chrome · Windows", browser: "chrome", version: "0.2.0" }, "dev-1"));
  assert.deepEqual(pair, { type: "pair", protocol: 1, code: "ABCD-EFGH", device: { name: "Chrome · Windows", browser: "chrome", version: "0.2.0" }, replaces: "dev-1" });
  const auth = JSON.parse(ZK.buildDeviceAuthMessage("zbd_x", "0.2.0"));
  assert.deepEqual(auth, { type: "auth", protocol: 1, deviceToken: "zbd_x", version: "0.2.0" });
});

test("listTabs / openTab 指令校验", () => {
  assert.equal(ZK.validateCommand({ type: "listTabs", requestId: "r1" }), null);
  assert.equal(ZK.validateCommand({ type: "openTab", requestId: "r2", url: "https://crm.example.com/" }), null);
  assert.match(ZK.validateCommand({ type: "openTab", requestId: "r2", url: "file:///etc/passwd" }), /http/);
  assert.match(ZK.validateCommand({ type: "listTabs" }), /requestId/);
});

test("保护期请求判定（ADR-192）", () => {
  const base = { expectedOrigin: "https://crm.example.com", blockedHosts: ["bank.example.com"], stale: false };
  const d = (o) => ZK.decideRequest({ ...base, ...o });
  // 脚本执行中：沿用原规则。
  assert.equal(d({ phase: "script", method: "GET", url: "https://crm.example.com/api", resourceType: "Fetch" }), "allow");
  assert.equal(d({ phase: "script", method: "POST", url: "https://crm.example.com/api", resourceType: "Fetch" }), "confirm");
  assert.equal(d({ phase: "script", method: "GET", url: "https://other.example.com/x", resourceType: "Image" }), "confirm");
  assert.equal(d({ phase: "script", method: "GET", url: "https://other.example.com/", resourceType: "Document", mainFrame: true }), "abort");
  // 保护期（脚本已结束）：延迟发出的写请求仍需确认。
  assert.equal(d({ phase: "guard", method: "POST", url: "https://crm.example.com/api", resourceType: "XHR" }), "confirm");
  assert.equal(d({ phase: "guard", method: "POST", url: "https://crm.example.com/beacon", resourceType: "Ping" }), "confirm");
  assert.equal(d({ phase: "guard", method: "GET", url: "https://evil.example.com/?d=1", resourceType: "Fetch" }), "confirm");
  assert.equal(d({ phase: "guard", method: "GET", url: "https://evil.example.com/s", resourceType: "EventSource" }), "confirm");
  assert.equal(d({ phase: "guard", method: "GET", url: "https://cdn.example.com/a.png", resourceType: "Image" }), "allow");
  assert.equal(d({ phase: "guard", method: "GET", url: "https://crm.example.com/api", resourceType: "XHR" }), "allow");
  assert.equal(d({ phase: "guard", method: "GET", url: "https://other.example.com/", resourceType: "Document", mainFrame: true }), "allow_end");
  assert.equal(d({ phase: "guard", method: "POST", url: "https://bank.example.com/pay", resourceType: "Fetch" }), "fail");
  // 断线后旧保护期：需要确认的一律本地拒绝。
  assert.equal(d({ phase: "guard", method: "POST", url: "https://crm.example.com/api", resourceType: "XHR", stale: true }), "fail");
  assert.equal(d({ phase: "guard", method: "GET", url: "https://crm.example.com/api", resourceType: "XHR", stale: true }), "allow");
});
