package web_test

import (
	"context"
	"crypto/subtle"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/web"
	"github.com/google/uuid"
)

type testHarness struct {
	svc *service.Service
	cfg config.Config
	mux *http.ServeMux
}

func newTestHarness(t *testing.T, cfgMod func(*config.Config)) *testHarness {
	t.Helper()
	st := service.NewMemStore()
	cfg := config.Config{
		Addr:          ":8080",
		BaseURL:       "http://localhost:8080",
		AppSecret:     "0123456789abcdef0123456789abcdef",
		SessionHours:  24,
		DefaultLocale: "en-US",
		OIDC: config.OIDCConfig{
			Issuer:        "https://idp.example.com",
			ClientID:      "fathom-web",
			ClientSecret:  "secret",
			Scopes:        "openid profile email groups",
			GroupsClaim:   "groups",
			EmailClaim:    "email",
			NameClaim:     "name",
			UsernameClaim: "preferred_username",
			AdminGroup:    "fathom-admins",
			UserGroup:     "fathom-users",
			ViewerGroup:   "fathom-viewers",
			TeamPrefix:    "fathom-team-",
			AutoProvision: true,
			FromEnv:       map[string]bool{"issuer": true},
		},
	}
	if cfgMod != nil {
		cfgMod(&cfg)
	}

	svc := service.New(st, cfg)
	mux := http.NewServeMux()
	deps := web.Deps{
		Service: svc,
		Config:  cfg,
		OIDCReady: func(context.Context) bool {
			return true
		},
		Auth: func(r *http.Request) (domain.Principal, bool) {
			c, err := r.Cookie("fathom_session")
			if err != nil || c.Value == "" {
				return domain.Principal{}, false
			}
			p, err := svc.AuthenticateSession(r.Context(), c.Value)
			if err != nil {
				return domain.Principal{}, false
			}
			return p, true
		},
		CheckCSRF: func(r *http.Request, p domain.Principal) bool {
			_ = r.ParseForm()
			tok := r.FormValue("_csrf")
			return p.CSRFToken != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(p.CSRFToken)) == 1
		},
	}
	web.Register(mux, deps)
	mux.HandleFunc("/", web.NotFoundHandler)

	return &testHarness{svc: svc, cfg: cfg, mux: mux}
}

func (h *testHarness) loginUser(t *testing.T, sub, username, email, name string, groups []string) service.LoginResult {
	t.Helper()
	res, err := h.svc.CompleteOIDCLogin(context.Background(), oidc.Claims{
		Issuer:      h.cfg.OIDC.Issuer,
		Subject:     sub,
		Username:    username,
		Email:       email,
		DisplayName: name,
		Groups:      groups,
	}, "127.0.0.1", "go-test")
	if err != nil {
		t.Fatalf("CompleteOIDCLogin(%s): %v", sub, err)
	}
	return res
}

