package tracker

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crueber/fathom/internal/config"
)

func TestServeDefaultScript(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, config.Config{})

	req := httptest.NewRequest(http.MethodGet, "/script.js", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /script.js status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/javascript; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want %q", got, "application/javascript; charset=utf-8")
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=86400, must-revalidate" {
		t.Fatalf("Cache-Control = %q, want %q", got, "public, max-age=86400, must-revalidate")
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("Access-Control-Allow-Origin = %q, want %q", got, "*")
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want %q", got, "nosniff")
	}

	body := rec.Body.String()
	if strings.Contains(body, placeholder) {
		t.Fatalf("served script still contains placeholder %q", placeholder)
	}
	if !strings.Contains(body, "'/api/send'") {
		t.Fatalf("served script missing default endpoint '/api/send'")
	}

	checkJSSyntax(t, body)
}

func TestHeadAndOptionsScript(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, config.Config{
		TrackerScriptNames: []string{"fathom.js"},
	})

	for _, path := range []string{"/script.js", "/fathom.js"} {
		headReq := httptest.NewRequest(http.MethodHead, path, nil)
		headRec := httptest.NewRecorder()
		mux.ServeHTTP(headRec, headReq)

		if headRec.Code != http.StatusOK {
			t.Fatalf("HEAD %s status = %d, want %d", path, headRec.Code, http.StatusOK)
		}
		if headRec.Body.Len() != 0 {
			t.Fatalf("HEAD %s body len = %d, want 0", path, headRec.Body.Len())
		}
		if got := headRec.Header().Get("Content-Type"); got != "application/javascript; charset=utf-8" {
			t.Fatalf("HEAD %s Content-Type = %q, want application/javascript; charset=utf-8", path, got)
		}

		optReq := httptest.NewRequest(http.MethodOptions, path, nil)
		optRec := httptest.NewRecorder()
		mux.ServeHTTP(optRec, optReq)

		if optRec.Code != http.StatusNoContent {
			t.Fatalf("OPTIONS %s status = %d, want %d", path, optRec.Code, http.StatusNoContent)
		}
		if got := optRec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
			t.Fatalf("OPTIONS %s Access-Control-Allow-Origin = %q, want *", path, got)
		}
	}
}

func TestCustomCollectEndpointAndScriptNames(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, config.Config{
		CollectAPIEndpoint: "/api/collect",
		TrackerScriptNames: []string{"fathom.js", "/stats/metrics.js", "script.js", " /fathom.js ", ""},
	})

	for _, route := range []string{"/script.js", "/fathom.js", "/stats/metrics.js"} {
		req := httptest.NewRequest(http.MethodGet, route, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want %d", route, rec.Code, http.StatusOK)
		}
		body := rec.Body.String()
		if strings.Contains(body, placeholder) {
			t.Fatalf("GET %s still contains placeholder", route)
		}
		if !strings.Contains(body, "'/api/collect'") {
			t.Fatalf("GET %s missing custom endpoint '/api/collect'", route)
		}
		checkJSSyntax(t, body)
	}
}

func TestCollectEndpointEscaping(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, config.Config{
		CollectAPIEndpoint: "/api/send?q='\"\\\n</script>",
	})

	req := httptest.NewRequest(http.MethodGet, "/script.js", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /script.js status = %d, want %d", rec.Code, http.StatusOK)
	}
	checkJSSyntax(t, rec.Body.String())
}

func TestServedScriptBehaviorWithNode(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed in PATH")
	}

	mux := http.NewServeMux()
	Register(mux, config.Config{
		CollectAPIEndpoint: "/api/custom-send",
	})

	req := httptest.NewRequest(http.MethodGet, "/script.js", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /script.js status = %d, want %d", rec.Code, http.StatusOK)
	}

	scriptPath := filepath.Join(t.TempDir(), "script.js")
	if err := os.WriteFile(scriptPath, rec.Body.Bytes(), 0o600); err != nil {
		t.Fatalf("write temp script: %v", err)
	}

	harness := `
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');

const code = fs.readFileSync(process.argv[1], 'utf8');
const calls = [];
const listeners = {};
const docListeners = {};

const attrs = {
  'data-website-id': 'site-123',
  'data-tag': 'v1',
  'data-salt': 'salt-abc',
};

const currentScript = {
  src: 'https://analytics.example.com/script.js',
  getAttribute: (k) => (Object.prototype.hasOwnProperty.call(attrs, k) ? attrs[k] : null),
};

const windowObj = {
  screen: { width: 1440, height: 900 },
  navigator: { language: 'en-US', doNotTrack: null, msDoNotTrack: null },
  location: {
    hostname: 'app.example.com',
    href: 'https://app.example.com/pricing?plan=pro#top',
    origin: 'https://app.example.com',
  },
  history: {
    pushState: function () {},
    replaceState: function () {},
  },
  document: {
    currentScript,
    referrer: 'https://app.example.com/home',
    title: 'Pricing',
    readyState: 'complete',
    visibilityState: 'visible',
    addEventListener: (ev, fn) => { (docListeners[ev] ||= []).push(fn); },
  },
  addEventListener: (ev, fn) => { (listeners[ev] ||= []).push(fn); },
  doNotTrack: null,
  name: '',
  localStorage: { getItem: () => null },
  fetch: async (url, init) => {
    calls.push({ url, init, body: JSON.parse(init.body) });
    return {
      json: async () => ({ cache: 'tok-1' }),
    };
  },
  URL,
  Promise,
  Date,
  Object,
  Array,
  String,
  Math,
  setTimeout,
  clearTimeout,
};
windowObj.window = windowObj;
windowObj.top = windowObj;
windowObj.document.defaultView = windowObj;

vm.runInNewContext(code, windowObj);

(async () => {
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, 'https://analytics.example.com/api/custom-send');
  assert.equal(calls[0].init.headers['x-fathom-website-id'], 'site-123');
  assert.equal(calls[0].init.headers['x-fathom-hostname'], 'app.example.com');
  assert.equal(calls[0].body.type, 'event');
  assert.equal(calls[0].body.payload.referrer, '/home');
  assert.equal(calls[0].body.payload.tag, 'v1');
  assert.equal(calls[0].body.payload.salt, 'salt-abc');

  const session = windowObj.fathom.getSession();
  assert.equal(session.cache, 'tok-1');
  assert.equal(session.website, 'site-123');

  await windowObj.fathom.identify('user-42', { plan: 'pro' });
  assert.equal(calls[1].init.headers['x-fathom-cache'], 'tok-1');
  assert.equal(calls[1].body.type, 'identify');
  assert.equal(calls[1].body.payload.id, 'user-42');
  assert.equal(calls[1].body.payload.data.plan, 'pro');

  await windowObj.fathom.track('cta-click', { button: 'hero' });
  assert.equal(calls[2].body.type, 'event');
  assert.equal(calls[2].body.payload.name, 'cta-click');
  assert.equal(calls[2].body.payload.data.button, 'hero');

  await windowObj.fathom.track((p) => ({ ...p, url: '/custom-fn' }));
  assert.equal(calls[3].body.payload.url, '/custom-fn');

  await windowObj.fathom.track({ website: 'site-obj', url: '/obj' });
  assert.equal(calls[4].body.payload.website, 'site-obj');
  assert.equal(calls[4].body.payload.url, '/obj');
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	cmd := exec.Command(nodeBin, "-e", harness, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node behavioral harness failed: %v\n%s", err, out)
	}
}

func checkJSSyntax(t *testing.T, script string) {
	t.Helper()
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed in PATH")
	}

	scriptPath := filepath.Join(t.TempDir(), "script.js")
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatalf("write temp script: %v", err)
	}

	cmd := exec.Command(nodeBin, "--check", scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node --check failed: %v\n%s", err, out)
	}
}

func TestServeRecorderScript(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, config.Config{})

	req := httptest.NewRequest(http.MethodGet, "/recorder.js", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /recorder.js status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/javascript; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want %q", got, "application/javascript; charset=utf-8")
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=86400, must-revalidate" {
		t.Fatalf("Cache-Control = %q, want %q", got, "public, max-age=86400, must-revalidate")
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("Access-Control-Allow-Origin = %q, want %q", got, "*")
	}

	body := rec.Body.String()
	if strings.Contains(body, placeholder) {
		t.Fatalf("served recorder.js still contains placeholder %q", placeholder)
	}
	if !strings.Contains(body, "'/api/send'") {
		t.Fatalf("served recorder.js missing default endpoint '/api/send'")
	}
	lowerBody := strings.ToLower(body)
	if strings.Contains(lowerBody, "http://") || strings.Contains(lowerBody, "https://") {
		t.Fatalf("recorder.js must not contain external http:// or https:// URLs")
	}

	checkJSSyntax(t, body)

	// Custom collect endpoint replacement
	customMux := http.NewServeMux()
	Register(customMux, config.Config{CollectAPIEndpoint: "/api/custom-collect"})
	customReq := httptest.NewRequest(http.MethodGet, "/recorder.js", nil)
	customRec := httptest.NewRecorder()
	customMux.ServeHTTP(customRec, customReq)
	if customRec.Code != http.StatusOK {
		t.Fatalf("GET /recorder.js (custom) status = %d, want %d", customRec.Code, http.StatusOK)
	}
	customBody := customRec.Body.String()
	if strings.Contains(customBody, placeholder) {
		t.Fatalf("served custom recorder.js still contains placeholder %q", placeholder)
	}
	if !strings.Contains(customBody, "'/api/custom-collect'") {
		t.Fatalf("served custom recorder.js missing endpoint '/api/custom-collect'")
	}
	checkJSSyntax(t, customBody)
}

func TestOptionsAndHeadRecorderScript(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, config.Config{
		TrackerScriptNames: []string{"recorder.js"},
	})

	headReq := httptest.NewRequest(http.MethodHead, "/recorder.js", nil)
	headRec := httptest.NewRecorder()
	mux.ServeHTTP(headRec, headReq)

	if headRec.Code != http.StatusOK {
		t.Fatalf("HEAD /recorder.js status = %d, want %d", headRec.Code, http.StatusOK)
	}
	if headRec.Body.Len() != 0 {
		t.Fatalf("HEAD /recorder.js body len = %d, want 0", headRec.Body.Len())
	}

	optReq := httptest.NewRequest(http.MethodOptions, "/recorder.js", nil)
	optRec := httptest.NewRecorder()
	mux.ServeHTTP(optRec, optReq)

	if optRec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS /recorder.js status = %d, want %d", optRec.Code, http.StatusNoContent)
	}
	if got := optRec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("OPTIONS /recorder.js Access-Control-Allow-Origin = %q, want *", got)
	}
	if got := optRec.Header().Get("Access-Control-Allow-Methods"); got != "GET, OPTIONS" {
		t.Fatalf("OPTIONS /recorder.js Access-Control-Allow-Methods = %q, want %q", got, "GET, OPTIONS")
	}
	if got := optRec.Header().Get("Access-Control-Allow-Headers"); got != "Content-Type" {
		t.Fatalf("OPTIONS /recorder.js Access-Control-Allow-Headers = %q, want %q", got, "Content-Type")
	}
}

func TestServedRecorderBehaviorWithNode(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed in PATH")
	}

	mux := http.NewServeMux()
	Register(mux, config.Config{
		CollectAPIEndpoint: "/api/custom-send",
	})

	req := httptest.NewRequest(http.MethodGet, "/recorder.js", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /recorder.js status = %d, want %d", rec.Code, http.StatusOK)
	}

	scriptPath := filepath.Join(t.TempDir(), "recorder.js")
	if err := os.WriteFile(scriptPath, rec.Body.Bytes(), 0o600); err != nil {
		t.Fatalf("write temp recorder: %v", err)
	}

	harness := `
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');

