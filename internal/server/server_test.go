package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/detect"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/ingest"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/service"
	"github.com/google/uuid"
)

type stubOIDCProvider struct {
	claims oidc.Claims
}

func (s stubOIDCProvider) IsConfigured(context.Context) bool { return true }
func (s stubOIDCProvider) AuthCodeURL(_ context.Context, state, _, _ string) (string, error) {
	return "https://passage.example/authorize?state=" + state, nil
}
func (s stubOIDCProvider) ExchangeAndVerify(context.Context, string, string, string) (oidc.Claims, error) {
	return s.claims, nil
}
func (s stubOIDCProvider) EndSessionURL(_ context.Context, postLogout string) string {
	return "https://passage.example/logout?post_logout_redirect_uri=" + postLogout
}

func TestHealthz(t *testing.T) {
	h := New("v0.1.0-test")
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("unexpected content-type: %q", ct)
	}
	if nosniff := rec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options nosniff, got %q", nosniff)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); csp != defaultContentSecurityPolicy {
		t.Fatalf("unexpected Content-Security-Policy: %q", csp)
	}

	var body healthResponse
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode healthz response: %v", err)
	}
	if body.Status != "ok" || body.Service != "fathom" || body.Version != "v0.1.0-test" {
		t.Fatalf("unexpected healthz payload: %+v", body)
	}
}

func TestNotFoundReturns404(t *testing.T) {
	h := New("")
	req := httptest.NewRequest(http.MethodGet, "/does-not-exist", nil)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected status 404, got %d", rec.Code)
	}
}

func TestFullAppOIDCFlowAndBranded404(t *testing.T) {
	st := service.NewMemStore()
	cfg := config.Config{
		BaseURL:       "http://localhost:8080",
		AppSecret:     "test-app-secret-0123456789abcdef",
		SessionHours:  24,
		DefaultLocale: "en-US",
		OIDC: config.OIDCConfig{
			Issuer:        "https://passage.example",
			ClientID:      "fathom",
			AdminGroup:    "fathom-admins",
			UserGroup:     "fathom-users",
			ViewerGroup:   "fathom-viewers",
			TeamPrefix:    "fathom-team-",
			AutoProvision: true,
		},
	}
	svc := service.New(st, cfg)
	prov := stubOIDCProvider{
		claims: oidc.Claims{
			Issuer:      "https://passage.example",
			Subject:     "sub-1",
			Username:    "alice",
			Email:       "alice@example.com",
			DisplayName: "Alice",
			Groups:      []string{"fathom-admins", "fathom-team-ops"},
		},
	}
	app := NewApp("v0.2.0", svc, prov, cfg)

	// 1. Start OIDC login
	loginReq := httptest.NewRequest(http.MethodGet, "/auth/oidc/login", nil)
	loginRec := httptest.NewRecorder()
	app.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusFound {
		t.Fatalf("expected 302 from /auth/oidc/login, got %d", loginRec.Code)
	}
	loc := loginRec.Header().Get("Location")
	state := strings.TrimPrefix(loc, "https://passage.example/authorize?state=")

	// 2. Callback completes login and sets HttpOnly session cookie
	cbReq := httptest.NewRequest(http.MethodGet, "/auth/oidc/callback?code=ok&state="+state, nil)
	for _, c := range loginRec.Result().Cookies() {
		cbReq.AddCookie(c)
	}
	cbRec := httptest.NewRecorder()
	app.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusFound || cbRec.Header().Get("Location") != "/websites" {
		t.Fatalf("expected 302 -> /websites, got %d %q", cbRec.Code, cbRec.Header().Get("Location"))
	}

	// 3. Authenticated /websites page renders Astral Observatory UI with Admin SSO link
	siteReq := httptest.NewRequest(http.MethodGet, "/websites", nil)
	for _, c := range cbRec.Result().Cookies() {
		siteReq.AddCookie(c)
	}
	siteRec := httptest.NewRecorder()
	app.ServeHTTP(siteRec, siteReq)
	if siteRec.Code != http.StatusOK || !strings.Contains(siteRec.Body.String(), "/admin/sso") {
		t.Fatalf("expected 200 /websites with admin SSO nav link, got %d", siteRec.Code)
	}

	// 4. Unknown UI route returns branded HTML 404; unknown /api/ route returns JSON 404
	ui404 := httptest.NewRecorder()
	app.ServeHTTP(ui404, httptest.NewRequest(http.MethodGet, "/unknown-page", nil))
	if ui404.Code != http.StatusNotFound || !strings.Contains(ui404.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("expected HTML 404, got %d %q", ui404.Code, ui404.Header().Get("Content-Type"))
	}
	api404 := httptest.NewRecorder()
	app.ServeHTTP(api404, httptest.NewRequest(http.MethodGet, "/api/unknown-endpoint", nil))
	if api404.Code != http.StatusNotFound || !strings.Contains(api404.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected JSON 404, got %d %q", api404.Code, api404.Header().Get("Content-Type"))
	}
}