func doReq(t *testing.T, handler http.Handler, method, target, sessionToken string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if sessionToken != "" {
		req.AddCookie(&http.Cookie{Name: "fathom_session", Value: sessionToken})
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func TestLoginPageAndStaticAssets(t *testing.T) {
	h := newTestHarness(t, nil)

	rr := doReq(t, h.mux, http.MethodGet, "/login", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /login status = %d, want 200", rr.Code)
	}
	body := rr.Body.String()

	if !strings.Contains(body, `href="/auth/oidc/login"`) {
		t.Fatalf("GET /login missing /auth/oidc/login CTA")
	}
	if regexp.MustCompile(`(?i)<input[^>]*type=["']?password`).MatchString(body) {
		t.Fatalf("GET /login must not contain <input type=\"password\">")
	}
	if regexp.MustCompile(`(?i)https?://`).MatchString(body) {
		t.Fatalf("GET /login must not contain external http/https URLs; body=%s", body)
	}

	for _, errCode := range []struct {
		code string
		want string
	}{
		{"denied", "Access was denied"},
		{"failed", "Single Sign-On authentication failed"},
		{"unconfigured", "OIDC authentication is not configured yet"},
	} {
		errRR := doReq(t, h.mux, http.MethodGet, "/login?error="+errCode.code, "", nil)
		if errRR.Code != http.StatusOK {
			t.Fatalf("GET /login?error=%s status = %d", errCode.code, errRR.Code)
		}
		if !strings.Contains(errRR.Body.String(), errCode.want) {
			t.Fatalf("GET /login?error=%s missing expected banner %q", errCode.code, errCode.want)
		}
	}

	// Verify embedded static assets and strict CSS logical properties.
	for _, assetName := range []string{"tokens.css", "app.css", "app.js"} {
		assetRe := regexp.MustCompile(`/static/` + regexp.QuoteMeta(assetName) + `\?v=[0-9a-f]{12}`)
		versionedPath := assetRe.FindString(body)
		if versionedPath == "" {
			t.Fatalf("GET /login missing content-hashed link for /static/%s", assetName)
		}
		aRR := doReq(t, h.mux, http.MethodGet, versionedPath, "", nil)
		if aRR.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", versionedPath, aRR.Code)
		}
		if cc := aRR.Header().Get("Cache-Control"); !strings.Contains(cc, "max-age=3600") {
			t.Fatalf("GET %s Cache-Control = %q, want max-age=3600", versionedPath, cc)
		}
		etag := aRR.Header().Get("ETag")
		if !regexp.MustCompile(`^"[0-9a-f]{12}"$`).MatchString(etag) {
			t.Fatalf("GET %s ETag = %q, want quoted 12-hex hash", versionedPath, etag)
		}
		if assetName == "app.js" {
			req304 := httptest.NewRequest(http.MethodGet, versionedPath, nil)
			req304.Header.Set("If-None-Match", etag)
			rr304 := httptest.NewRecorder()
			h.mux.ServeHTTP(rr304, req304)
			if rr304.Code != http.StatusNotModified {
				t.Fatalf("GET %s with If-None-Match=%s status = %d, want 304", versionedPath, etag, rr304.Code)
			}
		}
		if strings.HasSuffix(assetName, ".css") {
			css := aRR.Body.String()
			physRe := regexp.MustCompile(`(?i)(?:^|[;{\s])(?:left|right|margin-left|margin-right|padding-left|padding-right|border-left|border-right)\s*:`)
			if m := physRe.FindString(css); m != "" {
				t.Fatalf("CSS %s contains physical left/right layout property %q", assetName, m)
			}
			textAlignRe := regexp.MustCompile(`(?i)text-align\s*:\s*(?:left|right)`)
			if m := textAlignRe.FindString(css); m != "" {
				t.Fatalf("CSS %s contains physical text-align %q", assetName, m)
			}
		}
		if regexp.MustCompile(`(?i)https?://`).MatchString(aRR.Body.String()) {
			t.Fatalf("Static asset %s must not contain external URLs", assetName)
		}
	}

	// Root redirects unauthenticated to /login.
	rootRR := doReq(t, h.mux, http.MethodGet, "/", "", nil)
	if rootRR.Code != http.StatusSeeOther || rootRR.Header().Get("Location") != "/login" {
		t.Fatalf("GET / unauthenticated = (%d, %q), want (303, /login)", rootRR.Code, rootRR.Header().Get("Location"))
	}
}

func TestLocaleDirectionAndPortfolio(t *testing.T) {
	h := newTestHarness(t, nil)

	// Log in standard user who also belongs to an OIDC-synced team.
	login := h.loginUser(t, "sub-user-1", "mira", "mira@example.com", "Mira Chen", []string{
		"fathom-users",
		"fathom-team-example-ops",
	})

	p, err := h.svc.AuthenticateSession(context.Background(), login.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}

	// Create a personal website and pin it.
	personalSite, err := h.svc.CreateWebsite(context.Background(), p, "Personal Blog", "mira.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite personal: %v", err)
	}
	if err := h.svc.SetWebsitePinned(context.Background(), p, personalSite.ID, true); err != nil {
		t.Fatalf("SetWebsitePinned: %v", err)
	}

	// Create a website inside the OIDC-synced team.
	teams, err := h.svc.ListMyTeams(context.Background(), p)
	if err != nil || len(teams) != 1 {
		t.Fatalf("ListMyTeams = (%v, %v), want 1 OIDC team", len(teams), err)
	}
	teamID := teams[0].Team.ID
	teamSite, err := h.svc.CreateWebsite(context.Background(), p, "Ops API", "api.example.com", &teamID)
	if err != nil {
		t.Fatalf("CreateWebsite team: %v", err)
	}

	// Verify /websites shows both Personal and OIDC Team websites, Pinned Rail, and Cmd+K switcher.
	rr := doReq(t, h.mux, http.MethodGet, "/websites", login.RawSessionToken, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /websites status = %d, want 200", rr.Code)
	}
	html := rr.Body.String()
	for _, want := range []string{
		`<html lang="en-US" dir="ltr" data-theme="dark">`,
		`<bdi dir="ltr">mira.example.com</bdi>`,
		`<bdi dir="ltr">api.example.com</bdi>`,
		`example-ops`,
		`id="siteSwitcherPopover"`,
		`class="nav-section pinned-rail-section"`,
		`/websites/` + personalSite.ID.String(),
		`/websites/` + teamSite.ID.String(),
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("GET /websites missing %q", want)
		}
	}

	// Hebrew via ?lang=he-IL renders RTL.
	heRR := doReq(t, h.mux, http.MethodGet, "/websites?lang=he-IL", login.RawSessionToken, nil)
	if heRR.Code != http.StatusOK {
		t.Fatalf("GET /websites?lang=he-IL status = %d", heRR.Code)
	}
	if !strings.Contains(heRR.Body.String(), `<html lang="he-IL" dir="rtl"`) {
		t.Fatalf("Hebrew query did not render <html lang=\"he-IL\" dir=\"rtl\": %s", heRR.Body.String()[:200])
	}

	// Japanese via ?lang=ja-JP renders LTR.
	jaRR := doReq(t, h.mux, http.MethodGet, "/websites?lang=ja-JP", login.RawSessionToken, nil)
	if jaRR.Code != http.StatusOK {
		t.Fatalf("GET /websites?lang=ja-JP status = %d", jaRR.Code)
	}
	if !strings.Contains(jaRR.Body.String(), `<html lang="ja-JP" dir="ltr"`) {
		t.Fatalf("Japanese query did not render <html lang=\"ja-JP\" dir=\"ltr\"")
	}

	// Persist Hebrew via user profile and verify user preference drives RTL without query param.
	profForm := url.Values{
		"_csrf":       {login.Session.CSRFToken},
		"displayName": {"Mira Chen"},
		"locale":      {"he-IL"},
		"theme":       {"light"},
	}
	profRR := doReq(t, h.mux, http.MethodPost, "/settings/profile", login.RawSessionToken, profForm)
	if profRR.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/profile status = %d, want 303", profRR.Code)
	}
	heUserRR := doReq(t, h.mux, http.MethodGet, "/websites", login.RawSessionToken, nil)
	if !strings.Contains(heUserRR.Body.String(), `<html lang="he-IL" dir="rtl" data-theme="light">`) {
		t.Fatalf("Updated user profile did not render Hebrew RTL light theme: %s", heUserRR.Body.String()[:220])
	}

	// Root redirects authenticated user to /websites.
	rootRR := doReq(t, h.mux, http.MethodGet, "/", login.RawSessionToken, nil)
	if rootRR.Code != http.StatusSeeOther || rootRR.Header().Get("Location") != "/websites" {
		t.Fatalf("GET / authenticated = (%d, %q), want (303, /websites)", rootRR.Code, rootRR.Header().Get("Location"))
	}
}