const code = fs.readFileSync(process.argv[1], 'utf8');
const calls = [];
const winListeners = {};
const docListeners = {};

const makeEl = (tag, attrs = {}, children = [], textContent = '') => {
  const el = {
    nodeType: 1,
    tagName: tag.toUpperCase(),
    id: attrs.id || '',
    className: attrs.class || '',
    type: attrs.type || '',
    attrs: { ...attrs },
    children,
    childNodes: [],
    parentElement: null,
    getAttribute: (k) => (Object.prototype.hasOwnProperty.call(el.attrs, k) ? el.attrs[k] : null),
    getAttributeNames: () => Object.keys(el.attrs),
    matches: (sel) => {
      if (sel.includes('.blocked') && String(el.className).includes('blocked')) return true;
      if (sel.includes('[data-fathom-mask]') && Object.prototype.hasOwnProperty.call(el.attrs, 'data-fathom-mask')) return true;
      return false;
    },
    closest: (sel) => {
      let cur = el;
      while (cur) {
        if (cur.matches(sel)) return cur;
        cur = cur.parentElement;
      }
      return null;
    },
  };
  el.childNodes = [...children];
  if (textContent) {
    el.childNodes.push({ nodeType: 3, nodeValue: textContent, parentElement: el });
  }
  for (const c of el.childNodes) c.parentElement = el;
  return el;
};

const secretInput = makeEl('input', { type: 'text', value: 'alice@example.com' });
const blockedDiv = makeEl('div', { class: 'blocked' }, [], 'Top Secret');
const publicP = makeEl('p', { id: 'headline' }, [], 'Welcome');
const ctaBtn = makeEl('button', { class: 'cta primary ' + 'x'.repeat(220) }, [], 'Buy Now');
const bodyEl = makeEl('body', {}, [secretInput, blockedDiv, publicP, ctaBtn]);
const rootEl = makeEl('html', {}, [bodyEl]);
rootEl.scrollHeight = 2000;
rootEl.clientHeight = 800;
rootEl.clientWidth = 1280;
bodyEl.scrollHeight = 2000;

const scriptAttrs = {
  'data-website-id': 'site-123',
  'data-capture-errors': 'true',
  'data-environment': 'prod',
  'data-release': 'v2.1.0',
};

const currentScript = {
  src: 'https://analytics.example.com/recorder.js',
  getAttribute: (k) => (Object.prototype.hasOwnProperty.call(scriptAttrs, k) ? scriptAttrs[k] : null),
};

const windowObj = {
  screen: { width: 1440, height: 900 },
  innerWidth: 1280,
  innerHeight: 800,
  pageXOffset: 0,
  pageYOffset: 600,
  navigator: { language: 'en-US', doNotTrack: null, msDoNotTrack: null },
  location: {
    hostname: 'app.example.com',
    pathname: '/pricing',
    search: '?plan=pro',
    href: 'https://app.example.com/pricing?plan=pro',
    origin: 'https://app.example.com',
  },
  document: {
    currentScript,
    title: 'Pricing',
    readyState: 'complete',
    visibilityState: 'visible',
    documentElement: rootEl,
    body: bodyEl,
    addEventListener: (ev, fn) => { (docListeners[ev] ||= []).push(fn); },
    removeEventListener: (ev, fn) => {
      docListeners[ev] = (docListeners[ev] || []).filter(f => f !== fn);
    },
  },
  fathom: {
    getSession: () => ({ cache: 'tok-99', website: 'site-123' }),
  },
  addEventListener: (ev, fn) => { (winListeners[ev] ||= []).push(fn); },
  removeEventListener: (ev, fn) => {
    winListeners[ev] = (winListeners[ev] || []).filter(f => f !== fn);
  },
  doNotTrack: null,
  name: '',
  localStorage: { getItem: () => null },
  fetch: async (url, init = {}) => {
    calls.push({ url, method: init.method || 'GET', keepalive: Boolean(init.keepalive), headers: init.headers || {}, body: init.body ? JSON.parse(init.body) : null });
    if (url.endsWith('/recorder')) {
      return {
        status: 200,
        json: async () => ({
          enabled: true,
          replayEnabled: true,
          heatmapEnabled: true,
          sampleRate: 1,
          heatmapSampleRate: 1,
          maskLevel: 'balanced',
          maxDuration: 1800,
          blockSelector: '.blocked',
        }),
      };
    }
    return { status: 200, json: async () => ({ ok: true }) };
  },
  URL,
  Promise,
  Date,
  Object,
  Array,
  String,
  Math,
  Set,
  WeakMap,
  setTimeout,
  clearTimeout,
  setInterval,
  clearInterval,
};
windowObj.window = windowObj;
windowObj.top = windowObj;

vm.runInNewContext(code, windowObj);

(async () => {
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, 'https://analytics.example.com/api/websites/site-123/recorder');
  assert.equal(calls[0].method, 'GET');

  // Trigger a click on ctaBtn and a blocked click on blockedDiv
  for (const fn of docListeners.click || []) {
    fn({ target: ctaBtn, clientX: 150, clientY: 220 });
    fn({ target: blockedDiv, clientX: 10, clientY: 10 });
  }

  // Trigger debounced scroll
  for (const fn of winListeners.scroll || []) {
    fn();
  }
  await new Promise((r) => setTimeout(r, 280));

  // Trigger error and duplicate error (should throttle duplicate)
  for (const fn of winListeners.error || []) {
    fn({ error: Object.assign(new TypeError('bad arg'), { stack: 'TypeError: bad arg\n  at app.js:1:2' }) });
    fn({ error: Object.assign(new TypeError('bad arg'), { stack: 'TypeError: bad arg\n  at app.js:1:2' }) });
  }
  for (const fn of winListeners.unhandledrejection || []) {
    fn({ reason: 'boom' });
  }

  // Trigger pagehide to flush and stop recording
  for (const fn of winListeners.pagehide || []) {
    fn();
  }
  await new Promise((r) => setTimeout(r, 20));

  const errorCalls = calls.filter(c => c.url === 'https://analytics.example.com/api/custom-send');
  assert.equal(errorCalls.length, 2);
  assert.equal(errorCalls[0].body.type, 'error');
  assert.equal(errorCalls[0].body.payload.website, 'site-123');
  assert.equal(errorCalls[0].body.payload.errorType, 'TypeError');
  assert.equal(errorCalls[0].body.payload.message, 'bad arg');
  assert.equal(errorCalls[0].body.payload.environment, 'prod');
  assert.equal(errorCalls[0].body.payload.release, 'v2.1.0');
  assert.equal(errorCalls[1].body.payload.errorType, 'UnhandledRejection');
  assert.equal(errorCalls[1].body.payload.message, 'boom');

  const recordCalls = calls.filter(c => c.url === 'https://analytics.example.com/api/record');
  assert.equal(recordCalls.length, 1);
  assert.equal(recordCalls[0].keepalive, true, 'pagehide unload flush must set keepalive: true');
  assert.equal(recordCalls[0].headers['x-fathom-cache'], 'tok-99');
  assert.equal(recordCalls[0].body.websiteId, 'site-123');
  assert.equal(recordCalls[0].body.chunkIndex, 0);

  const snapshot = recordCalls[0].body.events.find(e => e.type === 'snapshot');
  assert.ok(snapshot);
  const serializedStr = JSON.stringify(snapshot.dom);
  assert.ok(!serializedStr.includes('alice@example.com'), 'balanced mode must mask input value');
  assert.ok(!serializedStr.includes('Top Secret'), 'blockSelector must omit blocked subtree');
  assert.ok(serializedStr.includes('Welcome'), 'non-masked text should remain in balanced mode');

  assert.equal(recordCalls[0].body.heatmaps.length, 2);
  assert.equal(recordCalls[0].body.heatmaps[0].type, 'click');
  assert.ok(recordCalls[0].body.heatmaps[0].selector.length <= 200);
  assert.equal(recordCalls[0].body.heatmaps[1].type, 'scroll');
  assert.equal(recordCalls[0].body.heatmaps[1].scrollPct, 50);

  // Subsequent clicks after pagehide must not record
  for (const fn of docListeners.click || []) {
    fn({ target: ctaBtn, clientX: 50, clientY: 50 });
  }
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(calls.filter(c => c.url === 'https://analytics.example.com/api/record').length, 1);
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	cmd := exec.Command(nodeBin, "-e", harness, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node recorder behavioral harness failed: %v\n%s", err, out)
	}
}

