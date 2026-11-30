(function () {
  var C = window.COURSE, order = C.order, titles = C.titles;
  var $ = function (s, r) { return (r || document).querySelector(s); };
  var $$ = function (s, r) { return Array.prototype.slice.call((r || document).querySelectorAll(s)); };
  var store = {
    get: function (k) { try { return localStorage.getItem(k); } catch (e) { return null; } },
    set: function (k, v) { try { localStorage.setItem(k, v); } catch (e) {} }
  };
  var root = document.documentElement, current = null, spy = null;

  /* theme */
  function applyTheme(t) { root.setAttribute("data-theme", t); }
  applyTheme(store.get("ex-theme") || "auto");
  $("#theme").onclick = function () {
    var dark = root.getAttribute("data-theme") === "dark" ||
      (root.getAttribute("data-theme") === "auto" && matchMedia("(prefers-color-scheme: dark)").matches);
    var t = dark ? "light" : "dark"; applyTheme(t); store.set("ex-theme", t);
  };

  /* progress */
  var done = {};
  try { done = JSON.parse(store.get("ex-done") || "{}"); } catch (e) {}
  function paintProgress() {
    var n = 0;
    $$(".navlink").forEach(function (a) { var ok = !!done[a.dataset.id]; a.classList.toggle("ok", ok); if (ok) n++; });
    var pct = Math.round(100 * n / order.length);
    $("#bar").style.width = pct + "%"; $("#pct").textContent = n + " of " + order.length + " chapters (" + pct + "%)";
    $$(".mark").forEach(function (b) {
      var ok = !!done[b.dataset.mark]; b.classList.toggle("is", ok);
      b.textContent = ok ? "Completed ✓ (click to undo)" : "Mark chapter complete";
    });
  }
  document.addEventListener("click", function (e) {
    var b = e.target.closest(".mark"); if (!b) return;
    var id = b.dataset.mark; if (done[id]) delete done[id]; else done[id] = 1;
    store.set("ex-done", JSON.stringify(done)); paintProgress();
  });

  /* drawer */
  function drawer(open) {
    document.body.classList.toggle("open", open);
    $("#scrim").hidden = !open; $("#menu").setAttribute("aria-expanded", open);
  }
  $("#menu").onclick = function () { drawer(!document.body.classList.contains("open")); };
  $("#scrim").onclick = function () { drawer(false); };

  /* code blocks: copy buttons, plain pre styling */
  $$(".prose pre").forEach(function (pre) {
    if (!pre.querySelector(".hl") && !pre.closest(".hl")) pre.classList.add("plain");
    var b = document.createElement("button"); b.className = "copy"; b.type = "button"; b.textContent = "Copy";
    b.onclick = function () {
      var text = (pre.querySelector("code") || pre).innerText.replace(/\n$/, "");
      var ok = function () { b.textContent = "Copied"; setTimeout(function () { b.textContent = "Copy"; }, 1400); };
      if (navigator.clipboard) navigator.clipboard.writeText(text).then(ok, function () {});
    };
    (pre.closest(".hl") || pre).appendChild(b);
  });

  /* routing: #/chapter-id */
  function show(id) {
    if (!titles[id]) id = order[0];
    current = id;
    $$(".chapter").forEach(function (a) { a.hidden = a.dataset.id !== id; });
    $$(".navlink").forEach(function (a) { a.classList.toggle("on", a.dataset.id === id); });
    var i = order.indexOf(id), art = $("#ch-" + id), pg = $(".pager", art);
    if (!pg.innerHTML) {
      var h = "";
      if (i > 0) h += '<a class="prev" href="#/' + order[i - 1] + '"><small>← Previous</small>' + titles[order[i - 1]] + "</a>";
      if (i < order.length - 1) h += '<a class="next" href="#/' + order[i + 1] + '"><small>Next →</small>' + titles[order[i + 1]] + "</a>";
      pg.innerHTML = h;
    }
    document.title = titles[id] + " · Build eventX";
    store.set("ex-last", id);
    buildToc(art); drawer(false); window.scrollTo(0, 0);
    var act = $(".navlink.on"); if (act && act.scrollIntoView) act.scrollIntoView({ block: "nearest" });
  }
  function route() {
    var m = location.hash.match(/^#\/([a-z0-9-]+)/);
    show(m ? m[1] : (store.get("ex-last") || order[0]));
  }
  window.addEventListener("hashchange", route);

  /* on-this-page + scroll spy */
  function buildToc(art) {
    var toc = $("#toc"), hs = $$("h2,h3", art);
    toc.innerHTML = hs.length ? "<b>On this page</b>" : "";
    hs.forEach(function (h) {
      var a = document.createElement("a"); a.href = "#" + h.id; a.textContent = h.textContent;
      a.className = h.tagName.toLowerCase();
      a.onclick = function (e) { e.preventDefault(); h.scrollIntoView(); };
      toc.appendChild(a);
    });
    if (spy) spy.disconnect();
    if (!("IntersectionObserver" in window)) return;
    spy = new IntersectionObserver(function (es) {
      es.forEach(function (en) {
        if (!en.isIntersecting) return;
        $$("#toc a").forEach(function (a) { a.classList.toggle("on", a.getAttribute("href") === "#" + en.target.id); });
      });
    }, { rootMargin: "-70px 0px -70% 0px" });
    hs.forEach(function (h) { spy.observe(h); });
  }

  /* search */
  var q = $("#q"), box = $("#results"), sel = -1;
  function esc(s) { return s.replace(/[&<>]/g, function (c) { return { "&": "&amp;", "<": "&lt;", ">": "&gt;" }[c]; }); }
  function search(term) {
    term = term.trim().toLowerCase();
    if (term.length < 2) { box.hidden = true; return; }
    var words = term.split(/\s+/), hits = [];
    C.index.forEach(function (c) {
      var t = c.title.toLowerCase(), x = c.text.toLowerCase(), score = 0, pos = -1;
      for (var i = 0; i < words.length; i++) {
        var w = words[i], inT = t.indexOf(w) >= 0, inX = x.indexOf(w);
        if (!inT && inX < 0) return;
        score += (inT ? 10 : 0) + (inX >= 0 ? 1 : 0); if (pos < 0 && inX >= 0) pos = inX;
      }
      var snip = pos >= 0 ? c.text.slice(Math.max(0, pos - 50), pos + 110) : c.part;
      hits.push({ c: c, score: score, snip: snip });
    });
    hits.sort(function (a, b) { return b.score - a.score; });
    var re = new RegExp("(" + words.map(function (w) { return w.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"); }).join("|") + ")", "ig");
    box.innerHTML = hits.length ? hits.slice(0, 8).map(function (h) {
      return '<a href="#/' + h.c.id + '"><b>' + esc(h.c.title) + "</b><small>…" + esc(h.snip).replace(re, "<mark>$1</mark>") + "…</small></a>";
    }).join("") : '<div class="none">No chapter mentions that.</div>';
    box.hidden = false; sel = -1;
  }
  q.addEventListener("input", function () { search(q.value); });
  q.addEventListener("keydown", function (e) {
    var items = $$("a", box);
    if (e.key === "Escape") { box.hidden = true; q.blur(); }
    else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault(); if (!items.length) return;
      sel = (sel + (e.key === "ArrowDown" ? 1 : -1) + items.length) % items.length;
      items.forEach(function (a, i) { a.classList.toggle("on", i === sel); });
    } else if (e.key === "Enter" && items.length) { (items[sel >= 0 ? sel : 0]).click(); }
  });
  box.addEventListener("click", function () { box.hidden = true; q.value = ""; });
  document.addEventListener("click", function (e) { if (!e.target.closest(".search")) box.hidden = true; });
  document.addEventListener("keydown", function (e) {
    if (e.key === "/" && document.activeElement !== q && !/input|textarea/i.test(document.activeElement.tagName)) { e.preventDefault(); q.focus(); }
  });

  /* whole course as PDF: show every chapter while printing */
  window.addEventListener("beforeprint", function () { $$(".chapter").forEach(function (a) { a.hidden = false; }); });
  window.addEventListener("afterprint", function () { show(current); });
  $("#printall").onclick = function () { window.print(); };

  paintProgress(); route();
})();