func TestCSRFSafetyAndWebsiteCRUD(t *testing.T) {
	h := newTestHarness(t, nil)
	login := h.loginUser(t, "sub-csrf", "alex", "alex@example.com", "Alex", []string{"fathom-users"})

	// POST /websites without _csrf returns 403.
	badRR := doReq(t, h.mux, http.MethodPost, "/websites", login.RawSessionToken, url.Values{
		"name":   {"No CSRF"},
		"domain": {"nocsrf.example.com"},
	})
	if badRR.Code != http.StatusForbidden {
		t.Fatalf("POST /websites without CSRF status = %d, want 403", badRR.Code)
	}

	// POST /websites with valid _csrf succeeds.
	goodRR := doReq(t, h.mux, http.MethodPost, "/websites", login.RawSessionToken, url.Values{
		"_csrf":  {login.Session.CSRFToken},
		"name":   {"My Site"},
		"domain": {"mysite.example.com"},
	})
	if goodRR.Code != http.StatusSeeOther {
		t.Fatalf("POST /websites with CSRF status = %d, want 303", goodRR.Code)
	}
	loc := goodRR.Header().Get("Location")
	if !strings.HasPrefix(loc, "/websites/") {
		t.Fatalf("POST /websites redirect = %q, want /websites/{id}", loc)
	}

	// Website detail renders snippet, phase 2 note, and delete form.
	detailRR := doReq(t, h.mux, http.MethodGet, loc, login.RawSessionToken, nil)
	if detailRR.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", loc, detailRR.Code)
	}
	detailHTML := detailRR.Body.String()
	if !strings.Contains(detailHTML, "mysite.example.com") || !strings.Contains(detailHTML, "/script.js") {
		t.Fatalf("Website detail missing domain or tracker snippet")
	}

	// Pin via HTTP POST.
	pinRR := doReq(t, h.mux, http.MethodPost, loc+"/pin", login.RawSessionToken, url.Values{
		"_csrf":  {login.Session.CSRFToken},
		"pinned": {"true"},
	})
	if pinRR.Code != http.StatusSeeOther {
		t.Fatalf("POST %s/pin status = %d, want 303", loc, pinRR.Code)
	}

	// Create API Key displays raw key once.
	keyRR := doReq(t, h.mux, http.MethodPost, "/settings/api-keys", login.RawSessionToken, url.Values{
		"_csrf": {login.Session.CSRFToken},
		"name":  {"CI Token"},
	})
	if keyRR.Code != http.StatusCreated {
		t.Fatalf("POST /settings/api-keys status = %d, want 201", keyRR.Code)
	}
	if !strings.Contains(keyRR.Body.String(), "fathom_") {
		t.Fatalf("POST /settings/api-keys response missing fathom_ raw key")
	}
}

