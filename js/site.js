/*
 * withnomi.app 前端交互脚本：
 * - 按访问者系统自动预选主下载按钮与高亮下载卡片；
 * - 从 GitHub Latest Release 刷新直链与版本号；
 * - 窄屏导航抽屉、吸顶页头滚动状态、截图 Lightbox；
 * - 首页交互式 Showcase Tabs 与下载页命令行一键复制。
 */
(function () {
  "use strict";
  var REPO = "Cookieboty/nomi-ai";
  var lang = /^zh/i.test(document.documentElement.lang) ? "zh" : "en";

  var PATTERNS = {
    "mac-arm": /^Nomi-\d+\.\d+\.\d+-arm64\.dmg$/,
    "mac-intel": /^Nomi-\d+\.\d+\.\d+\.dmg$/,
    win: /^Nomi-Setup-\d+\.\d+\.\d+\.exe$/,
    appimage: /^Nomi-\d+\.\d+\.\d+\.AppImage$/,
    deb: /^nomi_\d+\.\d+\.\d+_amd64\.deb$/,
  };

  var LABELS = {
    zh: { mac: "下载 macOS 版", win: "下载 Windows 版", linux: "下载 Linux 版" },
    en: { mac: "Download for macOS", win: "Download for Windows", linux: "Download for Linux" },
  };

  function detectOS() {
    var p = ((navigator.userAgentData && navigator.userAgentData.platform) || navigator.platform || "").toLowerCase();
    var ua = navigator.userAgent.toLowerCase();
    if (/win/.test(p) || /windows/.test(ua)) return "win";
    if (/mac/.test(p) || /mac os/.test(ua)) return /iphone|ipad/.test(ua) ? "" : "mac";
    if (/linux/.test(p) || /linux/.test(ua)) return /android/.test(ua) ? "" : "linux";
    return "";
  }

  var os = detectOS();
  var primaryAsset = { mac: "mac-arm", win: "win", linux: "appimage" }[os];

  function preselect() {
    document.querySelectorAll("[data-download-primary]").forEach(function (btn) {
      if (!primaryAsset) return;
      var src = document.querySelector('[data-asset="' + primaryAsset + '"]');
      if (!src) return;
      btn.href = src.href;
      var label = btn.querySelector("[data-download-label]");
      if (label) label.textContent = LABELS[lang][os];
    });
    document.querySelectorAll("[data-os]").forEach(function (card) {
      card.classList.toggle("is-current", card.getAttribute("data-os") === os);
    });
    var grid = document.querySelector("[data-os-grid]");
    var cur = os && grid && grid.querySelector('[data-os="' + os + '"]');
    if (cur) grid.insertBefore(cur, grid.firstChild);
  }

  function refreshLatest() {
    if (!window.fetch) return;
    fetch("https://api.github.com/repos/" + REPO + "/releases/latest", { headers: { Accept: "application/vnd.github+json" } })
      .then(function (r) {
        return r.ok ? r.json() : null;
      })
      .then(function (rel) {
        if (!rel || !rel.tag_name || !rel.assets) return;
        var version = rel.tag_name.replace(/^v/, "");
        document.querySelectorAll("[data-asset]").forEach(function (a) {
          var re = PATTERNS[a.getAttribute("data-asset")];
          if (!re) return;
          for (var i = 0; i < rel.assets.length; i++) {
            if (re.test(rel.assets[i].name)) {
              a.href = rel.assets[i].browser_download_url;
              break;
            }
          }
        });
        document.querySelectorAll("[data-version]").forEach(function (el) {
          el.textContent = version;
        });
        document.querySelectorAll("[data-release-link]").forEach(function (a) {
          a.href = rel.html_url;
        });
        preselect();
      })
      .catch(function () {});
  }

  /* 窄屏菜单 */
  var toggle = document.querySelector(".nav-toggle");
  var nav = document.getElementById("site-nav");
  if (toggle && nav) {
    toggle.addEventListener("click", function () {
      var open = nav.classList.toggle("is-open");
      toggle.setAttribute("aria-expanded", open ? "true" : "false");
    });
    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape" && nav.classList.contains("is-open")) {
        nav.classList.remove("is-open");
        toggle.setAttribute("aria-expanded", "false");
        toggle.focus();
      }
    });
  }

  /* 页头滚动 */
  var header = document.querySelector(".site-header");
  if (header) {
    var onScroll = function () {
      header.classList.toggle("is-scrolled", window.scrollY > 8);
    };
    window.addEventListener("scroll", onScroll, { passive: true });
    onScroll();
  }

  /* 截图点开看大图 */
  var box;
  document.querySelectorAll("a.zoom").forEach(function (a) {
    a.addEventListener("click", function (e) {
      e.preventDefault();
      if (!box) {
        box = document.createElement("div");
        box.className = "lightbox";
        box.setAttribute("role", "dialog");
        box.setAttribute("aria-modal", "true");
        box.tabIndex = -1;
        box.innerHTML = '<img alt="">';
        box.addEventListener("click", function () {
          box.classList.remove("is-open");
        });
        document.addEventListener("keydown", function (ev) {
          if (ev.key === "Escape") box.classList.remove("is-open");
        });
        document.body.appendChild(box);
      }
      var img = box.querySelector("img");
      img.src = a.href;
      img.alt = (a.querySelector("img") || {}).alt || "";
      box.classList.add("is-open");
      box.focus();
    });
  });

  /* Showcase Tabs */
  document.querySelectorAll("[data-showcase]").forEach(function (root) {
    var tabs = Array.prototype.slice.call(root.querySelectorAll('[role="tab"]'));
    var panels = Array.prototype.slice.call(root.querySelectorAll('[role="tabpanel"]'));
    function activate(tab) {
      var id = tab.getAttribute("aria-controls");
      tabs.forEach(function (t) {
        var on = t === tab;
        t.setAttribute("aria-selected", on ? "true" : "false");
        t.tabIndex = on ? 0 : -1;
      });
      panels.forEach(function (p) {
        p.hidden = p.id !== id;
      });
    }
    tabs.forEach(function (tab, idx) {
      tab.addEventListener("click", function () {
        activate(tab);
      });
      tab.addEventListener("keydown", function (e) {
        if (e.key !== "ArrowRight" && e.key !== "ArrowLeft") return;
        e.preventDefault();
        var next = tabs[(idx + (e.key === "ArrowRight" ? 1 : tabs.length - 1)) % tabs.length];
        activate(next);
        next.focus();
      });
    });
  });

  /* 一键复制命令 */
  document.querySelectorAll("[data-copy-cmd]").forEach(function (btn) {
    var originText = btn.textContent;
    btn.addEventListener("click", function () {
      var target = btn.parentElement && btn.parentElement.querySelector("code");
      var text = target ? target.textContent : "";
      if (!text || !navigator.clipboard) return;
      navigator.clipboard.writeText(text).then(function () {
        btn.textContent = btn.getAttribute("data-copied-label") || (lang === "en" ? "Copied" : "已复制");
        setTimeout(function () {
          btn.textContent = originText;
        }, 1600);
      }).catch(function () {});
    });
  });

  preselect();
  refreshLatest();
})();