func TestFullAppIngestionTrackerAndScopedCORS(t *testing.T) {
	st := service.NewMemStore()
	cfg := config.Config{
		BaseURL:            "http://localhost:8080",
		AppSecret:          "test-app-secret-0123456789abcdef",
		SessionHours:       24,
		DefaultLocale:      "en-US",
		CollectAPIEndpoint: "/api/send",
		SaltRotation:       "monthly",
	}
	det, err := detect.New(cfg)
	if err != nil {
		t.Fatalf("detect.New failed: %v", err)
	}
	defer func() { _ = det.Close() }()

	svc := service.New(st, cfg)
	ing := ingest.NewIngestor(st, st, det, cfg)
	app := NewAppWithIngest("v0.2.0", svc, nil, ing, cfg)

	// Seed user + website directly in MemStore
	uid := uuid.New()
	_ = st.CreateUser(context.Background(), domain.User{
		ID: uid, OIDCIssuer: "https://passage.example", OIDCSubject: "u1",
		Username: "alice", Role: domain.RoleUser, Locale: "en-US", Theme: "dark", IsActive: true,
	})
	wid := uuid.New()
	_ = st.CreateWebsite(context.Background(), domain.Website{
		ID: wid, Name: "Test Site", Domain: "test.example", UserID: &uid, CreatedBy: uid,
	})

	// 1. Tracker /script.js has wildcard CORS
	jsRec := httptest.NewRecorder()
	app.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, "/script.js", nil))
	if jsRec.Code != http.StatusOK || jsRec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("expected 200 and wildcard CORS on /script.js, got %d cors=%q", jsRec.Code, jsRec.Header().Get("Access-Control-Allow-Origin"))
	}

	// 2. Authenticated REST /api/websites does NOT have wildcard CORS
	apiRec := httptest.NewRecorder()
	app.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/api/websites", nil))
	if apiRec.Header().Get("Access-Control-Allow-Origin") == "*" {
		t.Fatal("/api/websites must never expose wildcard Access-Control-Allow-Origin")
	}

	// 3. /api/send bot short-circuit + real event + /api/batch
	botReq := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(`{"type":"event","payload":{"website":"`+wid.String()+`","url":"/"}}`))
	botReq.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Googlebot/2.1)")
	botRec := httptest.NewRecorder()
	app.ServeHTTP(botRec, botReq)
	if botRec.Code != http.StatusOK || !strings.Contains(botRec.Body.String(), `"beep":"boop"`) {
		t.Fatalf("expected bot beep:boop response, got %d %s", botRec.Code, botRec.Body.String())
	}

	hitReq := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(`{"type":"event","payload":{"website":"`+wid.String()+`","url":"/pricing?utm_source=hn"}}`))
	hitReq.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36")
	hitReq.RemoteAddr = "198.51.100.10:4444"
	hitRec := httptest.NewRecorder()
	app.ServeHTTP(hitRec, hitReq)
	if hitRec.Code != http.StatusOK || hitRec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("expected 200 + wildcard CORS on /api/send, got %d %s", hitRec.Code, hitRec.Body.String())
	}
	if len(st.IngestedEvents(wid)) != 1 {
		t.Fatalf("expected 1 ingested event (bot ignored), got %d", len(st.IngestedEvents(wid)))
	}

	batchReq := httptest.NewRequest(http.MethodPost, "/api/batch", strings.NewReader(`[{"type":"event","payload":{"website":"`+wid.String()+`","url":"/docs"}}]`))
	batchReq.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36")
	batchRec := httptest.NewRecorder()
	app.ServeHTTP(batchRec, batchReq)
	if batchRec.Code != http.StatusOK || len(st.IngestedEvents(wid)) != 2 {
		t.Fatalf("expected 2 total ingested events after batch, got %d (%d %s)", len(st.IngestedEvents(wid)), batchRec.Code, batchRec.Body.String())
	}

	// 4. Phase 7 wiring: /api/send type:"error" and /mcp disabled 404
	errReq := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(`{"type":"error","payload":{"website":"`+wid.String()+`","errorType":"Error","message":"boom"}}`))
	errReq.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Chrome/131.0.0.0 Safari/537.36")
	errReq.RemoteAddr = "198.51.100.10:4444"
	errRec := httptest.NewRecorder()
	app.ServeHTTP(errRec, errReq)
	if errRec.Code != http.StatusOK || !strings.Contains(errRec.Body.String(), `"issueId"`) {
		t.Fatalf("expected 200 with issueId on wired /api/send error, got %d %s", errRec.Code, errRec.Body.String())
	}

	mcpRec := httptest.NewRecorder()
	app.ServeHTTP(mcpRec, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)))
	if mcpRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on /mcp when MCPEnabled=false, got %d", mcpRec.Code)
	}

	// 5. Web polish & 404 boundaries: /robots.txt, /favicon.svg, /recorder.js, /q/*, /p/*, and browser 404.
	robRec := httptest.NewRecorder()
	app.ServeHTTP(robRec, httptest.NewRequest(http.MethodGet, "/robots.txt", nil))
	if robRec.Code != http.StatusOK || robRec.Body.String() != "User-agent: *\nDisallow: /\n" {
		t.Fatalf("expected 200 Disallow /robots.txt, got %d %q", robRec.Code, robRec.Body.String())
	}

	favRec := httptest.NewRecorder()
	app.ServeHTTP(favRec, httptest.NewRequest(http.MethodGet, "/favicon.svg", nil))
	if favRec.Code != http.StatusOK || favRec.Header().Get("Content-Type") != "image/svg+xml" || favRec.Header().Get("Cache-Control") != "public, max-age=86400" {
		t.Fatalf("expected 200 image/svg+xml on /favicon.svg, got %d ct=%q cc=%q", favRec.Code, favRec.Header().Get("Content-Type"), favRec.Header().Get("Cache-Control"))
	}

	recJS := httptest.NewRecorder()
	app.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, "/recorder.js", nil))
	if recJS.Code != http.StatusOK || recJS.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("expected 200 and wildcard CORS on /recorder.js, got %d", recJS.Code)
	}

	for _, json404Path := range []string{"/api/missing", "/q/missing-slug", "/q/a/b", "/p/missing-slug", "/p/a/b", "/mcp/extra"} {
		r404 := httptest.NewRecorder()
		app.ServeHTTP(r404, httptest.NewRequest(http.MethodGet, json404Path, nil))
		if r404.Code != http.StatusNotFound || !strings.Contains(r404.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("expected JSON 404 on %s, got %d ct=%q", json404Path, r404.Code, r404.Header().Get("Content-Type"))
		}
	}

	browser404 := httptest.NewRecorder()
	app.ServeHTTP(browser404, httptest.NewRequest(http.MethodGet, "/missing-observatory-page", nil))
	if browser404.Code != http.StatusNotFound || !strings.Contains(browser404.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("expected branded HTML 404 on /missing-observatory-page, got %d ct=%q", browser404.Code, browser404.Header().Get("Content-Type"))
	}
	if csp := browser404.Header().Get("Content-Security-Policy"); csp != defaultContentSecurityPolicy {
		t.Fatalf("expected Content-Security-Policy on UI response, got %q", csp)
	}

	// Custom Content-Security-Policy set before securityHeaders is preserved.
	customHandler := securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	preSetReq := httptest.NewRequest(http.MethodGet, "/custom", nil)
	preSetRec := httptest.NewRecorder()
	preSetRec.Header().Set("Content-Security-Policy", "default-src 'none'")
	customHandler.ServeHTTP(preSetRec, preSetReq)
	if got := preSetRec.Header().Get("Content-Security-Policy"); got != "default-src 'none'" {
		t.Fatalf("expected pre-set CSP preserved, got %q", got)
	}

	_ = ing.Close(context.Background())
}

