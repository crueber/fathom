package httpapi

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/crypto"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type mockOIDCProvider struct {
	configured    bool
	authURL       string
	claims        oidc.Claims
	exchangeErr   error
	endSessionURL string
	lastChallenge string
	lastVerifier  string
	lastNonce     string
}

func (m *mockOIDCProvider) IsConfigured(_ context.Context) bool {
	return m.configured
}

func (m *mockOIDCProvider) AuthCodeURL(_ context.Context, state, nonce, codeChallenge string) (string, error) {
	m.lastChallenge = codeChallenge
	u, _ := url.Parse(m.authURL)
	if m.authURL == "" {
		u, _ = url.Parse("https://id.example.com/authorize")
	}
	q := u.Query()
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", codeChallenge)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (m *mockOIDCProvider) ExchangeAndVerify(_ context.Context, code, codeVerifier, expectedNonce string) (oidc.Claims, error) {
	m.lastVerifier = codeVerifier
	m.lastNonce = expectedNonce
	if m.exchangeErr != nil {
		return oidc.Claims{}, m.exchangeErr
	}
	return m.claims, nil
}

func (m *mockOIDCProvider) EndSessionURL(_ context.Context, postLogoutRedirectURI string) string {
	if m.endSessionURL == "" {
		return ""
	}
	return m.endSessionURL + "?post_logout_redirect_uri=" + url.QueryEscape(postLogoutRedirectURI)
}

func testConfig() config.Config {
	return config.Config{
		Addr:          ":8080",
		BaseURL:       "https://analytics.example.com",
		AppSecret:     "test-app-secret-32-bytes-minimum!!",
		CookieSecure:  false,
		SessionHours:  24,
		DefaultLocale: "en-US",
		OIDC: config.OIDCConfig{
			Issuer:        "https://id.example.com",
			ClientID:      "fathom-client",
			Scopes:        "openid profile email groups",
			EmailClaim:    "email",
			NameClaim:     "name",
			UsernameClaim: "preferred_username",
			GroupsClaim:   "groups",
			AdminGroup:    "fathom-admins",
			UserGroup:     "fathom-users",
			ViewerGroup:   "fathom-viewers",
			TeamPrefix:    "fathom-team-",
			RequireGroup:  false,
			AutoProvision: true,
			FromEnv:       map[string]bool{},
		},
	}
}

func newTestMux(t *testing.T, cfg config.Config, prov oidc.Provider) (*http.ServeMux, *service.Service, *service.MemStore) {
	t.Helper()
	st := service.NewMemStore()
	svc := service.New(st, cfg)
	mux := http.NewServeMux()
	RegisterOIDC(mux, svc, prov, cfg)
	RegisterAPI(mux, svc, prov, cfg)
	return mux, svc, st
}

func loginViaProvider(t *testing.T, mux *http.ServeMux, prov *mockOIDCProvider, claims oidc.Claims, next string) (*http.Cookie, string) {
	t.Helper()
	if prov != nil {
		prov.claims = claims
	}

	target := "/auth/oidc/login"
	if next != "" {
		target += "?next=" + url.QueryEscape(next)
	}
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302 from /auth/oidc/login, got %d", rec.Code)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("invalid redirect location: %v", err)
	}
	state := loc.Query().Get("state")
	if state == "" {
		t.Fatalf("expected state query parameter in OIDC redirect")
	}

	var txCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == oidcTxCookieName {
			txCookie = c
			break
		}
	}
	if txCookie == nil {
		t.Fatalf("expected %s cookie to be set", oidcTxCookieName)
	}
	if !txCookie.HttpOnly || txCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected HttpOnly SameSite=Lax on tx cookie, got HttpOnly=%v SameSite=%v", txCookie.HttpOnly, txCookie.SameSite)
	}

	cbReq := httptest.NewRequest(http.MethodGet, "/auth/oidc/callback?code=auth-code-123&state="+url.QueryEscape(state), nil)
	cbReq.AddCookie(txCookie)
	cbRec := httptest.NewRecorder()
	mux.ServeHTTP(cbRec, cbReq)

	if cbRec.Code != http.StatusFound {
		t.Fatalf("expected 302 from /auth/oidc/callback, got %d", cbRec.Code)
	}

	var sessCookie *http.Cookie
	for _, c := range cbRec.Result().Cookies() {
		if c.Name == SessionCookieName && c.Value != "" {
			sessCookie = c
			break
		}
	}
	return sessCookie, cbRec.Header().Get("Location")
}

