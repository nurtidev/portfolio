// Demo 01 — reliable task processing. Drives the Go engine ("reliability")
// and renders: scoreboard, live SVG diagram, fault controls and the journal.
// The engine owns all logic and timing; this file only draws frames.
(function () {
  "use strict";

  var Lab = window.Lab;
  Lab.addStrings(window.LAB_I18N_RELIABILITY);
  var t = Lab.t;

  var root = document.getElementById("reliability");
  if (!root) return;
  var $ = function (id) { return document.getElementById(id); };
  var SVGNS = "http://www.w3.org/2000/svg";

  var stage = $("rl-stage"), loader = $("rl-loader"), loaderText = $("rl-loader-text"), loaderBar = $("rl-loader-bar");
  var scoreEl = $("rl-score"), logEl = $("rl-log"), logSide = $("rl-log-side"), hintEl = $("rl-hint"), clockEl = $("rl-clock");
  var allBox = $("rl-all"), pauseBtn = $("rl-pause"), chaosBtn = $("rl-chaos"), brokerBtn = $("rl-broker"), slowBtn = $("rl-slow");

  var reduceMotion = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  var state = {
    demo: null,
    frame: null,
    view: "reliable",
    paused: reduceMotion,
    speed: 1,
    acc: 0,
    visible: true,
    brokerDown: false,
    slow: false,
    chaos: false,
    workers: 3,
    layout: null, // "h" | "v"
    logs: { naive: [], reliable: [] },
    prev: null, // previous metrics, for bump animations
    lastAnnounce: 0,
  };

  // ── layout ────────────────────────────────────────────────────────────
  // Two hand-tuned layouts: horizontal (wide) and vertical (phones). Node
  // rects are in viewBox units; edges are cubic Béziers between anchors.
  function layoutH(n) {
    var L = {
      w: 1000, h: 420,
      client: { x: 10, y: 180, w: 86, h: 60 },
      api: { x: 132, y: 180, w: 86, h: 60 },
      db: { x: 254, y: 116, w: 134, h: 188 },
      rec: { x: 254, y: 330, w: 134, h: 60 },
      relay: { x: 424, y: 180, w: 104, h: 60 },
      broker: { x: 562, y: 146, w: 116, h: 128 },
      ext: { x: 872, y: 146, w: 120, h: 128 },
      workers: [],
    };
    var gap = Math.min(80, 330 / n);
    for (var i = 0; i < n; i++) {
      L.workers.push({ x: 714, y: 210 + (i - (n - 1) / 2) * gap - 26, w: 122, h: 52 });
    }
    return L;
  }

  function layoutV(n) {
    var L = {
      w: 360, h: 770,
      client: { x: 105, y: 8, w: 150, h: 48 },
      api: { x: 105, y: 92, w: 150, h: 48 },
      db: { x: 18, y: 178, w: 206, h: 128 },
      rec: { x: 240, y: 178, w: 102, h: 64 },
      relay: { x: 61, y: 340, w: 120, h: 48 },
      broker: { x: 90, y: 424, w: 180, h: 88 },
      ext: { x: 90, y: 672, w: 180, h: 88 },
      workers: [],
    };
    var gap = 8, w = (324 - (n - 1) * gap) / n;
    for (var i = 0; i < n; i++) L.workers.push({ x: 18 + i * (w + gap), y: 556, w: w, h: 68 });
    return L;
  }

  function mid(r, side) {
    switch (side) {
      case "r": return [r.x + r.w, r.y + r.h / 2];
      case "l": return [r.x, r.y + r.h / 2];
      case "t": return [r.x + r.w / 2, r.y];
      case "b": return [r.x + r.w / 2, r.y + r.h];
    }
  }
  function off(p, dx, dy) { return [p[0] + dx, p[1] + dy]; }
  function hcurve(a, b) { var mx = (a[0] + b[0]) / 2; return [a, [mx, a[1]], [mx, b[1]], b]; }
  function vcurve(a, b) { var my = (a[1] + b[1]) / 2; return [a, [a[0], my], [b[0], my], b]; }

  // Edge geometry keyed "from>to" (node names as the engine uses them).
  function edges(L, horiz) {
    var E = {};
    var c = horiz ? hcurve : vcurve;
    var o = horiz ? "r" : "b", i = horiz ? "l" : "t";
    E["client>api"] = c(mid(L.client, o), mid(L.api, i));
    E["api>db"] = c(mid(L.api, o), mid(L.db, i));
    if (horiz) {
      E["db>relay"] = c(mid(L.db, o), mid(L.relay, i));
      E["relay>broker"] = c(mid(L.relay, o), mid(L.broker, i));
      var a = mid(L.api, "t"), b = mid(L.broker, "t");
      E["api>broker"] = [a, [a[0], 40], [b[0], 40], b];
      var r = mid(L.rec, "b"), x = mid(L.ext, "b");
      E["rec>ext"] = [r, [r[0] + 220, 418], [x[0], 418], x];
    } else {
      E["db>relay"] = c(mid(L.db, o), mid(L.relay, i));
      E["relay>broker"] = c(mid(L.relay, o), mid(L.broker, i));
      // Phones: route the naive direct publish down the right gutter as a
      // polyline (a curve would cut through the DB and reconcile boxes). The
      // decorative reconcile → external line is skipped: no tokens use it.
      var a2 = mid(L.api, "r"), b2 = mid(L.broker, "r");
      E["api>broker"] = poly([a2, [350, a2[1]], [350, b2[1]], b2]);
    }
    L.workers.forEach(function (w, k) {
      var name = "w" + (k + 1);
      E["broker>" + name] = c(mid(L.broker, o), mid(w, i));
      if (horiz) {
        E[name + ">ext"] = c(off(mid(w, "r"), 0, -7), off(mid(L.ext, "l"), 0, -10 + k * 2));
        E["ext>" + name] = c(off(mid(L.ext, "l"), 0, 12 + k * 2), off(mid(w, "r"), 0, 7));
      } else {
        E[name + ">ext"] = c(off(mid(w, "b"), -8, 0), off(mid(L.ext, "t"), -14 + k * 3, 0));
        E["ext>" + name] = c(off(mid(L.ext, "t"), 14 + k * 3, 0), off(mid(w, "b"), 8, 0));
      }
    });
    return E;
  }

  // A polyline edge; plain arrays of 4 points are cubic Béziers.
  function poly(pts) {
    var lens = [], total = 0;
    for (var i = 1; i < pts.length; i++) {
      var d = Math.hypot(pts[i][0] - pts[i - 1][0], pts[i][1] - pts[i - 1][1]);
      lens.push(d);
      total += d;
    }
    return { poly: true, pts: pts, lens: lens, total: total };
  }

  function bez(P, u) {
    if (P.poly) {
      var dist = u * P.total;
      for (var i = 0; i < P.lens.length; i++) {
        if (dist <= P.lens[i] || i === P.lens.length - 1) {
          var f = P.lens[i] ? Math.min(1, dist / P.lens[i]) : 0, A = P.pts[i], B = P.pts[i + 1];
          return [A[0] + (B[0] - A[0]) * f, A[1] + (B[1] - A[1]) * f];
        }
        dist -= P.lens[i];
      }
    }
    var v = 1 - u;
    var a = v * v * v, b = 3 * v * v * u, c = 3 * v * u * u, d = u * u * u;
    return [a * P[0][0] + b * P[1][0] + c * P[2][0] + d * P[3][0], a * P[0][1] + b * P[1][1] + c * P[2][1] + d * P[3][1]];
  }
  function pathD(P) {
    if (P.poly) return "M" + P.pts.map(function (p) { return p.join(","); }).join(" L");
    return "M" + P[0].join(",") + " C" + P[1].join(",") + " " + P[2].join(",") + " " + P[3].join(",");
  }

  // ── static SVG ────────────────────────────────────────────────────────
  var svg = null, geo = null, refs = null, tokLayer = null, fxLayer = null, tokPool = [], fxList = [];

  function el(name, attrs, parent, text) {
    var e = document.createElementNS(SVGNS, name);
    for (var k in attrs) e.setAttribute(k, attrs[k]);
    if (text != null) e.textContent = text;
    if (parent) parent.appendChild(e);
    return e;
  }

  function node(g, r, cls) {
    var n = el("g", { class: "node " + (cls || "") }, g);
    el("rect", { class: "box", x: r.x, y: r.y, width: r.w, height: r.h }, n);
    return n;
  }

  function txt(parent, x, y, cls, s, anchor) {
    return el("text", { x: x, y: y, class: cls, "text-anchor": anchor || "middle" }, parent, s);
  }

  function chips(parent, x, y, cols, rows, size, gap) {
    var list = [];
    for (var r = 0; r < rows; r++)
      for (var c = 0; c < cols; c++)
        list.push(el("rect", { class: "chip", x: x + c * (size + gap), y: y + r * (size + gap), width: size, height: size, visibility: "hidden" }, parent));
    return list;
  }

  function build() {
    var horiz = stage.clientWidth >= 640;
    var n = state.workers;
    var L = horiz ? layoutH(n) : layoutV(n);
    var E = edges(L, horiz);
    var naive = state.view === "naive";
    state.layout = horiz ? "h" : "v";
    geo = { L: L, E: E, horiz: horiz };

    if (svg) svg.remove();
    // Crop empty space above the nodes; the naive direct-publish arc peaks near y=70.
    var top = 0;
    if (horiz) {
      top = L.db.y;
      L.workers.forEach(function (w) { top = Math.min(top, w.y); });
      top = Math.max(0, Math.min(top - 44, 56)); // same for both views: no jump on toggle
    }
    svg = el("svg", { class: "rl-svg", viewBox: "0 " + top + " " + L.w + " " + (L.h - top), role: "img", "aria-labelledby": "rl-svg-title rl-svg-desc", preserveAspectRatio: "xMidYMid meet" });
    el("title", { id: "rl-svg-title" }, svg, t("r.diagram.label"));
    el("desc", { id: "rl-svg-desc" }, svg, t("r.diagram.desc"));
    var gE = el("g", {}, svg), gN = el("g", {}, svg);
    tokLayer = el("g", {}, svg);
    fxLayer = el("g", {}, svg);
    tokPool = [];

    var offRel = naive ? " off" : "";
    el("path", { class: "edge", d: pathD(E["client>api"]) }, gE);
    el("path", { class: "edge", d: pathD(E["api>db"]) }, gE);
    el("path", { class: "edge" + offRel, d: pathD(E["db>relay"]) }, gE);
    el("path", { class: "edge" + offRel, d: pathD(E["relay>broker"]) }, gE);
    if (naive) el("path", { class: "edge naive-pub", d: pathD(E["api>broker"]) }, gE);
    if (E["rec>ext"]) el("path", { class: "edge off", d: pathD(E["rec>ext"]), "stroke-dasharray": "2 5", opacity: naive ? 0.25 : 0.6 }, gE);
    L.workers.forEach(function (w, k) {
      var name = "w" + (k + 1);
      el("path", { class: "edge", d: pathD(E["broker>" + name]) }, gE);
      el("path", { class: "edge", d: pathD(E[name + ">ext"]) }, gE);
    });

    refs = { workers: [] };
    var r;
    // client
    r = L.client; refs.client = node(gN, r);
    txt(refs.client, r.x + r.w / 2, r.y + r.h / 2 - 3, "t", t("r.n.client"));
    txt(refs.client, r.x + r.w / 2, r.y + r.h / 2 + 13, "s", t("r.n.client.s"));
    // api
    r = L.api; refs.api = node(gN, r);
    txt(refs.api, r.x + r.w / 2, r.y + r.h / 2 - 3, "t", t("r.n.api"));
    refs.apiSub = txt(refs.api, r.x + r.w / 2, r.y + r.h / 2 + 13, "s", t("r.n.api.s"));
    // db
    r = L.db; refs.db = node(gN, r);
    var dx = r.x + 12;
    txt(refs.db, dx, r.y + 20, "t", t("r.n.db"), "start");
    if (horiz) {
      // stacked: open tasks above, outbox below
      var half = r.y + r.h / 2 + 6;
      txt(refs.db, dx, r.y + 38, "s", t("r.n.db.tasks"), "start");
      refs.dbTasks = txt(refs.db, dx, r.y + 58, "n", "0", "start");
      el("line", { class: "div", x1: r.x + 8, x2: r.x + r.w - 8, y1: half - 12, y2: half - 12 }, refs.db);
      refs.dbOutLabel = txt(refs.db, dx, half + 4, "s", naive ? t("r.n.db.nooutbox") : t("r.n.db.outbox"), "start");
      refs.dbOut = txt(refs.db, dx, half + 24, "n", naive ? "" : "0", "start");
      refs.dbChips = chips(refs.db, dx, half + 34, 9, 2, 8, 4);
    } else {
      // side by side: open tasks | outbox
      var cx2 = r.x + r.w / 2 + 8;
      txt(refs.db, dx, r.y + 44, "s", t("r.n.db.tasks"), "start");
      refs.dbTasks = txt(refs.db, dx, r.y + 66, "n", "0", "start");
      el("line", { class: "div", x1: r.x + r.w / 2, x2: r.x + r.w / 2, y1: r.y + 32, y2: r.y + r.h - 10 }, refs.db);
      refs.dbOutLabel = txt(refs.db, cx2, r.y + 44, "s", naive ? t("r.n.db.nooutbox") : t("r.n.db.outbox"), "start");
      refs.dbOut = txt(refs.db, cx2, r.y + 66, "n", naive ? "" : "0", "start");
      refs.dbChips = chips(refs.db, cx2, r.y + 78, 7, 3, 8, 4);
    }
    // reconcile
    r = L.rec; refs.rec = node(gN, r, naive ? "off" : "");
    txt(refs.rec, r.x + 12, r.y + 22, "t", t("r.n.rec"), "start");
    refs.recSub = txt(refs.rec, r.x + 12, r.y + 40, "s", naive ? t("r.n.rec.off") : t("r.n.rec.s"), "start");
    refs.recN = txt(refs.rec, r.x + r.w - 12, r.y + 30, "n", naive ? "" : "0", "end");
    // relay
    r = L.relay; refs.relay = node(gN, r, naive ? "off" : "");
    txt(refs.relay, r.x + r.w / 2, r.y + r.h / 2 - 3, "t", t("r.n.relay"));
    txt(refs.relay, r.x + r.w / 2, r.y + r.h / 2 + 13, "s", naive ? t("r.n.relay.off") : t("r.n.relay.s"));
    // broker
    r = L.broker; refs.broker = node(gN, r);
    txt(refs.broker, r.x + 12, r.y + 22, "t", t("r.n.broker"), "start");
    refs.brokerSub = txt(refs.broker, r.x + 12, r.y + 40, "s", t("r.n.broker.s"), "start");
    refs.brokerN = txt(refs.broker, r.x + r.w - 12, r.y + 30, "n", "0", "end");
    refs.brokerChips = chips(refs.broker, r.x + 12, r.y + (horiz ? 56 : 52), horiz ? 8 : 13, horiz ? 5 : 2, 8, 4);
    // workers
    L.workers.forEach(function (w, k) {
      var g = node(gN, w);
      var compact = !horiz || w.w < 100;
      var cx = w.x + (compact ? w.w / 2 : 10), an = compact ? "middle" : "start";
      var title = t(compact ? "r.n.worker.short" : "r.n.worker", { n: k + 1 });
      txt(g, cx, w.y + (compact ? 16 : 18), "t", title, an);
      var l1 = txt(g, cx, w.y + (compact ? 32 : 34), "s", t("r.ph.idle"), an);
      var l2 = compact ? txt(g, cx, w.y + 46, "s", "", an) : null;
      var barW = w.w - 20;
      el("rect", { x: w.x + 10, y: w.y + w.h - 9, width: barW, height: 3, fill: "var(--line)" }, g);
      var bar = el("rect", { class: "prog", x: w.x + 10, y: w.y + w.h - 9, width: 0, height: 3 }, g);
      refs.workers.push({ g: g, l1: l1, l2: l2, bar: bar, barW: barW, compact: compact, last: "" });
    });
    // external system
    r = L.ext; refs.ext = node(gN, r);
    var ex = r.x + r.w / 2;
    txt(refs.ext, ex, r.y + 24, "t", t("r.n.ext"));
    txt(refs.ext, ex, r.y + 42, "s", t("r.n.ext.s"));
    refs.extN = txt(refs.ext, ex, r.y + (horiz ? 76 : 66), "n", "0");
    refs.extSub = txt(refs.ext, ex, r.y + (horiz ? 96 : 82), "s", t("r.n.ext.exec"));

    stage.insertBefore(svg, loader);
    refs.cache = {};
    if (state.frame) drawNodes(state.frame);
  }

  // ── dynamic drawing ───────────────────────────────────────────────────
  function setText(e, s) { if (e && e.textContent !== s) e.textContent = s; }
  function setCls(e, key, cls) {
    if (refs.cache[key] !== cls) { refs.cache[key] = cls; e.setAttribute("class", cls); }
  }
  function fillChips(list, n, warn) {
    for (var i = 0; i < list.length; i++) {
      var on = i < n;
      list[i].setAttribute("visibility", on ? "visible" : "hidden");
      if (on) list[i].setAttribute("class", warn ? "chip warn" : "chip");
    }
  }

  function drawNodes(f) {
    var nd = f.nodes, tg = f.toggles, naive = state.view === "naive";
    setText(refs.apiSub, nd.apiq > 0 ? (Lab.lang === "ru" ? "очередь " : "queue ") + nd.apiq : t("r.n.api.s"));
    setText(refs.dbTasks, String(nd.tasks));
    if (!naive) {
      setText(refs.dbOut, String(nd.outbox));
      fillChips(refs.dbChips, nd.outbox, !tg.brokerUp);
      setText(refs.recN, String(nd.rec));
      setCls(refs.rec, "rec", "node" + (nd.rec > 0 ? " slow" : ""));
    } else {
      fillChips(refs.dbChips, 0);
    }
    setText(refs.brokerN, String(nd.queue));
    fillChips(refs.brokerChips, nd.queue, false);
    setCls(refs.broker, "broker", "node" + (tg.brokerUp ? "" : " down"));
    setText(refs.brokerSub, tg.brokerUp ? t("r.n.broker.s") : t("r.n.broker.down"));
    refs.brokerSub.setAttribute("class", tg.brokerUp ? "s" : "s bad");
    setCls(refs.ext, "ext", "node" + (tg.extSlow ? " slow" : nd.exec > 0 ? " busy" : ""));
    setText(refs.extN, String(nd.exec));
    setText(refs.extSub, tg.extSlow ? t("r.n.ext.slow") : t("r.n.ext.exec"));
    refs.extSub.setAttribute("class", tg.extSlow ? "s warn" : "s");
    for (var i = 0; i < refs.workers.length && i < nd.workers.length; i++) {
      var w = nd.workers[i], R = refs.workers[i];
      var flash = R.flashUntil && performance.now() < R.flashUntil ? " " + R.flashCls : "";
      setCls(R.g, "w" + i, "node" + (w.s === "down" ? " down" : w.s === "busy" ? " busy" : "") + flash);
      var ph = t("r.ph." + w.ph);
      if (R.compact) {
        setText(R.l1, w.s === "busy" ? w.task || "" : ph);
        setText(R.l2, w.s === "busy" ? ph : "");
      } else {
        setText(R.l1, w.s === "busy" && w.task ? w.task + " · " + ph : ph);
      }
      R.l1.setAttribute("class", w.s === "down" ? "s bad" : w.s === "busy" ? "s acc" : "s");
      R.bar.setAttribute("width", (w.s === "idle" ? 0 : Math.max(0, Math.min(1, w.p)) * R.barW).toFixed(1));
      R.bar.setAttribute("class", w.s === "down" ? "prog down" : "prog");
    }
  }

  function drawTokens(f, frac) {
    var toks = f.tok, now = f.t + frac, used = 0;
    for (var i = 0; i < toks.length; i++) {
      var k = toks[i], P = geo.E[k.f + ">" + k.to];
      if (!P) continue;
      var span = Math.max(1, k.e - k.s);
      var u = Math.max(0, Math.min(1, (now - k.s) / span));
      var fading = k.k === "lost" || k.k === "drop";
      var op = fading ? (u < 0.45 ? 1 : Math.max(0, 1 - (u - 0.45) * 4)) : 1;
      if (op <= 0) continue;
      var p = bez(P, u);
      var c = tokPool[used];
      if (!c) { c = el("circle", { r: geo.horiz ? 6 : 6.5 }, tokLayer); tokPool.push(c); }
      used++;
      var cls = "tok " + (k.f === "client" ? (k.k === "retry" ? "retry" : "req") : (k.k || "msg"));
      if (c.getAttribute("class") !== cls) c.setAttribute("class", cls);
      c.setAttribute("cx", p[0].toFixed(1));
      c.setAttribute("cy", p[1].toFixed(1));
      c.setAttribute("opacity", op.toFixed(2));
      c.setAttribute("visibility", "visible");
    }
    for (var j = used; j < tokPool.length; j++) tokPool[j].setAttribute("visibility", "hidden");
  }

  // Floating labels over nodes for notable events.
  var FX = {
    double: ["ext", "fx.double", "bad"],
    publish_lost: ["broker", "fx.lost", "bad"],
    naive_dup_task: ["api", "fx.dup", "bad"],
    dedup_api: ["api", "fx.dedup", "good"],
    skip_done: ["w", "fx.skip", "good"],
    skip_busy: ["w", "fx.skip", "good"],
    skip_rec: ["w", "fx.skip", "good"],
    crash_before_cmd: ["w", "fx.crash", "bad"],
    crash_mid_send: ["w", "fx.crash", "bad"],
    crash_after_cmd: ["w", "fx.crash", "bad"],
    crash_before_save: ["w", "fx.crash", "bad"],
    lease_rec: ["rec", "fx.rec", "warn"],
    timeout_rec: ["rec", "fx.rec", "warn"],
    rec_executed: ["rec", "fx.recok", "good"],
    rec_requeue: ["db", "fx.requeue", "good"],
    lease_requeue: ["db", "fx.requeue", "good"],
    link_drop: ["ext", "fx.drop", "warn"],
    cmd_lost: ["ext", "fx.drop", "warn"],
    naive_retry: ["w", "fx.retry", "warn"],
    redeliver: ["broker", "fx.retry", "warn"],
    dup_delivery: ["broker", "fx.retry", "warn"],
  };

  function spawnFx(ev) {
    var spec = FX[ev.k];
    if (!spec || !geo) return;
    var r, R = null;
    if (spec[0] === "w") {
      r = geo.L.workers[(ev.w || 1) - 1];
      R = refs.workers[(ev.w || 1) - 1];
    } else r = geo.L[spec[0]];
    if (!r) return;
    // Reconcile sits under the DB box in the wide layout: its labels float
    // downwards from below it. Labels on the same node never overlap.
    var key = spec[0] === "w" ? "w" + ev.w : spec[0], now = performance.now();
    var down = spec[0] === "rec" && geo.horiz, dir = down ? 1 : -1;
    var x = r.x + r.w / 2, y = down ? r.y + r.h + 16 : r.y - 6;
    // The same label on the same node within a moment reads as one event:
    // restart the existing one instead of stacking a near-duplicate.
    for (var j = 0; j < fxList.length; j++) {
      var g = fxList[j];
      if (g.key === key && g.label === spec[1] && now - g.born < 900) { g.born = now; g.y = g.cy; return; }
    }
    fxList.forEach(function (f) {
      if (f.key === key && Math.abs(f.cy - y) < 14) y = down ? Math.max(y, f.cy + 14) : Math.min(y, f.cy - 14);
    });
    var e = el("text", { x: x, y: y, class: "lab-fx " + spec[2], "text-anchor": "middle" }, fxLayer, t(spec[1]));
    fxList.push({ e: e, y: y, cy: y, dir: dir, born: now, key: key, label: spec[1] });
    if (fxList.length > 14) fxList.shift().e.remove();
    if (R) { R.flashUntil = performance.now() + 700; R.flashCls = spec[2] === "bad" ? "flash-bad" : spec[2] === "good" ? "flash-good" : ""; }
  }

  function drawFx(now) {
    for (var i = fxList.length - 1; i >= 0; i--) {
      var f = fxList[i], age = (now - f.born) / 1500;
      if (age >= 1) { f.e.remove(); fxList.splice(i, 1); continue; }
      f.cy = f.y + f.dir * age * 18;
      f.e.setAttribute("y", f.cy.toFixed(1));
      f.e.setAttribute("opacity", (1 - age * age).toFixed(2));
    }
  }

  // ── scoreboard ────────────────────────────────────────────────────────
  var score = {};
  function buildScore() {
    scoreEl.innerHTML = "";
    ["naive", "reliable"].forEach(function (side) {
      var b = document.createElement("button");
      b.type = "button";
      b.className = "lab-score-col";
      b.setAttribute("data-side", side);
      b.setAttribute("aria-pressed", String(state.view === side));
      b.innerHTML =
        '<span class="lab-score-head"><span class="dot"></span><span data-k="name"></span></span>' +
        '<span class="lab-big">' +
        '<span title=""><span class="v" data-k="lost">0</span><span class="l" data-k="lostL"></span></span>' +
        '<span title=""><span class="v" data-k="dups">0</span><span class="l" data-k="dupsL"></span></span>' +
        "</span>" +
        '<span class="lab-small">' +
        '<span><span class="v" data-k="done">0 / 0</span><span class="l" data-k="doneL"></span></span>' +
        '<span><span class="v" data-k="rec">0</span><span class="l" data-k="recL"></span></span>' +
        '<span><span class="v" data-k="dedup">0</span><span class="l" data-k="dedupL"></span></span>' +
        '<span><span class="v" data-k="p95">—</span><span class="l" data-k="p95L"></span></span>' +
        "</span>";
      b.addEventListener("click", function () { setView(side); });
      scoreEl.appendChild(b);
      var q = function (k) { return b.querySelector('[data-k="' + k + '"]'); };
      score[side] = { b: b, q: q, last: {} };
    });
    labelScore();
  }

  function labelScore() {
    ["naive", "reliable"].forEach(function (side) {
      var s = score[side];
      s.q("name").textContent = t("r.mode." + side);
      s.q("lostL").textContent = t("r.m.lost");
      s.q("dupsL").textContent = t("r.m.dups");
      s.q("doneL").textContent = t("r.m.done") + " / " + t("r.m.accepted");
      s.q("recL").textContent = t("r.m.rec");
      s.q("dedupL").textContent = t("r.m.dedup");
      s.q("p95L").textContent = t("r.m.p95");
      s.q("lost").parentNode.title = t("r.m.lost.h");
      s.q("dups").parentNode.title = t("r.m.dups.h");
      s.q("rec").parentNode.title = t("r.m.rec.h");
      s.q("p95").parentNode.title = t("r.m.p95.h");
    });
  }

  function setNum(s, k, v, tone) {
    if (s.last[k] === v) return;
    var e = s.q(k);
    var bumped = typeof s.last[k] === "number" && typeof v === "number" && v > s.last[k];
    s.last[k] = v;
    e.textContent = String(v);
    if (tone !== undefined) e.className = "v" + (tone ? " " + tone : "");
    if (bumped && !reduceMotion) { e.classList.remove("bump"); void e.offsetWidth; e.classList.add("bump"); }
  }

  function drawScore(f) {
    ["naive", "reliable"].forEach(function (side) {
      var m = f.m[side], s = score[side];
      if (!m) return;
      setNum(s, "lost", m.lost, m.lost > 0 ? "is-bad" : side === "reliable" ? "is-good" : "");
      setNum(s, "dups", m.dups, m.dups > 0 ? "is-bad" : side === "reliable" ? "is-good" : "");
      var done = m.done + " / " + m.accepted;
      if (s.last.done !== done) { s.last.done = done; s.q("done").textContent = done; }
      if (side === "naive") {
        if (s.last.rec !== "na") { s.last.rec = "na"; s.q("rec").textContent = t("r.m.na"); s.q("dedup").textContent = t("r.m.na"); s.last.dedup = "na"; }
      } else {
        setNum(s, "rec", m.rec);
        setNum(s, "dedup", m.dedup);
      }
      var p95 = m.p95 > 0 ? m.p95.toFixed(1) + " " + t("r.m.sec") : t("r.m.na");
      if (s.last.p95 !== p95) { s.last.p95 = p95; s.q("p95").textContent = p95; }
    });
  }

  // ── journal ───────────────────────────────────────────────────────────
  var LOG_MAX = 80, LOG_SHOW = 60;

  function evText(ev) {
    return t("ev." + ev.k, { task: ev.task || "", w: ev.w || "", n: ev.n || "" });
  }
  function fmtT(tick, tickMs) { return ((tick * (tickMs || 100)) / 1000).toFixed(1) + " s"; }

  function logItem(ev, fresh) {
    var li = document.createElement("li");
    li.setAttribute("data-l", ev.l);
    if (fresh && !reduceMotion) li.className = "new";
    li.innerHTML = '<span class="t"></span><span class="d" aria-hidden="true"></span><span class="m"></span>';
    li.firstChild.textContent = fmtT(ev.t, state.frame && state.frame.tickMs);
    li.lastChild.textContent = evText(ev);
    return li;
  }

  function shown(ev) { return allBox.checked || ev.l !== "trace"; }

  function renderLog() {
    logEl.innerHTML = "";
    var list = state.logs[state.view].filter(shown).slice(-LOG_SHOW).reverse();
    if (!list.length) {
      var e = document.createElement("li");
      e.className = "empty";
      e.textContent = t("r.j.empty");
      logEl.appendChild(e);
    } else list.forEach(function (ev) { logEl.appendChild(logItem(ev, false)); });
    logSide.textContent = t("r.j.side", { side: t("r.side." + state.view) });
  }

  function pushEvents(f) {
    ["naive", "reliable"].forEach(function (side) {
      var evs = f.ev[side];
      if (!evs || !evs.length) return;
      var log = state.logs[side];
      for (var i = 0; i < evs.length; i++) log.push(evs[i]);
      if (log.length > LOG_MAX * 3) state.logs[side] = log.slice(-LOG_MAX * 2);
      if (side !== state.view) return;
      var fresh = evs.filter(shown);
      if (fresh.length) {
        var empty = logEl.querySelector(".empty");
        if (empty) empty.remove();
        fresh.slice(-LOG_SHOW).forEach(function (ev) { logEl.insertBefore(logItem(ev, true), logEl.firstChild); });
        while (logEl.children.length > LOG_SHOW) logEl.lastChild.remove();
      }
      evs.forEach(spawnFx);
      announce(evs);
    });
  }

  // Screen readers: one polite summary of the latest notable event, at most
  // every 4 seconds (the journal itself is not live, it would be too chatty).
  var srLive = document.createElement("div");
  srLive.className = "sr-only";
  srLive.setAttribute("aria-live", "polite");
  root.appendChild(srLive);
  function announce(evs) {
    var now = performance.now();
    if (now - state.lastAnnounce < 4000) return;
    for (var i = evs.length - 1; i >= 0; i--) {
      if (evs[i].l === "bad" || evs[i].l === "good") {
        srLive.textContent = evText(evs[i]);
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
    state.frame = f;
    pushEvents(f);
    drawScore(f);
    drawNodes(f);
    var armed = f.armed || {};
    root.querySelectorAll("[data-fault]").forEach(function (b) {
      var a = armed[b.getAttribute("data-fault")] > 0;
      b.classList.toggle("armed", a);
      if (a) b.setAttribute("data-armed", t("r.armed"));
    });
    setText(clockEl, "t = " + fmtT(f.t, f.tickMs));
  }

  function cmd(name, arg) {
    if (!state.demo) return;
    apply(state.demo.cmd(name, arg));
  }

  function setView(side) {
    if (state.view === side) return;
    state.view = side;
    cmd("view", { view: side });
    root.querySelectorAll("#rl-mode button").forEach(function (b) { b.setAttribute("aria-pressed", String(b.getAttribute("data-view") === side)); });
    ["naive", "reliable"].forEach(function (s) { score[s].b.setAttribute("aria-pressed", String(s === side)); });
    var d = $("rl-mode-desc");
    d.setAttribute("data-i18n", "r.mode." + side + ".d");
    d.textContent = t("r.mode." + side + ".d");
    fxList.forEach(function (x) { x.e.remove(); });
    fxList = [];
    build();
    renderLog();
  }

  function setPaused(p) {
    state.paused = p;
    pauseBtn.setAttribute("aria-pressed", String(p));
    pauseBtn.innerHTML = p
      ? '<span aria-hidden="true">▶</span> <span data-i18n="r.c.resume"></span>'
      : '<span aria-hidden="true">❚❚</span> <span data-i18n="r.c.run"></span>';
    pauseBtn.lastChild.textContent = t(p ? "r.c.resume" : "r.c.run");
  }

  function labelToggles() {
    brokerBtn.textContent = t(state.brokerDown ? "r.f.broker.on" : "r.f.broker");
    brokerBtn.setAttribute("data-i18n", state.brokerDown ? "r.f.broker.on" : "r.f.broker");
    brokerBtn.setAttribute("aria-pressed", String(state.brokerDown));
    slowBtn.textContent = t(state.slow ? "r.f.slow.on" : "r.f.slow");
    slowBtn.setAttribute("data-i18n", state.slow ? "r.f.slow.on" : "r.f.slow");
    slowBtn.setAttribute("aria-pressed", String(state.slow));
    chaosBtn.setAttribute("aria-pressed", String(state.chaos));
  }

  function wire() {
    root.querySelectorAll("#rl-mode button").forEach(function (b) {
      b.addEventListener("click", function () { setView(b.getAttribute("data-view")); });
    });
    root.querySelectorAll("#rl-speed button").forEach(function (b) {
      b.addEventListener("click", function () {
        state.speed = +b.getAttribute("data-speed");
        root.querySelectorAll("#rl-speed button").forEach(function (x) { x.setAttribute("aria-pressed", String(x === b)); });
      });
    });
    pauseBtn.addEventListener("click", function () { setPaused(!state.paused); });
    $("rl-reset").addEventListener("click", function () {
      state.logs = { naive: [], reliable: [] };
      state.brokerDown = state.slow = state.chaos = false;
      labelToggles();
      hintEl.hidden = true;
      fxList.forEach(function (x) { x.e.remove(); });
      fxList = [];
      cmd("reset", {});
      score.naive.last = {};
      score.reliable.last = {};
      renderLog();
      warmUp();
    });
    chaosBtn.addEventListener("click", function () {
      state.chaos = !state.chaos;
      labelToggles();
      cmd("chaos", { on: state.chaos });
      if (state.chaos) hint("r.x.chaos");
    });
    brokerBtn.addEventListener("click", function () {
      state.brokerDown = !state.brokerDown;
      labelToggles();
      cmd("broker", { on: !state.brokerDown });
      if (state.brokerDown) hint("r.x.broker");
    });
    slowBtn.addEventListener("click", function () {
      state.slow = !state.slow;
      labelToggles();
      cmd("slow", { on: state.slow });
      if (state.slow) hint("r.x.slow");
    });
    root.querySelectorAll("[data-fault]").forEach(function (b) {
      b.addEventListener("click", function () {
        var f = b.getAttribute("data-fault");
        cmd("inject", { fault: f });
        hint("r.x." + f);
        if (state.paused) setPaused(false);
      });
    });
    allBox.addEventListener("change", renderLog);

    Lab.onLang(function () {
      labelScore();
      labelToggles();
      setPaused(state.paused);
      if (hintEl.getAttribute("data-key")) hintEl.textContent = t(hintEl.getAttribute("data-key"));
      score.naive.last.rec = null;
      if (svg) build();
      renderLog();
    });

    if ("ResizeObserver" in window) {
      var lastW = 0;
      new ResizeObserver(function () {
        var w = stage.clientWidth;
        if (Math.abs(w - lastW) < 2) return;
        lastW = w;
        var want = w >= 640 ? "h" : "v";
        if (want !== state.layout) build();
      }).observe(stage);
    }
    if ("IntersectionObserver" in window) {
      // Pause only when the whole demo is off-screen: on phones the buttons
      // and the journal sit below the diagram and must keep it running.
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
        state.acc += (dt * state.speed) / (state.frame.tickMs || 100);
        var n = Math.floor(state.acc);
        if (n > 0) {
          state.acc -= n;
          apply(state.demo.step(Math.min(n, 40)));
        }
      }
      drawTokens(state.frame, state.paused ? 0 : state.acc);
      drawFx(now);
    }
    requestAnimationFrame(loop);
  }

  // Start with a few seconds already simulated so the diagram is alive.
  function warmUp() { apply(state.demo.step(40)); }

  // ── boot ──────────────────────────────────────────────────────────────
  buildScore();
  build();
  wire();
  labelToggles();
  setPaused(state.paused);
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

  Lab.create("reliability", { workers: state.workers, seed: 42, view: state.view })
    .then(function (demo) {
      state.demo = demo;
      warmUp();
      loader.hidden = true;
      requestAnimationFrame(loop);
    })
    .catch(function () { /* the loader already shows the error */ });
})();
