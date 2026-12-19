/* global chrome */
// 弹窗文案与平台「我的浏览器」页面一致（ADR-191）：连接这台浏览器 / 已连接 / 断开 / 移除连接。
const $ = (id) => document.getElementById(id);
const CHIP = { disconnected: ["未连接", ""], connecting: ["连接中…", "warn"], authenticating: ["连接中…", "warn"], connected: ["已连接", "ok"], error: ["未连接", "err"] };
let busy = false;

function show(id, on) { $(id).hidden = !on; }

function render(st) {
  const state = st.state || "disconnected";
  const chip = CHIP[state] || CHIP.disconnected;
  $("statusChip").textContent = st.pairing ? "连接中…" : chip[0];
  $("statusChip").className = "chip " + (st.pairing ? "warn" : chip[1]);
  const confirming = Boolean(st.pendingPair) && !st.pairing;
  show("viewConfirm", confirming);
  if (confirming) $("confirmHost").textContent = st.pendingPair.host;
  show("viewPair", !confirming && !st.paired && !st.legacy);
  // 企业托管（chrome.storage.managed，ADR-475）：预置平台地址，员工不用手动填写。
  show("managedNote", Boolean(st.managedPlatform));
  show("platformField", !st.managedPlatform);
  if (st.managedPlatform) $("managedHost").textContent = st.managedPlatform;
  show("viewPaired", !confirming && (st.paired || st.legacy));
  if (st.paired || st.legacy) {
    const online = state === "connected";
    $("dot").className = "dot" + (online ? " on" : "");
    $("deviceLine").textContent = online ? "已连接" : (state === "connecting" || state === "authenticating" ? "正在连接…" : "已断开");
    $("platformLine").textContent = st.legacy ? "临时连接" : (st.platformHost + (st.userName ? " · " + st.userName : ""));
    $("toggle").textContent = online || st.autoConnect ? "断开" : "重新连接";
    $("toggle").dataset.action = online || st.autoConnect ? "disconnect" : "reconnect";
    // 叫停（第 21.10.5 节）：已连接时始终可以停止助理；正在操作时说明正在操作几个页面。
    show("stopAssistant", online);
    const w = st.working || 0;
    show("workingNote", online && w > 0);
    if (w > 0) $("workingNote").textContent = "助理正在操作 " + w + " 个页面。点「停止助理」会立即中止，并让助理停下当前任务的浏览器操作。";
    const n = st.guardedTabs || 0;
    show("guardNote", n > 0);
    if (n > 0) $("guardNote").textContent = n + " 个页面处于保护中：助理在这些页面执行过脚本，之后发出的提交请求仍会请你确认。刷新页面即可解除。";
  }
  if (st.lastError && state !== "connected") {
    $("error").textContent = st.lastError;
    show("error", true);
  } else if (!busy) {
    show("error", false);
  }
}

async function call(message) {
  busy = true;
  for (const b of document.querySelectorAll("button")) b.disabled = true;
  try {
    const r = await chrome.runtime.sendMessage(message);
    if (r && r.status) render(r.status);
    if (r && !r.ok) {
      $("error").textContent = r.error || "操作失败";
      show("error", true);
    }
    return r;
  } catch (err) {
    $("error").textContent = "操作失败：" + String(err && err.message ? err.message : err);
    show("error", true);
    return null;
  } finally {
    busy = false;
    for (const b of document.querySelectorAll("button")) b.disabled = false;
  }
}

async function refresh() {
  if (busy) return;
  try {
    const r = await chrome.runtime.sendMessage({ type: "status" });
    if (r && r.ok) render(r.status);
  } catch (_) { /* 后台重启中 */ }
}

$("confirmPair").addEventListener("click", () => call({ type: "pair" }));
$("dismissPair").addEventListener("click", () => call({ type: "dismissPair" }));
$("manualPair").addEventListener("click", () => call({ type: "pair", code: $("code").value, platform: $("platform").value }));
$("stopAssistant").addEventListener("click", () => call({ type: "stopAssistant" }));
$("openPlatform").addEventListener("click", () => call({ type: "openPlatform" }));
$("toggle").addEventListener("click", () => call({ type: $("toggle").dataset.action || "disconnect" }));
$("forget").addEventListener("click", () => {
  if (confirm("移除后，这台浏览器需要在平台重新连接。确定移除？")) call({ type: "forget" });
});

refresh();
setInterval(refresh, 1000);