func fetchCSRFToken(t *testing.T, mux *http.ServeMux, sessCookie *http.Cookie) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/auth/verify", nil)
	req.AddCookie(sessCookie)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/auth/verify, got %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		CSRFToken string `json:"csrfToken"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode verify response: %v", err)
	}
	if body.CSRFToken == "" {
		t.Fatalf("expected non-empty csrfToken from /api/auth/verify")
	}
	return body.CSRFToken
}

func TestOIDCLoginCallbackSetsCookieAndAuthenticatesAPI(t *testing.T) {
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true, endSessionURL: "https://id.example.com/logout"}
	mux, _, _ := newTestMux(t, cfg, prov)

	sessCookie, redirectTo := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:      "https://id.example.com",
		Subject:     "sub-alice",
		Username:    "alice",
		Email:       "alice@example.com",
		DisplayName: "Alice",
		Groups:      []string{"fathom-admins"},
	}, "/dashboard?range=7d")

	if redirectTo != "/dashboard?range=7d" {
		t.Fatalf("expected redirect to /dashboard?range=7d, got %q", redirectTo)
	}
	if sessCookie == nil {
		t.Fatalf("expected %s cookie to be set", SessionCookieName)
	}
	if !sessCookie.HttpOnly {
		t.Fatalf("expected session cookie HttpOnly=true")
	}
	if sessCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected session cookie SameSite=Lax, got %v", sessCookie.SameSite)
	}

	// Authenticated GET /api/websites succeeds
	req := httptest.NewRequest(http.MethodGet, "/api/websites", nil)
	req.AddCookie(sessCookie)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /api/websites, got %d: %s", rec.Code, rec.Body.String())
	}

	// Unsafe open redirect next=//evil.com falls back to /websites
	sess2, redir2 := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-alice",
		Username: "alice",
		Email:    "alice@example.com",
		Groups:   []string{"fathom-admins"},
	}, "//evil.com")
	if redir2 != "/websites" {
		t.Fatalf("expected unsafe next path to fall back to /websites, got %q", redir2)
	}
	if sess2 == nil {
		t.Fatalf("expected session cookie on second login")
	}

	// POST /logout with valid _csrf form field revokes session & redirects to IdP end_session_url
	csrf := fetchCSRFToken(t, mux, sess2)
	form := url.Values{"_csrf": {csrf}}
	logoutReq := httptest.NewRequest(http.MethodPost, "/logout", strings.NewReader(form.Encode()))
	logoutReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	logoutReq.AddCookie(sess2)
	logoutRec := httptest.NewRecorder()
	mux.ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusFound {
		t.Fatalf("expected 302 from POST /logout, got %d", logoutRec.Code)
	}
	if !strings.HasPrefix(logoutRec.Header().Get("Location"), "https://id.example.com/logout") {
		t.Fatalf("expected redirect to IdP end_session_url, got %q", logoutRec.Header().Get("Location"))
	}

	// Session should now be revoked
	afterLogout := httptest.NewRequest(http.MethodGet, "/api/websites", nil)
	afterLogout.AddCookie(sess2)
	afterRec := httptest.NewRecorder()
	mux.ServeHTTP(afterRec, afterLogout)
	if afterRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", afterRec.Code)
	}
}

func TestOIDCUnconfiguredAndGroupDeniedRedirects(t *testing.T) {
	t.Run("unconfigured provider redirects to /login?error=unconfigured", func(t *testing.T) {
		cfg := testConfig()
		prov := &mockOIDCProvider{configured: false}
		mux, _, _ := newTestMux(t, cfg, prov)

		req := httptest.NewRequest(http.MethodGet, "/auth/oidc/login", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login?error=unconfigured" {
			t.Fatalf("expected 302 to /login?error=unconfigured, got %d %q", rec.Code, rec.Header().Get("Location"))
		}
	})

	t.Run("group-denied user redirects to /login?error=denied", func(t *testing.T) {
		cfg := testConfig()
		cfg.OIDC.RequireGroup = true
		prov := &mockOIDCProvider{configured: true}
		mux, _, _ := newTestMux(t, cfg, prov)

		sessCookie, redir := loginViaProvider(t, mux, prov, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  "sub-nogroup",
			Username: "nogroup",
			Email:    "nogroup@example.com",
			Groups:   []string{"unrelated-group"},
		}, "/websites")
		if sessCookie != nil {
			t.Fatalf("expected no session cookie when group-denied")
		}
		if redir != "/login?error=denied" {
			t.Fatalf("expected redirect to /login?error=denied, got %q", redir)
		}
	})
}

func TestCSRFEnforcementOnMutatingCookieRequests(t *testing.T) {
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, _, _ := newTestMux(t, cfg, prov)

	sessCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-bob",
		Username: "bob",
		Email:    "bob@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	csrf := fetchCSRFToken(t, mux, sessCookie)

	// Missing X-CSRF-Token -> 403
	reqNoCSRF := httptest.NewRequest(http.MethodPost, "/api/websites", strings.NewReader(`{"name":"Blog","domain":"blog.example.com"}`))
	reqNoCSRF.Header.Set("Content-Type", "application/json")
	reqNoCSRF.AddCookie(sessCookie)
	recNoCSRF := httptest.NewRecorder()
	mux.ServeHTTP(recNoCSRF, reqNoCSRF)
	if recNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when X-CSRF-Token missing, got %d: %s", recNoCSRF.Code, recNoCSRF.Body.String())
	}

	// Cross-site Sec-Fetch-Site -> 403 even with token
	reqCross := httptest.NewRequest(http.MethodPost, "/api/websites", strings.NewReader(`{"name":"Blog","domain":"blog.example.com"}`))
	reqCross.Header.Set("Content-Type", "application/json")
	reqCross.Header.Set("X-CSRF-Token", csrf)
	reqCross.Header.Set("Sec-Fetch-Site", "cross-site")
	reqCross.AddCookie(sessCookie)
	recCross := httptest.NewRecorder()
	mux.ServeHTTP(recCross, reqCross)
	if recCross.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site Sec-Fetch-Site, got %d", recCross.Code)
	}

	// Mismatched Origin -> 403
	reqBadOrigin := httptest.NewRequest(http.MethodPost, "/api/websites", strings.NewReader(`{"name":"Blog","domain":"blog.example.com"}`))
	reqBadOrigin.Host = "analytics.example.com"
	reqBadOrigin.Header.Set("Origin", "https://evil.example.com")
	reqBadOrigin.Header.Set("X-CSRF-Token", csrf)
	reqBadOrigin.AddCookie(sessCookie)
	recBadOrigin := httptest.NewRecorder()
	mux.ServeHTTP(recBadOrigin, reqBadOrigin)
	if recBadOrigin.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched Origin, got %d", recBadOrigin.Code)
	}

	// Valid X-CSRF-Token + same-origin -> 201 Created
	reqOK := httptest.NewRequest(http.MethodPost, "/api/websites", strings.NewReader(`{"name":"Blog","domain":"blog.example.com"}`))
	reqOK.Host = "analytics.example.com"
	reqOK.Header.Set("Origin", "https://analytics.example.com")
	reqOK.Header.Set("Sec-Fetch-Site", "same-origin")
	reqOK.Header.Set("Content-Type", "application/json")
	reqOK.Header.Set("X-CSRF-Token", csrf)
	reqOK.AddCookie(sessCookie)
	recOK := httptest.NewRecorder()
	mux.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusCreated {
		t.Fatalf("expected 201 with valid CSRF token, got %d: %s", recOK.Code, recOK.Body.String())
	}
}

func TestBearerAPIKeyPermissionsAndRestrictions(t *testing.T) {
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, _, _ := newTestMux(t, cfg, prov)

	// Log in as admin to create an API key via browser session
	adminCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-admin",
		Username: "admin",
		Email:    "admin@example.com",
		Groups:   []string{"fathom-admins"},
	}, "")
	csrf := fetchCSRFToken(t, mux, adminCookie)

	createKeyReq := httptest.NewRequest(http.MethodPost, "/api/me/api-keys", strings.NewReader(`{"name":"CI Key"}`))
	createKeyReq.Header.Set("Content-Type", "application/json")
	createKeyReq.Header.Set("X-CSRF-Token", csrf)
	createKeyReq.AddCookie(adminCookie)
	createKeyRec := httptest.NewRecorder()
	mux.ServeHTTP(createKeyRec, createKeyReq)
	if createKeyRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating API key, got %d: %s", createKeyRec.Code, createKeyRec.Body.String())
	}
	var keyResp struct {
		RawKey string `json:"rawKey"`
	}
	if err := json.Unmarshal(createKeyRec.Body.Bytes(), &keyResp); err != nil {
		t.Fatalf("decode create API key response: %v", err)
	}
	if !strings.HasPrefix(keyResp.RawKey, "fathom_") {
		t.Fatalf("expected fathom_* rawKey, got %q", keyResp.RawKey)
	}

	// Bearer key allowed on GET /api/websites and POST /api/websites (no CSRF needed)
	getSites := httptest.NewRequest(http.MethodGet, "/api/websites", nil)
	getSites.Header.Set("Authorization", "Bearer "+keyResp.RawKey)
	getSitesRec := httptest.NewRecorder()
	mux.ServeHTTP(getSitesRec, getSites)
	if getSitesRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /api/websites with Bearer key, got %d: %s", getSitesRec.Code, getSitesRec.Body.String())
	}

	// Bearer key forbidden (403) on /api/me/api-keys and /api/admin/sso
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/me/api-keys", ""},
		{http.MethodPost, "/api/me/api-keys", `{"name":"nested"}`},
		{http.MethodGet, "/api/admin/sso", ""},
		{http.MethodPut, "/api/admin/sso", `{"issuer":"https://other.example.com"}`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+keyResp.RawKey)
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for API key on %s %s, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestUnauthorizedUserGets404OnOtherUsersResources(t *testing.T) {
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, _, _ := newTestMux(t, cfg, prov)

	aliceCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-alice",
		Username: "alice",
		Email:    "alice@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	aliceCSRF := fetchCSRFToken(t, mux, aliceCookie)

	bobCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-bob",
		Username: "bob",
		Email:    "bob@example.com",
		Groups:   []string{"fathom-users"},
	}, "")

	// Alice creates a personal website and a team
	siteReq := httptest.NewRequest(http.MethodPost, "/api/websites", strings.NewReader(`{"name":"Alice Site","domain":"alice.example.com"}`))
	siteReq.Header.Set("Content-Type", "application/json")
	siteReq.Header.Set("X-CSRF-Token", aliceCSRF)
	siteReq.AddCookie(aliceCookie)
	siteRec := httptest.NewRecorder()
	mux.ServeHTTP(siteRec, siteReq)
	if siteRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating website, got %d: %s", siteRec.Code, siteRec.Body.String())
	}
	var site struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(siteRec.Body.Bytes(), &site)

	teamReq := httptest.NewRequest(http.MethodPost, "/api/teams", strings.NewReader(`{"name":"Alice Team"}`))
	teamReq.Header.Set("Content-Type", "application/json")
	teamReq.Header.Set("X-CSRF-Token", aliceCSRF)
	teamReq.AddCookie(aliceCookie)
	teamRec := httptest.NewRecorder()
	mux.ServeHTTP(teamRec, teamReq)
	if teamRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating team, got %d: %s", teamRec.Code, teamRec.Body.String())
	}
	var team struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(teamRec.Body.Bytes(), &team)

	// Bob gets 404 on Alice's website and team
	for _, path := range []string{"/api/websites/" + site.ID, "/api/teams/" + team.ID} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(bobCookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for unauthorized user on %s, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestAdminSSODoesNotExposeClientSecret(t *testing.T) {
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, _, _ := newTestMux(t, cfg, prov)

	adminCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-admin",
		Username: "admin",
		Email:    "admin@example.com",
		Groups:   []string{"fathom-admins"},
	}, "")
	csrf := fetchCSRFToken(t, mux, adminCookie)

	const rawSecret = "super-secret-oidc-client-secret-value"
	putPayload := `{
		"issuer": "https://idp.example.com",
		"clientId": "fathom-prod",
		"clientSecret": "` + rawSecret + `",
		"requireGroup": true
	}`
	putReq := httptest.NewRequest(http.MethodPut, "/api/admin/sso", strings.NewReader(putPayload))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.Header.Set("X-CSRF-Token", csrf)
	putReq.AddCookie(adminCookie)
	putRec := httptest.NewRecorder()
	mux.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from PUT /api/admin/sso, got %d: %s", putRec.Code, putRec.Body.String())
	}
	if bytes.Contains(putRec.Body.Bytes(), []byte(rawSecret)) {
		t.Fatalf("PUT /api/admin/sso leaked raw client secret in response")
	}

	getReq := httptest.NewRequest(http.MethodGet, "/api/admin/sso", nil)
	getReq.AddCookie(adminCookie)
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from GET /api/admin/sso, got %d: %s", getRec.Code, getRec.Body.String())
	}
	if bytes.Contains(getRec.Body.Bytes(), []byte(rawSecret)) {
		t.Fatalf("GET /api/admin/sso leaked raw client secret in response")
	}

	var ssoResp domain.OIDCSettings
	if err := json.Unmarshal(getRec.Body.Bytes(), &ssoResp); err != nil {
		t.Fatalf("decode GET /api/admin/sso: %v", err)
	}
	if !ssoResp.HasSecret {
		t.Fatalf("expected hasSecret=true in GET /api/admin/sso response")
	}
	if ssoResp.Issuer != "https://idp.example.com" || ssoResp.ClientID != "fathom-prod" || !ssoResp.RequireGroup {
		t.Fatalf("unexpected SSO settings returned: %+v", ssoResp)
	}
	if !ssoResp.AutoProvision {
		t.Fatalf("expected omitted autoProvision to preserve existing true value")
	}
}

type failingPingStore struct {
	store.MetadataStore
}

func (f failingPingStore) Ping(context.Context) error {
	return errors.New("db down")
}

func TestHeartbeatAndCoreEndpoints(t *testing.T) {
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, _, _ := newTestMux(t, cfg, prov)

	// Heartbeat healthy
	hbReq := httptest.NewRequest(http.MethodGet, "/api/heartbeat", nil)
	hbRec := httptest.NewRecorder()
	mux.ServeHTTP(hbRec, hbReq)
	if hbRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/heartbeat, got %d", hbRec.Code)
	}

	// Heartbeat unhealthy -> 503
	badMux := http.NewServeMux()
	badSvc := service.New(failingPingStore{MetadataStore: service.NewMemStore()}, cfg)
	RegisterAPI(badMux, badSvc, prov, cfg)
	badRec := httptest.NewRecorder()
	badMux.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, "/api/heartbeat", nil))
	if badRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on failing /api/heartbeat, got %d", badRec.Code)
	}

	// Profile update & website pin flow
	aliceCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:      "https://id.example.com",
		Subject:     "sub-alice",
		Username:    "alice",
		Email:       "alice@example.com",
		DisplayName: "Alice",
		Groups:      []string{"fathom-users"},
	}, "")
	csrf := fetchCSRFToken(t, mux, aliceCookie)

	patchMe := httptest.NewRequest(http.MethodPatch, "/api/me", strings.NewReader(`{"theme":"light"}`))
	patchMe.Header.Set("Content-Type", "application/json")
	patchMe.Header.Set("X-CSRF-Token", csrf)
	patchMe.AddCookie(aliceCookie)
	patchRec := httptest.NewRecorder()
	mux.ServeHTTP(patchRec, patchMe)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on PATCH /api/me, got %d: %s", patchRec.Code, patchRec.Body.String())
	}

	// Create website then pin/unpin
	siteReq := httptest.NewRequest(http.MethodPost, "/api/websites", strings.NewReader(`{"name":"Main","domain":"main.example.com"}`))
	siteReq.Header.Set("Content-Type", "application/json")
	siteReq.Header.Set("X-CSRF-Token", csrf)
	siteReq.AddCookie(aliceCookie)
	siteRec := httptest.NewRecorder()
	mux.ServeHTTP(siteRec, siteReq)
	var site struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(siteRec.Body.Bytes(), &site)

	pinReq := httptest.NewRequest(http.MethodPost, "/api/websites/"+site.ID+"/pin", nil)
	pinReq.Header.Set("X-CSRF-Token", csrf)
	pinReq.AddCookie(aliceCookie)
	pinRec := httptest.NewRecorder()
	mux.ServeHTTP(pinRec, pinReq)
	if pinRec.Code != http.StatusOK {
		t.Fatalf("expected 200 pinning website, got %d: %s", pinRec.Code, pinRec.Body.String())
	}

	unpinReq := httptest.NewRequest(http.MethodDelete, "/api/websites/"+site.ID+"/pin", nil)
	unpinReq.Header.Set("X-CSRF-Token", csrf)
	unpinReq.AddCookie(aliceCookie)
	unpinRec := httptest.NewRecorder()
	mux.ServeHTTP(unpinRec, unpinReq)
	if unpinRec.Code != http.StatusOK {
		t.Fatalf("expected 200 unpinning website, got %d: %s", unpinRec.Code, unpinRec.Body.String())
	}
}

func TestWebsiteResetAndTransfer(t *testing.T) {
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, _, st := newTestMux(t, cfg, prov)

	adminCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-admin",
		Username: "admin",
		Email:    "admin@example.com",
		Groups:   []string{"fathom-admins"},
	}, "")
	adminCSRF := fetchCSRFToken(t, mux, adminCookie)

	aliceCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-alice",
		Username: "alice",
		Email:    "alice@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	aliceCSRF := fetchCSRFToken(t, mux, aliceCookie)

	bobCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-bob",
		Username: "bob",
		Email:    "bob@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	bobCSRF := fetchCSRFToken(t, mux, bobCookie)

	aliceUser, err := st.GetUserByUsername(context.Background(), "alice")
	if err != nil {
		t.Fatalf("GetUserByUsername(alice): %v", err)
	}
	bobUser, err := st.GetUserByUsername(context.Background(), "bob")
	if err != nil {
		t.Fatalf("GetUserByUsername(bob): %v", err)
	}

	// Alice creates a personal website and a team with Bob as team-member (non-manager).
	siteReq := httptest.NewRequest(http.MethodPost, "/api/websites", strings.NewReader(`{"name":"Alice Site","domain":"alice.example.com"}`))
	siteReq.Header.Set("Content-Type", "application/json")
	siteReq.Header.Set("X-CSRF-Token", aliceCSRF)
	siteReq.AddCookie(aliceCookie)
	siteRec := httptest.NewRecorder()
	mux.ServeHTTP(siteRec, siteReq)
	if siteRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating website, got %d: %s", siteRec.Code, siteRec.Body.String())
	}
	var site websiteDTO
	if err := json.Unmarshal(siteRec.Body.Bytes(), &site); err != nil {
		t.Fatalf("decode website: %v", err)
	}

	// Seed an analytics event for the website so reset clears it.
	if err := st.IngestEvents(context.Background(), []store.EventEnvelope{{
		EventID:   uuid.New(),
		WebsiteID: site.ID,
		SessionID: uuid.New(),
		VisitID:   uuid.New(),
		EventType: 1,
		URLPath:   "/",
		CreatedAt: time.Now().UTC(),
	}}); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}

	teamReq := httptest.NewRequest(http.MethodPost, "/api/teams", strings.NewReader(`{"name":"Alpha Team"}`))
	teamReq.Header.Set("Content-Type", "application/json")
	teamReq.Header.Set("X-CSRF-Token", aliceCSRF)
	teamReq.AddCookie(aliceCookie)
	teamRec := httptest.NewRecorder()
	mux.ServeHTTP(teamRec, teamReq)
	if teamRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating team, got %d: %s", teamRec.Code, teamRec.Body.String())
	}
	var team teamDTO
	if err := json.Unmarshal(teamRec.Body.Bytes(), &team); err != nil {
		t.Fatalf("decode team: %v", err)
	}

	addMemberReq := httptest.NewRequest(http.MethodPost, "/api/teams/"+team.ID.String()+"/users",
		strings.NewReader(`{"userId":"`+bobUser.ID.String()+`","role":"team-member"}`))
	addMemberReq.Header.Set("Content-Type", "application/json")
	addMemberReq.Header.Set("X-CSRF-Token", aliceCSRF)
	addMemberReq.AddCookie(aliceCookie)
	addMemberRec := httptest.NewRecorder()
	mux.ServeHTTP(addMemberRec, addMemberReq)
	if addMemberRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 adding Bob as team-member, got %d: %s", addMemberRec.Code, addMemberRec.Body.String())
	}

	// Unauthorized Bob gets 404 on reset & transfer before joining/receiving access.
	for _, path := range []string{"/api/websites/" + site.ID.String() + "/reset", "/api/websites/" + site.ID.String() + "/transfer"} {
		body := ""
		if strings.HasSuffix(path, "/transfer") {
			body = `{"userId":"` + bobUser.ID.String() + `"}`
		}
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", bobCSRF)
		req.AddCookie(bobCookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for unauthorized user on %s, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	// Alice resets her website -> 200 {"ok":true}, resetAt populated.
	resetReq := httptest.NewRequest(http.MethodPost, "/api/websites/"+site.ID.String()+"/reset", nil)
	resetReq.Header.Set("X-CSRF-Token", aliceCSRF)
	resetReq.AddCookie(aliceCookie)
	resetRec := httptest.NewRecorder()
	mux.ServeHTTP(resetRec, resetReq)
	if resetRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on reset, got %d: %s", resetRec.Code, resetRec.Body.String())
	}
	var resetResp map[string]bool
	if err := json.Unmarshal(resetRec.Body.Bytes(), &resetResp); err != nil || !resetResp["ok"] {
		t.Fatalf("unexpected reset response: %s", resetRec.Body.String())
	}
	storedSite, err := st.GetWebsiteByID(context.Background(), site.ID)
	if err != nil || storedSite.ResetAt == nil {
		t.Fatalf("expected website ResetAt to be set, got %v (err=%v)", storedSite.ResetAt, err)
	}

	// Invalid dual-target transfer -> 400.
	dualReq := httptest.NewRequest(http.MethodPost, "/api/websites/"+site.ID.String()+"/transfer",
		strings.NewReader(`{"userId":"`+aliceUser.ID.String()+`","teamId":"`+team.ID.String()+`"}`))
	dualReq.Header.Set("Content-Type", "application/json")
	dualReq.Header.Set("X-CSRF-Token", aliceCSRF)
	dualReq.AddCookie(aliceCookie)
	dualRec := httptest.NewRecorder()
	mux.ServeHTTP(dualRec, dualReq)
	if dualRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on dual-target transfer, got %d: %s", dualRec.Code, dualRec.Body.String())
	}

	// Empty target transfer -> 400.
	emptyReq := httptest.NewRequest(http.MethodPost, "/api/websites/"+site.ID.String()+"/transfer", strings.NewReader(`{}`))
	emptyReq.Header.Set("Content-Type", "application/json")
	emptyReq.Header.Set("X-CSRF-Token", aliceCSRF)
	emptyReq.AddCookie(aliceCookie)
	emptyRec := httptest.NewRecorder()
	mux.ServeHTTP(emptyRec, emptyReq)
	if emptyRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty transfer, got %d: %s", emptyRec.Code, emptyRec.Body.String())
	}

	// Alice transfers personal website to Alpha Team -> 200.
	toTeamReq := httptest.NewRequest(http.MethodPost, "/api/websites/"+site.ID.String()+"/transfer",
		strings.NewReader(`{"teamId":"`+team.ID.String()+`"}`))
	toTeamReq.Header.Set("Content-Type", "application/json")
	toTeamReq.Header.Set("X-CSRF-Token", aliceCSRF)
	toTeamReq.AddCookie(aliceCookie)
	toTeamRec := httptest.NewRecorder()
	mux.ServeHTTP(toTeamRec, toTeamReq)
	if toTeamRec.Code != http.StatusOK {
		t.Fatalf("expected 200 transferring to team, got %d: %s", toTeamRec.Code, toTeamRec.Body.String())
	}
	var transferred websiteDTO
	if err := json.Unmarshal(toTeamRec.Body.Bytes(), &transferred); err != nil {
		t.Fatalf("decode transferred website: %v", err)
	}
	if transferred.TeamID == nil || *transferred.TeamID != team.ID || transferred.UserID != nil {
		t.Fatalf("expected website owned by team %s, got userId=%v teamId=%v", team.ID, transferred.UserID, transferred.TeamID)
	}

	// Bob (team-member, non-manager) gets 403 on reset and transfer.
	bobResetReq := httptest.NewRequest(http.MethodPost, "/api/websites/"+site.ID.String()+"/reset", nil)
	bobResetReq.Header.Set("X-CSRF-Token", bobCSRF)
	bobResetReq.AddCookie(bobCookie)
	bobResetRec := httptest.NewRecorder()
	mux.ServeHTTP(bobResetRec, bobResetReq)
	if bobResetRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for team-member on reset, got %d: %s", bobResetRec.Code, bobResetRec.Body.String())
	}

	bobTransferReq := httptest.NewRequest(http.MethodPost, "/api/websites/"+site.ID.String()+"/transfer",
		strings.NewReader(`{"userId":"`+bobUser.ID.String()+`"}`))
	bobTransferReq.Header.Set("Content-Type", "application/json")
	bobTransferReq.Header.Set("X-CSRF-Token", bobCSRF)
	bobTransferReq.AddCookie(bobCookie)
	bobTransferRec := httptest.NewRecorder()
	mux.ServeHTTP(bobTransferRec, bobTransferReq)
	if bobTransferRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for team-member on transfer, got %d: %s", bobTransferRec.Code, bobTransferRec.Body.String())
	}

	// Non-admin Alice cannot transfer website directly to another user (Bob) -> 403.
	toBobReq := httptest.NewRequest(http.MethodPost, "/api/websites/"+site.ID.String()+"/transfer",
		strings.NewReader(`{"userId":"`+bobUser.ID.String()+`"}`))
	toBobReq.Header.Set("Content-Type", "application/json")
	toBobReq.Header.Set("X-CSRF-Token", aliceCSRF)
	toBobReq.AddCookie(aliceCookie)
	toBobRec := httptest.NewRecorder()
	mux.ServeHTTP(toBobRec, toBobReq)
	if toBobRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin transferring to another user, got %d: %s", toBobRec.Code, toBobRec.Body.String())
	}

	// Alice transfers team website back to herself -> 200.
	toSelfReq := httptest.NewRequest(http.MethodPost, "/api/websites/"+site.ID.String()+"/transfer",
		strings.NewReader(`{"userId":"`+aliceUser.ID.String()+`"}`))
	toSelfReq.Header.Set("Content-Type", "application/json")
	toSelfReq.Header.Set("X-CSRF-Token", aliceCSRF)
	toSelfReq.AddCookie(aliceCookie)
	toSelfRec := httptest.NewRecorder()
	mux.ServeHTTP(toSelfRec, toSelfReq)
	if toSelfRec.Code != http.StatusOK {
		t.Fatalf("expected 200 transferring back to self, got %d: %s", toSelfRec.Code, toSelfRec.Body.String())
	}

	// Admin can transfer website to Bob -> 200.
	adminTransferReq := httptest.NewRequest(http.MethodPost, "/api/websites/"+site.ID.String()+"/transfer",
		strings.NewReader(`{"userId":"`+bobUser.ID.String()+`"}`))
	adminTransferReq.Header.Set("Content-Type", "application/json")
	adminTransferReq.Header.Set("X-CSRF-Token", adminCSRF)
	adminTransferReq.AddCookie(adminCookie)
	adminTransferRec := httptest.NewRecorder()
	mux.ServeHTTP(adminTransferRec, adminTransferReq)
	if adminTransferRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin transfer to Bob, got %d: %s", adminTransferRec.Code, adminTransferRec.Body.String())
	}
	var bobOwned websiteDTO
	if err := json.Unmarshal(adminTransferRec.Body.Bytes(), &bobOwned); err != nil {
		t.Fatalf("decode admin transferred website: %v", err)
	}
	if bobOwned.UserID == nil || *bobOwned.UserID != bobUser.ID || bobOwned.TeamID != nil {
		t.Fatalf("expected website owned by Bob %s, got userId=%v teamId=%v", bobUser.ID, bobOwned.UserID, bobOwned.TeamID)
	}
}

func TestTeamAccessCodeHiddenUnlessCanManage(t *testing.T) {
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, _, st := newTestMux(t, cfg, prov)

	loginUser := func(sub, username, group string) (*http.Cookie, string, uuid.UUID) {
		t.Helper()
		cookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  sub,
			Username: username,
			Email:    username + "@example.com",
			Groups:   []string{group},
		}, "")
		csrf := fetchCSRFToken(t, mux, cookie)
		u, err := st.GetUserByUsername(context.Background(), username)
		if err != nil {
			t.Fatalf("GetUserByUsername(%s): %v", username, err)
		}
		return cookie, csrf, u.ID
	}

	ownerCookie, ownerCSRF, _ := loginUser("sub-owner", "owner", "fathom-users")
	managerCookie, _, managerID := loginUser("sub-mgr", "manager", "fathom-users")
	memberCookie, _, memberID := loginUser("sub-mem", "member", "fathom-users")
	teamViewerCookie, _, teamViewerID := loginUser("sub-tv", "teamviewer", "fathom-users")
	globalViewerCookie, _, globalViewerID := loginUser("sub-gv", "globalviewer", "fathom-viewers")
	adminCookie, _, adminID := loginUser("sub-adm", "sysadmin", "fathom-admins")

	createTeamReq := httptest.NewRequest(http.MethodPost, "/api/teams", strings.NewReader(`{"name":"Secret Code Team"}`))
	createTeamReq.Header.Set("Content-Type", "application/json")
	createTeamReq.Header.Set("X-CSRF-Token", ownerCSRF)
	createTeamReq.AddCookie(ownerCookie)
	createTeamRec := httptest.NewRecorder()
	mux.ServeHTTP(createTeamRec, createTeamReq)
	if createTeamRec.Code != http.StatusCreated {
		t.Fatalf("create team failed: %d %s", createTeamRec.Code, createTeamRec.Body.String())
	}
	var createdTeam teamDTO
	if err := json.Unmarshal(createTeamRec.Body.Bytes(), &createdTeam); err != nil {
		t.Fatalf("decode team: %v", err)
	}
	if createdTeam.AccessCode == "" {
		t.Fatalf("expected non-empty accessCode on team creation")
	}

	addMember := func(userID uuid.UUID, role domain.TeamRole) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/teams/"+createdTeam.ID.String()+"/users",
			strings.NewReader(`{"userId":"`+userID.String()+`","role":"`+string(role)+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", ownerCSRF)
		req.AddCookie(ownerCookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("add member (%s, %s) failed: %d %s", userID, role, rec.Code, rec.Body.String())
		}
	}

	addMember(managerID, domain.TeamRoleManager)
	addMember(memberID, domain.TeamRoleMember)
	addMember(teamViewerID, domain.TeamRoleViewOnly)
	addMember(globalViewerID, domain.TeamRoleManager) // Global view-only must still mask accessCode even with team-manager role.
	addMember(adminID, domain.TeamRoleViewOnly)       // Global admin still sees accessCode even with team-view-only role.

	for _, tc := range []struct {
		name     string
		cookie   *http.Cookie
		wantCode bool
	}{
		{"team-owner", ownerCookie, true},
		{"team-manager", managerCookie, true},
		{"global-admin", adminCookie, true},
		{"team-member", memberCookie, false},
		{"team-view-only", teamViewerCookie, false},
		{"global-view-only", globalViewerCookie, false},
	} {
		listReq := httptest.NewRequest(http.MethodGet, "/api/teams", nil)
		listReq.AddCookie(tc.cookie)
		listRec := httptest.NewRecorder()
		mux.ServeHTTP(listRec, listReq)
		if listRec.Code != http.StatusOK {
			t.Fatalf("%s GET /api/teams = %d: %s", tc.name, listRec.Code, listRec.Body.String())
		}
		var listResp []teamWithRoleDTO
		if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil || len(listResp) != 1 {
			t.Fatalf("%s decode GET /api/teams failed: len=%d err=%v", tc.name, len(listResp), err)
		}
		if tc.wantCode && listResp[0].Team.AccessCode != createdTeam.AccessCode {
			t.Fatalf("%s GET /api/teams accessCode = %q, want %q", tc.name, listResp[0].Team.AccessCode, createdTeam.AccessCode)
		}
		if !tc.wantCode && listResp[0].Team.AccessCode != "" {
			t.Fatalf("%s GET /api/teams leaked accessCode = %q", tc.name, listResp[0].Team.AccessCode)
		}

		getReq := httptest.NewRequest(http.MethodGet, "/api/teams/"+createdTeam.ID.String(), nil)
		getReq.AddCookie(tc.cookie)
		getRec := httptest.NewRecorder()
		mux.ServeHTTP(getRec, getReq)
		if getRec.Code != http.StatusOK {
			t.Fatalf("%s GET /api/teams/{id} = %d: %s", tc.name, getRec.Code, getRec.Body.String())
		}
		var getResp teamWithRoleDTO
		if err := json.Unmarshal(getRec.Body.Bytes(), &getResp); err != nil {
			t.Fatalf("%s decode GET /api/teams/{id} failed: %v", tc.name, err)
		}
		if tc.wantCode && getResp.Team.AccessCode != createdTeam.AccessCode {
			t.Fatalf("%s GET /api/teams/{id} accessCode = %q, want %q", tc.name, getResp.Team.AccessCode, createdTeam.AccessCode)
		}
		if !tc.wantCode && getResp.Team.AccessCode != "" {
			t.Fatalf("%s GET /api/teams/{id} leaked accessCode = %q", tc.name, getResp.Team.AccessCode)
		}
	}
}