func TestSecurityHeadersRobotsTag(t *testing.T) {
	st := service.NewMemStore()
	cfg := config.Config{
		BaseURL:       "http://localhost:8080",
		AppSecret:     "test-app-secret-0123456789abcdef",
		SessionHours:  24,
		DefaultLocale: "en-US",
		OIDC: config.OIDCConfig{
			Issuer:        "https://passage.example",
			ClientID:      "fathom",
			AdminGroup:    "fathom-admins",
			UserGroup:     "fathom-users",
			ViewerGroup:   "fathom-viewers",
			TeamPrefix:    "fathom-team-",
			AutoProvision: true,
		},
	}
	svc := service.New(st, cfg)
	prov := stubOIDCProvider{
		claims: oidc.Claims{
			Issuer:      "https://passage.example",
			Subject:     "sub-robots",
			Username:    "alice",
			Email:       "alice@example.com",
			DisplayName: "Alice",
			Groups:      []string{"fathom-users"},
		},
	}
	app := NewApp("v0.2.0", svc, prov, cfg)

	login, err := svc.CompleteOIDCLogin(context.Background(), prov.claims, "127.0.0.1", "go-test")
	if err != nil {
		t.Fatalf("CompleteOIDCLogin: %v", err)
	}
	p, err := svc.AuthenticateSession(context.Background(), login.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}
	site, err := svc.CreateWebsite(context.Background(), p, "Robots Test Site", "robots.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	if _, err := svc.CreateShare(context.Background(), p, domain.ShareEntityWebsite, site.ID, "Robots Public Share", "robots-pub-share", domain.ShareParameters{}); err != nil {
		t.Fatalf("CreateShare: %v", err)
	}

	checks := []struct {
		path       string
		cookie     string
		wantStatus int
	}{
		{path: "/login", wantStatus: http.StatusOK},
		{path: "/healthz", wantStatus: http.StatusOK},
		{path: "/api/heartbeat", wantStatus: http.StatusOK},
		{path: "/api/health", wantStatus: http.StatusNotFound},
		{path: "/websites", cookie: login.RawSessionToken, wantStatus: http.StatusOK},
		{path: "/share/robots-pub-share", wantStatus: http.StatusOK},
	}

	for _, tc := range checks {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		if tc.cookie != "" {
			req.AddCookie(&http.Cookie{Name: "fathom_session", Value: tc.cookie})
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		if rec.Code != tc.wantStatus {
			t.Fatalf("GET %s status = %d, want %d", tc.path, rec.Code, tc.wantStatus)
		}
		if got := rec.Header().Get("X-Robots-Tag"); got != "noindex, nofollow" {
			t.Fatalf("GET %s X-Robots-Tag = %q, want %q", tc.path, got, "noindex, nofollow")
		}
	}
}

type pingOverrideStore struct {
	*service.MemStore
	pingFn func(context.Context) error
}

func (s *pingOverrideStore) Ping(ctx context.Context) error {
	if s.pingFn != nil {
		return s.pingFn(ctx)
	}
	return s.MemStore.Ping(ctx)
}

func TestSecurityHeadersPolicyAndCORP(t *testing.T) {
	if !strings.Contains(defaultContentSecurityPolicy, "object-src 'none'") {
		t.Fatalf("defaultContentSecurityPolicy missing object-src 'none': %q", defaultContentSecurityPolicy)
	}

	st := service.NewMemStore()
	cfg := config.Config{
		BaseURL:            "http://localhost:8080",
		AppSecret:          "test-app-secret-0123456789abcdef",
		SessionHours:       24,
		DefaultLocale:      "en-US",
		CollectAPIEndpoint: "/api/send",
		SaltRotation:       "monthly",
	}
	det, err := detect.New(cfg)
	if err != nil {
		t.Fatalf("detect.New failed: %v", err)
	}
	defer func() { _ = det.Close() }()

	svc := service.New(st, cfg)
	ing := ingest.NewIngestor(st, st, det, cfg)
	defer func() { _ = ing.Close(context.Background()) }()

	app := NewAppWithIngest("v0.2.0", svc, nil, ing, cfg)

	const wantPerm = "accelerometer=(), camera=(), geolocation=(), gyroscope=(), magnetometer=(), microphone=(), payment=(), usb=()"

	sameOriginCases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/healthz"},
		{http.MethodGet, "/login"},
		{http.MethodGet, "/api/websites"},
		{http.MethodGet, "/static/app.css"},
		{http.MethodGet, "/api/websites/recorder"},
		{http.MethodGet, "/api/websites//recorder"},
		{http.MethodGet, "/api/websites/a/b/recorder"},
	}
	for _, tc := range sameOriginCases {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if got := rec.Header().Get("Content-Security-Policy"); got != defaultContentSecurityPolicy {
			t.Fatalf("%s %s CSP = %q, want %q", tc.method, tc.path, got, defaultContentSecurityPolicy)
		}
		if got := rec.Header().Get("Permissions-Policy"); got != wantPerm {
			t.Fatalf("%s %s Permissions-Policy = %q, want %q", tc.method, tc.path, got, wantPerm)
		}
		if got := rec.Header().Get("Cross-Origin-Opener-Policy"); got != "same-origin" {
			t.Fatalf("%s %s COOP = %q, want %q", tc.method, tc.path, got, "same-origin")
		}
		if got := rec.Header().Get("Cross-Origin-Resource-Policy"); got != "same-origin" {
			t.Fatalf("%s %s CORP = %q, want %q", tc.method, tc.path, got, "same-origin")
		}
	}

	crossOriginCases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/script.js"},
		{http.MethodGet, "/recorder.js"},
		{http.MethodPost, "/api/send"},
		{http.MethodPost, "/api/batch"},
		{http.MethodPost, "/api/record"},
		{http.MethodGet, "/api/websites/" + uuid.NewString() + "/recorder"},
		{http.MethodGet, "/q/test"},
		{http.MethodGet, "/p/test"},
	}
	for _, tc := range crossOriginCases {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if got := rec.Header().Get("Permissions-Policy"); got != wantPerm {
			t.Fatalf("%s %s Permissions-Policy = %q, want %q", tc.method, tc.path, got, wantPerm)
		}
		if got := rec.Header().Get("Cross-Origin-Opener-Policy"); got != "same-origin" {
			t.Fatalf("%s %s COOP = %q, want %q", tc.method, tc.path, got, "same-origin")
		}
		if got := rec.Header().Get("Cross-Origin-Resource-Policy"); got != "cross-origin" {
			t.Fatalf("%s %s CORP = %q, want %q", tc.method, tc.path, got, "cross-origin")
		}
	}
}

