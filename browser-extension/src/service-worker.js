/* global ZKBridge, ZKBridgeCore, ZKPage, WebSocket */
// Service Worker 只做装配：核心逻辑在 bridge-core.js（可在 Node 中用假 chrome 单测）。
importScripts("protocol.js", "page-actions.js", "bridge-core.js");

const ALARM_NAME = "zk-bridge-keepalive";

function sha256Hex(text) {
  const data = new TextEncoder().encode(text);
  return crypto.subtle.digest("SHA-256", data).then((d) => Array.from(new Uint8Array(d)).map((b) => b.toString(16).padStart(2, "0")).join(""));
}

// deviceInfo 生成设备名（如「Edge · Windows」），配对时登记到平台。
function deviceInfo() {
  const uaData = self.navigator && self.navigator.userAgentData;
  const brands = uaData && Array.isArray(uaData.brands) ? uaData.brands.map((b) => b.brand) : [];
  const ua = (self.navigator && self.navigator.userAgent) || "";
  const isEdge = brands.some((b) => /Edge/i.test(b)) || /Edg\//.test(ua);
  const platform = (uaData && uaData.platform) || (/Windows/.test(ua) ? "Windows" : /Mac OS/.test(ua) ? "macOS" : /Linux/.test(ua) ? "Linux" : "");
  const label = isEdge ? "Edge" : "Chrome";
  return { name: platform ? label + " · " + platform : label, browser: isEdge ? "edge" : "chrome" };
}

const core = ZKBridgeCore.create({ chrome, WebSocket, ZKBridge, ZKPage, sha256Hex, deviceInfo });

chrome.debugger.onEvent.addListener((source, method, params) => core.onDebuggerEvent(source, method, params));
chrome.debugger.onDetach.addListener((source, reason) => core.onDebuggerDetach(source, reason));
chrome.tabs.onUpdated.addListener((tabId, changeInfo, tab) => core.onTabUpdated(tabId, changeInfo, tab));
chrome.tabs.onRemoved.addListener((tabId) => core.onTabRemoved(tabId));
// 助理专用标签组被员工关闭 = 叫停当前动作（第 21.10.5 节，ADR-475）。
if (chrome.tabGroups && chrome.tabGroups.onRemoved) chrome.tabGroups.onRemoved.addListener((group) => core.onTabGroupRemoved(group));
// 管理员经组策略修改托管配置（chrome.storage.managed）后立即生效。
chrome.storage.onChanged.addListener((_changes, area) => { if (area === "managed") ready.then(() => core.reloadManaged()); });

function ensureAlarm() {
  chrome.alarms.create(ALARM_NAME, { periodInMinutes: 1 });
}
chrome.runtime.onInstalled.addListener(ensureAlarm);
chrome.runtime.onStartup.addListener(ensureAlarm);

const ready = core.start().catch(() => {});

chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name !== ALARM_NAME) return;
  ready.then(() => core.onAlarm());
});

chrome.runtime.onMessage.addListener((message, _sender, sendResponse) => {
  ready
    .then(() => core.handlePopupMessage(message))
    .then(sendResponse)
    .catch((err) => sendResponse({ ok: false, error: String(err && err.message ? err.message : err) }));
  return true;
});

ensureAlarm();