func TestAuthCacheHygieneHeaders(t *testing.T) {
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, _, _ := newTestMux(t, cfg, prov)

	aliceCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-cache",
		Username: "cacheuser",
		Email:    "cache@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	csrf := fetchCSRFToken(t, mux, aliceCookie)

	assertHeaders := func(rec *httptest.ResponseRecorder, label string) {
		t.Helper()
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("%s Cache-Control = %q, want %q", label, cc, "no-store")
		}
		if vary := rec.Header().Get("Vary"); vary != "Cookie" {
			t.Fatalf("%s Vary = %q, want %q", label, vary, "Cookie")
		}
	}

	verifyReq := httptest.NewRequest(http.MethodGet, "/api/auth/verify", nil)
	verifyReq.AddCookie(aliceCookie)
	verifyRec := httptest.NewRecorder()
	mux.ServeHTTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/verify = %d: %s", verifyRec.Code, verifyRec.Body.String())
	}
	assertHeaders(verifyRec, "GET /api/auth/verify")

	keyReq := httptest.NewRequest(http.MethodPost, "/api/me/api-keys", strings.NewReader(`{"name":"Hygiene Key"}`))
	keyReq.Header.Set("Content-Type", "application/json")
	keyReq.Header.Set("X-CSRF-Token", csrf)
	keyReq.AddCookie(aliceCookie)
	keyRec := httptest.NewRecorder()
	mux.ServeHTTP(keyRec, keyReq)
	if keyRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/me/api-keys = %d: %s", keyRec.Code, keyRec.Body.String())
	}
	assertHeaders(keyRec, "POST /api/me/api-keys")
}