/* Contact popover (desktop) / bottom sheet (mobile); home page scrolls to #contact. Links fall back to index.html#contact without JS. */
(function () {
  var triggers = document.querySelectorAll("[data-contact-open]");
  if (!triggers.length) return;

  var COPY = {
    zh: {
      "contactPop.title": "联系我们",
      "contactPop.close": "关闭",
      "contactPop.hint": "长按识别二维码",
      "contactPop.issues": "遇到问题或有新想法？去 GitHub Issues 反馈",
      "contact.yxf.alt": "作者微信 · 言萧凡 二维码",
      "contact.yxf.cap": "作者微信 · 言萧凡",
      "contact.author.alt": "作者微信 · Tomo 二维码",
      "contact.author.cap": "作者微信 · Tomo",
      "contact.group.alt": "Nomi.诺米 用户体验群二维码",
      "contact.group.cap": "Nomi.诺米 用户体验群",
      "contact.group.valid": "该二维码 7 天内有效（2026 年 12 月 8 日前）。"
    },
    en: {
      "contactPop.title": "Contact",
      "contactPop.close": "Close",
      "contactPop.hint": "Long-press to scan",
      "contactPop.issues": "Found a bug or have an idea? Open a GitHub Issue",
      "contact.yxf.alt": "Author WeChat QR code · 言萧凡",
      "contact.yxf.cap": "Author WeChat · 言萧凡",
      "contact.author.alt": "Author WeChat QR code · Tomo",
      "contact.author.cap": "Author WeChat · Tomo",
      "contact.group.alt": "Nomi.诺米 user group QR code",
      "contact.group.cap": "Nomi.诺米 user group",
      "contact.group.valid": "This QR is valid for 7 days (before 8 Dec 2026)."
    }
  };

  function lang() {
    return (document.documentElement.lang || "en").toLowerCase().indexOf("zh") === 0 ? "zh" : "en";
  }

  function tr(key, fallback) {
    try {
      if (window.NomiI18n && typeof window.NomiI18n.t === "function") {
        var via = window.NomiI18n.t(key);
        if (via && via !== key) return via;
      }
      var dict = window.NomiI18n && window.NomiI18n.dict;
      var L = lang();
      if (dict && dict[L] && dict[L][key]) return dict[L][key];
    } catch (e) {}
    var pack = COPY[lang()] || COPY.en;
    return pack[key] || fallback;
  }

  function closeMobileNav() {
    var nav = document.getElementById("site-nav") || document.querySelector(".nav");
    var toggle = document.querySelector(".nav-toggle");
    if (nav) nav.classList.remove("is-open");
    if (toggle) toggle.setAttribute("aria-expanded", "false");
  }

  var section = document.getElementById("contact");
  if (section) {
    triggers.forEach(function (a) {
      a.setAttribute("href", "#contact");
      a.addEventListener("click", function (e) {
        e.preventDefault();
        closeMobileNav();
        section.scrollIntoView({ behavior: "smooth", block: "start" });
        var tries = 0;
        var settle = function () {
          var top = section.getBoundingClientRect().top;
          var hh = parseInt(getComputedStyle(document.documentElement).getPropertyValue("--header-h"), 10) || 64;
          var atEnd = Math.abs(window.innerHeight + window.scrollY - document.documentElement.scrollHeight) < 4;
          if (Math.abs(top - hh - 12) > 24 && !atEnd && tries++ < 4) {
            section.scrollIntoView({ behavior: "smooth", block: "start" });
            setTimeout(settle, 700);
          }
        };
        setTimeout(settle, 900);
        if (history.replaceState) history.replaceState(null, "", "#contact");
      });
    });
    return;
  }

  var V = "20261201c";
  var GROUP_V = "20261201qr";
  var pop, backdrop, built = false, opener = null;

  function assetPrefix() {
    var script = document.querySelector('script[src*="js/site.js"]');
    var src = script && script.getAttribute("src");
    if (src) return src.replace(/js\/site\.js(?:\?.*)?$/, "");
    return "";
  }

  function card(name, altKey, capKey, validKey, width, height, version) {
    var prefix = assetPrefix();
    var v = version || V;
    var html = '<figure><picture><source type="image/webp" data-srcset="' + prefix + "assets/contact/" + name + ".webp?v=" + v + '" />' +
      '<img width="' + width + '" height="' + height + '" decoding="async" data-src="' + prefix + "assets/contact/" + name + ".png?v=" + v + '" alt="" data-i18n-alt="' + altKey + '" /></picture>' +
      '<figcaption><span data-i18n="' + capKey + '"></span>';
    if (validKey) html += '<span class="contact-valid" data-i18n="' + validKey + '"></span>';
    html += "</figcaption></figure>";
    return html;
  }

  function build() {
    backdrop = document.createElement("div");
    backdrop.className = "cpop-backdrop";
    backdrop.hidden = true;
    pop = document.createElement("div");
    pop.className = "cpop";
    pop.id = "contact-pop";
    pop.hidden = true;
    pop.setAttribute("role", "dialog");
    pop.setAttribute("aria-modal", "true");
    pop.setAttribute("aria-labelledby", "contact-pop-title");
    pop.innerHTML = '<div class="cpop-head"><h2 id="contact-pop-title" data-i18n="contactPop.title">联系我们</h2>' +
      '<button type="button" class="cpop-close" data-i18n-aria-label="contactPop.close" aria-label="关闭">&times;</button></div>' +
      '<div class="cpop-grid">' +
        card("qr-author-yxf", "contact.yxf.alt", "contact.yxf.cap", null, 720, 960, V) +
        card("qr-author", "contact.author.alt", "contact.author.cap", null, 720, 960, V) +
        card("qr-group", "contact.group.alt", "contact.group.cap", "contact.group.valid", 720, 1094, GROUP_V) +
      "</div>" +
      '<p class="cpop-hint" data-i18n="contactPop.hint">长按识别二维码</p>' +
      '<a class="cpop-issues" href="https://github.com/Cookieboty/nomi-ai/issues" target="_blank" rel="noopener noreferrer" data-i18n="contactPop.issues">遇到问题或有新想法？去 GitHub Issues 反馈</a>';
    document.body.appendChild(backdrop);
    document.body.appendChild(pop);
    backdrop.addEventListener("click", close);
    pop.querySelector(".cpop-close").addEventListener("click", close);
    pop.addEventListener("keydown", function (e) {
      if (e.key !== "Tab") return;
      var f = pop.querySelectorAll("button, a[href]"), first = f[0], last = f[f.length - 1];
      if (!first) return;
      if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
      else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
    });
  }

  function localize() {
    pop.querySelectorAll("[data-i18n]").forEach(function (el) {
      el.textContent = tr(el.getAttribute("data-i18n"), el.textContent);
    });
    pop.querySelectorAll("[data-i18n-alt]").forEach(function (el) {
      el.alt = tr(el.getAttribute("data-i18n-alt"), el.alt);
    });
    pop.querySelectorAll("[data-i18n-aria-label]").forEach(function (el) {
      el.setAttribute("aria-label", tr(el.getAttribute("data-i18n-aria-label"), el.getAttribute("aria-label")));
    });
  }

  function open(t) {
    if (!pop) build();
    if (!built) {
      pop.querySelectorAll("source[data-srcset]").forEach(function (s) { s.srcset = s.getAttribute("data-srcset"); });
      pop.querySelectorAll("img[data-src]").forEach(function (i) { i.src = i.getAttribute("data-src"); });
      built = true;
    }
    localize();
    opener = t;
    closeMobileNav();
    pop.hidden = false;
    backdrop.hidden = false;
    place();
    triggers.forEach(function (x) { x.setAttribute("aria-expanded", "true"); });
    pop.querySelector(".cpop-close").focus();
  }

  function place() {
    var t = opener && opener.offsetParent !== null ? opener : null;
    if (!t || !window.matchMedia("(min-width: 901px)").matches) {
      pop.style.left = pop.style.right = pop.style.top = "";
      pop.style.removeProperty("--caret-x");
      pop.classList.remove("cpop--anchored");
      return;
    }
    var r = t.getBoundingClientRect(), w = pop.offsetWidth, gap = 16;
    var left = Math.min(Math.max(r.left + r.width / 2 - w / 2, gap), window.innerWidth - w - gap);
    pop.classList.add("cpop--anchored");
    pop.style.left = left + "px";
    pop.style.right = "auto";
    pop.style.top = (r.bottom + 12) + "px";
    pop.style.setProperty("--caret-x", (r.left + r.width / 2 - left) + "px");
  }

  window.addEventListener("resize", function () { if (pop && !pop.hidden) place(); });

  function close() {
    if (!pop || pop.hidden) return;
    pop.hidden = true;
    backdrop.hidden = true;
    triggers.forEach(function (x) { x.setAttribute("aria-expanded", "false"); });
    var toggle = document.querySelector(".nav-toggle");
    var target = opener && opener.offsetParent !== null ? opener : toggle;
    if (target) target.focus();
  }

  triggers.forEach(function (a) {
    a.setAttribute("role", "button");
    a.setAttribute("aria-haspopup", "dialog");
    a.setAttribute("aria-expanded", "false");
    a.setAttribute("aria-controls", "contact-pop");
    a.addEventListener("click", function (e) {
      e.preventDefault();
      e.stopPropagation();
      if (pop && !pop.hidden) close(); else open(a);
    });
  });
  document.addEventListener("keydown", function (e) { if (e.key === "Escape") close(); });
})();