func TestAdminRBACAndSSOAndNotFound(t *testing.T) {
	h := newTestHarness(t, nil)
	adminLogin := h.loginUser(t, "sub-admin", "admin", "admin@example.com", "Admin User", []string{"fathom-admins"})
	userLogin := h.loginUser(t, "sub-user", "viewer", "viewer@example.com", "Regular User", []string{"fathom-users"})

	// Non-admin accessing /admin/sso is rejected with 403.
	for _, tc := range []struct {
		method string
		path   string
		form   url.Values
	}{
		{http.MethodGet, "/admin/sso", nil},
		{http.MethodPost, "/admin/sso", url.Values{"_csrf": {userLogin.Session.CSRFToken}, "clientId": {"hacked"}}},
		{http.MethodGet, "/admin/users", nil},
		{http.MethodGet, "/admin/teams", nil},
	} {
		rr := doReq(t, h.mux, tc.method, tc.path, userLogin.RawSessionToken, tc.form)
		if rr.Code != http.StatusForbidden && rr.Code != http.StatusNotFound {
			t.Fatalf("%s %s as non-admin status = %d, want 403 or 404", tc.method, tc.path, rr.Code)
		}
	}

	// Admin can view /admin/sso and sees env-locked badge on issuer.
	ssoGet := doReq(t, h.mux, http.MethodGet, "/admin/sso", adminLogin.RawSessionToken, nil)
	if ssoGet.Code != http.StatusOK {
		t.Fatalf("GET /admin/sso as admin status = %d, want 200", ssoGet.Code)
	}
	if !strings.Contains(ssoGet.Body.String(), "ENV") {
		t.Fatalf("GET /admin/sso missing ENV locked badge for FromEnv field")
	}

	// Admin can submit updates cleanly.
	ssoPost := doReq(t, h.mux, http.MethodPost, "/admin/sso", adminLogin.RawSessionToken, url.Values{
		"_csrf":         {adminLogin.Session.CSRFToken},
		"clientId":      {"updated-client"},
		"scopes":        {"openid profile email groups"},
		"emailClaim":    {"email"},
		"nameClaim":     {"name"},
		"usernameClaim": {"preferred_username"},
		"groupsClaim":   {"groups"},
		"adminGroup":    {"fathom-admins"},
		"userGroup":     {"fathom-users"},
		"viewerGroup":   {"fathom-viewers"},
		"teamPrefix":    {"fathom-team-"},
		"autoProvision": {"true"},
	})
	if ssoPost.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/sso status = %d, want 303", ssoPost.Code)
	}

	// Verify updated setting persisted while env-locked issuer remained unchanged.
	adminPrincipal, err := h.svc.AuthenticateSession(context.Background(), adminLogin.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}
	settings, err := h.svc.GetOIDCSettings(context.Background(), adminPrincipal)
	if err != nil {
		t.Fatalf("GetOIDCSettings: %v", err)
	}
	if settings.ClientID != "updated-client" {
		t.Fatalf("ClientID = %q, want updated-client", settings.ClientID)
	}
	if settings.Issuer != "https://idp.example.com" {
		t.Fatalf("Issuer = %q, want env-locked https://idp.example.com", settings.Issuer)
	}

	// Branded NotFoundHandler returns HTTP 404.
	notFoundRR := doReq(t, h.mux, http.MethodGet, "/does-not-exist", "", nil)
	if notFoundRR.Code != http.StatusNotFound {
		t.Fatalf("GET /does-not-exist status = %d, want 404", notFoundRR.Code)
	}
	if !strings.Contains(notFoundRR.Body.String(), "Page not found") {
		t.Fatalf("404 response missing branded Page not found message")
	}
}