func TestServedRecorderMaskLevelsAndHandshake(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed in PATH")
	}

	mux := http.NewServeMux()
	Register(mux, config.Config{})

	req := httptest.NewRequest(http.MethodGet, "/recorder.js", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /recorder.js status = %d, want %d", rec.Code, http.StatusOK)
	}

	scriptPath := filepath.Join(t.TempDir(), "recorder.js")
	if err := os.WriteFile(scriptPath, rec.Body.Bytes(), 0o600); err != nil {
		t.Fatalf("write temp recorder: %v", err)
	}

	harness := `
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');

const code = fs.readFileSync(process.argv[1], 'utf8');

const runCase = async ({ maskLevel, blockSelector, withFathom, fathomWebsite = 'site-456', dataCache }) => {
  const calls = [];
  const winListeners = {};
  const docListeners = {};

  const makeEl = (tag, attrs = {}, children = [], textContent = '') => {
    const el = {
      nodeType: 1,
      tagName: tag.toUpperCase(),
      id: attrs.id || '',
      className: attrs.class || '',
      type: attrs.type || '',
      attrs: { ...attrs },
      childNodes: [],
      parentElement: null,
      getAttribute: (k) => (Object.prototype.hasOwnProperty.call(el.attrs, k) ? el.attrs[k] : null),
      getAttributeNames: () => Object.keys(el.attrs),
      matches: (sel) => {
        if (sel === '[[[invalid') throw new SyntaxError('invalid selector');
        if (sel.includes('[data-fathom-mask]') && Object.prototype.hasOwnProperty.call(el.attrs, 'data-fathom-mask')) return true;
        return false;
      },
      closest: (sel) => {
        if (sel === '[[[invalid') throw new SyntaxError('invalid selector');
        let cur = el;
        while (cur) {
          if (cur.matches(sel)) return cur;
          cur = cur.parentElement;
        }
        return null;
      },
    };
    el.childNodes = [...children];
    if (textContent) el.childNodes.push({ nodeType: 3, nodeValue: textContent, parentElement: el });
    for (const c of el.childNodes) c.parentElement = el;
    return el;
  };

  const passInput = makeEl('input', { type: 'password', value: 'hunter2' });
  const ccAutoInput = makeEl('input', { type: 'text', autocomplete: 'billing cc-number', value: '4111-2222-3333-4444' });
  const cvvNameInput = makeEl('input', { type: 'text', name: 'cvv', value: '987' });
  const cardIdInput = makeEl('input', { type: 'text', id: 'cardHolder', value: 'card-secret-val' });
  const expInput = makeEl('input', { type: 'text', name: 'exp_date', value: '12/30' });
  const ibanInput = makeEl('input', { type: 'text', id: 'iban', value: 'DE89370400440532013000' });
  const routingInput = makeEl('input', { type: 'text', name: 'routingNumber', value: '021000021' });
  const textInput = makeEl('input', { type: 'text', value: 'visible-name' });
  const linkEl = makeEl('a', { href: 'https://app.example.com/reset?token=linktok123&code=cd9&plan=pro#top' }, [], 'Reset Link');
  const maskAttrSpan = makeEl('span', { 'data-fathom-mask': 'true' }, [], 'SSN-123');
  const plainP = makeEl('p', {}, [], 'Public Hello');
  const styleEl = makeEl('style', {}, [], '.x{color:red}');
  const bodyEl = makeEl('body', {}, [passInput, ccAutoInput, cvvNameInput, cardIdInput, expInput, ibanInput, routingInput, textInput, linkEl, maskAttrSpan, plainP, styleEl]);
  const rootEl = makeEl('html', {}, [bodyEl]);

  const scriptAttrs = { 'data-website-id': 'site-456' };
  if (dataCache) scriptAttrs['data-cache'] = dataCache;

  const windowObj = {
    screen: { width: 1280, height: 720 },
    innerWidth: 1280,
    innerHeight: 720,
    pageXOffset: 0,
    pageYOffset: 0,
    navigator: { language: 'en-US', doNotTrack: null, msDoNotTrack: null },
    location: {
      hostname: 'app.example.com',
      pathname: '/checkout',
      search: '?token=secTok&auth=au1&ticket=tk2&session=ss3&access_token=at4&key=ky5&secret=sc6&password=pw7&plan=pro',
      href: 'https://app.example.com/checkout?token=secTok&auth=au1&ticket=tk2&session=ss3&access_token=at4&key=ky5&secret=sc6&password=pw7&plan=pro',
      origin: 'https://app.example.com',
    },
    document: {
      currentScript: {
        src: 'https://analytics.example.com/recorder.js',
        getAttribute: (k) => (Object.prototype.hasOwnProperty.call(scriptAttrs, k) ? scriptAttrs[k] : null),
      },
      title: 'Checkout',
      readyState: 'complete',
      visibilityState: 'visible',
      documentElement: rootEl,
      body: bodyEl,
      addEventListener: (ev, fn) => { (docListeners[ev] ||= []).push(fn); },
      removeEventListener: (ev, fn) => { docListeners[ev] = (docListeners[ev] || []).filter(f => f !== fn); },
    },
    addEventListener: (ev, fn) => { (winListeners[ev] ||= []).push(fn); },
    removeEventListener: (ev, fn) => { winListeners[ev] = (winListeners[ev] || []).filter(f => f !== fn); },
    doNotTrack: null,
    name: '',
    localStorage: { getItem: () => null },
    fetch: async (url, init = {}) => {
      calls.push({ url, method: init.method || 'GET', keepalive: Boolean(init.keepalive), headers: init.headers || {}, body: init.body ? JSON.parse(init.body) : null });
      if (url.endsWith('/recorder')) {
        return {
          status: 200,
          json: async () => ({
            enabled: true,
            replayEnabled: true,
            heatmapEnabled: false,
            sampleRate: 1,
            heatmapSampleRate: 0,
            maskLevel,
            maxDuration: 1800,
            blockSelector,
          }),
        };
      }
      if (url.endsWith('/api/send')) {
        return { status: 200, json: async () => ({ cache: 'handshake-tok' }) };
      }
      return { status: 200, json: async () => ({ ok: true }) };
    },
    URL, Promise, Date, Object, Array, String, Math, Set, WeakMap,
    setTimeout, clearTimeout, setInterval, clearInterval,
  };
  if (withFathom) windowObj.fathom = { getSession: () => ({ cache: 'fathom-tok', website: fathomWebsite }) };
  windowObj.window = windowObj;
  windowObj.top = windowObj;

  vm.runInNewContext(code, windowObj);
  await new Promise(r => setTimeout(r, 20));

  windowObj.document.visibilityState = 'hidden';
  for (const fn of docListeners.visibilitychange || []) fn();
  await new Promise(r => setTimeout(r, 20));

  return calls;
};

(async () => {
  // Strict mode + invalid blockSelector + handshake fallback
  const strictCalls = await runCase({ maskLevel: 'strict', blockSelector: '[[[invalid', withFathom: false, dataCache: '' });
  const handshakeSend = strictCalls.find(c => c.url.endsWith('/api/send'));
  assert.ok(handshakeSend);
  assert.ok(!handshakeSend.body.payload.url.includes('secTok'), 'handshake URL must redact token param');
  assert.ok(handshakeSend.body.payload.url.includes('token=redacted'), 'handshake URL must replace sensitive param with redacted');
  assert.ok(handshakeSend.body.payload.url.includes('plan=pro'), 'handshake URL preserves harmless params');
  const strictRecord = strictCalls.find(c => c.url.endsWith('/api/record'));
  assert.ok(strictRecord);
  assert.equal(strictRecord.headers['x-fathom-cache'], 'handshake-tok');
  const strictJson = JSON.stringify(strictRecord.body.events[0].dom);
  assert.ok(!strictJson.includes('Public Hello'), 'strict must mask all text');
  assert.ok(!strictJson.includes('visible-name'), 'strict must mask all inputs');
  assert.ok(strictJson.includes('.x{color:red}'), 'strict preserves style tag contents');

  // Matching window.fathom session adopts token
  const matchCalls = await runCase({ maskLevel: 'minimal', blockSelector: '', withFathom: true, fathomWebsite: 'site-456', dataCache: '' });
  const matchRecord = matchCalls.find(c => c.url.endsWith('/api/record'));
  assert.ok(matchRecord);
  assert.equal(matchRecord.headers['x-fathom-cache'], 'fathom-tok');

  // Mismatched window.fathom session website must NOT adopt token
  const mismatchCalls = await runCase({ maskLevel: 'minimal', blockSelector: '', withFathom: true, fathomWebsite: 'other-site', dataCache: 'fallback-tok' });
  const mismatchRecord = mismatchCalls.find(c => c.url.endsWith('/api/record'));
  assert.ok(mismatchRecord);
  assert.equal(mismatchRecord.headers['x-fathom-cache'], 'fallback-tok');

  // Minimal mode + data-cache attribute
  const minCalls = await runCase({ maskLevel: 'minimal', blockSelector: '', withFathom: false, dataCache: 'attr-tok' });
  const minRecord = minCalls.find(c => c.url.endsWith('/api/record'));
  assert.ok(minRecord);
  assert.equal(minRecord.headers['x-fathom-cache'], 'attr-tok');
  const snapEvent = minRecord.body.events[0];
  for (const leaked of ['secTok', 'au1', 'tk2', 'ss3', 'at4', 'ky5', 'sc6', 'pw7']) {
    assert.ok(!snapEvent.url.includes(leaked), 'snapshot url leaked sensitive query param: ' + leaked);
  }
  assert.ok(snapEvent.url.includes('token=redacted') && snapEvent.url.includes('plan=pro'));
  const minJson = JSON.stringify(snapEvent.dom);
  assert.ok(!minJson.includes('hunter2'), 'minimal must mask password inputs');
  for (const paySecret of ['4111-2222-3333-4444', '987', 'card-secret-val', '12/30', 'DE89370400440532013000', '021000021']) {
    assert.ok(!minJson.includes(paySecret), 'minimal must mask payment input value: ' + paySecret);
  }
  assert.ok(!minJson.includes('linktok123') && !minJson.includes('cd9'), 'href attribute must redact sensitive query params');
  assert.ok(minJson.includes('token=redacted') && minJson.includes('code=redacted') && minJson.includes('plan=pro'));
  assert.ok(!minJson.includes('SSN-123'), 'minimal must mask [data-fathom-mask]');
  assert.ok(minJson.includes('visible-name'), 'minimal keeps non-password/non-payment input value');
  assert.ok(minJson.includes('Public Hello'), 'minimal keeps normal text');

  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	cmd := exec.Command(nodeBin, "-e", harness, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node recorder mask/handshake harness failed: %v\n%s", err, out)
	}
}

func TestServedRecorderBatchSlicingAndQueueBound(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed in PATH")
	}

	mux := http.NewServeMux()
	Register(mux, config.Config{})

	req := httptest.NewRequest(http.MethodGet, "/recorder.js", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /recorder.js status = %d, want %d", rec.Code, http.StatusOK)
	}

	scriptPath := filepath.Join(t.TempDir(), "recorder.js")
	if err := os.WriteFile(scriptPath, rec.Body.Bytes(), 0o600); err != nil {
		t.Fatalf("write temp recorder: %v", err)
	}

	harness := `
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');

