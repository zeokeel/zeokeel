/*
 * 结构化页面动作（第 21.10.2 节，ADR-471）的纯函数部分：页面库（在 CDP 隔离环境中执行）、按键表、截图尺寸计算。
 * 页面库只经 Runtime.evaluate 在 Page.createIsolatedWorld 创建的隔离环境中执行：页面自身的脚本看不到元素引用表，
 * 也不能篡改页面库用到的内置函数。
 * UMD：Service Worker 经 importScripts 加载（全局 ZKPage），Node 测试经 require 加载。
 */
(function (root, factory) {
  if (typeof module === "object" && module.exports) {
    module.exports = factory();
  } else {
    root.ZKPage = factory();
  }
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  const ACTIONS = ["read", "screenshot", "wait", "click", "type", "select", "press", "scroll", "back", "close"];
  const WRITE_ACTIONS = { click: true, type: true, select: true, press: true };
  const MAX_TYPE_CHARS = 2000;
  const MAX_READ_CHARS = 100000;
  const DEFAULT_READ_CHARS = 20000;
  const MAX_WAIT_MS = 30000;
  const MAX_SCREENSHOT_SIDE = 1600;
  const MAX_SCREENSHOT_BYTES = 1.5 * 1024 * 1024;
  const MAX_FULLPAGE_CSS_HEIGHT = 16000;
  const OP_MARK = "/*zk-op*/(";
  // 隔离环境名与横幅「停止」通道（Runtime.addBinding 只暴露给同名的隔离环境，页面脚本调用不到；第 21.10.5 节，ADR-475）。
  const WORLD_NAME = "zk-agent";
  const BANNER_BINDING = "__zkAgentStop";
  // 助理标签组的固定颜色（chrome.tabGroups.Color）。
  const GROUP_COLOR = "blue";
  const REF_RE = /^e[1-9][0-9]{0,4}$/;

  // 允许的按键：key → [code, windowsVirtualKeyCode, text]
  const KEYS = {
    Enter: ["Enter", 13, "\r"], Tab: ["Tab", 9, ""], Escape: ["Escape", 27, ""], Backspace: ["Backspace", 8, ""],
    Delete: ["Delete", 46, ""], Space: ["Space", 32, " "], ArrowUp: ["ArrowUp", 38, ""], ArrowDown: ["ArrowDown", 40, ""],
    ArrowLeft: ["ArrowLeft", 37, ""], ArrowRight: ["ArrowRight", 39, ""], PageUp: ["PageUp", 33, ""], PageDown: ["PageDown", 34, ""],
    Home: ["Home", 36, ""], End: ["End", 35, ""]
  };

  function isWriteAction(action) { return WRITE_ACTIONS[action] === true; }

  // validateArgs 校验 pageAction 的动作与参数；返回错误说明或 null。
  function validateArgs(action, args, digest) {
    if (ACTIONS.indexOf(action) < 0) return "未知的页面动作: " + String(action);
    const a = args === undefined || args === null ? {} : args;
    if (typeof a !== "object" || Array.isArray(a)) return "args 必须是对象";
    if (isWriteAction(action) && !/^[0-9a-f]{64}$/.test(String(digest || ""))) return "写操作必须带 digest（平台计算的动作摘要）";
    const needRef = action === "click" || action === "type" || action === "select";
    if (needRef || a.ref !== undefined) {
      if (typeof a.ref !== "string" || !REF_RE.test(a.ref)) return "ref 必须是 browser_read 返回的元素引用（如 e12）";
    }
    switch (action) {
      case "read":
        if (a.mode !== undefined && a.mode !== "text" && a.mode !== "outline") return "mode 只能是 text 或 outline";
        if (a.maxChars !== undefined && (!Number.isInteger(a.maxChars) || a.maxChars < 1 || a.maxChars > MAX_READ_CHARS)) return "maxChars 必须在 1–100000 之间";
        return null;
      case "type":
        if (typeof a.text !== "string" || a.text.length > MAX_TYPE_CHARS) return "text 必须是不超过 " + MAX_TYPE_CHARS + " 个字符的字符串";
        return null;
      case "select":
        if (typeof a.value !== "string" || !a.value || a.value.length > 500) return "value 必须是选项的值或显示文字";
        return null;
      case "press":
        if (typeof a.key !== "string" || !Object.prototype.hasOwnProperty.call(KEYS, a.key)) return "key 只能是 " + Object.keys(KEYS).join(" / ");
        return null;
      case "scroll":
        if (a.direction !== undefined && a.direction !== "up" && a.direction !== "down") return "direction 只能是 up 或 down";
        return null;
      case "wait":
        if (a.for !== "load" && a.for !== "text" && a.for !== "ref") return "for 只能是 load / text / ref";
        if (a.for === "text" && (typeof a.text !== "string" || !a.text || a.text.length > 500)) return "for=text 时 text 必填（≤ 500 字）";
        if (a.for === "ref" && typeof a.ref !== "string") return "for=ref 时 ref 必填";
        if (a.timeoutMs !== undefined && (!Number.isFinite(a.timeoutMs) || a.timeoutMs < 1 || a.timeoutMs > MAX_WAIT_MS)) return "timeoutMs 必须在 1–30000 之间";
        return null;
      case "screenshot":
        if (a.fullPage !== undefined && typeof a.fullPage !== "boolean") return "fullPage 必须是布尔值";
        return null;
    }
    return null;
  }

  // ---------------- 页面库（在隔离环境中执行；不得引用外部变量） ----------------
  /* eslint-disable no-undef */
  function pageLib(op) {
    "use strict";
    const g = globalThis;
    if (!g.__zk) g.__zk = { refs: new Map() };
    const st = g.__zk;
    const norm = (s, n) => String(s == null ? "" : s).replace(/\s+/g, " ").trim().slice(0, n || 120);
    const INTERACTIVE_ROLES = { button: 1, link: 1, checkbox: 1, radio: 1, tab: 1, menuitem: 1, menuitemcheckbox: 1, menuitemradio: 1, option: 1, "switch": 1, combobox: 1, textbox: 1, searchbox: 1, slider: 1, spinbutton: 1, listbox: 1, treeitem: 1 };
    const TEXT_INPUTS = { "": 1, text: 1, search: 1, email: 1, url: 1, tel: 1, password: 1, number: 1 };

    function visible(el) {
      if (!el || !el.isConnected) return false;
      const r = el.getBoundingClientRect();
      if (r.width < 1 || r.height < 1) return false;
      if (typeof el.checkVisibility === "function") return el.checkVisibility({ opacityProperty: true, visibilityProperty: true });
      const cs = getComputedStyle(el);
      return cs.display !== "none" && cs.visibility !== "hidden" && Number(cs.opacity) !== 0;
    }
    function inputType(el) { return String(el.getAttribute("type") || "").toLowerCase(); }
    function roleOf(el) {
      const explicit = el.getAttribute("role");
      if (explicit) return explicit.trim().split(/\s+/)[0].toLowerCase();
      const tag = el.tagName.toLowerCase();
      if (tag === "a") return el.hasAttribute("href") ? "link" : "";
      if (tag === "button" || tag === "summary") return "button";
      if (tag === "select") return el.multiple ? "listbox" : "combobox";
      if (tag === "textarea") return "textbox";
      if (/^h[1-6]$/.test(tag)) return "heading";
      if (tag === "input") {
        const t = inputType(el);
        if (t === "hidden") return "";
        if (t === "checkbox" || t === "radio") return t;
        if (t === "button" || t === "submit" || t === "reset" || t === "image") return "button";
        if (t === "range") return "slider";
        if (t === "number") return "spinbutton";
        if (t === "search") return "searchbox";
        return "textbox";
      }
      if (el.isContentEditable) return "textbox";
      return "";
    }
    function interactive(el, role) {
      if (INTERACTIVE_ROLES[role]) return true;
      if (el.hasAttribute("onclick")) return true;
      const ti = el.getAttribute("tabindex");
      return ti !== null && Number(ti) >= 0 && el !== document.body;
    }
    function nameOf(el) {
      const by = el.getAttribute("aria-labelledby");
      if (by) {
        const t = by.split(/\s+/).map((id) => { const n = document.getElementById(id); return n ? n.innerText || n.textContent : ""; }).join(" ");
        if (norm(t)) return norm(t);
      }
      const aria = el.getAttribute("aria-label");
      if (norm(aria)) return norm(aria);
      const tag = el.tagName.toLowerCase();
      if ((tag === "input" || tag === "textarea" || tag === "select") && el.labels && el.labels.length) {
        const t = norm(el.labels[0].innerText || el.labels[0].textContent);
        if (t) return t;
      }
      if (tag === "input") {
        const t = inputType(el);
        if ((t === "button" || t === "submit" || t === "reset") && norm(el.value)) return norm(el.value);
        if (t === "image" && norm(el.alt)) return norm(el.alt);
      }
      for (const attr of ["placeholder", "title", "alt"]) if (norm(el.getAttribute(attr))) return norm(el.getAttribute(attr));
      if (tag !== "input" && tag !== "textarea" && tag !== "select") {
        const t = norm(el.innerText || el.textContent);
        if (t) return t;
        const img = el.querySelector && el.querySelector("img[alt]");
        if (img && norm(img.alt)) return norm(img.alt);
      }
      return "";
    }
    function describe(el) {
      if (!el || !el.tagName) return "";
      const id = el.id ? "#" + el.id : "";
      const cls = typeof el.className === "string" && el.className.trim() ? "." + el.className.trim().split(/\s+/).slice(0, 2).join(".") : "";
      const n = nameOf(el);
      return (el.tagName.toLowerCase() + id + cls + (n ? "「" + n.slice(0, 40) + "」" : "")).slice(0, 120);
    }
    function collect() {
      const out = [];
      const walk = (r) => {
        const all = r.querySelectorAll("*");
        for (let i = 0; i < all.length && out.length < 30000; i++) {
          out.push(all[i]);
          if (all[i].shadowRoot) walk(all[i].shadowRoot);
        }
      };
      if (document.body) walk(document.body);
      return out;
    }
    function deepHit(x, y) {
      let hit = document.elementFromPoint(x, y);
      while (hit && hit.shadowRoot) {
        const inner = hit.shadowRoot.elementFromPoint(x, y);
        if (!inner || inner === hit) break;
        hit = inner;
      }
      return hit;
    }
    function target(ref) {
      const el = st.refs.get(ref);
      if (!el) return { error: "ref_not_found" };
      if (!el.isConnected) return { error: "ref_stale" };
      return { el };
    }
    function scrollState() {
      const se = document.scrollingElement || document.documentElement;
      const y = Math.round(window.scrollY);
      const height = Math.round(se ? se.scrollHeight : 0);
      const viewport = Math.round(window.innerHeight);
      return { y, height, viewport, atTop: y <= 0, atBottom: y + viewport >= height - 2 };
    }

    // 页内横幅（ADR-475）：closed Shadow DOM（页面脚本拿不到内部节点、无法伪造点击）+ 顶层（popover）+ 最高 z-index；
    // 页面移除宿主或改样式时由 MutationObserver 立即恢复，每秒重新置顶一次（压过页面之后打开的顶层元素）。
    // 宿主挂在 <html> 下（不在 <body> 内），读取页面文字与元素列表时不会包含横幅。宿主与横条不接收鼠标，只有「停止」按钮可点。
    function bannerStyle(b) {
      return "all:initial !important;position:fixed !important;top:0 !important;left:0 !important;right:0 !important;bottom:auto !important;" +
        "width:auto !important;height:auto !important;margin:0 !important;padding:0 !important;border:0 !important;background:transparent !important;" +
        "overflow:visible !important;display:block !important;z-index:2147483647 !important;pointer-events:none !important;opacity:1 !important;" +
        "transform:none !important;filter:none !important;clip-path:none !important;visibility:" + (b.suspended ? "hidden" : "visible") + " !important;";
    }
    function bannerMount(b) {
      const parent = document.documentElement;
      if (!parent) return;
      if (b.host.parentNode !== parent || parent.lastElementChild !== b.host) parent.appendChild(b.host);
      b.style = bannerStyle(b);
      if (b.host.getAttribute("style") !== b.style) b.host.setAttribute("style", b.style);
      try {
        if (b.host.matches(":popover-open")) b.host.hidePopover();
        b.host.showPopover();
      } catch (_) { /* 不支持 popover 或文档未就绪：仍以最高 z-index 显示 */ }
    }
    function bannerCreate(binding) {
      const host = document.createElement("zk-agent-banner");
      host.setAttribute("popover", "manual");
      const root = host.attachShadow({ mode: "closed" });
      const css = document.createElement("style");
      // v3 清晰（ADR-554）：顶部居中的紧凑浮动控制条（不再铺满整行的黑色调试条）；浅色 / 暗色跟随系统。
      css.textContent = ":host{all:initial}" +
        ".bar{box-sizing:border-box;display:flex;align-items:center;gap:10px;width:max-content;max-width:min(520px,calc(100vw - 24px));" +
        "margin:12px auto 0;padding:6px 8px 6px 12px;border:1px solid #E3E5EA;border-radius:12px;background:#FFFFFF;color:#1D2129;" +
        "font:500 13px/20px system-ui,-apple-system,'Segoe UI','PingFang SC','Microsoft YaHei',sans-serif;" +
        "box-shadow:0 4px 12px rgba(29,33,41,.12),0 1px 3px rgba(29,33,41,.08);pointer-events:none;user-select:none}" +
        ".dot{width:7px;height:7px;border-radius:9999px;background:#3358D4;flex:none;animation:zk-control-pulse 1.8s ease-in-out infinite}" +
        ".label{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}" +
        ".stop{pointer-events:auto;cursor:pointer;flex:none;height:28px;padding:0 10px;border:0;border-radius:8px;background:#C8322F;color:#FFFFFF;" +
        "font:500 12px/20px inherit;font-family:inherit;transition:background 150ms cubic-bezier(.22,1,.36,1)}" +
        ".stop:hover{background:#A92724}" +
        ".stop:focus-visible{outline:2px solid #3358D4;outline-offset:2px}" +
        "@keyframes zk-control-pulse{0%,100%{box-shadow:0 0 0 0 rgba(51,88,212,.28)}50%{box-shadow:0 0 0 3px rgba(51,88,212,.08)}}" +
        "@media (prefers-color-scheme:dark){.bar{border-color:#2E333E;background:#171A21;color:#E6E8EE;box-shadow:0 4px 12px rgba(0,0,0,.5),0 1px 3px rgba(0,0,0,.4)}" +
        ".dot{background:#7B96F7}.stop{background:#F47C78;color:#0B1020}.stop:hover{background:#FF9E9A}.stop:focus-visible{outline-color:#7B96F7}}" +
        "@media (prefers-reduced-motion:reduce){.dot{animation:none}.stop{transition:none}}";
      const bar = document.createElement("div");
      bar.className = "bar";
      bar.setAttribute("role", "status");
      const dot = document.createElement("span");
      dot.className = "dot";
      const text = document.createElement("span");
      text.className = "label";
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "stop";
      bar.append(dot, text, btn);
      root.append(css, bar);
      const send = g[binding];
      btn.addEventListener("click", (e) => {
        // 只认真实的鼠标/键盘操作（页面脚本合成的事件 isTrusted 为 false，且拿不到 closed Shadow DOM 里的按钮）。
        if (!e.isTrusted) return;
        e.preventDefault();
        e.stopPropagation();
        try { if (typeof send === "function") send("stop"); } catch (_) { /* 调试连接已断开 */ }
      }, true);
      const b = { host, text, btn, suspended: false, style: "" };
      b.observer = new MutationObserver(() => {
        if (!b.host.isConnected || b.host.parentNode !== document.documentElement || b.host.getAttribute("style") !== b.style) bannerMount(b);
      });
      b.timer = setInterval(() => bannerMount(b), 1000);
      return b;
    }
    function bannerObserve(b) {
      b.observer.disconnect();
      if (document.documentElement) b.observer.observe(document.documentElement, { childList: true });
      b.observer.observe(b.host, { attributes: true });
    }
    function bannerSet(suspended) {
      const b = st.banner;
      if (!b) return { ok: true, banner: false };
      b.suspended = suspended;
      bannerMount(b);
      return { ok: true, banner: true };
    }

    switch (op.op) {
      case "bannerShow": {
        if (!st.banner) st.banner = bannerCreate(String(op.binding || ""));
        const b = st.banner;
        b.text.textContent = String(op.text || "").slice(0, 80);
        b.btn.textContent = String(op.stop || "").slice(0, 20);
        b.suspended = false;
        bannerMount(b);
        bannerObserve(b);
        return { ok: true };
      }
      case "bannerHide": {
        const b = st.banner;
        if (b) {
          st.banner = null;
          b.observer.disconnect();
          clearInterval(b.timer);
          try { b.host.hidePopover(); } catch (_) { /* ignore */ }
          b.host.remove();
        }
        return { ok: true };
      }
      case "bannerSuspend": return bannerSet(true);
      case "bannerResume": return bannerSet(false);
      case "text": {
        const text = document.body ? String(document.body.innerText || "") : "";
        const max = op.maxChars || 20000;
        return { text: text.slice(0, max), totalChars: text.length, truncated: text.length > max, title: document.title, scroll: scrollState() };
      }
      case "outline": {
        st.refs = new Map();
        const picked = new Set();
        const elements = [];
        let total = 0;
        const vw = window.innerWidth, vh = window.innerHeight;
        for (const el of collect()) {
          const role = roleOf(el);
          if (role === "heading") {
            if (visible(el) && elements.length < 500) elements.push({ role: "heading", level: Number(el.tagName.slice(1)) || 2, name: nameOf(el) });
            continue;
          }
          if (!interactive(el, role) || !visible(el)) continue;
          // 嵌套在另一个可交互元素里的同名元素（如按钮里的 span[tabindex]）只保留外层。
          const parent = el.parentElement && el.parentElement.closest("a[href],button,[role=button],[role=link]");
          if (parent && picked.has(parent) && !INTERACTIVE_ROLES[role]) continue;
          total++;
          if (elements.length >= 500) continue;
          const ref = "e" + (st.refs.size + 1);
          st.refs.set(ref, el);
          picked.add(el);
          const item = { ref, role: role || "generic", name: nameOf(el) };
          const tag = el.tagName.toLowerCase();
          if (role === "textbox" || role === "searchbox" || role === "spinbutton" || role === "combobox" && tag !== "select") {
            if (tag === "input" && inputType(el) === "password") item.value = el.value ? "••••" : "";
            else if (tag === "input" || tag === "textarea") item.value = norm(el.value, 200);
            if (inputType(el) === "password") item.password = true;
          }
          if (tag === "select") {
            const opts = Array.from(el.options || []);
            item.options = opts.slice(0, 30).map((o) => norm(o.textContent, 60));
            const sel = opts.filter((o) => o.selected).map((o) => norm(o.textContent, 60));
            if (sel.length) item.value = sel.join("、");
          }
          if (role === "checkbox" || role === "radio" || role === "switch") item.checked = Boolean(el.checked || el.getAttribute("aria-checked") === "true");
          if (el.disabled || el.getAttribute("aria-disabled") === "true") item.disabled = true;
          if (role === "link" && el.href) item.href = String(el.href).slice(0, 200);
          const r = el.getBoundingClientRect();
          if (r.bottom < 0 || r.top > vh || r.right < 0 || r.left > vw) item.offscreen = true;
          elements.push(item);
        }
        return { title: document.title, url: location.href, elements, total, truncated: total > st.refs.size, scroll: scrollState() };
      }
      case "resolve": {
        const t = target(op.ref);
        if (t.error) return t;
        // 点击前临时隐藏横幅（避免挡住页面顶部的元素，插件点击后恢复）。
        if (st.banner) bannerSet(true);
        const el = t.el;
        el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
        if (!visible(el)) return { error: "not_visible" };
        if (el.disabled || el.getAttribute("aria-disabled") === "true") return { error: "disabled" };
        const r = el.getBoundingClientRect();
        const x = Math.min(Math.max(r.left + r.width / 2, 0), window.innerWidth - 1);
        const y = Math.min(Math.max(r.top + r.height / 2, 0), window.innerHeight - 1);
        const hit = deepHit(x, y);
        const label = hit && hit.closest ? hit.closest("label") : null;
        const ok = hit && (hit === el || el.contains(hit) || (label && label.control === el) || (el.getRootNode && el.getRootNode().host === hit));
        if (!ok) return { error: "obscured", by: describe(hit) };
        return { x: Math.round(x), y: Math.round(y), role: roleOf(el), name: nameOf(el) };
      }
      case "focusEdit": {
        const t = target(op.ref);
        if (t.error) return t;
        const el = t.el;
        const tag = el.tagName.toLowerCase();
        const isInput = tag === "input" && TEXT_INPUTS[inputType(el)] === 1;
        if (!isInput && tag !== "textarea" && !el.isContentEditable) return { error: "not_editable" };
        if (el.disabled || el.readOnly) return { error: "disabled" };
        el.scrollIntoView({ block: "center", behavior: "instant" });
        el.focus();
        if (isInput || tag === "textarea") {
          try { el.select(); } catch (_) { /* number 等类型不支持 select */ }
        } else {
          const range = document.createRange();
          range.selectNodeContents(el);
          const sel = window.getSelection();
          sel.removeAllRanges();
          sel.addRange(range);
        }
        if (document.activeElement !== el && !(el.contains && el.contains(document.activeElement))) return { error: "not_focusable" };
        return { ok: true, password: tag === "input" && inputType(el) === "password" };
      }
      case "value": {
        const t = target(op.ref);
        if (t.error) return t;
        const el = t.el;
        const v = el.isContentEditable ? String(el.innerText || "") : String(el.value == null ? "" : el.value);
        return { value: v.slice(0, 2000), length: v.length };
      }
      case "select": {
        const t = target(op.ref);
        if (t.error) return t;
        const el = t.el;
        if (el.tagName.toLowerCase() !== "select") return { error: "not_select" };
        if (el.disabled) return { error: "disabled" };
        const opts = Array.from(el.options || []);
        const want = norm(op.value, 500);
        const o = opts.find((x) => x.value === op.value) || opts.find((x) => norm(x.textContent, 500) === want);
        if (!o) return { error: "option_not_found", options: opts.slice(0, 30).map((x) => norm(x.textContent, 60)) };
        if (o.disabled) return { error: "disabled" };
        el.focus();
        if (el.multiple) o.selected = true; else el.value = o.value;
        el.dispatchEvent(new Event("input", { bubbles: true }));
        el.dispatchEvent(new Event("change", { bubbles: true }));
        return { value: o.value, label: norm(o.textContent, 60) };
      }
      case "focus": {
        const t = target(op.ref);
        if (t.error) return t;
        t.el.scrollIntoView({ block: "center", behavior: "instant" });
        t.el.focus();
        return { ok: true };
      }
      case "scrollTo": {
        const t = target(op.ref);
        if (t.error) return t;
        t.el.scrollIntoView({ block: "center", behavior: "instant" });
        return scrollState();
      }
      case "scrollState": return scrollState();
      case "check": {
        if (op.kind === "load") return { ok: document.readyState === "complete" };
        if (op.kind === "text") return { ok: Boolean(document.body && String(document.body.innerText || "").indexOf(op.text) >= 0) };
        const el = st.refs.get(op.ref);
        return { ok: Boolean(el && visible(el)) };
      }
    }
    return { error: "unknown_op" };
  }
  /* eslint-enable no-undef */

  const PAGE_LIB_SOURCE = "(" + pageLib.toString() + ")";

  // pageExpr 生成在隔离环境中执行页面库的表达式（测试据 OP_MARK 取出操作）。
  function pageExpr(op) {
    return PAGE_LIB_SOURCE + OP_MARK + JSON.stringify(op) + ")";
  }

  // screenshotPlan 计算截图区域与缩放：输出长边 ≤ 1600 像素；整页高度 ≤ MAX_FULLPAGE_CSS_HEIGHT（CSS 像素）。
  // 带 clip 时 Page.captureScreenshot 的输出尺寸 = clip 的 CSS 尺寸 × scale，与设备像素比无关（真实 Chromium 端到端测试验证）。
  function screenshotPlan(metrics, fullPage) {
    const vv = (metrics && metrics.cssVisualViewport) || {};
    const cs = (metrics && metrics.cssContentSize) || {};
    let x, y, width, height;
    if (fullPage) {
      x = 0; y = 0;
      width = Math.max(1, Math.round(cs.width || vv.clientWidth || 1));
      height = Math.max(1, Math.min(Math.round(cs.height || vv.clientHeight || 1), MAX_FULLPAGE_CSS_HEIGHT));
    } else {
      x = Math.round(vv.pageX || 0); y = Math.round(vv.pageY || 0);
      width = Math.max(1, Math.round(vv.clientWidth || 1));
      height = Math.max(1, Math.round(vv.clientHeight || 1));
    }
    const scale = Math.min(1, MAX_SCREENSHOT_SIDE / Math.max(width, height));
    return { clip: { x, y, width, height, scale: Math.floor(scale * 10000) / 10000 }, fullPage: Boolean(fullPage) };
  }

  // jpegSize 读取 JPEG 的 SOF 段得到宽高；读不到时返回 null。
  function jpegSize(bytes) {
    const b = bytes;
    if (!b || b.length < 4 || b[0] !== 0xff || b[1] !== 0xd8) return null;
    let i = 2;
    while (i + 9 < b.length) {
      if (b[i] !== 0xff) { i++; continue; }
      const marker = b[i + 1];
      if (marker === 0xd8 || marker === 0x01 || (marker >= 0xd0 && marker <= 0xd7)) { i += 2; continue; }
      const len = (b[i + 2] << 8) | b[i + 3];
      if (marker >= 0xc0 && marker <= 0xcf && marker !== 0xc4 && marker !== 0xc8 && marker !== 0xcc) {
        return { height: (b[i + 5] << 8) | b[i + 6], width: (b[i + 7] << 8) | b[i + 8] };
      }
      i += 2 + len;
    }
    return null;
  }

  // base64Bytes 把 base64 解码为字节数组（Service Worker 用 atob，Node 用 Buffer）。
  function base64Bytes(s) {
    if (typeof Buffer !== "undefined") return Buffer.from(s, "base64");
    const bin = atob(s);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  }

  return {
    ACTIONS, KEYS, MAX_TYPE_CHARS, MAX_READ_CHARS, DEFAULT_READ_CHARS, MAX_WAIT_MS, MAX_SCREENSHOT_SIDE, MAX_SCREENSHOT_BYTES,
    MAX_FULLPAGE_CSS_HEIGHT, OP_MARK, WORLD_NAME, BANNER_BINDING, GROUP_COLOR, isWriteAction, validateArgs, pageLib, pageExpr, screenshotPlan, jpegSize, base64Bytes
  };
});