func TestHealthzPingTimeout(t *testing.T) {
	cfg := config.Config{
		BaseURL:       "http://localhost:8080",
		AppSecret:     "test-app-secret-0123456789abcdef",
		SessionHours:  24,
		DefaultLocale: "en-US",
	}

	t.Run("passes ~2s deadline to Ping", func(t *testing.T) {
		var hasDeadline bool
		var remaining time.Duration
		st := &pingOverrideStore{
			MemStore: service.NewMemStore(),
			pingFn: func(ctx context.Context) error {
				var deadline time.Time
				deadline, hasDeadline = ctx.Deadline()
				if hasDeadline {
					remaining = time.Until(deadline)
				}
				return nil
			},
		}
		app := NewApp("v0.2.0", service.New(st, cfg), nil, cfg)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if !hasDeadline {
			t.Fatal("expected Ping context to have a deadline")
		}
		if remaining <= time.Second || remaining > 2*time.Second {
			t.Fatalf("expected Ping deadline ~2s, got remaining=%v", remaining)
		}
	})

	t.Run("returns 503 when Ping honors context cancellation", func(t *testing.T) {
		st := &pingOverrideStore{
			MemStore: service.NewMemStore(),
			pingFn: func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			},
		}
		app := NewApp("v0.2.0", service.New(st, cfg), nil, cfg)
		reqCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil).WithContext(reqCtx)
		rec := httptest.NewRecorder()

		app.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 on Ping context timeout, got %d", rec.Code)
		}
		var body healthResponse
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode healthz error response: %v", err)
		}
		if body.Status != "unavailable" {
			t.Fatalf("expected status unavailable, got %+v", body)
		}
	})
}