const code = fs.readFileSync(process.argv[1], 'utf8');

const runQueueTest = async () => {
  const recordPosts = [];
  const docListeners = {};
  const winListeners = {};
  let intervalCb = null;
  let sessionCache = '';

  const btn = {
    nodeType: 1,
    tagName: 'BUTTON',
    id: 'go',
    className: '',
    childNodes: [],
    parentElement: null,
    getAttribute: () => null,
    getAttributeNames: () => [],
    matches: () => false,
    closest: () => null,
  };
  const bodyEl = {
    nodeType: 1, tagName: 'BODY', id: '', className: '', childNodes: [btn], parentElement: null,
    getAttribute: () => null, getAttributeNames: () => [], matches: () => false, closest: () => null,
  };
  btn.parentElement = bodyEl;
  const rootEl = {
    nodeType: 1, tagName: 'HTML', id: '', className: '', childNodes: [bodyEl], parentElement: null,
    getAttribute: () => null, getAttributeNames: () => [], matches: () => false, closest: () => null,
  };
  bodyEl.parentElement = rootEl;

  const windowObj = {
    screen: { width: 1280, height: 720 },
    innerWidth: 1280,
    innerHeight: 720,
    pageXOffset: 0,
    pageYOffset: 0,
    navigator: { language: 'en-US', doNotTrack: null, msDoNotTrack: null },
    location: {
      hostname: 'app.example.com',
      pathname: '/bulk',
      search: '',
      href: 'https://app.example.com/bulk',
      origin: 'https://app.example.com',
    },
    document: {
      currentScript: {
        src: 'https://analytics.example.com/recorder.js',
        getAttribute: (k) => (k === 'data-website-id' ? 'site-q' : null),
      },
      title: 'Bulk',
      readyState: 'complete',
      visibilityState: 'visible',
      documentElement: rootEl,
      body: bodyEl,
      addEventListener: (ev, fn) => { (docListeners[ev] ||= []).push(fn); },
      removeEventListener: () => {},
    },
    fathom: {
      getSession: () => (sessionCache ? { cache: sessionCache } : null),
    },
    addEventListener: (ev, fn) => { (winListeners[ev] ||= []).push(fn); },
    removeEventListener: () => {},
    doNotTrack: null,
    name: '',
    localStorage: { getItem: () => null },
    fetch: async (url, init = {}) => {
      if (url.endsWith('/recorder')) {
        return {
          status: 200,
          json: async () => ({
            enabled: true,
            replayEnabled: true,
            heatmapEnabled: true,
            sampleRate: 1,
            heatmapSampleRate: 1,
            maskLevel: 'minimal',
            maxDuration: 1800,
            blockSelector: '',
          }),
        };
      }
      if (url.endsWith('/api/record')) {
        recordPosts.push(JSON.parse(init.body));
      }
      return { status: 200, json: async () => ({ ok: true }) };
    },
    URL, Promise, Date, Object, Array, String, Math, Set, WeakMap,
    setTimeout, clearTimeout,
    setInterval: (fn) => { intervalCb = fn; return 1; },
    clearInterval: () => {},
  };
  windowObj.window = windowObj;
  windowObj.top = windowObj;

  vm.runInNewContext(code, windowObj);
  await new Promise(r => setTimeout(r, 20));
  assert.ok(typeof intervalCb === 'function', 'expected flush interval registered');

  // With empty session cache, enqueue 700 click events (1 snapshot already queued => 701 events total, 700 heatmaps).
  // Queue cap (600) must drop oldest items so at most 600 events and 600 heatmaps remain buffered.
  for (let i = 0; i < 700; i += 1) {
    for (const fn of docListeners.click || []) {
      fn({ target: btn, clientX: i, clientY: 10 });
    }
    if (i % 100 === 0) {
      await new Promise(r => setTimeout(r, 5));
    }
  }
  assert.equal(recordPosts.length, 0, 'must not post without cache token');

  // Enable cache token and drive flush ticks: each POST must contain <= 200 events and <= 200 heatmaps.
  sessionCache = 'tok-capped';
  for (let t = 0; t < 5; t += 1) {
    intervalCb();
    await new Promise(r => setTimeout(r, 15));
  }

  assert.equal(recordPosts.length, 3, '600 capped items should drain in exactly 3 batches of 200, got ' + recordPosts.length);
  let totalEvents = 0;
  let totalHeatmaps = 0;
  for (const post of recordPosts) {
    assert.ok(post.events.length <= 200, 'events batch exceeded 200: ' + post.events.length);
    assert.ok(post.heatmaps.length <= 200, 'heatmaps batch exceeded 200: ' + post.heatmaps.length);
    totalEvents += post.events.length;
    totalHeatmaps += post.heatmaps.length;
  }
  assert.equal(totalEvents, 600);
  assert.equal(totalHeatmaps, 600);
  // Oldest items (x < 100) were dropped when capped at 600.
  assert.equal(recordPosts[0].events[0].x, 100);
  assert.equal(recordPosts[2].events[199].x, 699);
};

runQueueTest().then(() => process.exit(0)).catch((err) => {
  console.error(err);
  process.exit(1);
});
`

	cmd := exec.Command(nodeBin, "-e", harness, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node recorder batch slicing/queue bound harness failed: %v\n%s", err, out)
	}
}

func TestServedRecorderContentEditableKeepaliveAndRequeue(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed in PATH")
	}

	mux := http.NewServeMux()
	Register(mux, config.Config{})

	req := httptest.NewRequest(http.MethodGet, "/recorder.js", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /recorder.js status = %d, want %d", rec.Code, http.StatusOK)
	}

	scriptPath := filepath.Join(t.TempDir(), "recorder.js")
	if err := os.WriteFile(scriptPath, rec.Body.Bytes(), 0o600); err != nil {
		t.Fatalf("write temp recorder: %v", err)
	}

	harness := `
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');

const code = fs.readFileSync(process.argv[1], 'utf8');

const makeEl = (tag, attrs = {}, children = [], textContent = '', extra = {}) => {
  const el = {
    nodeType: 1,
    tagName: tag.toUpperCase(),
    id: attrs.id || '',
    className: attrs.class || '',
    type: attrs.type || '',
    attrs: { ...attrs },
    childNodes: [],
    parentElement: null,
    getAttribute: (k) => (Object.prototype.hasOwnProperty.call(el.attrs, k) ? el.attrs[k] : null),
    getAttributeNames: () => Object.keys(el.attrs),
    matches: () => false,
    closest: () => null,
    ...extra,
  };
  el.childNodes = [...children];
  if (textContent) el.childNodes.push({ nodeType: 3, nodeValue: textContent, parentElement: el });
  for (const c of el.childNodes) c.parentElement = el;
  return el;
};

// Case 1: contenteditable masking in balanced mode + keepalive false on interval + requeue on 503 + drop on 401
const runRequeueAndContentEditable = async () => {
  const nonEditableSpan = makeEl('span', { contenteditable: 'false' }, [], 'Public Badge');
  const nestedEditableP = makeEl('p', {}, [], 'Nested Draft Secret');
  const editableAttrDiv = makeEl('div', { contenteditable: 'true' }, [nestedEditableP, nonEditableSpan], 'Direct Editable Secret');
  const editablePropDiv = makeEl('div', {}, [], 'Prop Editable Secret', { isContentEditable: true });
  const btn = makeEl('button', { id: 'act' }, [], 'Click Me');
  const bodyEl = makeEl('body', {}, [editableAttrDiv, editablePropDiv, btn]);
  const rootEl = makeEl('html', {}, [bodyEl]);

  const docListeners = {};
  const winListeners = {};
  let intervalCb = null;
  const posts = [];
  const nextStatuses = [503, 200, 401, 200];

  const windowObj = {
    screen: { width: 1280, height: 720 },
    innerWidth: 1280,
    innerHeight: 720,
    pageXOffset: 0,
    pageYOffset: 0,
    navigator: { language: 'en-US', doNotTrack: null, msDoNotTrack: null },
    location: {
      hostname: 'app.example.com',
      pathname: '/editor',
      search: '',
      href: 'https://app.example.com/editor',
      origin: 'https://app.example.com',
    },
    document: {
      currentScript: {
        src: 'https://analytics.example.com/recorder.js',
        getAttribute: (k) => (k === 'data-website-id' ? 'site-ce' : null),
      },
      title: 'Editor',
      readyState: 'complete',
      visibilityState: 'visible',
      documentElement: rootEl,
      body: bodyEl,
      addEventListener: (ev, fn) => { (docListeners[ev] ||= []).push(fn); },
      removeEventListener: () => {},
    },
    fathom: { getSession: () => ({ cache: 'tok-ce' }) },
    addEventListener: (ev, fn) => { (winListeners[ev] ||= []).push(fn); },
    removeEventListener: () => {},
    doNotTrack: null,
    name: '',
    localStorage: { getItem: () => null },
    fetch: async (url, init = {}) => {
      if (url.endsWith('/recorder')) {
        return {
          status: 200,
          ok: true,
          json: async () => ({
            enabled: true,
            replayEnabled: true,
            heatmapEnabled: false,
            sampleRate: 1,
            heatmapSampleRate: 0,
            maskLevel: 'balanced',
            maxDuration: 1800,
            blockSelector: '',
          }),
        };
      }
      const status = nextStatuses.length ? nextStatuses.shift() : 200;
      posts.push({
        status,
        keepalive: Boolean(init.keepalive),
        body: JSON.parse(init.body),
      });
      return { status, ok: status >= 200 && status < 300, json: async () => ({}) };
    },
    URL, Promise, Date, Object, Array, String, Math, Set, WeakMap,
    setTimeout, clearTimeout,
    setInterval: (fn) => { intervalCb = fn; return 1; },
    clearInterval: () => {},
  };
  windowObj.window = windowObj;
  windowObj.top = windowObj;

  vm.runInNewContext(code, windowObj);
  await new Promise(r => setTimeout(r, 20));
  assert.ok(typeof intervalCb === 'function');

  // 1st interval flush gets 503 -> must have keepalive: false and re-queue snapshot!
  intervalCb();
  await new Promise(r => setTimeout(r, 20));
  assert.equal(posts.length, 1);
  assert.equal(posts[0].status, 503);
  assert.equal(posts[0].keepalive, false, 'interval flush must set keepalive: false');

  // Add a click event, then 2nd interval flush gets 200 -> must contain re-queued snapshot + click!
  for (const fn of docListeners.click || []) {
    fn({ target: btn, clientX: 42, clientY: 84 });
  }
  intervalCb();
  await new Promise(r => setTimeout(r, 20));
  assert.equal(posts.length, 2);
  assert.equal(posts[1].status, 200);
  assert.equal(posts[1].keepalive, false);
  assert.equal(posts[1].body.events.length, 2);
  assert.equal(posts[1].body.events[0].type, 'snapshot', 're-queued snapshot must be at front');
  assert.equal(posts[1].body.events[1].type, 'click');

  const domStr = JSON.stringify(posts[1].body.events[0].dom);
  assert.ok(!domStr.includes('Direct Editable Secret'), 'balanced must mask [contenteditable] text');
  assert.ok(!domStr.includes('Nested Draft Secret'), 'balanced must mask descendant text inside [contenteditable]');
  assert.ok(!domStr.includes('Prop Editable Secret'), 'balanced must mask el.isContentEditable=true text');
  assert.ok(domStr.includes('Public Badge'), 'balanced must NOT mask [contenteditable="false"] subtree');
  assert.ok(domStr.includes('Click Me'), 'balanced preserves normal button text');

  // Permanent 401 drops events instead of infinite-looping
  for (const fn of docListeners.click || []) {
    fn({ target: btn, clientX: 111, clientY: 222 });
  }
  intervalCb();
  await new Promise(r => setTimeout(r, 20));
  assert.equal(posts.length, 3);
  assert.equal(posts[2].status, 401);

  // Subsequent flush has empty queue -> no 4th post
  intervalCb();
  await new Promise(r => setTimeout(r, 20));
  assert.equal(posts.length, 3, '401 must drop events and not re-queue');

  // Unload flush via pagehide sets keepalive: true
  for (const fn of docListeners.click || []) {
    fn({ target: btn, clientX: 333, clientY: 444 });
  }
  for (const fn of winListeners.pagehide || []) fn();
  await new Promise(r => setTimeout(r, 20));
  assert.equal(posts.length, 4);
  assert.equal(posts[3].keepalive, true, 'pagehide unload flush must set keepalive: true');
};