func TestTeamsAdminUsersAndLocaleSwitch(t *testing.T) {
	h := newTestHarness(t, nil)
	adminLogin := h.loginUser(t, "sub-a", "admin", "admin@example.com", "Admin", []string{"fathom-admins"})
	ownerLogin := h.loginUser(t, "sub-o", "owner", "owner@example.com", "Owner", []string{"fathom-users"})
	memberLogin := h.loginUser(t, "sub-m", "member", "member@example.com", "Member", []string{"fathom-users"})

	// Owner creates a team via POST /teams.
	createRR := doReq(t, h.mux, http.MethodPost, "/teams", ownerLogin.RawSessionToken, url.Values{
		"_csrf": {ownerLogin.Session.CSRFToken},
		"name":  {"Alpha Team"},
	})
	if createRR.Code != http.StatusSeeOther {
		t.Fatalf("POST /teams status = %d, want 303", createRR.Code)
	}
	teamPath := createRR.Header().Get("Location")
	if !strings.HasPrefix(teamPath, "/teams/") {
		t.Fatalf("POST /teams redirect = %q", teamPath)
	}

	// Owner views team detail and gets access code.
	teamGet := doReq(t, h.mux, http.MethodGet, teamPath, ownerLogin.RawSessionToken, nil)
	if teamGet.Code != http.StatusOK || !strings.Contains(teamGet.Body.String(), "Alpha Team") {
		t.Fatalf("GET %s failed: %d", teamPath, teamGet.Code)
	}

	ownerP, _ := h.svc.AuthenticateSession(context.Background(), ownerLogin.RawSessionToken)
	myTeams, _ := h.svc.ListMyTeams(context.Background(), ownerP)
	if len(myTeams) != 1 {
		t.Fatalf("expected 1 team, got %d", len(myTeams))
	}
	accessCode := myTeams[0].Team.AccessCode

	// Member joins via accessCode.
	joinRR := doReq(t, h.mux, http.MethodPost, "/teams/join", memberLogin.RawSessionToken, url.Values{
		"_csrf":      {memberLogin.Session.CSRFToken},
		"accessCode": {accessCode},
	})
	if joinRR.Code != http.StatusSeeOther || joinRR.Header().Get("Location") != teamPath {
		t.Fatalf("POST /teams/join = (%d, %q), want (303, %q)", joinRR.Code, joinRR.Header().Get("Location"), teamPath)
	}

	// Owner promotes member to team-manager and renames team.
	updRR := doReq(t, h.mux, http.MethodPost, teamPath+"/update", ownerLogin.RawSessionToken, url.Values{
		"_csrf": {ownerLogin.Session.CSRFToken},
		"name":  {"Alpha Renamed"},
	})
	if updRR.Code != http.StatusSeeOther {
		t.Fatalf("POST %s/update status = %d", teamPath, updRR.Code)
	}
	roleRR := doReq(t, h.mux, http.MethodPost, teamPath+"/members/role", ownerLogin.RawSessionToken, url.Values{
		"_csrf":  {ownerLogin.Session.CSRFToken},
		"userId": {memberLogin.User.ID.String()},
		"role":   {"team-manager"},
	})
	if roleRR.Code != http.StatusSeeOther {
		t.Fatalf("POST %s/members/role status = %d", teamPath, roleRR.Code)
	}

	// Non-member cannot view team detail -> 404.
	outsiderLogin := h.loginUser(t, "sub-x", "outsider", "outsider@example.com", "Outsider", []string{"fathom-users"})
	outsiderGet := doReq(t, h.mux, http.MethodGet, teamPath, outsiderLogin.RawSessionToken, nil)
	if outsiderGet.Code != http.StatusNotFound {
		t.Fatalf("GET %s as outsider status = %d, want 404", teamPath, outsiderGet.Code)
	}

	// Admin views /admin/teams and /admin/users and toggles user active state.
	adminTeamsRR := doReq(t, h.mux, http.MethodGet, "/admin/teams", adminLogin.RawSessionToken, nil)
	if adminTeamsRR.Code != http.StatusOK || !strings.Contains(adminTeamsRR.Body.String(), "Alpha Renamed") {
		t.Fatalf("GET /admin/teams failed: %d", adminTeamsRR.Code)
	}
	adminUsersRR := doReq(t, h.mux, http.MethodGet, "/admin/users", adminLogin.RawSessionToken, nil)
	if adminUsersRR.Code != http.StatusOK || !strings.Contains(adminUsersRR.Body.String(), "outsider") {
		t.Fatalf("GET /admin/users failed: %d", adminUsersRR.Code)
	}
	toggleRR := doReq(t, h.mux, http.MethodPost, "/admin/users/"+outsiderLogin.User.ID.String()+"/active", adminLogin.RawSessionToken, url.Values{
		"_csrf":  {adminLogin.Session.CSRFToken},
		"active": {"false"},
	})
	if toggleRR.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/users/{id}/active status = %d", toggleRR.Code)
	}

	// POST /locale sets fathom_locale cookie for unauthenticated user and validates CSRF for authenticated user.
	anonLocRR := doReq(t, h.mux, http.MethodPost, "/locale", "", url.Values{
		"locale":   {"ja-JP"},
		"redirect": {"/login"},
	})
	if anonLocRR.Code != http.StatusSeeOther {
		t.Fatalf("POST /locale anon status = %d, want 303", anonLocRR.Code)
	}
	var gotCookie string
	for _, c := range anonLocRR.Result().Cookies() {
		if c.Name == "fathom_locale" {
			gotCookie = c.Value
		}
	}
	if gotCookie != "ja-JP" {
		t.Fatalf("fathom_locale cookie = %q, want ja-JP", gotCookie)
	}
	badAuthLocRR := doReq(t, h.mux, http.MethodPost, "/locale", ownerLogin.RawSessionToken, url.Values{
		"locale": {"he-IL"},
	})
	if badAuthLocRR.Code != http.StatusForbidden {
		t.Fatalf("POST /locale auth without CSRF status = %d, want 403", badAuthLocRR.Code)
	}
}

