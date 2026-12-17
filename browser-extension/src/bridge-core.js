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

  function create(deps) {
    const chrome = deps.chrome;
    const WS = deps.WebSocket;
    const ZK = deps.ZKBridge;
    const now = deps.now || (() => Date.now());
    const setT = deps.setTimeout || setTimeout;
    const clearT = deps.clearTimeout || clearTimeout;
    const setI = deps.setInterval || setInterval;
    const clearI = deps.clearInterval || clearInterval;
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
    const listeners = new Set();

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
      if (status.state === "connected") return setBadge(guardCount() > 0 ? String(guardCount()) : "ON", guardCount() > 0 ? "#97520A" : "#1A7F4B");
      return setBadge("", null);
    }

    function guardCount() {
      let n = 0;
      for (const ctl of tabs.values()) if (!ctl.current) n++;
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
        blockedHosts
      };
    }

    // ---------------- 存储 ----------------
    async function load() {
      const local = (await chrome.storage.local.get(["bridgeDevice", "bridgeConfig"])) || {};
      const sess = (await chrome.storage.session.get(["bridgeToken", "pendingPair", "guardedTabs"])) || {};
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
      if (ctl.current && !ctl.current.aborted) ctl.current.aborted = { code: "origin_changed", message: reason || "页面已离开" };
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
      const decision = ZK.decideRequest({
        phase: ctl.current ? "script" : "guard", method, url, resourceType: params.resourceType || "",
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
      const entry = { requestId: params.requestId, timer: null, inScript: Boolean(ctl.current) };
      ctl.pending.set(approvalId, entry);
      entry.timer = setT(() => {
        if (!ctl.pending.has(approvalId)) return;
        ctl.pending.delete(approvalId);
        respond(ctl, params.requestId, false);
        if (entry.inScript && ctl.current) void abortScript(ctl, "request_denied", "平台未在时限内确认请求");
      }, CONFIRM_TIMEOUT_MS);
      sendMessage({
        type: "confirm_request", approvalId, requestId: ref.requestId, tabId: ctl.tabId,
        method, url, resourceType: params.resourceType || "", scriptSha256: ref.digest || "", at: now()
      });
    }

    function handleConfirmResult(msg) {
      const approvalId = typeof msg.approvalId === "string" ? msg.approvalId : "";
      if (!approvalId || typeof msg.allow !== "boolean") return;
      for (const ctl of tabs.values()) {
        const entry = ctl.pending.get(approvalId);
        if (!entry) continue;
        if (entry.timer) clearT(entry.timer);
        ctl.pending.delete(approvalId);
        respond(ctl, entry.requestId, msg.allow);
        if (!msg.allow && entry.inScript && ctl.current) void abortScript(ctl, "request_denied", "平台拒绝了该请求");
        return;
      }
    }

    function onDebuggerEvent(source, method, params) {
      if (!source || !source.tabId) return;
      const ctl = tabs.get(source.tabId);
      if (!ctl) return;
      if (method === "Fetch.requestPaused") requestPaused(ctl, params || {});
    }

    function onDebuggerDetach(source, reason) {
      if (!source || !source.tabId) return;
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
      const pageUrl = (changeInfo && changeInfo.url) || (tab && tab.url) || "";
      if (pageUrl && pageUrl.indexOf("zk-pair=") >= 0) detectPairHash(pageUrl);
      const ctl = tabs.get(tabId);
      if (!ctl || !changeInfo) return;
      if (changeInfo.status === "loading") ctl.navigated = true;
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
      if (ctl && ctl.current) return sendError(requestId, "tab_busy", "该标签页正在执行另一个动作", { url: tab.url || "", tabId: tab.id });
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
        if (fresh) {
          try {
            await withTimeout(cb((done) => chrome.debugger.attach({ tabId: tab.id }, "1.3", done)), ATTACH_TIMEOUT_MS, "附加调试器超时");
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

    // ---------------- 配对（ADR-191） ----------------
    function detectPairHash(pageUrl) {
      const p = ZK.parsePairHash(pageUrl);
      if (!p) return;
      if (pendingPair && pendingPair.code === p.code) return;
      pendingPair = { ...p, at: now() };
      chrome.storage.session.set({ pendingPair }).catch(() => {});
      updateBadge();
      for (const fn of listeners) { try { fn(snapshot()); } catch (_) { /* ignore */ } }
    }

    // pair 用连接码换取长期设备凭据。code/bridgeUrl 缺省时使用页面传来的待确认连接码。
    function pair(code, bridgeUrl) {
      const c = ZK.normalizePairCode(code || (pendingPair && pendingPair.code));
      const b = bridgeUrl || (pendingPair && pendingPair.bridgeUrl) || "";
      if (!c) return Promise.reject(new Error("连接码格式不正确（8 位字母数字，如 ABCD-EFGH）"));
      if (!b) return Promise.reject(new Error("缺少平台地址"));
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
      onDebuggerEvent, onDebuggerDetach, onTabUpdated, onTabRemoved,
      snapshot, subscribe: (fn) => { listeners.add(fn); return () => listeners.delete(fn); },
      _tabs: tabs
    };
  }

  return { create };
});