func TestFullAppIdentifyAPIKeyAuth(t *testing.T) {
	ctx := context.Background()
	st := service.NewMemStore()
	cfg := config.Config{
		BaseURL:            "http://localhost:8080",
		AppSecret:          "test-app-secret-0123456789abcdef",
		SessionHours:       24,
		DefaultLocale:      "en-US",
		CollectAPIEndpoint: "/api/send",
		SaltRotation:       "monthly",
	}
	det, err := detect.New(cfg)
	if err != nil {
		t.Fatalf("detect.New failed: %v", err)
	}
	defer func() { _ = det.Close() }()

	svc := service.New(st, cfg)
	ing := ingest.NewIngestor(st, st, det, cfg)
	defer func() { _ = ing.Close(ctx) }()
	app := NewAppWithIngest("v0.2.0", svc, nil, ing, cfg)

	createUserAndKey := func(username string, role domain.GlobalRole) (domain.Principal, string) {
		u := domain.User{
			ID:          uuid.New(),
			OIDCIssuer:  "https://passage.example",
			OIDCSubject: "sub-" + username,
			Username:    username,
			Email:       username + "@example.com",
			Role:        role,
			Locale:      "en-US",
			Theme:       "dark",
			IsActive:    true,
		}
		if err := st.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser(%s): %v", username, err)
		}
		p := domain.Principal{User: u, AuthMethod: domain.AuthSession}
		key, err := svc.CreateAPIKey(ctx, p, username+"-key", nil)
		if err != nil {
			t.Fatalf("CreateAPIKey(%s): %v", username, err)
		}
		return p, key.RawKey
	}

	ownerP, ownerKey := createUserAndKey("owner", domain.RoleUser)
	otherP, otherKey := createUserAndKey("other", domain.RoleUser)
	viewerP, viewerKey := createUserAndKey("viewer", domain.RoleViewOnly)
	teamViewerP, teamViewerKey := createUserAndKey("team-viewer", domain.RoleUser)
	teamMemberP, teamMemberKey := createUserAndKey("team-member", domain.RoleUser)

	personalSite, err := svc.CreateWebsite(ctx, ownerP, "Owner Site", "owner.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite(personal): %v", err)
	}
	if _, err := svc.CreateWebsite(ctx, otherP, "Other Site", "other.example.com", nil); err != nil {
		t.Fatalf("CreateWebsite(other): %v", err)
	}

	team, err := svc.CreateTeam(ctx, ownerP, "Analytics Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := svc.AddTeamMember(ctx, ownerP, team.ID, viewerP.User.ID, domain.TeamRoleViewOnly); err != nil {
		t.Fatalf("AddTeamMember(viewer): %v", err)
	}
	if _, err := svc.AddTeamMember(ctx, ownerP, team.ID, teamViewerP.User.ID, domain.TeamRoleViewOnly); err != nil {
		t.Fatalf("AddTeamMember(teamViewer): %v", err)
	}
	if _, err := svc.AddTeamMember(ctx, ownerP, team.ID, teamMemberP.User.ID, domain.TeamRoleMember); err != nil {
		t.Fatalf("AddTeamMember(teamMember): %v", err)
	}
	teamSite, err := svc.CreateWebsite(ctx, ownerP, "Team Site", "team.example.com", &team.ID)
	if err != nil {
		t.Fatalf("CreateWebsite(team): %v", err)
	}

	sendIdentify := func(websiteID uuid.UUID, distinctID, bearer string) *httptest.ResponseRecorder {
		payload := `{"type":"identify","payload":{"website":"` + websiteID.String() + `","id":"` + distinctID + `","data":{"plan":"pro"}}}`
		req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(payload))
		req.RemoteAddr = "198.51.100.25:4444"
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Chrome/131.0.0.0 Safari/537.36")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}

	// 1. Unauthenticated identify gets 401.
	if rec := sendIdentify(personalSite.ID, "victim@example.com", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated identify, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Wrong-website API key gets 401.
	if rec := sendIdentify(personalSite.ID, "victim@example.com", otherKey); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong-website API key, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. Global view-only API key gets 401 on team site.
	if rec := sendIdentify(teamSite.ID, "victim@example.com", viewerKey); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for global view-only API key, got %d %s", rec.Code, rec.Body.String())
	}

	// 4. Team view-only API key gets 401 on team site.
	if rec := sendIdentify(teamSite.ID, "victim@example.com", teamViewerKey); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for team view-only API key, got %d %s", rec.Code, rec.Body.String())
	}
	if got := len(st.IngestedIdentifies(personalSite.ID)) + len(st.IngestedIdentifies(teamSite.ID)); got != 0 {
		t.Fatalf("expected 0 ingested identifies after unauthorized attempts, got %d", got)
	}

	// 5. Real owner API key gets 200 on personal site.
	okPersonal := sendIdentify(personalSite.ID, "alice@example.com", ownerKey)
	if okPersonal.Code != http.StatusOK {
		t.Fatalf("expected 200 for owner API key identify, got %d %s", okPersonal.Code, okPersonal.Body.String())
	}
	if got := len(st.IngestedIdentifies(personalSite.ID)); got != 1 {
		t.Fatalf("expected 1 ingested identify on personal site, got %d", got)
	}

	// 6. Team member API key gets 200 on team site.
	okTeam := sendIdentify(teamSite.ID, "bob@example.com", teamMemberKey)
	if okTeam.Code != http.StatusOK {
		t.Fatalf("expected 200 for team member API key identify, got %d %s", okTeam.Code, okTeam.Body.String())
	}
	if got := len(st.IngestedIdentifies(teamSite.ID)); got != 1 {
		t.Fatalf("expected 1 ingested identify on team site, got %d", got)
	}
}
