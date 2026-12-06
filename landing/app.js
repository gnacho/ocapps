/* ocapps landing behaviour: language switch, migration tabs, app tabs, hero rotation. */

(function () {
  "use strict";

  var DICT = window.OCAPPS_I18N || {};
  var SOURCES = ["fresh", "google", "apple", "microsoft", "dropbox", "nextcloud"];
  var APPS = ["agenda", "contacts", "news", "notes", "photos"];
  var LANG_KEY = "ocapps-lang";
  var reduceMotion = window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  var lang = "en";
  var source = "google";
  var app = "agenda";
  var appManual = false;
  var slide = 0;
  var appTimer = null;
  var slideTimer = null;

  function t(key) {
    return (DICT[lang] && DICT[lang][key]) || (DICT.en && DICT.en[key]) || key;
  }

  function store(value) {
    try { localStorage.setItem(LANG_KEY, value); } catch (e) { /* storage blocked */ }
  }

  function stored() {
    try { return localStorage.getItem(LANG_KEY); } catch (e) { return null; }
  }

  function translate() {
    document.documentElement.lang = lang;
    document.title = t("doc.title");

    document.querySelectorAll("[data-i18n]").forEach(function (el) {
      el.textContent = t(el.getAttribute("data-i18n"));
    });
    document.querySelectorAll("[data-i18n-html]").forEach(function (el) {
      el.innerHTML = t(el.getAttribute("data-i18n-html"));
    });
    document.querySelectorAll("[data-i18n-aria]").forEach(function (el) {
      el.setAttribute("aria-label", t(el.getAttribute("data-i18n-aria")));
    });
    document.querySelectorAll("[data-lang]").forEach(function (btn) {
      btn.setAttribute("aria-pressed", String(btn.getAttribute("data-lang") === lang));
    });

    renderSwitchTabs();
    renderSwitch();
    renderAppTabs();
    renderCaption();
  }

  /* ---------- migration tabs ---------- */

  function renderSwitchTabs() {
    var host = document.getElementById("switchTabs");
    if (!host) return;
    host.textContent = "";
    SOURCES.forEach(function (id) {
      var btn = document.createElement("button");
      btn.type = "button";
      btn.setAttribute("role", "tab");
      btn.setAttribute("aria-selected", String(id === source));
      btn.setAttribute("aria-controls", "switchRows");
      btn.textContent = t("switch.tab." + id);
      btn.addEventListener("click", function () {
        source = id;
        renderSwitchTabs();
        renderSwitch(true);
      });
      host.appendChild(btn);
    });
  }

  function renderSwitch(animate) {
    var data = (DICT[lang] && DICT[lang].sources && DICT[lang].sources[source]) || null;
    var rows = document.getElementById("switchRows");
    var drops = document.getElementById("switchDrops");
    if (!data || !rows || !drops) return;

    rows.textContent = "";
    data.rows.forEach(function (row, i) {
      var wrap = document.createElement("div");
      wrap.className = "row" + (source === "fresh" ? " row-new" : "");
      if (animate) {
        wrap.style.animationDelay = (i * 0.06) + "s";
      } else {
        wrap.style.animation = "none";
      }

      var from = document.createElement("div");
      from.className = "row-from";
      from.textContent = row[0];

      var arrow = document.createElementNS("http://www.w3.org/2000/svg", "svg");
      arrow.setAttribute("class", "row-arrow");
      arrow.setAttribute("width", "22");
      arrow.setAttribute("height", "22");
      arrow.setAttribute("viewBox", "0 0 24 24");
      arrow.setAttribute("fill", "none");
      arrow.setAttribute("stroke", "currentColor");
      arrow.setAttribute("stroke-width", "2");
      arrow.setAttribute("stroke-linecap", "round");
      arrow.setAttribute("aria-hidden", "true");
      var path = document.createElementNS("http://www.w3.org/2000/svg", "path");
      path.setAttribute("d", "M5 12h14M13 6l6 6-6 6");
      arrow.appendChild(path);

      var to = document.createElement("div");
      to.className = "row-to";
      var strong = document.createElement("strong");
      strong.style.color = row[3];
      strong.textContent = row[1];
      var note = document.createElement("span");
      note.textContent = row[2];
      to.appendChild(strong);
      to.appendChild(note);

      wrap.appendChild(from);
      wrap.appendChild(arrow);
      wrap.appendChild(to);
      rows.appendChild(wrap);
    });

    drops.textContent = "";
    var title = document.createElement("h3");
    title.textContent = data.dropTitle;
    drops.appendChild(title);
    data.drops.forEach(function (text, i) {
      var item = document.createElement("div");
      item.className = "drop";
      if (animate) item.style.animationDelay = (0.15 + i * 0.08) + "s";
      var check = document.createElementNS("http://www.w3.org/2000/svg", "svg");
      check.setAttribute("width", "20");
      check.setAttribute("height", "20");
      check.setAttribute("viewBox", "0 0 24 24");
      check.setAttribute("fill", "none");
      check.setAttribute("stroke", "#4ade80");
      check.setAttribute("stroke-width", "2.4");
      check.setAttribute("stroke-linecap", "round");
      check.setAttribute("aria-hidden", "true");
      var p = document.createElementNS("http://www.w3.org/2000/svg", "path");
      p.setAttribute("d", "M5 12l5 5L19 7");
      check.appendChild(p);
      item.appendChild(check);
      item.appendChild(document.createTextNode(text));
      drops.appendChild(item);
    });
  }

  /* ---------- app tabs ---------- */

  function renderAppTabs() {
    document.querySelectorAll("#appTabs [data-app]").forEach(function (btn) {
      var id = btn.getAttribute("data-app");
      btn.setAttribute("aria-selected", String(id === app));
      btn.setAttribute("tabindex", id === app ? "0" : "-1");
      btn.querySelector("[data-i18n]").textContent = t("apps.tab." + id);
    });
  }

  function showApp(id, manual) {
    app = id;
    if (manual) appManual = true;
    APPS.forEach(function (name) {
      var panel = document.getElementById("panel-" + name);
      if (panel) panel.classList.toggle("is-active", name === id);
    });
    renderAppTabs();
  }

  function nextApp() {
    if (appManual || document.hidden) return;
    var i = APPS.indexOf(app);
    showApp(APPS[(i + 1) % APPS.length], false);
  }

  /* ---------- hero slides ---------- */

  function renderCaption() {
    var captions = (DICT[lang] && DICT[lang].captions) || (DICT.en && DICT.en.captions) || [];
    var out = document.getElementById("heroSub");
    if (out && captions.length) out.textContent = captions[slide % captions.length];
  }

  function nextSlide() {
    var slides = document.querySelectorAll(".phone-slide");
    if (!slides.length || document.hidden) return;
    slide = (slide + 1) % slides.length;
    slides.forEach(function (img, i) {
      img.classList.toggle("is-active", i === slide);
    });
    renderCaption();
  }

  /* ---------- marquee ---------- */

  function buildMarquee() {
    var host = document.getElementById("marquee");
    if (!host) return;
    var items = ["WebDAV", "CalDAV", "CardDAV", "iCalendar", "vCard", "Markdown", "RSS", "Go", "SQLite", "Android", "AGPL-3.0", "No PHP", "No cron", "One binary"];
    var frag = document.createDocumentFragment();
    for (var pass = 0; pass < 2; pass++) {
      items.forEach(function (name) {
        var span = document.createElement("span");
        span.className = "mq";
        span.textContent = name;
        frag.appendChild(span);
      });
    }
    host.appendChild(frag);
  }

  /* ---------- wiring ---------- */

  function initLang() {
    var saved = stored();
    if (saved === "en" || saved === "es") {
      lang = saved;
    } else if ((navigator.language || "en").toLowerCase().indexOf("es") === 0) {
      lang = "es";
    }
    document.querySelectorAll("[data-lang]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var next = btn.getAttribute("data-lang");
        if (next === lang) return;
        lang = next;
        store(lang);
        translate();
      });
    });
  }

  function initTabs() {
    document.querySelectorAll("#appTabs [data-app]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        showApp(btn.getAttribute("data-app"), true);
      });
    });

    var list = document.getElementById("appTabs");
    if (list) {
      list.addEventListener("keydown", function (ev) {
        if (ev.key !== "ArrowRight" && ev.key !== "ArrowLeft") return;
        ev.preventDefault();
        var i = APPS.indexOf(app);
        var next = APPS[(i + (ev.key === "ArrowRight" ? 1 : APPS.length - 1)) % APPS.length];
        showApp(next, true);
        var target = list.querySelector('[data-app="' + next + '"]');
        if (target) target.focus();
      });
    }
  }

  function initVideo() {
    var video = document.getElementById("promo");
    var button = document.querySelector(".video-play");
    if (!video || !button) return;
    button.addEventListener("click", function () {
      var playing = video.play();
      if (playing && playing.catch) playing.catch(function () { /* autoplay blocked */ });
    });
    video.addEventListener("play", function () { button.hidden = true; });
    video.addEventListener("pause", function () { button.hidden = false; });
    video.addEventListener("ended", function () { button.hidden = false; });
  }

  function boot() {
    initLang();
    buildMarquee();
    translate();
    showApp("agenda", false);
    initTabs();
    initVideo();

    if (!reduceMotion) {
      appTimer = window.setInterval(nextApp, 6000);
      slideTimer = window.setInterval(nextSlide, 3200);
    }

    document.addEventListener("visibilitychange", function () {
      if (document.hidden) {
        if (appTimer) { clearInterval(appTimer); appTimer = null; }
        if (slideTimer) { clearInterval(slideTimer); slideTimer = null; }
      } else if (!reduceMotion) {
        if (!appTimer) appTimer = window.setInterval(nextApp, 6000);
        if (!slideTimer) slideTimer = window.setInterval(nextSlide, 3200);
      }
    });
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", boot);
  } else {
    boot();
  }
})();
