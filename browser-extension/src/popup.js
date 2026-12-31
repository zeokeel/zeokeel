/* global chrome */
// 弹窗文案与平台「我的浏览器」页面一致（ADR-191）：连接这台浏览器 / 已连接 / 断开 / 移除连接。
// v3 弹窗（ADR-553、ADR-554）：连接卡在助理操作时切换为操作中状态并显示停止按钮；移除连接在弹窗内两步确认。
const $ = (id) => document.getElementById(id);
const CHIP = {
  disconnected: ["未连接", "neutral"],
  connecting: ["连接中…", "warning"],
  authenticating: ["连接中…", "warning"],
  connected: ["已连接", "success"],
  error: ["未连接", "error"],
};
let busy = false;
let refreshing = false;
let removing = false;
let stopping = false;

function show(id, on) {
  $(id).hidden = !on;
}

function setChip(text, tone) {
  $("statusChipText").textContent = text;
  $("statusChip").className = "tag " + tone;
}

function setRemoving(on) {
  removing = on;
  show("removeConfirm", on);
  show("pairedActions", !on);
}

function render(st) {
  const state = st.state || "disconnected";
  const chip = CHIP[state] || CHIP.disconnected;
  const pairing = Boolean(st.pairing);
  setChip(pairing ? "连接中…" : chip[0], pairing ? "warning" : chip[1]);

  const confirming = Boolean(st.pendingPair) && !pairing;
  show("viewConfirm", confirming);
  if (confirming) $("confirmHost").textContent = st.pendingPair.host;
  show("viewPair", !confirming && !st.paired && !st.legacy);
  // 企业托管（chrome.storage.managed，ADR-475）：预置平台地址，员工不用手动填写。
  show("managedNote", Boolean(st.managedPlatform));
  show("platformField", !st.managedPlatform);
  if (st.managedPlatform) $("managedHost").textContent = st.managedPlatform;

  const paired = !confirming && (st.paired || st.legacy);
  show("viewPaired", paired);
  if (paired) {
    const online = state === "connected";
    const working = online ? Number(st.working) || 0 : 0;
    const guarded = online ? Number(st.guardedTabs) || 0 : 0;
    const connecting = state === "connecting" || state === "authenticating";
    $("device").dataset.working = working > 0 ? "true" : "false";
    $("device").classList.toggle("is-working", working > 0);
    $("dot").className = "dot" + (online ? (working > 0 ? " busy" : " on") : "");
    $("deviceLine").textContent = online
      ? working > 0
        ? "助理正在操作 " + working + " 个页面"
        : "已连接"
      : connecting
        ? "正在连接…"
        : "已断开";
    $("platformLine").textContent = st.legacy
      ? "临时连接"
      : st.platformHost + (st.userName ? " · " + st.userName : "");
    // 被控状态就画在这张连接卡里：一句可行动的说明 + 右侧停止按钮，不再额外插一条醒目的通知。
    show("workingNote", online && working > 0);
    if (working > 0) $("workingNote").textContent = "可以随时停止，当前任务会立即中止。";
    show("stopAssistant", online);
    if (online) {
      $("stopAssistant").className = "btn sm " + (working > 0 ? "danger" : "danger-quiet");
      if (!stopping) $("stopAssistant").textContent = "停止助理";
    }
    show("guardNote", online && guarded > 0);
    if (guarded > 0) {
      $("guardNote").textContent = guarded + " 个页面处于保护中 · 刷新页面可解除";
      $("guardNote").title =
        guarded +
        " 个页面处于保护中：助理在这些页面执行过脚本，之后发出的提交请求仍会请你确认。刷新页面即可解除。";
    }
    $("toggle").textContent = online || st.autoConnect ? "断开" : "重新连接";
    $("toggle").dataset.action = online || st.autoConnect ? "disconnect" : "reconnect";
    show("viewPaired", true);
  } else {
    show("stopAssistant", false);
    show("workingNote", false);
    show("guardNote", false);
    setRemoving(false);
  }

  if (st.lastError && state !== "connected") {
    $("error").textContent = st.lastError;
    show("error", true);
  } else if (!busy) {
    show("error", false);
  }
}

async function call(message, busyButton) {
  busy = true;
  for (const b of document.querySelectorAll("button")) b.disabled = true;
  if (busyButton === "stopAssistant") {
    stopping = true;
    $("stopAssistant").setAttribute("aria-busy", "true");
    $("stopAssistant").textContent = "正在停止…";
  }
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
    if (busyButton === "stopAssistant") {
      stopping = false;
      $("stopAssistant").removeAttribute("aria-busy");
      if ($("stopAssistant").textContent === "正在停止…") $("stopAssistant").textContent = "停止助理";
    }
  }
}

async function refresh() {
  if (busy || refreshing) return;
  refreshing = true;
  try {
    const r = await chrome.runtime.sendMessage({ type: "status" });
    if (r && r.ok) render(r.status);
  } catch (_) {
    /* 后台重启中 */
  } finally {
    refreshing = false;
  }
}

$("confirmPair").addEventListener("click", () => call({ type: "pair" }));
$("dismissPair").addEventListener("click", () => call({ type: "dismissPair" }));
$("manualPair").addEventListener("click", () => call({ type: "pair", code: $("code").value, platform: $("platform").value }));
$("stopAssistant").addEventListener("click", () => call({ type: "stopAssistant" }, "stopAssistant"));
$("openPlatform").addEventListener("click", () => call({ type: "openPlatform" }));
$("toggle").addEventListener("click", () => call({ type: $("toggle").dataset.action || "disconnect" }));
$("forget").addEventListener("click", () => setRemoving(true));
$("removeCancel").addEventListener("click", () => setRemoving(false));
$("removeConfirmBtn").addEventListener("click", () => {
  setRemoving(false);
  call({ type: "forget" });
});
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape" && removing) setRemoving(false);
});

refresh();
setInterval(refresh, 1000);