// Case 2: Byte budget caps (<= 256 KiB normal, <= 55 KiB on unload)
const runByteBudgetTest = async () => {
  const longText = 'A'.repeat(4000);
  const btn = makeEl('button', { id: 'big-' + longText.slice(0, 30) }, [], 'Go');
  const bodyEl = makeEl('body', {}, [btn]);
  const rootEl = makeEl('html', {}, [bodyEl]);

  const docListeners = {};
  const winListeners = {};
  let intervalCb = null;
  const posts = [];

  const windowObj = {
    screen: { width: 1280, height: 720 },
    innerWidth: 1280,
    innerHeight: 720,
    pageXOffset: 0,
    pageYOffset: 0,
    navigator: { language: 'en-US', doNotTrack: null, msDoNotTrack: null },
    location: {
      hostname: 'app.example.com',
      pathname: '/' + longText,
      search: '',
      href: 'https://app.example.com/' + longText,
      origin: 'https://app.example.com',
    },
    document: {
      currentScript: {
        src: 'https://analytics.example.com/recorder.js',
        getAttribute: (k) => (k === 'data-website-id' ? 'site-bytes' : null),
      },
      title: 'Bytes',
      readyState: 'complete',
      visibilityState: 'visible',
      documentElement: rootEl,
      body: bodyEl,
      addEventListener: (ev, fn) => { (docListeners[ev] ||= []).push(fn); },
      removeEventListener: () => {},
    },
    fathom: { getSession: () => ({ cache: 'tok-bytes' }) },
    addEventListener: (ev, fn) => { (winListeners[ev] ||= []).push(fn); },
    removeEventListener: () => {},
    doNotTrack: null,
    name: '',
    localStorage: { getItem: () => null },
    fetch: async (url, init = {}) => {
      if (url.endsWith('/recorder')) {
        return {
          status: 200,
          ok: true,
          json: async () => ({
            enabled: true,
            replayEnabled: true,
            heatmapEnabled: false,
            sampleRate: 1,
            heatmapSampleRate: 0,
            maskLevel: 'minimal',
            maxDuration: 1800,
            blockSelector: '',
          }),
        };
      }
      posts.push({
        keepalive: Boolean(init.keepalive),
        byteLen: Buffer.byteLength(init.body, 'utf8'),
        body: JSON.parse(init.body),
      });
      return { status: 200, ok: true, json: async () => ({ ok: true }) };
    },
    URL, Promise, Date, Object, Array, String, Math, Set, WeakMap,
    setTimeout, clearTimeout,
    setInterval: (fn) => { intervalCb = fn; return 1; },
    clearInterval: () => {},
  };
  windowObj.window = windowObj;
  windowObj.top = windowObj;

  vm.runInNewContext(code, windowObj);
  await new Promise(r => setTimeout(r, 20));

  // Queue 90 clicks (~360 KB total with 4 KB url each)
  for (let i = 0; i < 90; i += 1) {
    for (const fn of docListeners.click || []) fn({ target: btn, clientX: i, clientY: i });
  }
  intervalCb();
  await new Promise(r => setTimeout(r, 20));

  assert.ok(posts.length >= 1);
  assert.equal(posts[0].keepalive, false);
  assert.ok(posts[0].byteLen <= 256 * 1024, 'normal batch exceeded 256 KiB: ' + posts[0].byteLen);
  assert.ok(posts[0].body.events.length < 91, 'expected normal batch to slice under 256 KiB');

  // Unload flush must stay <= 55 KiB and set keepalive: true
  for (const fn of winListeners.pagehide || []) fn();
  await new Promise(r => setTimeout(r, 20));
  const unloadPost = posts[posts.length - 1];
  assert.equal(unloadPost.keepalive, true);
  assert.ok(unloadPost.byteLen <= 55 * 1024, 'unload batch exceeded 55 KiB: ' + unloadPost.byteLen);
};

Promise.all([runRequeueAndContentEditable(), runByteBudgetTest()])
  .then(() => process.exit(0))
  .catch((err) => {
    console.error(err);
    process.exit(1);
  });
`

	cmd := exec.Command(nodeBin, "-e", harness, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node recorder contenteditable/keepalive/requeue harness failed: %v\n%s", err, out)
	}
}

func TestServedRecorderURLAttributeAndMutationRedaction(t *testing.T) {
	scriptPath := serveTrackerScriptTemp(t, "/recorder.js", "/api/send")
	harness := `
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');

const code = fs.readFileSync(process.argv[1], 'utf8');

const makeEl = (tag, attrs = {}, children = [], textContent = '') => {
  const el = {
    nodeType: 1,
    tagName: tag.toUpperCase(),
    id: attrs.id || '',
    className: attrs.class || '',
    type: attrs.type || '',
    attrs: { ...attrs },
    childNodes: [],
    parentElement: null,
    getAttribute: (k) => (Object.prototype.hasOwnProperty.call(el.attrs, k) ? el.attrs[k] : null),
    getAttributeNames: () => Object.keys(el.attrs),
    matches: () => false,
    closest: () => null,
  };
  el.childNodes = [...children];
  if (textContent) el.childNodes.push({ nodeType: 3, nodeValue: textContent, parentElement: el });
  for (const c of el.childNodes) c.parentElement = el;
  return el;
};

