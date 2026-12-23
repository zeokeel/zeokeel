// 文档内搜索：首次聚焦时读取本版本的 index.json（同源），在标题、小标题和正文里做子串匹配。
// 没有 JS 时搜索框保持隐藏，其余页面功能不受影响。
(function () {
  "use strict";
  var form = document.querySelector(".docs-search");
  if (!form || !window.fetch) return;
  var input = form.querySelector("input");
  var box = form.querySelector(".search-results");
  var empty = input.getAttribute("data-empty");
  var data = null;
  var loading = null;
  var active = -1;
  form.hidden = false;

  function load() {
    if (!loading) {
      loading = fetch(form.getAttribute("data-index"), { credentials: "same-origin" })
        .then(function (r) { return r.ok ? r.json() : []; })
        .then(function (d) {
          data = (d || []).map(function (x) {
            return { x: x, t: (x.t || "").toLowerCase(), c: (x.c || "").toLowerCase(), h: x.h || [] };
          });
        })
        .catch(function () { data = []; });
    }
    return loading;
  }

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  function snippet(text, lower, term) {
    var i = lower.indexOf(term);
    if (i < 0) return text.slice(0, 80);
    var s = Math.max(0, i - 30);
    return (s > 0 ? "…" : "") + text.slice(s, i + term.length + 50) + "…";
  }

  function search(q) {
    var terms = q.toLowerCase().split(/\s+/).filter(Boolean);
    if (!terms.length) return [];
    var out = [];
    data.forEach(function (d) {
      var score = 0;
      for (var k = 0; k < terms.length; k++) {
        var t = terms[k];
        var inTitle = d.t.indexOf(t) >= 0;
        if (!inTitle && d.c.indexOf(t) < 0) return;
        score += inTitle ? 10 : 1;
      }
      var head = null;
      for (var j = 0; j < d.h.length; j++) {
        if ((d.h[j].t || "").toLowerCase().indexOf(terms[0]) >= 0) { head = d.h[j]; score += 3; break; }
      }
      out.push({ d: d, score: score, head: head });
    });
    out.sort(function (a, b) { return b.score - a.score; });
    return out.slice(0, 12).map(function (r) {
      return {
        url: r.d.x.u + (r.head ? "#" + r.head.i : ""),
        title: r.d.x.t + (r.head ? " › " + r.head.t : ""),
        section: r.d.x.s,
        text: snippet(r.d.x.c || "", r.d.c, terms[0])
      };
    });
  }

  function render(results) {
    box.textContent = "";
    active = -1;
    if (!input.value.trim()) { box.hidden = true; return; }
    if (!results.length) {
      box.appendChild(el("p", "search-empty", empty));
    }
    results.forEach(function (r, i) {
      var a = el("a", "search-item");
      a.href = r.url;
      a.id = "docs-r-" + i;
      a.setAttribute("role", "option");
      if (r.section) a.appendChild(el("small", null, r.section));
      a.appendChild(el("strong", null, r.title));
      a.appendChild(el("span", null, r.text));
      box.appendChild(a);
    });
    box.hidden = false;
  }

  function update() {
    load().then(function () { render(search(input.value)); });
  }

  function move(step) {
    var items = box.querySelectorAll(".search-item");
    if (!items.length) return;
    if (active >= 0) items[active].classList.remove("is-active");
    active = (active + step + items.length) % items.length;
    items[active].classList.add("is-active");
    items[active].scrollIntoView({ block: "nearest" });
    input.setAttribute("aria-activedescendant", items[active].id);
  }

  input.addEventListener("focus", load);
  input.addEventListener("input", update);
  input.addEventListener("keydown", function (e) {
    if (e.key === "ArrowDown") { e.preventDefault(); move(1); }
    else if (e.key === "ArrowUp") { e.preventDefault(); move(-1); }
    else if (e.key === "Escape") { input.value = ""; render([]); input.blur(); }
  });
  form.addEventListener("submit", function (e) {
    e.preventDefault();
    var items = box.querySelectorAll(".search-item");
    var pick = items[active >= 0 ? active : 0];
    if (pick) window.location.href = pick.href;
  });
  document.addEventListener("keydown", function (e) {
    var tag = (e.target && e.target.tagName) || "";
    if (e.key === "/" && !/^(INPUT|TEXTAREA|SELECT)$/.test(tag)) { e.preventDefault(); input.focus(); }
  });
  document.addEventListener("click", function (e) {
    if (!form.contains(e.target)) box.hidden = true;
    // 点击版本切换器以外的地方时收起它
    var sw = document.querySelector(".ver-switch[open]");
    if (sw && !sw.contains(e.target)) sw.removeAttribute("open");
  });
})();
