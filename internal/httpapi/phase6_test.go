package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type phase6HTTPFixture struct {
	mux         *http.ServeMux
	st          *service.MemStore
	aliceCookie *http.Cookie
	aliceCSRF   string
	aliceAPIKey string
	bobCookie   *http.Cookie
	bobCSRF     string
	teamID      uuid.UUID
	websiteID   uuid.UUID
	otherSiteID uuid.UUID
}

func seedPhase6HTTPFixture(t *testing.T) phase6HTTPFixture {
	t.Helper()
	return seedPhase6HTTPFixtureWithConfig(t, testConfig())
}

func seedPhase6HTTPFixtureWithConfig(t *testing.T, cfg config.Config) phase6HTTPFixture {
	t.Helper()
	prov := &mockOIDCProvider{configured: true}
	mux, _, st := newTestMux(t, cfg, prov)

	aliceCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-alice-p6",
		Username: "alice",
		Email:    "alice@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	aliceCSRF := fetchCSRFToken(t, mux, aliceCookie)

	keyRec := doReportReq(mux, http.MethodPost, "/api/me/api-keys", `{"name":"Phase6 Key"}`, aliceCookie, aliceCSRF, "")
	if keyRec.Code != http.StatusCreated {
		t.Fatalf("create API key failed: %d %s", keyRec.Code, keyRec.Body.String())
	}
	var keyResp struct {
		RawKey string `json:"rawKey"`
	}
	_ = json.Unmarshal(keyRec.Body.Bytes(), &keyResp)

	teamRec := doReportReq(mux, http.MethodPost, "/api/teams", `{"name":"Phase6 Team"}`, aliceCookie, aliceCSRF, "")
	if teamRec.Code != http.StatusCreated {
		t.Fatalf("create team failed: %d %s", teamRec.Code, teamRec.Body.String())
	}
	var teamResp struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(teamRec.Body.Bytes(), &teamResp)

	siteRec := doReportReq(mux, http.MethodPost, "/api/websites", `{"name":"Shared Site","domain":"shared.example.com"}`, aliceCookie, aliceCSRF, "")
	if siteRec.Code != http.StatusCreated {
		t.Fatalf("create website failed: %d %s", siteRec.Code, siteRec.Body.String())
	}
	var siteResp struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(siteRec.Body.Bytes(), &siteResp)

	otherRec := doReportReq(mux, http.MethodPost, "/api/websites", `{"name":"Unshared Site","domain":"secret.example.com"}`, aliceCookie, aliceCSRF, "")
	if otherRec.Code != http.StatusCreated {
		t.Fatalf("create second website failed: %d %s", otherRec.Code, otherRec.Body.String())
	}
	var otherResp struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(otherRec.Body.Bytes(), &otherResp)

	bobCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-bob-p6",
		Username: "bob",
		Email:    "bob@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	bobCSRF := fetchCSRFToken(t, mux, bobCookie)

	now := time.Now().UTC().Truncate(time.Second)
	err := st.IngestEvents(context.Background(), []store.EventEnvelope{
		{
			EventID: uuid.New(), WebsiteID: siteResp.ID, SessionID: uuid.New(), VisitID: uuid.New(),
			EventType: 1, URLPath: "/home", Hostname: "shared.example.com",
			Browser: "Chrome", OS: "Linux", Device: "desktop", Country: "US", DistinctID: "secret-alice-id",
			CreatedAt: now.Add(-1 * time.Hour),
		},
		{
			EventID: uuid.New(), WebsiteID: otherResp.ID, SessionID: uuid.New(), VisitID: uuid.New(),
			EventType: 1, URLPath: "/secret", Hostname: "secret.example.com",
			Browser: "Firefox", OS: "macOS", Device: "desktop", Country: "DE",
			CreatedAt: now.Add(-1 * time.Hour),
		},
	})
	if err != nil {
		t.Fatalf("seed website events: %v", err)
	}

	return phase6HTTPFixture{
		mux:         mux,
		st:          st,
		aliceCookie: aliceCookie,
		aliceCSRF:   aliceCSRF,
		aliceAPIKey: keyResp.RawKey,
		bobCookie:   bobCookie,
		bobCSRF:     bobCSRF,
		teamID:      teamResp.ID,
		websiteID:   siteResp.ID,
		otherSiteID: otherResp.ID,
	}
}

func assertNoSetCookie(t *testing.T, rec *httptest.ResponseRecorder, route string) {
	t.Helper()
	if cookies := rec.Result().Cookies(); len(cookies) > 0 {
		t.Fatalf("%s must not set any cookies, got %+v", route, cookies)
	}
}

func TestPhase6LinksAndPublicRedirect(t *testing.T) {
	fx := seedPhase6HTTPFixture(t)

	// Reject dangerous URLs and embedded credentials.
	for _, badURL := range []string{
		"javascript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"https://user:pass@example.com/secret",
		"ftp://example.com/file",
	} {
		body := fmt.Sprintf(`{"name":"Bad Link","url":%q,"slug":"bad-%s"}`, badURL, uuid.NewString()[:6])
		rec := doReportReq(fx.mux, http.MethodPost, "/api/links", body, fx.aliceCookie, fx.aliceCSRF, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for bad URL %q, got %d (%s)", badURL, rec.Code, rec.Body.String())
		}
	}

	// CSRF enforced on mutating routes.
	csrfRec := doReportReq(fx.mux, http.MethodPost, "/api/links", `{"name":"NoCSRF","url":"https://example.com","slug":"nocsrf"}`, fx.aliceCookie, "", "")
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF token, got %d", csrfRec.Code)
	}

	// Create personal link & team link.
	createRec := doReportReq(fx.mux, http.MethodPost, "/api/links", `{"name":"Docs","url":"https://docs.example.com/start","slug":"docs-go"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create link failed: %d %s", createRec.Code, createRec.Body.String())
	}
	var link domain.Link
	_ = json.Unmarshal(createRec.Body.Bytes(), &link)

	teamCreate := doReportReq(fx.mux, http.MethodPost, "/api/links", fmt.Sprintf(`{"name":"Team Docs","url":"https://docs.example.com/team","slug":"team-go","teamId":%q}`, fx.teamID), fx.aliceCookie, fx.aliceCSRF, "")
	if teamCreate.Code != http.StatusCreated {
		t.Fatalf("create team link failed: %d %s", teamCreate.Code, teamCreate.Body.String())
	}

	// Missing slug -> 404.
	missingRec := doReportReq(fx.mux, http.MethodGet, "/q/non-existent-slug", "", nil, "", "")
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown /q/{slug}, got %d", missingRec.Code)
	}

	// Human redirect -> 302 Found + Location + no-store + zero Set-Cookie + records hit.
	hitReq := httptest.NewRequest(http.MethodGet, "/q/docs-go?utm_source=newsletter&utm_medium=email", nil)
	hitReq.Host = "go.example.com"
	hitReq.RemoteAddr = "203.0.113.10:54321"
	hitReq.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Chrome/124.0.0.0 Safari/537.36")
	hitReq.Header.Set("Referer", "https://news.ycombinator.com/item?id=1")
	hitReq.Header.Set("Accept-Language", "en-US,en;q=0.9")
	hitRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(hitRec, hitReq)
	if hitRec.Code != http.StatusFound {
		t.Fatalf("expected 302 from /q/docs-go, got %d (%s)", hitRec.Code, hitRec.Body.String())
	}
	if hitRec.Header().Get("Location") != "https://docs.example.com/start" {
		t.Fatalf("unexpected Location header: %q", hitRec.Header().Get("Location"))
	}
	if !strings.Contains(hitRec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected Cache-Control: no-store, got %q", hitRec.Header().Get("Cache-Control"))
	}
	assertNoSetCookie(t, hitRec, "GET /q/docs-go")

	// Bot redirect -> 302 Found, but skipped from analytics.
	botReq := httptest.NewRequest(http.MethodGet, "/q/docs-go?utm_source=bot", nil)
	botReq.RemoteAddr = "203.0.113.11:54321"
	botReq.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)")
	botRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(botRec, botReq)
	if botRec.Code != http.StatusFound {
		t.Fatalf("expected 302 for bot redirect, got %d", botRec.Code)
	}

	// Verify link analytics (only 1 non-bot hit recorded).
	qPeriod := "period=24h&timezone=UTC"
	statsRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("/api/links/%s/stats?%s", link.ID, qPeriod), "", fx.aliceCookie, "", "")
	if statsRec.Code != http.StatusOK {
		t.Fatalf("link stats failed: %d %s", statsRec.Code, statsRec.Body.String())
	}
	var stats domain.StatsWithComparison
	_ = json.Unmarshal(statsRec.Body.Bytes(), &stats)
	if stats.Pageviews != 1 || stats.Visitors != 1 {
		t.Fatalf("expected 1 human hit & 1 visitor (bot skipped), got %+v", stats)
	}

	pvRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("/api/links/%s/pageviews?%s&unit=hour", link.ID, qPeriod), "", nil, "", fx.aliceAPIKey)
	if pvRec.Code != http.StatusOK {
		t.Fatalf("link pageviews failed: %d %s", pvRec.Code, pvRec.Body.String())
	}
	var pvSeries domain.PageviewsSeries
	if err := json.Unmarshal(pvRec.Body.Bytes(), &pvSeries); err != nil {
		t.Fatalf("unmarshal link pageviews failed: %v (%s)", err, pvRec.Body.String())
	}
	if pvSeries.StartDate.IsZero() || pvSeries.EndDate.IsZero() || len(pvSeries.Pageviews) == 0 || len(pvSeries.Sessions) != len(pvSeries.Pageviews) {
		t.Fatalf("unexpected link pageviews series shape: %+v", pvSeries)
	}
	var pvSum int64
	for _, pt := range pvSeries.Pageviews {
		pvSum += pt.Y
	}
	if pvSum != 1 {
		t.Fatalf("expected link pageviews sum=1, got %d (%+v)", pvSum, pvSeries.Pageviews)
	}

	metricsRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("/api/links/%s/metrics?%s&type=utmSource", link.ID, qPeriod), "", fx.aliceCookie, "", "")
	if metricsRec.Code != http.StatusOK {
		t.Fatalf("link metrics failed: %d %s", metricsRec.Code, metricsRec.Body.String())
	}
	var utms []domain.MetricRow
	_ = json.Unmarshal(metricsRec.Body.Bytes(), &utms)
	if len(utms) != 1 || utms[0].X != "newsletter" || utms[0].Y != 1 {
		t.Fatalf("unexpected link utmSource metrics: %+v", utms)
	}

	drRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("/api/links/%s/daterange", link.ID), "", fx.aliceCookie, "", "")
	if drRec.Code != http.StatusOK {
		t.Fatalf("link daterange failed: %d %s", drRec.Code, drRec.Body.String())
	}
	var linkDR domain.DateRange
	if err := json.Unmarshal(drRec.Body.Bytes(), &linkDR); err != nil {
		t.Fatalf("unmarshal link daterange failed: %v (%s)", err, drRec.Body.String())
	}
	if linkDR.StartDate == nil || linkDR.EndDate == nil || linkDR.EndDate.Before(*linkDR.StartDate) {
		t.Fatalf("unexpected link daterange: %+v", linkDR)
	}

	chartsRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("/api/links/charts?ids=%s&%s", link.ID, qPeriod), "", fx.aliceCookie, "", "")
	if chartsRec.Code != http.StatusOK {
		t.Fatalf("link charts failed: %d %s", chartsRec.Code, chartsRec.Body.String())
	}
	var charts map[uuid.UUID]domain.EntityListChart
	_ = json.Unmarshal(chartsRec.Body.Bytes(), &charts)
	if charts[link.ID].Total != 1 {
		t.Fatalf("expected chart total=1 for link, got %+v", charts[link.ID])
	}

	// Update + cross-user access denied + team links + delete.
	patchRec := doReportReq(fx.mux, http.MethodPatch, "/api/links/"+link.ID.String(), `{"name":"Docs v2"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch link failed: %d %s", patchRec.Code, patchRec.Body.String())
	}
	var patchedLink domain.Link
	if err := json.Unmarshal(patchRec.Body.Bytes(), &patchedLink); err != nil || patchedLink.Name != "Docs v2" {
		t.Fatalf("unexpected patched link: %+v err=%v", patchedLink, err)
	}
	bobGet := doReportReq(fx.mux, http.MethodGet, "/api/links/"+link.ID.String(), "", fx.bobCookie, "", "")
	if bobGet.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for Bob on Alice link, got %d (%s)", bobGet.Code, bobGet.Body.String())
	}
	teamList := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("/api/teams/%s/links", fx.teamID), "", fx.aliceCookie, "", "")
	if teamList.Code != http.StatusOK {
		t.Fatalf("list team links failed: %d %s", teamList.Code, teamList.Body.String())
	}
	var teamLinks []domain.Link
	if err := json.Unmarshal(teamList.Body.Bytes(), &teamLinks); err != nil || len(teamLinks) != 1 || teamLinks[0].Slug != "team-go" {
		t.Fatalf("unexpected team links list: %+v err=%v", teamLinks, err)
	}
	delRec := doReportReq(fx.mux, http.MethodDelete, "/api/links/"+link.ID.String(), "", fx.aliceCookie, fx.aliceCSRF, "")
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete link failed: %d %s", delRec.Code, delRec.Body.String())
	}
}