(async () => {
  const linkEl = makeEl('a', {
    href: 'https://app.example.com/auth?plan=pro#access_token=hrefHashTok&refresh_token=hrefRefTok',
  }, [], 'Auth Link');
  const hashRouteLink = makeEl('a', {
    href: 'https://app.example.com/#/reset?token=hashRouteTok&plan=pro',
  }, [], 'Hash Route');
  const formEl = makeEl('form', {
    id: 'pay-form',
    action: 'https://app.example.com/submit?token=actTok&sig=actSig&plan=pro',
  });
  const imgEl = makeEl('img', {
    id: 'hero-img',
    src: 'https://cdn.example.com/px.png?api_key=srcKey&plan=pro',
    srcset: 'https://cdn.example.com/a.png?token=ss1&plan=pro 1x, https://cdn.example.com/b.png?signature=ss2 2x',
  });
  const btnEl = makeEl('button', {
    formaction: 'https://app.example.com/pay?client_secret=faSec&otp=123456&plan=pro',
  }, [], 'Pay');
  const videoEl = makeEl('video', {
    poster: 'https://cdn.example.com/p.jpg?auth=pAuth&plan=pro',
  });
  const objEl = makeEl('object', {
    data: 'https://cdn.example.com/doc.pdf?jwt=dJwt',
  });
  const useEl = makeEl('use', {
    'xlink:href': 'https://cdn.example.com/icon.svg?csrf=xCsrf',
  });
  const quoteEl = makeEl('blockquote', {
    cite: 'https://app.example.com/quote?bearer=cBear',
  });
  const bodyEl = makeEl('body', {}, [linkEl, hashRouteLink, formEl, imgEl, btnEl, videoEl, objEl, useEl, quoteEl]);
  const rootEl = makeEl('html', {}, [bodyEl]);

  const docListeners = {};
  const winListeners = {};
  const calls = [];
  let observerCb = null;

  const windowObj = {
    screen: { width: 1280, height: 720 },
    innerWidth: 1280,
    innerHeight: 720,
    pageXOffset: 0,
    pageYOffset: 0,
    navigator: { language: 'en-US', doNotTrack: null, msDoNotTrack: null },
    location: {
      hostname: 'app.example.com',
      pathname: '/oauth/callback',
      search: '?apikey=locAK&passwd=locPW&pwd=locPwd&id_token=locID&session_id=locSid&plan=pro',
      href: 'https://app.example.com/oauth/callback?apikey=locAK&passwd=locPW&pwd=locPwd&id_token=locID&session_id=locSid&plan=pro#access_token=locHashTok',
      origin: 'https://app.example.com',
    },
    document: {
      currentScript: {
        src: 'https://analytics.example.com/recorder.js',
        getAttribute: (k) => (k === 'data-website-id' ? 'site-redact' : null),
      },
      title: 'Callback',
      readyState: 'complete',
      visibilityState: 'visible',
      documentElement: rootEl,
      body: bodyEl,
      addEventListener: (ev, fn) => { (docListeners[ev] ||= []).push(fn); },
      removeEventListener: (ev, fn) => { docListeners[ev] = (docListeners[ev] || []).filter(f => f !== fn); },
    },
    addEventListener: (ev, fn) => { (winListeners[ev] ||= []).push(fn); },
    removeEventListener: (ev, fn) => { winListeners[ev] = (winListeners[ev] || []).filter(f => f !== fn); },
    MutationObserver: function (cb) {
      observerCb = cb;
      return { observe: () => {}, disconnect: () => {} };
    },
    doNotTrack: null,
    name: '',
    localStorage: { getItem: () => null },
    fetch: async (url, init = {}) => {
      calls.push({ url, body: init.body ? JSON.parse(init.body) : null });
      if (url.endsWith('/recorder')) {
        return {
          status: 200,
          ok: true,
          json: async () => ({
            enabled: true,
            replayEnabled: true,
            heatmapEnabled: false,
            sampleRate: 1,
            heatmapSampleRate: 0,
            maskLevel: 'minimal',
            maxDuration: 1800,
            blockSelector: '',
          }),
        };
      }
      if (url.endsWith('/api/send')) {
        return { status: 200, ok: true, json: async () => ({ cache: 'redact-tok' }) };
      }
      return { status: 200, ok: true, json: async () => ({ ok: true }) };
    },
    URL, Promise, Date, Object, Array, String, Math, Set, WeakMap,
    setTimeout, clearTimeout, setInterval, clearInterval,
  };
  windowObj.window = windowObj;
  windowObj.top = windowObj;

  vm.runInNewContext(code, windowObj);
  await new Promise(r => setTimeout(r, 20));
  assert.equal(typeof observerCb, 'function', 'MutationObserver callback must be registered');

  // Mutate action, src, and srcset attributes and notify observer
  formEl.attrs.action = 'https://app.example.com/submit2?token=mutActTok&refresh_token=mutRt&plan=pro#access_token=mutHash';
  imgEl.attrs.src = 'https://cdn.example.com/new.png?api_key=mutSrcKey&plan=pro';
  imgEl.attrs.srcset = 'https://cdn.example.com/c.png?sig=mutSetSig&plan=pro 1x';
  observerCb([
    { type: 'attributes', target: formEl, attributeName: 'action' },
    { type: 'attributes', target: imgEl, attributeName: 'src' },
    { type: 'attributes', target: imgEl, attributeName: 'srcset' },
  ]);

  windowObj.document.visibilityState = 'hidden';
  for (const fn of docListeners.visibilitychange || []) fn();
  await new Promise(r => setTimeout(r, 20));

  const handshake = calls.find(c => c.url.endsWith('/api/send'));
  assert.ok(handshake, 'expected handshake /api/send call');
  assert.ok(!handshake.body.payload.url.includes('locHashTok'), 'handshake location.href must redact #access_token');
  assert.ok(handshake.body.payload.url.includes('#access_token=redacted'), 'handshake location.href must replace #access_token with redacted');
  assert.ok(handshake.body.payload.url.includes('plan=pro'), 'handshake url preserves plan=pro');

  const recordCall = calls.find(c => c.url.endsWith('/api/record'));
  assert.ok(recordCall, 'expected /api/record payload');
  const fullRecordJson = JSON.stringify(recordCall.body);

  const leakedSecrets = [
    'hrefHashTok', 'hrefRefTok', 'hashRouteTok', 'actTok', 'actSig', 'srcKey',
    'ss1', 'ss2', 'faSec', '123456', 'pAuth', 'dJwt', 'xCsrf', 'cBear',
    'locAK', 'locPW', 'locPwd', 'locID', 'locSid', 'locHashTok',
    'mutActTok', 'mutRt', 'mutHash', 'mutSrcKey', 'mutSetSig',
  ];
  for (const sec of leakedSecrets) {
    assert.ok(!fullRecordJson.includes(sec), 'record payload leaked secret: ' + sec);
  }

  const snapDom = JSON.stringify(recordCall.body.events[0].dom);
  for (const expected of [
    'access_token=redacted',
    'refresh_token=redacted',
    'token=redacted',
    'sig=redacted',
    'api_key=redacted',
    'signature=redacted',
    'client_secret=redacted',
    'otp=redacted',
    'auth=redacted',
    'jwt=redacted',
    'csrf=redacted',
    'bearer=redacted',
    'plan=pro',
  ]) {
    assert.ok(snapDom.includes(expected), 'snapshot DOM missing expected redacted/benign token: ' + expected);
  }

  const mutEvent = recordCall.body.events.find(e => e.type === 'mutation');
  assert.ok(mutEvent && Array.isArray(mutEvent.attrs) && mutEvent.attrs.length === 3, 'expected 3 attribute mutations');
  const actionMut = mutEvent.attrs.find(a => a.name === 'action');
  const srcMut = mutEvent.attrs.find(a => a.name === 'src');
  const srcsetMut = mutEvent.attrs.find(a => a.name === 'srcset');
  assert.equal(actionMut.value, 'https://app.example.com/submit2?token=redacted&refresh_token=redacted&plan=pro#access_token=redacted');
  assert.equal(srcMut.value, 'https://cdn.example.com/new.png?api_key=redacted&plan=pro');
  assert.equal(srcsetMut.value, 'https://cdn.example.com/c.png?sig=redacted&plan=pro 1x');

  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	runNodeHarness(t, scriptPath, harness)
}

func serveTrackerScriptTemp(t *testing.T, route, collectEndpoint string) string {
	t.Helper()
	mux := http.NewServeMux()
	Register(mux, config.Config{
		CollectAPIEndpoint: collectEndpoint,
	})

	req := httptest.NewRequest(http.MethodGet, route, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want %d", route, rec.Code, http.StatusOK)
	}

	p := filepath.Join(t.TempDir(), filepath.Base(route))
	if err := os.WriteFile(p, rec.Body.Bytes(), 0o600); err != nil {
		t.Fatalf("write temp %s: %v", route, err)
	}
	return p
}

func runNodeHarness(t *testing.T, scriptPath, harness string) {
	t.Helper()
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed in PATH")
	}

	cmd := exec.Command(nodeBin, "-e", harness, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node harness failed: %v\n%s", err, out)
	}
}

func TestServedScriptsContainNoUmamiOrHardcodedURLs(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, config.Config{})

	for _, route := range []string{"/script.js", "/recorder.js"} {
		req := httptest.NewRequest(http.MethodGet, route, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want %d", route, rec.Code, http.StatusOK)
		}

		lower := strings.ToLower(rec.Body.String())
		if strings.Contains(lower, "umami") {
			t.Fatalf("served %s must not contain case-insensitive substring 'umami'", route)
		}
		if strings.Contains(lower, "http://") || strings.Contains(lower, "https://") {
			t.Fatalf("served %s must not contain hardcoded http:// or https:// literals", route)
		}
	}
}

