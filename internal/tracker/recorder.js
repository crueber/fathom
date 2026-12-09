(function (window) {
  'use strict';

  const {
    screen: { width, height },
    navigator: { language, doNotTrack: ndnt, msDoNotTrack: msdnt },
    location,
    document,
    top,
    doNotTrack,
  } = window;

  const currentScript = document.currentScript;
  const globalConfig = window.fathomConfig || {};
  if (!currentScript && !globalConfig.websiteId) return;

  const { hostname, href } = location;

  let localStorage;
  try {
    localStorage = href.startsWith('data:') ? undefined : window.localStorage;
  } catch {
    /* SecurityError when storage access is denied */
  }

  const _data = 'data-';
  const _true = 'true';
  const _false = 'false';
  const attr = currentScript ? currentScript.getAttribute.bind(currentScript) : () => null;
  const toCamelCase = value => value.replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());

  const config = value => {
    const fromAttr = attr(`${_data}${value}`);
    if (fromAttr != null) return fromAttr;

    const fromGlobal = globalConfig[toCamelCase(value)];
    if (fromGlobal == null || typeof fromGlobal === 'function') return null;
    return Array.isArray(fromGlobal) ? fromGlobal.join(',') : String(fromGlobal);
  };

  const websiteId = config('website-id');
  if (!websiteId) return;

  const hostUrl = config('host-url');
  const autoCapture = config('auto-capture') !== _false;
  const captureErrorsAttr = config('capture-errors');
  const explicitCache = config('cache') || '';
  const environment = config('environment') || '';
  const release = config('release') || '';
  const dnt = config('do-not-track') === _true;
  const domain = (config('domains') || '').trim();
  const credentials = config('fetch-credentials') || 'omit';
  const domains = domain ? domain.split(',').map(n => n.trim()).filter(Boolean) : [];

  const resolveHost = () => {
    if (hostUrl) return hostUrl.replace(/\/$/, '');
    if (currentScript && currentScript.src) {
      try {
        const parsed = new URL(currentScript.src, href);
        if (parsed.origin && parsed.origin !== 'null') {
          return parsed.origin.replace(/\/$/, '');
        }
      } catch {
        /* fallback to path slicing */
      }
      return currentScript.src.split('/').slice(0, -1).join('/');
    }
    return '';
  };

  const host = resolveHost();
  if (!currentScript && !host) return;

  const collectEndpoint = '__COLLECT_API_ENDPOINT__';
  const sendEndpoint = `${host}${collectEndpoint}`;
  const configEndpoint = `${host}/api/websites/${encodeURIComponent(websiteId)}/recorder`;
  const recordEndpoint = `${host}/api/record`;
  const screen = `${width}x${height}`;

  const MASK_TEXT = '[masked]';
  const FLUSH_INTERVAL_MS = 5000;
  const SCROLL_DEBOUNCE_MS = 250;
  const RESIZE_DEBOUNCE_MS = 250;
  const MAX_CHUNK_ITEMS = 100;
  const MAX_BATCH_ITEMS = 200;
  const MAX_QUEUE_ITEMS = 600;
  const MAX_NORMAL_BATCH_BYTES = 256 * 1024;
  const MAX_UNLOAD_BATCH_BYTES = 55 * 1024;
  const MAX_SNAPSHOT_NODES = 4000;
  const MAX_SELECTOR_LEN = 200;
  const MAX_ERRORS_PER_PAGE = 10;
  const SENSITIVE_QUERY_RE =
    /([?&#](?:token|code|key|api_key|apikey|secret|client_secret|password|passwd|pwd|auth|access_token|refresh_token|id_token|session|session_id|ticket|sig|signature|jwt|bearer|otp|csrf)=)([^&#]*)/gi;
  const URL_ATTR_RE = /^(?:href|action|src|formaction|poster|data|xlink:href|cite)$/i;
  const PAYMENT_FIELD_RE = /(?:card|cc|cvv|cvc|exp|iban|routing)/i;

  const redactUrl = raw => {
    if (raw == null) return '';
    const str = String(raw);
    const hIdx = str.indexOf('#');
    const base = hIdx >= 0 ? str.slice(0, hIdx) : str;
    const hash = hIdx >= 0 ? str.slice(hIdx) : '';
    const qIdx = base.indexOf('?');
    const redactedBase =
      qIdx >= 0
        ? base.slice(0, qIdx) + base.slice(qIdx).replace(SENSITIVE_QUERY_RE, '$1redacted')
        : base;
    const redactedHash = hash ? hash.replace(SENSITIVE_QUERY_RE, '$1redacted') : '';
    return redactedBase + redactedHash;
  };

  const redactSrcset = raw => {
    if (raw == null) return '';
    return String(raw)
      .split(',')
      .map(part =>
        part.replace(/^(\s*)(\S+)(.*)$/, (_, lead, url, tail) => `${lead}${redactUrl(url)}${tail}`),
      )
      .join(',');
  };

  const redactAttrValue = (name, rawVal) => {
    if (rawVal == null) return rawVal;
    const attrName = String(name);
    if (/^srcset$/i.test(attrName)) return redactSrcset(rawVal);
    if (URL_ATTR_RE.test(attrName)) return redactUrl(String(rawVal));
    return String(rawVal);
  };

  const hasDoNotTrack = () => {
    const value = doNotTrack || ndnt || msdnt;
    return value === 1 || value === '1' || value === 'yes';
  };

  const trackingDisabled = () =>
    !websiteId ||
    (localStorage && localStorage.getItem('fathom.disabled')) ||
    (window.name === 'fathom.disabled' && top !== window) ||
    (domain && !domains.includes(hostname)) ||
    (dnt && hasDoNotTrack());

  if (trackingDisabled()) return;

  /* Session / cache token helpers */

  let handshakeCache = '';
  let handshakePromise = null;

  const getCacheToken = () => {
    try {
      if (window.fathom && typeof window.fathom.getSession === 'function') {
        const session = window.fathom.getSession();
        if (session && session.cache && (!session.website || session.website === websiteId)) {
          return session.cache;
        }
      }
    } catch {
      /* ignore session getter errors */
    }
    if (explicitCache) return explicitCache;
    if (handshakeCache) return handshakeCache;
    return '';
  };

  const ensureCacheToken = async () => {
    const existing = getCacheToken();
    if (existing) return existing;
    if (window.fathom && typeof window.fathom.getSession === 'function') {
      return '';
    }
    if (!handshakePromise) {
      handshakePromise = (async () => {
        try {
          const res = await fetch(sendEndpoint, {
            method: 'POST',
            keepalive: true,
            credentials,
            headers: {
              'Content-Type': 'application/json',
              'x-fathom-website-id': websiteId,
              'x-fathom-hostname': hostname,
            },
            body: JSON.stringify({
              type: 'event',
              payload: {
                website: websiteId,
                hostname,
                screen,
                language,
                title: document.title || '',
                url: redactUrl(location.href),
              },
            }),
          });
          if (res && typeof res.json === 'function') {
            const data = await res.json();
            if (data && data.cache) {
              handshakeCache = data.cache;
            }
          }
        } catch {
          /* ignore handshake errors */
        }
        return handshakeCache;
      })();
    }
    return handshakePromise;
  };

  /* Error capture */

  let errorListenersAttached = false;
  let errorCount = 0;
  const seenErrors = new Set();

  const sendErrorPayload = async (errorType, message, stack) => {
    if (trackingDisabled()) return;
    if (errorCount >= MAX_ERRORS_PER_PAGE) return;

    const cleanType = String(errorType || 'Error').slice(0, 200);
    const cleanMessage = String(message || 'Unknown error').slice(0, 2000);
    const cleanStack = String(stack || '').slice(0, 8000);
    const key = `${cleanType}\0${cleanMessage}`;

    if (seenErrors.has(key)) return;
    seenErrors.add(key);
    errorCount += 1;

    const cacheToken = getCacheToken();
    try {
      await fetch(sendEndpoint, {
        method: 'POST',
        keepalive: true,
        credentials,
        headers: {
          'Content-Type': 'application/json',
          'x-fathom-website-id': websiteId,
          'x-fathom-hostname': hostname,
          ...(cacheToken && { 'x-fathom-cache': cacheToken }),
        },
        body: JSON.stringify({
          type: 'error',
          payload: {
            website: websiteId,
            url: redactUrl(location.href),
            errorType: cleanType,
            message: cleanMessage,
            stack: cleanStack,
            environment,
            release,
          },
        }),
      });
    } catch {
      /* ignore error reporting failures */
    }
  };

  const onWindowError = event => {
    if (!event) return;
    const err = event.error;
    const errorType = err && err.name ? err.name : 'Error';
    const message = (err && err.message) || event.message || 'Unknown error';
    const stack =
      (err && err.stack) ||
      (event.filename ? `${event.filename}:${event.lineno || 0}:${event.colno || 0}` : '');
    void sendErrorPayload(errorType, message, stack);
  };

  const onUnhandledRejection = event => {
    const reason = event && event.reason;
    let errorType = 'UnhandledRejection';
    let message = 'Unhandled promise rejection';
    let stack = '';

    if (reason && typeof reason === 'object') {
      if (reason.name) errorType = String(reason.name);
      if (reason.message) {
        message = String(reason.message);
      } else {
        try {
          message = String(reason);
        } catch {
          message = 'Unhandled promise rejection';
        }
      }
      if (reason.stack) stack = String(reason.stack);
    } else if (reason != null) {
      message = String(reason);
    }

    void sendErrorPayload(errorType, message, stack);
  };

  const attachErrorListeners = () => {
    if (errorListenersAttached || captureErrorsAttr === _false) return;
    errorListenersAttached = true;
    window.addEventListener('error', onWindowError);
    window.addEventListener('unhandledrejection', onUnhandledRejection);
  };

  if (captureErrorsAttr === _true) {
    attachErrorListeners();
  }

  /* Recorder state & helpers */

  const getUrlPath = () => redactUrl(`${location.pathname || '/'}${location.search || ''}`);

  const getViewport = () => ({
    viewportW: window.innerWidth || (document.documentElement && document.documentElement.clientWidth) || 0,
    viewportH: window.innerHeight || (document.documentElement && document.documentElement.clientHeight) || 0,
  });

  const shouldSample = rate => {
    const r = typeof rate === 'number' ? rate : 1;
    if (r <= 0) return false;
    if (r >= 1) return true;
    return Math.random() < r;
  };

  const normalizeMaskLevel = level => {
    const v = typeof level === 'string' ? level.trim().toLowerCase() : '';
    if (v === 'strict' || v === 'balanced' || v === 'minimal') return v;
    return 'balanced';
  };

  const matchesSafe = (el, selector) => {
    if (!selector || !el || el.nodeType !== 1 || typeof el.matches !== 'function') return false;
    try {
      return el.matches(selector);
    } catch {
      return false;
    }
  };

  const closestSafe = (el, selector) => {
    if (!selector || !el || el.nodeType !== 1 || typeof el.closest !== 'function') return false;
    try {
      return Boolean(el.closest(selector));
    } catch {
      return false;
    }
  };

  const buildSelector = target => {
    if (!target || target.nodeType !== 1) return '';
    const parts = [];
    let el = target;
    let depth = 0;

    while (el && el.nodeType === 1 && depth < 5) {
      const tag = (el.tagName || '').toLowerCase();
      if (!tag) break;

      let part = tag;
      if (el.id && typeof el.id === 'string') {
        const cleanId = el.id.trim().replace(/\s+/g, '');
        if (cleanId) {
          part += `#${cleanId.slice(0, 48)}`;
          parts.unshift(part);
          break;
        }
      }

      if (el.className && typeof el.className === 'string') {
        const classes = el.className
          .trim()
          .split(/\s+/)
          .filter(Boolean)
          .slice(0, 2)
          .map(c => c.slice(0, 32));
        if (classes.length) {
          part += `.${classes.join('.')}`;
        }
      }

      parts.unshift(part);
      if (tag === 'body' || tag === 'html') break;
      el = el.parentElement;
      depth += 1;
    }

    let sel = parts.join(' > ');
    if (sel.length > MAX_SELECTOR_LEN) {
      sel = sel.slice(sel.length - MAX_SELECTOR_LEN);
      const gt = sel.indexOf(' > ');
      if (gt > 0 && gt < 24) {
        sel = sel.slice(gt + 3);
      }
    }
    return sel.slice(0, MAX_SELECTOR_LEN);
  };

  /* Recorder engine */

  const startRecorder = cfg => {
    const maskLevel = normalizeMaskLevel(cfg.maskLevel);
    const blockSelector = typeof cfg.blockSelector === 'string' ? cfg.blockSelector.trim() : '';
    const maxDurationSec =
      typeof cfg.maxDuration === 'number' && cfg.maxDuration > 0 ? cfg.maxDuration : 1800;

    const captureReplay = Boolean(cfg.replayEnabled) && shouldSample(cfg.sampleRate);
    const captureHeatmap = Boolean(cfg.heatmapEnabled) && shouldSample(cfg.heatmapSampleRate);

    if (!captureReplay && !captureHeatmap) return;

    const nodeIds = typeof WeakMap === 'function' ? new WeakMap() : null;
    let nextNodeId = 1;
    const getNodeId = node => {
      if (!node || !nodeIds) return 0;
      let id = nodeIds.get(node);
      if (!id) {
        id = nextNodeId++;
        nodeIds.set(node, id);
      }
      return id;
    };

    const isBlockedNode = node => {
      if (!blockSelector || !node) return false;
      const el = node.nodeType === 1 ? node : node.parentElement;
      if (!el) return false;
      return matchesSafe(el, blockSelector) || closestSafe(el, blockSelector);
    };

    const isPaymentInput = el => {
      if (!el || el.nodeType !== 1) return false;
      const tag = (el.tagName || '').toLowerCase();
      if (tag !== 'input') return false;
      const ac = String(
        (el.getAttribute && el.getAttribute('autocomplete')) || el.autocomplete || '',
      )
        .trim()
        .toLowerCase();
      if (ac) {
        const tokens = ac.split(/\s+/);
        for (let i = 0; i < tokens.length; i += 1) {
          if (tokens[i].startsWith('cc-')) return true;
        }
      }
      const name = String((el.getAttribute && el.getAttribute('name')) || el.name || '');
      const id = String((el.getAttribute && el.getAttribute('id')) || el.id || '');
      return PAYMENT_FIELD_RE.test(name) || PAYMENT_FIELD_RE.test(id);
    };

    const isMaskedInput = el => {
      if (!el || el.nodeType !== 1) return false;
      const tag = (el.tagName || '').toLowerCase();
      if (maskLevel === 'strict') {
        return tag === 'input' || tag === 'textarea' || tag === 'select';
      }
      if (maskLevel === 'balanced') {
        return (
          tag === 'input' ||
          tag === 'textarea' ||
          tag === 'select' ||
          matchesSafe(el, '[data-fathom-mask]')
        );
      }
      const inputType =
        tag === 'input'
          ? String((el.getAttribute && el.getAttribute('type')) || el.type || '').toLowerCase()
          : '';
      return (
        (tag === 'input' && (inputType === 'password' || isPaymentInput(el))) ||
        matchesSafe(el, '[data-fathom-mask]')
      );
    };

    const isContentEditable = el => {
      let cur = el;
      while (cur && cur.nodeType === 1) {
        if (typeof cur.isContentEditable === 'boolean') {
          return cur.isContentEditable;
        }
        const attrVal = cur.getAttribute ? cur.getAttribute('contenteditable') : null;
        if (attrVal != null) {
          const v = String(attrVal).trim().toLowerCase();
          if (v === 'false') return false;
          if (v === '' || v === 'true' || v === 'plaintext-only') return true;
        }
        cur = cur.parentElement;
      }
      return false;
    };

    const shouldMaskTextNode = node => {
      const parent = node && (node.nodeType === 1 ? node : node.parentElement);
      if (!parent) return maskLevel === 'strict';
      const tag = (parent.tagName || '').toLowerCase();
      if (tag === 'style') return false;
      if (maskLevel === 'strict') return true;
      if (maskLevel === 'balanced') {
        return (
          tag === 'textarea' ||
          tag === 'select' ||
          isContentEditable(parent) ||
          closestSafe(parent, '[data-fathom-mask]')
        );
      }
      return closestSafe(parent, '[data-fathom-mask]');
    };

    const maskTextValue = (text, node) => {
      if (!text) return '';
      if (!text.trim()) return text;
      return shouldMaskTextNode(node) ? MASK_TEXT : text;
    };

    const serializeNode = (node, budget) => {
      if (!node || budget.count >= MAX_SNAPSHOT_NODES) return null;

      if (node.nodeType === 3) {
        budget.count += 1;
        return {
          id: getNodeId(node),
          nodeType: 3,
          text: maskTextValue(node.nodeValue || '', node),
        };
      }

      if (node.nodeType !== 1) return null;

      const tag = (node.tagName || '').toLowerCase();
      if (!tag || tag === 'script' || tag === 'noscript') return null;
      if (isBlockedNode(node)) return null;

      budget.count += 1;
      const attrs = {};
      const maskInput = isMaskedInput(node);

      if (typeof node.getAttributeNames === 'function') {
        const names = node.getAttributeNames();
        for (let i = 0; i < names.length; i += 1) {
          const name = names[i];
          if (!name || name.toLowerCase().startsWith('on')) continue;
          if (name.toLowerCase() === 'value' && maskInput) {
            attrs.value = MASK_TEXT;
            continue;
          }
          const rawVal = node.getAttribute(name);
          if (rawVal != null) {
            const valStr = redactAttrValue(name, rawVal);
            attrs[name] = valStr.slice(0, 512);
          }
        }
      }

      if ((tag === 'input' || tag === 'textarea' || tag === 'select') && maskInput) {
        attrs.value = MASK_TEXT;
      }

      const children = [];
      const childNodes = node.childNodes || [];
      for (let i = 0; i < childNodes.length; i += 1) {
        if (budget.count >= MAX_SNAPSHOT_NODES) break;
        const serializedChild = serializeNode(childNodes[i], budget);
        if (serializedChild) children.push(serializedChild);
      }

      return {
        id: getNodeId(node),
        nodeType: 1,
        tag,
        attrs,
        children,
      };
    };

    let stopped = false;
    let flushing = false;
    let chunkIndex = 0;
    let chunkStartedAt = Date.now();
    let eventQueue = [];
    let heatmapQueue = [];
    let flushTimer = null;
    let maxDurationTimer = null;
    let scrollTimer = null;
    let resizeTimer = null;
    let observer = null;

    const pushBounded = (queue, item) => {
      queue.push(item);
      if (queue.length > MAX_QUEUE_ITEMS) {
        queue.splice(0, queue.length - MAX_QUEUE_ITEMS);
      }
    };

    const enqueueEvent = ev => {
      if (stopped) return;
      pushBounded(eventQueue, ev);
      if (eventQueue.length + heatmapQueue.length >= MAX_CHUNK_ITEMS) {
        void flush();
      }
    };

    const enqueueHeatmap = hm => {
      if (stopped) return;
      pushBounded(heatmapQueue, hm);
      if (eventQueue.length + heatmapQueue.length >= MAX_CHUNK_ITEMS) {
        void flush();
      }
    };

    const utf8ByteLength = str => {
      if (typeof TextEncoder === 'function') {
        return new TextEncoder().encode(str).length;
      }
      let bytes = 0;
      for (let i = 0; i < str.length; i += 1) {
        const code = str.charCodeAt(i);
        if (code < 0x80) {
          bytes += 1;
        } else if (code < 0x800) {
          bytes += 2;
        } else if (code >= 0xd800 && code <= 0xdbff && i + 1 < str.length) {
          const next = str.charCodeAt(i + 1);
          if (next >= 0xdc00 && next <= 0xdfff) {
            bytes += 4;
            i += 1;
          } else {
            bytes += 3;
          }
        } else {
          bytes += 3;
        }
      }
      return bytes;
    };

    const requeueFront = (queue, items) => {
      if (!items.length) return;
      const combined = items.concat(queue);
      if (combined.length > MAX_QUEUE_ITEMS) {
        combined.splice(0, combined.length - MAX_QUEUE_ITEMS);
      }
      queue.length = 0;
      for (let i = 0; i < combined.length; i += 1) {
        queue.push(combined[i]);
      }
    };

    const serializeBatch = (evs, hms, currentChunk, startedAt, endedAt) =>
      JSON.stringify({
        websiteId,
        chunkIndex: currentChunk,
        startedAt,
        endedAt,
        events: evs,
        heatmaps: hms,
      });

    const buildBatch = (maxBytes, currentChunk, startedAt, endedAt) => {
      let events = eventQueue.slice(0, MAX_BATCH_ITEMS);
      let heatmaps = heatmapQueue.slice(0, MAX_BATCH_ITEMS);
      let body = serializeBatch(events, heatmaps, currentChunk, startedAt, endedAt);

      if (utf8ByteLength(body) > maxBytes && events.length + heatmaps.length > 1) {
        const total = events.length + heatmaps.length;
        let lo = 1;
        let hi = total;
        let bestCount = 1;

        while (lo <= hi) {
          const mid = Math.floor((lo + hi) / 2);
          const evCount = Math.min(mid, events.length);
          const hmCount = mid - evCount;
          const candidateBody = serializeBatch(
            events.slice(0, evCount),
            heatmaps.slice(0, hmCount),
            currentChunk,
            startedAt,
            endedAt,
          );
          if (utf8ByteLength(candidateBody) <= maxBytes) {
            bestCount = mid;
            lo = mid + 1;
          } else {
            hi = mid - 1;
          }
        }

        const evCount = Math.min(bestCount, events.length);
        const hmCount = bestCount - evCount;
        events = events.slice(0, evCount);
        heatmaps = heatmaps.slice(0, hmCount);
        body = serializeBatch(events, heatmaps, currentChunk, startedAt, endedAt);
      }

      return { events, heatmaps, body };
    };

    const flush = async (isUnload = false) => {
      if ((!isUnload && flushing) || (!eventQueue.length && !heatmapQueue.length)) return;
      const wasFlushing = flushing;
      flushing = true;

      let events = [];
      let heatmaps = [];
      const currentChunk = chunkIndex;
      const startedAt = new Date(chunkStartedAt).toISOString();
      const endedAt = new Date().toISOString();

      try {
        let cacheToken = getCacheToken();
        if (!cacheToken) {
          cacheToken = await ensureCacheToken();
        }
        if (!cacheToken || (!eventQueue.length && !heatmapQueue.length)) return;

        const maxBytes = isUnload ? MAX_UNLOAD_BATCH_BYTES : MAX_NORMAL_BATCH_BYTES;
        const batch = buildBatch(maxBytes, currentChunk, startedAt, endedAt);
        events = batch.events;
        heatmaps = batch.heatmaps;
        if (!events.length && !heatmaps.length) return;

        eventQueue.splice(0, events.length);
        heatmapQueue.splice(0, heatmaps.length);

        const res = await fetch(recordEndpoint, {
          method: 'POST',
          keepalive: Boolean(isUnload),
          credentials,
          headers: {
            'Content-Type': 'application/json',
            'x-fathom-cache': cacheToken,
          },
          body: batch.body,
        });

        const status = res && typeof res.status === 'number' ? res.status : 0;
        const ok = Boolean(
          res && (typeof res.ok === 'boolean' ? res.ok : status >= 200 && status < 300),
        );
        if (ok) {
          chunkIndex += 1;
          chunkStartedAt = Date.now();
          return;
        }

        const isPermanent4xx = status >= 400 && status < 500 && status !== 429 && status !== 408;
        if (isPermanent4xx) {
          chunkIndex += 1;
          chunkStartedAt = Date.now();
          return;
        }

        requeueFront(eventQueue, events);
        requeueFront(heatmapQueue, heatmaps);
      } catch {
        requeueFront(eventQueue, events);
        requeueFront(heatmapQueue, heatmaps);
      } finally {
        if (!wasFlushing) {
          flushing = false;
        }
      }
    };

    const onClick = event => {
      if (stopped || !event) return;
      const target = event.target;
      if (target && isBlockedNode(target)) return;

      const { viewportW, viewportH } = getViewport();
      const x = Math.max(0, Math.round(event.clientX || 0));
      const y = Math.max(0, Math.round(event.clientY || 0));
      const selector = buildSelector(target);
      const ts = Date.now();

      if (captureReplay) {
        enqueueEvent({
          type: 'click',
          timestamp: ts,
          url: getUrlPath(),
          x,
          y,
          viewportW,
          viewportH,
          selector,
        });
      }

      if (captureHeatmap) {
        enqueueHeatmap({
          type: 'click',
          eventType: 1,
          urlPath: getUrlPath(),
          x,
          y,
          viewportW,
          viewportH,
          selector,
          timestamp: ts,
        });
      }
    };

    const computeScrollMetrics = () => {
      const docEl = document.documentElement;
      const body = document.body;
      const scrollX = Math.max(
        0,
        Math.round(window.pageXOffset || (docEl && docEl.scrollLeft) || (body && body.scrollLeft) || 0),
      );
      const scrollY = Math.max(
        0,
        Math.round(window.pageYOffset || (docEl && docEl.scrollTop) || (body && body.scrollTop) || 0),
      );
      const docHeight = Math.max(
        docEl ? docEl.scrollHeight || 0 : 0,
        body ? body.scrollHeight || 0 : 0,
        docEl ? docEl.clientHeight || 0 : 0,
      );
      const { viewportW, viewportH } = getViewport();
      const maxScroll = docHeight - viewportH;
      const scrollPct =
        maxScroll <= 0
          ? 100
          : Math.max(0, Math.min(100, Math.round((scrollY / maxScroll) * 100)));
      return { scrollX, scrollY, scrollPct, viewportW, viewportH };
    };

    const onScroll = () => {
      if (stopped) return;
      if (scrollTimer) clearTimeout(scrollTimer);
      scrollTimer = setTimeout(() => {
        if (stopped) return;
        const { scrollX, scrollY, scrollPct, viewportW, viewportH } = computeScrollMetrics();
        const ts = Date.now();

        if (captureReplay) {
          enqueueEvent({
            type: 'scroll',
            timestamp: ts,
            url: getUrlPath(),
            x: scrollX,
            y: scrollY,
            scrollPct,
          });
        }

        if (captureHeatmap) {
          enqueueHeatmap({
            type: 'scroll',
            eventType: 2,
            urlPath: getUrlPath(),
            viewportW,
            viewportH,
            scrollPct,
            timestamp: ts,
          });
        }
      }, SCROLL_DEBOUNCE_MS);
    };

    const onResize = () => {
      if (stopped || !captureReplay) return;
      if (resizeTimer) clearTimeout(resizeTimer);
      resizeTimer = setTimeout(() => {
        if (stopped) return;
        const { viewportW, viewportH } = getViewport();
        enqueueEvent({
          type: 'resize',
          timestamp: Date.now(),
          url: getUrlPath(),
          viewportW,
          viewportH,
        });
      }, RESIZE_DEBOUNCE_MS);
    };

    const handleMutations = mutations => {
      if (stopped || !captureReplay || !mutations || !mutations.length) return;
      const adds = [];
      const removes = [];
      const attrs = [];
      const texts = [];

      for (let i = 0; i < mutations.length; i += 1) {
        const m = mutations[i];
        if (!m || !m.target || isBlockedNode(m.target)) continue;

        if (m.type === 'childList') {
          const parentId = getNodeId(m.target);
          if (m.removedNodes) {
            for (let j = 0; j < m.removedNodes.length; j += 1) {
              const id = getNodeId(m.removedNodes[j]);
              if (id) removes.push({ parentId, id });
            }
          }
          if (m.addedNodes) {
            for (let j = 0; j < m.addedNodes.length; j += 1) {
              const node = serializeNode(m.addedNodes[j], { count: 0 });
              if (node) adds.push({ parentId, node });
            }
          }
        } else if (m.type === 'attributes' && m.target.nodeType === 1) {
          const name = m.attributeName;
          if (!name || name.toLowerCase().startsWith('on')) continue;
          const rawAttrVal =
            name.toLowerCase() === 'value' && isMaskedInput(m.target)
              ? MASK_TEXT
              : m.target.getAttribute(name);
          const val = rawAttrVal != null ? redactAttrValue(name, rawAttrVal) : rawAttrVal;
          attrs.push({
            id: getNodeId(m.target),
            name,
            value: val != null ? String(val).slice(0, 512) : null,
          });
        } else if (m.type === 'characterData') {
          texts.push({
            id: getNodeId(m.target),
            value: maskTextValue(m.target.nodeValue || '', m.target),
          });
        }
      }

      if (adds.length || removes.length || attrs.length || texts.length) {
        enqueueEvent({
          type: 'mutation',
          timestamp: Date.now(),
          url: getUrlPath(),
          adds,
          removes,
          attrs,
          texts,
        });
      }
    };

    const stopRecording = (isUnload = false) => {
      if (stopped) return;
      void flush(Boolean(isUnload));
      stopped = true;

      if (flushTimer) clearInterval(flushTimer);
      if (maxDurationTimer) clearTimeout(maxDurationTimer);
      if (scrollTimer) clearTimeout(scrollTimer);
      if (resizeTimer) clearTimeout(resizeTimer);

      if (observer && typeof observer.disconnect === 'function') {
        observer.disconnect();
      }
      document.removeEventListener('click', onClick, true);
      window.removeEventListener('scroll', onScroll);
      window.removeEventListener('resize', onResize);
      window.removeEventListener('pagehide', onPageHide);
      document.removeEventListener('visibilitychange', onVisibilityChange, true);
    };

    const onPageHide = () => {
      stopRecording(true);
    };

    const onVisibilityChange = () => {
      if (document.visibilityState === 'hidden') {
        stopRecording(true);
      }
    };

    if (captureReplay && document.documentElement) {
      const { viewportW, viewportH } = getViewport();
      const dom = serializeNode(document.documentElement, { count: 0 });
      if (dom) {
        enqueueEvent({
          type: 'snapshot',
          timestamp: Date.now(),
          url: getUrlPath(),
          title: document.title || '',
          viewportW,
          viewportH,
          dom,
        });
      }

      if (typeof window.MutationObserver === 'function') {
        try {
          observer = new window.MutationObserver(handleMutations);
          observer.observe(document.documentElement, {
            childList: true,
            subtree: true,
            attributes: true,
            characterData: true,
          });
        } catch {
          /* ignore MutationObserver failures */
        }
      }
    }

    document.addEventListener('click', onClick, true);
    window.addEventListener('scroll', onScroll, { passive: true });
    if (captureReplay) {
      window.addEventListener('resize', onResize, { passive: true });
    }
    window.addEventListener('pagehide', onPageHide);
    document.addEventListener('visibilitychange', onVisibilityChange, true);

    flushTimer = setInterval(() => {
      void flush();
    }, FLUSH_INTERVAL_MS);

    maxDurationTimer = setTimeout(() => {
      stopRecording(false);
    }, maxDurationSec * 1000);
  };

  /* Bootstrap */

  const init = async () => {
    try {
      const res = await fetch(configEndpoint, {
        method: 'GET',
        credentials,
        headers: { Accept: 'application/json' },
      });
      if (!res || (res.status && res.status >= 400)) return;
      const cfg = await res.json();
      if (!cfg || !cfg.enabled) return;

      attachErrorListeners();
      if (autoCapture) {
        startRecorder(cfg);
      }
    } catch {
      /* ignore config fetch failures */
    }
  };

  if (document.readyState === 'complete' || document.readyState === 'interactive') {
    void init();
  } else {
    document.addEventListener('DOMContentLoaded', () => void init(), { once: true });
  }
})(window);
