package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crueber/fathom/internal/domain"
)

func TestTeamMemberSearchAndInviteAutocomplete(t *testing.T) {
	h := newTestHarness(t, nil)
	adminLogin := h.loginUser(t, "sub-ac-adm", "ac_admin", "ac_admin@example.com", "AC Admin", []string{"fathom-admins"})
	ownerLogin := h.loginUser(t, "sub-ac-own", "ac_owner", "ac_owner@example.com", "AC Owner", []string{"fathom-users"})
	mgrLogin := h.loginUser(t, "sub-ac-mgr", "ac_mgr", "ac_mgr@example.com", "AC Manager", []string{"fathom-users"})
	memLogin := h.loginUser(t, "sub-ac-mem", "ac_mem", "ac_mem@example.com", "AC Member", []string{"fathom-users"})
	viewerLogin := h.loginUser(t, "sub-ac-vw", "ac_viewer", "ac_viewer@example.com", "AC Viewer", []string{"fathom-users"})
	outsiderLogin := h.loginUser(t, "sub-ac-out", "ac_outsider", "ac_outsider@example.com", "AC Outsider", []string{"fathom-users"})

	cand1 := h.loginUser(t, "sub-ac-c1", "mira_c", "mira.chen@example.com", "Mira Chen", []string{"fathom-users"})
	_ = h.loginUser(t, "sub-ac-c2", "elena_r", "elena@example.com", "Elena Rostova", []string{"fathom-users"})
	_ = h.loginUser(t, "sub-ac-c3", "tariq_n", "tariq@example.com", "Tariq Nasser", []string{"fathom-users"})
	cand4 := h.loginUser(t, "sub-ac-c4", "hana_s", "hana@example.com", "Hana Sato", []string{"fathom-users"})
	inactiveCand := h.loginUser(t, "sub-ac-inact", "inactive_mira", "inactive.mira@example.com", "Inactive Mira", []string{"fathom-users"})

	adminP, _ := h.svc.AuthenticateSession(context.Background(), adminLogin.RawSessionToken)
	if _, err := h.svc.SetUserActive(context.Background(), adminP, inactiveCand.User.ID, false); err != nil {
		t.Fatalf("SetUserActive(false): %v", err)
	}

	ownerP, _ := h.svc.AuthenticateSession(context.Background(), ownerLogin.RawSessionToken)
	team, err := h.svc.CreateTeam(context.Background(), ownerP, "Observatory Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := h.svc.AddTeamMember(context.Background(), ownerP, team.ID, mgrLogin.User.ID, domain.TeamRoleManager); err != nil {
		t.Fatalf("AddTeamMember(mgr): %v", err)
	}
	if _, err := h.svc.AddTeamMember(context.Background(), ownerP, team.ID, memLogin.User.ID, domain.TeamRoleMember); err != nil {
		t.Fatalf("AddTeamMember(mem): %v", err)
	}
	if _, err := h.svc.AddTeamMember(context.Background(), ownerP, team.ID, viewerLogin.User.ID, domain.TeamRoleViewOnly); err != nil {
		t.Fatalf("AddTeamMember(viewer): %v", err)
	}

	teamPath := "/teams/" + team.ID.String()
	searchURL := teamPath + "/members/search"

	// 1. Template renders profile/email autocomplete across en-US, ja-JP, and he-IL without UUID prompt.
	for _, lang := range []string{"en-US", "ja-JP", "he-IL"} {
		rr := doReq(t, h.mux, http.MethodGet, teamPath+"?lang="+lang, ownerLogin.RawSessionToken, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s?lang=%s = %d, want 200", teamPath, lang, rr.Code)
		}
		body := rr.Body.String()
		for _, want := range []string{
			`id="teamMemberQuery"`,
			`id="teamMemberUserId"`,
			`id="teamMemberListbox"`,
			`data-member-search-url="` + searchURL + `"`,
			`role="combobox"`,
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("GET %s?lang=%s missing %q", teamPath, lang, want)
			}
		}
		for _, bad := range []string{"User ID (UUID)", "00000000-0000-0000-0000-000000000000"} {
			if strings.Contains(body, bad) {
				t.Fatalf("GET %s?lang=%s still contains old prompt %q", teamPath, lang, bad)
			}
		}
	}

	// 2. Search endpoint RBAC & minimal JSON payload checks.
	unauthRR := doReq(t, h.mux, http.MethodGet, searchURL+"?q=mira", "", nil)
	if unauthRR.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated search = %d, want 401", unauthRR.Code)
	}
	outsiderRR := doReq(t, h.mux, http.MethodGet, searchURL+"?q=mira", outsiderLogin.RawSessionToken, nil)
	if outsiderRR.Code != http.StatusNotFound {
		t.Fatalf("outsider search = %d, want 404", outsiderRR.Code)
	}
	for _, lowTok := range []string{memLogin.RawSessionToken, viewerLogin.RawSessionToken} {
		lowRR := doReq(t, h.mux, http.MethodGet, searchURL+"?q=mira", lowTok, nil)
		if lowRR.Code != http.StatusForbidden {
			t.Fatalf("non-manager search = %d, want 403", lowRR.Code)
		}
	}

	for _, actorTok := range []string{ownerLogin.RawSessionToken, mgrLogin.RawSessionToken, adminLogin.RawSessionToken} {
		okRR := doReq(t, h.mux, http.MethodGet, searchURL+"?q=mira", actorTok, nil)
		if okRR.Code != http.StatusOK {
			t.Fatalf("authorized search = %d, want 200: %s", okRR.Code, okRR.Body.String())
		}
		if cc := okRR.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", cc)
		}
		rawBody := okRR.Body.String()
		for _, forbiddenKey := range []string{"oidcSubject", "oidcGroups", "oidcIssuer", `"role"`} {
			if strings.Contains(rawBody, forbiddenKey) {
				t.Fatalf("search response leaked %s: %s", forbiddenKey, rawBody)
			}
		}
		var resp struct {
			Users []struct {
				ID          string `json:"id"`
				DisplayName string `json:"displayName"`
				Username    string `json:"username"`
				Email       string `json:"email"`
			} `json:"users"`
		}
		if err := json.Unmarshal(okRR.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode search JSON: %v", err)
		}
		if len(resp.Users) != 1 || resp.Users[0].ID != cand1.User.ID.String() {
			t.Fatalf("search(mira) = %+v, want [%s]", resp.Users, cand1.User.ID)
		}
	}

	// 3. POST /teams/{teamId}/members works via selected userId, email, username, and display name.
	addByUUID := doReq(t, h.mux, http.MethodPost, teamPath+"/members", mgrLogin.RawSessionToken, url.Values{
		"_csrf":  {mgrLogin.Session.CSRFToken},
		"userId": {cand1.User.ID.String()},
		"member": {"Mira Chen (mira.chen@example.com)"},
		"role":   {"team-member"},
	})
	if addByUUID.Code != http.StatusSeeOther {
		t.Fatalf("add by userId status = %d, want 303", addByUUID.Code)
	}

	addByEmail := doReq(t, h.mux, http.MethodPost, teamPath+"/members", ownerLogin.RawSessionToken, url.Values{
		"_csrf":  {ownerLogin.Session.CSRFToken},
		"member": {"ELENA@example.com"},
		"role":   {"team-view-only"},
	})
	if addByEmail.Code != http.StatusSeeOther {
		t.Fatalf("add by email status = %d, want 303", addByEmail.Code)
	}

	addByName := doReq(t, h.mux, http.MethodPost, teamPath+"/members", ownerLogin.RawSessionToken, url.Values{
		"_csrf":  {ownerLogin.Session.CSRFToken},
		"member": {"Tariq Nasser"},
		"role":   {"team-member"},
	})
	if addByName.Code != http.StatusSeeOther {
		t.Fatalf("add by display name status = %d, want 303", addByName.Code)
	}

	addByUsername := doReq(t, h.mux, http.MethodPost, teamPath+"/members", ownerLogin.RawSessionToken, url.Values{
		"_csrf":  {ownerLogin.Session.CSRFToken},
		"member": {cand4.User.Username},
		"role":   {"team-member"},
	})
	if addByUsername.Code != http.StatusSeeOther {
		t.Fatalf("add by username status = %d, want 303", addByUsername.Code)
	}

	// Duplicate or unknown submit preserves AddMemberQuery and AddMemberRole in form re-render.
	errRR := doReq(t, h.mux, http.MethodPost, teamPath+"/members", ownerLogin.RawSessionToken, url.Values{
		"_csrf":  {ownerLogin.Session.CSRFToken},
		"member": {"missing.person@example.com"},
		"role":   {"team-manager"},
	})
	if errRR.Code != http.StatusNotFound {
		t.Fatalf("missing member submit = %d, want 404", errRR.Code)
	}
	errHTML := errRR.Body.String()
	if !strings.Contains(errHTML, `value="missing.person@example.com"`) {
		t.Fatalf("error re-render did not preserve AddMemberQuery")
	}
	if !strings.Contains(errHTML, `<option value="team-manager" selected>`) {
		t.Fatalf("error re-render did not preserve AddMemberRole")
	}

	// 4. Behavioral Node VM test for /static/app.js team member autocomplete.
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed in PATH")
	}
	jsRR := doReq(t, h.mux, http.MethodGet, "/static/app.js", "", nil)
	if jsRR.Code != http.StatusOK {
		t.Fatalf("GET /static/app.js = %d, want 200", jsRR.Code)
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

function makeClassList() {
  const set = new Set();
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

function makeNode(tag, attrs = {}) {
  const listeners = {};
  const node = {
    tagName: tag.toUpperCase(),
    attrs: Object.assign({}, attrs),
    children: [],
    childNodes: [],
    classList: makeClassList(),
    hidden: false,
    value: attrs.value || '',
    id: attrs.id || '',
    textContent: '',
    nodeValue: '',
    set className(v) {
      node._className = String(v || '');
      for (const c of node._className.split(/\s+/).filter(Boolean)) node.classList.add(c);
    },
    get className() { return node._className || ''; },
    setAttribute: (k, v) => {
      node.attrs[k] = String(v);
      if (k === 'class') String(v).split(/\s+/).filter(Boolean).forEach((c) => node.classList.add(c));
    },
    getAttribute: (k) => (Object.prototype.hasOwnProperty.call(node.attrs, k) ? node.attrs[k] : null),
    hasAttribute: (k) => Object.prototype.hasOwnProperty.call(node.attrs, k),
    appendChild: (ch) => {
      node.children.push(ch);
      node.childNodes.push(ch);
      return ch;
    },
    removeChild: (ch) => {
      node.children = node.children.filter((x) => x !== ch);
      node.childNodes = node.childNodes.filter((x) => x !== ch);
    },
    get firstChild() { return node.childNodes[0] || null; },
    addEventListener: (type, fn) => {
      listeners[type] = listeners[type] || [];
      listeners[type].push(fn);
    },
    dispatch: (type, ev = {}) => {
      const e = Object.assign({
        target: node,
        defaultPrevented: false,
        preventDefault: () => { e.defaultPrevented = true; },
      }, ev);
      for (const fn of (listeners[type] || [])) fn(e);
      return e;
    },
    querySelectorAll: (sel) => {
      const cls = sel.startsWith('.') ? sel.slice(1) : null;
      const out = [];
      function walk(cur) {
        for (const ch of (cur.children || [])) {
          if (cls && ch.classList && ch.classList.contains(cls)) out.push(ch);
          walk(ch);
        }
      }
      walk(node);
      return out;
    },
    contains: (target) => target === node || node.children.includes(target),
    scrollIntoView: () => {},
  };
  return node;
}

(async () => {
  const root = makeNode('div', {
    class: 'member-autocomplete',
    'data-member-search-url': '/teams/t1/members/search',
    'data-empty-label': 'No matching users found',
    'data-loading-label': 'Searching...',
    'data-error-label': 'Try again',
  });
  const queryInput = makeNode('input', { id: 'teamMemberQuery' });
  const userIdInput = makeNode('input', { id: 'teamMemberUserId' });
  const listbox = makeNode('div', { id: 'teamMemberListbox' });
  listbox.hidden = true;

  const docListeners = {};
  const doc = {
    readyState: 'complete',
    body: null,
    documentElement: { setAttribute: () => {}, getAttribute: () => '' },
    addEventListener: (type, fn) => {
      docListeners[type] = docListeners[type] || [];
      docListeners[type].push(fn);
    },
    querySelector: (sel) => (sel.includes('member-autocomplete') ? root : null),
    querySelectorAll: () => [],
    getElementById: (id) => {
      if (id === 'teamMemberQuery') return queryInput;
      if (id === 'teamMemberUserId') return userIdInput;
      if (id === 'teamMemberListbox') return listbox;
      return null;
    },
    createElement: (tag) => makeNode(tag),
    createTextNode: (t) => ({ nodeValue: t }),
  };

  let timerSeq = 0;
  const timers = new Map();
  const pendingFetches = [];
  const win = {
    document: doc,
    location: { pathname: '/teams/t1', search: '', hash: '' },
    setTimeout: (fn) => { const id = ++timerSeq; timers.set(id, fn); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    fetch: (url) => new Promise((resolve) => {
      pendingFetches.push({
        url,
        resolveJSON: (payload) => resolve({ ok: true, json: () => Promise.resolve(payload) }),
        resolveError: (status) => resolve({ ok: false, status, json: () => Promise.resolve({ error: 'failed' }) }),
      });
    }),
  };
  win.window = win;

  vm.runInNewContext(code, {
    window: win,
    document: doc,
    navigator: {},
    URL,
    URLSearchParams,
    encodeURIComponent,
    Math, Number, String, Array, Object, JSON, Boolean, parseInt,
  });

  // 1. Typing clears stale userId and debounces search fetch.
  userIdInput.value = 'old-id';
  queryInput.value = 'mi';
  queryInput.dispatch('input');
  assert.equal(userIdInput.value, '');
  assert.equal(pendingFetches.length, 0);

  for (const fn of timers.values()) fn();
  timers.clear();
  assert.equal(pendingFetches.length, 1);
  assert.equal(pendingFetches[0].url, '/teams/t1/members/search?q=mi&limit=10');

  // 2. Typing again starts request #2; stale response #1 must be ignored.
  queryInput.value = 'mira';
  queryInput.dispatch('input');
  for (const fn of timers.values()) fn();
  timers.clear();
  assert.equal(pendingFetches.length, 2);
  assert.equal(pendingFetches[1].url, '/teams/t1/members/search?q=mira&limit=10');

  pendingFetches[1].resolveJSON({
    users: [
      { id: 'u1', displayName: 'Mira Chen', username: 'mira_c', email: 'mira.chen@example.com' },
      { id: 'u2', displayName: 'Miran Lee', username: 'miran', email: 'miran@example.com' },
    ],
  });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));

  assert.equal(listbox.hidden, false);
  assert.equal(queryInput.getAttribute('aria-expanded'), 'true');
  assert.equal(listbox.children.length, 2);

  // Stale response #1 resolves later with wrong user — must be discarded.
  pendingFetches[0].resolveJSON({
    users: [{ id: 'stale', displayName: 'Stale', username: 'stale', email: 'stale@example.com' }],
  });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(listbox.children.length, 2);

  // 3. ArrowDown moves active highlight to second option, Enter selects it.
  queryInput.dispatch('keydown', { key: 'ArrowDown' });
  assert.equal(queryInput.getAttribute('aria-activedescendant'), 'teamMemberOption-1');
  const enterEv = queryInput.dispatch('keydown', { key: 'Enter' });
  assert.equal(enterEv.defaultPrevented, true);
  assert.equal(userIdInput.value, 'u2');
  assert.equal(queryInput.value, 'Miran Lee (miran@example.com)');
  assert.equal(listbox.hidden, true);

  // 4. Editing after selection clears userId immediately so stale selection is never submitted.
  queryInput.value = 'Miran Lee edited';
  queryInput.dispatch('input');
  assert.equal(userIdInput.value, '');

  // 5. Clicking a suggestion selects it; Escape closes open list.
  for (const fn of timers.values()) fn();
  timers.clear();
  assert.equal(pendingFetches.length, 3);
  pendingFetches[2].resolveJSON({
    users: [{ id: 'u3', displayName: 'Elena', username: 'elena', email: 'elena@example.com' }],
  });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(listbox.hidden, false);
  listbox.children[0].dispatch('click');
  assert.equal(userIdInput.value, 'u3');
  assert.equal(listbox.hidden, true);

  // 6. Clicking closed input after clearing selection re-opens suggestions, and 500 surfaces data-error-label.
  userIdInput.value = '';
  queryInput.value = 'el';
  queryInput.dispatch('click');
  assert.equal(pendingFetches.length, 4);
  pendingFetches[3].resolveError(500);
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(listbox.hidden, false);
  assert.equal(listbox.children.length, 1);
  assert.equal(listbox.children[0].textContent, 'Try again');
})();
`
	cmd := exec.Command(nodeBin, "-e", harness, scriptPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node team member autocomplete harness failed: %v\n%s", err, out)
	}
}
