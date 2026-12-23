/*
 * 插件核心逻辑（连接、配对、页面脚本执行、请求拦截与保护期）。
 * 不直接引用全局 chrome/WebSocket：由 create(deps) 注入，Service Worker 传入真实对象，Node 测试传入假对象。
 * UMD：Service Worker 经 importScripts 加载（全局 ZKBridgeCore），Node 测试经 require 加载。
 */
(function (root, factory) {
  if (typeof module === "object" && module.exports) {
    module.exports = factory();
  } else {
    root.ZKBridgeCore = factory();
  }
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  const AUTH_TIMEOUT_MS = 10000;
  const HEARTBEAT_MS = 20000;
  const ATTACH_TIMEOUT_MS = 5000;
  const DETACH_TIMEOUT_MS = 3000;
  const CONFIRM_TIMEOUT_MS = 25000;
  const OPEN_TAB_TIMEOUT_MS = 20000;
  const MAX_INBOUND_BYTES = 4 * 1024 * 1024;
  const MAX_PROCESSED_IDS = 1000;
  const MAX_LISTED_TABS = 100;
  const IDLE_DETACH_MS = 60000; // 只读动作结束后空闲多久解除调试（提示条随之消失）
  const ACTION_SETTLE_MS = 300; // 点击/按键后等待页面响应（发出请求、开始导航）的时间
  const NAV_LOAD_TIMEOUT_MS = 10000;
  // 页面动作在插件端的总时限（比平台等待上限短 5 秒，ADR-499）：页面没有回应（如后台标签页被浏览器休眠）时
  // 按时限报错并释放标签页，避免平台已放弃而插件仍占着标签页，之后的动作一直 tab_busy。
  const PAGE_ACTION_DEADLINE_MS = { read: 25000, screenshot: 65000, wait: 40000, scroll: 25000, back: 25000, click: 55000, type: 55000, select: 55000, press: 55000 };
  const WAKE_PROBE_MS = 3000; // 动作前探测页面是否响应的时限（ADR-506）
  const WAKE_PROBE_TIMEOUT = "wake_probe_timeout";
  const UNRESPONSIVE_MESSAGE = "页面没有响应（后台标签页可能被浏览器休眠了）：请让员工在浏览器里切换到这个标签页，再重试。";
  const BANNER_LINGER_MS = 1500; // 动作结束后横幅再停留多久（连续动作之间不闪烁）
  const SELF_CLOSE_GRACE_MS = 2000; // 助理自己关闭最后一个标签页导致标签组消失，不算员工叫停
  const MAX_ASSISTANT_NAME = 40;
  const DEFAULT_ASSISTANT_NAME = "助理";
  const STOP_MESSAGE = "员工在浏览器中点了「停止」，助理的浏览器操作已停止。";
  const STOP_REASONS = { banner: 1, popup: 1, group_closed: 1, tab_taken_over: 1 };

  function create(deps) {
    const chrome = deps.chrome;
    const WS = deps.WebSocket;
    const ZK = deps.ZKBridge;
    const Page = deps.ZKPage;
    const now = deps.now || (() => Date.now());
    const setT = deps.setTimeout || setTimeout;
    const clearT = deps.clearTimeout || clearTimeout;
    const setI = deps.setInterval || setInterval;
    const clearI = deps.clearInterval || clearInterval;
    const sleep = deps.sleep || ((ms) => new Promise((resolve) => setT(resolve, ms)));
    const sha256Hex = deps.sha256Hex;
    const deviceInfo = deps.deviceInfo || (() => ({ name: "Chrome", browser: "chrome" }));
    const OPEN = WS.OPEN === undefined ? 1 : WS.OPEN;
    const CONNECTING = WS.CONNECTING === undefined ? 0 : WS.CONNECTING;

    // 连接配置：device（长期配对）或 legacy（一次性会话令牌，第 20.6.5 节旧流程）。
    let device = null; // { deviceId, deviceToken, bridgeUrl, userName, host }
    let legacy = { wsUrl: "", token: "", autoConnect: false };
    let autoConnect = false;
    let pendingPair = null; // { code, bridgeUrl, host, at }（页面传来的连接码，等员工在弹窗确认）
    let pairing = null; // 正在配对：{ code, bridgeUrl }
    let blockedHosts = [];
    let socket = null;
    let epoch = 0; // 每次建立连接 +1；保护期属于哪个连接
    let reconnectTimer = null;
    let heartbeatTimer = null;
    let authTimer = null;
    let connectAttempt = 0;
    let status = { state: "disconnected", lastError: "", connectedAt: null, authenticated: false, userName: "" };
    const tabs = new Map(); // tabId -> TabCtl（脚本执行中或保护期内）
    const processedRequestIds = new Set();
    const openWaiters = new Map(); // tabId -> resolve（openTab 等待加载完成）
    // 调试器会话（ADR-471）：tabId -> { ready, pending, worldId, idleTimer }。同一标签页的读取、截图、点击与脚本复用同一个会话；
    // 员工从提示条取消或打开开发者工具导致外部断开时删除，下一次动作重新附加。
    const dbg = new Map();
    const busy = new Map(); // tabId -> 正在执行的页面动作状态（同一标签页同时只有一个动作）
    const assistantTabs = new Set(); // 助理用 openTab 打开的标签页（browser_close 只能关闭这些）
    const listeners = new Set();
    // 专用标签组（第 21.10.5 节，ADR-475）：windowId -> groupId；groupedTabs 是放进过助理组的标签页，pendingGroup 是正在分组的标签页。
    const groups = new Map();
    const groupedTabs = new Set();
    const pendingGroup = new Set();
    let selfCloseAt = 0;
    const banners = new Map(); // tabId -> { hideTimer }（页内横幅）
    let assistantName = DEFAULT_ASSISTANT_NAME; // 平台 auth_ok 下发（取自品牌）
    let features = new Set(); // 平台 auth_ok 声明的可选帧
    let managed = { url: "", host: "" }; // 企业托管配置（chrome.storage.managed）

    function version() {
      try { return chrome.runtime.getManifest().version || ""; } catch (_) { return ""; }
    }

    // ---------------- 状态与徽标 ----------------
    function setStatus(state, extra) {
      status = { ...status, ...(extra || {}), state };
      updateBadge();
      for (const fn of listeners) { try { fn(snapshot()); } catch (_) { /* ignore */ } }
    }

    function setBadge(text, color) {
      try {
        chrome.action.setBadgeText({ text }, () => { void chrome.runtime.lastError; });
        if (color) chrome.action.setBadgeBackgroundColor({ color }, () => { void chrome.runtime.lastError; });
      } catch (_) { /* ignore */ }
    }

    function updateBadge() {
      if (pendingPair && !pairing) return setBadge("连接", "#3358D4");
      if (status.state === "connected" && workingCount() > 0) return setBadge("工作", "#3358D4");
      if (status.state === "connected") return setBadge(guardCount() > 0 ? String(guardCount()) : "ON", guardCount() > 0 ? "#97520A" : "#1A7F4B");
      return setBadge("", null);
    }

    function guardCount() {
      let n = 0;
      for (const ctl of tabs.values()) if (!ctl.current) n++;
      return n;
    }

    // workingCount 是正在执行的动作数（页面动作与脚本）。
    function workingCount() {
      let n = busy.size;
      for (const ctl of tabs.values()) if (ctl.current && ctl.current.mode !== "action") n++;
      return n;
    }

    function snapshot() {
      return {
        ...status,
        paired: Boolean(device),
        platformHost: device ? device.host : "",
        bridgeUrl: device ? device.bridgeUrl : legacy.wsUrl,
        legacy: !device && Boolean(legacy.token),
        autoConnect,
        pendingPair: pendingPair ? { code: pendingPair.code, host: pendingPair.host } : null,
        pairing: Boolean(pairing),
        guardedTabs: guardCount(),
        working: workingCount(),
        managedPlatform: managed.host,
        managedPlatformUrl: managed.url,
        blockedHosts
      };
    }

    // ---------------- 存储 ----------------
    async function load() {
      const local = (await chrome.storage.local.get(["bridgeDevice", "bridgeConfig"])) || {};
      const sess = (await chrome.storage.session.get(["bridgeToken", "pendingPair", "guardedTabs", "assistantTabs", "assistantGroups"])) || {};
      if (Array.isArray(sess.assistantTabs)) for (const id of sess.assistantTabs) if (Number.isInteger(id)) assistantTabs.add(id);
      const ag = sess.assistantGroups && typeof sess.assistantGroups === "object" ? sess.assistantGroups : {};
      if (Array.isArray(ag.groups)) for (const pair of ag.groups) if (Array.isArray(pair) && Number.isInteger(pair[1])) groups.set(pair[0], pair[1]);
      if (Array.isArray(ag.tabs)) for (const id of ag.tabs) if (Number.isInteger(id)) groupedTabs.add(id);
      await loadManaged();
      const d = local.bridgeDevice;
      device = d && typeof d === "object" && typeof d.deviceToken === "string" && d.deviceToken && typeof d.bridgeUrl === "string" ? d : null;
      const cfg = local.bridgeConfig && typeof local.bridgeConfig === "object" ? local.bridgeConfig : {};
      legacy = { wsUrl: typeof cfg.wsUrl === "string" ? cfg.wsUrl : "", token: typeof sess.bridgeToken === "string" ? sess.bridgeToken : "", autoConnect: cfg.autoConnect === true };
      autoConnect = device ? cfg.deviceAutoConnect !== false : legacy.autoConnect;
      pendingPair = sess.pendingPair && typeof sess.pendingPair === "object" && sess.pendingPair.code ? sess.pendingPair : null;
      // Service Worker 重启：上次处于保护期的页面状态未知，刷新这些页面以清除脚本留下的定时器/回调（ADR-192）。
      const guarded = Array.isArray(sess.guardedTabs) ? sess.guardedTabs : [];
      for (const tabId of guarded) {
        await hostDetach(tabId);
        try { chrome.tabs.reload(tabId, {}, () => { void chrome.runtime.lastError; }); } catch (_) { /* ignore */ }
      }
      if (guarded.length) await chrome.storage.session.set({ guardedTabs: [] });
      updateBadge();
    }

    async function persistConfig() {
      await chrome.storage.local.set({ bridgeConfig: { wsUrl: legacy.wsUrl, autoConnect: legacy.autoConnect, deviceAutoConnect: autoConnect } });
    }

    function persistGuards() {
      const ids = Array.from(tabs.keys());
      chrome.storage.session.set({ guardedTabs: ids }).catch(() => {});
    }

    // ---------------- WebSocket ----------------
    function sendMessage(obj) {
      if (!socket || socket.readyState !== OPEN) return false;
      try { socket.send(JSON.stringify(obj)); return true; } catch (_) { return false; }
    }

    function sendError(requestId, code, message, extra) {
      sendMessage({ type: "error", requestId, code, message, at: now(), ...(extra || {}) });
    }

    function clearTimers() {
      if (authTimer) { clearT(authTimer); authTimer = null; }
      if (heartbeatTimer) { clearI(heartbeatTimer); heartbeatTimer = null; }
    }

    function clearReconnect() {
      if (reconnectTimer) { clearT(reconnectTimer); reconnectTimer = null; }
    }

    function canConnect() {
      return Boolean(pairing || (device && device.deviceToken) || (legacy.wsUrl && legacy.token));
    }

    function scheduleReconnect() {
      if (!autoConnect || pairing || !canConnect() || reconnectTimer) return;
      const delay = Math.min(30000, 1000 * Math.pow(2, Math.min(connectAttempt, 5)));
      connectAttempt++;
      reconnectTimer = setT(() => { reconnectTimer = null; ensureSocket().catch(() => {}); }, delay);
    }

    function closeSocket(reason) {
      clearTimers();
      clearReconnect();
      void abortAllScripts("连接已关闭：" + String(reason || ""));
      const ws = socket;
      socket = null;
      if (ws) { try { ws.close(1000, reason || "closed"); } catch (_) { /* ignore */ } }
    }

    function connectTarget() {
      if (pairing) return { url: pairing.bridgeUrl, first: () => ZK.buildPairMessage(pairing.code, { ...deviceInfo(), version: version() }, device ? device.deviceId : "") };
      if (device) return { url: device.bridgeUrl, first: () => ZK.buildDeviceAuthMessage(device.deviceToken, version()) };
      return { url: legacy.wsUrl, first: () => ZK.buildAuthMessage(legacy.token, version()) };
    }

    async function ensureSocket() {
      if (socket && (socket.readyState === OPEN || socket.readyState === CONNECTING)) return;
      if (!canConnect()) {
        setStatus("disconnected", { lastError: "", authenticated: false });
        return;
      }
      const target = connectTarget();
      let url;
      try { url = new URL(target.url); } catch (_) {
        setStatus("error", { lastError: "平台地址格式错误", authenticated: false });
        return;
      }
      if (url.protocol !== "wss:") {
        setStatus("error", { lastError: "平台连接必须使用 wss://", authenticated: false });
        return;
      }
      setStatus("connecting", { lastError: "", authenticated: false });
      let ws;
      try { ws = new WS(url.toString()); } catch (err) {
        setStatus("error", { lastError: String(err && err.message ? err.message : err) });
        scheduleReconnect();
        return;
      }
      socket = ws;
      epoch++;
      ws.onopen = () => {
        if (socket !== ws) return;
        setStatus("authenticating", { authenticated: false });
        try { ws.send(target.first()); } catch (_) { /* ignore */ }
        authTimer = setT(() => {
          if (socket !== ws) return;
          closeSocket("auth_timeout");
          failPairing("连接平台超时，请重试");
          setStatus("error", { lastError: "连接平台超时（10 秒）", authenticated: false });
        }, AUTH_TIMEOUT_MS);
      };
      ws.onmessage = (event) => {
        if (socket !== ws) return;
        if (typeof event.data !== "string" || event.data.length > MAX_INBOUND_BYTES) {
          sendError(undefined, "message_too_large", "收到超过 4MB 的消息，已断开连接");
          closeSocket("message_too_large");
          setStatus("error", { lastError: "收到超过 4MB 的消息，已断开连接", authenticated: false });
          return;
        }
        let msg;
        try { msg = JSON.parse(event.data); } catch (_) {
          sendError(undefined, "invalid_message", "服务端消息不是合法 JSON");
          return;
        }
        handleServerMessage(msg).catch((err) => {
          sendError(msg && msg.requestId, "internal_error", String(err && err.message ? err.message : err));
        });
      };
      ws.onerror = () => {
        if (socket !== ws) return;
        setStatus("error", { lastError: "无法连接到平台", authenticated: false });
      };
      ws.onclose = (event) => {
        if (socket !== ws) return;
        socket = null;
        clearTimers();
        void abortAllScripts("连接已断开");
        if (pairing) failPairing("连接平台失败，请检查网络后重试");
        if (status.state !== "error") {
          setStatus("disconnected", { authenticated: false, connectedAt: null, lastError: event && event.reason ? event.reason : status.lastError });
        } else {
          setStatus("error", { authenticated: false, connectedAt: null });
        }
        scheduleReconnect();
      };
    }

    function failPairing(message) {
      if (!pairing) return;
      const p = pairing;
      pairing = null;
      if (p.reject) p.reject(new Error(message));
    }

    async function handleServerMessage(msg) {
      if (!msg || typeof msg !== "object" || Array.isArray(msg) || typeof msg.type !== "string") {
        sendError(undefined, "invalid_message", "服务端消息结构非法");
        return;
      }
      if (msg.type === "paired") {
        if (!pairing || typeof msg.deviceToken !== "string" || !msg.deviceToken) return;
        const host = (() => { try { return new URL(pairing.bridgeUrl).hostname; } catch (_) { return ""; } })();
        device = { deviceId: String(msg.deviceId || ""), deviceToken: msg.deviceToken, bridgeUrl: pairing.bridgeUrl, userName: String(msg.userName || ""), host };
        await chrome.storage.local.set({ bridgeDevice: device });
        // 已配对：清除一次性令牌（旧流程）与页面传来的连接码。
        legacy = { wsUrl: "", token: "", autoConnect: false };
        await chrome.storage.session.remove(["bridgeToken", "pendingPair"]);
        pendingPair = null;
        return;
      }
      if (msg.type === "auth_ok") {
        if (msg.protocol !== ZK.PROTOCOL_VERSION) return authFailed("协议版本不匹配");
        const hosts = ZK.normalizeBlockedHosts(msg.blockedHosts);
        if (hosts === null) return authFailed("站点策略缺失或格式非法");
        blockedHosts = hosts;
        const name = typeof msg.assistantName === "string" ? msg.assistantName.replace(/\s+/g, " ").trim().slice(0, MAX_ASSISTANT_NAME) : "";
        assistantName = name || DEFAULT_ASSISTANT_NAME;
        features = new Set(Array.isArray(msg.features) ? msg.features.filter((f) => typeof f === "string") : []);
        if (authTimer) { clearT(authTimer); authTimer = null; }
        connectAttempt = 0;
        const p = pairing;
        pairing = null;
        if (device) autoConnect = true;
        await persistConfig();
        setStatus("connected", { authenticated: true, connectedAt: now(), lastError: "", userName: device ? device.userName : "" });
        if (heartbeatTimer) clearI(heartbeatTimer);
        heartbeatTimer = setI(() => sendMessage({ type: "ping", at: now() }), HEARTBEAT_MS);
        processedRequestIds.clear();
        if (p && p.resolve) p.resolve(snapshot());
        const tabInfo = await readActiveTab().catch(() => null);
        sendMessage({ type: "ready", protocol: ZK.PROTOCOL_VERSION, version: version(), activeTab: tabInfo });
        return;
      }
      if (msg.type === "auth_error") {
        const text = String(msg.message || "认证失败");
        const wasPairing = Boolean(pairing);
        if (!wasPairing && device && msg.code === "not_authenticated") {
          // 设备凭据已被移除/失效：忘记本地凭据，等员工重新连接。
          device = null;
          await chrome.storage.local.remove(["bridgeDevice"]);
        }
        autoConnect = false;
        await persistConfig();
        failPairing(text);
        closeSocket("auth_error");
        setStatus("error", { lastError: text, authenticated: false });
        return;
      }
      if (!status.authenticated) {
        if (msg.requestId !== undefined) sendError(msg.requestId, "not_authenticated", "会话尚未认证");
        return;
      }
      switch (msg.type) {
        case "policy": {
          const hosts = ZK.normalizeBlockedHosts(msg.blockedHosts);
          if (hosts === null) {
            autoConnect = false;
            closeSocket("policy_invalid");
            setStatus("error", { lastError: "收到的站点策略格式非法，已断开连接", authenticated: false });
            return;
          }
          blockedHosts = hosts;
          return;
        }
        case "ping": sendMessage({ type: "pong", at: now() }); return;
        case "close":
          closeSocket("server_closed");
          setStatus("disconnected", { lastError: msg.message ? String(msg.message) : "", authenticated: false, connectedAt: null });
          return;
        case "confirm_result": handleConfirmResult(msg); return;
        case "activeTab": return handleActiveTab(msg);
        case "listTabs": return handleListTabs(msg);
        case "openTab": return handleOpenTab(msg);
        case "evaluate": return handleEvaluate(msg);
        case "pageAction": return handlePageAction(msg);
      }
      sendError(msg.requestId, "invalid_request", "不支持的指令类型: " + msg.type);
    }

    function authFailed(reason) {
      autoConnect = false;
      persistConfig().catch(() => {});
      failPairing("连接失败：" + reason);
      closeSocket("auth_failed");
      setStatus("error", { lastError: "连接失败：" + reason, authenticated: false });
    }

    // ---------------- chrome 封装 ----------------
    function cb(fn) {
      return new Promise((resolve, reject) => {
        fn((v) => {
          const err = chrome.runtime.lastError;
          if (err) return reject(new Error(err.message));
          resolve(v);
        });
      });
    }

    function readActiveTab() {
      return cb((done) => chrome.tabs.query({ active: true, lastFocusedWindow: true }, done)).then((list) => {
        if (!list || !list.length) throw new Error("没有活动标签页");
        return { tabId: list[0].id, url: list[0].url || "", title: list[0].title || "" };
      });
    }

    function getTab(tabId) {
      return cb((done) => chrome.tabs.get(tabId, done)).then((t) => { if (!t) throw new Error("标签页不存在"); return t; });
    }

    function withTimeout(promise, ms, message) {
      let timer;
      const timeout = new Promise((_, reject) => { timer = setT(() => reject(new Error(message)), ms); });
      return Promise.race([promise, timeout]).finally(() => clearT(timer));
    }

    function sendCommand(tabId, method, params) {
      return cb((done) => chrome.debugger.sendCommand({ tabId }, method, params, done));
    }

    function hostDetach(tabId) {
      dropSession(tabId);
      return new Promise((resolve) => {
        try {
          chrome.debugger.detach({ tabId }, () => { void chrome.runtime.lastError; resolve(); });
        } catch (_) { resolve(); }
      });
    }

    // ---------------- 标签页列表与打开 ----------------
    async function handleActiveTab(msg) {
      const invalid = ZK.validateCommand(msg);
      if (invalid) return sendError(msg.requestId, "invalid_request", invalid);
      try {
        const tab = await readActiveTab();
        sendMessage({ type: "activeTabResult", requestId: msg.requestId, ok: true, tab, at: now() });
      } catch (err) {
        sendError(msg.requestId, "tab_unavailable", err.message);
      }
    }

    async function handleListTabs(msg) {
      const invalid = ZK.validateCommand(msg);
      if (invalid) return sendError(msg.requestId, "invalid_request", invalid);
      let list;
      try { list = await cb((done) => chrome.tabs.query({}, done)); } catch (err) {
        return sendError(msg.requestId, "internal_error", err.message);
      }
      const out = [];
      for (const t of list || []) {
        if (!t || !t.id || !ZK.isAllowedUrl(t.url || "", blockedHosts)) continue;
        out.push({ tabId: t.id, url: t.url, title: t.title || "", active: Boolean(t.active) });
        if (out.length >= MAX_LISTED_TABS) break;
      }
      sendMessage({ type: "tabsResult", requestId: msg.requestId, ok: true, tabs: out, at: now() });
    }

    async function handleOpenTab(msg) {
      const invalid = ZK.validateCommand(msg);
      if (invalid) return sendError(msg.requestId, "invalid_request", invalid);
      const url = msg.url.trim();
      if (!ZK.isAllowedUrl(url, blockedHosts)) return sendError(msg.requestId, "site_forbidden", "该网址禁止由助理打开", { url });
      let tab;
      try { tab = await cb((done) => chrome.tabs.create({ url, active: false }, done)); } catch (err) {
        return sendError(msg.requestId, "tab_unavailable", err.message, { url });
      }
      assistantTabs.add(tab.id);
      persistAssistantTabs();
      // 助理正在用的标签页不让浏览器自动丢弃（ADR-506）；Edge 的睡眠标签页另由动作前的唤醒探测处理。
      if (chrome.tabs.update) {
        try { await cb((done) => chrome.tabs.update(tab.id, { autoDiscardable: false }, done)); } catch (_) { /* 旧浏览器不支持时照常 */ }
      }
      await addToGroup(tab);
      const loaded = new Promise((resolve) => openWaiters.set(tab.id, resolve));
      await withTimeout(loaded, OPEN_TAB_TIMEOUT_MS, "timeout").catch(() => {});
      openWaiters.delete(tab.id);
      let latest = tab;
      try { latest = await getTab(tab.id); } catch (_) { /* 用创建时信息 */ }
      sendMessage({ type: "tabOpened", requestId: msg.requestId, ok: true, tab: { tabId: tab.id, url: latest.url || latest.pendingUrl || url, title: latest.title || "" }, at: now() });
    }

    // ---------------- 页面脚本执行与保护期（ADR-192） ----------------
    // TabCtl: { tabId, origin, epoch, mainFrameId, current(脚本执行状态|null), guard{requestId,digest}, pending(Map), failWaits[] }

    function rememberRequestId(requestId) {
      if (processedRequestIds.has(requestId)) return false;
      processedRequestIds.add(requestId);
      if (processedRequestIds.size > MAX_PROCESSED_IDS) processedRequestIds.delete(processedRequestIds.values().next().value);
      return true;
    }

    function tabUrlError(tab, expectedOrigin) {
      const urls = [tab.url || "", tab.pendingUrl || ""].filter(Boolean);
      if (!urls.length) return "标签页没有可检查的 URL";
      for (const u of urls) {
        if (!ZK.isAllowedUrl(u, blockedHosts)) return "当前页面不在允许范围（硬禁止协议或被站点黑名单拦截）";
        if (ZK.originOf(u) !== expectedOrigin) return "当前页面来源与授权来源不一致";
      }
      return "";
    }

    function respond(ctl, requestId, allow) {
      const p = sendCommand(ctl.tabId, allow ? "Fetch.continueRequest" : "Fetch.failRequest",
        allow ? { requestId } : { requestId, errorReason: "BlockedByClient" }).catch(() => {});
      if (!allow) ctl.failWaits.push(p);
      return p;
    }

    // drain 让该标签页全部等待确认的请求失败，并等待所有 failRequest 送达（含等待期间新到的）。
    async function drain(ctl) {
      const waits = [];
      for (const p of ctl.pending.values()) {
        if (p.timer) clearT(p.timer);
        settleActionConfirm(p, false);
        waits.push(respond(ctl, p.requestId, false));
      }
      ctl.pending.clear();
      waits.push(...ctl.failWaits.splice(0));
      for (;;) {
        if (waits.length) await Promise.allSettled(waits.splice(0));
        const more = ctl.failWaits.splice(0);
        if (!more.length) break;
        waits.push(...more);
      }
    }

    // endGuard 结束保护期：拒绝挂起请求后解除调试（导航/刷新/关闭标签页/断开调试时调用）。
    async function endGuard(tabId, reason, opts) {
      const ctl = tabs.get(tabId);
      if (!ctl) return;
      ctl.ended = true;
      // 页面动作（点击/输入等）期间的导航是动作的正常结果，不算中止；脚本执行期间离开页面则中止脚本。
      if (ctl.current && !ctl.current.aborted && ctl.current.mode !== "action") ctl.current.aborted = { code: "origin_changed", message: reason || "页面已离开" };
      await drain(ctl);
      if (!(opts && opts.noDetach)) await withTimeout(hostDetach(tabId), DETACH_TIMEOUT_MS, "detach").catch(() => {});
      if (tabs.get(tabId) === ctl) tabs.delete(tabId);
      persistGuards();
      updateBadge();
    }

    // abortScript 终止正在执行的脚本（拒绝/超时/离开授权来源）。
    async function abortScript(ctl, code, message) {
      const st = ctl.current;
      if (!st || st.aborted) return;
      st.aborted = { code, message };
      await drain(ctl);
      try { await sendCommand(ctl.tabId, "Runtime.terminateExecution", {}); } catch (_) { /* ignore */ }
      await drain(ctl);
    }

    async function abortAllScripts(reason) {
      for (const ctl of tabs.values()) {
        if (ctl.current) await abortScript(ctl, "session_closed", reason || "连接已关闭");
        else await drain(ctl);
      }
    }

    function requestPaused(ctl, params) {
      const request = params && params.request ? params.request : {};
      const method = String(request.method || "GET").toUpperCase();
      const url = String(request.url || "");
      if (ctl.current && ctl.current.aborted) {
        respond(ctl, params.requestId, false);
        return;
      }
      if (ctl.ended) {
        // 页面已导航/刷新：旧页面的脚本上下文已销毁，新页面请求放行（随后解除调试）。
        respond(ctl, params.requestId, true);
        return;
      }
      // 页面动作按保护期规则判定（像员工亲手点击：允许导航到其他网站，写请求逐次确认）；脚本执行期间更严格。
      const scripting = Boolean(ctl.current) && ctl.current.mode !== "action";
      const decision = ZK.decideRequest({
        phase: scripting ? "script" : "guard", method, url, resourceType: params.resourceType || "",
        expectedOrigin: ctl.origin, blockedHosts, stale: ctl.epoch !== epoch || !status.authenticated,
        mainFrame: params.resourceType === "Document" && (!ctl.mainFrameId || params.frameId === ctl.mainFrameId)
      });
      if (decision === "allow") { respond(ctl, params.requestId, true); return; }
      if (decision === "allow_end") {
        // 主框架导航：页面上下文即将销毁，脚本留下的定时器/回调随之失效 → 放行并结束保护期。
        ctl.ended = true;
        const p = respond(ctl, params.requestId, true);
        p.then(() => endGuard(ctl.tabId, "页面已导航"));
        return;
      }
      if (decision === "fail") { respond(ctl, params.requestId, false); return; }
      if (decision === "abort") {
        respond(ctl, params.requestId, false);
        void abortScript(ctl, "origin_changed", "页面导航到了未授权来源");
        return;
      }
      // confirm：脚本执行中用当前 requestId；保护期内用最近一次脚本的 requestId 与摘要（平台据此做残留确认）。
      const ref = ctl.current ? { requestId: ctl.current.requestId, digest: ctl.current.digest } : ctl.guard;
      const approvalId = ref.requestId + "|" + params.requestId;
      const action = ctl.current && ctl.current.mode === "action" ? ctl.current : null;
      const entry = { requestId: params.requestId, timer: null, inScript: scripting, action, method, url };
      if (action) action.pendingCount++;
      ctl.pending.set(approvalId, entry);
      entry.timer = setT(() => {
        if (!ctl.pending.has(approvalId)) return;
        ctl.pending.delete(approvalId);
        settleActionConfirm(entry, false);
        respond(ctl, params.requestId, false);
        if (entry.inScript && ctl.current) void abortScript(ctl, "request_denied", "平台未在时限内确认请求");
      }, CONFIRM_TIMEOUT_MS);
      sendMessage({
        type: "confirm_request", approvalId, requestId: ref.requestId, tabId: ctl.tabId,
        method, url, resourceType: params.resourceType || "", scriptSha256: ref.digest || "", at: now()
      });
    }

    // settleActionConfirm 记录页面动作引发的请求的确认结论（动作结果里告诉助理哪些请求被允许/拒绝）。
    function settleActionConfirm(entry, allow) {
      const a = entry.action;
      if (!a) return;
      entry.action = null;
      a.pendingCount = Math.max(0, a.pendingCount - 1);
      a.confirmations.push({ method: entry.method, url: entry.url, allow: Boolean(allow) });
    }

    function handleConfirmResult(msg) {
      const approvalId = typeof msg.approvalId === "string" ? msg.approvalId : "";
      if (!approvalId || typeof msg.allow !== "boolean") return;
      for (const ctl of tabs.values()) {
        const entry = ctl.pending.get(approvalId);
        if (!entry) continue;
        if (entry.timer) clearT(entry.timer);
        ctl.pending.delete(approvalId);
        settleActionConfirm(entry, msg.allow);
        respond(ctl, entry.requestId, msg.allow);
        if (!msg.allow && entry.inScript && ctl.current) void abortScript(ctl, "request_denied", "平台拒绝了该请求");
        return;
      }
    }

    function onDebuggerEvent(source, method, params) {
      if (!source || !source.tabId) return;
      if (method === "Runtime.bindingCalled") return onBindingCalled(source.tabId, params || {});
      const ctl = tabs.get(source.tabId);
      if (!ctl) return;
      if (method === "Fetch.requestPaused") requestPaused(ctl, params || {});
    }

    function onDebuggerDetach(source, reason) {
      if (!source || !source.tabId) return;
      dropSession(source.tabId);
      const running = busy.get(source.tabId);
      if (running && !running.aborted) running.aborted = { code: "debugger_detached", message: detachMessage(reason) };
      const ctl = tabs.get(source.tabId);
      if (!ctl) return;
      // 外部断开（员工点了提示条上的「取消」等）：拦截已失效，刷新页面清除脚本留下的定时器/回调（ADR-192）。
      const wasGuard = !ctl.current;
      if (ctl.current && !ctl.current.aborted) ctl.current.aborted = { code: "debugger_detached", message: "调试连接被外部断开：" + String(reason || "unknown") };
      void endGuard(source.tabId, "调试连接被外部断开", { noDetach: true });
      if (wasGuard && reason !== "target_closed") {
        try { chrome.tabs.reload(source.tabId, {}, () => { void chrome.runtime.lastError; }); } catch (_) { /* ignore */ }
      }
    }

    function onTabUpdated(tabId, changeInfo, tab) {
      if (changeInfo && changeInfo.status === "complete" && openWaiters.has(tabId)) openWaiters.get(tabId)();
      if (changeInfo && changeInfo.groupId !== undefined) onTabGroupChanged(tabId, changeInfo.groupId);
      const pageUrl = (changeInfo && changeInfo.url) || (tab && tab.url) || "";
      if (pageUrl && pageUrl.indexOf("zk-pair=") >= 0) detectPairHash(pageUrl);
      if (changeInfo && changeInfo.status === "loading") {
        const sess = dbg.get(tabId);
        if (sess) sess.worldId = 0; // 页面重新加载：隔离环境与元素引用随之失效
        const running = busy.get(tabId);
        if (running) running.navigated = true;
      }
      const ctl = tabs.get(tabId);
      if (!ctl || !changeInfo) return;
      if (changeInfo.status === "loading") ctl.navigated = true;
      if (ctl.current && ctl.current.mode === "action") return; // 动作结束时统一处理导航
      if (ctl.current) {
        if (changeInfo.url && (!ZK.isAllowedUrl(changeInfo.url, blockedHosts) || ZK.originOf(changeInfo.url) !== ctl.origin)) {
          void abortScript(ctl, "origin_changed", "页面在操作期间跳转到未授权来源");
        }
        return;
      }
      // 保护期内：页面开始重新加载（导航/刷新，含不经网络的往返缓存）即结束保护期。
      if (changeInfo.status === "loading") void endGuard(tabId, "页面已刷新或导航");
    }

    function onTabRemoved(tabId) {
      dropSession(tabId);
      const running = busy.get(tabId);
      if (running && !running.aborted) running.aborted = { code: "tab_unavailable", message: "标签页已关闭" };
      if (assistantTabs.delete(tabId)) persistAssistantTabs();
      if (groupedTabs.delete(tabId)) persistGroups();
      const banner = banners.get(tabId);
      if (banner && banner.hideTimer) clearT(banner.hideTimer);
      banners.delete(tabId);
      if (tabs.has(tabId)) void endGuard(tabId, "标签页已关闭", { noDetach: true });
    }

    async function handleEvaluate(msg) {
      const requestId = msg.requestId;
      const invalid = ZK.validateCommand(msg);
      if (invalid) return sendError(requestId, "invalid_request", invalid);
      if (!rememberRequestId(requestId)) return sendError(requestId, "duplicate_request", "该 requestId 已被处理");
      const expectedOrigin = ZK.normalizeOrigin(msg.expectedOrigin);
      let tab;
      try { tab = await getTab(msg.tabId); } catch (err) {
        return sendError(requestId, "tab_unavailable", err.message, { tabId: msg.tabId });
      }
      const urlError = tabUrlError(tab, expectedOrigin);
      if (urlError) {
        return sendError(requestId, urlError.startsWith("当前页面不在允许范围") ? "site_forbidden" : "origin_mismatch", urlError, { url: tab.url || "", tabId: tab.id });
      }
      let ctl = tabs.get(tab.id);
      if ((ctl && ctl.current) || busy.has(tab.id)) return sendError(requestId, "tab_busy", "该标签页正在执行另一个动作", { url: tab.url || "", tabId: tab.id });
      if (ctl && (ctl.origin !== expectedOrigin || ctl.epoch !== epoch)) {
        await endGuard(tab.id, "重新授权");
        ctl = null;
      }
      const started = now();
      const st = { requestId, digest: "", aborted: null };
      let fresh = false;
      if (!ctl) {
        ctl = { tabId: tab.id, origin: expectedOrigin, epoch, mainFrameId: "", current: st, guard: null, pending: new Map(), failWaits: [], ended: false };
        fresh = true;
      } else {
        ctl.current = st;
      }
      tabs.set(tab.id, ctl);
      persistGuards();
      const fail = (code, message, extra) => sendError(requestId, code, message, { url: tab.url || "", tabId: tab.id, scriptSha256: st.digest, ...(extra || {}) });
      let timer = null;
      try {
        st.digest = await sha256Hex(msg.script);
        sendMessage({ type: "activity", phase: "start", requestId, tabId: tab.id, url: tab.url || "", title: tab.title || "", scriptSha256: st.digest, at: started });
        try {
          await wakeTab(tab); // 重新加载过时，下面照常重新检查来源（ADR-506）
        } catch (err) {
          if (err && err.code === "attach_failed") { ctl.ended = true; return fail("attach_failed", err.message); }
          if (err && err.code) return fail(err.code, err.message);
          throw err;
        }
        if (fresh) {
          try {
            await attachDebugger(tab.id);
          } catch (err) {
            ctl.ended = true;
            return fail("attach_failed", err.message);
          }
          try {
            const tree = await sendCommand(tab.id, "Page.getFrameTree", {});
            ctl.mainFrameId = tree && tree.frameTree && tree.frameTree.frame ? String(tree.frameTree.frame.id || "") : "";
          } catch (_) { /* 取不到主框架时按任意 Document 视为主框架（更保守） */ }
          await sendCommand(tab.id, "Fetch.enable", { patterns: [{ urlPattern: "*", requestStage: "Request" }] });
        }
        await showBanner(tab.id);
        const latest = await getTab(tab.id);
        const recheck = tabUrlError(latest, expectedOrigin);
        if (recheck) return fail(recheck.startsWith("当前页面不在允许范围") ? "site_forbidden" : "origin_mismatch", recheck, { url: latest.url || "" });
        tab = latest;
        if (st.aborted) return fail(st.aborted.code, st.aborted.message);
        const timeoutMs = ZK.clampTimeout(msg.timeoutMs);
        let timedOut = false;
        const evaluate = sendCommand(tab.id, "Runtime.evaluate", { expression: msg.script, awaitPromise: true, returnByValue: true, userGesture: false, timeout: timeoutMs });
        const timeoutPromise = new Promise((_, reject) => {
          timer = setT(() => { timedOut = true; reject(new Error("脚本执行超时（" + timeoutMs + "ms）")); }, timeoutMs);
        });
        let result;
        try {
          result = await Promise.race([evaluate, timeoutPromise]);
        } catch (err) {
          const ended = now();
          const extra = { at: ended, durationMs: ended - started };
          if (st.aborted) return fail(st.aborted.code, st.aborted.message, extra);
          return fail(timedOut ? "timeout" : "evaluation_failed", err.message, extra);
        }
        const ended = now();
        const extra = { at: ended, durationMs: ended - started };
        if (st.aborted) return fail(st.aborted.code, st.aborted.message, extra);
        const exception = result && result.exceptionDetails;
        if (exception) {
          const desc = exception.exception && exception.exception.description ? exception.exception.description : (exception.text || "脚本执行异常");
          return fail("evaluation_failed", String(desc), extra);
        }
        const remote = result && result.result ? result.result : null;
        const value = remote && "value" in remote ? remote.value : null;
        let encoded;
        try { encoded = JSON.stringify(value); } catch (_) { return fail("result_not_serializable", "脚本返回值无法序列化为 JSON", extra); }
        if (typeof encoded === "string" && encoded.length > ZK.MAX_RESULT_BYTES) return fail("result_too_large", "脚本返回值超过 1MB 上限", extra);
        sendMessage({
          type: "result", requestId, ok: true, value, typeName: remote ? remote.type : "undefined",
          url: tab.url || "", title: tab.title || "", tabId: tab.id, at: ended, durationMs: ended - started, scriptSha256: st.digest
        });
      } catch (err) {
        const ended = now();
        fail("evaluation_failed", String(err && err.message ? err.message : err), { at: ended, durationMs: ended - started });
      } finally {
        if (timer) clearT(timer);
        // 脚本结束：执行期间挂起的确认按“脚本内”语义失败；随后进入保护期（不解除调试），
        // 脚本留下的定时器/Promise/事件回调发出的请求仍被拦截，直到页面导航/刷新/关闭（ADR-192）。
        for (const [id, entry] of ctl.pending) {
          if (!entry.inScript) continue;
          if (entry.timer) clearT(entry.timer);
          ctl.pending.delete(id);
          respond(ctl, entry.requestId, false);
        }
        await drain(ctl);
        if (ctl.current === st) ctl.current = null;
        scheduleBannerHide(tab.id);
        if (ctl.ended || ctl.navigated) {
          await endGuard(tab.id, ctl.navigated ? "页面已导航" : "执行失败");
        } else {
          // 断线后保护期仍保留：需要确认的请求按 stale 本地拒绝。
          ctl.guard = { requestId, digest: st.digest };
        }
        persistGuards();
        updateBadge();
      }
    }

    // ---------------- 调试器会话与结构化页面动作（第 21.10.2 节，ADR-471） ----------------

    function actionError(code, message) {
      const err = new Error(message);
      err.code = code;
      return err;
    }

    function persistAssistantTabs() {
      chrome.storage.session.set({ assistantTabs: Array.from(assistantTabs) }).catch(() => {});
    }

    function dropSession(tabId) {
      const sess = dbg.get(tabId);
      if (!sess) return;
      if (sess.idleTimer) clearT(sess.idleTimer);
      dbg.delete(tabId);
    }

    // detachMessage 把外部断开调试的原因翻成给助理/员工看的说明。
    function detachMessage(reason) {
      if (reason === "canceled_by_user") {
        return "员工点了浏览器顶部「正在调试此浏览器」提示条上的「取消」，调试连接已断开，本次操作已停止。请先向员工说明需要操作这个网页的原因，征得同意后再重试（重试时提示条会再次出现）。";
      }
      if (reason === "target_closed") return "标签页已关闭，本次操作已停止。";
      return "调试连接被断开（" + String(reason || "未知原因") + "），本次操作已停止。如果员工打开了开发者工具，请等其关闭后重试。";
    }

    function attachMessage(raw) {
      const text = String(raw || "");
      if (/already attached/i.test(text)) return "该标签页已被开发者工具或其他调试扩展占用，无法操作。请员工关闭这个标签页的开发者工具（F12）后重试。";
      if (/cannot access|cannot attach/i.test(text)) return "浏览器不允许调试这个页面（浏览器内部页面或其他扩展的页面）。";
      return "附加调试器失败：" + text;
    }

    // attachDebugger 附加调试器（同一标签页复用会话）；我们自己残留的会话（Service Worker 重启后）先解除再附加一次。
    async function attachDebugger(tabId) {
      let sess = dbg.get(tabId);
      if (sess && sess.ready) {
        if (sess.idleTimer) { clearT(sess.idleTimer); sess.idleTimer = null; }
        return sess;
      }
      if (sess && sess.pending) { await sess.pending; return sess; }
      sess = { ready: false, pending: null, worldId: 0, idleTimer: null };
      dbg.set(tabId, sess);
      const attachOnce = () => withTimeout(cb((done) => chrome.debugger.attach({ tabId }, "1.3", done)), ATTACH_TIMEOUT_MS, "附加调试器超时");
      sess.pending = (async () => {
        try {
          await attachOnce();
        } catch (err) {
          if (!/already attached/i.test(String(err && err.message))) throw err;
          await new Promise((resolve) => {
            try { chrome.debugger.detach({ tabId }, () => { void chrome.runtime.lastError; resolve(); }); } catch (_) { resolve(); }
          });
          await attachOnce();
        }
      })();
      try {
        await sess.pending;
        sess.ready = true;
        sess.pending = null;
        return sess;
      } catch (err) {
        if (dbg.get(tabId) === sess) dbg.delete(tabId);
        throw actionError("attach_failed", attachMessage(err && err.message));
      }
    }

    // scheduleIdleDetach：不在保护期的标签页空闲后解除调试（提示条消失）；保护期由导航/刷新/关闭结束（ADR-192）。
    function scheduleIdleDetach(tabId) {
      const sess = dbg.get(tabId);
      if (!sess || tabs.has(tabId)) return;
      if (sess.idleTimer) clearT(sess.idleTimer);
      sess.idleTimer = setT(() => {
        if (dbg.get(tabId) !== sess || busy.has(tabId) || tabs.has(tabId)) return;
        void hostDetach(tabId);
      }, IDLE_DETACH_MS);
    }

    // ensureWorld 返回主框架隔离环境的 executionContextId（页面脚本看不到其中的变量与元素引用）。
    async function ensureWorld(tabId) {
      const sess = dbg.get(tabId);
      if (!sess) throw actionError("debugger_detached", "调试连接已断开");
      if (sess.worldId) return sess.worldId;
      const tree = await sendCommand(tabId, "Page.getFrameTree", {});
      const frameId = tree && tree.frameTree && tree.frameTree.frame ? String(tree.frameTree.frame.id || "") : "";
      if (!frameId) throw actionError("tab_unavailable", "读取页面框架失败");
      const world = await sendCommand(tabId, "Page.createIsolatedWorld", { frameId, worldName: Page.WORLD_NAME || "zk-agent", grantUniveralAccess: false });
      if (!world || !world.executionContextId) throw actionError("tab_unavailable", "创建隔离环境失败");
      if (Page.BANNER_BINDING) {
        // 横幅「停止」通道：只装进本隔离环境（页面脚本调用不到；按环境 ID 注册不需要 Runtime.enable，真实 Chromium 验证），
        // 导航后新建的环境重新注册。
        await sendCommand(tabId, "Runtime.addBinding", { name: Page.BANNER_BINDING, executionContextId: world.executionContextId }).catch(() => { /* 旧浏览器：横幅只显示，停止用弹窗 */ });
      }
      sess.worldId = world.executionContextId;
      return sess.worldId;
    }

    // pageCall 在隔离环境中执行页面库的一个操作；环境已随导航销毁时重建一次（元素引用随之失效）。
    async function pageCall(tabId, op) {
      for (let attempt = 0; ; attempt++) {
        const ctxId = await ensureWorld(tabId);
        let res;
        try {
          res = await sendCommand(tabId, "Runtime.evaluate", { expression: Page.pageExpr(op), contextId: ctxId, returnByValue: true, awaitPromise: true });
        } catch (err) {
          const sess = dbg.get(tabId);
          if (attempt === 0 && sess && /context/i.test(String(err && err.message))) { sess.worldId = 0; continue; }
          throw err;
        }
        if (res && res.exceptionDetails) {
          const ex = res.exceptionDetails;
          throw actionError("action_failed", "页面操作出错：" + String(ex.exception && ex.exception.description ? ex.exception.description : ex.text || "未知错误").slice(0, 300));
        }
        return res && res.result ? res.result.value : undefined;
      }
    }

    // pageResult 把页面库返回的 {error} 翻成动作错误。
    function pageResult(v, ref) {
      if (!v || typeof v !== "object") throw actionError("action_failed", "页面没有返回结果");
      if (!v.error) return v;
      switch (v.error) {
        case "ref_not_found":
        case "ref_stale":
          throw actionError("ref_not_found", "元素引用 " + ref + " 已失效（页面已变化、已导航或尚未读取），请先用 browser_read（outline）重新读取页面再操作。");
        case "obscured":
          throw actionError("element_not_interactable", "元素 " + ref + " 被其他元素遮挡" + (v.by ? "（" + v.by + "）" : "") + "，可先关闭弹窗或滚动后重新读取。");
        case "not_visible": throw actionError("element_not_interactable", "元素 " + ref + " 当前不可见。");
        case "disabled": throw actionError("element_not_interactable", "元素 " + ref + " 已禁用或只读。");
        case "not_editable": throw actionError("element_not_interactable", "元素 " + ref + " 不能输入文字（只能对输入框、文本框或可编辑区域输入）。");
        case "not_focusable": throw actionError("element_not_interactable", "元素 " + ref + " 无法获得焦点。");
        case "not_select": throw actionError("element_not_interactable", "元素 " + ref + " 不是下拉框（<select>）；自定义下拉请先 browser_click 打开，再点击其中的选项。");
        case "option_not_found": throw actionError("option_not_found", "下拉框中没有这个选项。可选：" + (Array.isArray(v.options) ? v.options.join("、") : ""));
      }
      throw actionError("action_failed", "页面操作失败：" + String(v.error));
    }

    // wakeTab 在动作前确保页面能响应（ADR-499、ADR-506）：丢弃的标签页重新加载；其余先用一条轻量命令探测，
    // 没有回应就经调试协议恢复为活动状态再探测。旧版 Edge 的 "睡眠标签页" 不报 discarded / frozen（Edge 159 报 frozen，ADR-515 真机验证），发给页面的命令一直挂起，
    // 只能靠探测发现。唤醒后仍没有回应时：助理打开的标签页重新加载；员工自己的标签页不重新加载（可能丢失员工填写的内容），
    // 直接报 timeout，不再等满动作时限。都不切换员工当前看的标签页。返回是否重新加载过（调用方据此重新检查来源）。
    async function wakeTab(tab) {
      if (tab.discarded) {
        await reloadTab(tab.id);
        return true;
      }
      await attachDebugger(tab.id);
      if (tab.frozen) await setActive(tab.id);
      if (await responsive(tab.id)) return false;
      await setActive(tab.id);
      if (await responsive(tab.id)) return false;
      if (assistantTabs.has(tab.id)) {
        await reloadTab(tab.id);
        return true;
      }
      throw actionError("timeout", UNRESPONSIVE_MESSAGE);
    }

    async function reloadTab(tabId) {
      try { await cb((done) => chrome.tabs.reload(tabId, {}, done)); } catch (_) { return; }
      await sleep(ACTION_SETTLE_MS);
      await waitTabComplete(tabId, NAV_LOAD_TIMEOUT_MS);
    }

    async function setActive(tabId) {
      await withTimeout(sendCommand(tabId, "Page.setWebLifecycleState", { state: "active" }), WAKE_PROBE_MS, "timeout").catch(() => { /* 不支持或没有回应时照常探测 */ });
    }

    // responsive 报告页面能否在 WAKE_PROBE_MS 内于隔离环境中执行一条最简单的表达式（不在页面主环境执行任何代码）。
    async function responsive(tabId) {
      try {
        const probe = (async () => {
          const ctxId = await ensureWorld(tabId);
          await sendCommand(tabId, "Runtime.evaluate", { expression: "1", contextId: ctxId, returnByValue: true });
        })();
        await withTimeout(probe, WAKE_PROBE_MS, WAKE_PROBE_TIMEOUT);
        return true;
      } catch (err) {
        // 只有超时说明页面没有回应；其他错误（如隔离环境创建失败）交给动作本身报告。
        return !(err && err.message === WAKE_PROBE_TIMEOUT);
      }
    }

    // rechecked 在标签页重新加载后重新读取并检查来源：会话过期等原因可能跳到别的网站，不能对它执行动作。
    async function rechecked(tab, expectedOrigin) {
      const latest = await getTab(tab.id);
      const err = tabUrlError(latest, expectedOrigin);
      if (err) throw actionError(err.startsWith("当前页面不在允许范围") ? "site_forbidden" : "origin_mismatch", err);
      return latest;
    }

    async function waitTabComplete(tabId, ms) {
      const deadline = now() + ms;
      for (;;) {
        let t;
        try { t = await getTab(tabId); } catch (_) { return null; }
        if (t.status === "complete" || now() >= deadline) return t;
        await sleep(100);
      }
    }

    async function pressKey(tabId, key) {
      const [code, vk, text] = Page.KEYS[key];
      const k = key === "Space" ? " " : key;
      const down = { type: text ? "keyDown" : "rawKeyDown", key: k, code, windowsVirtualKeyCode: vk, nativeVirtualKeyCode: vk };
      if (text) { down.text = text; down.unmodifiedText = text; }
      await sendCommand(tabId, "Input.dispatchKeyEvent", down);
      await sendCommand(tabId, "Input.dispatchKeyEvent", { type: "keyUp", key: k, code, windowsVirtualKeyCode: vk, nativeVirtualKeyCode: vk });
    }

    async function typeText(tabId, text, st) {
      for (const ch of Array.from(text)) {
        if (st.aborted) return;
        if (ch === "\n") { await pressKey(tabId, "Enter"); continue; }
        if (ch === "\r") continue;
        await sendCommand(tabId, "Input.dispatchKeyEvent", { type: "keyDown", key: ch, text: ch, unmodifiedText: ch });
        await sendCommand(tabId, "Input.dispatchKeyEvent", { type: "keyUp", key: ch });
      }
    }

    async function clickAt(tabId, x, y) {
      await sendCommand(tabId, "Input.dispatchMouseEvent", { type: "mouseMoved", x, y, button: "none", buttons: 0 });
      await sendCommand(tabId, "Input.dispatchMouseEvent", { type: "mousePressed", x, y, button: "left", buttons: 1, clickCount: 1 });
      await sendCommand(tabId, "Input.dispatchMouseEvent", { type: "mouseReleased", x, y, button: "left", buttons: 0, clickCount: 1 });
    }

    async function captureScreenshot(tabId, fullPage) {
      const metrics = await sendCommand(tabId, "Page.getLayoutMetrics", {});
      const plan = Page.screenshotPlan(metrics, fullPage);
      for (const quality of [80, 60, 40, 25]) {
        const res = await withTimeout(sendCommand(tabId, "Page.captureScreenshot", {
          format: "jpeg", quality, clip: plan.clip, captureBeyondViewport: plan.fullPage, fromSurface: true
        }), 15000, "截图超时").catch((err) => {
          if (/截图超时/.test(String(err && err.message))) {
            throw actionError("screenshot_failed", "截图超时：浏览器通常不绘制后台或最小化窗口中的标签页。请员工切换到该标签页后重试，或改用 browser_read 读取文字。");
          }
          throw err;
        });
        const data = res && typeof res.data === "string" ? res.data : "";
        if (!data) throw actionError("screenshot_failed", "浏览器没有返回截图");
        const bytes = Page.base64Bytes(data);
        if (bytes.length > Page.MAX_SCREENSHOT_BYTES) continue;
        const size = Page.jpegSize(bytes) || { width: Math.round(plan.clip.width * plan.clip.scale), height: Math.round(plan.clip.height * plan.clip.scale) };
        return { mediaType: "image/jpeg", data, width: size.width, height: size.height, bytes: bytes.length, fullPage: plan.fullPage, quality };
      }
      throw actionError("result_too_large", "截图超过 1.5 MB 上限，请不要用整页截图，或改用 browser_read 读取文字。");
    }

    // runAction 执行一个动作的主体（调试器已附加）；返回结果 data。
    async function runAction(st, tab, action, args) {
      const tabId = tab.id;
      const check = () => { if (st.aborted) throw actionError(st.aborted.code, st.aborted.message); };
      switch (action) {
        case "read": {
          const mode = args.mode === "outline" ? "outline" : "text";
          const v = pageResult(await pageCall(tabId, { op: mode, maxChars: args.maxChars || Page.DEFAULT_READ_CHARS }), "");
          return { mode, ...v };
        }
        case "screenshot": {
          // 截图不带横幅：先临时隐藏，截完恢复。
          await pageCall(tabId, { op: "bannerSuspend" }).catch(() => {});
          try { return await captureScreenshot(tabId, args.fullPage === true); } finally {
            await pageCall(tabId, { op: "bannerResume" }).catch(() => {});
          }
        }
        case "wait": {
          const timeoutMs = Math.min(Number(args.timeoutMs) || 10000, Page.MAX_WAIT_MS);
          const deadline = now() + timeoutMs;
          const started = now();
          for (;;) {
            check();
            let r = null;
            try { r = await pageCall(tabId, { op: "check", kind: args.for, text: args.text, ref: args.ref }); } catch (err) {
              check();
              if (err && err.code === "debugger_detached") throw err; // 导航中短暂不可用：继续等待
            }
            if (r && r.ok === true) return { waited: args.for, durationMs: now() - started };
            if (now() >= deadline) {
              const what = args.for === "text" ? "页面上没有出现「" + args.text + "」" : args.for === "ref" ? "元素 " + args.ref + " 没有出现" : "页面没有加载完成";
              throw actionError("timeout", "等待超时（" + timeoutMs + " 毫秒）：" + what + "。");
            }
            await sleep(250);
          }
        }
        case "scroll": {
          if (args.ref) return pageResult(await pageCall(tabId, { op: "scrollTo", ref: args.ref }), args.ref);
          // 在视口中心发滚轮事件：滚动的是指针下最内层可滚动区域（与员工用滚轮一致，内嵌滚动面板也能滚）。
          const m = await sendCommand(tabId, "Page.getLayoutMetrics", {});
          const vv = (m && m.cssVisualViewport) || {};
          const w = Number(vv.clientWidth) > 0 ? vv.clientWidth : 800;
          const h = Number(vv.clientHeight) > 0 ? vv.clientHeight : 600;
          const delta = Math.max(200, Math.round(h * 0.8)) * (args.direction === "up" ? -1 : 1);
          await sendCommand(tabId, "Input.dispatchMouseEvent", { type: "mouseWheel", x: Math.round(w / 2), y: Math.round(h / 2), deltaX: 0, deltaY: delta });
          await sleep(ACTION_SETTLE_MS);
          return pageResult(await pageCall(tabId, { op: "scrollState" }), "");
        }
        case "click": {
          let target;
          try {
            target = pageResult(await pageCall(tabId, { op: "resolve", ref: args.ref }), args.ref);
            check();
            await clickAt(tabId, target.x, target.y);
          } finally {
            // resolve 时临时隐藏了横幅（避免挡住页面顶部的元素）：点击后恢复；页面已导航时横幅随旧页面消失。
            await pageCall(tabId, { op: "bannerResume" }).catch(() => {});
          }
          return { clicked: { ref: args.ref, role: target.role || "", name: target.name || "" } };
        }
        case "type": {
          const f = pageResult(await pageCall(tabId, { op: "focusEdit", ref: args.ref }), args.ref);
          check();
          await typeText(tabId, args.text, st);
          check();
          const v = pageResult(await pageCall(tabId, { op: "value", ref: args.ref }).catch(() => ({ length: 0 })), args.ref);
          const out = { typed: Array.from(args.text).length, length: v.length };
          if (!f.password) out.value = v.value;
          return out;
        }
        case "select": {
          const v = pageResult(await pageCall(tabId, { op: "select", ref: args.ref, value: args.value }), args.ref);
          return { selected: { value: v.value, label: v.label } };
        }
        case "press": {
          if (args.ref) pageResult(await pageCall(tabId, { op: "focus", ref: args.ref }), args.ref);
          check();
          await pressKey(tabId, args.key);
          return { pressed: args.key };
        }
      }
      throw actionError("invalid_request", "未知的页面动作");
    }

    // waitActionSettled：写操作后等待页面响应，并等待它引发的提交请求被员工确认（最长与逐次确认超时一致）。
    async function waitActionSettled(st) {
      await sleep(ACTION_SETTLE_MS);
      const deadline = now() + CONFIRM_TIMEOUT_MS + 5000;
      while (st.pendingCount > 0 && !st.aborted && now() < deadline) await sleep(100);
    }

    async function handlePageAction(msg) {
      const requestId = msg.requestId;
      const invalid = ZK.validateCommand(msg);
      if (invalid) return sendError(requestId, "invalid_request", invalid);
      if (!rememberRequestId(requestId)) return sendError(requestId, "duplicate_request", "该 requestId 已被处理");
      const action = msg.action;
      const args = msg.args || {};
      const write = Page.isWriteAction(action);
      const expectedOrigin = ZK.normalizeOrigin(msg.expectedOrigin);
      const started = now();
      const fail = (code, message, extra) => sendError(requestId, code, message, { tabId: msg.tabId, action, at: now(), durationMs: now() - started, ...(extra || {}) });
      const st = { requestId, digest: write ? msg.digest : "", aborted: null, mode: "action", pendingCount: 0, confirmations: [], navigated: false };
      let tab;
      try { tab = await getTab(msg.tabId); } catch (err) {
        return fail("tab_unavailable", "标签页不存在或已关闭：" + err.message);
      }
      const prior = tabs.get(tab.id);
      if ((prior && prior.current) || busy.has(tab.id)) return fail("tab_busy", "该标签页正在执行另一个动作，请等它结束后再试", { url: tab.url || "" });
      // 平台下发写操作时已把该标签页的保护记录换成本次动作：同步本地保护期引用，避免之后的确认请求对不上。
      if (write && prior) prior.guard = { requestId, digest: st.digest };
      if (action === "close") {
        if (!assistantTabs.has(tab.id)) return fail("site_forbidden", "只能关闭助理打开的标签页（browser_open 打开的），员工自己打开的标签页不能关闭。", { url: tab.url || "" });
        selfCloseAt = now();
        try { await cb((done) => chrome.tabs.remove(tab.id, done)); } catch (err) { return fail("tab_unavailable", err.message); }
        assistantTabs.delete(tab.id);
        persistAssistantTabs();
        return sendMessage({ type: "pageActionResult", requestId, ok: true, action, tabId: tab.id, url: tab.url || "", title: tab.title || "", data: { closed: true }, at: now(), durationMs: now() - started });
      }
      const urlError = tabUrlError(tab, expectedOrigin);
      if (urlError) return fail(urlError.startsWith("当前页面不在允许范围") ? "site_forbidden" : "origin_mismatch", urlError, { url: tab.url || "" });
      busy.set(tab.id, st);
      updateBadge();
      let ctl = null;
      // run 执行动作主体，返回结果数据。
      const run = async () => {
        let data;
        if (await wakeTab(tab)) tab = await rechecked(tab, expectedOrigin);
        if (action === "back") {
          try { await cb((done) => chrome.tabs.goBack(tab.id, done)); } catch (err) {
            throw actionError("navigation_failed", "没有可以后退的页面：" + err.message);
          }
          await sleep(ACTION_SETTLE_MS);
          await waitTabComplete(tab.id, NAV_LOAD_TIMEOUT_MS);
          data = { back: true };
        } else if (write) {
          ctl = tabs.get(tab.id);
          if (ctl && (ctl.origin !== expectedOrigin || ctl.epoch !== epoch)) { await endGuard(tab.id, "重新授权"); ctl = null; }
          const fresh = !ctl;
          if (fresh) ctl = { tabId: tab.id, origin: expectedOrigin, epoch, mainFrameId: "", current: st, guard: null, pending: new Map(), failWaits: [], ended: false };
          else ctl.current = st;
          tabs.set(tab.id, ctl);
          persistGuards();
          try { await attachDebugger(tab.id); } catch (err) { ctl.ended = true; throw err; }
          await showBanner(tab.id);
          if (fresh) {
            try {
              const tree = await sendCommand(tab.id, "Page.getFrameTree", {});
              ctl.mainFrameId = tree && tree.frameTree && tree.frameTree.frame ? String(tree.frameTree.frame.id || "") : "";
            } catch (_) { /* 取不到主框架时按任意 Document 视为主框架（更保守） */ }
            // 第二道闸（第 21.10.2 节）：动作引发的提交/修改请求与第 20.6.5 节相同，逐次确认。
            await sendCommand(tab.id, "Fetch.enable", { patterns: [{ urlPattern: "*", requestStage: "Request" }] });
          }
          data = await runAction(st, tab, action, args);
          await waitActionSettled(st);
          if (st.aborted) throw actionError(st.aborted.code, st.aborted.message);
          if (st.confirmations.length) data.confirmations = st.confirmations.slice();
          if (st.navigated || ctl.navigated) {
            data.navigated = true;
            await waitTabComplete(tab.id, NAV_LOAD_TIMEOUT_MS);
          }
        } else {
          await attachDebugger(tab.id);
          if (action !== "screenshot") await showBanner(tab.id);
          if (st.aborted) throw actionError(st.aborted.code, st.aborted.message);
          data = await runAction(st, tab, action, args);
        }
        return data;
      };
      try {
        let timer;
        const deadline = new Promise((_, reject) => {
          timer = setT(() => {
            if (!st.aborted) st.aborted = { code: "timeout", message: UNRESPONSIVE_MESSAGE };
            reject(actionError("timeout", UNRESPONSIVE_MESSAGE));
          }, PAGE_ACTION_DEADLINE_MS[action] || 25000);
        });
        let data;
        try { data = await Promise.race([run(), deadline]); } finally { clearT(timer); }
        if (st.aborted) throw actionError(st.aborted.code, st.aborted.message);
        let latest = tab;
        try { latest = await getTab(tab.id); } catch (_) { /* 用动作前的信息 */ }
        const ended = now();
        sendMessage({ type: "pageActionResult", requestId, ok: true, action, tabId: tab.id, url: latest.url || "", title: latest.title || "", data, at: ended, durationMs: ended - started });
      } catch (err) {
        const e = st.aborted || { code: err && err.code ? err.code : "action_failed", message: String(err && err.message ? err.message : err) };
        let code = e.code;
        let message = e.message;
        if (/not attached/i.test(message) && !st.aborted) { code = "debugger_detached"; message = "调试连接已断开，本次操作已停止，请重试。"; }
        fail(code, message, { url: tab.url || "" });
        // 页面没有回应：解除调试，让卡住的调试命令结束；下次动作重新附加（ADR-499）。
        if (code === "timeout" && st.aborted && st.aborted.message === UNRESPONSIVE_MESSAGE) {
          if (ctl) ctl.ended = true;
          await withTimeout(hostDetach(tab.id), DETACH_TIMEOUT_MS, "detach").catch(() => {});
        }
      } finally {
        if (busy.get(tab.id) === st) busy.delete(tab.id);
        updateBadge();
        scheduleBannerHide(tab.id);
        if (ctl) {
          if (ctl.current === st) ctl.current = null;
          if (tabs.get(tab.id) === ctl) {
            if (ctl.ended || ctl.navigated) await endGuard(tab.id, ctl.navigated ? "页面已导航" : "执行失败");
            else ctl.guard = { requestId, digest: st.digest };
          }
          persistGuards();
          updateBadge();
        }
        scheduleIdleDetach(tab.id);
      }
    }

    // ---------------- 专用标签组、页内横幅与叫停（第 21.10.5 节，ADR-475） ----------------

    function persistGroups() {
      chrome.storage.session.set({ assistantGroups: { groups: Array.from(groups), tabs: Array.from(groupedTabs) } }).catch(() => {});
    }

    function isOurGroup(groupId) {
      for (const g of groups.values()) if (g === groupId) return true;
      return false;
    }

    function groupTitle() { return assistantName + " 正在工作"; }

    // addToGroup 把助理打开的标签页放进本窗口的助理标签组（没有或已被关闭时新建）；失败不影响打开网页。
    async function addToGroup(tab) {
      if (!chrome.tabGroups || !chrome.tabs || typeof chrome.tabs.group !== "function" || !tab || !Number.isInteger(tab.id)) return null;
      const windowId = Number.isInteger(tab.windowId) ? tab.windowId : -1;
      pendingGroup.add(tab.id);
      try {
        let gid = groups.get(windowId);
        if (gid !== undefined) {
          try { await cb((done) => chrome.tabGroups.get(gid, done)); } catch (_) { groups.delete(windowId); gid = undefined; }
        }
        if (gid !== undefined) {
          await cb((done) => chrome.tabs.group({ groupId: gid, tabIds: [tab.id] }, done));
        } else {
          const opts = { tabIds: [tab.id] };
          if (windowId >= 0) opts.createProperties = { windowId };
          gid = await cb((done) => chrome.tabs.group(opts, done));
          await cb((done) => chrome.tabGroups.update(gid, { title: groupTitle(), color: Page && Page.GROUP_COLOR ? Page.GROUP_COLOR : "blue", collapsed: false }, done));
        }
        groups.set(windowId, gid);
        groupedTabs.add(tab.id);
        persistGroups();
        return gid;
      } catch (_) {
        return null;
      } finally {
        pendingGroup.delete(tab.id);
      }
    }

    // onTabGroupRemoved：员工关闭助理标签组（或其所在窗口）= 叫停当前动作；助理自己关掉组里最后一个标签页导致的消失不算。
    function onTabGroupRemoved(group) {
      const id = group && group.id;
      let ours = false;
      for (const [w, g] of groups) if (g === id) { groups.delete(w); ours = true; }
      if (!ours) return;
      persistGroups();
      if (now() - selfCloseAt < SELF_CLOSE_GRACE_MS) return;
      userStop("group_closed");
    }

    // onTabGroupChanged：员工把助理的标签页拖出助理标签组 = 员工接管该标签页（不再是助理打开的，进行中的动作停止）。
    function onTabGroupChanged(tabId, groupId) {
      if (!groupedTabs.has(tabId) || pendingGroup.has(tabId) || isOurGroup(groupId)) return;
      groupedTabs.delete(tabId);
      persistGroups();
      if (assistantTabs.delete(tabId)) persistAssistantTabs();
      const running = busy.get(tabId);
      const ctl = tabs.get(tabId);
      if ((running && !running.aborted) || (ctl && ctl.current)) userStop("tab_taken_over", tabId);
    }

    function bannerText() { return assistantName + "正在操作此页面"; }

    // showBanner 在被操作的标签页顶部显示横幅（隔离环境中的 closed Shadow DOM）；失败不影响动作。
    async function showBanner(tabId) {
      if (!Page || typeof Page.pageExpr !== "function" || !dbg.get(tabId)) return;
      const prev = banners.get(tabId);
      if (prev && prev.hideTimer) { clearT(prev.hideTimer); prev.hideTimer = null; }
      banners.set(tabId, prev || { hideTimer: null });
      try {
        await pageCall(tabId, { op: "bannerShow", text: bannerText(), stop: "停止", binding: Page.BANNER_BINDING });
      } catch (_) { /* 页面不允许注入（如正在导航）：只靠调试提示条与工具栏徽标 */ }
    }

    // scheduleBannerHide：动作结束后稍等再移除横幅（连续动作之间不闪烁）。
    function scheduleBannerHide(tabId) {
      const b = banners.get(tabId);
      if (!b) return;
      if (b.hideTimer) clearT(b.hideTimer);
      b.hideTimer = setT(() => {
        if (banners.get(tabId) !== b) return;
        if (busy.has(tabId) || (tabs.get(tabId) && tabs.get(tabId).current)) return;
        void hideBanner(tabId);
      }, BANNER_LINGER_MS);
    }

    async function hideBanner(tabId) {
      const b = banners.get(tabId);
      if (b && b.hideTimer) clearT(b.hideTimer);
      banners.delete(tabId);
      const sess = dbg.get(tabId);
      if (!sess || !sess.worldId) return; // 页面已导航：横幅随旧页面消失
      try { await pageCall(tabId, { op: "bannerHide" }); } catch (_) { /* ignore */ }
    }

    // onBindingCalled：横幅上的「停止」（只接受来自本插件隔离环境的调用）。
    function onBindingCalled(tabId, params) {
      if (!Page || params.name !== Page.BANNER_BINDING) return;
      const sess = dbg.get(tabId);
      if (!sess || !sess.worldId || params.executionContextId !== sess.worldId) return;
      userStop("banner", tabId);
    }

    // userStop 叫停：本地立即中止进行中的动作与脚本（以 user_stopped 失败、拒绝挂起的提交请求），移除横幅，
    // 再通知平台暂停相关任务的浏览器动作（平台支持 user_stop 时）。员工接管单个标签页（tab_taken_over）只中止该标签页。
    function userStop(reason, tabId) {
      const scope = reason === "tab_taken_over" ? tabId : undefined;
      for (const [id, st] of busy) {
        if (scope !== undefined && id !== scope) continue;
        if (!st.aborted) st.aborted = { code: "user_stopped", message: STOP_MESSAGE };
      }
      for (const ctl of tabs.values()) {
        if (scope !== undefined && ctl.tabId !== scope) continue;
        if (ctl.current && ctl.current.mode !== "action") void abortScript(ctl, "user_stopped", STOP_MESSAGE);
        else if (ctl.current) void drain(ctl);
      }
      for (const id of Array.from(banners.keys())) {
        if (scope !== undefined && id !== scope) continue;
        void hideBanner(id);
      }
      if (features.has("user_stop")) {
        const frame = { type: "user_stop", reason: STOP_REASONS[reason] ? reason : "banner", at: now() };
        if (Number.isInteger(tabId)) frame.tabId = tabId;
        sendMessage(frame);
      }
      updateBadge();
    }

    // ---------------- 企业托管配置（chrome.storage.managed，ADR-475） ----------------

    function hostOfUrl(u) {
      try { return new URL(u).hostname.toLowerCase(); } catch (_) { return ""; }
    }

    // loadManaged 读取管理员经组策略下发的配置：platformUrl（https 平台地址）。读取失败或非法按未托管处理。
    async function loadManaged() {
      managed = { url: "", host: "" };
      if (!chrome.storage || !chrome.storage.managed || typeof chrome.storage.managed.get !== "function") return;
      let m;
      try { m = (await chrome.storage.managed.get(["platformUrl"])) || {}; } catch (_) { return; }
      const raw = typeof m.platformUrl === "string" ? m.platformUrl.trim() : "";
      if (!raw) return;
      let u;
      try { u = new URL(raw); } catch (_) { return; }
      if (u.protocol !== "https:" || u.username || u.password || !u.hostname) return;
      managed = { url: u.origin, host: u.hostname.toLowerCase() };
    }

    async function reloadManaged() {
      await loadManaged();
      if (pendingPair && managed.host && pendingPair.host !== managed.host) await dismissPair();
      for (const fn of listeners) { try { fn(snapshot()); } catch (_) { /* ignore */ } }
    }

    // ---------------- 配对（ADR-191） ----------------
    function detectPairHash(pageUrl) {
      const p = ZK.parsePairHash(pageUrl);
      if (!p) return;
      if (managed.host && p.host !== managed.host) return; // 企业托管：只接受预置平台的连接码
      if (pendingPair && pendingPair.code === p.code) return;
      pendingPair = { ...p, at: now() };
      chrome.storage.session.set({ pendingPair }).catch(() => {});
      updateBadge();
      for (const fn of listeners) { try { fn(snapshot()); } catch (_) { /* ignore */ } }
    }

    // pair 用连接码换取长期设备凭据。code/bridgeUrl 缺省时使用页面传来的待确认连接码。
    function pair(code, bridgeUrl) {
      const c = ZK.normalizePairCode(code || (pendingPair && pendingPair.code));
      const b = bridgeUrl || (pendingPair && pendingPair.bridgeUrl) || (managed.url ? ZK.bridgeUrlFromPlatform(managed.url) : "");
      if (!c) return Promise.reject(new Error("连接码格式不正确（8 位字母数字，如 ABCD-EFGH）"));
      if (!b) return Promise.reject(new Error("缺少平台地址"));
      if (managed.host && hostOfUrl(b) !== managed.host) return Promise.reject(new Error("企业已为这台浏览器预置了平台 " + managed.host + "，只能连接到该平台"));
      clearReconnect();
      if (socket) closeSocket("pairing");
      return new Promise((resolve, reject) => {
        pairing = { code: c, bridgeUrl: b, resolve, reject };
        ensureSocket().catch((err) => failPairing(String(err && err.message ? err.message : err)));
      });
    }

    async function dismissPair() {
      pendingPair = null;
      await chrome.storage.session.remove(["pendingPair"]);
      updateBadge();
    }

    async function disconnect() {
      autoConnect = false;
      legacy.autoConnect = false;
      await persistConfig();
      closeSocket("user_disconnected");
      setStatus("disconnected", { authenticated: false, connectedAt: null, lastError: "" });
    }

    async function reconnect() {
      autoConnect = true;
      if (!device) legacy.autoConnect = true;
      await persistConfig();
      connectAttempt = 0;
      await ensureSocket();
    }

    async function forget() {
      await disconnect();
      device = null;
      await chrome.storage.local.remove(["bridgeDevice"]);
      setStatus("disconnected", { userName: "" });
    }

    // connectLegacy：一次性会话令牌（旧流程，保留兼容）。
    async function connectLegacy(wsUrl, token) {
      let url;
      try { url = new URL(String(wsUrl || "").trim()); } catch (_) { return { ok: false, error: "地址格式错误" }; }
      if (url.protocol !== "wss:") return { ok: false, error: "地址必须使用 wss://" };
      if (url.username || url.password) return { ok: false, error: "地址不能包含凭据" };
      if (!token) return { ok: false, error: "请填写接入令牌" };
      legacy = { wsUrl: url.toString(), token: String(token).trim(), autoConnect: true };
      await chrome.storage.session.set({ bridgeToken: legacy.token });
      autoConnect = true;
      await persistConfig();
      if (socket) closeSocket("reconnect");
      await ensureSocket();
      return { ok: true, status: snapshot() };
    }

    async function handlePopupMessage(message) {
      if (!message || typeof message !== "object") return { ok: false, error: "消息无效" };
      switch (message.type) {
        case "status": return { ok: true, status: snapshot() };
        case "pair":
          try { return { ok: true, status: await pair(message.code, message.bridgeUrl || ZK.bridgeUrlFromPlatform(message.platform || "")) }; } catch (err) {
            return { ok: false, error: err.message, status: snapshot() };
          }
        case "dismissPair": await dismissPair(); return { ok: true, status: snapshot() };
        case "disconnect": await disconnect(); return { ok: true, status: snapshot() };
        case "reconnect": await reconnect(); return { ok: true, status: snapshot() };
        case "forget": await forget(); return { ok: true, status: snapshot() };
        case "connect": return connectLegacy(message.wsUrl, message.token);
        case "stopAssistant": userStop("popup"); return { ok: true, status: snapshot() };
        case "openPlatform":
          if (!managed.url) return { ok: false, error: "没有企业预置的平台地址", status: snapshot() };
          try { await cb((done) => chrome.tabs.create({ url: managed.url + "/me/browser", active: true }, done)); } catch (err) {
            return { ok: false, error: err.message, status: snapshot() };
          }
          return { ok: true, status: snapshot() };
      }
      return { ok: false, error: "未知消息类型" };
    }

    function onAlarm() {
      if (!autoConnect || !canConnect()) return;
      if (!socket) ensureSocket().catch(() => {});
      else if (socket.readyState === OPEN && status.authenticated) sendMessage({ type: "ping", at: now() });
    }

    async function start() {
      await load();
      if (autoConnect && canConnect()) await ensureSocket();
    }

    return {
      start, load, ensureSocket, handlePopupMessage, onAlarm,
      onDebuggerEvent, onDebuggerDetach, onTabUpdated, onTabRemoved, onTabGroupRemoved, reloadManaged,
      snapshot, subscribe: (fn) => { listeners.add(fn); return () => listeners.delete(fn); },
      _tabs: tabs
    };
  }

  return { create };
});
