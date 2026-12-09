package web_test

import (
	"context"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/server"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type crawlStubOIDCProvider struct {
	claims oidc.Claims
}

func (s crawlStubOIDCProvider) IsConfigured(context.Context) bool { return true }
func (s crawlStubOIDCProvider) AuthCodeURL(_ context.Context, state, _, _ string) (string, error) {
	return "https://passage.example/authorize?state=" + state, nil
}
func (s crawlStubOIDCProvider) ExchangeAndVerify(context.Context, string, string, string) (oidc.Claims, error) {
	return s.claims, nil
}
func (s crawlStubOIDCProvider) EndSessionURL(_ context.Context, postLogout string) string {
	return "https://passage.example/logout?post_logout_redirect_uri=" + postLogout
}

var (
	reAnchorHref = regexp.MustCompile(`(?is)<a\b[^>]*\bhref\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	reLinkHref   = regexp.MustCompile(`(?is)<link\b[^>]*\bhref\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	reScriptSrc  = regexp.MustCompile(`(?is)<script\b[^>]*\bsrc\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

type discoveredLink struct {
	href       string
	sourcePage string
	auth       bool
}

func extractInternalURLs(body string) []string {
	var urls []string
	seen := make(map[string]struct{})
	for _, re := range []*regexp.Regexp{reAnchorHref, reLinkHref, reScriptSrc} {
		for _, m := range re.FindAllStringSubmatch(body, -1) {
			raw := m[1]
			if raw == "" {
				raw = m[2]
			}
			raw = strings.TrimSpace(html.UnescapeString(raw))
			if raw == "" || strings.HasPrefix(raw, "#") {
				continue
			}
			if idx := strings.IndexByte(raw, '#'); idx >= 0 {
				raw = raw[:idx]
			}
			if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
				continue
			}
			if _, ok := seen[raw]; ok {
				continue
			}
			seen[raw] = struct{}{}
			urls = append(urls, raw)
		}
	}
	return urls
}

func TestInternalLinksAndSSRRenderBudget(t *testing.T) {
	ctx := context.Background()
	st := service.NewMemStore()
	cfg := config.Config{
		Addr:          ":8080",
		BaseURL:       "http://localhost:8080",
		AppSecret:     "0123456789abcdef0123456789abcdef",
		SessionHours:  24,
		DefaultLocale: "en-US",
		MCPEnabled:    true,
		OIDC: config.OIDCConfig{
			Issuer:        "https://passage.example",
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
	svc := service.New(st, cfg)
	prov := crawlStubOIDCProvider{
		claims: oidc.Claims{
			Issuer:      cfg.OIDC.Issuer,
			Subject:     "sub-crawl-admin",
			Username:    "crawladmin",
			Email:       "crawl@example.com",
			DisplayName: "Crawl Admin",
			Groups:      []string{"fathom-admins", "fathom-users"},
		},
	}

	login, err := svc.CompleteOIDCLogin(ctx, prov.claims, "127.0.0.1", "go-test")
	if err != nil {
		t.Fatalf("CompleteOIDCLogin: %v", err)
	}
	ownerP, err := svc.AuthenticateSession(ctx, login.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}

	// Seed team, website, events, funnel, goal, replay, heatmap, error issue,
	// segment, cohort, annotation, link, pixel, board, and share.
	team, err := svc.CreateTeam(ctx, ownerP, "Observatory Crawl Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	site, err := svc.CreateWebsite(ctx, ownerP, "Crawl Site", "crawl.example.com", &team.ID)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	if err := svc.SetWebsitePinned(ctx, ownerP, site.ID, true); err != nil {
		t.Fatalf("SetWebsitePinned: %v", err)
	}

	now := time.Now().UTC()
	sessionID := uuid.New()
	visitID := uuid.New()
	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID:   uuid.New(),
			WebsiteID: site.ID,
			SessionID: sessionID,
			VisitID:   visitID,
			EventType: 1,
			URLPath:   "/",
			Hostname:  "crawl.example.com",
			Browser:   "Chrome",
			OS:        "Linux",
			Device:    "desktop",
			Country:   "US",
			CreatedAt: now.Add(-20 * time.Minute),
		},
		{
			EventID:   uuid.New(),
			WebsiteID: site.ID,
			SessionID: sessionID,
			VisitID:   visitID,
			EventType: 2,
			EventName: "purchase",
			URLPath:   "/checkout",
			Hostname:  "crawl.example.com",
			Browser:   "Chrome",
			OS:        "Linux",
			Device:    "desktop",
			Country:   "US",
			CreatedAt: now.Add(-15 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}

	if _, err := svc.CreateFunnel(ctx, ownerP, site.ID, "Checkout Funnel", "Home to purchase", domain.FunnelParameters{
		Window: 60,
		Strict: false,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/"},
			{Type: "event", Value: "purchase"},
		},
	}); err != nil {
		t.Fatalf("CreateFunnel: %v", err)
	}
	if _, err := svc.CreateGoal(ctx, ownerP, site.ID, "Purchase Goal", "Completed purchase", domain.GoalParameters{
		Type:  "event",
		Value: "purchase",
	}); err != nil {
		t.Fatalf("CreateGoal: %v", err)
	}

	replayEvents := `[
		{"type":"snapshot","timestamp":1710000000000,"url":"/checkout","viewportW":1280,"viewportH":720,"dom":{"id":1,"nodeType":1,"tag":"html","attrs":{"lang":"en"},"children":[{"id":2,"nodeType":1,"tag":"body","attrs":{},"children":[{"id":3,"nodeType":1,"tag":"button","attrs":{"class":"cta"},"children":[{"id":4,"nodeType":3,"text":"Buy"}]}]}]}},
		{"type":"click","timestamp":1710000001500,"url":"/checkout","x":320,"y":180,"viewportW":1280,"viewportH":720,"selector":"button.cta"}
	]`
	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		ReplayID:   visitID,
		WebsiteID:  site.ID,
		VisitID:    visitID,
		SessionID:  sessionID,
		ChunkIndex: 0,
		EventCount: 2,
		Events:     []byte(replayEvents),
		StartedAt:  now.Add(-14 * time.Minute),
		EndedAt:    now.Add(-13 * time.Minute),
		CreatedAt:  now.Add(-13 * time.Minute),
		Browser:    "Chrome",
		OS:         "Linux",
		Device:     "desktop",
		Country:    "US",
	}); err != nil {
		t.Fatalf("RecordReplayChunk: %v", err)
	}
	if err := svc.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{
			WebsiteID: site.ID,
			SessionID: sessionID,
			VisitID:   visitID,
			EventType: domain.HeatmapEventClick,
			URLPath:   "/checkout",
			X:         320,
			Y:         180,
			ViewportW: 1280,
			ViewportH: 720,
			Selector:  "button.cta",
			Device:    "desktop",
			CreatedAt: now.Add(-12 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("RecordHeatmapEvents: %v", err)
	}
	if _, _, err := svc.IngestError(ctx, service.RawErrorInput{
		WebsiteID:   site.ID,
		SessionID:   &sessionID,
		VisitID:     &visitID,
		URLPath:     "/checkout",
		Browser:     "Chrome",
		OS:          "Linux",
		Device:      "desktop",
		Country:     "US",
		ErrorType:   "TypeError",
		Message:     "Cannot read properties of undefined",
		Stack:       "TypeError: Cannot read properties of undefined\n    at submit (https://crawl.example.com/app.js:12:4)",
		Release:     "v1.0.0",
		Environment: "production",
		Severity:    "error",
		Now:         now.Add(-10 * time.Minute),
	}); err != nil {
		t.Fatalf("IngestError: %v", err)
	}
	if _, err := svc.CreateSegment(ctx, ownerP, site.ID, "US Desktop", domain.SegmentParameters{
		Match:   "all",
		Filters: []domain.FilterRule{{Name: "country", Operator: "eq", Value: "US"}},
	}); err != nil {
		t.Fatalf("CreateSegment: %v", err)
	}
	if _, err := svc.CreateCohort(ctx, ownerP, site.ID, "Checkout Visitors", domain.CohortDefinition{
		Match:     "all",
		DateRange: "30d",
		Action:    domain.CohortAction{Type: "path", Value: "/checkout"},
	}); err != nil {
		t.Fatalf("CreateCohort: %v", err)
	}
	if _, err := svc.CreateAnnotation(ctx, ownerP, site.ID, now.Add(-time.Hour), true, "Release v1.0", "Initial crawl launch"); err != nil {
		t.Fatalf("CreateAnnotation: %v", err)
	}

	link, err := svc.CreateLink(ctx, ownerP, "Crawl Link", "https://crawl.example.com/go", "crawl-go", &team.ID)
	if err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	if err := svc.RecordLinkEvent(ctx, domain.EntityHitEnvelope{
		EventID:        uuid.New(),
		EntityID:       link.ID,
		SessionID:      uuid.New(),
		VisitID:        uuid.New(),
		CreatedAt:      now.Add(-30 * time.Minute),
		ReferrerDomain: "lobste.rs",
		Country:        "US",
		Browser:        "Chrome",
	}); err != nil {
		t.Fatalf("RecordLinkEvent: %v", err)
	}

	pixel, err := svc.CreatePixel(ctx, ownerP, "Crawl Pixel", "crawl-px", &team.ID)
	if err != nil {
		t.Fatalf("CreatePixel: %v", err)
	}
	if err := svc.RecordPixelEvent(ctx, domain.EntityHitEnvelope{
		EventID:        uuid.New(),
		EntityID:       pixel.ID,
		SessionID:      uuid.New(),
		VisitID:        uuid.New(),
		CreatedAt:      now.Add(-30 * time.Minute),
		ReferrerDomain: "mail.example.com",
		Country:        "US",
		Browser:        "Chrome",
	}); err != nil {
		t.Fatalf("RecordPixelEvent: %v", err)
	}

	board, err := svc.CreateBoard(ctx, ownerP, domain.BoardTypeMixed, "Crawl Board", "Observatory board", domain.BoardParameters{
		Rows: []domain.BoardRow{{
			ID: "r1",
			Columns: []domain.BoardColumn{{
				ID:   "c1",
				Size: 6,
				Component: &domain.BoardComponent{
					Type:       "stats",
					EntityType: "website",
					EntityID:   &site.ID,
					WebsiteID:  &site.ID,
					Title:      "Site Stats",
				},
			}},
		}},
	}, &team.ID)
	if err != nil {
		t.Fatalf("CreateBoard: %v", err)
	}

	allowT := true
	const shareSlug = "crawl-pub-share"
	if _, err := svc.CreateShare(ctx, ownerP, domain.ShareEntityWebsite, site.ID, "Crawl Public Share", shareSlug, domain.ShareParameters{
		AllowFilter: &allowT,
		Sections:    map[string]bool{"overview": true, "events": true, "realtime": true},
	}); err != nil {
		t.Fatalf("CreateShare: %v", err)
	}
	if _, err := svc.CreateShare(ctx, ownerP, domain.ShareEntityBoard, board.ID, "Crawl Board Share", "crawl-board-pub", domain.ShareParameters{AllowFilter: &allowT}); err != nil {
		t.Fatalf("CreateShare(board): %v", err)
	}

	app := server.NewApp("v0.2.0-crawl", svc, prov, cfg)
	srv := httptest.NewServer(app)
	defer srv.Close()

	srvURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", srv.URL, err)
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// Stop before following external IdP or link-shortener redirects.
			if req.URL.Host != srvURL.Host {
				return http.ErrUseLastResponse
			}
			if len(via) >= 5 {
				return http.ErrUseLastResponse
			}
			// Preserve auth cookie across internal same-host redirects.
			if len(via) > 0 {
				if cookie := via[0].Header.Get("Cookie"); cookie != "" {
					req.Header.Set("Cookie", cookie)
				}
			}
			return nil
		},
	}

	doGET := func(path string, auth bool) (*http.Response, []byte, time.Duration, error) {
		req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		if err != nil {
			return nil, nil, 0, err
		}
		if auth {
			req.AddCookie(&http.Cookie{Name: "fathom_session", Value: login.RawSessionToken})
		}
		start := time.Now()
		resp, err := client.Do(req)
		elapsed := time.Since(start)
		if err != nil {
			return nil, nil, elapsed, err
		}
		defer resp.Body.Close()
		body, readErr := io.ReadAll(resp.Body)
		return resp, body, elapsed, readErr
	}

	baseSite := "/websites/" + site.ID.String()
	routes := []struct {
		path   string
		auth   bool
		isHTML bool
	}{
		{path: "/login", auth: false, isHTML: true},
		{path: "/dashboard", auth: true, isHTML: true},
		{path: "/websites", auth: true, isHTML: true},
		{path: baseSite, auth: true, isHTML: true},
		{path: baseSite + "/realtime", auth: true, isHTML: true},
		{path: baseSite + "/events", auth: true, isHTML: true},
		{path: baseSite + "/sessions", auth: true, isHTML: true},
		{path: baseSite + "/reports", auth: true, isHTML: true},
		{path: baseSite + "/replays", auth: true, isHTML: true},
		{path: baseSite + "/heatmaps", auth: true, isHTML: true},
		{path: baseSite + "/errors", auth: true, isHTML: true},
		{path: baseSite + "/segments", auth: true, isHTML: true},
		{path: baseSite + "/annotations", auth: true, isHTML: true},
		{path: baseSite + "/shares", auth: true, isHTML: true},
		{path: baseSite + "/settings", auth: true, isHTML: true},
		{path: "/links", auth: true, isHTML: true},
		{path: "/pixels", auth: true, isHTML: true},
		{path: "/boards", auth: true, isHTML: true},
		{path: "/teams", auth: true, isHTML: true},
		{path: "/settings/profile", auth: true, isHTML: true},
		{path: "/settings/api-keys", auth: true, isHTML: true},
		{path: "/share/" + shareSlug, auth: false, isHTML: true},
		{path: "/robots.txt", auth: false, isHTML: false},
		{path: "/favicon.svg", auth: false, isHTML: false},
		{path: "/static/tokens.css", auth: false, isHTML: false},
		{path: "/static/app.css", auth: false, isHTML: false},
		{path: "/static/app.js", auth: false, isHTML: false},
	}

	latencies := make([]time.Duration, 0, len(routes))
	maxHTMLBytes := 0
	discovered := make(map[string]discoveredLink)

	for _, rt := range routes {
		resp, bodyBytes, elapsed, err := doGET(rt.path, rt.auth)
		if err != nil {
			t.Fatalf("GET %s failed: %v", rt.path, err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 (body=%q)", rt.path, resp.StatusCode, string(bodyBytes))
		}
		if got := resp.Header.Get("X-Robots-Tag"); got != "noindex, nofollow" {
			t.Fatalf("GET %s X-Robots-Tag = %q, want %q", rt.path, got, "noindex, nofollow")
		}

		latencies = append(latencies, elapsed)
		bodyStr := string(bodyBytes)

		if rt.isHTML {
			if len(bodyBytes) > maxHTMLBytes {
				maxHTMLBytes = len(bodyBytes)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
				t.Fatalf("GET %s Content-Type = %q, want text/html", rt.path, ct)
			}
			if !strings.Contains(bodyStr, `<meta name="robots" content="noindex, nofollow">`) {
				t.Fatalf("GET %s missing <meta name=\"robots\" content=\"noindex, nofollow\">", rt.path)
			}
			if strings.Contains(bodyStr, "ZgotmplZ") {
				t.Fatalf("GET %s rendered ZgotmplZ", rt.path)
			}

			for _, href := range extractInternalURLs(bodyStr) {
				if _, exists := discovered[href]; !exists {
					discovered[href] = discoveredLink{
						href:       href,
						sourcePage: rt.path,
						auth:       rt.auth,
					}
				}
			}
		}
	}

	// Verify every discovered internal href/src resolves cleanly (no 404 or >=500).
	checkedHrefs := make([]string, 0, len(discovered))
	for href := range discovered {
		checkedHrefs = append(checkedHrefs, href)
	}
	sort.Strings(checkedHrefs)

	for _, href := range checkedHrefs {
		dl := discovered[href]
		resp, bodyBytes, _, err := doGET(dl.href, dl.auth)
		if err != nil {
			t.Fatalf("crawl GET %s (linked from %s) failed: %v", dl.href, dl.sourcePage, err)
		}
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode >= http.StatusInternalServerError {
			t.Fatalf("broken internal link %q from %s: HTTP %d (body=%q)", dl.href, dl.sourcePage, resp.StatusCode, string(bodyBytes))
		}
		if got := resp.Header.Get("X-Robots-Tag"); got != "noindex, nofollow" {
			t.Fatalf("crawl GET %s (from %s) X-Robots-Tag = %q, want %q", dl.href, dl.sourcePage, got, "noindex, nofollow")
		}
		if resp.StatusCode == http.StatusOK && strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
			bodyStr := string(bodyBytes)
			if !strings.Contains(bodyStr, `<meta name="robots" content="noindex, nofollow">`) {
				t.Fatalf("crawl GET %s (from %s) missing <meta name=\"robots\" content=\"noindex, nofollow\">", dl.href, dl.sourcePage)
			}
			if strings.Contains(bodyStr, "ZgotmplZ") {
				t.Fatalf("crawl GET %s (from %s) rendered ZgotmplZ", dl.href, dl.sourcePage)
			}
		}
	}

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	median := latencies[len(latencies)/2]
	maxLat := latencies[len(latencies)-1]

	t.Logf(
		"SSR_BUDGET routes_rendered=%d unique_internal_links_checked=%d median_ms=%.3f max_ms=%.3f max_html_bytes=%d",
		len(routes),
		len(checkedHrefs),
		float64(median.Microseconds())/1000.0,
		float64(maxLat.Microseconds())/1000.0,
		maxHTMLBytes,
	)
}
