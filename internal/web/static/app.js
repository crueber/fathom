/* Fathom Progressive Enhancement — Zero External Dependencies & Safe DOM Updates */
(function () {
  "use strict";

  var RAIL_STORAGE_KEY = "fathom.ui.railCollapsed";
  var RANGE_STORAGE_KEY = "fathom.ui.range";
  var COMPARE_STORAGE_KEY = "fathom.ui.compare";
  var DEFAULT_RANGE = "30d";
  var DEFAULT_COMPARE = "prev";

  function safeStorageGet(key) {
    try {
      return window.localStorage ? window.localStorage.getItem(key) : null;
    } catch (_) {
      return null;
    }
  }

  function safeStorageSet(key, val) {
    try {
      if (window.localStorage) window.localStorage.setItem(key, val);
    } catch (_) {
      /* Ignore storage quota or private-mode restrictions */
    }
  }

  function normalizeRange(val) {
    var v = String(val || "").trim();
    if (v === "24h" || v === "7d" || v === "30d" || v === "90d") return v;
    return "";
  }

  function normalizeCompare(val) {
    var v = String(val || "").trim();
    if (v === "none") return "off";
    if (v === "prev" || v === "yoy" || v === "off") return v;
    return "";
  }

  function detectBrowserTimezone() {
    try {
      if (typeof Intl !== "object" || !Intl || typeof Intl.DateTimeFormat !== "function") return "";
      var opts = new Intl.DateTimeFormat().resolvedOptions();
      var tz = opts && opts.timeZone ? String(opts.timeZone).trim() : "";
      if (!tz || tz === "UTC" || tz === "Etc/UTC") return "";
      return tz;
    } catch (_) {
      return "";
    }
  }

  function getTimePrefCapabilities(pathname, searchParams) {
    var p = String(pathname || "").replace(/\/+$/, "") || "/";
    if (p === "/dashboard") {
      return { range: true, compare: false, tz: true };
    }
    if (/^\/websites\/[^/]+$/.test(p)) {
      return { range: true, compare: true, tz: true };
    }
    if (/^\/websites\/[^/]+\/events(?:\/[^/]+)?$/.test(p)) {
      return { range: true, compare: true, tz: true };
    }
    if (/^\/websites\/[^/]+\/reports$/.test(p)) {
      var reportKind = searchParams ? String(searchParams.get("report") || "").trim() : "";
      return { range: true, compare: reportKind === "revenue", tz: true };
    }
    if (/^\/websites\/[^/]+\/(?:sessions|replays|heatmaps|errors)$/.test(p)) {
      return { range: true, compare: false, tz: true };
    }
    if (/^\/websites\/[^/]+\/(?:sessions\/[^/]+|annotations)$/.test(p)) {
      return { range: false, compare: false, tz: true };
    }
    if (/^\/(?:links|pixels)$/.test(p)) {
      return { range: false, compare: false, tz: true };
    }
    if (/^\/(?:links|pixels|boards)\/[^/]+$/.test(p)) {
      return { range: true, compare: false, tz: true };
    }
    if (/^\/share\/[^/]+$/.test(p)) {
      return { range: false, compare: false, tz: true };
    }
    return { range: false, compare: false, tz: false };
  }

  function parseLocalHref(rawHref) {
    if (typeof URLSearchParams !== "function") return null;
    var trimmed = String(rawHref || "").trim();
    if (!trimmed || trimmed.charAt(0) === "#" || trimmed.indexOf("//") === 0) return null;
    var loc = window.location;
    var hasOrigin = loc && loc.origin && loc.origin !== "null";
    if (hasOrigin && typeof URL === "function") {
      try {
        var parsed = new URL(trimmed, loc.origin + (loc.pathname || "/"));
        if (parsed.origin !== loc.origin) return null;
        return {
          pathname: parsed.pathname,
          params: parsed.searchParams,
          hash: parsed.hash || "",
        };
      } catch (_) {
        return null;
      }
    }
    if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(trimmed)) return null;
    var rel = trimmed;
    var hashIdx = rel.indexOf("#");
    var hash = "";
    if (hashIdx !== -1) {
      hash = rel.slice(hashIdx);
      rel = rel.slice(0, hashIdx);
    }
    var qIdx = rel.indexOf("?");
    var qs = "";
    if (qIdx !== -1) {
      qs = rel.slice(qIdx + 1);
      rel = rel.slice(0, qIdx);
    }
    var pathname = rel || ((loc && loc.pathname) || "/");
    if (pathname.charAt(0) !== "/") {
      var curDir = ((loc && loc.pathname) || "/").replace(/[^/]*$/, "");
      pathname = curDir + pathname;
    }
    return {
      pathname: pathname,
      params: new URLSearchParams(qs),
      hash: hash,
    };
  }

  function clearChildren(el) {
    while (el && el.firstChild) {
      el.removeChild(el.firstChild);
    }
  }

  function makeEl(tag, className, text) {
    var el = document.createElement(tag);
    if (className) el.className = className;
    if (text !== undefined && text !== null) el.textContent = String(text);
    return el;
  }

  function makeBdi(text, className) {
    var bdi = document.createElement("bdi");
    bdi.setAttribute("dir", "ltr");
    if (className) bdi.className = className;
    bdi.textContent = String(text);
    return bdi;
  }

  function formatInt(n) {
    var num = Number(n) || 0;
    try {
      return new Intl.NumberFormat().format(Math.round(num));
    } catch (_) {
      return String(Math.round(num));
    }
  }

  /* 1. Collapsible Left Rail, Browser Time Range Preferences & Local Timezone */
  var appShell = document.getElementById("appShell");
  var publicShell = !appShell && document.querySelector ? document.querySelector(".public-shell") : null;
  var browserTZ = (appShell || publicShell) ? detectBrowserTimezone() : "";

  function applyStoredTimePrefsToHref(rawHref) {
    if (!appShell && !publicShell) return rawHref;
    var parsed = parseLocalHref(rawHref);
    if (!parsed) return rawHref;
    var caps = getTimePrefCapabilities(parsed.pathname, parsed.params);
    if (!caps.range && !caps.compare && !caps.tz) return rawHref;
    var changed = false;
    if (appShell) {
      var savedRange = normalizeRange(safeStorageGet(RANGE_STORAGE_KEY));
      var savedCompare = normalizeCompare(safeStorageGet(COMPARE_STORAGE_KEY));
      if (caps.range) {
        var hasRange = Boolean(String(parsed.params.get("range") || "").trim());
        if (!hasRange && savedRange && savedRange !== DEFAULT_RANGE) {
          parsed.params.set("range", savedRange);
          changed = true;
        }
      }
      if (caps.compare) {
        var hasCompare = parsed.params.has("compare");
        if (!hasCompare && savedCompare && savedCompare !== DEFAULT_COMPARE) {
          parsed.params.set("compare", savedCompare);
          changed = true;
        }
      }
    }
    if (caps.tz && browserTZ) {
      var hasTZ = Boolean(String(parsed.params.get("tz") || "").trim());
      if (!hasTZ) {
        parsed.params.set("tz", browserTZ);
        changed = true;
      }
    }
    if (!changed) return rawHref;
    var qs = parsed.params.toString();
    return parsed.pathname + (qs ? "?" + qs : "") + parsed.hash;
  }

  if ((appShell || publicShell) && window.location && typeof URLSearchParams === "function") {
    var initSearchParams = new URLSearchParams(window.location.search || "");
    var initCaps = getTimePrefCapabilities(window.location.pathname, initSearchParams);
    var rawUrlRange = String(initSearchParams.get("range") || "").trim();
    var hasRangeParam = rawUrlRange !== "";
    var hasCompareParam = initSearchParams.has("compare");
    var hasTZParam = Boolean(String(initSearchParams.get("tz") || "").trim());

    if (appShell) {
      if (initCaps.range && hasRangeParam) {
        var validRange = normalizeRange(rawUrlRange);
        if (validRange) safeStorageSet(RANGE_STORAGE_KEY, validRange);
      }
      if (initCaps.compare && hasCompareParam) {
        var validCompare = normalizeCompare(initSearchParams.get("compare"));
        if (validCompare) safeStorageSet(COMPARE_STORAGE_KEY, validCompare);
      }
    }

    var hasFormError = Boolean(document.querySelector && document.querySelector(".alert-error, .field-error"));
    if (!hasFormError && typeof window.location.replace === "function" && (initCaps.range || initCaps.compare || initCaps.tz)) {
      var needRange = false;
      var needCompare = false;
      var savedRange = "";
      var savedCompare = "";
      if (appShell) {
        savedRange = normalizeRange(safeStorageGet(RANGE_STORAGE_KEY));
        savedCompare = normalizeCompare(safeStorageGet(COMPARE_STORAGE_KEY));
        needRange = initCaps.range && !hasRangeParam && Boolean(savedRange) && savedRange !== DEFAULT_RANGE;
        needCompare = initCaps.compare && !hasCompareParam && Boolean(savedCompare) && savedCompare !== DEFAULT_COMPARE;
      }
      var needTZ = initCaps.tz && !hasTZParam && Boolean(browserTZ);
      if (needRange || needCompare || needTZ) {
        if (needRange) initSearchParams.set("range", savedRange);
        if (needCompare) initSearchParams.set("compare", savedCompare);
        if (needTZ) initSearchParams.set("tz", browserTZ);
        var nextURL = window.location.pathname + "?" + initSearchParams.toString() + (window.location.hash || "");
        window.location.replace(nextURL);
        return;
      }
    }
  }

  function pad2(n) {
    return n < 10 ? "0" + n : String(n);
  }

  function formatLocalTimestamp(d, withSeconds) {
    try {
      if (typeof Intl === "object" && Intl && typeof Intl.DateTimeFormat === "function") {
        var dtf = new Intl.DateTimeFormat("en-CA", {
          timeZone: browserTZ || undefined,
          year: "numeric",
          month: "2-digit",
          day: "2-digit",
          hour: "2-digit",
          minute: "2-digit",
          second: withSeconds ? "2-digit" : undefined,
          hour12: false,
          hourCycle: "h23",
          timeZoneName: "short",
        });
        if (typeof dtf.formatToParts === "function") {
          var parts = dtf.formatToParts(d);
          var map = {};
          for (var i = 0; i < parts.length; i++) {
            map[parts[i].type] = parts[i].value;
          }
          if (map.year && map.month && map.day && map.hour && map.minute) {
            var hh = map.hour === "24" ? "00" : map.hour;
            var out = map.year + "-" + map.month + "-" + map.day + " " + hh + ":" + map.minute;
            if (withSeconds && map.second) out += ":" + map.second;
            if (map.timeZoneName) out += " " + map.timeZoneName;
            return out;
          }
        }
      }
    } catch (_) {
      /* Fallback to Date local getters below */
    }
    var datePart = d.getFullYear() + "-" + pad2(d.getMonth() + 1) + "-" + pad2(d.getDate());
    var timePart = pad2(d.getHours()) + ":" + pad2(d.getMinutes()) + (withSeconds ? ":" + pad2(d.getSeconds()) : "");
    return datePart + " " + timePart;
  }

  function formatLocalTimeElements() {
    if (!document.querySelectorAll) return;
    var els = document.querySelectorAll("time[datetime][data-tz-fmt]");
    for (var i = 0; i < els.length; i++) {
      var el = els[i];
      var iso = el.getAttribute ? el.getAttribute("datetime") : "";
      if (!iso) continue;
      var d = new Date(iso);
      if (isNaN(d.getTime())) continue;
      var fmt = el.getAttribute("data-tz-fmt");
      var withSeconds = fmt === "datetime-sec";
      if (!el.getAttribute("title") && el.textContent) {
        el.setAttribute("title", el.textContent.trim());
      }
      el.textContent = formatLocalTimestamp(d, withSeconds);
    }
    if (browserTZ) {
      var tzInputs = document.querySelectorAll('input[name="tz"][data-browser-tz="true"]');
      for (var j = 0; j < tzInputs.length; j++) {
        if (!tzInputs[j].value) tzInputs[j].value = browserTZ;
      }
    }
  }

  formatLocalTimeElements();

  var railCollapseBtn = document.getElementById("railCollapseBtn");
  var railExpandBtn = document.getElementById("railExpandBtn");

  function setRailCollapsed(collapsed) {
    if (!appShell) return;
    appShell.classList.toggle("rail-collapsed", collapsed);
    safeStorageSet(RAIL_STORAGE_KEY, collapsed ? "1" : "0");
  }

  if (appShell && safeStorageGet(RAIL_STORAGE_KEY) === "1") {
    appShell.classList.add("rail-collapsed");
  }
  if (railCollapseBtn) {
    railCollapseBtn.addEventListener("click", function () {
      setRailCollapsed(true);
    });
  }
  if (railExpandBtn) {
    railExpandBtn.addEventListener("click", function () {
      setRailCollapsed(false);
    });
  }

  /* 2. Mobile Navigation Drawer */
  var navRail = document.getElementById("navRail");
  var railBackdrop = document.getElementById("railBackdrop");
  var mobileMenuBtn = document.getElementById("mobileMenuBtn");

  function setDrawerOpen(open) {
    if (!navRail || !railBackdrop) return;
    navRail.classList.toggle("drawer-open", open);
    railBackdrop.classList.toggle("open", open);
    if (mobileMenuBtn) {
      mobileMenuBtn.setAttribute("aria-expanded", open ? "true" : "false");
    }
  }

  if (mobileMenuBtn) {
    mobileMenuBtn.addEventListener("click", function () {
      var isOpen = navRail && navRail.classList.contains("drawer-open");
      setDrawerOpen(!isOpen);
    });
  }
  if (railBackdrop) {
    railBackdrop.addEventListener("click", function () {
      setDrawerOpen(false);
    });
  }

  /* 3. Cmd+K / Ctrl+K Site Switcher Popover (preserving active subview + query) */
  var switcher = document.getElementById("siteSwitcher");
  var switcherBtn = document.getElementById("siteSwitcherBtn");
  var switcherPopover = document.getElementById("siteSwitcherPopover");
  var siteSearchInput = document.getElementById("siteSearchInput");
  var popoverList = document.getElementById("sitePopoverList");
  var activeIdx = -1;

  function buildSiteSwitchHref(baseHref) {
    if (!baseHref) return "/websites";
    var cleanBase = baseHref.split("?")[0].replace(/\/+$/, "");
    var m = window.location.pathname.match(/^\/websites\/[^/]+(?:(\/(?:realtime|events|sessions|reports|replays|heatmaps|errors|segments|annotations|shares|settings))(?:\/.*)?|\/?)$/);
    if (!m) return applyStoredTimePrefsToHref(baseHref);
    var subview = m[1] || "";
    var sp = new URLSearchParams(window.location.search || "");
    var stripKeys = ["segment", "segmentId", "cohort", "cohortId", "notice", "error", "inspect"];
    for (var i = 0; i < stripKeys.length; i++) {
      sp.delete(stripKeys[i]);
    }
    var qs = sp.toString();
    return applyStoredTimePrefsToHref(cleanBase + subview + (qs ? "?" + qs : ""));
  }

  function syncSwitcherLinks() {
    if (!popoverList) return;
    var links = popoverList.querySelectorAll("a.site-option-main");
    for (var i = 0; i < links.length; i++) {
      var orig = links[i].getAttribute("data-base-href") || links[i].getAttribute("href");
      if (orig) {
        links[i].setAttribute("data-base-href", orig);
        links[i].setAttribute("href", buildSiteSwitchHref(orig));
      }
    }
  }

  function visibleRows() {
    if (!popoverList) return [];
    var all = popoverList.querySelectorAll(".site-option-row");
    var list = [];
    for (var i = 0; i < all.length; i++) {
      if (!all[i].hidden) list.push(all[i]);
    }
    return list;
  }

  function updateKbdHighlight(rows) {
    for (var i = 0; i < rows.length; i++) {
      var isActive = i === activeIdx;
      rows[i].classList.toggle("kbd-active", isActive);
      var link = rows[i].querySelector(".site-option-main");
      if (link) link.setAttribute("aria-selected", isActive ? "true" : "false");
    }
    if (activeIdx >= 0 && activeIdx < rows.length) {
      rows[activeIdx].scrollIntoView({ block: "nearest" });
    }
  }

  function filterSwitcher(query) {
    if (!popoverList) return;
    var q = (query || "").trim().toLowerCase();
    var groups = popoverList.querySelectorAll(".popover-group");
    for (var g = 0; g < groups.length; g++) {
      var rows = groups[g].querySelectorAll(".site-option-row");
      var shown = 0;
      for (var r = 0; r < rows.length; r++) {
        var hay = (rows[r].getAttribute("data-search") || "").toLowerCase();
        var match = !q || hay.indexOf(q) !== -1;
        rows[r].hidden = !match;
        if (match) shown++;
      }
      groups[g].hidden = shown === 0;
    }
    var emptyEl = document.getElementById("sitePopoverEmpty");
    var vis = visibleRows();
    if (emptyEl) emptyEl.hidden = vis.length > 0;
    activeIdx = vis.length > 0 ? 0 : -1;
    updateKbdHighlight(vis);
  }

  function openSwitcher() {
    if (!switcherPopover || !switcherBtn) return;
    syncSwitcherLinks();
    switcherPopover.classList.add("open");
    switcherBtn.setAttribute("aria-expanded", "true");
    if (siteSearchInput) {
      siteSearchInput.value = "";
      filterSwitcher("");
      window.setTimeout(function () {
        siteSearchInput.focus();
      }, 10);
    }
  }

  function closeSwitcher(restoreFocus) {
    if (!switcherPopover || !switcherPopover.classList.contains("open")) return;
    switcherPopover.classList.remove("open");
    if (switcherBtn) {
      switcherBtn.setAttribute("aria-expanded", "false");
      if (restoreFocus) switcherBtn.focus();
    }
  }

  if (switcherBtn && switcherPopover) {
    switcherBtn.addEventListener("click", function () {
      if (switcherPopover.classList.contains("open")) {
        closeSwitcher(false);
      } else {
        openSwitcher();
      }
    });
  }

  if (popoverList) {
    popoverList.addEventListener("click", function (e) {
      var link = e.target.closest("a.site-option-main");
      if (!link) return;
      var orig = link.getAttribute("data-base-href") || link.getAttribute("href");
      if (orig) {
        var dest = buildSiteSwitchHref(orig);
        if (dest !== link.getAttribute("href")) {
          e.preventDefault();
          window.location.assign(dest);
        }
      }
    });
  }

  if (siteSearchInput) {
    siteSearchInput.addEventListener("input", function () {
      filterSwitcher(siteSearchInput.value);
    });
    siteSearchInput.addEventListener("keydown", function (e) {
      var rows = visibleRows();
      if (e.key === "ArrowDown") {
        e.preventDefault();
        if (rows.length) {
          activeIdx = (activeIdx + 1) % rows.length;
          updateKbdHighlight(rows);
        }
      } else if (e.key === "ArrowUp") {
        e.preventDefault();
        if (rows.length) {
          activeIdx = activeIdx <= 0 ? rows.length - 1 : activeIdx - 1;
          updateKbdHighlight(rows);
        }
      } else if (e.key === "Enter") {
        if (activeIdx >= 0 && activeIdx < rows.length) {
          e.preventDefault();
          var target = rows[activeIdx].querySelector("a.site-option-main");
          if (target) {
            var baseHref = target.getAttribute("data-base-href") || target.getAttribute("href");
            window.location.assign(buildSiteSwitchHref(baseHref));
          }
        }
      } else if (e.key === "Escape") {
        e.preventDefault();
        closeSwitcher(true);
      }
    });
  }

  /* 4. Filter Popover Toggle */
  var addFilterBtn = document.getElementById("addFilterBtn");
  var filterPopover = document.getElementById("filterPopover");

  function setFilterPopoverOpen(open) {
    if (!addFilterBtn || !filterPopover) return;
    filterPopover.classList.toggle("open", open);
    addFilterBtn.setAttribute("aria-expanded", open ? "true" : "false");
  }

  if (addFilterBtn && filterPopover) {
    addFilterBtn.addEventListener("click", function () {
      setFilterPopoverOpen(!filterPopover.classList.contains("open"));
    });
  }

  document.addEventListener("keydown", function (e) {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
      if (switcherPopover) {
        e.preventDefault();
        if (switcherPopover.classList.contains("open")) {
          closeSwitcher(true);
        } else {
          openSwitcher();
        }
      }
    } else if (e.key === "Escape") {
      closeSwitcher(true);
      setDrawerOpen(false);
      setFilterPopoverOpen(false);
    }
  });

  document.addEventListener("click", function (e) {
    if (switcher && switcherPopover && switcherPopover.classList.contains("open")) {
      if (!switcher.contains(e.target)) {
        closeSwitcher(false);
      }
    }
    if (filterPopover && filterPopover.classList.contains("open")) {
      if (!filterPopover.contains(e.target) && e.target !== addFilterBtn) {
        setFilterPopoverOpen(false);
      }
    }
  });

  /* 5. Auto-submit Controls & Segment/Cohort Form Toggle */
  document.addEventListener("change", function (e) {
    var el = e.target;
    if (appShell && el && el.name === "compare") {
      var selectedCompare = normalizeCompare(el.value);
      if (selectedCompare) safeStorageSet(COMPARE_STORAGE_KEY, selectedCompare);
    }
    if (el && el.getAttribute && el.getAttribute("data-auto-submit") === "true" && el.form) {
      el.form.submit();
    }
  });

  if (appShell || publicShell) {
    document.addEventListener("click", function (e) {
      var target = e.target;
      var link = target && target.closest ? target.closest("a[href]") : null;
      if (!link) return;
      var rawHref = link.getAttribute ? link.getAttribute("href") : "";
      if (!rawHref || rawHref.charAt(0) === "#") return;

      if (appShell && link.classList && link.classList.contains("range-btn") && link.closest && link.closest(".range-group")) {
        var clicked = parseLocalHref(rawHref);
        if (clicked) {
          var clickedRange = normalizeRange(clicked.params.get("range"));
          if (clickedRange) safeStorageSet(RANGE_STORAGE_KEY, clickedRange);
          if (getTimePrefCapabilities(clicked.pathname, clicked.params).compare) {
            var clickedCompare = normalizeCompare(clicked.params.get("compare"));
            if (clickedCompare) safeStorageSet(COMPARE_STORAGE_KEY, clickedCompare);
          }
        }
      }

      var linkTarget = link.getAttribute ? (link.getAttribute("target") || "").trim().toLowerCase() : "";
      var hasDownload = link.hasAttribute ? link.hasAttribute("download") : Boolean(link.download);
      if (
        !e.defaultPrevented &&
        e.button === 0 &&
        !e.metaKey &&
        !e.ctrlKey &&
        !e.shiftKey &&
        !e.altKey &&
        !hasDownload &&
        (linkTarget === "" || linkTarget === "_self")
      ) {
        var decorated = applyStoredTimePrefsToHref(rawHref);
        if (decorated && decorated !== rawHref && window.location && typeof window.location.assign === "function") {
          e.preventDefault();
          window.location.assign(decorated);
        }
      }
    });
  }

  var segKindSelect = document.getElementById("segmentKindSelect");
  var cohortFieldsGroup = document.getElementById("cohortFieldsGroup");
  if (segKindSelect && cohortFieldsGroup) {
    segKindSelect.addEventListener("change", function () {
      cohortFieldsGroup.hidden = segKindSelect.value !== "cohort";
    });
  }

  /* 6. Live Portfolio Search Enhancement */
  var portfolioSearch = document.getElementById("portfolioSearchInput");
  var portfolioGrid = document.getElementById("portfolioGrid");
  if (portfolioSearch && portfolioGrid) {
    portfolioSearch.addEventListener("input", function () {
      var q = portfolioSearch.value.trim().toLowerCase();
      var cards = portfolioGrid.querySelectorAll(".site-card[data-search]");
      var shown = 0;
      for (var i = 0; i < cards.length; i++) {
        var hay = (cards[i].getAttribute("data-search") || "").toLowerCase();
        var match = !q || hay.indexOf(q) !== -1;
        cards[i].hidden = !match;
        if (match) shown++;
      }
      var clientEmpty = document.getElementById("portfolioLiveEmpty");
      if (clientEmpty) clientEmpty.hidden = shown > 0;
    });
  }

  /* 7. Copy Buttons (API keys & Tracker Snippets) */
  document.addEventListener("click", function (e) {
    var btn = e.target.closest("[data-copy-target]");
    if (!btn) return;
    var targetId = btn.getAttribute("data-copy-target");
    var targetEl = targetId ? document.getElementById(targetId) : null;
    if (!targetEl) return;
    var text = targetEl.textContent || targetEl.value || "";
    if (!text) return;

    function markCopied() {
      var orig = btn.getAttribute("data-orig-label") || btn.textContent;
      btn.setAttribute("data-orig-label", orig);
      btn.textContent = btn.getAttribute("data-copied-label") || "Copied";
      window.setTimeout(function () {
        btn.textContent = orig;
      }, 1800);
    }

    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(markCopied, function () {});
    } else {
      var ta = document.createElement("textarea");
      ta.value = text;
      ta.setAttribute("readonly", "");
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      document.body.appendChild(ta);
      ta.select();
      try {
        document.execCommand("copy");
        markCopied();
      } catch (_) {}
      document.body.removeChild(ta);
    }
  });

  /* 8. Confirm Destructive Forms */
  document.addEventListener("submit", function (e) {
    var form = e.target;
    if (!form || !form.getAttribute) return;
    var msg = form.getAttribute("data-confirm");
    if (msg && !window.confirm(msg)) {
      e.preventDefault();
    }
  });

  /* 9. Interactive SVG Traffic Trajectory Tooltip */
  var trajectoryStage = document.getElementById("trajectoryStage");
  var trajectoryDataEl = document.getElementById("trajectoryData");
  var trajectoryTooltip = document.getElementById("trajectoryTooltip");
  if (trajectoryStage && trajectoryDataEl && trajectoryTooltip) {
    var trajPayload = null;
    try {
      trajPayload = JSON.parse(trajectoryDataEl.textContent || "{}");
    } catch (_) {
      trajPayload = null;
    }
    var points = trajPayload && Array.isArray(trajPayload.points) ? trajPayload.points : [];
    var crosshair = document.getElementById("chartCrosshair");
    var dotCurr = document.getElementById("chartDotCurr");
    var dotPrev = document.getElementById("chartDotPrev");
    var currLabel = trajectoryStage.getAttribute("data-curr-label") || "Current";
    var prevLabel = trajectoryStage.getAttribute("data-prev-label") || "Previous";

    function showTrajectoryPoint(hitEl) {
      var idx = Number(hitEl.getAttribute("data-idx"));
      var pt = points[idx];
      if (!pt) return;

      var cx = Number(hitEl.getAttribute("data-cx")) || 0;
      var cy = Number(hitEl.getAttribute("data-cy")) || 0;
      var px = Number(hitEl.getAttribute("data-px")) || 0;
      var py = Number(hitEl.getAttribute("data-py")) || 0;

      if (crosshair) {
        crosshair.setAttribute("x1", cx.toFixed(1));
        crosshair.setAttribute("x2", cx.toFixed(1));
        crosshair.setAttribute("opacity", "1");
      }
      if (dotCurr) {
        dotCurr.setAttribute("cx", cx.toFixed(1));
        dotCurr.setAttribute("cy", cy.toFixed(1));
        dotCurr.setAttribute("opacity", "1");
      }
      if (dotPrev && pt.hasPrev) {
        dotPrev.setAttribute("cx", px.toFixed(1));
        dotPrev.setAttribute("cy", py.toFixed(1));
        dotPrev.setAttribute("opacity", "1");
      } else if (dotPrev) {
        dotPrev.setAttribute("opacity", "0");
      }

      clearChildren(trajectoryTooltip);
      var titleDiv = makeEl("div", "tooltip-title num");
      titleDiv.appendChild(makeBdi(pt.label));
      trajectoryTooltip.appendChild(titleDiv);

      var lineCurr = makeEl("div", "tooltip-line");
      lineCurr.appendChild(makeEl("span", "", currLabel));
      var strongCurr = makeEl("strong", "num");
      strongCurr.appendChild(makeBdi(formatInt(pt.curr)));
      lineCurr.appendChild(strongCurr);
      trajectoryTooltip.appendChild(lineCurr);

      if (pt.hasPrev) {
        var linePrev = makeEl("div", "tooltip-line");
        linePrev.appendChild(makeEl("span", "", prevLabel));
        var strongPrev = makeEl("strong", "num");
        strongPrev.appendChild(makeBdi(formatInt(pt.prev)));
        linePrev.appendChild(strongPrev);
        trajectoryTooltip.appendChild(linePrev);

        var lineDelta = makeEl("div", "tooltip-line");
        lineDelta.appendChild(makeEl("span", "", "Δ"));
        var strongDelta = makeEl("strong", "num " + (pt.deltaUp ? "delta-up" : "delta-down"));
        strongDelta.appendChild(makeBdi(pt.delta));
        lineDelta.appendChild(strongDelta);
        trajectoryTooltip.appendChild(lineDelta);
      }

      if (Array.isArray(pt.notes)) {
        for (var n = 0; n < pt.notes.length; n++) {
          trajectoryTooltip.appendChild(makeEl("div", "tooltip-note", pt.notes[n]));
        }
      }

      var pctX = (cx / 620) * 100;
      if (pctX > 65) {
        trajectoryTooltip.style.insetInlineStart = "auto";
        trajectoryTooltip.style.insetInlineEnd = Math.max(4, 100 - pctX + 2) + "%";
      } else {
        trajectoryTooltip.style.insetInlineEnd = "auto";
        trajectoryTooltip.style.insetInlineStart = Math.min(72, pctX + 2) + "%";
      }
      trajectoryTooltip.style.insetBlockStart = "10px";
      trajectoryTooltip.classList.add("visible");
    }

    function hideTrajectoryPoint() {
      if (crosshair) crosshair.setAttribute("opacity", "0");
      if (dotCurr) dotCurr.setAttribute("opacity", "0");
      if (dotPrev) dotPrev.setAttribute("opacity", "0");
      trajectoryTooltip.classList.remove("visible");
    }

    var hitEls = trajectoryStage.querySelectorAll(".chart-hit");
    for (var i = 0; i < hitEls.length; i++) {
      (function (el) {
        el.addEventListener("pointerenter", function () { showTrajectoryPoint(el); });
        el.addEventListener("focus", function () { showTrajectoryPoint(el); });
        el.addEventListener("blur", hideTrajectoryPoint);
      })(hitEls[i]);
    }
    trajectoryStage.addEventListener("pointerleave", hideTrajectoryPoint);
  }

  /* 10. Interactive World Map Hover + Click-to-Filter Navigation */
  var worldMapStage = document.getElementById("worldMapStage");
  var mapTooltip = document.getElementById("mapTooltip");
  if (worldMapStage && mapTooltip) {
    var visitorsLbl = worldMapStage.getAttribute("data-visitors-label") || "Visitors";
    var shareLbl = worldMapStage.getAttribute("data-share-label") || "Share";

    function showMapCountry(el, evt) {
      var code = el.getAttribute("data-country") || "";
      var name = el.getAttribute("data-country-name") || code;
      var count = el.getAttribute("data-count") || "0";
      var share = el.getAttribute("data-share") || "0.0%";

      clearChildren(mapTooltip);
      var titleDiv = makeEl("div", "tooltip-title");
      titleDiv.appendChild(document.createTextNode(name + " ("));
      titleDiv.appendChild(makeBdi(code));
      titleDiv.appendChild(document.createTextNode(")"));
      mapTooltip.appendChild(titleDiv);

      var l1 = makeEl("div", "tooltip-line");
      l1.appendChild(makeEl("span", "", visitorsLbl));
      var s1 = makeEl("strong", "num");
      s1.appendChild(makeBdi(count));
      l1.appendChild(s1);
      mapTooltip.appendChild(l1);

      var l2 = makeEl("div", "tooltip-line");
      l2.appendChild(makeEl("span", "", shareLbl));
      var s2 = makeEl("strong", "num");
      s2.appendChild(makeBdi(share));
      l2.appendChild(s2);
      mapTooltip.appendChild(l2);

      var rect = worldMapStage.getBoundingClientRect();
      if (evt && evt.clientX) {
        var relX = Math.max(8, Math.min(rect.width - 175, evt.clientX - rect.left + 12));
        var relY = Math.max(8, Math.min(rect.height - 80, evt.clientY - rect.top - 18));
        mapTooltip.style.insetInlineStart = relX + "px";
        mapTooltip.style.insetBlockStart = relY + "px";
      } else {
        mapTooltip.style.insetInlineStart = "12px";
        mapTooltip.style.insetBlockStart = "12px";
      }
      mapTooltip.classList.add("visible");
    }

    function navigateCountryFilter(code) {
      if (!code) return;
      var sp = new URLSearchParams(window.location.search || "");
      var existing = sp.getAll("filter");
      sp.delete("filter");
      sp.delete("country");
      var targetToken = "country:eq:" + code;
      var wasActive = false;
      for (var i = 0; i < existing.length; i++) {
        if (existing[i] === targetToken) {
          wasActive = true;
          continue;
        }
        if (existing[i].indexOf("country:") === 0) {
          continue;
        }
        sp.append("filter", existing[i]);
      }
      if (!wasActive) {
        sp.append("filter", targetToken);
      }
      var qs = sp.toString();
      window.location.assign(window.location.pathname + (qs ? "?" + qs : ""));
    }

    var countryEls = worldMapStage.querySelectorAll(".map-country");
    for (var c = 0; c < countryEls.length; c++) {
      (function (el) {
        el.addEventListener("pointermove", function (evt) { showMapCountry(el, evt); });
        el.addEventListener("focus", function () { showMapCountry(el, null); });
        el.addEventListener("blur", function () { mapTooltip.classList.remove("visible"); });
        el.addEventListener("click", function () { navigateCountryFilter(el.getAttribute("data-country")); });
        el.addEventListener("keydown", function (evt) {
          if (evt.key === "Enter" || evt.key === " ") {
            evt.preventDefault();
            navigateCountryFilter(el.getAttribute("data-country"));
          }
        });
      })(countryEls[c]);
    }
    worldMapStage.addEventListener("pointerleave", function () {
      mapTooltip.classList.remove("visible");
    });
  }

  /* 11. Realtime 10s Fetch Polling + Pause/Resume + Sparkline Tooltip */
  var realtimeRoot = document.getElementById("realtimeRoot");
  if (realtimeRoot) {
    var rtPaused = false;
    var rtPollURL = realtimeRoot.getAttribute("data-realtime-url") || "";
    var toggleBtn = document.getElementById("toggleRealtimeBtn");
    var statusBadge = document.getElementById("realtimeStatusBadge");
    var pulseDot = document.getElementById("realtimePulseDot");
    var sparkStage = document.getElementById("sparklineStage");
    var sparkTooltip = document.getElementById("sparkTooltip");
    var sparkDataEl = document.getElementById("sparklineData");
    var sparkPoints = [];
    if (sparkDataEl) {
      try {
        var parsedSpark = JSON.parse(sparkDataEl.textContent || "[]");
        if (Array.isArray(parsedSpark)) sparkPoints = parsedSpark;
      } catch (_) {
        sparkPoints = [];
      }
    }
    var rtVisitorsLabel = realtimeRoot.getAttribute("data-visitors-label") || "Visitors";

    function bindSparklineTooltip() {
      if (!sparkStage || !sparkTooltip) return;
      var bars = sparkStage.querySelectorAll(".spark-bar");
      for (var i = 0; i < bars.length; i++) {
        (function (bar) {
          function showBarTip() {
            var idx = Number(bar.getAttribute("data-sidx")) || 0;
            var pt = sparkPoints[idx];
            var mins = pt && pt.minsAgo !== undefined ? Number(pt.minsAgo) : (Number(bar.getAttribute("data-mins")) || 0);
            var labelText = pt && pt.label ? String(pt.label) : (mins === 0 ? "now" : "-" + mins + "m");
            var valText = pt && pt.val !== undefined ? formatInt(pt.val) : (bar.getAttribute("data-val") || "0");

            clearChildren(sparkTooltip);
            var tDiv = makeEl("div", "tooltip-title num");
            tDiv.appendChild(makeBdi(labelText));
            sparkTooltip.appendChild(tDiv);

            var lDiv = makeEl("div", "tooltip-line");
            lDiv.appendChild(makeEl("span", "", rtVisitorsLabel));
            var strong = makeEl("strong", "num");
            strong.appendChild(makeBdi(valText));
            lDiv.appendChild(strong);
            sparkTooltip.appendChild(lDiv);

            sparkTooltip.style.insetInlineStart = Math.min(72, (idx / 30) * 100) + "%";
            sparkTooltip.style.insetBlockStart = "6px";
            sparkTooltip.classList.add("visible");
          }
          bar.addEventListener("pointerenter", showBarTip);
          bar.addEventListener("focus", showBarTip);
          bar.addEventListener("blur", function () { sparkTooltip.classList.remove("visible"); });
        })(bars[i]);
      }
    }

    if (sparkStage && sparkTooltip) {
      sparkStage.addEventListener("pointerleave", function () {
        sparkTooltip.classList.remove("visible");
      });
    }
    bindSparklineTooltip();

    if (toggleBtn) {
      toggleBtn.addEventListener("click", function () {
        rtPaused = !rtPaused;
        toggleBtn.textContent = rtPaused
          ? (realtimeRoot.getAttribute("data-resume-label") || "Resume")
          : (realtimeRoot.getAttribute("data-pause-label") || "Pause");
        if (statusBadge) {
          statusBadge.textContent = rtPaused
            ? (realtimeRoot.getAttribute("data-paused-label") || "Paused")
            : (realtimeRoot.getAttribute("data-live-label") || "Live");
          statusBadge.classList.toggle("active", !rtPaused);
          statusBadge.classList.toggle("ignored", rtPaused);
        }
        if (pulseDot) {
          pulseDot.classList.toggle("paused", rtPaused);
        }
      });
    }

    function updateSparklineSVG(seriesVisitors) {
      if (!sparkStage || !Array.isArray(seriesVisitors)) return;
      var svg = sparkStage.querySelector("svg.chart-svg");
      if (!svg) return;
      var numBuckets = 30;
      var buckets = [];
      for (var b = 0; b < numBuckets; b++) buckets.push(0);

      var nowMin = Math.floor(Date.now() / 60000) * 60000;
      var mapped = false;
      for (var i = 0; i < seriesVisitors.length; i++) {
        var pt = seriesVisitors[i];
        var parsed = Date.parse(pt.x);
        if (!isNaN(parsed)) {
          var ptMin = Math.floor(parsed / 60000) * 60000;
          var diffMin = Math.round((nowMin - ptMin) / 60000);
          if (diffMin >= 0 && diffMin < numBuckets) {
            buckets[numBuckets - 1 - diffMin] += Number(pt.y) || 0;
            mapped = true;
          }
        }
      }
      if (!mapped && seriesVisitors.length > 0) {
        var start = Math.max(0, seriesVisitors.length - numBuckets);
        var slice = seriesVisitors.slice(start);
        var offset = numBuckets - slice.length;
        for (var j = 0; j < slice.length; j++) {
          buckets[offset + j] = Number(slice[j].y) || 0;
        }
      }

      var maxV = 1;
      for (var m = 0; m < numBuckets; m++) {
        if (buckets[m] > maxV) maxV = buckets[m];
      }
      var yMax = Math.max(2, maxV * 1.1);
      var W = 640, H = 148, padT = 10, padE = 8, padB = 24, padS = 8;
      var plotW = W - padS - padE;
      var plotH = H - padT - padB;
      var barStep = plotW / numBuckets;
      var barW = Math.max(4, barStep - 4);

      var oldBars = svg.querySelectorAll(".spark-bar");
      for (var ob = 0; ob < oldBars.length; ob++) {
        svg.removeChild(oldBars[ob]);
      }

      var firstText = svg.querySelector("text");
      var ns = svg.namespaceURI;
      var nextSparkPoints = [];
      for (var idx = 0; idx < numBuckets; idx++) {
        var val = buckets[idx];
        var h = (val / yMax) * plotH;
        if (val > 0 && h < 3) h = 3;
        var x = padS + idx * barStep + 2;
        var y = padT + plotH - h;
        var isLast = idx === numBuckets - 1;
        var minsAgo = numBuckets - 1 - idx;
        var lbl = minsAgo === 0 ? "now" : "-" + minsAgo + "m";

        nextSparkPoints.push({
          minsAgo: minsAgo,
          val: val,
          label: lbl
        });

        var rect = document.createElementNS(ns, "rect");
        rect.setAttribute("x", x.toFixed(1));
        rect.setAttribute("y", y.toFixed(1));
        rect.setAttribute("width", barW.toFixed(1));
        rect.setAttribute("height", h.toFixed(1));
        rect.setAttribute("rx", "2.5");
        rect.setAttribute("fill", isLast ? "var(--gold-strong)" : "var(--teal)");
        rect.setAttribute("opacity", isLast ? "1" : "0.78");
        rect.setAttribute("class", "spark-bar");
        rect.setAttribute("data-sidx", String(idx));
        rect.setAttribute("data-mins", String(minsAgo));
        rect.setAttribute("data-val", formatInt(val));
        rect.setAttribute("aria-label", lbl + ": " + formatInt(val));

        if (firstText) {
          svg.insertBefore(rect, firstText);
        } else {
          svg.appendChild(rect);
        }
      }
      sparkPoints = nextSparkPoints;
      if (sparkDataEl) {
        sparkDataEl.textContent = JSON.stringify(sparkPoints);
      }
      bindSparklineTooltip();
    }

    function renderRealtimeTopTable(containerId, rows, useTeal) {
      var container = document.getElementById(containerId);
      if (!container) return;
      clearChildren(container);
      if (!Array.isArray(rows) || rows.length === 0) {
        container.appendChild(makeEl("div", "empty-state", realtimeRoot.getAttribute("data-empty-table") || "No data available."));
        return;
      }
      var maxVal = 1;
      for (var i = 0; i < rows.length; i++) {
        if ((Number(rows[i].count) || 0) > maxVal) maxVal = Number(rows[i].count) || 0;
      }

      var scroll = makeEl("div", "table-scroll");
      var table = makeEl("table", "data-table");
      var tbody = document.createElement("tbody");

      for (var r = 0; r < rows.length; r++) {
        var row = rows[r];
        var tr = document.createElement("tr");
        var tdBar = makeEl("td", "bar-cell");
        var track = makeEl("div", "bar-track");
        var fill = makeEl("span", useTeal ? "bar-fill teal" : "bar-fill");
        var pct = Math.min(100, ((Number(row.count) || 0) / maxVal) * 100);
        fill.style.width = pct.toFixed(1) + "%";
        track.appendChild(fill);

        var lbl = makeEl("span", "bar-label");
        if (row.isLTRToken) {
          lbl.appendChild(makeBdi(row.label || ""));
        } else {
          lbl.textContent = row.label || "";
        }
        track.appendChild(lbl);
        tdBar.appendChild(track);
        tr.appendChild(tdBar);

        var tdNum = makeEl("td", "num-col num");
        tdNum.appendChild(makeBdi(formatInt(row.count)));
        tr.appendChild(tdNum);

        tbody.appendChild(tr);
      }

      table.appendChild(tbody);
      scroll.appendChild(table);
      container.appendChild(scroll);
    }

    function renderRealtimeFeed(feedRows) {
      var tbody = document.getElementById("realtimeFeedBody");
      if (!tbody) return;
      clearChildren(tbody);
      if (!Array.isArray(feedRows) || feedRows.length === 0) {
        var emptyTr = document.createElement("tr");
        var emptyTd = makeEl("td", "empty-state", realtimeRoot.getAttribute("data-empty-feed") || "Waiting for live visitor activity...");
        emptyTd.setAttribute("colspan", "5");
        emptyTr.appendChild(emptyTd);
        tbody.appendChild(emptyTr);
        return;
      }

      for (var i = 0; i < feedRows.length; i++) {
        var row = feedRows[i];
        var tr = document.createElement("tr");

        var tdTime = makeEl("td", "num");
        tdTime.appendChild(makeBdi(row.timeAgo || "just now"));
        tr.appendChild(tdTime);

        var tdType = document.createElement("td");
        var pill = makeEl("span", "status-pill " + (row.pillClass || "ignored"), row.typeLabel || row.type || "");
        tdType.appendChild(pill);
        tr.appendChild(tdType);

        var tdPath = document.createElement("td");
        tdPath.appendChild(makeBdi(row.path || "/"));
        tr.appendChild(tdPath);

        var tdCtry = document.createElement("td");
        if (row.countryName) {
          tdCtry.appendChild(document.createTextNode(row.countryName));
          if (row.country) {
            tdCtry.appendChild(document.createTextNode(" ("));
            tdCtry.appendChild(makeBdi(row.country));
            tdCtry.appendChild(document.createTextNode(")"));
          }
        } else {
          tdCtry.textContent = "-";
        }
        tr.appendChild(tdCtry);

        var tdClient = document.createElement("td");
        tdClient.appendChild(makeBdi(row.client || ""));
        tr.appendChild(tdClient);

        tbody.appendChild(tr);
      }
    }

    function setBdiText(id, val) {
      var el = document.getElementById(id);
      if (!el) return;
      clearChildren(el);
      el.appendChild(makeBdi(formatInt(val)));
    }

    function pollRealtime() {
      if (rtPaused || !rtPollURL || !window.fetch) return;
      window.fetch(rtPollURL, {
        headers: { "Accept": "application/json" },
        credentials: "same-origin"
      }).then(function (resp) {
        if (!resp.ok) return null;
        return resp.json();
      }).then(function (data) {
        if (!data || rtPaused) return;
        setBdiText("realtimeActiveCount", data.active);
        if (data.totals) {
          setBdiText("realtimeTotalViews", data.totals.views);
          setBdiText("realtimeTotalVisitors", data.totals.visitors);
          setBdiText("realtimeTotalEvents", data.totals.events);
          setBdiText("realtimeTotalCountries", data.totals.countries);
        }
        if (data.series && data.series.visitors) {
          updateSparklineSVG(data.series.visitors);
        }
        renderRealtimeTopTable("realtimeTopPages", data.topPages, false);
        renderRealtimeTopTable("realtimeTopReferrers", data.topReferrers, true);
        renderRealtimeTopTable("realtimeTopCountries", data.topCountries, false);
        renderRealtimeFeed(data.feed);
      }).catch(function () {
        /* Ignore transient network polling errors */
      });
    }

    if (rtPollURL) {
      window.setInterval(pollRealtime, 10000);
    }
  }

  /* 12. Funnel Builder Add/Remove Step Rows */
  var funnelStepsList = document.getElementById("funnelStepsList");
  var addFunnelStepBtn = document.getElementById("addFunnelStepBtn");
  if (funnelStepsList && addFunnelStepBtn) {
    function syncFunnelStepControls() {
      var rows = funnelStepsList.querySelectorAll(".funnel-step-builder-row");
      addFunnelStepBtn.disabled = rows.length >= 8;
      for (var i = 0; i < rows.length; i++) {
        var numId = "funnelStepNum-" + i;
        var idxBadge = rows[i].querySelector(".funnel-step-num");
        if (idxBadge) {
          idxBadge.id = numId;
          var bdi = idxBadge.querySelector("bdi");
          if (bdi) {
            bdi.textContent = String(i + 1);
          } else {
            idxBadge.textContent = String(i + 1);
          }
        }
        var sel = rows[i].querySelector("select[name='stepType']");
        if (sel) {
          sel.id = "funnelStepType-" + i;
          sel.setAttribute("aria-labelledby", numId + " funnelStepTypeLabel");
        }
        var input = rows[i].querySelector("input[name='stepValue']");
        if (input) {
          input.id = "funnelStepValue-" + i;
          input.setAttribute("aria-labelledby", numId + " funnelStepValueLabel");
        }
        var rmBtn = rows[i].querySelector("[data-remove-funnel-step]");
        if (rmBtn) {
          rmBtn.disabled = rows.length <= 2;
          rmBtn.setAttribute("aria-labelledby", numId + " funnelStepDeleteLabel");
        }
      }
    }

    addFunnelStepBtn.addEventListener("click", function () {
      var rows = funnelStepsList.querySelectorAll(".funnel-step-builder-row");
      if (rows.length >= 8 || rows.length === 0) return;
      var clone = rows[rows.length - 1].cloneNode(true);
      var input = clone.querySelector("input[name='stepValue']");
      if (input) {
        input.value = "";
        input.removeAttribute("required");
      }
      var sel = clone.querySelector("select[name='stepType']");
      if (sel) sel.selectedIndex = 0;
      funnelStepsList.appendChild(clone);
      syncFunnelStepControls();
      if (input) input.focus();
    });

    funnelStepsList.addEventListener("click", function (e) {
      var rmBtn = e.target.closest("[data-remove-funnel-step]");
      if (!rmBtn) return;
      var rows = funnelStepsList.querySelectorAll(".funnel-step-builder-row");
      if (rows.length <= 2) return;
      var row = rmBtn.closest(".funnel-step-builder-row");
      if (row) {
        funnelStepsList.removeChild(row);
        syncFunnelStepControls();
      }
    });

    syncFunnelStepControls();
  }

  /* 13. Weekly Activity Heatmap Roving Tabindex & Keyboard Navigation */
  var heatmapSvgs = document.querySelectorAll(".heatmap-svg");
  for (var hm = 0; hm < heatmapSvgs.length; hm++) {
    (function (svg) {
      var cells = svg.querySelectorAll(".heatmap-cell");
      if (!cells.length) return;

      var grid = {};
      var activeCell = cells[0];
      for (var i = 0; i < cells.length; i++) {
        var cell = cells[i];
        var d = parseInt(cell.getAttribute("data-day"), 10);
        var h = parseInt(cell.getAttribute("data-hour"), 10);
        if (!isNaN(d) && !isNaN(h)) {
          grid[d + ":" + h] = cell;
        }
        if (cell.classList.contains("active")) {
          activeCell = cell;
        }
      }

      for (var j = 0; j < cells.length; j++) {
        cells[j].setAttribute("tabindex", cells[j] === activeCell ? "0" : "-1");
      }

      svg.addEventListener("focusin", function (e) {
        var target = e.target && e.target.closest ? e.target.closest(".heatmap-cell") : null;
        if (!target || !svg.contains(target)) return;
        for (var k = 0; k < cells.length; k++) {
          cells[k].setAttribute("tabindex", cells[k] === target ? "0" : "-1");
        }
      });

      svg.addEventListener("keydown", function (e) {
        var target = e.target && e.target.closest ? e.target.closest(".heatmap-cell") : null;
        if (!target || !svg.contains(target)) return;

        var day = parseInt(target.getAttribute("data-day"), 10);
        var hour = parseInt(target.getAttribute("data-hour"), 10);
        if (isNaN(day) || isNaN(hour)) return;

        var nextDay = day;
        var nextHour = hour;
        if (e.key === "ArrowRight") {
          nextHour = (hour + 1) % 24;
        } else if (e.key === "ArrowLeft") {
          nextHour = (hour + 23) % 24;
        } else if (e.key === "ArrowDown") {
          nextDay = (day + 1) % 7;
        } else if (e.key === "ArrowUp") {
          nextDay = (day + 6) % 7;
        } else if (e.key === "Home") {
          nextHour = 0;
        } else if (e.key === "End") {
          nextHour = 23;
        } else {
          return;
        }

        e.preventDefault();
        var nextCell = grid[nextDay + ":" + nextHour];
        if (nextCell && nextCell !== target) {
          target.setAttribute("tabindex", "-1");
          nextCell.setAttribute("tabindex", "0");
          nextCell.focus();
        }
      });
    })(heatmapSvgs[hm]);
  }

  /* 14. Sandboxed Session Replay Player Controller */
  var replayRoot = document.getElementById("replayPlayerRoot");
  var replayDataEl = document.getElementById("replayEventsData");
  var replayFrame = document.getElementById("replayViewportFrame");
  if (replayRoot && replayDataEl && replayFrame) {
    replayFrame.setAttribute("sandbox", "");
    replayFrame.setAttribute("referrerpolicy", "no-referrer");
    var replayEvents = [];
    try {
      var parsedReplay = JSON.parse(replayDataEl.textContent || "[]");
      if (Array.isArray(parsedReplay)) replayEvents = parsedReplay;
    } catch (_) {
      replayEvents = [];
    }

    var playBtn = document.getElementById("replayPlayPauseBtn");
    var timelineRange = document.getElementById("replayTimelineRange");
    var counterEl = document.getElementById("replayEventCounter");
    var metaEl = document.getElementById("replayCurrentEventMeta");
    var speedBtns = replayRoot.querySelectorAll(".replay-speed-btn");

    var currentIdx = 0;
    var playing = false;
    var speed = 1;
    var timerId = null;

    var VOID_TAGS = {
      area: true, br: true, col: true, hr: true, img: true,
      input: true, link: true, source: true, track: true, wbr: true
    };
    var BLOCKED_TAGS = {
      script: true, noscript: true, iframe: true, frame: true, frameset: true,
      object: true, embed: true, applet: true, base: true, link: true, meta: true, foreignobject: true
    };
    var MEDIA_TAGS = {
      img: true, video: true, audio: true, source: true, track: true
    };
    var REPLAY_CSP_META = '<meta http-equiv="Content-Security-Policy" content="default-src \'none\'; style-src \'unsafe-inline\'; img-src data:">';
    var URL_ATTRS = {
      href: true, src: true, action: true, formaction: true,
      "xlink:href": true, poster: true, data: true, srcset: true
    };

    function escapeHTMLText(s) {
      return String(s)
        .replace(/&/g, "&amp;")
        .replace(/</g, "&lt;")
        .replace(/>/g, "&gt;");
    }

    function escapeHTMLAttr(s) {
      return escapeHTMLText(s)
        .replace(/"/g, "&quot;")
        .replace(/'/g, "&#39;");
    }

    function isSafeURLAttr(val) {
      var clean = String(val || "").replace(/[\u0000-\u0020]+/g, "").toLowerCase();
      if (clean.indexOf("javascript:") === 0 || clean.indexOf("vbscript:") === 0 || clean.indexOf("data:text/html") === 0) {
        return false;
      }
      return true;
    }

    function isSafeDataMediaURL(val) {
      var clean = String(val || "").replace(/[\u0000-\u0020]+/g, "").toLowerCase();
      return clean.indexOf("data:") === 0 && clean.indexOf("data:text/html") !== 0;
    }

    function isSafeSrcset(val) {
      var str = String(val || "").trim();
      if (!str || /https?:|\/\//i.test(str)) return false;
      return isSafeDataMediaURL(str);
    }

    function isAllowedAttr(tag, k, val) {
      if (!k || k.indexOf("on") === 0 || k === "srcdoc" || k === "ping") return false;
      if (URL_ATTRS[k] && !isSafeURLAttr(val)) return false;
      if (k === "src" || k === "poster" || (MEDIA_TAGS[tag] && k === "href")) {
        return isSafeDataMediaURL(val);
      }
      if (k === "srcset" || (MEDIA_TAGS[tag] && k === "imagesrcset")) {
        return isSafeSrcset(val);
      }
      return true;
    }

    function sanitizeCSS(cssText) {
      var out = String(cssText || "");
      out = out.replace(/@import\b(?:"[^"]*"|'[^']*'|\([^)]*\)|[^;{}])*?(?:;|(?=\{)|$)/gi, "");
      out = out.replace(/url\(\s*([^)]*)\)/gi, function (match, inner) {
        var unquoted = String(inner || "").trim().replace(/^['"]|['"]$/g, "");
        var clean = unquoted.replace(/[\u0000-\u0020]+/g, "").toLowerCase();
        if (clean.indexOf("data:") === 0 && clean.indexOf("data:text/html") !== 0) {
          return match;
        }
        if (clean.indexOf("#") === 0) {
          return match;
        }
        return "none";
      });
      out = out.replace(/(?:-webkit-)?image-set\(\s*([^)]*)\)/gi, function (match, inner) {
        if (/https?:|\/\//i.test(String(inner || ""))) {
          return "none";
        }
        return match;
      });
      return out;
    }

    function cloneVirtualNode(raw) {
      if (!raw || typeof raw !== "object") return null;
      if (raw.nodeType === 3) {
        return { id: raw.id || 0, nodeType: 3, text: String(raw.text || "") };
      }
      if (raw.nodeType !== 1) return null;
      var tag = String(raw.tag || "").toLowerCase().replace(/[^a-z0-9:-]/g, "");
      if (!tag || BLOCKED_TAGS[tag]) return null;
      var attrs = {};
      if (raw.attrs && typeof raw.attrs === "object") {
        var keys = Object.keys(raw.attrs);
        for (var i = 0; i < keys.length; i++) {
          var k = keys[i].toLowerCase().replace(/[^a-z0-9_:-]/g, "");
          var val = raw.attrs[keys[i]];
          if (val === null || val === undefined) continue;
          if (!isAllowedAttr(tag, k, val)) continue;
          attrs[k] = String(val);
        }
      }
      var children = [];
      if (Array.isArray(raw.children)) {
        for (var j = 0; j < raw.children.length; j++) {
          var ch = cloneVirtualNode(raw.children[j]);
          if (ch) children.push(ch);
        }
      }
      return { id: raw.id || 0, nodeType: 1, tag: tag, attrs: attrs, children: children };
    }

    function indexTree(node, nodeMap) {
      if (!node) return;
      if (node.id) nodeMap[node.id] = node;
      if (Array.isArray(node.children)) {
        for (var i = 0; i < node.children.length; i++) {
          indexTree(node.children[i], nodeMap);
        }
      }
    }

    function domElementToVirtual(el) {
      if (!el) return null;
      if (el.nodeType === 3) {
        return { id: 0, nodeType: 3, text: el.nodeValue || "" };
      }
      if (el.nodeType !== 1) return null;
      var tag = (el.tagName || "").toLowerCase();
      if (!tag || BLOCKED_TAGS[tag]) return null;
      var attrs = {};
      if (el.attributes) {
        for (var i = 0; i < el.attributes.length; i++) {
          var name = (el.attributes[i].name || "").toLowerCase();
          var val = el.attributes[i].value || "";
          if (!isAllowedAttr(tag, name, val)) continue;
          attrs[name] = val;
        }
      }
      var children = [];
      for (var c = 0; c < el.childNodes.length; c++) {
        var child = domElementToVirtual(el.childNodes[c]);
        if (child) children.push(child);
      }
      return { id: 0, nodeType: 1, tag: tag, attrs: attrs, children: children };
    }

    function serializeNodeAttrs(node) {
      var out = "";
      if (node.attrs) {
        var attrKeys = Object.keys(node.attrs);
        for (var i = 0; i < attrKeys.length; i++) {
          var k = attrKeys[i];
          var v = node.attrs[k];
          if (!isAllowedAttr(node.tag, k, v)) continue;
          if (k === "style") {
            v = sanitizeCSS(v);
          }
          out += " " + k + '="' + escapeHTMLAttr(v) + '"';
        }
      }
      return out;
    }

    function serializeVirtual(node, insideStyle) {
      if (!node) return "";
      if (node.nodeType === 3) {
        var txt = String(node.text || "");
        if (insideStyle) {
          txt = sanitizeCSS(txt);
          return txt.replace(/</g, "\\3c ");
        }
        return escapeHTMLText(txt);
      }
      if (node.nodeType !== 1 || !node.tag || BLOCKED_TAGS[node.tag]) return "";
      var out = "<" + node.tag + serializeNodeAttrs(node) + ">";
      if (VOID_TAGS[node.tag]) return out;
      if (Array.isArray(node.children)) {
        var nextInsideStyle = insideStyle || node.tag === "style";
        for (var j = 0; j < node.children.length; j++) {
          out += serializeVirtual(node.children[j], nextInsideStyle);
        }
      }
      out += "</" + node.tag + ">";
      return out;
    }

    function buildReplaySrcdoc(upToIdx) {
      var rootNode = null;
      var nodeMap = {};
      var lastClick = null;
      var scrollX = 0;
      var scrollY = 0;
      var activeEv = replayEvents[upToIdx] || null;

      for (var i = 0; i <= upToIdx && i < replayEvents.length; i++) {
        var ev = replayEvents[i];
        if (!ev || typeof ev !== "object") continue;
        if (ev.type === "snapshot") {
          nodeMap = {};
          if (ev.dom) {
            rootNode = cloneVirtualNode(ev.dom);
            indexTree(rootNode, nodeMap);
          } else if (typeof ev.html === "string" && window.DOMParser) {
            try {
              var parsedDoc = new window.DOMParser().parseFromString(ev.html, "text/html");
              if (parsedDoc && parsedDoc.documentElement) {
                rootNode = domElementToVirtual(parsedDoc.documentElement);
              }
            } catch (_) {
              rootNode = null;
            }
          }
        } else if (ev.type === "mutation") {
          if (Array.isArray(ev.removes)) {
            for (var r = 0; r < ev.removes.length; r++) {
              var rem = ev.removes[r];
              var parent = rem && rem.parentId ? nodeMap[rem.parentId] : null;
              if (parent && Array.isArray(parent.children)) {
                parent.children = parent.children.filter(function (ch) { return ch.id !== rem.id; });
              }
              if (rem && rem.id) delete nodeMap[rem.id];
            }
          }
          if (Array.isArray(ev.adds)) {
            for (var a = 0; a < ev.adds.length; a++) {
              var addOp = ev.adds[a];
              var pNode = addOp && addOp.parentId ? nodeMap[addOp.parentId] : null;
              var newNode = addOp && addOp.node ? cloneVirtualNode(addOp.node) : null;
              if (pNode && newNode && Array.isArray(pNode.children)) {
                pNode.children.push(newNode);
                indexTree(newNode, nodeMap);
              }
            }
          }
          if (Array.isArray(ev.attrs)) {
            for (var at = 0; at < ev.attrs.length; at++) {
              var attrOp = ev.attrs[at];
              var targetNode = attrOp && attrOp.id ? nodeMap[attrOp.id] : null;
              if (targetNode && targetNode.nodeType === 1 && attrOp.name) {
                var attrName = String(attrOp.name).toLowerCase().replace(/[^a-z0-9_:-]/g, "");
                if (!attrName || attrName.indexOf("on") === 0 || attrName === "srcdoc" || attrName === "ping") continue;
                if (attrOp.value === null || attrOp.value === undefined) {
                  delete targetNode.attrs[attrName];
                } else if (isAllowedAttr(targetNode.tag, attrName, attrOp.value)) {
                  targetNode.attrs[attrName] = String(attrOp.value);
                }
              }
            }
          }
          if (Array.isArray(ev.texts)) {
            for (var tx = 0; tx < ev.texts.length; tx++) {
              var textOp = ev.texts[tx];
              var tNode = textOp && textOp.id ? nodeMap[textOp.id] : null;
              if (tNode && tNode.nodeType === 3) {
                tNode.text = String(textOp.value || "");
              }
            }
          }
        } else if (ev.type === "click") {
          lastClick = { x: Number(ev.x) || 0, y: Number(ev.y) || 0, selector: ev.selector || "" };
        } else if (ev.type === "scroll") {
          scrollX = Number(ev.x) || 0;
          scrollY = Number(ev.y) || 0;
        }
      }

      var clickMarker = "";
      if (activeEv && activeEv.type === "click" && lastClick) {
        var cx = Math.max(0, Math.min(2000, Math.round(lastClick.x)));
        var cy = Math.max(0, Math.min(2000, Math.round(lastClick.y)));
        clickMarker = '<div style="position:fixed;inset-inline-start:' + cx + 'px;inset-block-start:' + cy + 'px;width:18px;height:18px;margin-inline-start:-9px;margin-block-start:-9px;border-radius:50%;border:2px solid #d4a24c;background:rgba(212,162,76,0.28);pointer-events:none;z-index:2147483647;"></div>';
      }

      var scrollDiv = (scrollY > 0 || scrollX > 0)
        ? '<div data-scroll-offset="' + scrollX + ',' + scrollY + '"></div>'
        : "";

      if (!rootNode) {
        var summaryTxt = activeEv ? (String(activeEv.type || "event") + (activeEv.url ? " " + String(activeEv.url) : "")) : (replayRoot.getAttribute("data-empty-label") || "");
        return "<!DOCTYPE html><html><head>" + REPLAY_CSP_META + "</head><body style=\"margin:1rem;font-family:system-ui,sans-serif;background:#0e1320;color:#f1f5f9;\"><p>" + escapeHTMLText(summaryTxt) + "</p>" + clickMarker + "</body></html>";
      }

      if (rootNode.tag === "html") {
        var children = Array.isArray(rootNode.children) ? rootNode.children : [];
        var headNode = null;
        var hasBody = false;
        for (var chIdx = 0; chIdx < children.length; chIdx++) {
          if (children[chIdx] && children[chIdx].nodeType === 1) {
            if (!headNode && children[chIdx].tag === "head") headNode = children[chIdx];
            if (children[chIdx].tag === "body") hasBody = true;
          }
        }
        var htmlOut = "<html" + serializeNodeAttrs(rootNode) + ">";
        if (headNode) {
          htmlOut += "<head" + serializeNodeAttrs(headNode) + ">" + REPLAY_CSP_META;
          if (Array.isArray(headNode.children)) {
            for (var hc = 0; hc < headNode.children.length; hc++) {
              htmlOut += serializeVirtual(headNode.children[hc], false);
            }
          }
          htmlOut += "</head>";
        } else {
          htmlOut += "<head>" + REPLAY_CSP_META + "</head>";
        }
        var injectedBody = false;
        for (var cIdx = 0; cIdx < children.length; cIdx++) {
          var ch = children[cIdx];
          if (!ch || ch === headNode) continue;
          if (!injectedBody && ch.nodeType === 1 && ch.tag === "body") {
            injectedBody = true;
            htmlOut += "<body" + serializeNodeAttrs(ch) + ">" + scrollDiv;
            if (Array.isArray(ch.children)) {
              for (var bc = 0; bc < ch.children.length; bc++) {
                htmlOut += serializeVirtual(ch.children[bc], false);
              }
            }
            htmlOut += clickMarker + "</body>";
            continue;
          }
          htmlOut += serializeVirtual(ch, false);
        }
        if (!hasBody && (scrollDiv || clickMarker)) {
          htmlOut += "<body>" + scrollDiv + clickMarker + "</body>";
        }
        htmlOut += "</html>";
        return "<!DOCTYPE html>" + htmlOut;
      }

      if (rootNode.tag === "body") {
        var bodyOut = "<body" + serializeNodeAttrs(rootNode) + ">" + scrollDiv;
        if (Array.isArray(rootNode.children)) {
          for (var bIdx = 0; bIdx < rootNode.children.length; bIdx++) {
            bodyOut += serializeVirtual(rootNode.children[bIdx], false);
          }
        }
        bodyOut += clickMarker + "</body>";
        return "<!DOCTYPE html><html><head>" + REPLAY_CSP_META + "</head>" + bodyOut + "</html>";
      }

      return "<!DOCTYPE html><html><head>" + REPLAY_CSP_META + "</head><body>" + scrollDiv + serializeVirtual(rootNode, false) + clickMarker + "</body></html>";
    }

    function renderReplayStep(idx) {
      if (!replayEvents.length) {
        replayFrame.setAttribute("sandbox", "");
        replayFrame.setAttribute("referrerpolicy", "no-referrer");
        replayFrame.setAttribute("srcdoc", buildReplaySrcdoc(0));
        return;
      }
      if (idx < 0) idx = 0;
      if (idx >= replayEvents.length) idx = replayEvents.length - 1;
      currentIdx = idx;

      if (timelineRange) {
        timelineRange.value = String(currentIdx);
      }
      if (counterEl) {
        clearChildren(counterEl);
        counterEl.appendChild(makeBdi((currentIdx + 1) + " / " + replayEvents.length));
      }
      if (metaEl) {
        var ev = replayEvents[currentIdx] || {};
        var metaText = String(ev.type || "event");
        if (ev.selector) metaText += " · " + String(ev.selector);
        else if (ev.url) metaText += " · " + String(ev.url);
        clearChildren(metaEl);
        metaEl.appendChild(makeBdi(metaText));
      }
      replayFrame.setAttribute("sandbox", "");
      replayFrame.setAttribute("referrerpolicy", "no-referrer");
      replayFrame.setAttribute("srcdoc", buildReplaySrcdoc(currentIdx));
    }

    function stopPlayback() {
      playing = false;
      if (timerId) {
        window.clearTimeout(timerId);
        timerId = null;
      }
      if (playBtn) {
        playBtn.textContent = replayRoot.getAttribute("data-play-label") || "Play";
      }
    }

    function scheduleNextStep() {
      if (!playing || !replayEvents.length) return;
      if (currentIdx >= replayEvents.length - 1) {
        stopPlayback();
        return;
      }
      var curr = replayEvents[currentIdx] || {};
      var next = replayEvents[currentIdx + 1] || {};
      var delta = 450;
      if (curr.timestamp && next.timestamp && next.timestamp > curr.timestamp) {
        delta = Math.min(2000, Math.max(80, next.timestamp - curr.timestamp));
      }
      var delay = Math.max(60, Math.round(delta / speed));
      timerId = window.setTimeout(function () {
        if (!playing) return;
        renderReplayStep(currentIdx + 1);
        scheduleNextStep();
      }, delay);
    }

    if (playBtn) {
      playBtn.addEventListener("click", function () {
        if (!replayEvents.length) return;
        if (playing) {
          stopPlayback();
          return;
        }
        if (currentIdx >= replayEvents.length - 1) {
          renderReplayStep(0);
        }
        playing = true;
        playBtn.textContent = replayRoot.getAttribute("data-pause-label") || "Pause";
        scheduleNextStep();
      });
    }

    if (timelineRange) {
      timelineRange.addEventListener("input", function () {
        stopPlayback();
        renderReplayStep(parseInt(timelineRange.value, 10) || 0);
      });
    }

    for (var sb = 0; sb < speedBtns.length; sb++) {
      (function (btn) {
        btn.addEventListener("click", function () {
          var nextSpeed = parseInt(btn.getAttribute("data-replay-speed"), 10) || 1;
          speed = nextSpeed;
          for (var j = 0; j < speedBtns.length; j++) {
            speedBtns[j].setAttribute("aria-pressed", speedBtns[j] === btn ? "true" : "false");
          }
        });
      })(speedBtns[sb]);
    }

    renderReplayStep(0);
  }

  /* 12. Team Member Invite Autocomplete */
  var memberAutocompleteRoot = document.querySelector ? document.querySelector(".member-autocomplete[data-member-search-url]") : null;
  var memberQueryInput = document.getElementById("teamMemberQuery");
  var memberUserIdInput = document.getElementById("teamMemberUserId");
  var memberListbox = document.getElementById("teamMemberListbox");

  if (memberAutocompleteRoot && memberQueryInput && memberUserIdInput && memberListbox) {
    var memberSearchURL = memberAutocompleteRoot.getAttribute("data-member-search-url") || "";
    var memberEmptyLabel = memberAutocompleteRoot.getAttribute("data-empty-label") || "No matching users found";
    var memberLoadingLabel = memberAutocompleteRoot.getAttribute("data-loading-label") || "Searching...";
    var memberErrorLabel = memberAutocompleteRoot.getAttribute("data-error-label") || "Try again";
    var memberCandidates = [];
    var activeMemberIdx = -1;
    var memberDebounceId = 0;
    var memberReqSeq = 0;

    function formatCandidateDisplay(u) {
      if (u.displayName && u.email) return u.displayName + " (" + u.email + ")";
      if (u.displayName && u.username) return u.displayName + " (@" + u.username + ")";
      if (u.email) return u.email;
      return u.username || u.id || "";
    }

    function closeMemberList() {
      memberListbox.hidden = true;
      clearChildren(memberListbox);
      memberCandidates = [];
      activeMemberIdx = -1;
      memberQueryInput.setAttribute("aria-expanded", "false");
      memberQueryInput.setAttribute("aria-activedescendant", "");
    }

    function updateMemberHighlight() {
      var btns = memberListbox.querySelectorAll(".member-option-btn");
      for (var i = 0; i < btns.length; i++) {
        var isActive = i === activeMemberIdx;
        btns[i].classList.toggle("kbd-active", isActive);
        btns[i].setAttribute("aria-selected", isActive ? "true" : "false");
      }
      if (activeMemberIdx >= 0 && activeMemberIdx < btns.length) {
        memberQueryInput.setAttribute("aria-activedescendant", btns[activeMemberIdx].id || "");
        if (btns[activeMemberIdx].scrollIntoView) {
          btns[activeMemberIdx].scrollIntoView({ block: "nearest" });
        }
      } else {
        memberQueryInput.setAttribute("aria-activedescendant", "");
      }
    }

    function selectMemberCandidate(u) {
      if (!u) return;
      memberUserIdInput.value = u.id || "";
      memberQueryInput.value = formatCandidateDisplay(u);
      closeMemberList();
    }

    function showMemberStatus(text) {
      clearChildren(memberListbox);
      memberCandidates = [];
      activeMemberIdx = -1;
      memberListbox.appendChild(makeEl("div", "member-autocomplete-status", text));
      memberListbox.hidden = false;
      memberQueryInput.setAttribute("aria-expanded", "true");
      memberQueryInput.setAttribute("aria-activedescendant", "");
    }

    function renderMemberList(users) {
      clearChildren(memberListbox);
      memberCandidates = Array.isArray(users) ? users : [];
      if (!memberCandidates.length) {
        showMemberStatus(memberEmptyLabel);
        return;
      }
      activeMemberIdx = 0;
      for (var i = 0; i < memberCandidates.length; i++) {
        (function (idx, u) {
          var btn = makeEl("button", "member-option-btn");
          btn.type = "button";
          btn.id = "teamMemberOption-" + idx;
          btn.setAttribute("role", "option");
          btn.setAttribute("aria-selected", idx === 0 ? "true" : "false");

          var primary = u.displayName || u.username || u.email || u.id || "";
          btn.appendChild(makeEl("span", "member-option-primary", primary));

          var meta = makeEl("span", "member-option-meta");
          if (u.username) {
            meta.appendChild(makeBdi("@" + u.username));
          }
          if (u.username && u.email) {
            meta.appendChild(document.createTextNode(" · "));
          }
          if (u.email) {
            meta.appendChild(makeBdi(u.email));
          }
          if (meta.childNodes && meta.childNodes.length > 0) {
            btn.appendChild(meta);
          }

          btn.addEventListener("mousedown", function (e) {
            e.preventDefault();
          });
          btn.addEventListener("click", function () {
            selectMemberCandidate(u);
          });
          memberListbox.appendChild(btn);
        })(i, memberCandidates[i]);
      }
      memberListbox.hidden = false;
      memberQueryInput.setAttribute("aria-expanded", "true");
      updateMemberHighlight();
    }

    function fetchMemberCandidates(q) {
      if (!memberSearchURL || !window.fetch) return;
      var seq = ++memberReqSeq;
      if (memberListbox.hidden) {
        showMemberStatus(memberLoadingLabel);
      }
      var sep = memberSearchURL.indexOf("?") === -1 ? "?" : "&";
      var url = memberSearchURL + sep + "q=" + encodeURIComponent(q || "") + "&limit=10";
      window.fetch(url, {
        headers: { "Accept": "application/json" },
        credentials: "same-origin"
      }).then(function (resp) {
        return resp && resp.ok ? resp.json() : null;
      }).then(function (data) {
        if (seq !== memberReqSeq) return;
        if (!data) {
          showMemberStatus(memberErrorLabel);
          return;
        }
        renderMemberList(data.users);
      }).catch(function () {
        if (seq === memberReqSeq) {
          showMemberStatus(memberErrorLabel);
        }
      });
    }

    function openMembersIfClosed() {
      if (memberListbox.hidden && !memberUserIdInput.value) {
        fetchMemberCandidates(memberQueryInput.value.trim());
      }
    }

    memberQueryInput.addEventListener("focus", openMembersIfClosed);
    memberQueryInput.addEventListener("click", openMembersIfClosed);

    memberQueryInput.addEventListener("input", function () {
      memberUserIdInput.value = "";
      if (memberDebounceId) {
        window.clearTimeout(memberDebounceId);
      }
      var q = memberQueryInput.value.trim();
      memberDebounceId = window.setTimeout(function () {
        fetchMemberCandidates(q);
      }, 150);
    });

    memberQueryInput.addEventListener("keydown", function (e) {
      if (e.key === "ArrowDown") {
        e.preventDefault();
        if (memberListbox.hidden) {
          fetchMemberCandidates(memberQueryInput.value.trim());
        } else if (memberCandidates.length) {
          activeMemberIdx = (activeMemberIdx + 1) % memberCandidates.length;
          updateMemberHighlight();
        }
      } else if (e.key === "ArrowUp") {
        if (!memberListbox.hidden && memberCandidates.length) {
          e.preventDefault();
          activeMemberIdx = activeMemberIdx <= 0 ? memberCandidates.length - 1 : activeMemberIdx - 1;
          updateMemberHighlight();
        }
      } else if (e.key === "Enter") {
        if (!memberListbox.hidden && activeMemberIdx >= 0 && activeMemberIdx < memberCandidates.length) {
          e.preventDefault();
          selectMemberCandidate(memberCandidates[activeMemberIdx]);
        }
      } else if (e.key === "Escape") {
        if (!memberListbox.hidden) {
          e.preventDefault();
          closeMemberList();
        }
      } else if (e.key === "Tab") {
        closeMemberList();
      }
    });

    document.addEventListener("click", function (e) {
      if (memberAutocompleteRoot && !memberAutocompleteRoot.contains(e.target)) {
        closeMemberList();
      }
    });
  }
})();