func TestWebsiteDetailSnippetEditResetTransferAndCSRF(t *testing.T) {
	h := newTestHarness(t, nil)
	ownerLogin := h.loginUser(t, "sub-owner", "owner", "owner@example.com", "Owner", []string{"fathom-users"})
	memberLogin := h.loginUser(t, "sub-member", "member", "member@example.com", "Member", []string{"fathom-users"})

	ownerP, err := h.svc.AuthenticateSession(context.Background(), ownerLogin.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}

	// Create a team and add memberLogin as team-member (non-manager).
	team, err := h.svc.CreateTeam(context.Background(), ownerP, "Product Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := h.svc.AddTeamMember(context.Background(), ownerP, team.ID, memberLogin.User.ID, domain.TeamRoleMember); err != nil {
		t.Fatalf("AddTeamMember: %v", err)
	}

	// Create personal website via UI POST.
	createRR := doReq(t, h.mux, http.MethodPost, "/websites", ownerLogin.RawSessionToken, url.Values{
		"_csrf":  {ownerLogin.Session.CSRFToken},
		"name":   {"Docs"},
		"domain": {"docs.example.com"},
	})
	if createRR.Code != http.StatusSeeOther {
		t.Fatalf("POST /websites status = %d, want 303", createRR.Code)
	}
	sitePath := createRR.Header().Get("Location")
	siteIDStr := strings.TrimPrefix(sitePath, "/websites/")
	siteID, err := uuid.Parse(siteIDStr)
	if err != nil {
		t.Fatalf("parse created website ID %q: %v", siteIDStr, err)
	}

	// Detail page renders copy-ready <script defer src=... data-website-id=...> snippet inside <bdi dir="ltr">.
	detailRR := doReq(t, h.mux, http.MethodGet, sitePath, ownerLogin.RawSessionToken, nil)
	if detailRR.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", sitePath, detailRR.Code)
	}
	detailHTML := detailRR.Body.String()
	wantSnippet := `<bdi dir="ltr">&lt;script defer src="http://localhost:8080/script.js" data-website-id="` + siteID.String() + `"&gt;&lt;/script&gt;</bdi>`
	if !strings.Contains(detailHTML, wantSnippet) {
		t.Fatalf("website detail missing expected tracking snippet %q", wantSnippet)
	}
	for _, wantFormAction := range []string{
		`action="/websites/` + siteID.String() + `/update"`,
		`action="/websites/` + siteID.String() + `/transfer"`,
		`action="/websites/` + siteID.String() + `/reset"`,
		`action="/websites/` + siteID.String() + `/delete"`,
	} {
		if !strings.Contains(detailHTML, wantFormAction) {
			t.Fatalf("website detail missing manage form %s", wantFormAction)
		}
	}

	// CSRF is enforced on /update, /reset, and /transfer.
	for _, ep := range []struct {
		suffix string
		form   url.Values
	}{
		{"/update", url.Values{"name": {"Hack"}, "domain": {"hack.example.com"}}},
		{"/reset", url.Values{}},
		{"/transfer", url.Values{"target": {"team:" + team.ID.String()}}},
	} {
		rr := doReq(t, h.mux, http.MethodPost, sitePath+ep.suffix, ownerLogin.RawSessionToken, ep.form)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("POST %s%s without CSRF status = %d, want 403", sitePath, ep.suffix, rr.Code)
		}
	}

	// Edit website name & domain.
	updRR := doReq(t, h.mux, http.MethodPost, sitePath+"/update", ownerLogin.RawSessionToken, url.Values{
		"_csrf":  {ownerLogin.Session.CSRFToken},
		"name":   {"Docs v2"},
		"domain": {"docs2.example.com"},
	})
	if updRR.Code != http.StatusSeeOther || updRR.Header().Get("Location") != sitePath+"?notice=updated" {
		t.Fatalf("POST %s/update = (%d, %q), want (303, %q)", sitePath, updRR.Code, updRR.Header().Get("Location"), sitePath+"?notice=updated")
	}
	afterUpd := doReq(t, h.mux, http.MethodGet, updRR.Header().Get("Location"), ownerLogin.RawSessionToken, nil)
	if !strings.Contains(afterUpd.Body.String(), "Docs v2") || !strings.Contains(afterUpd.Body.String(), "docs2.example.com") {
		t.Fatalf("updated website name/domain not rendered")
	}

	// Reset website data.
	resetRR := doReq(t, h.mux, http.MethodPost, sitePath+"/reset", ownerLogin.RawSessionToken, url.Values{
		"_csrf": {ownerLogin.Session.CSRFToken},
	})
	if resetRR.Code != http.StatusSeeOther || resetRR.Header().Get("Location") != sitePath+"?notice=reset" {
		t.Fatalf("POST %s/reset = (%d, %q), want (303, %q)", sitePath, resetRR.Code, resetRR.Header().Get("Location"), sitePath+"?notice=reset")
	}
	aw, err := h.svc.GetWebsite(context.Background(), ownerP, siteID)
	if err != nil || aw.Website.ResetAt == nil {
		t.Fatalf("expected ResetAt to be populated after reset, got %v (err=%v)", aw.Website.ResetAt, err)
	}

	// Transfer personal -> team.
	toTeamRR := doReq(t, h.mux, http.MethodPost, sitePath+"/transfer", ownerLogin.RawSessionToken, url.Values{
		"_csrf":  {ownerLogin.Session.CSRFToken},
		"target": {"team:" + team.ID.String()},
	})
	if toTeamRR.Code != http.StatusSeeOther || toTeamRR.Header().Get("Location") != sitePath+"?notice=transferred" {
		t.Fatalf("POST %s/transfer to team = (%d, %q)", sitePath, toTeamRR.Code, toTeamRR.Header().Get("Location"))
	}
	awTeam, err := h.svc.GetWebsite(context.Background(), ownerP, siteID)
	if err != nil || awTeam.Website.TeamID == nil || *awTeam.Website.TeamID != team.ID {
		t.Fatalf("expected website transferred to team %s, got %+v (err=%v)", team.ID, awTeam.Website, err)
	}

	// Non-manager team-member can view the site snippet, does NOT see manage forms, and gets 403 on POSTs.
	memberDetail := doReq(t, h.mux, http.MethodGet, sitePath, memberLogin.RawSessionToken, nil)
	if memberDetail.Code != http.StatusOK {
		t.Fatalf("GET %s as team-member status = %d, want 200", sitePath, memberDetail.Code)
	}
	if strings.Contains(memberDetail.Body.String(), `action="/websites/`+siteID.String()+`/update"`) {
		t.Fatalf("team-member should not see manage forms on website detail")
	}
	memberUpd := doReq(t, h.mux, http.MethodPost, sitePath+"/update", memberLogin.RawSessionToken, url.Values{
		"_csrf":  {memberLogin.Session.CSRFToken},
		"name":   {"Denied"},
		"domain": {"denied.example.com"},
	})
	if memberUpd.Code != http.StatusForbidden {
		t.Fatalf("POST %s/update as team-member status = %d, want 403", sitePath, memberUpd.Code)
	}

	// Transfer team -> personal.
	toPersonalRR := doReq(t, h.mux, http.MethodPost, sitePath+"/transfer", ownerLogin.RawSessionToken, url.Values{
		"_csrf":  {ownerLogin.Session.CSRFToken},
		"target": {"personal"},
	})
	if toPersonalRR.Code != http.StatusSeeOther || toPersonalRR.Header().Get("Location") != sitePath+"?notice=transferred" {
		t.Fatalf("POST %s/transfer to personal = (%d, %q)", sitePath, toPersonalRR.Code, toPersonalRR.Header().Get("Location"))
	}
	awPersonal, err := h.svc.GetWebsite(context.Background(), ownerP, siteID)
	if err != nil || awPersonal.Website.UserID == nil || *awPersonal.Website.UserID != ownerLogin.User.ID || awPersonal.Website.TeamID != nil {
		t.Fatalf("expected website transferred to personal user %s, got %+v (err=%v)", ownerLogin.User.ID, awPersonal.Website, err)
	}

	// Custom tracker script alias config renders custom script URL in snippet.
	customHarness := newTestHarness(t, func(cfg *config.Config) {
		cfg.BaseURL = "https://stats.example.com"
		cfg.TrackerScriptNames = []string{"metrics.js"}
	})
	cLogin := customHarness.loginUser(t, "sub-c", "claire", "claire@example.com", "Claire", []string{"fathom-users"})
	cP, _ := customHarness.svc.AuthenticateSession(context.Background(), cLogin.RawSessionToken)
	cSite, err := customHarness.svc.CreateWebsite(context.Background(), cP, "Custom", "custom.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite custom: %v", err)
	}
	cDetail := doReq(t, customHarness.mux, http.MethodGet, "/websites/"+cSite.ID.String(), cLogin.RawSessionToken, nil)
	if cDetail.Code != http.StatusOK {
		t.Fatalf("GET custom detail status = %d, want 200", cDetail.Code)
	}
	wantCustomSnippet := `<bdi dir="ltr">&lt;script defer src="https://stats.example.com/metrics.js" data-website-id="` + cSite.ID.String() + `"&gt;&lt;/script&gt;</bdi>`
	if !strings.Contains(cDetail.Body.String(), wantCustomSnippet) {
		t.Fatalf("custom alias detail missing snippet %q", wantCustomSnippet)
	}
}

