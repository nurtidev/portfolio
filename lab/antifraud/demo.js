// Demo 03 — antifraud on linked accounts. Drives the Go engine ("antifraud")
// and renders: scoreboard, a live force-laid graph of accounts and their
// shared identifiers, the inspector, scenario buttons and the decision feed.
// The engine owns the world, the decisions and the counters; this file only
// draws them. The layout is a small force simulation here in JS: it is not
// part of the model, so it does not need to be deterministic.
(function () {
  "use strict";

  var Lab = window.Lab;
  Lab.addStrings(window.LAB_I18N_ANTIFRAUD);
  var t = Lab.t;

  var root = document.getElementById("antifraud");
  if (!root) return;
  var $ = function (id) { return document.getElementById(id); };
  var SVGNS = "http://www.w3.org/2000/svg";

  var stage = $("af-stage"), loader = $("af-loader"), loaderText = $("af-loader-text"), loaderBar = $("af-loader-bar");
  var scoreEl = $("af-score"), logEl = $("af-log"), logSide = $("af-log-side"), hintEl = $("af-hint"), clockEl = $("af-clock");
  var allBox = $("af-all"), pauseBtn = $("af-pause"), inspEl = $("af-insp"), quietBanner = $("af-quiet");

  var reduceMotion = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  var TICK_MS = 500; // one model minute at 1x
  var RANK = { allow: 0, hold: 1, sms: 2, deny: 3, review: 4, block: 5 };
  var ATTACK = { farm: 1, promo: 1, ring: 1, rereg: 1 };

  var state = {
    demo: null,
    frame: null,
    view: "graph",
    quiet: false,
    paused: reduceMotion,
    speed: 1,
    acc: 0,
    visible: true,
    epoch: -1,
    logs: { naive: [], graph: [] },
    sel: 0,
    insp: null,
    inspAt: 0,
    lastAnnounce: 0,
  };

  // ── formatting ────────────────────────────────────────────────────────
  function money(v) {
    return (v || 0).toLocaleString(Lab.lang === "ru" ? "ru-RU" : "en-US") + " ₸";
  }
  function clock(tick) {
    var m = 600 + (tick || 0), day = Math.floor(m / 1440) + 1, hm = m % 1440;
    var s = String(Math.floor(hm / 60)).padStart(2, "0") + ":" + String(hm % 60).padStart(2, "0");
    return day > 1 ? t("af.day", { n: day }) + " · " + s : s;
  }
  function plural(n, forms) {
    if (Lab.lang !== "ru") return n === 1 ? forms[0] : forms[1];
    var a = n % 10, b = n % 100;
    if (a === 1 && b !== 11) return forms[0];
    if (a >= 2 && a <= 4 && (b < 12 || b > 14)) return forms[1];
    return forms[2];
  }
  var WORDS = {
    ru: { dev: ["устройство", "устройства", "устройств"], card: ["карту", "карты", "карт"], phone: ["номер", "номера", "номеров"] },
    en: { dev: ["device", "devices"], card: ["card", "cards"], phone: ["phone number", "phone numbers"] },
  };
  function joinList(parts) {
    if (parts.length < 2) return parts.join("");
    return parts.slice(0, -1).join(", ") + t("af.and") + parts[parts.length - 1];
  }
  function linkParts(ln) {
    var w = WORDS[Lab.lang] || WORDS.ru, out = [];
    ["dev", "card", "phone"].forEach(function (k) { if (ln[k]) out.push(ln[k] + " " + plural(ln[k], w[k])); });
    return joinList(out);
  }
  function accsWord(n) {
    if (Lab.lang !== "ru") return n === 1 ? t("af.ln.acc1") : t("af.ln.accN");
    return n % 10 === 1 && n % 100 !== 11 ? t("af.ln.acc1") : t("af.ln.accN");
  }
  function maskParts(mask) {
    var out = [];
    [1, 2, 4].forEach(function (b) { if (mask & b) out.push(t("af.kind." + b)); });
    return joinList(out);
  }
  function groupLabel(gid) {
    var g = G.groups[gid];
    if (!g) return "";
    return t("af.grp." + g.k, { i: g.i });
  }

  function reasonText(r) {
    switch (r.c) {
      case "newc30": return r.n === 1 ? t("af.r.newc30.1") : t("af.r.newc30", { n: r.n, who: t("af.who") });
      case "newc1h": return r.n === 1 ? t("af.r.newc1h.1") : t("af.r.newc1h", { n: r.n, who: t("af.who") });
      case "multi": return t("af.r.multi", { parts: maskParts(r.n) });
      case "weak": return t(r.p ? "af.r.weak" : "af.r.weak0", { n: r.n });
      default: return t("af.r." + r.c, { n: r.n, p: r.p });
    }
  }
  function pts(r, naive) { return naive || !r.p ? "" : " (+" + r.p + ")"; }

  function benefitText(ev) {
    if (ev.k === "promo") return ev.v ? t("af.b.promo", { v: money(ev.v) }) : t("af.b.promo0");
    if (ev.k === "buy") return t("af.b.buy");
    return t("af.b." + ev.k, { v: money(ev.v) });
  }
  function actText(ev) {
    var a = ev.act, zero = !ev.v && ev.k !== "buy";
    if (a === "allow") return zero ? t("af.act.allow0") : ev.k === "buy" ? t("af.act.allow.buy") : t("af.act.allow");
    if (a === "sms") return ev.q || zero ? t("af.act.sms0") : t("af.act.sms" + (ev.sms || 1));
    if (a === "deny") return zero ? t("af.act.deny0") : ev.k === "ref" ? t("af.act.deny.ref") : t("af.act.deny");
    if (a === "review") return zero ? t("af.act.review0") : t("af.act.review");
    return t("af.act." + a);
  }

  // The sentence of one feed event (without the account chip).
  function evText(ev, side) {
    if (ev.k === "camp") return t("af.ev.camp", { what: t("af.camp." + ev.ck), g: groupLabel(ev.g) });
    if (ev.k === "hold_paid" || ev.k === "hold_cancel") return t("af.ev." + ev.k, { v: money(ev.v) });
    var naive = side === "naive", parts = [];
    if (!naive && ev.ln && ev.ln.n) parts.push(t("af.ln", { n: ev.ln.n, accs: accsWord(ev.ln.n), parts: linkParts(ev.ln) || "—" }));
    // the two strongest reasons in the sentence; the rest are in the inspector
    var rs = (ev.r || []).slice().sort(function (a, b) { return (b.p || 0) - (a.p || 0); });
    var top = naive ? rs : rs.slice(0, 2);
    top.forEach(function (r) { parts.push(reasonText(r) + pts(r, naive)); });
    var s = benefitText(ev) + ": ";
    s += parts.length ? parts.join("; ") : t(naive ? "af.r.none.naive" : "af.r.none");
    s += " → " + actText(ev);
    if (ev.q) s += " " + t("af.act.q");
    return s;
  }

  // the small second line: score and how many more signals there are
  function evMore(ev, side) {
    if (side === "naive" || !ev.s) return "";
    var more = (ev.r || []).length - 2;
    return t("af.score", { s: ev.s }) + (more > 0 ? " · " + t("af.more", { n: more }) : "");
  }

  // ── graph model ───────────────────────────────────────────────────────
  var G = null;
  function resetGraph() {
    if (G && G.svg) G.svg.remove();
    G = { acc: {}, x: {}, groups: {}, accList: [], nodes: [], edges: [], alpha: 1, W: 0, H: 0, svg: null, labels: {}, fx: [] };
    buildSvg();
  }

  function el(name, attrs, parent, text) {
    var e = document.createElementNS(SVGNS, name);
    for (var k in attrs) e.setAttribute(k, attrs[k]);
    if (text != null) e.textContent = text;
    if (parent) parent.appendChild(e);
    return e;
  }

  function dims() {
    var w = Math.max(280, stage.clientWidth || 600);
    var h = w >= 640 ? Math.max(420, Math.min(560, Math.round(w * 0.5))) : Math.max(420, Math.min(540, Math.round(w * 1.25)));
    return { w: w, h: h };
  }

  function buildSvg() {
    var d = dims();
    G.W = d.w;
    G.H = d.h;
    G.small = d.w < 640;
    var svg = el("svg", { class: "af-svg", viewBox: "0 0 " + d.w + " " + d.h, width: d.w, height: d.h, role: "img", "aria-labelledby": "af-svg-title af-svg-desc" });
    el("title", { id: "af-svg-title" }, svg, t("af.diagram.label"));
    el("desc", { id: "af-svg-desc" }, svg, t("af.diagram.desc"));
    G.gE = el("g", {}, svg);
    G.gX = el("g", {}, svg);
    G.gA = el("g", {}, svg);
    G.gL = el("g", { "aria-hidden": "true" }, svg);
    G.gF = el("g", { "aria-hidden": "true" }, svg);
    G.svg = svg;
    stage.insertBefore(svg, stage.firstChild);
    svg.addEventListener("click", onSvgClick);
  }

  // deterministic scatter for nodes with no visible neighbour yet
  function hash01(n, salt) {
    var x = Math.sin(n * 12.9898 + salt * 78.233) * 43758.5453;
    return x - Math.floor(x);
  }
  function scatter(node) {
    var pad = 30;
    node.x = pad + hash01(node.id, node.type === "a" ? 1 : 3) * (G.W - 2 * pad);
    node.y = pad + hash01(node.id, node.type === "a" ? 2 : 4) * (G.H - 2 * pad);
  }

  function makeAcc(a) {
    var n = { id: a.id, type: "a", g: a.g, x: NaN, y: NaN, vx: 0, vy: 0, xs: [], st: { naive: null, graph: null } };
    n.el = el("circle", { class: "acc", r: G.small ? 4.5 : 5 }, G.gA);
    G.acc[a.id] = n;
    G.accList.push(n);
    G.nodes.push(n);
    var grp = G.groups[a.g];
    if (grp) grp.members.push(n);
    return n;
  }

  function identShape(x) {
    var g = el("g", { class: "xid k-" + x.k }, G.gX);
    switch (x.k) {
      case "dev": el("rect", { x: -4.5, y: -4.5, width: 9, height: 9, rx: 2 }, g); break;
      case "card": el("rect", { x: -6, y: -4, width: 12, height: 8, rx: 1.5 }, g); break;
      case "phone": el("rect", { x: -4, y: -4, width: 8, height: 8, transform: "rotate(45)" }, g); break;
      default: el("circle", { r: 6.5 }, g);
    }
    return g;
  }

  function showIdent(x) {
    if (x.visible) return;
    x.visible = true;
    x.el = identShape(x);
    G.nodes.push(x);
    x.accs.forEach(function (aid) { addEdge(x, G.acc[aid]); });
  }

  function addEdge(x, a) {
    if (!a) return;
    var e = { x: x, a: a, weak: x.k === "net" };
    e.el = el("line", { class: "edge" + (e.weak ? " weak" : "") }, G.gE);
    G.edges.push(e);
  }

  function ingest(add) {
    if (!add) return;
    if (add.full) {
      resetGraph();
      state.sel = 0;
      state.insp = null;
      renderInspector();
    }
    var fresh = [];
    (add.g || []).forEach(function (g) { G.groups[g.id] = { id: g.id, k: g.k, i: g.i, members: [] }; });
    (add.a || []).forEach(function (a) { fresh.push(makeAcc(a)); });
    (add.x || []).forEach(function (x) { G.x[x.id] = { id: x.id, type: "x", k: x.k, accs: [], visible: false, x: NaN, y: NaN, vx: 0, vy: 0 }; });
    var newX = [];
    (add.e || []).forEach(function (e) {
      var a = G.acc[e[0]], x = G.x[e[1]];
      if (!a || !x) return;
      a.xs.push(x);
      x.accs.push(a.id);
      if (x.visible) addEdge(x, a);
      else if (x.accs.length >= 2) { showIdent(x); newX.push(x); }
    });
    // place new accounts next to an already placed shared identifier
    fresh.forEach(function (a) {
      for (var i = 0; i < a.xs.length; i++) {
        var x = a.xs[i];
        if (x.visible && !isNaN(x.x)) { a.x = x.x + (hash01(a.id, 5) - 0.5) * 24; a.y = x.y + (hash01(a.id, 6) - 0.5) * 24; return; }
      }
    });
    newX.forEach(function (x) {
      var sx = 0, sy = 0, n = 0;
      x.accs.forEach(function (id) { var a = G.acc[id]; if (a && !isNaN(a.x)) { sx += a.x; sy += a.y; n++; } });
      if (n) { x.x = sx / n + (hash01(x.id, 7) - 0.5) * 10; x.y = sy / n + (hash01(x.id, 8) - 0.5) * 10; }
    });
    fresh.forEach(function (a) {
      if (!isNaN(a.x)) return;
      for (var i = 0; i < a.xs.length; i++) {
        var x = a.xs[i];
        if (x.visible && !isNaN(x.x)) { a.x = x.x + (hash01(a.id, 5) - 0.5) * 24; a.y = x.y + (hash01(a.id, 6) - 0.5) * 24; return; }
      }
      scatter(a);
    });
    newX.forEach(function (x) { if (isNaN(x.x)) scatter(x); });
    if (fresh.length || newX.length) {
      G.alpha = Math.max(G.alpha, add.full ? 1 : 0.45);
      fresh.forEach(paintAcc);
      if (state.sel) updateHighlight();
    }
  }

  // ── force layout ──────────────────────────────────────────────────────
  // Soft repulsion between nearby nodes, springs on edges (weak network
  // links are long and loose), a gentle pull to the centre, walls.
  function physics(iters) {
    var N = G.nodes, n = N.length, E = G.edges, W = G.W, H = G.H;
    var sm = G.small, R = sm ? 70 : 120, R2 = R * R, C = sm ? 22 : 48, pad = sm ? 12 : 18;
    var Ls = sm ? 14 : 20, Lw = sm ? 34 : 52;
    for (var it = 0; it < iters && G.alpha > 0.004; it++) {
      var al = G.alpha;
      // many-body repulsion (inverse square, cut off at R)
      for (var i = 0; i < n; i++) {
        var p = N[i];
        for (var j = i + 1; j < n; j++) {
          var q = N[j], dx = q.x - p.x, dy = q.y - p.y, d2 = dx * dx + dy * dy;
          if (d2 >= R2) continue;
          if (d2 < 1) { dx = hash01(p.id + j, 9) - 0.5; dy = hash01(q.id + i, 10) - 0.5; d2 = 1; }
          var w = (C * al) / Math.max(d2, 36);
          p.vx -= dx * w; p.vy -= dy * w;
          q.vx += dx * w; q.vy += dy * w;
        }
      }
      for (var k = 0; k < E.length; k++) {
        var e = E[k], a = e.a, x = e.x;
        var ex = x.x - a.x, ey = x.y - a.y, ed = Math.sqrt(ex * ex + ey * ey) || 0.01;
        var L = e.weak ? Lw : Ls, s = (e.weak ? 0.06 : 0.35) * al * (ed - L) / ed;
        a.vx += ex * s * 0.5; a.vy += ey * s * 0.5;
        x.vx -= ex * s * 0.5; x.vy -= ey * s * 0.5;
      }
      var cx = W / 2, cy = H / 2, gx = sm ? 0.02 : 0.008, gy = sm ? 0.014 : 0.026;
      for (var m = 0; m < n; m++) {
        var o = N[m];
        o.vx += (cx - o.x) * gx * al;
        o.vy += (cy - o.y) * gy * al;
        o.vx *= 0.6; o.vy *= 0.6;
        o.x += o.vx; o.y += o.vy;
        if (o.x < pad) { o.x = pad; o.vx = 0; } else if (o.x > W - pad) { o.x = W - pad; o.vx = 0; }
        if (o.y < pad + 10) { o.y = pad + 10; o.vy = 0; } else if (o.y > H - pad) { o.y = H - pad; o.vy = 0; }
      }
      G.alpha *= 0.985;
    }
  }

  function render() {
    var A = G.accList;
    for (var i = 0; i < A.length; i++) {
      var a = A[i];
      a.el.setAttribute("cx", a.x.toFixed(1));
      a.el.setAttribute("cy", a.y.toFixed(1));
    }
    for (var id in G.x) {
      var x = G.x[id];
      if (x.visible) x.el.setAttribute("transform", "translate(" + x.x.toFixed(1) + "," + x.y.toFixed(1) + ")");
    }
    for (var k = 0; k < G.edges.length; k++) {
      var e = G.edges[k];
      e.el.setAttribute("x1", e.a.x.toFixed(1));
      e.el.setAttribute("y1", e.a.y.toFixed(1));
      e.el.setAttribute("x2", e.x.x.toFixed(1));
      e.el.setAttribute("y2", e.x.y.toFixed(1));
    }
    renderLabels();
  }

  // Ground-truth group labels ("family 2", "farm 1"): the engine never sees
  // them; they let the viewer judge the decisions.
  function renderLabels() {
    for (var gid in G.groups) {
      var g = G.groups[gid];
      if (g.k === "solo" || g.members.length < 2) continue;
      var minY = 1e9, sx = 0;
      g.members.forEach(function (a) { minY = Math.min(minY, a.y); sx += a.x; });
      var cx = sx / g.members.length;
      var L = G.labels[gid];
      if (!L) {
        L = G.labels[gid] = el("text", { class: "glabel" + (ATTACK[g.k] ? " bad" : ""), "text-anchor": "middle" }, G.gL, groupLabel(gid));
      }
      var half = (L.getComputedTextLength ? L.getComputedTextLength() : 60) / 2 + 4;
      L.setAttribute("x", Math.max(half, Math.min(G.W - half, cx)).toFixed(1));
      L.setAttribute("y", Math.max(12, minY - 10).toFixed(1));
    }
  }

  function relabel() {
    for (var gid in G.labels) G.labels[gid].textContent = groupLabel(gid);
  }

  // ── node status ───────────────────────────────────────────────────────
  function paintAcc(a) {
    var st = a.st[state.view];
    var cls = "acc s-" + (st ? st.act : "none") + (st && st.q ? " q" : "");
    if (state.sel) cls += a.id === state.sel ? " sel" : state.hl && state.hl[a.id] ? " hl" : " dim";
    if (a.cls !== cls) { a.cls = cls; a.el.setAttribute("class", cls); }
  }
  function repaint() { G.accList.forEach(paintAcc); }

  function noteDecision(side, ev) {
    if (!ev.a || !ev.act) return;
    var a = G.acc[ev.a];
    if (!a) return;
    var cur = a.st[side];
    if (!cur || RANK[ev.act] >= RANK[cur.act]) a.st[side] = { act: ev.act, q: !!ev.q };
    if (side === state.view) paintAcc(a);
  }

  // ── selection & inspector ─────────────────────────────────────────────
  function onSvgClick(e) {
    var r = G.svg.getBoundingClientRect();
    var px = (e.clientX - r.left) * (G.W / r.width), py = (e.clientY - r.top) * (G.H / r.height);
    var best = null, bd = (G.small ? 18 : 14) * (G.small ? 18 : 14);
    G.accList.forEach(function (a) {
      var d = (a.x - px) * (a.x - px) + (a.y - py) * (a.y - py);
      if (d < bd) { bd = d; best = a; }
    });
    select(best ? best.id : 0);
  }

  function select(id) {
    state.sel = id || 0;
    state.insp = null;
    if (state.sel) fetchInspect();
    updateHighlight();
    renderInspector();
  }

  function fetchInspect() {
    if (!state.demo || !state.sel) return;
    var r = state.demo.cmd("inspect", { a: state.sel });
    state.insp = r && r.inspect ? r.inspect : null;
    state.inspAt = performance.now();
  }

  function updateHighlight() {
    state.hl = null;
    var ids = {};
    if (state.sel && state.insp) {
      var list = state.view === "graph" ? state.insp.cl : state.insp.nb;
      (list || []).forEach(function (id) { ids[id] = 1; });
      ids[state.sel] = 1;
      state.hl = ids;
    } else if (state.sel) {
      ids[state.sel] = 1;
      state.hl = ids;
    }
    repaint();
    var on = !!state.sel;
    for (var id in G.x) {
      var x = G.x[id];
      if (!x.visible) continue;
      var lit = false;
      if (on) {
        if (state.view === "graph") lit = x.k !== "net" && x.accs.some(function (aid) { return ids[aid]; });
        else lit = (x.k === "net" || x.k === "dev") && x.accs.indexOf(state.sel) >= 0;
      }
      x.el.setAttribute("class", "xid k-" + x.k + (on ? (lit ? " hl" : " dim") : ""));
    }
    G.edges.forEach(function (e) {
      var lit = on && ids[e.a.id] && (state.view === "graph" ? !e.weak : e.x.accs.indexOf(state.sel) >= 0 && (e.x.k === "net" || e.x.k === "dev"));
      e.el.setAttribute("class", "edge" + (e.weak ? " weak" : "") + (on ? (lit ? " hl" : " dim") : ""));
    });
    var gl = G.labels;
    for (var gid in gl) {
      var g = G.groups[gid];
      gl[gid].setAttribute("class", "glabel" + (ATTACK[g.k] ? " bad" : "") + (on && !g.members.some(function (a) { return ids[a.id]; }) ? " dim" : ""));
    }
  }

  function chip(act, q) {
    var s = document.createElement("span");
    s.className = "af-chip s-" + act + (q ? " q" : "");
    s.textContent = t("af.legend." + act);
    return s;
  }

  function div(cls, text, parent) {
    var d = document.createElement("div");
    if (cls) d.className = cls;
    if (text != null) d.textContent = text;
    if (parent) parent.appendChild(d);
    return d;
  }

  function renderInspector() {
    inspEl.innerHTML = "";
    inspEl.classList.toggle("is-open", !!state.sel);
    if (!state.sel) {
      div("af-insp-empty", t("af.i.hint"), inspEl);
      return;
    }
    var a = G.acc[state.sel], I = state.insp, f = state.frame;
    var head = div("af-insp-head", null, inspEl);
    var b = document.createElement("b");
    b.textContent = t("af.i.acc", { id: state.sel });
    head.appendChild(b);
    var close = document.createElement("button");
    close.type = "button";
    close.className = "af-insp-close";
    close.setAttribute("aria-label", t("af.i.close"));
    close.textContent = "×";
    close.addEventListener("click", function () { select(0); });
    head.appendChild(close);
    if (a) {
      var gk = G.groups[a.g];
      var truth = div("af-insp-truth" + (gk && ATTACK[gk.k] ? " bad" : ""), t("af.i.truth", { g: groupLabel(a.g) }), inspEl);
      truth.title = t("af.i.truth", { g: "" });
    }
    if (!I) return;
    div("af-insp-line mute", I.age < 1440 ? t("af.i.age.min", { n: I.age }) : t("af.i.age.day", { n: Math.floor(I.age / 1440) }), inspEl);
    if (state.view === "graph") {
      var n = I.ln.n;
      div("af-insp-line", n ? t("af.i.cluster", { n: n, accs: accsWord(n) }) + " " + t("af.i.via", { parts: linkParts(I.ln) || "—" }) : t("af.i.cluster0"), inspEl);
      if (I.weak) div("af-insp-line mute", t("af.i.weak", { n: I.weak }), inspEl);
    } else {
      div("af-insp-line", t("af.i.naive", { ip: I.ip, dev: I.dev, lip: f ? f.naiveIp : 5, ldev: f ? f.naiveDev : 3 }), inspEl);
    }
    var side = I[state.view];
    var st = a && a.st[state.view];
    var dec = div("af-insp-dec", null, inspEl);
    if (!st) {
      dec.textContent = t("af.i.none");
      return;
    }
    dec.appendChild(document.createTextNode(t("af.i.last", { act: "" })));
    dec.appendChild(chip(side.act === "allow" && st.act !== "allow" ? st.act : side.act, st.q));
    if (state.view === "graph" && side.s) {
      var sc = document.createElement("span");
      sc.className = "mute";
      sc.textContent = " · " + t("af.i.score", { s: side.s });
      dec.appendChild(sc);
    }
    if (side.r && side.r.length) {
      var ul = document.createElement("ul");
      ul.className = "af-insp-r";
      side.r.forEach(function (r) {
        var li = document.createElement("li");
        var p = document.createElement("span");
        p.className = "p";
        p.textContent = state.view === "graph" ? (r.p ? "+" + r.p : "0") : "!";
        li.appendChild(p);
        li.appendChild(document.createTextNode(reasonText(r)));
        ul.appendChild(li);
      });
      inspEl.appendChild(ul);
    }
  }

  // ── floating effects ──────────────────────────────────────────────────
  function spawnFx(ev) {
    if (!ev.a || !G) return;
    var a = G.acc[ev.a];
    if (!a || isNaN(a.x)) return;
    var text = null, cls = "";
    if (ev.k === "hold_cancel" && ev.x) { text = t("af.fx.saved", { v: money(ev.v) }); cls = "good"; }
    else if (ev.k === "hold_paid" && ev.x) { text = t("af.fx.leak", { v: money(ev.v) }); cls = "bad"; }
    else if (!ev.act || ev.k === "hold_paid") return;
    else if (ev.act === "block" && !ev.x) { text = t("af.fx.block"); cls = "bad"; }
    else if (ev.x && ev.v && (ev.act === "deny" || ev.act === "review" || ev.act === "block" || ev.sms === 2)) { text = t("af.fx.saved", { v: money(ev.v) }); cls = "good"; }
    else if (ev.x && ev.v && (ev.act === "allow" || ev.sms === 1)) { text = t("af.fx.leak", { v: money(ev.v) }); cls = "bad"; }
    else if (ev.act === "sms" && !ev.x) { text = t("af.fx.sms"); cls = "warn"; }
    else if (ev.act === "hold") { text = t("af.fx.hold"); cls = "info"; }
    else if (!ev.x && (ev.act === "deny" || ev.act === "review")) { text = t("af.legend." + ev.act); cls = "bad"; }
    if (!text || ev.q) return;
    var e = el("text", { x: a.x.toFixed(1), y: (a.y - 9).toFixed(1), class: "lab-fx af-fx " + cls, "text-anchor": "middle" }, G.gF, text);
    G.fx.push({ e: e, x: a.x, y: a.y - 9, born: performance.now() });
    if (G.fx.length > 16) G.fx.shift().e.remove();
    a.el.classList.add("hit");
    setTimeout(function () { a.el.classList.remove("hit"); }, 700);
  }
  function drawFx(now) {
    for (var i = G.fx.length - 1; i >= 0; i--) {
      var f = G.fx[i], age = (now - f.born) / 1600;
      if (age >= 1) { f.e.remove(); G.fx.splice(i, 1); continue; }
      f.e.setAttribute("y", (f.y - age * 16).toFixed(1));
      f.e.setAttribute("opacity", (1 - age * age).toFixed(2));
    }
  }

  // ── scoreboard ────────────────────────────────────────────────────────
  var score = {};
  function buildScore() {
    scoreEl.innerHTML = "";
    ["naive", "graph"].forEach(function (side) {
      var b = document.createElement("button");
      b.type = "button";
      b.className = "lab-score-col";
      b.setAttribute("data-side", side);
      b.setAttribute("aria-pressed", String(state.view === side));
      b.innerHTML =
        '<span class="lab-score-head"><span class="dot"></span><span data-k="name"></span></span>' +
        '<span class="lab-big">' +
        '<span><span class="v" data-k="saved">0 ₸</span><span class="l" data-k="savedL"></span></span>' +
        '<span><span class="v" data-k="fb">0</span><span class="l" data-k="fbL"></span></span>' +
        "</span>" +
        '<span class="lab-small">' +
        '<span><span class="v" data-k="caught">0 / 0</span><span class="l" data-k="caughtL"></span></span>' +
        '<span><span class="v" data-k="leaked">0 ₸</span><span class="l" data-k="leakedL"></span></span>' +
        '<span><span class="v" data-k="rf">0</span><span class="l" data-k="rfL"></span></span>' +
        '<span><span class="v" data-k="fr">0</span><span class="l" data-k="frL"></span></span>' +
        "</span>";
      b.addEventListener("click", function () { setView(side); });
      scoreEl.appendChild(b);
      score[side] = { b: b, q: function (k) { return b.querySelector('[data-k="' + k + '"]'); }, last: {} };
    });
    labelScore();
  }

  function labelScore() {
    ["naive", "graph"].forEach(function (side) {
      var s = score[side], q = state.quiet ? ".q" : "";
      s.q("name").textContent = t("af.mode." + side);
      s.q("savedL").textContent = t("af.m.saved" + q);
      s.q("caughtL").textContent = t("af.m.caught");
      s.q("leakedL").textContent = t("af.m.leaked");
      s.q("rfL").textContent = t("af.m.rf");
      s.q("frL").textContent = t("af.m.fr");
      s.q("saved").parentNode.title = t("af.m.saved.h");
      s.q("fb").parentNode.title = t("af.m.fb.h");
      s.q("caught").parentNode.title = t("af.m.caught.h");
      s.q("leaked").parentNode.title = t("af.m.leaked.h");
      s.q("rf").parentNode.title = t("af.m.rf.h");
      s.q("fr").parentNode.title = t("af.m.fr.h");
      s.last = {};
    });
    if (state.frame) drawScore(state.frame);
  }

  function setVal(s, k, text, num, cls) {
    var e = s.q(k);
    if (s.last[k] === text) return;
    var bumped = typeof s.last[k + "#"] === "number" && num > s.last[k + "#"];
    s.last[k] = text;
    s.last[k + "#"] = num;
    e.textContent = text;
    if (cls !== undefined) e.className = "v" + (cls ? " " + cls : "");
    if (bumped && !reduceMotion) { e.classList.remove("bump"); void e.offsetWidth; e.classList.add("bump"); }
  }

  function drawScore(f) {
    var k = state.quiet ? 1 : 0;
    ["naive", "graph"].forEach(function (side) {
      var ms = f.m[side], s = score[side];
      if (!ms) return;
      var m = ms[k];
      setVal(s, "saved", money(m.saved), m.saved, m.saved > 0 ? "is-good" : "");
      setVal(s, "fb", String(m.fb), m.fb, m.fb > 0 ? "is-bad" : side === "graph" ? "is-good" : "");
      var pct = m.active ? Math.round((100 * m.fb) / m.active) : 0;
      var fbl = t("af.m.fb" + (state.quiet ? ".q" : "")) + " · " + t("af.m.fb.of", { p: pct });
      if (s.last.fbL !== fbl) { s.last.fbL = fbl; s.q("fbL").textContent = fbl; }
      setVal(s, "caught", m.caught + " / " + m.attacks, m.caught);
      setVal(s, "leaked", money(ms[0].leaked), ms[0].leaked);
      setVal(s, "rf", String(m.rf), m.rf);
      setVal(s, "fr", String(m.fr), m.fr);
    });
  }

  // ── feed ──────────────────────────────────────────────────────────────
  var LOG_MAX = 90, LOG_SHOW = 60;

  function logItem(ev, side, fresh) {
    var li = document.createElement("li");
    li.setAttribute("data-l", ev.l);
    if (fresh && !reduceMotion) li.className = "new";
    li.innerHTML = '<span class="t"></span><span class="d" aria-hidden="true"></span><span class="m"></span>';
    li.firstChild.textContent = clock(ev.t);
    var m = li.lastChild;
    if (ev.a) {
      var b = document.createElement("button");
      b.type = "button";
      b.className = "af-acc";
      b.textContent = "#" + ev.a;
      b.addEventListener("click", function () { select(ev.a); });
      m.appendChild(b);
      var g = G.groups[ev.g];
      if (g && g.k !== "solo") {
        var tag = document.createElement("span");
        tag.className = "af-tag" + (ATTACK[g.k] ? " bad" : "");
        tag.textContent = groupLabel(ev.g);
        m.appendChild(tag);
      }
      m.appendChild(document.createTextNode(" "));
    }
    m.appendChild(document.createTextNode(evText(ev, side)));
    var more = evMore(ev, side);
    if (more) {
      var sm = document.createElement("span");
      sm.className = "af-more";
      sm.textContent = more;
      m.appendChild(sm);
    }
    return li;
  }

  function shown(ev) { return allBox.checked || ev.l !== "trace"; }

  function renderLog() {
    logEl.innerHTML = "";
    var side = state.view;
    var list = state.logs[side].filter(shown).slice(-LOG_SHOW).reverse();
    if (!list.length) {
      var e = document.createElement("li");
      e.className = "empty";
      e.textContent = t("af.j.empty");
      logEl.appendChild(e);
    } else list.forEach(function (ev) { logEl.appendChild(logItem(ev, side, false)); });
    logSide.textContent = t("af.j.side", { side: t("af.side." + side) });
  }

  function pushEvents(f) {
    ["naive", "graph"].forEach(function (side) {
      var evs = f.ev[side];
      if (!evs || !evs.length) return;
      var log = state.logs[side];
      for (var i = 0; i < evs.length; i++) {
        log.push(evs[i]);
        noteDecision(side, evs[i]);
      }
      if (log.length > LOG_MAX * 3) state.logs[side] = log.slice(-LOG_MAX * 2);
      if (side !== state.view) return;
      var fresh = evs.filter(shown);
      if (fresh.length) {
        var empty = logEl.querySelector(".empty");
        if (empty) empty.remove();
        fresh.slice(-LOG_SHOW).forEach(function (ev) { logEl.insertBefore(logItem(ev, side, true), logEl.firstChild); });
        while (logEl.children.length > LOG_SHOW) logEl.lastChild.remove();
      }
      evs.forEach(spawnFx);
      announce(evs, side);
    });
  }

  var srLive = document.createElement("div");
  srLive.className = "sr-only";
  srLive.setAttribute("aria-live", "polite");
  root.appendChild(srLive);
  function announce(evs, side) {
    var now = performance.now();
    if (now - state.lastAnnounce < 4000) return;
    for (var i = evs.length - 1; i >= 0; i--) {
      if (evs[i].l === "bad" || evs[i].l === "good") {
        srLive.textContent = (evs[i].a ? "#" + evs[i].a + " " : "") + evText(evs[i], side);
        state.lastAnnounce = now;
        return;
      }
    }
  }

  // ── controls ──────────────────────────────────────────────────────────
  function hint(key) {
    hintEl.hidden = false;
    hintEl.textContent = t(key);
    hintEl.setAttribute("data-key", key);
  }

  function apply(f) {
    if (!f) return;
    if (f.epoch !== state.epoch) {
      state.epoch = f.epoch;
      state.logs = { naive: [], graph: [] };
      renderLog();
    }
    state.frame = f;
    ingest(f.add);
    pushEvents(f);
    drawScore(f);
    drawButtons(f);
    clockEl.textContent = clock(f.t);
  }

  // scenario buttons show a badge while their scenario runs
  function drawButtons(f) {
    var running = {};
    (f.camps || []).forEach(function (c) { if (c.on) running[c.k] = (running[c.k] || 0) + 1; });
    state.running = running;
    root.querySelectorAll("[data-attack]").forEach(function (b) {
      var on = running[b.getAttribute("data-attack")] > 0;
      b.classList.toggle("armed", on);
      if (on) b.setAttribute("data-armed", t("af.a.on"));
    });
  }

  function cmd(name, arg) {
    if (!state.demo) return null;
    var f = state.demo.cmd(name, arg);
    apply(f);
    return f;
  }

  function setView(side) {
    if (state.view === side) return;
    state.view = side;
    cmd("view", { view: side });
    root.querySelectorAll("#af-mode button").forEach(function (b) { b.setAttribute("aria-pressed", String(b.getAttribute("data-view") === side)); });
    ["naive", "graph"].forEach(function (s) { score[s].b.setAttribute("aria-pressed", String(s === side)); });
    labelMode();
    root.setAttribute("data-view", side);
    if (G) {
      G.fx.forEach(function (x) { x.e.remove(); });
      G.fx = [];
      updateHighlight();
    }
    renderInspector();
    renderLog();
    labelLegend();
  }

  function labelMode() {
    var d = $("af-mode-desc"), f = state.frame;
    d.setAttribute("data-i18n", "af.mode." + state.view + ".d");
    d.textContent = t("af.mode." + state.view + ".d", { ip: f ? f.naiveIp : 5, dev: f ? f.naiveDev : 3 });
  }

  function labelLegend() {
    // naive rules know only "allowed" and "blocked"
    root.querySelectorAll("[data-legend-graph]").forEach(function (e) { e.hidden = state.view !== "graph"; });
    root.querySelectorAll("[data-legend-naive]").forEach(function (e) { e.hidden = state.view !== "naive"; });
  }

  function setQuiet(q) {
    state.quiet = q;
    root.querySelectorAll("#af-run button").forEach(function (b) { b.setAttribute("aria-pressed", String((b.getAttribute("data-quiet") === "1") === q)); });
    $("af-run-desc").textContent = t(q ? "af.run.quiet.d" : "af.run.live.d");
    $("af-run-desc").setAttribute("data-i18n", q ? "af.run.quiet.d" : "af.run.live.d");
    quietBanner.hidden = !q;
    root.classList.toggle("is-quiet", q);
    cmd("quiet", { on: q });
    labelScore();
    if (q) hint("af.x.quiet");
  }

  function setPaused(p) {
    state.paused = p;
    pauseBtn.setAttribute("aria-pressed", String(p));
    pauseBtn.innerHTML = p
      ? '<span aria-hidden="true">▶</span> <span></span>'
      : '<span aria-hidden="true">❚❚</span> <span></span>';
    pauseBtn.lastChild.textContent = t(p ? "af.c.resume" : "af.c.run");
  }

  function launch(kind) {
    var f = state.frame;
    if ((state.running && state.running[kind]) >= 3) { hint("af.x.busy"); return; }
    if ((kind === "family" || kind === "famref") && f && f.famFree === 0) { hint("af.x.nofamily"); return; }
    cmd("attack", { kind: kind });
    hint("af.x." + kind);
    if (state.paused) setPaused(false);
  }

  function wire() {
    root.querySelectorAll("#af-mode button").forEach(function (b) {
      b.addEventListener("click", function () { setView(b.getAttribute("data-view")); });
    });
    root.querySelectorAll("#af-run button").forEach(function (b) {
      b.addEventListener("click", function () {
        var q = b.getAttribute("data-quiet") === "1";
        if (q !== state.quiet) setQuiet(q);
      });
    });
    root.querySelectorAll("#af-speed button").forEach(function (b) {
      b.addEventListener("click", function () {
        state.speed = +b.getAttribute("data-speed");
        root.querySelectorAll("#af-speed button").forEach(function (x) { x.setAttribute("aria-pressed", String(x === b)); });
      });
    });
    pauseBtn.addEventListener("click", function () { setPaused(!state.paused); });
    $("af-reset").addEventListener("click", function () {
      hintEl.hidden = true;
      hintEl.removeAttribute("data-key");
      score.naive.last = {};
      score.graph.last = {};
      cmd("reset", {});
      warmUp();
    });
    root.querySelectorAll("[data-attack]").forEach(function (b) {
      b.addEventListener("click", function () { launch(b.getAttribute("data-attack")); });
    });
    allBox.addEventListener("change", renderLog);
    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape" && state.sel) select(0);
    });

    Lab.onLang(function () {
      labelScore();
      labelMode();
      setPaused(state.paused);
      $("af-run-desc").textContent = t(state.quiet ? "af.run.quiet.d" : "af.run.live.d");
      if (hintEl.getAttribute("data-key")) hintEl.textContent = t(hintEl.getAttribute("data-key"));
      if (G && G.svg) {
        G.svg.querySelector("title").textContent = t("af.diagram.label");
        G.svg.querySelector("desc").textContent = t("af.diagram.desc");
        relabel();
        render();
      }
      renderInspector();
      renderLog();
      if (state.frame) {
        drawButtons(state.frame);
        clockEl.textContent = clock(state.frame.t);
      }
    });

    if ("ResizeObserver" in window) {
      var lastW = 0;
      new ResizeObserver(function () {
        var w = stage.clientWidth;
        if (!G || Math.abs(w - lastW) < 2) return;
        lastW = w;
        var d = dims();
        if (Math.abs(d.w - G.W) < 2 && Math.abs(d.h - G.H) < 2) return;
        var sx = d.w / G.W, sy = d.h / G.H;
        G.nodes.forEach(function (n) { n.x *= sx; n.y *= sy; });
        G.W = d.w;
        G.H = d.h;
        G.small = d.w < 640;
        G.svg.setAttribute("viewBox", "0 0 " + d.w + " " + d.h);
        G.svg.setAttribute("width", d.w);
        G.svg.setAttribute("height", d.h);
        G.accList.forEach(function (a) { a.el.setAttribute("r", G.small ? 4.5 : 5); });
        G.alpha = Math.max(G.alpha, 0.3);
      }).observe(stage);
    }
    if ("IntersectionObserver" in window) {
      new IntersectionObserver(function (es) { state.visible = es[0].isIntersecting; }, { rootMargin: "120px" }).observe(root);
    }
  }

  // ── loop ──────────────────────────────────────────────────────────────
  var last = 0;
  function loop(now) {
    var dt = Math.min(250, last ? now - last : 16);
    last = now;
    if (state.demo && state.frame && state.visible) {
      if (!state.paused) {
        state.acc += (dt * state.speed) / TICK_MS;
        var n = Math.floor(state.acc);
        if (n > 0) {
          state.acc -= n;
          apply(state.demo.step(Math.min(n, 40)));
        }
      }
      if (G.alpha > 0.004) {
        physics(reduceMotion ? 60 : 2);
        render();
      } else if (G.fx.length) {
        renderLabels();
      }
      drawFx(now);
      if (state.sel && now - state.inspAt > 1000) {
        fetchInspect();
        updateHighlight();
        renderInspector();
      }
    }
    requestAnimationFrame(loop);
  }

  // A little history first so the counters and the feed are not empty.
  function warmUp() {
    apply(state.demo.step(20));
    physics(320);
    render();
  }

  // ── boot ──────────────────────────────────────────────────────────────
  resetGraph();
  buildScore();
  wire();
  setPaused(state.paused);
  labelMode();
  labelLegend();
  root.setAttribute("data-view", state.view);
  renderInspector();
  renderLog();

  Lab.onEngineProgress(function (p) {
    if (p.phase === "download") {
      var kb = Math.round(p.loaded / 1024);
      loaderText.textContent = t("engine.loading") + "… " + (kb ? kb + " KB" : "");
      if (p.total) {
        loaderBar.classList.remove("indet");
        loaderBar.firstChild.style.width = Math.round((p.loaded / p.total) * 100) + "%";
      }
    } else if (p.phase === "start") {
      loaderText.textContent = t("engine.starting") + "…";
    } else if (p.phase === "error") {
      loader.classList.add("is-error");
      loaderBar.hidden = true;
      loaderText.textContent = p.message;
    }
  });

  Lab.create("antifraud", { seed: 42, view: state.view })
    .then(function (demo) {
      state.demo = demo;
      warmUp();
      labelMode();
      loader.hidden = true;
      requestAnimationFrame(loop);
    })
    .catch(function () { /* the loader already shows the error */ });
})();
