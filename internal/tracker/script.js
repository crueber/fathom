(function (window) {
  'use strict';

  const document = window.document;
  const location = window.location;
  const navigator = window.navigator;
  const history = window.history;
  const top = window.top;

  const currentScript = document.currentScript;
  const globalCfg =
    window.fathomConfig && typeof window.fathomConfig === 'object' ? window.fathomConfig : {};

  if (!currentScript && !globalCfg.websiteId) return;

  const toCamel = key => key.replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());

  const readSetting = key => {
    if (currentScript && typeof currentScript.getAttribute === 'function') {
      const attrVal = currentScript.getAttribute('data-' + key);
      if (attrVal != null) return attrVal;
    }
    const cfgVal = globalCfg[toCamel(key)];
    if (cfgVal == null || typeof cfgVal === 'function') return null;
    return Array.isArray(cfgVal) ? cfgVal.join(',') : String(cfgVal);
  };

  const websiteId = (readSetting('website-id') || '').trim();
  if (!websiteId) return;

  const hostUrl = (readSetting('host-url') || '').trim();
  const initialDistinctId = (readSetting('distinct-id') || '').trim();
  const tag = readSetting('tag') || '';
  const staticSalt = readSetting('salt') || '';
  const saltRotation = (readSetting('salt-rotation') || '').trim().toLowerCase();
  const autoTrack = readSetting('auto-track') !== 'false';
  const autoPageview = readSetting('auto-pageview') !== 'false';
  const respectDnt = readSetting('do-not-track') === 'true';
  const excludeSearch = readSetting('exclude-search') === 'true';
  const excludeHash = readSetting('exclude-hash') === 'true';
  const domainsRaw = (readSetting('domains') || '').trim();
  const allowedDomains = domainsRaw
    ? domainsRaw
        .split(',')
        .map(d => d.trim())
        .filter(Boolean)
    : [];
  const fetchCredentials = readSetting('fetch-credentials') || 'omit';
  const enablePerformance = readSetting('performance') === 'true';
  const beforeSendAttr =
    currentScript && typeof currentScript.getAttribute === 'function'
      ? (currentScript.getAttribute('data-before-send') || '').trim()
      : '';

  const resolveEndpoint = () => {
    let base = '';
    if (hostUrl) {
      base = hostUrl;
    } else if (currentScript && currentScript.src) {
      try {
        const parsed = new URL(currentScript.src, location.href);
        if (parsed.origin && parsed.origin !== 'null') {
          base = parsed.origin;
        }
      } catch {
        /* fallback below */
      }
      if (!base) {
        base = currentScript.src.split('/').slice(0, -1).join('/');
      }
    }
    return base.replace(/\/$/, '') + '__COLLECT_API_ENDPOINT__';
  };

  const collectEndpoint = resolveEndpoint();

  const readStorage = key => {
    try {
      if (location.href && location.href.startsWith('data:')) return null;
      const store = window.localStorage;
      return store && typeof store.getItem === 'function' ? store.getItem(key) : null;
    } catch {
      return null;
    }
  };

  const isDntActive = () => {
    const val = window.doNotTrack || (navigator && (navigator.doNotTrack || navigator.msDoNotTrack));
    return val === 1 || val === '1' || val === 'yes';
  };

  let serverDisabled = false;

  const isOptedOut = () => {
    if (serverDisabled || !websiteId) return true;
    if (readStorage('fathom.disabled')) return true;
    if (window.name === 'fathom.disabled' && top !== window) return true;
    if (domainsRaw && !allowedDomains.includes(location.hostname)) return true;
    if (respectDnt && isDntActive()) return true;
    return false;
  };

  const normalizeUrl = (raw, baseHref) => {
    if (!raw) return '';
    try {
      const parsed = new URL(raw, baseHref || location.href);
      if (excludeSearch) parsed.search = '';
      if (excludeHash) parsed.hash = '';
      return parsed.href;
    } catch {
      let out = String(raw);
      if (excludeHash) {
        const hashIdx = out.indexOf('#');
        if (hashIdx >= 0) out = out.slice(0, hashIdx);
      }
      if (excludeSearch) {
        const qIdx = out.indexOf('?');
        if (qIdx >= 0) {
          const hashIdx = out.indexOf('#', qIdx);
          out = hashIdx >= 0 ? out.slice(0, qIdx) + out.slice(hashIdx) : out.slice(0, qIdx);
        }
      }
      return out;
    }
  };

  const formatReferrer = raw => {
    const normalized = normalizeUrl(raw);
    if (!normalized) return '';
    const origin = location.origin;
    if (origin && origin !== 'null') {
      if (normalized === origin || normalized.startsWith(origin + '/')) {
        return normalized.slice(origin.length);
      }
    }
    return normalized;
  };

  const ROTATION_SLICE = {
    hourly: 13,
    daily: 10,
    weekly: 10,
    monthly: 7,
  };

  const computeSalt = () => {
    let rotated = '';
    const sliceLen = ROTATION_SLICE[saltRotation];
    if (sliceLen) {
      const d = new Date();
      if (saltRotation === 'weekly') {
        d.setUTCDate(d.getUTCDate() - d.getUTCDay());
      }
      rotated = d.toISOString().slice(0, sliceLen);
    }
    if (staticSalt && rotated) return staticSalt + ':' + rotated;
    return staticSalt || rotated;
  };

  let sessionCache = '';
  let distinctId = initialDistinctId;
  let lastLocationHref = location.href;
  let currentRawHref = location.href;
  let activeUrl = normalizeUrl(location.href);
  let activeReferrer = document.referrer || '';

  const getCurrentUrl = () => {
    if (location.href !== lastLocationHref) {
      lastLocationHref = location.href;
      currentRawHref = location.href;
      activeUrl = normalizeUrl(location.href);
    }
    return activeUrl;
  };

  const buildBasePayload = () => {
    const payload = {
      website: websiteId,
      hostname: location.hostname || '',
      screen: window.screen ? window.screen.width + 'x' + window.screen.height : '',
      language: (navigator && navigator.language) || '',
      title: document.title || '',
      url: getCurrentUrl(),
    };
    const ref = formatReferrer(activeReferrer);
    if (ref) payload.referrer = ref;
    if (tag) payload.tag = tag;
    if (distinctId) payload.id = distinctId;
    const salt = computeSalt();
    if (salt) payload.salt = salt;
    return payload;
  };

  const resolveBeforeSend = () => {
    if (beforeSendAttr) {
      return typeof window[beforeSendAttr] === 'function' ? window[beforeSendAttr] : null;
    }
    if (typeof globalCfg.beforeSend === 'function') {
      return globalCfg.beforeSend;
    }
    if (
      typeof globalCfg.beforeSend === 'string' &&
      typeof window[globalCfg.beforeSend] === 'function'
    ) {
      return window[globalCfg.beforeSend];
    }
    return null;
  };

  const sendPayload = (type, payload) => {
    if (isOptedOut() || typeof window.fetch !== 'function') return Promise.resolve();
    const headers = {
      'Content-Type': 'application/json',
      'x-fathom-website-id': websiteId,
      'x-fathom-hostname': location.hostname || '',
    };
    if (sessionCache) {
      headers['x-fathom-cache'] = sessionCache;
    }
    try {
      return Promise.resolve(
        window.fetch(collectEndpoint, {
          method: 'POST',
          keepalive: true,
          credentials: fetchCredentials,
          headers,
          body: JSON.stringify({ type, payload }),
        }),
      )
        .then(res => (res && typeof res.json === 'function' ? res.json().catch(() => null) : null))
        .then(data => {
          if (data && typeof data.cache === 'string') {
            sessionCache = data.cache;
          }
          if (data && data.disabled) {
            serverDisabled = true;
          }
          return data;
        })
        .catch(() => undefined);
    } catch {
      return Promise.resolve();
    }
  };

  const dispatch = (type, payload) => {
    if (isOptedOut()) return Promise.resolve();
    const hook = resolveBeforeSend();
    if (!hook) {
      return sendPayload(type, payload);
    }
    let result;
    try {
      result = hook(type, payload);
    } catch {
      return Promise.resolve();
    }
    if (result && typeof result.then === 'function') {
      return result.then(
        resolved => {
          if (!resolved) return undefined;
          return sendPayload(type, typeof resolved === 'object' ? resolved : payload);
        },
        () => undefined,
      );
    }
    if (!result) return Promise.resolve();
    return sendPayload(type, typeof result === 'object' ? result : payload);
  };

  const track = (target, eventData) => {
    if (typeof target === 'function') {
      const built = target(buildBasePayload());
      return built ? dispatch('event', built) : Promise.resolve();
    }
    if (target && typeof target === 'object') {
      return dispatch('event', Object.assign({}, target));
    }
    const payload = buildBasePayload();
    if (typeof target === 'string' && target) {
      payload.name = target;
      if (eventData !== undefined) {
        payload.data = eventData;
      }
    }
    return dispatch('event', payload);
  };

  const identify = (idOrObj, data) => {
    const nextId = typeof idOrObj === 'string' ? idOrObj : idOrObj && idOrObj.id;
    if (typeof nextId === 'string' && nextId) {
      distinctId = nextId;
    }
    const payload = buildBasePayload();
    if (typeof idOrObj === 'string') {
      payload.id = idOrObj;
      if (data !== undefined) {
        payload.data = data;
      }
    } else if (idOrObj && typeof idOrObj === 'object') {
      payload.data = idOrObj;
    }
    return dispatch('identify', payload);
  };

  const getSession = () => ({
    cache: sessionCache,
    website: websiteId,
  });

  if (!window.fathom) {
    window.fathom = {
      track,
      identify,
      getSession,
    };
  }

  /* Declarative click tracking */

  const EVENT_ATTR = 'data-fathom-event';
  const EVENT_PROP_PREFIX = 'data-fathom-event-';

  const findAncestor = (start, predicate) => {
    let cur = start;
    while (cur) {
      if (predicate(cur)) return cur;
      cur = cur.parentElement || null;
    }
    return null;
  };

  const extractEventProps = el => {
    const props = {};
    let hasProps = false;
    if (typeof el.getAttributeNames === 'function') {
      for (const name of el.getAttributeNames()) {
        if (name.startsWith(EVENT_PROP_PREFIX)) {
          props[name.slice(EVENT_PROP_PREFIX.length)] = el.getAttribute(name);
          hasProps = true;
        }
      }
    } else if (el.attributes) {
      for (let i = 0; i < el.attributes.length; i += 1) {
        const attrItem = el.attributes[i];
        if (attrItem && attrItem.name && attrItem.name.startsWith(EVENT_PROP_PREFIX)) {
          props[attrItem.name.slice(EVENT_PROP_PREFIX.length)] = attrItem.value;
          hasProps = true;
        }
      }
    }
    return hasProps ? props : undefined;
  };

  const attachClickListener = () => {
    if (typeof document.addEventListener !== 'function') return;
    document.addEventListener(
      'click',
      e => {
        if (!e || isOptedOut()) return;
        const eventEl = findAncestor(
          e.target,
          node => typeof node.getAttribute === 'function' && node.getAttribute(EVENT_ATTR),
        );
        if (!eventEl) return;
        const eventName = eventEl.getAttribute(EVENT_ATTR);
        if (!eventName) return;

        const props = extractEventProps(eventEl);
        const anchor = findAncestor(
          eventEl,
          node =>
            node.tagName &&
            String(node.tagName).toLowerCase() === 'a' &&
            typeof node.getAttribute === 'function' &&
            node.getAttribute('href'),
        );
        const href = anchor ? anchor.getAttribute('href') : null;
        const isBlank =
          anchor && String(anchor.getAttribute('target') || '').toLowerCase() === '_blank';
        const hasModifier = Boolean(e.ctrlKey || e.shiftKey || e.metaKey || e.button === 1);

        if (href && !isBlank && !hasModifier) {
          if (typeof e.preventDefault === 'function') {
            e.preventDefault();
          }
          const navigate = () => {
            location.href = href;
          };
          Promise.resolve(track(eventName, props)).then(navigate, navigate);
        } else {
          track(eventName, props);
        }
      },
      true,
    );
  };

  /* Core Web Vitals (data-performance="true") */

  const perfClock = () =>
    window.performance && typeof window.performance.now === 'function'
      ? window.performance.now()
      : Date.now();

  let pageStartAt = perfClock();
  let vitalsFlushed = false;
  let vitalsTimer = null;
  const activeObservers = [];
  const vitals = {
    ttfb: null,
    fcp: null,
    lcp: null,
    cls: null,
    inp: null,
  };
  let clsSessionValue = 0;
  let clsSessionEntries = [];
  let clsMax = 0;
  const inpByInteraction = new Map();
  const inpStandalone = [];

  const resetVitalsState = () => {
    pageStartAt = perfClock();
    vitalsFlushed = false;
    vitals.ttfb = null;
    vitals.fcp = null;
    vitals.lcp = null;
    vitals.cls = null;
    vitals.inp = null;
    clsSessionValue = 0;
    clsSessionEntries = [];
    clsMax = 0;
    inpByInteraction.clear();
    inpStandalone.length = 0;
  };

  const computeInp = () => {
    const values = [];
    inpByInteraction.forEach(val => values.push(val));
    for (let i = 0; i < inpStandalone.length; i += 1) {
      values.push(inpStandalone[i]);
    }
    if (!values.length) return null;
    values.sort((a, b) => a - b);
    const idx = Math.min(values.length - 1, Math.floor(values.length * 0.98));
    return values[idx];
  };

  const collectFallbackVitals = () => {
    const perf = window.performance;
    if (!perf || typeof perf.getEntriesByType !== 'function') return;
    if (vitals.ttfb == null) {
      const navEntries = perf.getEntriesByType('navigation') || [];
      const nav = navEntries[0];
      if (nav && typeof nav.responseStart === 'number') {
        vitals.ttfb = Math.max(0, nav.responseStart - (nav.activationStart || 0));
      }
    }
    if (vitals.fcp == null) {
      const paintEntries = perf.getEntriesByType('paint') || [];
      for (let i = 0; i < paintEntries.length; i += 1) {
        if (paintEntries[i] && paintEntries[i].name === 'first-contentful-paint') {
          vitals.fcp = paintEntries[i].startTime;
          break;
        }
      }
    }
    if (vitals.lcp == null) {
      const lcpEntries = perf.getEntriesByType('largest-contentful-paint') || [];
      if (lcpEntries.length) {
        const last = lcpEntries[lcpEntries.length - 1];
        if (last && typeof last.startTime === 'number') {
          vitals.lcp = last.startTime;
        }
      }
    }
  };

  const flushVitals = () => {
    if (!enablePerformance || vitalsFlushed || isOptedOut()) return;
    for (let i = 0; i < activeObservers.length; i += 1) {
      try {
        if (typeof activeObservers[i].takeRecords === 'function') {
          const pending = activeObservers[i].takeRecords();
          if (pending && pending.length && activeObservers[i].__fathomHandler) {
            activeObservers[i].__fathomHandler(pending);
          }
        }
      } catch {
        /* ignore takeRecords error */
      }
    }
    collectFallbackVitals();
    const computedInp = computeInp();
    if (computedInp != null) {
      vitals.inp = computedInp;
    }

    const hasMetric =
      vitals.ttfb != null ||
      vitals.fcp != null ||
      vitals.lcp != null ||
      vitals.cls != null ||
      vitals.inp != null;
    if (!hasMetric) return;

    vitalsFlushed = true;
    if (vitalsTimer) {
      clearTimeout(vitalsTimer);
      vitalsTimer = null;
    }

    const payload = buildBasePayload();
    if (vitals.ttfb != null) payload.ttfb = vitals.ttfb;
    if (vitals.fcp != null) payload.fcp = vitals.fcp;
    if (vitals.lcp != null) payload.lcp = vitals.lcp;
    if (vitals.cls != null) payload.cls = vitals.cls;
    if (vitals.inp != null) payload.inp = vitals.inp;
    payload.duration = Math.max(0, Math.round(perfClock() - pageStartAt));

    dispatch('performance', payload);
  };

  const scheduleVitalsTimer = () => {
    if (vitalsTimer) clearTimeout(vitalsTimer);
    vitalsTimer = setTimeout(flushVitals, 10000);
  };

  const startVitals = () => {
    const Observer = window.PerformanceObserver;
    const observeType = (type, handler, extraOpts) => {
      if (typeof Observer !== 'function') return;
      try {
        const obs = new Observer(list => {
          handler(list.getEntries());
        });
        obs.__fathomHandler = handler;
        obs.observe(Object.assign({ type, buffered: true }, extraOpts || {}));
        activeObservers.push(obs);
      } catch {
        /* unsupported entry type */
      }
    };

    observeType('navigation', entries => {
      const nav = entries[entries.length - 1];
      if (nav && typeof nav.responseStart === 'number') {
        vitals.ttfb = Math.max(0, nav.responseStart - (nav.activationStart || 0));
      }
    });

    observeType('paint', entries => {
      for (let i = 0; i < entries.length; i += 1) {
        if (entries[i] && entries[i].name === 'first-contentful-paint') {
          vitals.fcp = entries[i].startTime;
        }
      }
    });

    observeType('largest-contentful-paint', entries => {
      const last = entries[entries.length - 1];
      if (last && typeof last.startTime === 'number') {
        vitals.lcp = last.startTime;
      }
    });

    observeType('layout-shift', entries => {
      for (let i = 0; i < entries.length; i += 1) {
        const entry = entries[i];
        if (!entry || entry.hadRecentInput) continue;
        const first = clsSessionEntries[0];
        const last = clsSessionEntries[clsSessionEntries.length - 1];
        if (
          clsSessionValue > 0 &&
          entry.startTime - last.startTime < 1000 &&
          entry.startTime - first.startTime < 5000
        ) {
          clsSessionValue += entry.value;
          clsSessionEntries.push(entry);
        } else {
          clsSessionValue = entry.value;
          clsSessionEntries = [entry];
        }
        if (clsSessionValue > clsMax) {
          clsMax = clsSessionValue;
        }
        vitals.cls = clsMax;
      }
    });

    observeType(
      'event',
      entries => {
        for (let i = 0; i < entries.length; i += 1) {
          const entry = entries[i];
          if (!entry || typeof entry.duration !== 'number' || entry.duration < 40) continue;
          if (entry.interactionId) {
            const prev = inpByInteraction.get(entry.interactionId) || 0;
            if (entry.duration > prev) {
              inpByInteraction.set(entry.interactionId, entry.duration);
            }
          } else if (entry.interactionId !== 0) {
            inpStandalone.push(entry.duration);
          }
        }
      },
      { durationThreshold: 40 },
    );

    scheduleVitalsTimer();

    if (typeof document.addEventListener === 'function') {
      document.addEventListener('visibilitychange', () => {
        if (document.visibilityState === 'hidden') {
          flushVitals();
        }
      });
      document.addEventListener('prerenderingchange', flushVitals);
    }
    if (typeof window.addEventListener === 'function') {
      window.addEventListener('pagehide', flushVitals);
    }
  };

  /* SPA navigation tracking */

  let pageviewTimer = null;

  const stripHash = url => {
    const idx = url.indexOf('#');
    return idx >= 0 ? url.slice(0, idx) : url;
  };

  const handleNavigation = nextRawUrl => {
    if (isOptedOut()) return;
    const baseHref = location.href !== lastLocationHref ? location.href : currentRawHref;
    const resolvedRaw = nextRawUrl || location.href;
    const nextUrl = normalizeUrl(resolvedRaw, baseHref);
    if (!nextUrl) return;
    if (nextUrl === activeUrl || stripHash(nextUrl) === stripHash(activeUrl)) {
      currentRawHref = resolvedRaw;
      lastLocationHref = location.href;
      return;
    }

    if (enablePerformance) {
      flushVitals();
      resetVitalsState();
      scheduleVitalsTimer();
    }

    activeReferrer = activeUrl;
    activeUrl = nextUrl;
    currentRawHref = resolvedRaw;
    lastLocationHref = location.href;

    if (pageviewTimer) {
      clearTimeout(pageviewTimer);
      pageviewTimer = null;
    }
    if (autoPageview) {
      pageviewTimer = setTimeout(() => {
        pageviewTimer = null;
        track();
      }, 300);
    }
  };

  const attachNavigationHooks = () => {
    if (history) {
      const wrapHistory = method => {
        const original = history[method];
        if (typeof original !== 'function') return;
        history[method] = function () {
          const baseHref = location.href !== lastLocationHref ? location.href : currentRawHref;
          const result = original.apply(this, arguments);
          const rawTarget = arguments.length >= 3 && arguments[2] != null ? String(arguments[2]) : '';
          let nextRaw = location.href;
          if (rawTarget) {
            try {
              nextRaw = new URL(rawTarget, baseHref).href;
            } catch {
              nextRaw = rawTarget;
            }
          }
          handleNavigation(nextRaw);
          return result;
        };
      };
      wrapHistory('pushState');
      wrapHistory('replaceState');
    }

    if (typeof window.addEventListener === 'function') {
      window.addEventListener('popstate', () => {
        handleNavigation(location.href);
      });
    }
  };

  /* Initialization */

  let initialized = false;

  const boot = () => {
    if (initialized || isOptedOut()) return;
    initialized = true;
    if (autoTrack) attachClickListener();
    attachNavigationHooks();
    if (enablePerformance) startVitals();
    if (autoPageview) track();
    if (initialDistinctId) identify(initialDistinctId);
  };

  if (document.readyState === 'complete') {
    boot();
  } else if (typeof document.addEventListener === 'function') {
    document.addEventListener('readystatechange', () => {
      if (document.readyState === 'complete') {
        boot();
      }
    });
  }
})(window);