func TestSafeRedirectAndLocaleOpenRedirectHardening(t *testing.T) {
	attackPayloads := []string{
		"/\t/evil.example",
		"/\r/evil.example",
		"/\n/evil.example",
		"/\x00/evil.example",
		"/\x7f/evil.example",
		`\/evil.example`,
		"//evil.example",
		"https://evil.example",
	}

	for _, payload := range attackPayloads {
		if got := web.SafeRedirect(payload, "/fallback"); got != "/fallback" {
			t.Fatalf("SafeRedirect(%q, \"/fallback\") = %q, want \"/fallback\"", payload, got)
		}
	}

	for _, valid := range []string{"/", "/login", "/websites", "/websites/123?tab=overview"} {
		if got := web.SafeRedirect(valid, "/fallback"); got != valid {
			t.Fatalf("SafeRedirect(%q, \"/fallback\") = %q, want %q", valid, got, valid)
		}
	}

	h := newTestHarness(t, nil)
	ownerLogin := h.loginUser(t, "sub-redir", "rediruser", "redir@example.com", "Redir User", []string{"fathom-users"})

	// Unauthenticated POST /locale must reject all open-redirect payloads and non-public paths back to /login.
	for _, payload := range append(append([]string(nil), attackPayloads...), "/websites", "/websites/abc") {
		rr := doReq(t, h.mux, http.MethodPost, "/locale", "", url.Values{
			"locale":   {"en-US"},
			"redirect": {payload},
		})
		if rr.Code != http.StatusSeeOther {
			t.Fatalf("unauth POST /locale redirect=%q status = %d, want 303", payload, rr.Code)
		}
		if loc := rr.Header().Get("Location"); loc != "/login" {
			t.Fatalf("unauth POST /locale redirect=%q Location = %q, want \"/login\"", payload, loc)
		}

		// Also verify Referer fallback rejects payloads and /websites back to /login.
		req := httptest.NewRequest(http.MethodPost, "/locale", strings.NewReader(url.Values{"locale": {"en-US"}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Referer", "http://localhost:8080"+payload)
		refRR := httptest.NewRecorder()
		h.mux.ServeHTTP(refRR, req)
		if refRR.Code != http.StatusSeeOther {
			t.Fatalf("unauth POST /locale referer=%q status = %d, want 303", payload, refRR.Code)
		}
		if loc := refRR.Header().Get("Location"); loc != "/login" {
			t.Fatalf("unauth POST /locale referer=%q Location = %q, want \"/login\"", payload, loc)
		}
	}

	// Unauthenticated POST /locale allows explicit safe unauthenticated paths: /login and /.
	for _, allowed := range []string{"/login", "/"} {
		rr := doReq(t, h.mux, http.MethodPost, "/locale", "", url.Values{
			"locale":   {"ja-JP"},
			"redirect": {allowed},
		})
		if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != allowed {
			t.Fatalf("unauth POST /locale redirect=%q = (%d, %q), want (303, %q)", allowed, rr.Code, rr.Header().Get("Location"), allowed)
		}
	}

	// Authenticated POST /locale rejects all attack payloads back to /websites, while allowing /websites and /login.
	for _, payload := range attackPayloads {
		rr := doReq(t, h.mux, http.MethodPost, "/locale", ownerLogin.RawSessionToken, url.Values{
			"_csrf":    {ownerLogin.Session.CSRFToken},
			"locale":   {"en-US"},
			"redirect": {payload},
		})
		if rr.Code != http.StatusSeeOther {
			t.Fatalf("auth POST /locale redirect=%q status = %d, want 303", payload, rr.Code)
		}
		if loc := rr.Header().Get("Location"); loc != "/websites" {
			t.Fatalf("auth POST /locale redirect=%q Location = %q, want \"/websites\"", payload, loc)
		}
	}
	for _, allowed := range []string{"/websites", "/websites?range=7d", "/login"} {
		rr := doReq(t, h.mux, http.MethodPost, "/locale", ownerLogin.RawSessionToken, url.Values{
			"_csrf":    {ownerLogin.Session.CSRFToken},
			"locale":   {"he-IL"},
			"redirect": {allowed},
		})
		if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != allowed {
			t.Fatalf("auth POST /locale redirect=%q = (%d, %q), want (303, %q)", allowed, rr.Code, rr.Header().Get("Location"), allowed)
		}
	}
}

func TestPublicShareRateLimitTrustedProxies(t *testing.T) {
	h := newTestHarness(t, func(cfg *config.Config) {
		cfg.TrustedProxies = []string{"10.0.0.0/8"}
	})

	ownerLogin := h.loginUser(t, "sub-share-rl", "sharer", "sharer@example.com", "Sharer", []string{"fathom-users"})
	ownerP, err := h.svc.AuthenticateSession(context.Background(), ownerLogin.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Share RL", "sharer.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	if _, err := h.svc.CreateShare(context.Background(), ownerP, domain.ShareEntityWebsite, site.ID, "Proxy RL Share", "proxy-rl-pub", domain.ShareParameters{}); err != nil {
		t.Fatalf("CreateShare: %v", err)
	}

	// 1. Behind a trusted proxy (10.1.2.3), two distinct X-Forwarded-For clients get independent buckets.
	for i := 0; i < 120; i++ {
		req := httptest.NewRequest(http.MethodGet, "/share/proxy-rl-pub", nil)
		req.RemoteAddr = "10.1.2.3:4567"
		req.Header.Set("X-Forwarded-For", "198.51.100.1")
		rr := httptest.NewRecorder()
		h.mux.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("client 1 request #%d = %d, want 200", i+1, rr.Code)
		}
	}

	// Client 1 is now rate-limited (429).
	c1Limited := httptest.NewRequest(http.MethodGet, "/share/proxy-rl-pub", nil)
	c1Limited.RemoteAddr = "10.1.2.3:4567"
	c1Limited.Header.Set("X-Forwarded-For", "198.51.100.1")
	c1LimitedRR := httptest.NewRecorder()
	h.mux.ServeHTTP(c1LimitedRR, c1Limited)
	if c1LimitedRR.Code != http.StatusTooManyRequests {
		t.Fatalf("client 1 request #121 = %d, want 429", c1LimitedRR.Code)
	}

	// Client 2 behind the same trusted proxy still has a fresh bucket (200).
	c2Req := httptest.NewRequest(http.MethodGet, "/share/proxy-rl-pub", nil)
	c2Req.RemoteAddr = "10.1.2.3:4567"
	c2Req.Header.Set("X-Forwarded-For", "198.51.100.2")
	c2RR := httptest.NewRecorder()
	h.mux.ServeHTTP(c2RR, c2Req)
	if c2RR.Code != http.StatusOK {
		t.Fatalf("client 2 request #1 = %d, want 200", c2RR.Code)
	}

	// 2. From an untrusted RemoteAddr, spoofed X-Forwarded-For and CF-Connecting-IP headers are ignored.
	const untrustedAddr = "203.0.113.99:1234"
	for i := 0; i < 120; i++ {
		req := httptest.NewRequest(http.MethodGet, "/share/proxy-rl-pub", nil)
		req.RemoteAddr = untrustedAddr
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", (i%200)+10))
		req.Header.Set("CF-Connecting-IP", fmt.Sprintf("192.0.2.%d", (i%200)+10))
		rr := httptest.NewRecorder()
		h.mux.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("untrusted RemoteAddr request #%d = %d, want 200", i+1, rr.Code)
		}
	}

	spoofedReq := httptest.NewRequest(http.MethodGet, "/share/proxy-rl-pub", nil)
	spoofedReq.RemoteAddr = untrustedAddr
	spoofedReq.Header.Set("X-Forwarded-For", "198.51.100.250")
	spoofedReq.Header.Set("CF-Connecting-IP", "192.0.2.250")
	spoofedRR := httptest.NewRecorder()
	h.mux.ServeHTTP(spoofedRR, spoofedReq)
	if spoofedRR.Code != http.StatusTooManyRequests {
		t.Fatalf("untrusted RemoteAddr request #121 with spoofed headers = %d, want 429", spoofedRR.Code)
	}
}
