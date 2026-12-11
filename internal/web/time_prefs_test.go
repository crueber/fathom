package web_test

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowserTimePrefsNoServerCookiesAndJSBehavior(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-time-prefs", "timeprefs", "timeprefs@example.com", "Time Prefs", []string{"fathom-users"})
	ownerP, err := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Time Prefs Site", "timeprefs.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seedWebAnalytics(t, st, site.ID)

	// 1. Verify /static/app.js serves time preference persistence without unsafe DOM sinks.
	jsRR := doReq(t, h.mux, http.MethodGet, "/static/app.js", "", nil)
	if jsRR.Code != http.StatusOK {
		t.Fatalf("GET /static/app.js = %d, want 200", jsRR.Code)
	}
	js := jsRR.Body.String()
	for _, want := range []string{"fathom.ui.range", "fathom.ui.compare"} {
		if !strings.Contains(js, want) {
			t.Fatalf("app.js missing %q", want)
		}
	}
	if strings.Contains(js, "innerHTML") || strings.Contains(js, "outerHTML") || strings.Contains(js, "insertAdjacentHTML") {
		t.Fatalf("app.js must not use innerHTML/outerHTML/insertAdjacentHTML")
	}

	// 2. Verify GET /dashboard?range=7d and GET /websites/{id}?range=24h&compare=off emit no range/compare cookies.
	for _, path := range []string{
		"/dashboard?range=7d",
		"/websites/" + site.ID.String() + "?range=24h&compare=off",
	} {
		rr := doReq(t, h.mux, http.MethodGet, path, owner.RawSessionToken, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, rr.Code)
		}
		if len(rr.Result().Cookies()) != 0 || len(rr.Header().Values("Set-Cookie")) != 0 {
			t.Fatalf("GET %s unexpectedly set cookies: %v", path, rr.Header().Values("Set-Cookie"))
		}
		for _, c := range rr.Result().Cookies() {
			if c.Name == "fathom_range" || c.Name == "fathom_compare" {
				t.Fatalf("GET %s set disallowed cookie %q", path, c.Name)
			}
		}
	}

	// 3. Run behavioral JS harness against embedded /static/app.js in Node VM.
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed in PATH")
	}

	scriptPath := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(scriptPath, jsRR.Body.Bytes(), 0o600); err != nil {
		t.Fatalf("write temp app.js: %v", err)
	}

	harness := `
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');

const code = fs.readFileSync(process.argv[1], 'utf8');

function makeClassList(initial = []) {
  const set = new Set(initial);
  return {
    contains: (c) => set.has(c),
    add: (...cs) => cs.forEach((c) => set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, force) => {
      if (force === undefined) {
        if (set.has(c)) { set.delete(c); return false; }
        set.add(c); return true;
      }
      if (force) { set.add(c); return true; }
      set.delete(c); return false;
    },
  };
}

function makeElement({ tag = 'DIV', attrs = {}, classes = [], closestMap = {}, form = null, value = '', name = '' } = {}) {
  const el = {
    tagName: tag,
    attrs: Object.assign({}, attrs),
    classList: makeClassList(classes),
    form,
    value,
    name,
    download: attrs.download !== undefined,
    getAttribute: (k) => (Object.prototype.hasOwnProperty.call(el.attrs, k) ? el.attrs[k] : null),
    setAttribute: (k, v) => { el.attrs[k] = String(v); },
    hasAttribute: (k) => Object.prototype.hasOwnProperty.call(el.attrs, k),
    closest: (sel) => (Object.prototype.hasOwnProperty.call(closestMap, sel) ? closestMap[sel] : null),
    querySelector: () => null,
    querySelectorAll: () => [],
    addEventListener: () => {},
  };
  return el;
}

function makeIntl(timeZone) {
  const RealDTF = Intl.DateTimeFormat;
  function WrappedDTF(locale, options) {
    if (!(this instanceof WrappedDTF)) return new WrappedDTF(locale, options);
    const opts = Object.assign({}, options || {});
    if (timeZone && !opts.timeZone) opts.timeZone = timeZone;
    this._inner = new RealDTF(locale, opts);
    this._tz = opts.timeZone || timeZone || 'UTC';
  }
  WrappedDTF.prototype.formatToParts = function (d) { return this._inner.formatToParts(d); };
  WrappedDTF.prototype.format = function (d) { return this._inner.format(d); };
  WrappedDTF.prototype.resolvedOptions = function () {
    return Object.assign(this._inner.resolvedOptions(), { timeZone: this._tz });
  };
  return { DateTimeFormat: WrappedDTF };
}

function runApp({
  authenticated = true,
  publicView = false,
  pathname = '/websites/site-1',
  search = '',
  hash = '',
  origin = 'https://fathom.example',
  timeZone = 'UTC',
  initialStorage = {},
  hasFormError = false,
  throwStorage = false,
  switcherLinks = [],
  timeElements = [],
  tzInputs = [],
} = {}) {
  const storage = Object.assign({}, initialStorage);
  const storageReads = [];
  const storageWrites = [];
  const docListeners = {};
  const popoverListeners = {};
  const replacedURLs = [];
  const assignedURLs = [];

  const appShell = authenticated ? makeElement({ tag: 'DIV' }) : null;
  const publicShell = !authenticated && publicView ? makeElement({ tag: 'DIV', classes: ['public-shell'] }) : null;
  const switcherNodes = switcherLinks.map((href) => makeElement({
    tag: 'A',
    attrs: { href, class: 'site-option-main' },
    classes: ['site-option-main'],
  }));
  const popoverList = authenticated ? {
    querySelectorAll: (sel) => (sel === 'a.site-option-main' ? switcherNodes : []),
    addEventListener: (type, fn) => {
      popoverListeners[type] = popoverListeners[type] || [];
      popoverListeners[type].push(fn);
    },
  } : null;

  const doc = {
    readyState: 'complete',
    body: null,
    documentElement: { setAttribute: () => {}, getAttribute: () => '' },
    addEventListener: (type, fn) => {
      docListeners[type] = docListeners[type] || [];
      docListeners[type].push(fn);
    },
    querySelector: (sel) => {
      if (hasFormError && sel.includes('.alert-error')) return makeElement({ classes: ['alert-error'] });
      if (publicShell && sel.includes('.public-shell')) return publicShell;
      return null;
    },
    querySelectorAll: (sel) => {
      if (sel === 'time[datetime][data-tz-fmt]') return timeElements;
      if (sel === 'input[name="tz"][data-browser-tz="true"]') return tzInputs;
      return [];
    },
    getElementById: (id) => {
      if (id === 'appShell') return appShell;
      if (id === 'sitePopoverList') return popoverList;
      if (id === 'siteSwitcherBtn') return authenticated ? makeElement() : null;
      if (id === 'siteSwitcherPopover') return authenticated ? makeElement() : null;
      return null;
    },
    createElement: () => ({ setAttribute: () => {}, appendChild: () => {}, textContent: '' }),
    createTextNode: (t) => ({ nodeValue: t }),
  };

  const loc = {
    pathname,
    search,
    hash,
    replace: (u) => replacedURLs.push(u),
    assign: (u) => assignedURLs.push(u),
  };
  if (origin !== undefined) {
    loc.origin = origin;
  }

  const win = {
    document: doc,
    location: loc,
    localStorage: {
      getItem: (k) => {
        storageReads.push(k);
        if (throwStorage) throw new Error('SecurityError');
        return Object.prototype.hasOwnProperty.call(storage, k) ? storage[k] : null;
      },
      setItem: (k, v) => {
        storageWrites.push([k, v]);
        if (throwStorage) throw new Error('SecurityError');
        storage[k] = String(v);
      },
    },
    setTimeout: () => 0,
    clearTimeout: () => {},
  };
  win.window = win;

  vm.runInNewContext(code, {
    window: win,
    document: doc,
    navigator: {},
    Intl: makeIntl(timeZone),
    URL,
    URLSearchParams,
    Date,
    Math,
    Number,
    String,
    Array,
    Object,
    JSON,
    Boolean,
    parseInt,
  });

  function emitDoc(type, event) {
    const evt = Object.assign({
      defaultPrevented: false,
      preventDefault: () => { evt.defaultPrevented = true; },
    }, event);
    for (const fn of (docListeners[type] || [])) fn(evt);
    return evt;
  }

  function clickLink(link, overrides = {}) {
    if (popoverList && link.closest && link.closest('#sitePopoverList') === popoverList) {
      const evt = Object.assign({
        button: 0,
        target: { closest: (sel) => (sel === 'a.site-option-main' ? link : (sel === 'a[href]' ? link : null)) },
        defaultPrevented: false,
        preventDefault: () => { evt.defaultPrevented = true; },
      }, overrides);
      for (const fn of (popoverListeners.click || [])) fn(evt);
      for (const fn of (docListeners.click || [])) fn(evt);
      return evt;
    }
    return emitDoc('click', Object.assign({
      button: 0,
      target: { closest: (sel) => (sel === 'a[href]' ? link : null) },
    }, overrides));
  }

  return { storage, storageReads, storageWrites, replacedURLs, assignedURLs, emitDoc, clickLink, switcherNodes, popoverList };
}

// A. Save valid explicit GET params; ignore bogus ones; normalize compare=none -> off.
{
  const r1 = runApp({ pathname: '/websites/s1', search: '?range=7d&compare=yoy' });
  assert.deepEqual(r1.replacedURLs, []);
  assert.equal(r1.storage['fathom.ui.range'], '7d');
  assert.equal(r1.storage['fathom.ui.compare'], 'yoy');

  const r2 = runApp({ pathname: '/websites/s1', search: '?compare=none' });
  assert.deepEqual(r2.replacedURLs, []);
  assert.equal(r2.storage['fathom.ui.compare'], 'off');

  const r3 = runApp({
    pathname: '/dashboard',
    search: '?range=24h',
    initialStorage: { 'fathom.ui.range': '90d', 'fathom.ui.compare': 'yoy' },
  });
  assert.deepEqual(r3.replacedURLs, []);
  assert.equal(r3.storage['fathom.ui.range'], '24h');
  assert.equal(r3.storage['fathom.ui.compare'], 'yoy');

  const r4 = runApp({
    pathname: '/websites/s1',
    search: '?range=bogus&compare=bogus',
    initialStorage: { 'fathom.ui.range': '7d', 'fathom.ui.compare': 'off' },
  });
  assert.deepEqual(r4.replacedURLs, []);
  assert.equal(r4.storage['fathom.ui.range'], '7d');
  assert.equal(r4.storage['fathom.ui.compare'], 'off');
}

// B. Restore on page load with location.replace, preserving existing query params and hash.
{
  const r1 = runApp({
    pathname: '/websites/s1',
    search: '',
    initialStorage: { 'fathom.ui.range': '24h', 'fathom.ui.compare': 'off' },
  });
  assert.deepEqual(r1.replacedURLs, ['/websites/s1?range=24h&compare=off']);

  const r2 = runApp({
    pathname: '/websites/s1',
    search: '?tab=countries',
    hash: '#chart',
    initialStorage: { 'fathom.ui.range': '7d', 'fathom.ui.compare': 'yoy' },
  });
  assert.deepEqual(r2.replacedURLs, ['/websites/s1?tab=countries&range=7d&compare=yoy#chart']);

  // Explicit range wins and updates storage while missing compare is restored.
  const r3 = runApp({
    pathname: '/websites/s1',
    search: '?range=90d',
    initialStorage: { 'fathom.ui.range': '24h', 'fathom.ui.compare': 'off' },
  });
  assert.equal(r3.storage['fathom.ui.range'], '90d');
  assert.deepEqual(r3.replacedURLs, ['/websites/s1?range=90d&compare=off']);

  // Server defaults never trigger a redirect.
  const r4 = runApp({
    pathname: '/websites/s1',
    search: '',
    initialStorage: { 'fathom.ui.range': '30d', 'fathom.ui.compare': 'prev' },
  });
  assert.deepEqual(r4.replacedURLs, []);
}

// C. Route capability checks: range-only, range+compare, non-range, and error re-renders.
{
  const stored = { 'fathom.ui.range': '7d', 'fathom.ui.compare': 'off' };

  for (const path of [
    '/dashboard',
    '/websites/s1/sessions',
    '/websites/s1/replays',
    '/websites/s1/heatmaps',
    '/websites/s1/errors',
    '/links/l1',
    '/pixels/p1',
    '/boards/b1',
  ]) {
    const r = runApp({ pathname: path, initialStorage: stored });
    assert.deepEqual(r.replacedURLs, [path + '?range=7d'], 'range-only route: ' + path);
  }

  for (const [path, search, want] of [
    ['/websites/s1/events', '', '/websites/s1/events?range=7d&compare=off'],
    ['/websites/s1/events/e1', '', '/websites/s1/events/e1?range=7d&compare=off'],
    ['/websites/s1/reports', '?report=revenue', '/websites/s1/reports?report=revenue&range=7d&compare=off'],
    ['/websites/s1/reports', '', '/websites/s1/reports?range=7d'],
    ['/websites/s1/reports', '?report=goals', '/websites/s1/reports?report=goals&range=7d'],
  ]) {
    const r = runApp({ pathname: path, search, initialStorage: stored });
    assert.deepEqual(r.replacedURLs, [want], 'route: ' + path + search);
  }

  for (const path of [
    '/websites',
    '/websites/s1/realtime',
    '/websites/s1/sessions/sess1',
    '/websites/s1/replays/rep1',
    '/websites/s1/errors/err1',
    '/websites/s1/settings',
    '/links',
    '/pixels',
    '/boards',
  ]) {
    const r = runApp({ pathname: path, initialStorage: stored });
    assert.deepEqual(r.replacedURLs, [], 'non-range route must not redirect: ' + path);
  }

  const errRender = runApp({ pathname: '/dashboard', initialStorage: stored, hasFormError: true });
  assert.deepEqual(errRender.replacedURLs, []);
}

// D. Public share isolation (no #appShell): zero localStorage reads/writes and zero redirects.
{
  const r = runApp({
    authenticated: false,
    pathname: '/share/my-slug',
    initialStorage: { 'fathom.ui.range': '7d', 'fathom.ui.compare': 'off' },
  });
  assert.deepEqual(r.replacedURLs, []);
  assert.deepEqual(r.storageReads, []);
  assert.deepEqual(r.storageWrites, []);

  const rangeBtn = makeElement({
    tag: 'A',
    attrs: { href: '/share/my-slug?range=24h' },
    classes: ['range-btn'],
    closestMap: { '.range-group': makeElement() },
  });
  r.clickLink(rangeBtn);
  assert.deepEqual(r.storageWrites, []);
  assert.deepEqual(r.assignedURLs, []);
}

// E. Interactions: range-btn click, compare select change, in-app link decoration, guards, switcher.
{
  // Clicking range-btn persists range immediately (and compare if present on compare-capable link).
  const r1 = runApp({ pathname: '/dashboard', search: '?range=30d' });
  const btn7d = makeElement({
    tag: 'A',
    attrs: { href: '/dashboard?range=7d' },
    classes: ['range-btn'],
    closestMap: { '.range-group': makeElement() },
  });
  const e1 = r1.clickLink(btn7d);
  assert.equal(e1.defaultPrevented, false);
  assert.equal(r1.storage['fathom.ui.range'], '7d');

  // Changing <select name="compare" data-auto-submit="true"> saves compare before form.submit().
  let submitted = 0;
  const selectEl = makeElement({
    tag: 'SELECT',
    name: 'compare',
    value: 'yoy',
    attrs: { 'data-auto-submit': 'true' },
    form: { submit: () => { submitted++; assert.equal(r1.storage['fathom.ui.compare'], 'yoy'); } },
  });
  r1.emitDoc('change', { target: selectEl });
  assert.equal(submitted, 1);

  // In-app link decoration without origin in mock (exercises fallback parser too).
  const r2 = runApp({
    pathname: '/websites/s1',
    search: '?range=24h&compare=off',
    origin: undefined,
    initialStorage: { 'fathom.ui.range': '24h', 'fathom.ui.compare': 'off' },
  });
  for (const [href, want] of [
    ['/websites/s1/events', '/websites/s1/events?range=24h&compare=off'],
    ['/dashboard', '/dashboard?range=24h'],
    ['/websites/s1/reports?report=revenue', '/websites/s1/reports?report=revenue&range=24h&compare=off'],
    ['/websites/s1/reports?report=goals', '/websites/s1/reports?report=goals&range=24h'],
  ]) {
    const before = r2.assignedURLs.length;
    const lnk = makeElement({ tag: 'A', attrs: { href } });
    const ev = r2.clickLink(lnk);
    assert.equal(ev.defaultPrevented, true, 'should decorate ' + href);
    assert.equal(r2.assignedURLs[before], want);
  }

  // Guarded clicks must NOT be intercepted.
  const r3 = runApp({
    pathname: '/websites',
    initialStorage: { 'fathom.ui.range': '7d', 'fathom.ui.compare': 'off' },
  });
  for (const [attrs, overrides] of [
    [{ href: '/websites/s1' }, { ctrlKey: true }],
    [{ href: '/websites/s1' }, { metaKey: true }],
    [{ href: '/websites/s1', target: '_blank' }, {}],
    [{ href: '/websites/s1', download: '' }, {}],
    [{ href: '#section' }, {}],
    [{ href: 'https://evil.example/websites/s1' }, {}],
    [{ href: '//evil.example/websites/s1' }, {}],
  ]) {
    const lnk = makeElement({ tag: 'A', attrs });
    const ev = r3.clickLink(lnk, overrides);
    assert.equal(ev.defaultPrevented, false, 'should not intercept ' + JSON.stringify(attrs));
  }
  assert.deepEqual(r3.assignedURLs, []);

  // Cmd+K switcher click from /websites appends stored range and compare.
  const r4 = runApp({
    pathname: '/websites',
    initialStorage: { 'fathom.ui.range': '90d', 'fathom.ui.compare': 'yoy' },
    switcherLinks: ['/websites/site-abc'],
  });
  r4.switcherNodes[0].closest = (sel) => (sel === '#sitePopoverList' ? r4.popoverList : null);
  const evSwitch = r4.clickLink(r4.switcherNodes[0]);
  assert.equal(evSwitch.defaultPrevented, true);
  assert.deepEqual(r4.assignedURLs, ['/websites/site-abc?range=90d&compare=yoy']);
}

// F. Graceful SecurityError handling when localStorage throws.
{
  const r = runApp({
    pathname: '/websites/s1',
    search: '?range=7d&compare=off',
    throwStorage: true,
  });
  assert.deepEqual(r.replacedURLs, []);
  const lnk = makeElement({ tag: 'A', attrs: { href: '/dashboard' } });
  const ev = r.clickLink(lnk);
  assert.equal(ev.defaultPrevented, false);
}

// G. Browser local timezone detection, URL propagation, public share isolation, and <time> formatting.
{
  // 1. Authenticated tz-capable page redirects to include browser timezone (+ stored range/compare).
  const r1 = runApp({
    pathname: '/websites/s1',
    search: '',
    timeZone: 'America/Chicago',
    initialStorage: { 'fathom.ui.range': '24h', 'fathom.ui.compare': 'off' },
  });
  assert.deepEqual(r1.replacedURLs, ['/websites/s1?range=24h&compare=off&tz=America%2FChicago']);

  // 2. Public share redirects to include browser timezone WITHOUT touching localStorage.
  const rPub = runApp({
    authenticated: false,
    publicView: true,
    pathname: '/share/my-slug',
    search: '',
    timeZone: 'America/Chicago',
    initialStorage: { 'fathom.ui.range': '7d', 'fathom.ui.compare': 'off' },
  });
  assert.deepEqual(rPub.replacedURLs, ['/share/my-slug?tz=America%2FChicago']);
  assert.deepEqual(rPub.storageReads, []);
  assert.deepEqual(rPub.storageWrites, []);

  // Public share link clicks decorate tz without reading/writing localStorage.
  const rPubLoaded = runApp({
    authenticated: false,
    publicView: true,
    pathname: '/share/my-slug',
    search: '?tz=America%2FChicago',
    timeZone: 'America/Chicago',
    initialStorage: { 'fathom.ui.range': '7d' },
  });
  assert.deepEqual(rPubLoaded.replacedURLs, []);
  const pubRangeEv = rPubLoaded.clickLink(makeElement({
    tag: 'A',
    attrs: { href: '/share/my-slug?range=7d' },
    classes: ['range-btn'],
    closestMap: { '.range-group': makeElement() },
  }));
  assert.equal(pubRangeEv.defaultPrevented, true);
  assert.deepEqual(rPubLoaded.assignedURLs, ['/share/my-slug?range=7d&tz=America%2FChicago']);
  assert.deepEqual(rPubLoaded.storageReads, []);
  assert.deepEqual(rPubLoaded.storageWrites, []);

  // 3. Explicit tz, non-tz routes (realtime, websites, teams), and error re-renders do not redirect.
  for (const [pathname, search, hasFormError] of [
    ['/websites/s1', '?tz=Europe%2FLondon', false],
    ['/websites/s1/realtime', '', false],
    ['/websites', '', false],
    ['/teams', '', false],
    ['/dashboard', '', true],
  ]) {
    const rNoRedir = runApp({ pathname, search, hasFormError, timeZone: 'America/Chicago' });
    assert.deepEqual(rNoRedir.replacedURLs, [], 'must not redirect: ' + pathname + search);
  }

  // 4. In-app links decorate tz on tz-capable routes and skip tz on realtime.
  const rNav = runApp({
    pathname: '/websites',
    timeZone: 'America/Chicago',
  });
  for (const [href, want] of [
    ['/dashboard', '/dashboard?tz=America%2FChicago'],
    ['/links', '/links?tz=America%2FChicago'],
    ['/links/l1', '/links/l1?tz=America%2FChicago'],
    ['/websites/s1/events', '/websites/s1/events?tz=America%2FChicago'],
    ['/websites/s1/annotations', '/websites/s1/annotations?tz=America%2FChicago'],
  ]) {
    const before = rNav.assignedURLs.length;
    const ev = rNav.clickLink(makeElement({ tag: 'A', attrs: { href } }));
    assert.equal(ev.defaultPrevented, true, 'should decorate ' + href);
    assert.equal(rNav.assignedURLs[before], want);
  }
  const rtEv = rNav.clickLink(makeElement({ tag: 'A', attrs: { href: '/websites/s1/realtime' } }));
  assert.equal(rtEv.defaultPrevented, false);

  // 5. <time> elements are formatted into browser local timezone while preserving UTC fallback in title; invalid datetime untouched.
  const tMin = makeElement({
    tag: 'TIME',
    attrs: { datetime: '2026-12-11T12:11:17Z', 'data-tz-fmt': 'datetime' },
  });
  tMin.textContent = '2026-12-11 12:11 UTC';
  const tSec = makeElement({
    tag: 'TIME',
    attrs: { datetime: '2026-12-11T12:11:17Z', 'data-tz-fmt': 'datetime-sec' },
  });
  tSec.textContent = '2026-12-11 12:11:17 UTC';
  const tBad = makeElement({
    tag: 'TIME',
    attrs: { datetime: 'not-a-date', 'data-tz-fmt': 'datetime' },
  });
  tBad.textContent = 'fallback';
  const tzHidden = makeElement({ tag: 'INPUT', attrs: { name: 'tz', 'data-browser-tz': 'true' }, value: '' });

  runApp({
    pathname: '/websites/s1/annotations',
    search: '?tz=America%2FChicago',
    timeZone: 'America/Chicago',
    timeElements: [tMin, tSec, tBad],
    tzInputs: [tzHidden],
  });
  assert.equal(tMin.textContent, '2026-12-11 06:11 CST');
  assert.equal(tMin.getAttribute('title'), '2026-12-11 12:11 UTC');
  assert.equal(tSec.textContent, '2026-12-11 06:11:17 CST');
  assert.equal(tSec.getAttribute('title'), '2026-12-11 12:11:17 UTC');
  assert.equal(tBad.textContent, 'fallback');
  assert.equal(tzHidden.value, 'America/Chicago');
}
`

	cmd := exec.Command(nodeBin, "-e", harness, scriptPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node time prefs harness failed: %v\n%s", err, out)
	}
}