func TestServedScriptConfigAndPrecedenceWithNode(t *testing.T) {
	scriptPath := serveTrackerScriptTemp(t, "/script.js", "/api/send")
	harness := `
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');

const code = fs.readFileSync(process.argv[1], 'utf8');

const makeEnv = ({
  attrs = null,
  scriptSrc = 'https://cdn.example.com/script.js',
  fathomConfig = undefined,
  existingFathom = undefined,
  readyState = 'complete',
  href = 'https://app.example.com/pricing?plan=pro#top',
  referrer = 'https://app.example.com/home?from=nav#sec',
} = {}) => {
  const calls = [];
  const docListeners = {};
  const winListeners = {};
  let nextResponse = { cache: 'tok-init' };

  const currentScript = attrs
    ? {
        src: scriptSrc,
        getAttribute: (k) => (Object.prototype.hasOwnProperty.call(attrs, k) ? attrs[k] : null),
      }
    : null;

  const windowObj = {
    screen: { width: 1920, height: 1080 },
    navigator: { language: 'en-US', doNotTrack: null, msDoNotTrack: null },
    location: {
      hostname: 'app.example.com',
      href,
      origin: href.startsWith('https://') ? 'https://app.example.com' : 'null',
    },
    history: {
      pushState: function () {},
      replaceState: function () {},
    },
    document: {
      currentScript,
      referrer,
      title: 'Pricing',
      readyState,
      visibilityState: 'visible',
      addEventListener: (ev, fn) => { (docListeners[ev] ||= []).push(fn); },
    },
    addEventListener: (ev, fn) => { (winListeners[ev] ||= []).push(fn); },
    doNotTrack: null,
    name: '',
    localStorage: { getItem: () => null },
    fetch: async (url, init) => {
      calls.push({ url, init, body: JSON.parse(init.body) });
      return { json: async () => nextResponse };
    },
    URL, Promise, Date, Object, Array, String, Math, Map, Set,
    setTimeout, clearTimeout,
  };
  if (fathomConfig !== undefined) windowObj.fathomConfig = fathomConfig;
  if (existingFathom !== undefined) windowObj.fathom = existingFathom;
  windowObj.window = windowObj;
  windowObj.top = windowObj;
  windowObj.document.defaultView = windowObj;

  return {
    windowObj,
    calls,
    docListeners,
    setNextResponse: (r) => { nextResponse = r; },
    run: () => vm.runInNewContext(code, windowObj),
  };
};

(async () => {
  // 1. Missing both currentScript and fathomConfig.websiteId -> early return
  {
    const env = makeEnv({ attrs: null, fathomConfig: {} });
    env.run();
    await new Promise((r) => setTimeout(r, 15));
    assert.equal(env.calls.length, 0);
    assert.equal(env.windowObj.fathom, undefined);
  }

  // 2. window.fathomConfig without currentScript + pre-existing window.fathom preserved
  {
    const sentinel = { custom: true };
    const env = makeEnv({
      attrs: null,
      fathomConfig: {
        websiteId: 'cfg-site',
        hostUrl: 'https://cfg-collector.example.com/',
        tag: 'cfg-tag',
      },
      existingFathom: sentinel,
    });
    env.run();
    await new Promise((r) => setTimeout(r, 15));
    assert.equal(env.windowObj.fathom, sentinel);
    assert.equal(env.calls.length, 1);
    assert.equal(env.calls[0].url, 'https://cfg-collector.example.com/api/send');
    assert.equal(env.calls[0].init.headers['x-fathom-website-id'], 'cfg-site');
    assert.equal(env.calls[0].body.payload.tag, 'cfg-tag');
  }

  // 3. data-* attributes take precedence over window.fathomConfig + distinct-id + exclude-search/hash + cache preservation
  {
    const env = makeEnv({
      attrs: {
        'data-website-id': 'attr-site',
        'data-host-url': 'https://attr-collector.example.com',
        'data-tag': 'attr-tag',
        'data-distinct-id': 'user-init',
        'data-exclude-search': 'true',
        'data-exclude-hash': 'true',
      },
      fathomConfig: {
        websiteId: 'cfg-site',
        hostUrl: 'https://cfg-collector.example.com',
        tag: 'cfg-tag',
        excludeSearch: false,
      },
      readyState: 'loading',
    });
    env.run();
    await new Promise((r) => setTimeout(r, 15));
    assert.equal(env.calls.length, 0, 'loading readyState defers boot');

    env.windowObj.document.readyState = 'complete';
    for (const fn of env.docListeners.readystatechange || []) fn();
    await new Promise((r) => setTimeout(r, 20));

    assert.equal(env.calls.length, 2, 'auto-pageview + distinct-id identify must both fire');
    const pv = env.calls.find((c) => c.body.type === 'event');
    const idCall = env.calls.find((c) => c.body.type === 'identify');
    assert.ok(pv && idCall);
    assert.equal(pv.url, 'https://attr-collector.example.com/api/send');
    assert.equal(pv.body.payload.website, 'attr-site');
    assert.equal(pv.body.payload.tag, 'attr-tag');
    assert.equal(pv.body.payload.url, 'https://app.example.com/pricing');
    assert.equal(pv.body.payload.referrer, '/home');
    assert.equal(pv.body.payload.id, 'user-init');
    assert.equal(idCall.body.payload.id, 'user-init');

    // Server omits cache in subsequent response -> existing cache must NOT be clobbered
    assert.equal(env.windowObj.fathom.getSession().cache, 'tok-init');
    env.setNextResponse({ ok: true });
    await env.windowObj.fathom.identify({ id: 'user-obj', plan: 'team' });
    assert.equal(env.windowObj.fathom.getSession().cache, 'tok-init');
    assert.equal(env.calls[2].body.payload.id, 'user-obj');
    assert.equal(env.calls[2].body.payload.data.plan, 'team');
    await env.windowObj.fathom.track('next-evt');
    assert.equal(env.calls[3].init.headers['x-fathom-cache'], 'tok-init');
    assert.equal(env.calls[3].body.payload.id, 'user-obj');
  }

  // 4. Null-origin script.src filename stripping fallback + external referrer + salt rotations
  {
    for (const [rotation, expectedLen] of [
      ['hourly', 13],
      ['daily', 10],
      ['weekly', 10],
      ['monthly', 7],
    ]) {
      const env = makeEnv({
        attrs: {
          'data-website-id': 'site-rot',
          'data-salt-rotation': rotation,
        },
        scriptSrc: 'file:///opt/fathom/script.js',
        referrer: 'https://external.example.org/blog?q=1',
      });
      env.run();
      await new Promise((r) => setTimeout(r, 15));
      assert.equal(env.calls.length, 1);
      assert.equal(env.calls[0].url, 'file:///opt/fathom/api/send');
      assert.equal(env.calls[0].body.payload.referrer, 'https://external.example.org/blog?q=1');
      assert.equal(env.calls[0].body.payload.salt.length, expectedLen, 'rotation ' + rotation);
      if (rotation === 'weekly') {
        const d = new Date(env.calls[0].body.payload.salt + 'T00:00:00Z');
        assert.equal(d.getUTCDay(), 0, 'weekly salt must roll back to Sunday UTC');
      }
    }
  }
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	runNodeHarness(t, scriptPath, harness)
}

func TestServedScriptClicksBeforeSendAndSPAWithNode(t *testing.T) {
	scriptPath := serveTrackerScriptTemp(t, "/script.js", "/api/send")
	harness := `
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');

const code = fs.readFileSync(process.argv[1], 'utf8');

const makeEl = (tag, attrs = {}, parent = null) => ({
  tagName: tag.toUpperCase(),
  parentElement: parent,
  getAttribute: (k) => (Object.prototype.hasOwnProperty.call(attrs, k) ? attrs[k] : null),
  getAttributeNames: () => Object.keys(attrs),
});

(async () => {
  const calls = [];
  const docListeners = {};
  const winListeners = {};
  let beforeSendImpl = null;

  const windowObj = {
    screen: { width: 1280, height: 800 },
    navigator: { language: 'en-US', doNotTrack: null, msDoNotTrack: null },
    location: {
      hostname: 'app.example.com',
      href: 'https://app.example.com/start',
      origin: 'https://app.example.com',
    },
    history: {
      pushState: function () {},
      replaceState: function () {},
    },
    document: {
      currentScript: {
        src: 'https://analytics.example.com/script.js',
        getAttribute: (k) =>
          ({
            'data-website-id': 'site-spa',
            'data-before-send': 'myBeforeSend',
          }[k] ?? null),
      },
      referrer: '',
      title: 'Start',
      readyState: 'complete',
      visibilityState: 'visible',
      addEventListener: (ev, fn) => { (docListeners[ev] ||= []).push(fn); },
    },
    addEventListener: (ev, fn) => { (winListeners[ev] ||= []).push(fn); },
    myBeforeSend: (type, payload) => (beforeSendImpl ? beforeSendImpl(type, payload) : payload),
    doNotTrack: null,
    name: '',
    localStorage: { getItem: () => null },
    fetch: async (url, init) => {
      calls.push({ url, init, body: JSON.parse(init.body) });
      return { json: async () => ({ cache: 'tok-spa' }) };
    },
    URL, Promise, Date, Object, Array, String, Math, Map, Set,
    setTimeout, clearTimeout,
  };
  windowObj.window = windowObj;
  windowObj.top = windowObj;
  windowObj.document.defaultView = windowObj;

  vm.runInNewContext(code, windowObj);
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(calls.length, 1);

  // 1. Declarative click on nested span inside [data-fathom-event] button
  const btn = makeEl('button', {
    'data-fathom-event': 'signup-cta',
    'data-fathom-event-plan': 'pro',
    'data-fathom-event-tier': 'annual',
  });
  const span = makeEl('span', {}, btn);
  for (const fn of docListeners.click || []) {
    fn({ target: span });
  }
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(calls.length, 2);
  assert.equal(calls[1].body.payload.name, 'signup-cta');
  assert.deepEqual(calls[1].body.payload.data, { plan: 'pro', tier: 'annual' });

  // 2. Async beforeSend holding same-tab <a href> navigation until settled
  let releaseBeforeSend;
  beforeSendImpl = (_type, payload) =>
    new Promise((resolve) => {
      releaseBeforeSend = () => resolve({ ...payload, tag: 'held-tag' });
    });

  let prevented = false;
  const link = makeEl('a', { href: 'https://app.example.com/pricing', 'data-fathom-event': 'nav-pricing' });
  for (const fn of docListeners.click || []) {
    fn({ target: link, preventDefault: () => { prevented = true; } });
  }
  assert.equal(prevented, true, 'same-tab link click must call preventDefault');
  assert.equal(windowObj.location.href, 'https://app.example.com/start', 'navigation must wait for async beforeSend');
  assert.equal(calls.length, 2);

  releaseBeforeSend();
  await new Promise((r) => setTimeout(r, 25));
  assert.equal(calls.length, 3);
  assert.equal(calls[2].body.payload.name, 'nav-pricing');
  assert.equal(calls[2].body.payload.tag, 'held-tag');
  assert.equal(windowObj.location.href, 'https://app.example.com/pricing');

  // 3. _blank and modifier clicks do NOT call preventDefault
  beforeSendImpl = null;
  windowObj.location.href = 'https://app.example.com/start';
  const blankLink = makeEl('a', { href: 'https://app.example.com/out', target: '_blank', 'data-fathom-event': 'out-link' });
  let blankPrevented = false;
  for (const fn of docListeners.click || []) {
    fn({ target: blankLink, preventDefault: () => { blankPrevented = true; } });
  }
  let ctrlPrevented = false;
  for (const fn of docListeners.click || []) {
    fn({ target: link, ctrlKey: true, preventDefault: () => { ctrlPrevented = true; } });
  }
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(blankPrevented, false);
  assert.equal(ctrlPrevented, false);
  assert.equal(calls.length, 5);

  // 4. beforeSend returning falsy cancels dispatch but still navigates on <a>
  beforeSendImpl = () => false;
  let cancelNavPrevented = false;
  const cancelLink = makeEl('a', { href: 'https://app.example.com/after-cancel', 'data-fathom-event': 'cancelled' });
  for (const fn of docListeners.click || []) {
    fn({ target: cancelLink, preventDefault: () => { cancelNavPrevented = true; } });
  }
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(cancelNavPrevented, true);
  assert.equal(calls.length, 5, 'falsy beforeSend must cancel fetch dispatch');
  assert.equal(windowObj.location.href, 'https://app.example.com/after-cancel');

  // 5. SPA navigation: pushState, hash-only ignored, duplicate ignored, replaceState, popstate
  beforeSendImpl = null;
  windowObj.location.href = 'https://app.example.com/after-cancel';
  // First sync activeUrl via pushState to /dash
  windowObj.history.pushState(null, '', '/dash');
  // Hash-only change should be ignored and not cancel /dash
  windowObj.history.pushState(null, '', '/dash#section1');
  // Duplicate normalized URL should be ignored
  windowObj.history.pushState(null, '', '/dash');
  await new Promise((r) => setTimeout(r, 340));
  assert.equal(calls.length, 6, 'only /dash pageview should fire after 300ms');
  assert.equal(calls[5].body.payload.url, 'https://app.example.com/dash');
  assert.equal(calls[5].body.payload.referrer, '/start');

  // replaceState -> /settings
  windowObj.history.replaceState(null, '', '/settings');
  await new Promise((r) => setTimeout(r, 340));
  assert.equal(calls.length, 7);
  assert.equal(calls[6].body.payload.url, 'https://app.example.com/settings');
  assert.equal(calls[6].body.payload.referrer, '/dash');

  // popstate -> /popped
  windowObj.location.href = 'https://app.example.com/popped';
  for (const fn of winListeners.popstate || []) fn();
  await new Promise((r) => setTimeout(r, 340));
  assert.equal(calls.length, 8);
  assert.equal(calls[7].body.payload.url, 'https://app.example.com/popped');
  assert.equal(calls[7].body.payload.referrer, '/settings');
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	runNodeHarness(t, scriptPath, harness)
}

func TestServedScriptOptOutsWithNode(t *testing.T) {
	scriptPath := serveTrackerScriptTemp(t, "/script.js", "/api/send")
	harness := `
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');

const code = fs.readFileSync(process.argv[1], 'utf8');

const runOptOutCase = async ({
  attrs = { 'data-website-id': 'site-opt' },
  href = 'https://app.example.com/page',
  hostname = 'app.example.com',
  dnt = null,
  winName = '',
  inIframe = false,
  localStorageGet = () => null,
  serverResp = { cache: 'tok' },
}) => {
  const calls = [];
  const windowObj = {
    screen: { width: 1280, height: 720 },
    navigator: { language: 'en-US', doNotTrack: dnt, msDoNotTrack: null },
    location: { hostname, href, origin: href.startsWith('https://') ? 'https://' + hostname : 'null' },
    history: { pushState: () => {}, replaceState: () => {} },
    document: {
      currentScript: {
        src: 'https://analytics.example.com/script.js',
        getAttribute: (k) => (Object.prototype.hasOwnProperty.call(attrs, k) ? attrs[k] : null),
      },
      referrer: '',
      title: 'OptOut',
      readyState: 'complete',
      visibilityState: 'visible',
      addEventListener: () => {},
    },
    addEventListener: () => {},
    doNotTrack: null,
    name: winName,
    localStorage: { getItem: localStorageGet },
    fetch: async (url, init) => {
      calls.push({ url, init, body: JSON.parse(init.body) });
      return { json: async () => serverResp };
    },
    URL, Promise, Date, Object, Array, String, Math, Map, Set,
    setTimeout, clearTimeout,
  };
  windowObj.window = windowObj;
  windowObj.top = inIframe ? {} : windowObj;
  windowObj.document.defaultView = windowObj;

  vm.runInNewContext(code, windowObj);
  await new Promise((r) => setTimeout(r, 20));
  return { calls, windowObj };
};

(async () => {
  // 1. localStorage fathom.disabled
  const lsDisabled = await runOptOutCase({ localStorageGet: (k) => (k === 'fathom.disabled' ? '1' : null) });
  assert.equal(lsDisabled.calls.length, 0);

  // 2. localStorage SecurityError must be swallowed gracefully and still allow tracking
  const secErr = await runOptOutCase({
    localStorageGet: () => { throw new Error('SecurityError'); },
  });
  assert.equal(secErr.calls.length, 1);

  // 3. data: URL must skip localStorage safely without throwing
  let storageReadOnDataUrl = false;
  const dataUrl = await runOptOutCase({
    href: 'data:text/html,<h1>hi</h1>',
    localStorageGet: () => { storageReadOnDataUrl = true; return '1'; },
  });
  assert.equal(storageReadOnDataUrl, false);
  assert.equal(dataUrl.calls.length, 1);

  // 4. iframe window.name === 'fathom.disabled'
  const iframeOptOut = await runOptOutCase({ winName: 'fathom.disabled', inIframe: true });
  assert.equal(iframeOptOut.calls.length, 0);
  const topWinNotOptedOut = await runOptOutCase({ winName: 'fathom.disabled', inIframe: false });
  assert.equal(topWinNotOptedOut.calls.length, 1);

  // 5. DNT
  const dntOptOut = await runOptOutCase({
    attrs: { 'data-website-id': 'site-opt', 'data-do-not-track': 'true' },
    dnt: '1',
  });
  assert.equal(dntOptOut.calls.length, 0);

  // 6. domains allowlist mismatch
  const domainOptOut = await runOptOutCase({
    attrs: { 'data-website-id': 'site-opt', 'data-domains': 'other.example.com, sub.example.com' },
  });
  assert.equal(domainOptOut.calls.length, 0);

  // 7. server { disabled: true } disables subsequent track() calls
  const srvDisabled = await runOptOutCase({ serverResp: { disabled: true } });
  assert.equal(srvDisabled.calls.length, 1);
  await srvDisabled.windowObj.fathom.track('after-disable');
  assert.equal(srvDisabled.calls.length, 1);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	runNodeHarness(t, scriptPath, harness)
}

func TestServedScriptWebVitalsWithNode(t *testing.T) {
	scriptPath := serveTrackerScriptTemp(t, "/script.js", "/api/send")
	harness := `
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');

const code = fs.readFileSync(process.argv[1], 'utf8');

(async () => {
  const calls = [];
  const docListeners = {};
  const winListeners = {};
  const observerHandlers = {};
  const observedOpts = {};
  const timerCallbacks = [];
  let nowVal = 1000;

  class MockPerformanceObserver {
    constructor(cb) {
      this.cb = cb;
      this.type = '';
    }
    observe(opts) {
      this.type = opts.type;
      observedOpts[opts.type] = opts;
      observerHandlers[opts.type] = (entries) => this.cb({ getEntries: () => entries });
    }
    takeRecords() {
      return [];
    }
  }

  const windowObj = {
    screen: { width: 1440, height: 900 },
    navigator: { language: 'en-US', doNotTrack: null, msDoNotTrack: null },
    location: {
      hostname: 'app.example.com',
      href: 'https://app.example.com/vitals',
      origin: 'https://app.example.com',
    },
    history: { pushState: () => {}, replaceState: () => {} },
    document: {
      currentScript: {
        src: 'https://analytics.example.com/script.js',
        getAttribute: (k) =>
          ({
            'data-website-id': 'site-perf',
            'data-performance': 'true',
          }[k] ?? null),
      },
      referrer: '',
      title: 'Vitals',
      readyState: 'complete',
      visibilityState: 'visible',
      addEventListener: (ev, fn) => { (docListeners[ev] ||= []).push(fn); },
    },
    addEventListener: (ev, fn) => { (winListeners[ev] ||= []).push(fn); },
    doNotTrack: null,
    name: '',
    localStorage: { getItem: () => null },
    PerformanceObserver: MockPerformanceObserver,
    performance: {
      now: () => nowVal,
      getEntriesByType: (type) => {
        if (type === 'navigation') return [{ responseStart: 120, activationStart: 20 }];
        return [];
      },
    },
    fetch: async (url, init) => {
      calls.push({ url, init, body: JSON.parse(init.body) });
      return { json: async () => ({ cache: 'tok-perf' }) };
    },
    URL, Promise, Date, Object, Array, String, Math, Map, Set,
    setTimeout: (fn, ms) => {
      timerCallbacks.push({ fn, ms });
      return setTimeout(fn, ms);
    },
    clearTimeout,
  };
  windowObj.window = windowObj;
  windowObj.top = windowObj;
  windowObj.document.defaultView = windowObj;

  vm.runInNewContext(code, windowObj);
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(calls.length, 1);
  assert.equal(observedOpts.event.durationThreshold, 40);
  assert.ok(timerCallbacks.some((t) => t.ms === 10000), 'must schedule 10s vitals timer');

  // Emit Web Vitals entries
  observerHandlers.paint([{ name: 'first-contentful-paint', startTime: 420 }]);
  observerHandlers['largest-contentful-paint']([{ startTime: 850 }, { startTime: 1120 }]);
  observerHandlers['layout-shift']([
    { startTime: 100, value: 0.05, hadRecentInput: false },
    { startTime: 300, value: 0.12, hadRecentInput: true }, // ignored
    { startTime: 500, value: 0.04, hadRecentInput: false }, // same session -> 0.09
    { startTime: 2500, value: 0.03, hadRecentInput: false }, // >1s gap -> new session 0.03
  ]);
  observerHandlers.event([
    { duration: 24, interactionId: 1 }, // below 40ms threshold
    { duration: 60, interactionId: 2 },
    { duration: 140, interactionId: 2 }, // max for interactionId 2
    { duration: 80, interactionId: 3 },
  ]);

  nowVal = 2500;
  windowObj.document.visibilityState = 'hidden';
  for (const fn of docListeners.visibilitychange || []) fn();
  await new Promise((r) => setTimeout(r, 20));

  const perfCall = calls.find((c) => c.body.type === 'performance');
  assert.ok(perfCall, 'visibilitychange hidden must flush performance payload');
  assert.equal(perfCall.body.payload.ttfb, 100, 'fallback navigation ttfb (120 - 20)');
  assert.equal(perfCall.body.payload.fcp, 420);
  assert.equal(perfCall.body.payload.lcp, 1120);
  assert.ok(Math.abs(perfCall.body.payload.cls - 0.09) < 1e-9);
  assert.equal(perfCall.body.payload.inp, 140);
  assert.equal(perfCall.body.payload.duration, 1500);

  // Subsequent pagehide must not double-flush same page
  for (const fn of winListeners.pagehide || []) fn();
  await new Promise((r) => setTimeout(r, 15));
  assert.equal(calls.filter((c) => c.body.type === 'performance').length, 1);

  // SPA navigation resets vitals state; new entries flush via prerenderingchange
  windowObj.history.pushState(null, '', '/vitals-next');
  observerHandlers['largest-contentful-paint']([{ startTime: 640 }]);
  nowVal = 3100;
  for (const fn of docListeners.prerenderingchange || []) fn();
  await new Promise((r) => setTimeout(r, 20));

  const perfCalls = calls.filter((c) => c.body.type === 'performance');
  assert.equal(perfCalls.length, 2);
  assert.equal(perfCalls[1].body.payload.url, 'https://app.example.com/vitals-next');
  assert.equal(perfCalls[1].body.payload.lcp, 640);
  assert.equal(perfCalls[1].body.payload.duration, 600);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	runNodeHarness(t, scriptPath, harness)
}