func TestPhase6PixelsAndGIFCollection(t *testing.T) {
	fx := seedPhase6HTTPFixture(t)

	createRec := doReportReq(fx.mux, http.MethodPost, "/api/pixels", `{"name":"Newsletter Pixel","slug":"nl-open"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create pixel failed: %d %s", createRec.Code, createRec.Body.String())
	}
	var pixel domain.Pixel
	_ = json.Unmarshal(createRec.Body.Bytes(), &pixel)

	hitReq := httptest.NewRequest(http.MethodGet, "/p/nl-open?utm_source=digest", nil)
	hitReq.RemoteAddr = "203.0.113.20:12345"
	hitReq.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Safari/605.1.15")
	hitRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(hitRec, hitReq)
	if hitRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /p/nl-open, got %d", hitRec.Code)
	}
	if ct := hitRec.Header().Get("Content-Type"); ct != "image/gif" {
		t.Fatalf("expected Content-Type image/gif, got %q", ct)
	}
	if !strings.Contains(hitRec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected Cache-Control to include no-store, got %q", hitRec.Header().Get("Cache-Control"))
	}
	if hitRec.Header().Get("Pragma") != "no-cache" || hitRec.Header().Get("Expires") != "0" {
		t.Fatalf("expected Pragma: no-cache and Expires: 0, got Pragma=%q Expires=%q", hitRec.Header().Get("Pragma"), hitRec.Header().Get("Expires"))
	}
	gifBytes := hitRec.Body.Bytes()
	if len(gifBytes) != 43 || !bytes.HasPrefix(gifBytes, []byte("GIF89a")) {
		t.Fatalf("expected exact 43-byte GIF89a payload, got len=%d prefix=%q", len(gifBytes), string(gifBytes[:min(6, len(gifBytes))]))
	}
	assertNoSetCookie(t, hitRec, "GET /p/nl-open")

	// Bot pixel hit still serves GIF, skips analytics.
	botReq := httptest.NewRequest(http.MethodGet, "/p/nl-open", nil)
	botReq.RemoteAddr = "203.0.113.21:12345"
	botReq.Header.Set("User-Agent", "curl/8.5.0")
	botRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(botRec, botReq)
	if botRec.Code != http.StatusOK || len(botRec.Body.Bytes()) != 43 {
		t.Fatalf("expected 200 43-byte GIF for curl bot, got %d len=%d", botRec.Code, len(botRec.Body.Bytes()))
	}

	statsRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("/api/pixels/%s/stats?period=24h", pixel.ID), "", fx.aliceCookie, "", "")
	if statsRec.Code != http.StatusOK {
		t.Fatalf("pixel stats failed: %d %s", statsRec.Code, statsRec.Body.String())
	}
	var stats domain.StatsWithComparison
	_ = json.Unmarshal(statsRec.Body.Bytes(), &stats)
	if stats.Pageviews != 1 {
		t.Fatalf("expected 1 human pixel hit, got %+v", stats)
	}

	chartsRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("/api/pixels/charts?ids=%s&period=24h", pixel.ID), "", fx.aliceCookie, "", "")
	if chartsRec.Code != http.StatusOK {
		t.Fatalf("pixel charts failed: %d %s", chartsRec.Code, chartsRec.Body.String())
	}
	var pxCharts map[uuid.UUID]domain.EntityListChart
	if err := json.Unmarshal(chartsRec.Body.Bytes(), &pxCharts); err != nil {
		t.Fatalf("unmarshal pixel charts failed: %v (%s)", err, chartsRec.Body.String())
	}
	if pxCharts[pixel.ID].Total != 1 || len(pxCharts[pixel.ID].Values) == 0 {
		t.Fatalf("expected pixel chart total=1 and buckets, got %+v", pxCharts[pixel.ID])
	}

	// Pixel analytics, update, team list, and delete.
	pxPV := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("/api/pixels/%s/pageviews?period=24h&unit=hour", pixel.ID), "", fx.aliceCookie, "", "")
	if pxPV.Code != http.StatusOK {
		t.Fatalf("pixel pageviews failed: %d %s", pxPV.Code, pxPV.Body.String())
	}
	var pxSeries domain.PageviewsSeries
	if err := json.Unmarshal(pxPV.Body.Bytes(), &pxSeries); err != nil {
		t.Fatalf("unmarshal pixel pageviews failed: %v (%s)", err, pxPV.Body.String())
	}
	if pxSeries.StartDate.IsZero() || pxSeries.EndDate.IsZero() || len(pxSeries.Pageviews) == 0 || len(pxSeries.Sessions) != len(pxSeries.Pageviews) {
		t.Fatalf("unexpected pixel pageviews series shape: %+v", pxSeries)
	}
	var pxPVSum int64
	for _, pt := range pxSeries.Pageviews {
		pxPVSum += pt.Y
	}
	if pxPVSum != 1 {
		t.Fatalf("expected pixel pageviews sum=1, got %d (%+v)", pxPVSum, pxSeries.Pageviews)
	}

	pxMetrics := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("/api/pixels/%s/metrics?period=24h&type=utmSource", pixel.ID), "", fx.aliceCookie, "", "")
	if pxMetrics.Code != http.StatusOK {
		t.Fatalf("pixel metrics failed: %d %s", pxMetrics.Code, pxMetrics.Body.String())
	}
	var pxUTMs []domain.MetricRow
	if err := json.Unmarshal(pxMetrics.Body.Bytes(), &pxUTMs); err != nil || len(pxUTMs) != 1 || pxUTMs[0].X != "digest" || pxUTMs[0].Y != 1 {
		t.Fatalf("unexpected pixel utmSource metrics: %+v err=%v", pxUTMs, err)
	}

	pxDR := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("/api/pixels/%s/daterange", pixel.ID), "", fx.aliceCookie, "", "")
	if pxDR.Code != http.StatusOK {
		t.Fatalf("pixel daterange failed: %d %s", pxDR.Code, pxDR.Body.String())
	}
	var pxDateRange domain.DateRange
	if err := json.Unmarshal(pxDR.Body.Bytes(), &pxDateRange); err != nil {
		t.Fatalf("unmarshal pixel daterange failed: %v (%s)", err, pxDR.Body.String())
	}
	if pxDateRange.StartDate == nil || pxDateRange.EndDate == nil || pxDateRange.EndDate.Before(*pxDateRange.StartDate) {
		t.Fatalf("unexpected pixel daterange: %+v", pxDateRange)
	}

	pxPatch := doReportReq(fx.mux, http.MethodPatch, "/api/pixels/"+pixel.ID.String(), `{"name":"Newsletter Pixel v2"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if pxPatch.Code != http.StatusOK {
		t.Fatalf("patch pixel failed: %d %s", pxPatch.Code, pxPatch.Body.String())
	}
	var patchedPixel domain.Pixel
	if err := json.Unmarshal(pxPatch.Body.Bytes(), &patchedPixel); err != nil || patchedPixel.ID != pixel.ID || patchedPixel.Name != "Newsletter Pixel v2" {
		t.Fatalf("unexpected patched pixel: %+v err=%v", patchedPixel, err)
	}
	pxDel := doReportReq(fx.mux, http.MethodDelete, "/api/pixels/"+pixel.ID.String(), "", fx.aliceCookie, fx.aliceCSRF, "")
	if pxDel.Code != http.StatusOK {
		t.Fatalf("delete pixel failed: %d %s", pxDel.Code, pxDel.Body.String())
	}
}

func TestPhase6BoardsAndDashboard(t *testing.T) {
	fx := seedPhase6HTTPFixture(t)

	// Create board.
	boardBody := fmt.Sprintf(`{
		"type":"mixed",
		"name":"Exec Board",
		"description":"Main KPIs",
		"parameters":{"websiteId":%q,"rows":[{"id":"r1","columns":[{"id":"c1","size":6,"component":{"type":"website_stats","entityType":"website","entityId":%q}}]}]}
	}`, fx.websiteID, fx.websiteID)
	createRec := doReportReq(fx.mux, http.MethodPost, "/api/boards", boardBody, fx.aliceCookie, fx.aliceCSRF, "")
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create board failed: %d %s", createRec.Code, createRec.Body.String())
	}
	var board domain.Board
	_ = json.Unmarshal(createRec.Body.Bytes(), &board)

	// Clone board succeeds.
	cloneRec := doReportReq(fx.mux, http.MethodPost, fmt.Sprintf("/api/boards/%s/clone", board.ID), `{"name":"Exec Board Copy"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if cloneRec.Code != http.StatusCreated {
		t.Fatalf("clone board failed: %d %s", cloneRec.Code, cloneRec.Body.String())
	}
	var cloned domain.Board
	_ = json.Unmarshal(cloneRec.Body.Bytes(), &cloned)
	if cloned.ID == board.ID || cloned.Name != "Exec Board Copy" {
		t.Fatalf("unexpected cloned board: %+v", cloned)
	}

	// Cross-user access denied.
	bobBoard := doReportReq(fx.mux, http.MethodGet, "/api/boards/"+board.ID.String(), "", fx.bobCookie, "", "")
	if bobBoard.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for Bob on Alice board, got %d (%s)", bobBoard.Code, bobBoard.Body.String())
	}

	// Upsert home dashboard & get summary.
	dashUpsert := doReportReq(fx.mux, http.MethodPost, "/api/dashboard", fmt.Sprintf(`{"name":"My Home","description":"Pinned","parameters":{"websiteId":%q,"rows":[]}}`, fx.websiteID), fx.aliceCookie, fx.aliceCSRF, "")
	if dashUpsert.Code != http.StatusOK {
		t.Fatalf("upsert dashboard failed: %d %s", dashUpsert.Code, dashUpsert.Body.String())
	}
	var dashBoard domain.Board
	_ = json.Unmarshal(dashUpsert.Body.Bytes(), &dashBoard)
	if dashBoard.Type != domain.BoardTypeDashboard {
		t.Fatalf("expected board type dashboard, got %q", dashBoard.Type)
	}

	// Reject cloning dashboard.
	cloneDash := doReportReq(fx.mux, http.MethodPost, fmt.Sprintf("/api/boards/%s/clone", dashBoard.ID), `{}`, fx.aliceCookie, fx.aliceCSRF, "")
	if cloneDash.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when cloning dashboard, got %d (%s)", cloneDash.Code, cloneDash.Body.String())
	}

	dashGet := doReportReq(fx.mux, http.MethodGet, "/api/dashboard?period=24h", "", fx.aliceCookie, "", "")
	if dashGet.Code != http.StatusOK {
		t.Fatalf("get dashboard failed: %d %s", dashGet.Code, dashGet.Body.String())
	}
	var dashResp struct {
		Board   *domain.Board           `json:"board"`
		Summary domain.DashboardSummary `json:"summary"`
	}
	_ = json.Unmarshal(dashGet.Body.Bytes(), &dashResp)
	if dashResp.Board == nil || dashResp.Board.ID != dashBoard.ID {
		t.Fatalf("expected dashboard board in GET /api/dashboard, got %+v", dashResp.Board)
	}
	if dashResp.Summary.WebsitesCount != 2 || dashResp.Summary.TotalPageviews < 2 {
		t.Fatalf("unexpected dashboard summary: %+v", dashResp.Summary)
	}
}

func TestPhase6PublicSharesAndSecurity(t *testing.T) {
	fx := seedPhase6HTTPFixture(t)

	// Create website share with allowFilter=false and overview enabled.
	wShareBody := `{"slug":"pub-site","name":"Public Site","parameters":{"allowFilter":false,"theme":"dark","sections":{"overview":true,"realtime":false}}}`
	wShareRec := doReportReq(fx.mux, http.MethodPost, fmt.Sprintf("/api/websites/%s/shares", fx.websiteID), wShareBody, fx.aliceCookie, fx.aliceCSRF, "")
	if wShareRec.Code != http.StatusCreated {
		t.Fatalf("create website share failed: %d %s", wShareRec.Code, wShareRec.Body.String())
	}
	var wShare domain.Share
	_ = json.Unmarshal(wShareRec.Body.Bytes(), &wShare)

	// Resolve unauthenticated public share.
	resRec := doReportReq(fx.mux, http.MethodGet, "/api/share/pub-site", "", nil, "", "")
	if resRec.Code != http.StatusOK {
		t.Fatalf("resolve public share failed: %d %s", resRec.Code, resRec.Body.String())
	}
	assertNoSetCookie(t, resRec, "GET /api/share/pub-site")
	if !strings.Contains(resRec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected Cache-Control: no-store on public share, got %q", resRec.Header().Get("Cache-Control"))
	}
	if xrt := resRec.Header().Get("X-Robots-Tag"); xrt != "noindex, nofollow" {
		t.Fatalf("expected X-Robots-Tag: noindex, nofollow on public share, got %q", xrt)
	}
	var resolved struct {
		Share      domain.Share `json:"share"`
		Token      string       `json:"token"`
		TargetName string       `json:"targetName"`
		TargetMeta string       `json:"targetMeta"`
	}
	_ = json.Unmarshal(resRec.Body.Bytes(), &resolved)
	if resolved.Token == "" || resolved.TargetName != "Shared Site" || resolved.TargetMeta != "shared.example.com" {
		t.Fatalf("unexpected public share resolution: %+v", resolved)
	}

	// Share token MUST NOT authenticate /api/websites/{id}/shares or other CRUD endpoints.
	tokAuthReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/shares", fx.websiteID), nil)
	tokAuthReq.Header.Set("x-fathom-share-token", resolved.Token)
	tokAuthReq.Header.Set("Authorization", "Bearer "+resolved.Token)
	tokAuthRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(tokAuthRec, tokAuthReq)
	if tokAuthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when using share token on authenticated /shares route, got %d", tokAuthRec.Code)
	}

	// Public share stats with header token works; no Set-Cookie, X-Robots-Tag set.
	statReq := httptest.NewRequest(http.MethodGet, "/api/share/pub-site/stats?period=24h", nil)
	statReq.Header.Set("x-fathom-share-token", resolved.Token)
	statRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(statRec, statReq)
	if statRec.Code != http.StatusOK {
		t.Fatalf("public share stats failed: %d %s", statRec.Code, statRec.Body.String())
	}
	if xrt := statRec.Header().Get("X-Robots-Tag"); xrt != "noindex, nofollow" {
		t.Fatalf("expected X-Robots-Tag: noindex, nofollow on /stats, got %q", xrt)
	}
	assertNoSetCookie(t, statRec, "GET /api/share/pub-site/stats")
	var pubStats domain.StatsWithComparison
	if err := json.Unmarshal(statRec.Body.Bytes(), &pubStats); err != nil || pubStats.Pageviews != 1 || pubStats.Visitors != 1 {
		t.Fatalf("unexpected public share stats: %+v err=%v", pubStats, err)
	}

	// Public share pageviews, metrics, daterange, and GET /api/share/id/{shareId}.
	pvReq := httptest.NewRequest(http.MethodGet, "/api/share/pub-site/pageviews?period=24h&unit=hour", nil)
	pvReq.Header.Set("x-fathom-share-token", resolved.Token)
	pvRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(pvRec, pvReq)
	if pvRec.Code != http.StatusOK {
		t.Fatalf("public share pageviews failed: %d %s", pvRec.Code, pvRec.Body.String())
	}
	assertNoSetCookie(t, pvRec, "GET /api/share/pub-site/pageviews")
	var pubPV domain.PageviewsSeries
	if err := json.Unmarshal(pvRec.Body.Bytes(), &pubPV); err != nil || len(pubPV.Pageviews) == 0 {
		t.Fatalf("unexpected public share pageviews: %+v err=%v", pubPV, err)
	}

	mPubReq := httptest.NewRequest(http.MethodGet, "/api/share/pub-site/metrics?period=24h&type=path", nil)
	mPubReq.Header.Set("x-fathom-share-token", resolved.Token)
	mPubRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(mPubRec, mPubReq)
	if mPubRec.Code != http.StatusOK {
		t.Fatalf("public share metrics failed: %d %s", mPubRec.Code, mPubRec.Body.String())
	}
	assertNoSetCookie(t, mPubRec, "GET /api/share/pub-site/metrics")
	var pubMetrics []domain.MetricRow
	if err := json.Unmarshal(mPubRec.Body.Bytes(), &pubMetrics); err != nil || len(pubMetrics) != 1 || pubMetrics[0].X != "/home" || pubMetrics[0].Y != 1 {
		t.Fatalf("unexpected public share path metrics: %+v err=%v", pubMetrics, err)
	}

	drPubReq := httptest.NewRequest(http.MethodGet, "/api/share/pub-site/daterange", nil)
	drPubReq.Header.Set("x-fathom-share-token", resolved.Token)
	drPubRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(drPubRec, drPubReq)
	if drPubRec.Code != http.StatusOK {
		t.Fatalf("public share daterange failed: %d %s", drPubRec.Code, drPubRec.Body.String())
	}
	assertNoSetCookie(t, drPubRec, "GET /api/share/pub-site/daterange")
	var pubDR domain.DateRange
	if err := json.Unmarshal(drPubRec.Body.Bytes(), &pubDR); err != nil || pubDR.StartDate == nil || pubDR.EndDate == nil {
		t.Fatalf("unexpected public share daterange: %+v err=%v", pubDR, err)
	}

	getShareByIDRec := doReportReq(fx.mux, http.MethodGet, "/api/share/id/"+wShare.ID.String(), "", fx.aliceCookie, "", "")
	if getShareByIDRec.Code != http.StatusOK {
		t.Fatalf("GET /api/share/id/{shareId} failed: %d %s", getShareByIDRec.Code, getShareByIDRec.Body.String())
	}
	var gotShare domain.Share
	if err := json.Unmarshal(getShareByIDRec.Body.Bytes(), &gotShare); err != nil || gotShare.ID != wShare.ID || gotShare.Slug != "pub-site" {
		t.Fatalf("unexpected share by id: %+v err=%v", gotShare, err)
	}

	// CSRF enforced on mutating share & dashboard & board routes.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/boards", `{"name":"NoCSRF","type":"mixed"}`},
		{http.MethodPost, "/api/dashboard", `{"name":"NoCSRF"}`},
		{http.MethodPost, "/api/share", fmt.Sprintf(`{"slug":"nocsrf","name":"NoCSRF","websiteId":%q}`, fx.websiteID)},
		{http.MethodPatch, "/api/share/id/" + wShare.ID.String(), `{"name":"NoCSRF"}`},
		{http.MethodDelete, "/api/share/id/" + wShare.ID.String(), ""},
	} {
		rec := doReportReq(fx.mux, tc.method, tc.path, tc.body, fx.aliceCookie, "", "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 CSRF check on %s %s, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// Unshared targetId returns 404.
	unsharedReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/share/pub-site/stats?period=24h&targetId=%s&token=%s", fx.otherSiteID, url.QueryEscape(resolved.Token)), nil)
	unsharedRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(unsharedRec, unsharedReq)
	if unsharedRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unshared targetId, got %d (%s)", unsharedRec.Code, unsharedRec.Body.String())
	}

	// AllowFilter=false blocks filter predicates.
	filteredReq := httptest.NewRequest(http.MethodGet, "/api/share/pub-site/stats?period=24h&browser=Chrome&token="+url.QueryEscape(resolved.Token), nil)
	filteredRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(filteredRec, filteredReq)
	if filteredRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when filtering with allowFilter=false, got %d (%s)", filteredRec.Code, filteredRec.Body.String())
	}

	// Updating share immediately invalidates previously issued token.
	updRec := doReportReq(fx.mux, http.MethodPatch, "/api/share/id/"+wShare.ID.String(), `{"name":"Public Site Updated","parameters":{"allowFilter":true,"sections":{"overview":false}}}`, fx.aliceCookie, fx.aliceCSRF, "")
	if updRec.Code != http.StatusOK {
		t.Fatalf("update share failed: %d %s", updRec.Code, updRec.Body.String())
	}
	staleReq := httptest.NewRequest(http.MethodGet, "/api/share/pub-site/stats?period=24h", nil)
	staleReq.Header.Set("x-fathom-share-token", resolved.Token)
	staleRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(staleRec, staleReq)
	if staleRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 after share update disables overview, got %d (%s)", staleRec.Code, staleRec.Body.String())
	}

	// Re-resolve with overview=false -> overview stats blocked.
	res2Rec := doReportReq(fx.mux, http.MethodGet, "/api/share/pub-site", "", nil, "", "")
	var res2 struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(res2Rec.Body.Bytes(), &res2)
	noOverviewReq := httptest.NewRequest(http.MethodGet, "/api/share/pub-site/stats?period=24h", nil)
	noOverviewReq.Header.Set("x-fathom-share-token", res2.Token)
	noOverviewRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(noOverviewRec, noOverviewReq)
	if noOverviewRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when overview section disabled, got %d (%s)", noOverviewRec.Code, noOverviewRec.Body.String())
	}

	// Board share: shared target succeeds, unshared target returns 404, sessions/distinctId blocked.
	boardCreate := doReportReq(fx.mux, http.MethodPost, "/api/boards", fmt.Sprintf(`{"type":"website","name":"Public Board","parameters":{"websiteId":%q,"rows":[]}}`, fx.websiteID), fx.aliceCookie, fx.aliceCSRF, "")
	if boardCreate.Code != http.StatusCreated {
		t.Fatalf("create board for share failed: %d %s", boardCreate.Code, boardCreate.Body.String())
	}
	var board domain.Board
	_ = json.Unmarshal(boardCreate.Body.Bytes(), &board)

	bShareRec := doReportReq(fx.mux, http.MethodPost, "/api/share", fmt.Sprintf(`{"slug":"pub-board","name":"Shared Board","boardId":%q}`, board.ID), fx.aliceCookie, fx.aliceCSRF, "")
	if bShareRec.Code != http.StatusCreated {
		t.Fatalf("create board share failed: %d %s", bShareRec.Code, bShareRec.Body.String())
	}
	var bShare domain.Share
	_ = json.Unmarshal(bShareRec.Body.Bytes(), &bShare)

	bResRec := doReportReq(fx.mux, http.MethodGet, "/api/share/pub-board", "", nil, "", "")
	if bResRec.Code != http.StatusOK {
		t.Fatalf("resolve board share failed: %d %s", bResRec.Code, bResRec.Body.String())
	}
	var bResolved struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(bResRec.Body.Bytes(), &bResolved)

	// Valid targetId on board share -> 200.
	bStatReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/share/pub-board/stats?period=24h&targetId=%s", fx.websiteID), nil)
	bStatReq.Header.Set("x-fathom-share-token", bResolved.Token)
	bStatRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(bStatRec, bStatReq)
	if bStatRec.Code != http.StatusOK {
		t.Fatalf("board share stats failed: %d %s", bStatRec.Code, bStatRec.Body.String())
	}
	var bStats domain.StatsWithComparison
	if err := json.Unmarshal(bStatRec.Body.Bytes(), &bStats); err != nil || bStats.Pageviews != 1 {
		t.Fatalf("unexpected board share stats: %+v err=%v", bStats, err)
	}

	// Unshared targetId on board share -> 404.
	bUnsharedReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/share/pub-board/stats?period=24h&targetId=%s", fx.otherSiteID), nil)
	bUnsharedReq.Header.Set("x-fathom-share-token", bResolved.Token)
	bUnsharedRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(bUnsharedRec, bUnsharedReq)
	if bUnsharedRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unshared targetId on board share, got %d (%s)", bUnsharedRec.Code, bUnsharedRec.Body.String())
	}

	// Board share blocks sessions and distinctId metrics, plus distinctId predicates.
	for _, blockedMetric := range []string{"sessions", "distinctId"} {
		mReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/share/pub-board/metrics?period=24h&targetId=%s&type=%s", fx.websiteID, blockedMetric), nil)
		mReq.Header.Set("x-fathom-share-token", bResolved.Token)
		mRec := httptest.NewRecorder()
		fx.mux.ServeHTTP(mRec, mReq)
		if mRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for board share metric %q, got %d (%s)", blockedMetric, mRec.Code, mRec.Body.String())
		}
	}
	bDistinctReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/share/pub-board/stats?period=24h&targetId=%s&distinctId=secret-alice-id", fx.websiteID), nil)
	bDistinctReq.Header.Set("x-fathom-share-token", bResolved.Token)
	bDistinctRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(bDistinctRec, bDistinctReq)
	if bDistinctRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for distinctId predicate on board share, got %d (%s)", bDistinctRec.Code, bDistinctRec.Body.String())
	}

	// GET /api/share/{slug}/board returns 200 + Cache-Control: no-store for board shares, 404 for non-board shares, 401 without token.
	bGetReq := httptest.NewRequest(http.MethodGet, "/api/share/pub-board/board", nil)
	bGetReq.Header.Set("x-fathom-share-token", bResolved.Token)
	bGetRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(bGetRec, bGetReq)
	if bGetRec.Code != http.StatusOK {
		t.Fatalf("GET /api/share/pub-board/board failed: %d %s", bGetRec.Code, bGetRec.Body.String())
	}
	if !strings.Contains(bGetRec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected Cache-Control: no-store on /board, got %q", bGetRec.Header().Get("Cache-Control"))
	}
	assertNoSetCookie(t, bGetRec, "GET /api/share/pub-board/board")
	var gotSharedBoard domain.Board
	if err := json.Unmarshal(bGetRec.Body.Bytes(), &gotSharedBoard); err != nil || gotSharedBoard.ID != board.ID {
		t.Fatalf("unexpected board payload from /api/share/pub-board/board: %+v err=%v", gotSharedBoard, err)
	}

	bNoTokRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(bNoTokRec, httptest.NewRequest(http.MethodGet, "/api/share/pub-board/board", nil))
	if bNoTokRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/share/pub-board/board without token, got %d", bNoTokRec.Code)
	}

	wAsBoardReq := httptest.NewRequest(http.MethodGet, "/api/share/pub-site/board", nil)
	wAsBoardReq.Header.Set("x-fathom-share-token", res2.Token)
	wAsBoardRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(wAsBoardRec, wAsBoardReq)
	if wAsBoardRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on /api/share/{website-slug}/board, got %d (%s)", wAsBoardRec.Code, wAsBoardRec.Body.String())
	}

	// Deleting share immediately invalidates token.
	delShareRec := doReportReq(fx.mux, http.MethodDelete, "/api/share/id/"+bShare.ID.String(), "", fx.aliceCookie, fx.aliceCSRF, "")
	if delShareRec.Code != http.StatusOK {
		t.Fatalf("delete share failed: %d %s", delShareRec.Code, delShareRec.Body.String())
	}
	afterDelReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/share/pub-board/stats?period=24h&targetId=%s", fx.websiteID), nil)
	afterDelReq.Header.Set("x-fathom-share-token", bResolved.Token)
	afterDelRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(afterDelRec, afterDelReq)
	if afterDelRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after deleting share, got %d (%s)", afterDelRec.Code, afterDelRec.Body.String())
	}
}

func TestPhase6AuditHTTPGuards(t *testing.T) {
	fx := seedPhase6HTTPFixture(t)

	// 1. AllowFilter=false blocks excludeBounce and match query params.
	allowFalse := false
	rawShare, _ := json.Marshal(map[string]any{
		"slug":       "locked-site",
		"name":       "Locked Site",
		"websiteId":  fx.websiteID,
		"parameters": domain.ShareParameters{AllowFilter: &allowFalse},
	})
	shRec := doReportReq(fx.mux, http.MethodPost, "/api/share", string(rawShare), fx.aliceCookie, fx.aliceCSRF, "")
	if shRec.Code != http.StatusCreated {
		t.Fatalf("create locked share failed: %d %s", shRec.Code, shRec.Body.String())
	}
	resRec := doReportReq(fx.mux, http.MethodGet, "/api/share/locked-site", "", nil, "", "")
	if resRec.Code != http.StatusOK {
		t.Fatalf("resolve locked share failed: %d %s", resRec.Code, resRec.Body.String())
	}
	var resolved struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(resRec.Body.Bytes(), &resolved)

	for _, qs := range []string{"excludeBounce=true", "match=any"} {
		req := httptest.NewRequest(http.MethodGet, "/api/share/locked-site/stats?period=24h&"+qs, nil)
		req.Header.Set("x-fathom-share-token", resolved.Token)
		rec := httptest.NewRecorder()
		fx.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 when allowFilter=false with %s, got %d (%s)", qs, rec.Code, rec.Body.String())
		}
	}

	// 2. /api/links/charts and /api/pixels/charts reject >50 ids with 400.
	linkRec := doReportReq(fx.mux, http.MethodPost, "/api/links", `{"name":"Cap Link","url":"https://example.com/cap"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if linkRec.Code != http.StatusCreated {
		t.Fatalf("create cap link failed: %d %s", linkRec.Code, linkRec.Body.String())
	}
	var capLink domain.Link
	_ = json.Unmarshal(linkRec.Body.Bytes(), &capLink)

	pixelRec := doReportReq(fx.mux, http.MethodPost, "/api/pixels", `{"name":"Cap Pixel"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if pixelRec.Code != http.StatusCreated {
		t.Fatalf("create cap pixel failed: %d %s", pixelRec.Code, pixelRec.Body.String())
	}
	var capPixel domain.Pixel
	_ = json.Unmarshal(pixelRec.Body.Bytes(), &capPixel)

	for _, tc := range []struct {
		ep string
		id string
	}{
		{"/api/links/charts", capLink.ID.String()},
		{"/api/pixels/charts", capPixel.ID.String()},
	} {
		ids50 := make([]string, 50)
		for i := range ids50 {
			ids50[i] = tc.id
		}
		ids51 := append(append([]string{}, ids50...), tc.id)

		okRec := doReportReq(fx.mux, http.MethodGet, tc.ep+"?ids="+strings.Join(ids50, ","), "", fx.aliceCookie, "", "")
		if okRec.Code != http.StatusOK {
			t.Fatalf("expected 200 for 50 ids on %s, got %d (%s)", tc.ep, okRec.Code, okRec.Body.String())
		}
		badRec := doReportReq(fx.mux, http.MethodGet, tc.ep+"?ids="+strings.Join(ids51, ","), "", fx.aliceCookie, "", "")
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for 51 ids on %s, got %d (%s)", tc.ep, badRec.Code, badRec.Body.String())
		}
	}
}

func resolvePublicShareTokenHTTP(t *testing.T, mux *http.ServeMux, slug string) string {
	t.Helper()
	rec := doReportReq(mux, http.MethodGet, "/api/share/"+slug, "", nil, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/share/%s failed: %d %s", slug, rec.Code, rec.Body.String())
	}
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Token == "" {
		t.Fatalf("expected share token for %s, got %q err=%v", slug, rec.Body.String(), err)
	}
	return resp.Token
}

func doPublicShareReq(mux *http.ServeMux, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("x-fathom-share-token", token)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestPhase6ShareSectionGuardsAndBounds(t *testing.T) {
	fx := seedPhase6HTTPFixture(t)

	// M1: Website share with sessions=false, overview=true denies distinctId/sessions metrics & distinctId predicate.
	noSessRec := doReportReq(fx.mux, http.MethodPost, "/api/share", fmt.Sprintf(
		`{"slug":"no-sess-site","name":"No Sessions","websiteId":%q,"parameters":{"sections":{"overview":true,"sessions":false}}}`,
		fx.websiteID,
	), fx.aliceCookie, fx.aliceCSRF, "")
	if noSessRec.Code != http.StatusCreated {
		t.Fatalf("create no-sess share failed: %d %s", noSessRec.Code, noSessRec.Body.String())
	}
	noSessTok := resolvePublicShareTokenHTTP(t, fx.mux, "no-sess-site")

	for _, path := range []string{
		"/api/share/no-sess-site/metrics?period=24h&type=distinctId",
		"/api/share/no-sess-site/metrics?period=24h&type=sessions",
		"/api/share/no-sess-site/stats?period=24h&distinctId=secret-alice-id",
	} {
		rec := doPublicShareReq(fx.mux, path, noSessTok)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on %s with sessions=false, got %d (%s)", path, rec.Code, rec.Body.String())
		}
	}

	// M1: Website share with sessions=true allows distinctId metric with row body.
	withSessRec := doReportReq(fx.mux, http.MethodPost, "/api/share", fmt.Sprintf(
		`{"slug":"with-sess-site","name":"With Sessions","websiteId":%q,"parameters":{"sections":{"overview":true,"sessions":true}}}`,
		fx.websiteID,
	), fx.aliceCookie, fx.aliceCSRF, "")
	if withSessRec.Code != http.StatusCreated {
		t.Fatalf("create with-sess share failed: %d %s", withSessRec.Code, withSessRec.Body.String())
	}
	withSessTok := resolvePublicShareTokenHTTP(t, fx.mux, "with-sess-site")
	distinctRec := doPublicShareReq(fx.mux, "/api/share/with-sess-site/metrics?period=24h&type=distinctId", withSessTok)
	if distinctRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for distinctId with sessions=true, got %d (%s)", distinctRec.Code, distinctRec.Body.String())
	}
	var distinctRows []domain.MetricRow
	if err := json.Unmarshal(distinctRec.Body.Bytes(), &distinctRows); err != nil || len(distinctRows) != 1 || distinctRows[0].X != "secret-alice-id" || distinctRows[0].Y != 1 {
		t.Fatalf("unexpected distinctId rows: %+v err=%v", distinctRows, err)
	}
	sessRec := doPublicShareReq(fx.mux, "/api/share/with-sess-site/metrics?period=24h&type=sessions", withSessTok)
	if sessRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for sessions with sessions=true, got %d (%s)", sessRec.Code, sessRec.Body.String())
	}
	var sessRows []domain.MetricRow
	if err := json.Unmarshal(sessRec.Body.Bytes(), &sessRows); err != nil || len(sessRows) != 1 || sessRows[0].X != "secret-alice-id" || sessRows[0].Y != 1 {
		t.Fatalf("unexpected sessions rows: %+v err=%v", sessRows, err)
	}

	// M1: Website share with utm=false, events=false, compare=false blocks utmSource, event, and compare=prev.
	gatedRec := doReportReq(fx.mux, http.MethodPost, "/api/share", fmt.Sprintf(
		`{"slug":"gated-site","name":"Gated Site","websiteId":%q,"parameters":{"sections":{"overview":true,"utm":false,"events":false,"compare":false}}}`,
		fx.websiteID,
	), fx.aliceCookie, fx.aliceCSRF, "")
	if gatedRec.Code != http.StatusCreated {
		t.Fatalf("create gated share failed: %d %s", gatedRec.Code, gatedRec.Body.String())
	}
	var gatedShare domain.Share
	_ = json.Unmarshal(gatedRec.Body.Bytes(), &gatedShare)
	gatedTok := resolvePublicShareTokenHTTP(t, fx.mux, "gated-site")

	for _, path := range []string{
		"/api/share/gated-site/metrics?period=24h&type=utmSource",
		"/api/share/gated-site/metrics?period=24h&type=event",
		"/api/share/gated-site/stats?period=24h&compare=prev",
	} {
		rec := doPublicShareReq(fx.mux, path, gatedTok)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on %s for gated sections, got %d (%s)", path, rec.Code, rec.Body.String())
		}
	}

	// M2: PATCH /api/share/id/{id} with {"parameters":{"sections":{}}} persists empty sections and denies analytics endpoints.
	patchEmptyRec := doReportReq(fx.mux, http.MethodPatch, "/api/share/id/"+gatedShare.ID.String(), `{"parameters":{"sections":{}}}`, fx.aliceCookie, fx.aliceCSRF, "")
	if patchEmptyRec.Code != http.StatusOK {
		t.Fatalf("PATCH share with empty sections failed: %d %s", patchEmptyRec.Code, patchEmptyRec.Body.String())
	}
	var patchedEmpty domain.Share
	if err := json.Unmarshal(patchEmptyRec.Body.Bytes(), &patchedEmpty); err != nil {
		t.Fatalf("unmarshal patched share failed: %v", err)
	}
	if patchedEmpty.Parameters.Sections == nil || len(patchedEmpty.Parameters.Sections) != 0 {
		t.Fatalf("expected persisted non-nil empty sections map, got %#v", patchedEmpty.Parameters.Sections)
	}
	getEmptyRec := doReportReq(fx.mux, http.MethodGet, "/api/share/id/"+gatedShare.ID.String(), "", fx.aliceCookie, "", "")
	if getEmptyRec.Code != http.StatusOK {
		t.Fatalf("GET share after empty sections patch failed: %d %s", getEmptyRec.Code, getEmptyRec.Body.String())
	}
	var fetchedEmpty domain.Share
	_ = json.Unmarshal(getEmptyRec.Body.Bytes(), &fetchedEmpty)
	if fetchedEmpty.Parameters.Sections == nil || len(fetchedEmpty.Parameters.Sections) != 0 {
		t.Fatalf("expected GET share to preserve non-nil empty sections map, got %#v", fetchedEmpty.Parameters.Sections)
	}
	for _, path := range []string{
		"/api/share/gated-site/stats?period=24h",
		"/api/share/gated-site/pageviews?period=24h&unit=hour",
		"/api/share/gated-site/metrics?period=24h&type=path",
		"/api/share/gated-site/daterange",
	} {
		rec := doPublicShareReq(fx.mux, path, gatedTok)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on %s when sections={}, got %d (%s)", path, rec.Code, rec.Body.String())
		}
	}

	// S1: POST /api/share rejects unknown section keys and >32 section keys with 400.
	badKeyRec := doReportReq(fx.mux, http.MethodPost, "/api/share", fmt.Sprintf(
		`{"slug":"bad-sec-key","name":"Bad Key","websiteId":%q,"parameters":{"sections":{"unknownKey":true}}}`,
		fx.websiteID,
	), fx.aliceCookie, fx.aliceCSRF, "")
	if badKeyRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown share section key, got %d (%s)", badKeyRec.Code, badKeyRec.Body.String())
	}
	tooManySections := make(map[string]bool, 33)
	for i := 0; i < 33; i++ {
		tooManySections[fmt.Sprintf("sec_%d", i)] = true
	}
	tooManyBody, _ := json.Marshal(map[string]any{
		"slug":       "too-many-sec",
		"name":       "Too Many",
		"websiteId":  fx.websiteID,
		"parameters": domain.ShareParameters{Sections: tooManySections},
	})
	tooManyRec := doReportReq(fx.mux, http.MethodPost, "/api/share", string(tooManyBody), fx.aliceCookie, fx.aliceCSRF, "")
	if tooManyRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >32 share section keys, got %d (%s)", tooManyRec.Code, tooManyRec.Body.String())
	}

	// S3: Anonymous query bounds on public share routes.
	tooManyPreds := make([]string, 21)
	for i := range tooManyPreds {
		tooManyPreds[i] = fmt.Sprintf("browser%d=Chrome", i+1)
	}
	longVal := strings.Repeat("a", 501)
	for _, tc := range []struct {
		name string
		path string
	}{
		{"offset>10000", "/api/share/with-sess-site/metrics?period=24h&type=path&offset=10001"},
		{"21 predicates", "/api/share/with-sess-site/stats?period=24h&" + strings.Join(tooManyPreds, "&")},
		{"501-char predicate value", "/api/share/with-sess-site/stats?period=24h&browser=" + longVal},
	} {
		rec := doPublicShareReq(fx.mux, tc.path, withSessTok)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d (%s)", tc.name, rec.Code, rec.Body.String())
		}
	}
}

func TestPhase6DeactivatedOwnerSharesAndPublicRoutes(t *testing.T) {
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, _, st := newTestMux(t, cfg, prov)

	adminCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-admin-m3",
		Username: "adminm3",
		Email:    "adminm3@example.com",
		Groups:   []string{"fathom-admins"},
	}, "")
	adminCSRF := fetchCSRFToken(t, mux, adminCookie)

	aliceCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-alice-m3",
		Username: "alicem3",
		Email:    "alicem3@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	aliceCSRF := fetchCSRFToken(t, mux, aliceCookie)

	meRec := doReportReq(mux, http.MethodGet, "/api/me", "", aliceCookie, "", "")
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /api/me failed: %d %s", meRec.Code, meRec.Body.String())
	}
	var aliceMe struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(meRec.Body.Bytes(), &aliceMe)

	// Create personal website, link, pixel, and board for Alice.
	siteRec := doReportReq(mux, http.MethodPost, "/api/websites", `{"name":"M3 Site","domain":"m3.example.com"}`, aliceCookie, aliceCSRF, "")
	if siteRec.Code != http.StatusCreated {
		t.Fatalf("create website failed: %d %s", siteRec.Code, siteRec.Body.String())
	}
	var site struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(siteRec.Body.Bytes(), &site)

	if err := st.IngestEvents(context.Background(), []store.EventEnvelope{{
		EventID: uuid.New(), WebsiteID: site.ID, SessionID: uuid.New(), VisitID: uuid.New(),
		EventType: 1, URLPath: "/", CreatedAt: time.Now().UTC().Add(-10 * time.Minute),
	}}); err != nil {
		t.Fatalf("seed event failed: %v", err)
	}

	linkRec := doReportReq(mux, http.MethodPost, "/api/links", `{"name":"M3 Link","url":"https://m3.example.com/go","slug":"m3-link"}`, aliceCookie, aliceCSRF, "")
	if linkRec.Code != http.StatusCreated {
		t.Fatalf("create link failed: %d %s", linkRec.Code, linkRec.Body.String())
	}
	var link domain.Link
	_ = json.Unmarshal(linkRec.Body.Bytes(), &link)

	pixelRec := doReportReq(mux, http.MethodPost, "/api/pixels", `{"name":"M3 Pixel","slug":"m3-pixel"}`, aliceCookie, aliceCSRF, "")
	if pixelRec.Code != http.StatusCreated {
		t.Fatalf("create pixel failed: %d %s", pixelRec.Code, pixelRec.Body.String())
	}
	var pixel domain.Pixel
	_ = json.Unmarshal(pixelRec.Body.Bytes(), &pixel)

	boardRec := doReportReq(mux, http.MethodPost, "/api/boards", fmt.Sprintf(`{"type":"website","name":"M3 Board","parameters":{"websiteId":%q,"rows":[]}}`, site.ID), aliceCookie, aliceCSRF, "")
	if boardRec.Code != http.StatusCreated {
		t.Fatalf("create board failed: %d %s", boardRec.Code, boardRec.Body.String())
	}
	var board domain.Board
	_ = json.Unmarshal(boardRec.Body.Bytes(), &board)

	type shareTarget struct {
		slug     string
		body     string
		statsQS  string
		tokenStr string
	}
	targets := []shareTarget{
		{slug: "m3-sh-site", body: fmt.Sprintf(`{"slug":"m3-sh-site","name":"W Share","websiteId":%q}`, site.ID), statsQS: "period=24h"},
		{slug: "m3-sh-link", body: fmt.Sprintf(`{"slug":"m3-sh-link","name":"L Share","linkId":%q}`, link.ID), statsQS: "period=24h"},
		{slug: "m3-sh-pixel", body: fmt.Sprintf(`{"slug":"m3-sh-pixel","name":"P Share","pixelId":%q}`, pixel.ID), statsQS: "period=24h"},
		{slug: "m3-sh-board", body: fmt.Sprintf(`{"slug":"m3-sh-board","name":"B Share","boardId":%q}`, board.ID), statsQS: fmt.Sprintf("period=24h&targetId=%s", site.ID)},
	}
	for i := range targets {
		shRec := doReportReq(mux, http.MethodPost, "/api/share", targets[i].body, aliceCookie, aliceCSRF, "")
		if shRec.Code != http.StatusCreated {
			t.Fatalf("create share %s failed: %d %s", targets[i].slug, shRec.Code, shRec.Body.String())
		}
		targets[i].tokenStr = resolvePublicShareTokenHTTP(t, mux, targets[i].slug)
		okStat := doPublicShareReq(mux, "/api/share/"+targets[i].slug+"/stats?"+targets[i].statsQS, targets[i].tokenStr)
		if okStat.Code != http.StatusOK {
			t.Fatalf("expected 200 before owner deactivation for %s, got %d (%s)", targets[i].slug, okStat.Code, okStat.Body.String())
		}
	}

	// Deactivate Alice via admin API.
	deactRec := doReportReq(mux, http.MethodPatch, "/api/admin/users/"+aliceMe.ID.String(), `{"isActive":false}`, adminCookie, adminCSRF, "")
	if deactRec.Code != http.StatusOK {
		t.Fatalf("deactivate user failed: %d %s", deactRec.Code, deactRec.Body.String())
	}

	// Public /q/{slug} and /p/{slug} return 404.
	if qRec := doReportReq(mux, http.MethodGet, "/q/m3-link", "", nil, "", ""); qRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on GET /q/m3-link after owner deactivation, got %d (%s)", qRec.Code, qRec.Body.String())
	}
	if pRec := doReportReq(mux, http.MethodGet, "/p/m3-pixel", "", nil, "", ""); pRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on GET /p/m3-pixel after owner deactivation, got %d (%s)", pRec.Code, pRec.Body.String())
	}

	// All 4 share types return 404 on both GET /api/share/{slug} and GET /api/share/{slug}/stats.
	for _, tg := range targets {
		resRec := doReportReq(mux, http.MethodGet, "/api/share/"+tg.slug, "", nil, "", "")
		if resRec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 on GET /api/share/%s after owner deactivation, got %d (%s)", tg.slug, resRec.Code, resRec.Body.String())
		}
		statRec := doPublicShareReq(mux, "/api/share/"+tg.slug+"/stats?"+tg.statsQS, tg.tokenStr)
		if statRec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 on GET /api/share/%s/stats after owner deactivation, got %d (%s)", tg.slug, statRec.Code, statRec.Body.String())
		}
	}
}

func TestPhase6ViewOnlyAndTeamRoleRBAC(t *testing.T) {
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, _, _ := newTestMux(t, cfg, prov)

	loginUser := func(sub, username string, groups []string) (*http.Cookie, string, uuid.UUID) {
		cookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  sub,
			Username: username,
			Email:    username + "@example.com",
			Groups:   groups,
		}, "")
		csrf := fetchCSRFToken(t, mux, cookie)
		meRec := doReportReq(mux, http.MethodGet, "/api/me", "", cookie, "", "")
		if meRec.Code != http.StatusOK {
			t.Fatalf("GET /api/me (%s) failed: %d %s", username, meRec.Code, meRec.Body.String())
		}
		var me struct {
			ID uuid.UUID `json:"id"`
		}
		_ = json.Unmarshal(meRec.Body.Bytes(), &me)
		return cookie, csrf, me.ID
	}

	ownerCookie, ownerCSRF, _ := loginUser("sub-own-rbac", "ownrbac", []string{"fathom-users"})
	managerCookie, managerCSRF, managerID := loginUser("sub-mgr-rbac", "mgrrbac", []string{"fathom-users"})
	memberCookie, memberCSRF, memberID := loginUser("sub-mem-rbac", "memrbac", []string{"fathom-users"})
	viewerCookie, viewerCSRF, viewerID := loginUser("sub-view-rbac", "viewrbac", []string{"fathom-viewers"})

	teamRec := doReportReq(mux, http.MethodPost, "/api/teams", `{"name":"RBAC Team"}`, ownerCookie, ownerCSRF, "")
	if teamRec.Code != http.StatusCreated {
		t.Fatalf("create team failed: %d %s", teamRec.Code, teamRec.Body.String())
	}
	var team struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(teamRec.Body.Bytes(), &team)

	for _, m := range []struct {
		id   uuid.UUID
		role domain.TeamRole
	}{
		{managerID, domain.TeamRoleManager},
		{memberID, domain.TeamRoleMember},
		{viewerID, domain.TeamRoleManager}, // Even added as team manager, global view-only must remain read-only.
	} {
		addRec := doReportReq(mux, http.MethodPost, fmt.Sprintf("/api/teams/%s/users", team.ID), fmt.Sprintf(`{"userId":%q,"role":%q}`, m.id, m.role), ownerCookie, ownerCSRF, "")
		if addRec.Code != http.StatusCreated {
			t.Fatalf("add team member %s failed: %d %s", m.role, addRec.Code, addRec.Body.String())
		}
	}

	teamSiteRec := doReportReq(mux, http.MethodPost, "/api/websites", fmt.Sprintf(`{"name":"Team Site","domain":"team-rbac.example.com","teamId":%q}`, team.ID), ownerCookie, ownerCSRF, "")
	if teamSiteRec.Code != http.StatusCreated {
		t.Fatalf("create team website failed: %d %s", teamSiteRec.Code, teamSiteRec.Body.String())
	}
	var teamSite struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(teamSiteRec.Body.Bytes(), &teamSite)

	// M4: Global view-only user (even on team) gets 403 on all Phase 6 create/share endpoints.
	for _, tc := range []struct {
		name string
		path string
		body string
	}{
		{"personal link", "/api/links", `{"name":"V Link","url":"https://example.com"}`},
		{"team link", "/api/links", fmt.Sprintf(`{"name":"VT Link","url":"https://example.com","teamId":%q}`, team.ID)},
		{"personal pixel", "/api/pixels", `{"name":"V Pixel"}`},
		{"team pixel", "/api/pixels", fmt.Sprintf(`{"name":"VT Pixel","teamId":%q}`, team.ID)},
		{"personal board", "/api/boards", `{"name":"V Board","type":"mixed"}`},
		{"team board", "/api/boards", fmt.Sprintf(`{"name":"VT Board","type":"mixed","teamId":%q}`, team.ID)},
		{"POST /api/share", "/api/share", fmt.Sprintf(`{"slug":"v-sh-1","name":"V Share","websiteId":%q}`, teamSite.ID)},
		{"POST /api/websites/{id}/shares", fmt.Sprintf("/api/websites/%s/shares", teamSite.ID), `{"slug":"v-sh-2","name":"V Share 2"}`},
	} {
		rec := doReportReq(mux, http.MethodPost, tc.path, tc.body, viewerCookie, viewerCSRF, "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for global view-only on %s, got %d (%s)", tc.name, rec.Code, rec.Body.String())
		}
	}

	// S2: Plain team-member gets 403 on share create/update/delete; team-manager and team-owner succeed.
	memCreate := doReportReq(mux, http.MethodPost, "/api/share", fmt.Sprintf(`{"slug":"mem-nope","name":"Mem Nope","websiteId":%q}`, teamSite.ID), memberCookie, memberCSRF, "")
	if memCreate.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for team-member POST /api/share, got %d (%s)", memCreate.Code, memCreate.Body.String())
	}

	mgrCreate := doReportReq(mux, http.MethodPost, "/api/share", fmt.Sprintf(`{"slug":"mgr-ok","name":"Mgr Share","websiteId":%q}`, teamSite.ID), managerCookie, managerCSRF, "")
	if mgrCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 for team-manager POST /api/share, got %d (%s)", mgrCreate.Code, mgrCreate.Body.String())
	}
	var mgrShare domain.Share
	_ = json.Unmarshal(mgrCreate.Body.Bytes(), &mgrShare)

	memPatch := doReportReq(mux, http.MethodPatch, "/api/share/id/"+mgrShare.ID.String(), `{"name":"Mem Edit"}`, memberCookie, memberCSRF, "")
	if memPatch.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for team-member PATCH /api/share/id/{id}, got %d (%s)", memPatch.Code, memPatch.Body.String())
	}
	memDel := doReportReq(mux, http.MethodDelete, "/api/share/id/"+mgrShare.ID.String(), "", memberCookie, memberCSRF, "")
	if memDel.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for team-member DELETE /api/share/id/{id}, got %d (%s)", memDel.Code, memDel.Body.String())
	}

	mgrPatch := doReportReq(mux, http.MethodPatch, "/api/share/id/"+mgrShare.ID.String(), `{"name":"Mgr Edit"}`, managerCookie, managerCSRF, "")
	if mgrPatch.Code != http.StatusOK {
		t.Fatalf("expected 200 for team-manager PATCH /api/share/id/{id}, got %d (%s)", mgrPatch.Code, mgrPatch.Body.String())
	}
	mgrDel := doReportReq(mux, http.MethodDelete, "/api/share/id/"+mgrShare.ID.String(), "", managerCookie, managerCSRF, "")
	if mgrDel.Code != http.StatusOK {
		t.Fatalf("expected 200 for team-manager DELETE /api/share/id/{id}, got %d (%s)", mgrDel.Code, mgrDel.Body.String())
	}

	ownCreate := doReportReq(mux, http.MethodPost, "/api/share", fmt.Sprintf(`{"slug":"own-ok","name":"Owner Share","websiteId":%q}`, teamSite.ID), ownerCookie, ownerCSRF, "")
	if ownCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 for team-owner POST /api/share, got %d (%s)", ownCreate.Code, ownCreate.Body.String())
	}
	var ownShare domain.Share
	_ = json.Unmarshal(ownCreate.Body.Bytes(), &ownShare)
	if ownPatch := doReportReq(mux, http.MethodPatch, "/api/share/id/"+ownShare.ID.String(), `{"name":"Owner Edit"}`, ownerCookie, ownerCSRF, ""); ownPatch.Code != http.StatusOK {
		t.Fatalf("expected 200 for team-owner PATCH /api/share/id/{id}, got %d (%s)", ownPatch.Code, ownPatch.Body.String())
	}
	if ownDel := doReportReq(mux, http.MethodDelete, "/api/share/id/"+ownShare.ID.String(), "", ownerCookie, ownerCSRF, ""); ownDel.Code != http.StatusOK {
		t.Fatalf("expected 200 for team-owner DELETE /api/share/id/{id}, got %d (%s)", ownDel.Code, ownDel.Body.String())
	}
}

func TestPhase6RateLimitsAndEntityDedupe(t *testing.T) {
	fx := seedPhase6HTTPFixture(t)

	linkRec := doReportReq(fx.mux, http.MethodPost, "/api/links", `{"name":"RL Link","url":"https://example.com/rl","slug":"rl-link"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if linkRec.Code != http.StatusCreated {
		t.Fatalf("create link failed: %d %s", linkRec.Code, linkRec.Body.String())
	}
	var link domain.Link
	_ = json.Unmarshal(linkRec.Body.Bytes(), &link)

	pixelRec := doReportReq(fx.mux, http.MethodPost, "/api/pixels", `{"name":"RL Pixel","slug":"rl-pixel"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if pixelRec.Code != http.StatusCreated {
		t.Fatalf("create pixel failed: %d %s", pixelRec.Code, pixelRec.Body.String())
	}
	var pixel domain.Pixel
	_ = json.Unmarshal(pixelRec.Body.Bytes(), &pixel)

	shRec := doReportReq(fx.mux, http.MethodPost, "/api/share", fmt.Sprintf(`{"slug":"rl-share","name":"RL Share","websiteId":%q}`, fx.websiteID), fx.aliceCookie, fx.aliceCSRF, "")
	if shRec.Code != http.StatusCreated {
		t.Fatalf("create share failed: %d %s", shRec.Code, shRec.Body.String())
	}

	// S4: (visit_id, entity_id) dedupe on /q/{slug} and /p/{slug}.
	ua1 := "Mozilla/5.0 (X11; Linux x86_64) Chrome/124.0.0.0 Safari/537.36"
	ua2 := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Safari/605.1.15"
	sendHit := func(path, remoteAddr, ua string, wantCode int) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = remoteAddr
		req.Header.Set("User-Agent", ua)
		rec := httptest.NewRecorder()
		fx.mux.ServeHTTP(rec, req)
		if rec.Code != wantCode {
			t.Fatalf("GET %s from %s got %d, want %d", path, remoteAddr, rec.Code, wantCode)
		}
	}

	// Link dedupe: same IP+UA twice -> 1 event; different IP -> 2; different UA -> 3.
	sendHit("/q/rl-link", "198.51.100.20:1111", ua1, http.StatusFound)
	sendHit("/q/rl-link", "198.51.100.20:2222", ua1, http.StatusFound)
	assertLinkPV := func(want int64) {
		t.Helper()
		rec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("/api/links/%s/stats?period=24h", link.ID), "", fx.aliceCookie, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("link stats failed: %d %s", rec.Code, rec.Body.String())
		}
		var stats domain.StatsWithComparison
		_ = json.Unmarshal(rec.Body.Bytes(), &stats)
		if stats.Pageviews != want {
			t.Fatalf("expected link pageviews=%d, got %d", want, stats.Pageviews)
		}
	}
	assertLinkPV(1)
	sendHit("/q/rl-link", "198.51.100.21:1111", ua1, http.StatusFound)
	assertLinkPV(2)
	sendHit("/q/rl-link", "198.51.100.20:3333", ua2, http.StatusFound)
	assertLinkPV(3)

	// Pixel dedupe: same IP+UA twice -> 1 event; different IP -> 2; different UA -> 3.
	sendHit("/p/rl-pixel", "198.51.100.30:1111", ua1, http.StatusOK)
	sendHit("/p/rl-pixel", "198.51.100.30:2222", ua1, http.StatusOK)
	assertPixelPV := func(want int64) {
		t.Helper()
		rec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("/api/pixels/%s/stats?period=24h", pixel.ID), "", fx.aliceCookie, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("pixel stats failed: %d %s", rec.Code, rec.Body.String())
		}
		var stats domain.StatsWithComparison
		_ = json.Unmarshal(rec.Body.Bytes(), &stats)
		if stats.Pageviews != want {
			t.Fatalf("expected pixel pageviews=%d, got %d", want, stats.Pageviews)
		}
	}
	assertPixelPV(1)
	sendHit("/p/rl-pixel", "198.51.100.31:1111", ua1, http.StatusOK)
	assertPixelPV(2)
	sendHit("/p/rl-pixel", "198.51.100.30:3333", ua2, http.StatusOK)
	assertPixelPV(3)

	// M5: Rate limits (429 + Retry-After: 60) using dedicated per-route RemoteAddr IPs.
	for _, tc := range []struct {
		path       string
		remoteAddr string
		okStatus   int
	}{
		{"/api/share/rl-share", "198.51.100.10:1234", http.StatusOK},
		{"/q/rl-link", "198.51.100.11:1234", http.StatusFound},
		{"/p/rl-pixel", "198.51.100.12:1234", http.StatusOK},
	} {
		hit429 := false
		for i := 0; i < 150; i++ {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.RemoteAddr = tc.remoteAddr
			rec := httptest.NewRecorder()
			fx.mux.ServeHTTP(rec, req)
			if rec.Code == http.StatusTooManyRequests {
				if i < 120 {
					t.Fatalf("%s rate-limited too early on request %d", tc.path, i)
				}
				if ra := rec.Header().Get("Retry-After"); ra != "60" {
					t.Fatalf("expected Retry-After: 60 on %s, got %q", tc.path, ra)
				}
				hit429 = true
				break
			}
			if rec.Code != tc.okStatus {
				t.Fatalf("expected %d before rate limit on %s, got %d (%s)", tc.okStatus, tc.path, rec.Code, rec.Body.String())
			}
		}
		if !hit429 {
			t.Fatalf("expected 429 rate limit on %s after exhausting burst", tc.path)
		}
	}
}

func TestPhase6StrictJSONCapsAndSecurityGuards(t *testing.T) {
	fx := seedPhase6HTTPFixture(t)

	// S7: Strict JSON decoding (unknown field, trailing JSON, teamId immutable on PATCH).
	linkRec := doReportReq(fx.mux, http.MethodPost, "/api/links", `{"name":"Strict Link","url":"https://example.com/strict"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if linkRec.Code != http.StatusCreated {
		t.Fatalf("create link failed: %d %s", linkRec.Code, linkRec.Body.String())
	}
	var link domain.Link
	_ = json.Unmarshal(linkRec.Body.Bytes(), &link)

	pixelRec := doReportReq(fx.mux, http.MethodPost, "/api/pixels", `{"name":"Strict Pixel"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if pixelRec.Code != http.StatusCreated {
		t.Fatalf("create pixel failed: %d %s", pixelRec.Code, pixelRec.Body.String())
	}
	var pixel domain.Pixel
	_ = json.Unmarshal(pixelRec.Body.Bytes(), &pixel)

	boardRec := doReportReq(fx.mux, http.MethodPost, "/api/boards", `{"name":"Strict Board","type":"mixed"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if boardRec.Code != http.StatusCreated {
		t.Fatalf("create board failed: %d %s", boardRec.Code, boardRec.Body.String())
	}
	var board domain.Board
	_ = json.Unmarshal(boardRec.Body.Bytes(), &board)

	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"unknown field POST /api/boards", http.MethodPost, "/api/boards", `{"name":"Bad","type":"mixed","unknownField":true}`},
		{"trailing JSON POST /api/boards", http.MethodPost, "/api/boards", `{"name":"Bad","type":"mixed"}{"extra":1}`},
		{"teamId on PATCH /api/boards/{id}", http.MethodPatch, "/api/boards/" + board.ID.String(), fmt.Sprintf(`{"teamId":%q}`, fx.teamID)},
		{"teamId on PATCH /api/links/{id}", http.MethodPatch, "/api/links/" + link.ID.String(), fmt.Sprintf(`{"teamId":%q}`, fx.teamID)},
		{"teamId on PATCH /api/pixels/{id}", http.MethodPatch, "/api/pixels/" + pixel.ID.String(), fmt.Sprintf(`{"teamId":%q}`, fx.teamID)},
	} {
		rec := doReportReq(fx.mux, tc.method, tc.path, tc.body, fx.aliceCookie, fx.aliceCSRF, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d (%s)", tc.name, rec.Code, rec.Body.String())
		}
	}

	// Board shape caps: >50 rows and >100 components return 400.
	rows51 := make([]domain.BoardRow, 51)
	for i := range rows51 {
		rows51[i] = domain.BoardRow{ID: fmt.Sprintf("r%d", i)}
	}
	body51Rows, _ := json.Marshal(map[string]any{
		"name":       "Too Many Rows",
		"type":       "mixed",
		"parameters": domain.BoardParameters{Rows: rows51},
	})
	if rec := doReportReq(fx.mux, http.MethodPost, "/api/boards", string(body51Rows), fx.aliceCookie, fx.aliceCSRF, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for 51 board rows, got %d (%s)", rec.Code, rec.Body.String())
	}

	rows101Comp := make([]domain.BoardRow, 10)
	for r := range rows101Comp {
		cols := make([]domain.BoardColumn, 11)
		for c := range cols {
			cols[c] = domain.BoardColumn{
				ID:        fmt.Sprintf("c%d_%d", r, c),
				Component: &domain.BoardComponent{Type: "text", Title: "x"},
			}
		}
		rows101Comp[r] = domain.BoardRow{ID: fmt.Sprintf("r%d", r), Columns: cols}
	}
	body110Comp, _ := json.Marshal(map[string]any{
		"name":       "Too Many Components",
		"type":       "mixed",
		"parameters": domain.BoardParameters{Rows: rows101Comp},
	})
	if rec := doReportReq(fx.mux, http.MethodPost, "/api/boards", string(body110Comp), fx.aliceCookie, fx.aliceCSRF, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for 110 board components, got %d (%s)", rec.Code, rec.Body.String())
	}

	// S21: API-key Bearer auth bypasses CSRF checks on mutating Phase 6 routes (no CSRF header or cookie).
	for _, tc := range []struct {
		name string
		path string
		body string
	}{
		{"POST /api/links", "/api/links", `{"name":"API Key Link","url":"https://example.com/ak","slug":"ak-link"}`},
		{"POST /api/pixels", "/api/pixels", `{"name":"API Key Pixel","slug":"ak-pixel"}`},
		{"POST /api/boards", "/api/boards", `{"name":"API Key Board","type":"mixed"}`},
		{"POST /api/share", "/api/share", fmt.Sprintf(`{"slug":"ak-share","name":"API Key Share","websiteId":%q}`, fx.websiteID)},
	} {
		rec := doReportReq(fx.mux, http.MethodPost, tc.path, tc.body, nil, "", fx.aliceAPIKey)
		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201 for API-key %s without CSRF, got %d (%s)", tc.name, rec.Code, rec.Body.String())
		}
	}

	// S21: Cross-tenant IDOR on POST /api/share and POST /api/boards/{id}/clone returns 404.
	for _, tc := range []struct {
		name string
		path string
		body string
	}{
		{"share Alice website", "/api/share", fmt.Sprintf(`{"slug":"idor-w","name":"IDOR","websiteId":%q}`, fx.websiteID)},
		{"share Alice link", "/api/share", fmt.Sprintf(`{"slug":"idor-l","name":"IDOR","linkId":%q}`, link.ID)},
		{"share Alice pixel", "/api/share", fmt.Sprintf(`{"slug":"idor-p","name":"IDOR","pixelId":%q}`, pixel.ID)},
		{"share Alice board", "/api/share", fmt.Sprintf(`{"slug":"idor-b","name":"IDOR","boardId":%q}`, board.ID)},
		{"clone Alice board", fmt.Sprintf("/api/boards/%s/clone", board.ID), `{"name":"Stolen"}`},
	} {
		rec := doReportReq(fx.mux, http.MethodPost, tc.path, tc.body, fx.bobCookie, fx.bobCSRF, "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for Bob IDOR %s, got %d (%s)", tc.name, rec.Code, rec.Body.String())
		}
	}

	// S21: Open-redirect payload table via POST /api/links -> 400.
	for _, badURL := range []string{
		"//evil.com",
		`\\evil.com`,
		"JaVaScRiPt:alert(1)",
		"https://good.com@evil.com",
		"https://example.com/\r\nLocation: https://evil.com",
	} {
		payload, _ := json.Marshal(map[string]string{
			"name": "Open Redirect",
			"url":  badURL,
			"slug": "or-" + uuid.NewString()[:6],
		})
		rec := doReportReq(fx.mux, http.MethodPost, "/api/links", string(payload), fx.aliceCookie, fx.aliceCSRF, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for open-redirect URL %q, got %d (%s)", badURL, rec.Code, rec.Body.String())
		}
	}

	// S21: DST America/New_York bucket test on /api/links/{id}/pageviews.
	dstLinkRec := doReportReq(fx.mux, http.MethodPost, "/api/links", `{"name":"DST Link","url":"https://example.com/dst","slug":"dst-link"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if dstLinkRec.Code != http.StatusCreated {
		t.Fatalf("create DST link failed: %d %s", dstLinkRec.Code, dstLinkRec.Body.String())
	}
	var dstLink domain.Link
	_ = json.Unmarshal(dstLinkRec.Body.Bytes(), &dstLink)

	// Spring-forward 2026-03-08 (EST -> EDT at 02:00 local / 07:00 UTC):
	// - 2026-03-08T04:30:00Z = 2026-03-07 23:30 EST -> 2026-03-07
	// - 2026-03-08T05:30:00Z = 2026-03-08 00:30 EST -> 2026-03-08
	// - 2026-03-09T03:30:00Z = 2026-03-08 23:30 EDT -> 2026-03-08 (DST shifted to UTC-4!)
	// - 2026-03-09T04:30:00Z = 2026-03-09 00:30 EDT -> 2026-03-09
	// Fall-back 2026-11-01 (EDT -> EST at 02:00 local / 06:00 UTC):
	// - 2026-11-01T05:30:00Z = 2026-11-01 01:30 EDT -> 2026-11-01T01:00:00Z
	// - 2026-11-01T06:30:00Z = 2026-11-01 01:30 EST -> 2026-11-01T01:00:00Z
	for _, ts := range []time.Time{
		time.Date(2026, 3, 8, 4, 30, 0, 0, time.UTC),
		time.Date(2026, 3, 8, 5, 30, 0, 0, time.UTC),
		time.Date(2026, 3, 9, 3, 30, 0, 0, time.UTC),
		time.Date(2026, 3, 9, 4, 30, 0, 0, time.UTC),
		time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC),
		time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC),
	} {
		if err := fx.st.RecordLinkEvent(context.Background(), domain.EntityHitEnvelope{
			EventID:   uuid.New(),
			EntityID:  dstLink.ID,
			SessionID: uuid.New(),
			VisitID:   uuid.New(),
			CreatedAt: ts,
		}); err != nil {
			t.Fatalf("RecordLinkEvent(%s) failed: %v", ts, err)
		}
	}

	springRec := doReportReq(
		fx.mux,
		http.MethodGet,
		fmt.Sprintf("/api/links/%s/pageviews?startDate=2026-03-07&endDate=2026-03-09&unit=day&timezone=America/New_York", dstLink.ID),
		"",
		fx.aliceCookie,
		"",
		"",
	)
	if springRec.Code != http.StatusOK {
		t.Fatalf("spring-forward pageviews failed: %d %s", springRec.Code, springRec.Body.String())
	}
	var springSeries domain.PageviewsSeries
	if err := json.Unmarshal(springRec.Body.Bytes(), &springSeries); err != nil {
		t.Fatalf("unmarshal spring-forward series failed: %v", err)
	}
	if len(springSeries.Pageviews) != 3 ||
		springSeries.Pageviews[0] != (domain.SeriesPoint{X: "2026-03-07T00:00:00Z", Y: 1}) ||
		springSeries.Pageviews[1] != (domain.SeriesPoint{X: "2026-03-08T00:00:00Z", Y: 2}) ||
		springSeries.Pageviews[2] != (domain.SeriesPoint{X: "2026-03-09T00:00:00Z", Y: 1}) {
		t.Fatalf("unexpected spring-forward America/New_York buckets: %+v", springSeries.Pageviews)
	}

	// Fall-back hour bucketing: 2026-11-01 00:00 EDT (04:00Z) .. 03:00 EST (08:00Z) -> 4 deduplicated hour buckets.
	fallStart := time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC).UnixMilli()
	fallEnd := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC).UnixMilli()
	fallRec := doReportReq(
		fx.mux,
		http.MethodGet,
		fmt.Sprintf("/api/links/%s/pageviews?startAt=%d&endAt=%d&unit=hour&timezone=America/New_York", dstLink.ID, fallStart, fallEnd),
		"",
		fx.aliceCookie,
		"",
		"",
	)
	if fallRec.Code != http.StatusOK {
		t.Fatalf("fall-back pageviews failed: %d %s", fallRec.Code, fallRec.Body.String())
	}
	var fallSeries domain.PageviewsSeries
	if err := json.Unmarshal(fallRec.Body.Bytes(), &fallSeries); err != nil {
		t.Fatalf("unmarshal fall-back series failed: %v", err)
	}
	if len(fallSeries.Pageviews) != 4 ||
		fallSeries.Pageviews[0] != (domain.SeriesPoint{X: "2026-11-01T00:00:00Z", Y: 0}) ||
		fallSeries.Pageviews[1] != (domain.SeriesPoint{X: "2026-11-01T01:00:00Z", Y: 2}) ||
		fallSeries.Pageviews[2] != (domain.SeriesPoint{X: "2026-11-01T02:00:00Z", Y: 0}) ||
		fallSeries.Pageviews[3] != (domain.SeriesPoint{X: "2026-11-01T03:00:00Z", Y: 0}) {
		t.Fatalf("unexpected fall-back America/New_York hour buckets: %+v", fallSeries.Pageviews)
	}
}

func TestPhase6ProxyAwareRateLimitsAndBotShortCircuit(t *testing.T) {
	cfg := testConfig()
	cfg.TrustedProxies = []string{"10.0.0.0/8"}
	cfg.ClientIPHeader = "CF-Connecting-IP"
	fx := seedPhase6HTTPFixtureWithConfig(t, cfg)

	linkRec := doReportReq(fx.mux, http.MethodPost, "/api/links", `{"name":"Proxy RL Link","url":"https://example.com/proxy-rl","slug":"proxy-rl-link"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if linkRec.Code != http.StatusCreated {
		t.Fatalf("create link failed: %d %s", linkRec.Code, linkRec.Body.String())
	}
	pixelRec := doReportReq(fx.mux, http.MethodPost, "/api/pixels", `{"name":"Proxy RL Pixel","slug":"proxy-rl-pixel"}`, fx.aliceCookie, fx.aliceCSRF, "")
	if pixelRec.Code != http.StatusCreated {
		t.Fatalf("create pixel failed: %d %s", pixelRec.Code, pixelRec.Body.String())
	}
	shRec := doReportReq(fx.mux, http.MethodPost, "/api/share", fmt.Sprintf(`{"slug":"proxy-rl-share","name":"Proxy RL Share","websiteId":%q}`, fx.websiteID), fx.aliceCookie, fx.aliceCSRF, "")
	if shRec.Code != http.StatusCreated {
		t.Fatalf("create share failed: %d %s", shRec.Code, shRec.Body.String())
	}

	// Bot hit on nonexistent pixel slug is short-circuited before DB lookup and still serves 200 43-byte GIF.
	botPixelReq := httptest.NewRequest(http.MethodGet, "/p/nonexistent-bot-slug", nil)
	botPixelReq.RemoteAddr = "198.51.100.77:1234"
	botPixelReq.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)")
	botPixelRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(botPixelRec, botPixelReq)
	if botPixelRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for bot on /p/nonexistent-bot-slug, got %d (%s)", botPixelRec.Code, botPixelRec.Body.String())
	}
	if len(botPixelRec.Body.Bytes()) != 43 || !bytes.HasPrefix(botPixelRec.Body.Bytes(), []byte("GIF89a")) {
		t.Fatalf("expected 43-byte GIF89a for bot on /p/nonexistent-bot-slug, got len=%d", len(botPixelRec.Body.Bytes()))
	}

	routes := []struct {
		path           string
		okStatus       int
		proxyClientA   string
		proxyClientB   string
		untrustedHostA string
	}{
		{"/api/share/proxy-rl-share", http.StatusOK, "198.51.100.10", "198.51.100.11", "203.0.113.50:9999"},
		{"/q/proxy-rl-link", http.StatusFound, "198.51.100.20", "198.51.100.21", "203.0.113.51:9999"},
		{"/p/proxy-rl-pixel", http.StatusOK, "198.51.100.30", "198.51.100.31", "203.0.113.52:9999"},
	}

	// 1. Two different client IPs behind a trusted proxy (X-Forwarded-For) get separate buckets.
	for _, tc := range routes {
		hit429 := false
		for i := 0; i < 150; i++ {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.RemoteAddr = "10.0.0.5:4321"
			req.Header.Set("X-Forwarded-For", tc.proxyClientA+", 10.0.0.2")
			rec := httptest.NewRecorder()
			fx.mux.ServeHTTP(rec, req)
			if rec.Code == http.StatusTooManyRequests {
				if i < 120 {
					t.Fatalf("%s (trusted proxy client A) rate-limited too early at %d", tc.path, i)
				}
				hit429 = true
				break
			}
			if rec.Code != tc.okStatus {
				t.Fatalf("%s (trusted proxy client A) got %d, want %d (%s)", tc.path, rec.Code, tc.okStatus, rec.Body.String())
			}
		}
		if !hit429 {
			t.Fatalf("%s expected 429 for trusted proxy client A after exhausting burst", tc.path)
		}

		// Client B behind the same trusted proxy still succeeds.
		reqB := httptest.NewRequest(http.MethodGet, tc.path, nil)
		reqB.RemoteAddr = "10.0.0.5:4321"
		reqB.Header.Set("X-Forwarded-For", tc.proxyClientB+", 10.0.0.2")
		recB := httptest.NewRecorder()
		fx.mux.ServeHTTP(recB, reqB)
		if recB.Code != tc.okStatus {
			t.Fatalf("%s (trusted proxy client B) expected %d, got %d (%s)", tc.path, tc.okStatus, recB.Code, recB.Body.String())
		}
	}

	// 2. Untrusted direct caller spoofing CF-Connecting-IP and X-Forwarded-For is rate-limited on its real RemoteAddr.
	for _, tc := range routes {
		hit429 := false
		for i := 0; i < 150; i++ {
			spoofIP := fmt.Sprintf("198.51.101.%d", (i%200)+1)
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.RemoteAddr = tc.untrustedHostA
			req.Header.Set("CF-Connecting-IP", spoofIP)
			req.Header.Set("X-Forwarded-For", spoofIP)
			rec := httptest.NewRecorder()
			fx.mux.ServeHTTP(rec, req)
			if rec.Code == http.StatusTooManyRequests {
				if i < 120 {
					t.Fatalf("%s (untrusted spoof) rate-limited too early at %d", tc.path, i)
				}
				hit429 = true
				break
			}
			if rec.Code != tc.okStatus {
				t.Fatalf("%s (untrusted spoof) got %d, want %d (%s)", tc.path, rec.Code, tc.okStatus, rec.Body.String())
			}
		}
		if !hit429 {
			t.Fatalf("%s expected 429 for untrusted direct caller despite spoofed headers", tc.path)
		}
	}
}
