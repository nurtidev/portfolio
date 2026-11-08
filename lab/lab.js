// /lab/ page shell: theme, language, i18n and the shared Go/WebAssembly engine.
// No framework and no build step. Demos use window.Lab:
//
//   Lab.t(key, vars)          translated string ("{n} items" + {n: 3})
//   Lab.lang / Lab.onLang(fn) current language and change subscription
//   Lab.addStrings(dict)      merge a demo's {ru: {...}, en: {...}} strings
//   Lab.create(name, cfg)     → Promise<{step(n), cmd(name, arg), destroy()}>
//                             step/cmd return the parsed frame (or null on error)
//   Lab.onEngineProgress(fn)  fn({phase: "download"|"start"|"ready"|"error", loaded, total, message})
(function () {
  "use strict";

  var ENGINE_URL = "engine.wasm?v=3"; // bump together with the <link rel=preload> in index.html
  var strings = { ru: {}, en: {} };
  var langSubs = [];
  var progressSubs = [];
  var lastProgress = null;

  function merge(dict) {
    if (!dict) return;
    ["ru", "en"].forEach(function (l) {
      var src = dict[l] || {};
      for (var k in src) if (Object.prototype.hasOwnProperty.call(src, k)) strings[l][k] = src[k];
    });
  }
  merge(window.LAB_I18N);

  function store(k, v) { try { localStorage.setItem(k, v); } catch (e) {} }
  function read(k) { try { return localStorage.getItem(k); } catch (e) { return null; } }

  var Lab = {
    lang: read("lang") === "en" ? "en" : "ru",
    theme: document.documentElement.getAttribute("data-theme") === "light" ? "light" : "dark",
  };
  window.Lab = Lab;

  Lab.addStrings = function (dict) { merge(dict); applyI18n(document); };

  Lab.t = function (key, vars) {
    var s = strings[Lab.lang][key];
    if (s == null) s = strings.ru[key];
    if (s == null) return key;
    if (vars) s = s.replace(/\{(\w+)\}/g, function (m, k) { return vars[k] != null ? String(vars[k]) : m; });
    return s;
  };

  Lab.onLang = function (fn) { langSubs.push(fn); };

  function applyI18n(root) {
    var els = root.querySelectorAll("[data-i18n]");
    for (var i = 0; i < els.length; i++) {
      var k = els[i].getAttribute("data-i18n");
      var v = strings[Lab.lang][k];
      if (v != null && els[i].textContent !== v) els[i].textContent = v;
    }
    var attrs = root.querySelectorAll("[data-i18n-label]");
    for (var j = 0; j < attrs.length; j++) {
      attrs[j].setAttribute("aria-label", Lab.t(attrs[j].getAttribute("data-i18n-label")));
    }
  }
  Lab.applyI18n = applyI18n;

  function setLang(l) {
    Lab.lang = l;
    store("lang", l);
    document.documentElement.lang = l;
    document.title = Lab.t("meta.title");
    var cur = document.querySelector("[data-lang-cur]");
    var alt = document.querySelector("[data-lang-alt]");
    if (cur) cur.textContent = l === "ru" ? "RU" : "EN";
    if (alt) alt.textContent = l === "ru" ? "en" : "ru";
    applyI18n(document);
    langSubs.forEach(function (fn) { fn(l); });
  }

  function setTheme(th) {
    Lab.theme = th;
    store("theme", th);
    document.documentElement.setAttribute("data-theme", th);
    var n = document.querySelector("[data-theme-name]");
    if (n) n.textContent = th;
  }

  // ── engine ──────────────────────────────────────────────────────────────
  var enginePromise = null;
  var engineInfo = null;

  function renderEngineMeta() {
    var meta = document.getElementById("engine-meta");
    if (meta && engineInfo) meta.textContent = Lab.t("engine.built", engineInfo);
  }
  langSubs.push(renderEngineMeta);

  function progress(p) {
    lastProgress = p;
    progressSubs.forEach(function (fn) { fn(p); });
  }
  Lab.onEngineProgress = function (fn) {
    progressSubs.push(fn);
    if (lastProgress) fn(lastProgress);
  };

  function readWithProgress(res) {
    var total = +res.headers.get("content-length") || 0;
    // With gzip/br the header is the compressed size while the stream yields
    // decompressed bytes: report bytes only, no percentage.
    if (res.headers.get("content-encoding")) total = 0;
    if (!res.body || !res.body.getReader) return res.arrayBuffer();
    var reader = res.body.getReader();
    var chunks = [];
    var loaded = 0;
    function pump() {
      return reader.read().then(function (r) {
        if (r.done) {
          var out = new Uint8Array(loaded);
          var off = 0;
          chunks.forEach(function (c) { out.set(c, off); off += c.length; });
          return out.buffer;
        }
        chunks.push(r.value);
        loaded += r.value.length;
        progress({ phase: "download", loaded: loaded, total: total });
        return pump();
      });
    }
    return pump();
  }

  Lab.engine = function () {
    if (enginePromise) return enginePromise;
    enginePromise = new Promise(function (resolve, reject) {
      if (typeof WebAssembly !== "object" || typeof window.Go !== "function") {
        reject(new Error(Lab.t("engine.nowasm")));
        return;
      }
      progress({ phase: "download", loaded: 0, total: 0 });
      var size = 0;
      fetch(ENGINE_URL)
        .then(function (res) {
          if (!res.ok) throw new Error("HTTP " + res.status);
          return readWithProgress(res);
        })
        .then(function (buf) {
          size = buf.byteLength;
          progress({ phase: "start", loaded: size, total: size });
          var go = new window.Go();
          return WebAssembly.instantiate(buf, go.importObject).then(function (r) {
            return new Promise(function (ok) {
              window.onLabEngineReady = function (api) { ok(api); };
              go.run(r.instance); // resolves only when the Go program exits; it does not
            });
          });
        })
        .then(function (api) {
          engineInfo = { go: String(api.goVersion || "").replace(/^go/, ""), kb: Math.round(size / 1024) };
          renderEngineMeta();
          progress({ phase: "ready", loaded: size, total: size });
          resolve(api);
        })
        .catch(function (err) {
          console.error("lab engine:", err);
          progress({ phase: "error", message: Lab.t("engine.failed") });
          reject(err);
        });
    });
    return enginePromise;
  };

  function parse(s) {
    var v;
    try { v = JSON.parse(s); } catch (e) { console.error("lab engine: bad JSON", e); return null; }
    if (v && v.error) { console.warn("lab engine:", v.error); return null; }
    return v;
  }

  Lab.create = function (name, cfg) {
    return Lab.engine().then(function (api) {
      var r = parse(api.create(name, JSON.stringify(cfg || {})));
      if (!r) throw new Error("cannot create demo " + name);
      var id = r.id;
      return {
        step: function (n) { return parse(api.step(id, n | 0)); },
        cmd: function (name, arg) { return parse(api.command(id, name, JSON.stringify(arg || {}))); },
        destroy: function () { api.destroy(id); },
      };
    });
  };

  // ── wire up ─────────────────────────────────────────────────────────────
  function init() {
    var lb = document.getElementById("lang-btn");
    var tb = document.getElementById("theme-btn");
    if (lb) lb.addEventListener("click", function () { setLang(Lab.lang === "ru" ? "en" : "ru"); });
    if (tb) tb.addEventListener("click", function () { setTheme(Lab.theme === "dark" ? "light" : "dark"); });
    setTheme(Lab.theme);
    setLang(Lab.lang);
    // Start downloading right away; demos attach when they are ready.
    Lab.engine().catch(function () {});
  }

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", init);
  else init();
})();
