// Demo 02 — early bursts in a stream. Drives the Go engine ("spikes") and
// renders: lead banner, scoreboard, topic chips, the live SVG chart with the
// CUSUM strip, controls, the alert feed and the backtest panel.
// The engine owns all logic and ground truth; this file only draws frames.
(function () {
  "use strict";

  var Lab = window.Lab;
  Lab.addStrings(window.LAB_I18N_SPIKES);
  var t = Lab.t;

  var root = document.getElementById("spikes");
  if (!root) return;
  var $ = function (id) { return document.getElementById(id); };
  var SVGNS = "http://www.w3.org/2000/svg";
  var TOPICS = ["prices", "service", "app", "delivery", "fraud"];
  var DAY = 1440;

  var stage = $("sp-stage"), loader = $("sp-loader"), loaderText = $("sp-loader-text"), loaderBar = $("sp-loader-bar");
  var scoreEl = $("sp-score"), leadEl = $("sp-lead"), topicsEl = $("sp-topics"), feedEl = $("sp-feed"), hintEl = $("sp-hint");
  var clockEl = $("sp-clock"), pauseBtn = $("sp-pause"), sysBox = $("sp-sys"), marksEl = $("sp-marks"), fairEl = $("sp-fair-v");

  var reduceMotion = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  var state = {
    demo: null,
    frame: null,
    mode: "live",
    topic: 2,
    profile: "bank",
    budget: 1,
    paused: reduceMotion,
    speed: 1,
    acc: 0,
    visible: true,
    busy: false, // a refit is running
    pts: {},
    feed: { live: [], backtest: [] },
    labels: {}, // "mode:id" -> "ok" | "no"
    dirty: true,
    lastAnnounce: 0,
  };
  var TICKS_PER_SEC = 10; // 1x = 10 model minutes per second

  // ── formatting ────────────────────────────────────────────────────────
  function pad(n) { return n < 10 ? "0" + n : "" + n; }
  function hhmm(m) { m = ((m % DAY) + DAY) % DAY; return pad(Math.floor(m / 60)) + ":" + pad(m % 60); }
  function dow(m) { return Math.floor(m / DAY) % 7; }
  function clock(m) { return t("sp.dow")[dow(m)] + " " + hhmm(m); }
  function topicName(i) { return t("sp.topic." + TOPICS[i]); }
  function plural(n, k1, k2, k5) {
    if (Lab.lang !== "ru") return n === 1 ? k1 : k5;
    var a = Math.abs(n) % 100, b = a % 10;
    if (a > 10 && a < 20) return k5;
    if (b === 1) return k1;
    if (b >= 2 && b <= 4) return k2;
    return k5;
  }
  function num(x, d) {
    var s = x.toFixed(d == null ? 1 : d);
    return Lab.lang === "ru" ? s.replace(".", ",") : s;
  }

  // ── scoreboard ────────────────────────────────────────────────────────
  var score = {};
  function buildScore() {
    scoreEl.innerHTML = "";
    ["naive", "early"].forEach(function (side) {
      var b = document.createElement("div");
      b.className = "lab-score-col sp-score-col";
      b.setAttribute("data-side", side);
      b.setAttribute("aria-pressed", "true");
      b.innerHTML =
        '<span class="lab-score-head"><span class="dot"></span><span data-k="name"></span></span>' +
        '<span class="sp-score-d" data-k="desc"></span>' +
        '<span class="lab-big">' +
        '<span data-k="delayW"><span class="v" data-k="delay">—</span><span class="l" data-k="delayL"></span></span>' +
        '<span data-k="faW"><span class="v" data-k="fa">0</span><span class="l" data-k="faL"></span></span>' +
        "</span>" +
        '<span class="lab-small">' +
        '<span><span class="v" data-k="caught">0 / 0</span><span class="l" data-k="caughtL"></span></span>' +
        '<span><span class="v" data-k="avg">—</span><span class="l" data-k="avgL"></span></span>' +
        '<span><span class="v" data-k="faday">—</span><span class="l" data-k="fadayL"></span></span>' +
        '<span><span class="v" data-k="dups">0</span><span class="l" data-k="dupsL"></span></span>' +
        "</span>";
      scoreEl.appendChild(b);
      var q = function (k) { return b.querySelector('[data-k="' + k + '"]'); };
      score[side] = { b: b, q: q, last: {} };
    });
    labelScore();
  }

  function labelScore() {
    ["naive", "early"].forEach(function (side) {
      var s = score[side];
      s.q("name").textContent = t("sp.det." + side);
      s.q("desc").textContent = t("sp.det." + side + ".d");
      s.q("delayL").textContent = t("sp.m.delay");
      s.q("faL").textContent = t("sp.m.fa");
      s.q("caughtL").textContent = t("sp.m.caught");
      s.q("avgL").textContent = t("sp.m.avg");
      s.q("fadayL").textContent = t("sp.m.faday");
      s.q("dupsL").textContent = t("sp.m.dups." + side);
      s.q("delayW").title = t("sp.m.delay.h");
      s.q("faW").title = t("sp.m.fa.h");
      s.last = {};
    });
  }

  function setTxt(s, k, v, cls) {
    if (s.last[k] === v && s.last[k + "c"] === cls) return;
    var e = s.q(k);
    var bumped = s.last[k] != null && s.last[k] !== v && !reduceMotion && k === "fa";
    s.last[k] = v;
    s.last[k + "c"] = cls;
    e.textContent = v;
    if (cls != null) e.className = "v" + (cls ? " " + cls : "");
    if (bumped) { e.classList.remove("bump"); void e.offsetWidth; e.classList.add("bump"); }
  }

  function drawScore(f) {
    ["naive", "early"].forEach(function (side) {
      var m = f.m[side], s = score[side];
      var d = m.last === -1 ? t("sp.m.na") : m.last === -2 ? t("sp.m.missed") : m.last + " " + t("sp.m.min");
      setTxt(s, "delay", d, m.last === -2 ? "is-bad" : m.last >= 0 && side === "early" ? "is-good" : "");
      setTxt(s, "fa", String(m.fa), "");
      setTxt(s, "caught", m.caught + " / " + (m.caught + m.missed));
      setTxt(s, "avg", m.caught ? num(m.avg, 0) + " " + t("sp.m.min") : t("sp.m.na"));
      setTxt(s, "faday", f.days >= 0.5 ? num(m.fa / f.days, 1) : t("sp.m.na"));
      setTxt(s, "dups", String(m.dups));
    });
  }

  // ── lead banner ───────────────────────────────────────────────────────
  function drawLead(f) {
    var L = f.lead, big = "", tone = "", text = "";
    var act = f.act && f.act.length ? f.act[f.act.length - 1] : null;
    var resWord = plural(L.n, t("sp.lead.res1"), t("sp.lead.res2"), t("sp.lead.res5"));
    if (act) {
      var fired = function (d) { return d >= 0 ? t("sp.lead.fired", { m: d }) : t("sp.lead.silent"); };
      text = t("sp.lead.active", { topic: topicName(act.tp), m: Math.max(0, f.t - act.on), e: fired(act.e), n: fired(act.n) });
      if (act.e >= 0 && act.n < 0) { big = "+" + Math.max(0, f.t - act.on - act.e) + " " + t("sp.m.min") + "…"; tone = "good"; }
      else if (act.e >= 0 && act.n >= 0) { big = (act.n - act.e > 0 ? "+" : "") + (act.n - act.e); tone = act.n > act.e ? "good" : ""; }
      else big = "…";
    } else if (L.hasLast) {
      big = (L.last > 0 ? "+" : "") + L.last;
      tone = L.last > 0 ? "good" : L.last < 0 ? "bad" : "";
      text = L.last > 0 ? t("sp.lead.last", { d: L.last }) : L.last < 0 ? t("sp.lead.last.neg", { d: -L.last }) : t("sp.lead.last.tie");
    } else if (L.earlyOnly + L.naiveOnly > 0 && f.m.early.last !== -1) {
      var earlyCaught = f.m.early.last >= 0;
      big = earlyCaught ? "✓" : "✕";
      tone = earlyCaught ? "good" : "bad";
      text = earlyCaught ? t("sp.lead.earlyOnly") : t("sp.lead.naiveOnly");
    } else {
      text = t(state.mode === "backtest" ? "sp.lead.idle.bt" : "sp.lead.idle");
    }
    if (L.n > 1 && !act) text += " " + t(L.avg >= 0 ? "sp.lead.avg" : "sp.lead.avg.neg", { n: L.n, res: resWord, avg: num(Math.abs(L.avg), 0), ahead: L.ahead });
    var key = big + "|" + tone + "|" + text + "|" + Lab.lang;
    if (leadEl._k === key) return;
    leadEl._k = key;
    leadEl.setAttribute("data-tone", tone);
    leadEl.querySelector(".v").textContent = !big ? "—" : /\d$/.test(big) ? big + " " + t("sp.m.min") : big;
    leadEl.querySelector(".m").textContent = text;
  }

  // ── topic chips ───────────────────────────────────────────────────────
  var chips = [];
  function buildTopics() {
    topicsEl.innerHTML = "";
    chips = [];
    TOPICS.forEach(function (id, i) {
      var b = document.createElement("button");
      b.type = "button";
      b.className = "sp-chip";
      b.setAttribute("aria-pressed", String(i === state.topic));
      b.innerHTML = '<span class="n"></span><span class="s"><span class="pct"></span><i class="dn" aria-hidden="true"></i><i class="de" aria-hidden="true"></i><span class="res"></span></span>';
      b.addEventListener("click", function () { setTopic(i); });
      topicsEl.appendChild(b);
      chips.push({ b: b, n: b.querySelector(".n"), pct: b.querySelector(".pct"), res: b.querySelector(".res"), last: "" });
    });
    labelTopics();
  }
  function labelTopics() {
    chips.forEach(function (c, i) { c.n.textContent = topicName(i); c.last = ""; });
  }
  function drawTopics(f) {
    f.tp.forEach(function (v, i) {
      var c = chips[i];
      var key = v.pct + "|" + v.na + "|" + v.ea + "|" + v.res + "|" + Lab.lang;
      if (c.last === key) return;
      c.last = key;
      c.pct.textContent = (v.pct > 0 ? "+" : v.pct < 0 ? "−" : "±") + Math.abs(v.pct) + "%";
      c.pct.title = t("sp.topic.vs");
      c.b.classList.toggle("is-na", v.na);
      c.b.classList.toggle("is-ea", v.ea);
      c.b.classList.toggle("is-res", v.res);
      c.res.textContent = v.res ? t("sp.topic.res") : "";
    });
  }

  // ── chart ─────────────────────────────────────────────────────────────
  var svg = null, G = null, dims = null;

  function el(name, attrs, parent, text) {
    var e = document.createElementNS(SVGNS, name);
    for (var k in attrs) e.setAttribute(k, attrs[k]);
    if (text != null) e.textContent = text;
    if (parent) parent.appendChild(e);
    return e;
  }

  function buildChart() {
    var W = Math.max(280, Math.round(stage.clientWidth || 600));
    var wide = W >= 640;
    var H = wide ? 300 : 236, S = wide ? 44 : 38;
    // main plot: [top, top+mainH-22], x labels under it, then the CUSUM strip
    // with its own caption row
    var stripTop = 26 + H + 22;
    dims = {
      W: W, wide: wide,
      l: wide ? 48 : 34, r: wide ? 14 : 8,
      top: 26, mainH: H, stripTop: stripTop, stripH: S, bottom: stripTop + S + 6,
    };
    if (svg) svg.remove();
    svg = el("svg", { class: "sp-svg", viewBox: "0 0 " + W + " " + dims.bottom, width: W, height: dims.bottom, role: "img", "aria-labelledby": "sp-svg-title sp-svg-desc" });
    el("title", { id: "sp-svg-title" }, svg, t("sp.chart.label"));
    el("desc", { id: "sp-svg-desc" }, svg, t("sp.chart.desc"));
    var defs = el("defs", {}, svg);
    var pat = el("pattern", { id: "sp-hatch", width: 7, height: 7, patternUnits: "userSpaceOnUse", patternTransform: "rotate(45)" }, defs);
    el("line", { x1: 0, y1: 0, x2: 0, y2: 7, class: "hatch" }, pat);
    G = {};
    ["spans", "grid", "future", "band", "f", "r", "v", "thr", "strip", "marks", "now", "labels"].forEach(function (k) { G[k] = el("g", { class: "g-" + k }, svg); });
    G.bandPath = el("path", { class: "band" }, G.band);
    G.bandMid = el("path", { class: "mid" }, G.band);
    G.fPath = el("path", { class: "line f" }, G.f);
    G.rPath = el("path", { class: "line r" }, G.r);
    G.vPath = el("path", { class: "line v" }, G.v);
    G.thrLine = el("line", { class: "thr" }, G.thr);
    G.thrText = el("text", { class: "lbl thr-t", "text-anchor": "end" }, G.thr);
    G.stripBg = el("rect", { class: "strip-bg", x: dims.l, y: dims.stripTop, width: W - dims.l - dims.r, height: dims.stripH }, G.strip);
    G.stripArea = el("path", { class: "strip-a" }, G.strip);
    G.stripThr = el("line", { class: "strip-thr", x1: dims.l, x2: W - dims.r }, G.strip);
    G.stripText = el("text", { class: "lbl", x: dims.l + 4, y: dims.stripTop - 6 }, G.strip, t("sp.chart.cusum"));
    G.stripThrText = el("text", { class: "lbl", x: W - dims.r - 2, "text-anchor": "end" }, G.strip, t("sp.chart.cusum.thr"));
    G.cache = {};
    stage.insertBefore(svg, loader);
    state.dirty = true;
  }

  function niceMax(v) {
    if (v <= 10) return 10;
    var p = Math.pow(10, Math.floor(Math.log10(v))), m = v / p;
    var n = m <= 1.2 ? 1.2 : m <= 1.5 ? 1.5 : m <= 2 ? 2 : m <= 2.5 ? 2.5 : m <= 3 ? 3 : m <= 4 ? 4 : m <= 5 ? 5 : m <= 6 ? 6 : m <= 8 ? 8 : 10;
    return n * p;
  }

  function setOnce(key, node, html) {
    if (G.cache[key] === html) return;
    G.cache[key] = html;
    node.innerHTML = html;
  }
  function esc(s) { return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;"); }

  function drawChart() {
    var f = state.frame;
    if (!f || !svg) return;
    var D = dims, lo = f.win[0], hi = f.win[1], now = f.t;
    var x0 = D.l, x1 = D.W - D.r, yTop = D.top, yBot = D.top + D.mainH - 22;
    var X = function (m) { return x0 + ((m - lo) / Math.max(1, hi - lo)) * (x1 - x0); };
    var pts = [];
    for (var m = lo; m <= hi; m++) if (state.pts[m]) pts.push(state.pts[m]);
    var thr = f.thr.naive;
    var ymax = thr;
    pts.forEach(function (p) {
      if (p[1] > ymax) ymax = p[1];
      if (p[2] > ymax) ymax = p[2];
      if (p[5] > ymax) ymax = p[5];
      if (p[3] >= 0 && p[3] + p[4] > ymax) ymax = p[3] + p[4];
    });
    ymax = niceMax(ymax * 1.06);
    var Y = function (v) { return yBot - (v / ymax) * (yBot - yTop); };
    var f1 = function (v) { return v.toFixed(1); };

    // grid + y labels
    var g = "";
    for (var k = 0; k <= 4; k++) {
      var gv = (ymax * k) / 4, gy = Y(gv);
      g += '<line class="grid" x1="' + x0 + '" x2="' + x1 + '" y1="' + f1(gy) + '" y2="' + f1(gy) + '"/>';
      g += '<text class="ax" x="' + (x0 - 6) + '" y="' + f1(gy + 3.5) + '" text-anchor="end">' + Math.round(gv) + "</text>";
    }
    // x labels: every hour (wide) / two hours (narrow); midnight shows the day
    var step = D.wide ? 60 : 120, first = Math.ceil(lo / step) * step;
    for (var xm = first; xm <= hi; xm += step) {
      var xx = X(xm), lab = xm % DAY === 0 ? t("sp.dow")[dow(xm)] + " 00:00" : hhmm(xm);
      g += '<line class="tick" x1="' + f1(xx) + '" x2="' + f1(xx) + '" y1="' + yBot + '" y2="' + (yBot + 4) + '"/>';
      g += '<text class="ax" x="' + f1(xx) + '" y="' + (yBot + 16) + '" text-anchor="middle">' + lab + "</text>";
    }
    setOnce("grid", G.grid, g + '<line class="axis" x1="' + x0 + '" x2="' + x1 + '" y1="' + yBot + '" y2="' + yBot + '"/>');

    // ground-truth spans
    var sp = "";
    (f.spans || []).forEach(function (s) {
      if (s.k === "res") {
        var a = X(Math.max(lo, s.s)), b = X(Math.min(hi, Math.max(s.e, s.s + 1)));
        sp += '<rect class="res" x="' + f1(a) + '" y="' + yTop + '" width="' + f1(Math.max(1, b - a)) + '" height="' + (yBot - yTop) + '"/>';
        sp += '<text class="lbl res-t" x="' + f1(a + 4) + '" y="' + (yTop + 26) + '">' + esc(t("sp.chart.res")) + "</text>";
      } else {
        var px = X(s.s);
        sp += '<line class="ev ' + s.k + '" x1="' + f1(px) + '" x2="' + f1(px) + '" y1="' + (yBot - 14) + '" y2="' + yBot + '"/>';
        sp += '<text class="lbl ev-t" x="' + f1(px + 3) + '" y="' + (yBot - 5) + '">' + esc(t("sp.chart." + s.k)) + "</text>";
      }
    });
    setOnce("spans", G.spans, sp);

    // future (backtest)
    var fut = "";
    if (f.mode === "backtest" && hi > now) {
      var nx = X(now);
      fut = '<rect class="future" x="' + f1(nx) + '" y="' + yTop + '" width="' + f1(x1 - nx) + '" height="' + (yBot - yTop) + '"/>';
      if (x1 - nx > 90) fut += '<text class="lbl fut-t" x="' + f1((nx + x1) / 2) + '" y="' + (yTop + 12) + '" text-anchor="middle">' + esc(D.wide ? t("sp.chart.future") : "→") + "</text>";
    }
    setOnce("future", G.future, fut);

    // band, lines
    var band = "", bandBack = "", mid = "", dv = "", dr = "", df = "", ds = "";
    var stripY = function (s) { return D.stripTop + D.stripH - (Math.min(1.5, s) / 1.5) * D.stripH; };
    pts.forEach(function (p) {
      var px = f1(X(p[0]));
      if (p[3] >= 0) {
        band += (band ? " L" : "M") + px + "," + f1(Y(p[3] + p[4]));
        bandBack = " L" + px + "," + f1(Y(Math.max(0, p[3] - p[4]))) + bandBack;
        mid += (mid ? " L" : "M") + px + "," + f1(Y(p[3]));
      }
      if (p[1] >= 0) dv += (dv ? " L" : "M") + px + "," + f1(Y(p[1]));
      if (p[2] >= 0) dr += (dr ? " L" : "M") + px + "," + f1(Y(p[2]));
      if (p[5] >= 0) df += (df ? " L" : "M") + px + "," + f1(Y(p[5]));
      if (p[6] >= 0) ds += (ds ? " L" : "M") + px + "," + f1(stripY(p[6]));
    });
    G.bandPath.setAttribute("d", band ? band + bandBack.replace(/^ L/, " L") + " Z" : "");
    G.bandMid.setAttribute("d", mid);
    G.vPath.setAttribute("d", dv);
    G.rPath.setAttribute("d", dr);
    G.fPath.setAttribute("d", df);
    var lastS = null;
    for (var i = pts.length - 1; i >= 0; i--) if (pts[i][6] >= 0) { lastS = pts[i]; break; }
    var firstS = null;
    for (var j = 0; j < pts.length; j++) if (pts[j][6] >= 0) { firstS = pts[j]; break; }
    G.stripArea.setAttribute("d", ds && firstS ? ds + " L" + f1(X(lastS[0])) + "," + (D.stripTop + D.stripH) + " L" + f1(X(firstS[0])) + "," + (D.stripTop + D.stripH) + " Z" : "");
    var sty = f1(stripY(1));
    G.stripThr.setAttribute("y1", sty);
    G.stripThr.setAttribute("y2", sty);
    G.stripThrText.setAttribute("y", f1(stripY(1) - 3));

    // naive threshold
    var ty = f1(Y(thr));
    G.thrLine.setAttribute("x1", x0);
    G.thrLine.setAttribute("x2", x1);
    G.thrLine.setAttribute("y1", ty);
    G.thrLine.setAttribute("y2", ty);
    G.thrText.setAttribute("x", x1 - 2);
    G.thrText.setAttribute("y", f1(Y(thr) - 4));
    G.thrText.textContent = t("sp.chart.thr", { h: thr });

    // alarm marks: a line and a triangle; the label only on the latest per detector
    var mk = "", latest = {};
    (f.marks || []).forEach(function (a) { latest[a.d] = a; });
    (f.marks || []).forEach(function (a) {
      var ax = X(a.t), cls = a.d === "early" ? "early" : "naive";
      var ty2 = cls === "early" ? yTop - 2 : yTop - 2;
      mk += '<line class="mk ' + cls + '" x1="' + f1(ax) + '" x2="' + f1(ax) + '" y1="' + yTop + '" y2="' + yBot + '"/>';
      mk += '<path class="tri ' + cls + '" d="M' + f1(ax - 5) + "," + (ty2 - 8) + " L" + f1(ax + 5) + "," + (ty2 - 8) + " L" + f1(ax) + "," + ty2 + ' Z"/>';
      if (latest[a.d] === a) {
        // early labels go left of their line, threshold labels right: when
        // both fire close together they don't collide (the early one is
        // usually first); near the edges they flip
        var anchor = cls === "early" ? "end" : "start";
        if (anchor === "end" && ax < x0 + 90) anchor = "start";
        if (anchor === "start" && ax > x1 - 90) anchor = "end";
        // early labels sit in the margin above the plot, threshold labels one
        // row lower inside it: they never collide, even on a phone
        var off = anchor === "end" ? -8 : 8, ly = cls === "early" ? ty2 - 1 : yTop + 11;
        mk += '<text class="lbl mk-t ' + cls + '" x="' + f1(ax + off) + '" y="' + ly + '" text-anchor="' + anchor + '">' + esc(t("sp.det." + cls + ".short") + " " + hhmm(a.t)) + "</text>";
      }
    });
    setOnce("marks", G.marks, mk);

    // the "now" line in a backtest
    var nw = "";
    if (f.mode === "backtest") {
      var nx2 = X(now);
      nw = '<line class="now" x1="' + f1(nx2) + '" x2="' + f1(nx2) + '" y1="' + (yTop - 12) + '" y2="' + (D.stripTop + D.stripH) + '"/>' +
        '<text class="lbl now-t" x="' + f1(nx2 - 4) + '" y="' + (yTop - 14) + '" text-anchor="end">' + esc(t("sp.chart.now") + " · " + clock(now)) + "</text>";
    }
    setOnce("now", G.now, nw);
    svg.classList.toggle("is-bt", f.mode === "backtest");
  }

  // ── feed ──────────────────────────────────────────────────────────────
  var FEED_MAX = 80;

  function srcText(n) {
    return t(plural(n, "sp.ev.src1", "sp.ev.src2", "sp.ev.src5"), { n: n });
  }
  function msgs(n) { return t(plural(n, "sp.ev.msg1", "sp.ev.msg2", "sp.ev.msg5")); }

  function evText(e) {
    var topic = topicName(e.tp);
    switch (e.k) {
      case "alert":
        if (e.d === "naive") return t("sp.ev.alert.naive", { n: e.n || 0, msgs: msgs(e.n || 0), h: e.h || 0 });
        var slot = e.slot || 0;
        if ((e.pct || 0) <= 0) return t("sp.ev.alert.early.flat", { n: e.n || 0, src: srcText(e.src || 0) });
        return t("sp.ev.alert.early", {
          pct: "+" + e.pct + "%",
          dowG: t("sp.dowG")[Math.floor(slot / DAY) % 7],
          hh: hhmm(slot),
          src: srcText(e.src || 0),
          accTxt: (e.acc || 0) >= 2 ? t("sp.ev.acc", { acc: e.acc }) : t("sp.ev.acc.none"),
        });
      case "res_end":
        var pick = function (d, bit) {
          if (d >= 0) return t("sp.ev.res_end.after", { m: d });
          return (e.b || 0) & bit ? t("sp.ev.res_end.busy") : t("sp.ev.res_end.miss");
        };
        return t("sp.ev.res_end", { topic: topic, e: pick(e.e, 2), n: pick(e.nn, 1) });
      case "dup":
        return t("sp.ev.dup", { n: e.n || 0, msgs: msgs(e.n || 0), topic: topic });
      default:
        return t("sp.ev." + e.k, { topic: topic, n: e.n || 0 });
    }
  }

  function level(e) {
    if (e.k === "alert") return e.tr ? "good" : "bad";
    if (e.k === "res_start" || e.k === "planned" || e.k === "dup") return "warn";
    return "info";
  }

  function shown(e) { return e.k === "alert" || e.k === "res_end" || sysBox.checked; }

  function feedItem(e, fresh) {
    var li = document.createElement("li");
    li.setAttribute("data-l", level(e));
    li.className = "sp-item" + (e.k === "alert" ? " is-alert" : "") + (fresh && !reduceMotion ? " new" : "");
    var head = '<span class="t"></span><span class="d" aria-hidden="true"></span><span class="m">';
    if (e.k === "alert") head += '<span class="sp-badge" data-d="' + e.d + '"></span> <span class="sp-tp"></span><br>';
    head += '<span class="txt"></span>';
    if (e.k === "alert") head += '<span class="sp-truth"></span><span class="sp-act"><button type="button" class="sp-ok"></button><button type="button" class="sp-no"></button></span>';
    head += "</span>";
    li.innerHTML = head;
    li.querySelector(".t").textContent = hhmm(e.t);
    li.querySelector(".t").title = clock(e.t);
    li.querySelector(".txt").textContent = evText(e);
    if (e.k === "alert") {
      li.querySelector(".sp-badge").textContent = t("sp.det." + e.d);
      li.querySelector(".sp-tp").textContent = "· " + topicName(e.tp);
      var tr = li.querySelector(".sp-truth");
      tr.textContent = t(e.tr ? "sp.truth.res" : "sp.truth." + (e.c || "noise"));
      tr.setAttribute("data-tr", e.tr ? "1" : "0");
      var key = state.mode + ":" + e.id;
      var ok = li.querySelector(".sp-ok"), no = li.querySelector(".sp-no");
      ok.textContent = t("sp.feed.ok");
      no.textContent = t("sp.feed.no");
      ok.setAttribute("aria-label", t("sp.feed.ok.l") + " " + hhmm(e.t));
      no.setAttribute("aria-label", t("sp.feed.no.l") + " " + hhmm(e.t));
      var paint = function () {
        var v = state.labels[key];
        ok.setAttribute("aria-pressed", String(v === "ok"));
        no.setAttribute("aria-pressed", String(v === "no"));
        li.setAttribute("data-mark", v || "");
      };
      var mark = function (v) {
        state.labels[key] = state.labels[key] === v ? undefined : v;
        paint();
        drawMarks();
      };
      ok.addEventListener("click", function () { mark("ok"); });
      no.addEventListener("click", function () { mark("no"); });
      paint();
    }
    return li;
  }

  function renderFeed() {
    feedEl.innerHTML = "";
    var list = state.feed[state.mode].filter(shown).slice(-FEED_MAX).reverse();
    if (!list.length) {
      var e = document.createElement("li");
      e.className = "empty";
      e.textContent = t("sp.feed.empty");
      feedEl.appendChild(e);
    } else list.forEach(function (ev) { feedEl.appendChild(feedItem(ev, false)); });
    drawMarks();
  }

  function pushEvents(f) {
    var evs = f.ev || [];
    if (!evs.length) return;
    var log = state.feed[f.mode];
    evs.forEach(function (e) { log.push(e); });
    if (log.length > FEED_MAX * 3) state.feed[f.mode] = log.slice(-FEED_MAX * 2);
    if (f.mode !== state.mode) return;
    var fresh = evs.filter(shown);
    if (fresh.length) {
      var empty = feedEl.querySelector(".empty");
      if (empty) empty.remove();
      fresh.slice(-FEED_MAX).forEach(function (ev) { feedEl.insertBefore(feedItem(ev, true), feedEl.firstChild); });
      while (feedEl.children.length > FEED_MAX) feedEl.lastChild.remove();
    }
    announce(evs);
  }

  function drawMarks() {
    var ok = 0, no = 0, match = 0;
    state.feed[state.mode].forEach(function (e) {
      if (e.k !== "alert") return;
      var v = state.labels[state.mode + ":" + e.id];
      if (!v) return;
      if (v === "ok") ok++; else no++;
      if ((v === "ok") === !!e.tr) match++;
    });
    marksEl.textContent = ok + no ? t("sp.feed.marks", { ok: ok, no: no, m: match, k: ok + no }) : t("sp.feed.marks.none");
  }

  var srLive = document.createElement("div");
  srLive.className = "sr-only";
  srLive.setAttribute("aria-live", "polite");
  root.appendChild(srLive);
  function announce(evs) {
    var now = performance.now();
    if (now - state.lastAnnounce < 4000) return;
    for (var i = evs.length - 1; i >= 0; i--) {
      var e = evs[i];
      if (e.k === "alert" || e.k === "res_end") {
        srLive.textContent = (e.k === "alert" ? t("sp.det." + e.d) + ", " + topicName(e.tp) + ": " : "") + evText(e);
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

  function drawControls(f) {
    var live = f.mode === "live";
    root.classList.toggle("is-bt", !live);
    var active = (f.act || []).some(function (a) { return a.tp === state.topic; });
    var resBtn = $("sp-res");
    resBtn.disabled = !live || active || state.busy;
    resBtn.lastChild.textContent = t(active ? "sp.a.res.on" : "sp.a.res");
    $("sp-g-event").textContent = t("sp.g.event", { topic: topicName(state.topic) });
    if (fairEl) {
      var s = t("sp.fair.v", { days: f.cal.days, n: f.cal.naive, e: f.cal.early, a: f.cal.allowed });
      if (fairEl.textContent !== s) fairEl.textContent = s;
    }
    setText(clockEl, clock(f.t));
    if (!live && f.bt) drawBacktest(f);
  }
  function setText(e, s) { if (e && e.textContent !== s) e.textContent = s; }

  function drawBacktest(f) {
    var bt = f.bt, pct = Math.round(((f.t + 1 - bt.from) / (bt.to - bt.from)) * 100);
    setText($("sp-bt-progress"), t("sp.bt.progress", { clock: clock(f.t), pct: Math.max(0, Math.min(100, pct)) }));
    $("sp-bt-bar").style.width = Math.max(0, Math.min(100, pct)) + "%";
    var rows = "";
    bt.eps.forEach(function (ep) {
      var cell = function (d, bit) {
        if (d >= 0) return d + " " + t("sp.m.min");
        if (d === -1) return t("sp.bt.row.wait");
        return (ep.b & bit) ? t("sp.ev.res_end.busy") : t("sp.m.missed");
      };
      var res = "";
      if (ep.e >= 0 && ep.n >= 0) res = ep.n > ep.e ? t("sp.bt.row.lead", { d: ep.n - ep.e }) : ep.n < ep.e ? t("sp.bt.row.late", { d: ep.e - ep.n }) : "=";
      else if (ep.e >= 0 && ep.n === -2) res = t("sp.bt.row.only");
      rows += '<tr><td class="w">' + esc(clock(ep.on)) + "</td><td>" + esc(topicName(ep.tp)) + '</td><td class="e">' + esc(cell(ep.e, 2)) + '</td><td class="n">' + esc(cell(ep.n, 1)) + '</td><td class="r">' + esc(res) + "</td></tr>";
    });
    var tb = $("sp-bt-rows");
    var html = rows || '<tr><td colspan="5" class="empty">' + esc(t("sp.bt.empty")) + "</td></tr>";
    if (tb._h !== html) { tb._h = html; tb.innerHTML = html; }
    var done = bt.done;
    $("sp-bt-end").disabled = done || state.busy;
    if (done && !state.paused) setPaused(true);
  }

  function apply(f) {
    if (!f) return;
    if (f.full) state.pts = {};
    for (var i = 0; i < f.pts.length; i++) state.pts[f.pts[i][0]] = f.pts[i];
    if (f.full || (f.t % 30 === 0)) {
      for (var k in state.pts) if (+k < f.win[0]) delete state.pts[k];
    }
    state.frame = f;
    pushEvents(f);
    drawScore(f);
    drawLead(f);
    drawTopics(f);
    drawControls(f);
    state.dirty = true;
  }

  function cmd(name, arg) {
    if (!state.demo) return;
    apply(state.demo.cmd(name, arg));
  }

  // Refits rebuild the world in the engine (≈ a few hundred ms): show the
  // overlay first so the click gets visible feedback.
  function heavy(name, arg, after) {
    if (!state.demo || state.busy) return;
    state.busy = true;
    loader.hidden = false;
    loader.classList.remove("is-error");
    loaderBar.hidden = false;
    loaderBar.classList.add("indet");
    loaderText.textContent = t("sp.calibrating") + "…";
    setTimeout(function () {
      cmd(name, arg);
      state.busy = false;
      loader.hidden = true;
      if (after) after();
      if (state.frame) drawControls(state.frame);
    }, 40);
  }

  function setTopic(i) {
    if (state.topic === i) return;
    state.topic = i;
    chips.forEach(function (c, k) { c.b.setAttribute("aria-pressed", String(k === i)); });
    cmd("topic", { i: i });
  }

  function setMode(m) {
    if (state.mode === m || state.busy) return;
    var first = m === "backtest" && !state.btOpened;
    state.mode = m;
    root.querySelectorAll("#sp-mode button").forEach(function (b) { b.setAttribute("aria-pressed", String(b.getAttribute("data-mode") === m)); });
    var d = $("sp-mode-desc");
    d.setAttribute("data-i18n", "sp.mode." + m + ".d");
    d.textContent = t("sp.mode." + m + ".d");
    hintEl.hidden = true;
    var done = function () {
      renderFeed();
      if (m === "backtest") {
        if (first) { state.btOpened = true; setPaused(true); }
        hint("sp.x.bt");
      }
    };
    if (first) heavy("mode", { m: m }, done);
    else { cmd("mode", { m: m }); done(); }
  }

  function setPaused(p) {
    state.paused = p;
    pauseBtn.setAttribute("aria-pressed", String(p));
    var label = p ? (state.mode === "backtest" && state.frame && state.frame.t < (state.frame.bt ? state.frame.bt.from + 1 : 0) ? "sp.a.bt.run" : "sp.c.resume") : "sp.c.run";
    pauseBtn.innerHTML = (p ? '<span aria-hidden="true">▶</span> ' : '<span aria-hidden="true">❚❚</span> ') + "<span></span>";
    pauseBtn.lastChild.textContent = t(label);
  }

  function resetFeeds(which) {
    (which || ["live", "backtest"]).forEach(function (m) { state.feed[m] = []; });
    for (var k in state.labels) if (!which || which.indexOf(k.split(":")[0]) >= 0) delete state.labels[k];
  }

  function wire() {
    root.querySelectorAll("#sp-mode button").forEach(function (b) {
      b.addEventListener("click", function () { setMode(b.getAttribute("data-mode")); });
    });
    root.querySelectorAll("#sp-profile button").forEach(function (b) {
      b.addEventListener("click", function () {
        var p = b.getAttribute("data-p");
        if (p === state.profile || state.busy) return;
        state.profile = p;
        root.querySelectorAll("#sp-profile button").forEach(function (x) { x.setAttribute("aria-pressed", String(x === b)); });
        resetFeeds();
        state.btOpened = false;
        heavy("profile", { p: p }, function () { renderFeed(); labelScore(); hint("sp.x.recal"); if (state.mode === "backtest") { state.btOpened = true; setPaused(true); } });
      });
    });
    root.querySelectorAll("#sp-budget button").forEach(function (b) {
      b.addEventListener("click", function () {
        var v = +b.getAttribute("data-b");
        if (v === state.budget || state.busy) return;
        state.budget = v;
        root.querySelectorAll("#sp-budget button").forEach(function (x) { x.setAttribute("aria-pressed", String(x === b)); });
        resetFeeds();
        state.btOpened = false;
        heavy("budget", { b: v }, function () { renderFeed(); labelScore(); hint("sp.x.recal"); if (state.mode === "backtest") { state.btOpened = true; setPaused(true); } });
      });
    });
    root.querySelectorAll("#sp-speed button").forEach(function (b) {
      b.addEventListener("click", function () {
        state.speed = +b.getAttribute("data-speed");
        root.querySelectorAll("#sp-speed button").forEach(function (x) { x.setAttribute("aria-pressed", String(x === b)); });
      });
    });
    pauseBtn.addEventListener("click", function () { setPaused(!state.paused); });
    $("sp-reset").addEventListener("click", function () {
      resetFeeds([state.mode]);
      hintEl.hidden = true;
      score.naive.last = {};
      score.early.last = {};
      heavy("reset", {}, function () { renderFeed(); if (state.mode === "backtest") setPaused(true); });
    });
    $("sp-res").addEventListener("click", function () {
      cmd("res", {});
      hint("sp.x.res");
      if (state.paused) setPaused(false);
    });
    $("sp-planned").addEventListener("click", function () {
      cmd("planned", {});
      hint("sp.x.planned");
      if (state.paused) setPaused(false);
    });
    $("sp-redeliver").addEventListener("click", function () {
      cmd("redeliver", {});
      hint("sp.x.redeliver");
      if (state.paused) setPaused(false);
    });
    root.querySelectorAll("[data-skip]").forEach(function (b) {
      b.addEventListener("click", function () {
        var to = +b.getAttribute("data-skip");
        cmd("skip", { to: to });
        hint(to === 180 ? "sp.x.night" : to === 720 ? "sp.x.day" : "sp.x.morning");
      });
    });
    $("sp-bt-end").addEventListener("click", function () { heavy("end", {}, function () { setPaused(true); }); });
    $("sp-bt-restart").addEventListener("click", function () {
      resetFeeds(["backtest"]);
      heavy("reset", {}, function () { renderFeed(); setPaused(true); });
    });
    sysBox.addEventListener("change", renderFeed);

    Lab.onLang(function () {
      labelScore();
      labelTopics();
      setPaused(state.paused);
      if (hintEl.getAttribute("data-key") && !hintEl.hidden) hintEl.textContent = t(hintEl.getAttribute("data-key"));
      leadEl._k = "";
      buildChart();
      renderFeed();
      if (state.frame) { drawScore(state.frame); drawLead(state.frame); drawTopics(state.frame); drawControls(state.frame); }
    });

    if ("ResizeObserver" in window) {
      var lastW = 0, tmr = 0;
      new ResizeObserver(function () {
        var w = stage.clientWidth;
        if (Math.abs(w - lastW) < 2) return;
        lastW = w;
        clearTimeout(tmr);
        tmr = setTimeout(buildChart, 60);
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
    if (state.demo && state.frame && state.visible && !state.busy) {
      var bt = state.frame.bt;
      if (!state.paused && !(bt && bt.done)) {
        state.acc += (dt * state.speed * TICKS_PER_SEC) / 1000;
        var n = Math.floor(state.acc);
        if (n > 0) {
          state.acc -= n;
          apply(state.demo.step(Math.min(n, 120)));
        }
      }
      if (state.dirty) { state.dirty = false; drawChart(); }
    }
    requestAnimationFrame(loop);
  }

  // ── boot ──────────────────────────────────────────────────────────────
  buildScore();
  buildTopics();
  buildChart();
  wire();
  setPaused(state.paused);
  renderFeed();

  Lab.onEngineProgress(function (p) {
    if (state.demo) return;
    if (p.phase === "download") {
      var kb = Math.round(p.loaded / 1024);
      loaderText.textContent = t("engine.loading") + "… " + (kb ? kb + " KB" : "");
      if (p.total) {
        loaderBar.classList.remove("indet");
        loaderBar.firstChild.style.width = Math.round((p.loaded / p.total) * 100) + "%";
      }
    } else if (p.phase === "start" || p.phase === "ready") {
      loaderText.textContent = t("sp.calibrating") + "…";
      loaderBar.classList.add("indet");
    } else if (p.phase === "error") {
      loader.classList.add("is-error");
      loaderBar.hidden = true;
      loaderText.textContent = p.message;
    }
  });

  // The world is built (3 weeks of history + calibration) inside create;
  // let the "fitting" text paint before that synchronous call.
  Lab.engine()
    .then(function () { return new Promise(function (ok) { setTimeout(ok, 30); }); })
    .then(function () { return Lab.create("spikes", { seed: 7, profile: state.profile, budget: state.budget, topic: state.topic }); })
    .then(function (demo) {
      state.demo = demo;
      apply(demo.step(0));
      loader.hidden = true;
      requestAnimationFrame(loop);
    })
    .catch(function () { /* the loader already shows the error */ });
})();