func TestOIDCTxSecretAndSanitizeNextPath(t *testing.T) {
	t.Run("oidcTxSecret derives domain-separated HKDF key when AppSecret is set", func(t *testing.T) {
		cfg := config.Config{AppSecret: "my-test-app-secret-32-bytes-long!"}
		got := oidcTxSecret(cfg)
		if got == "" || got == cfg.AppSecret {
			t.Fatalf("expected derived key distinct from AppSecret, got %q", got)
		}
		wantBytes, err := crypto.DeriveHMACKey(cfg.AppSecret, "fathom-oidc-tx-v1")
		if err != nil {
			t.Fatalf("DeriveHMACKey failed: %v", err)
		}
		if want := hex.EncodeToString(wantBytes); got != want {
			t.Fatalf("oidcTxSecret = %q, want %q", got, want)
		}

		// Round-trip encrypt/decrypt works with the derived secret.
		sealed, err := crypto.Encrypt("tx-payload", got)
		if err != nil {
			t.Fatalf("Encrypt failed: %v", err)
		}
		plain, err := crypto.Decrypt(sealed, got)
		if err != nil || plain != "tx-payload" {
			t.Fatalf("Decrypt = %q, %v", plain, err)
		}

		// Empty/blank AppSecret falls back to ephemeral CSPRNG secret.
		eph1 := oidcTxSecret(config.Config{AppSecret: ""})
		eph2 := oidcTxSecret(config.Config{AppSecret: "   "})
		if eph1 == "" || eph1 != eph2 || eph1 == got {
			t.Fatalf("unexpected ephemeral tx secrets: eph1=%q eph2=%q derived=%q", eph1, eph2, got)
		}
	})

	t.Run("sanitizeNextPath allows safe relative paths and rejects open redirects and control chars", func(t *testing.T) {
		for _, okPath := range []string{
			"/websites",
			"/dashboard?range=7d",
			"/websites/123?tab=events#top",
			"/@team",
		} {
			if got := sanitizeNextPath(okPath); got != okPath {
				t.Fatalf("sanitizeNextPath(%q) = %q, want %q", okPath, got, okPath)
			}
		}

		for _, badPath := range []string{
			"",
			"   ",
			"//evil.com",
			"///evil.com",
			`/\evil.com`,
			`\evil.com`,
			`/foo\bar`,
			"/websites\r\nLocation: https://evil.com",
			"/websites\n",
			"/websites\t",
			"/websites\x00",
			"/websites\x7f",
			"https://evil.com",
			"http://evil.com/path",
			"javascript:alert(1)",
			"//user:pass@evil.com",
			"/%2f/evil.com",
			"relative/path",
		} {
			if got := sanitizeNextPath(badPath); got != "/websites" {
				t.Fatalf("sanitizeNextPath(%q) = %q, want /websites", badPath, got)
			}
		}
	})
}
