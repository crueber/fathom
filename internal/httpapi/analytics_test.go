package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func TestParseAnalyticsFilterAndPagination(t *testing.T) {
	websiteID := uuid.New()
	segID := uuid.New()
	cohID := uuid.New()

	t.Run("parses startAt/endAt epoch ms, column filters, property filters, and options", func(t *testing.T) {
		rawURL := fmt.Sprintf(
			"/api/websites/%s/stats?timezone=US/Eastern&startAt=1777593600000&endAt=1777680000000&unit=hour&compare=prev&match=any&excludeBounce=true&segment=%s&cohort=%s&search=pricing&limit=9000&offset=10&browser1=Chrome&path2=sw./docs&referrer=nc.spam&tag=s.&epf0=1.eq.user%%2Eplan.pro&spf1=2.gte.score.42",
			websiteID, segID, cohID,
		)
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		f, err := parseAnalyticsFilter(req, websiteID, true)
		if err != nil {
			t.Fatalf("parseAnalyticsFilter failed: %v", err)
		}

		if f.WebsiteID != websiteID {
			t.Fatalf("unexpected WebsiteID: %v", f.WebsiteID)
		}
		if f.Timezone != "America/New_York" {
			t.Fatalf("expected canonical timezone America/New_York, got %q", f.Timezone)
		}
		if f.StartAt.UnixMilli() != 1777593600000 || f.EndAt.UnixMilli() != 1777680000000 {
			t.Fatalf("unexpected StartAt/EndAt: %v .. %v", f.StartAt, f.EndAt)
		}
		if f.Unit != "hour" || f.Compare != "prev" || f.Match != "any" || !f.ExcludeBounce {
			t.Fatalf("unexpected filter flags: %+v", f)
		}
		if f.SegmentID == nil || *f.SegmentID != segID {
			t.Fatalf("unexpected SegmentID: %v", f.SegmentID)
		}
		if f.CohortID == nil || *f.CohortID != cohID {
			t.Fatalf("unexpected CohortID: %v", f.CohortID)
		}
		if f.Search != "pricing" || f.Limit != 5000 || f.Offset != 10 {
			t.Fatalf("unexpected search/limit/offset: %q %d %d", f.Search, f.Limit, f.Offset)
		}
		if len(f.Predicates) != 4 {
			t.Fatalf("expected 4 predicates, got %d: %+v", len(f.Predicates), f.Predicates)
		}
		wantPreds := []store.FilterPredicate{
			{Field: "browser", Operator: store.OpEq, Value: "Chrome"},
			{Field: "path", Operator: store.OpStartsWith, Value: "/docs"},
			{Field: "referrer", Operator: store.OpNotContains, Value: "spam"},
			{Field: "tag", Operator: store.OpSet, Value: ""},
		}
		for i, want := range wantPreds {
			if f.Predicates[i] != want {
				t.Fatalf("predicate[%d] = %+v, want %+v", i, f.Predicates[i], want)
			}
		}

		if len(f.PropertyFilters) != 2 {
			t.Fatalf("expected 2 property filters, got %d: %+v", len(f.PropertyFilters), f.PropertyFilters)
		}
		if f.PropertyFilters[0] != (store.PropertyFilterPredicate{
			Scope:    "event",
			Key:      "user.plan",
			DataType: store.DataTypeString,
			Operator: store.OpEq,
			Value:    "pro",
		}) {
			t.Fatalf("unexpected epf0: %+v", f.PropertyFilters[0])
		}
		if f.PropertyFilters[1] != (store.PropertyFilterPredicate{
			Scope:    "session",
			Key:      "score",
			DataType: store.DataTypeNumber,
			Operator: store.OpGTE,
			Value:    "42",
		}) {
			t.Fatalf("unexpected spf1: %+v", f.PropertyFilters[1])
		}
	})

	t.Run("parses startDate/endDate, period, and optional date range", func(t *testing.T) {
		reqDate := httptest.NewRequest(http.MethodGet, "/?startDate=2026-05-01&endDate=2026-05-02&timezone=UTC", nil)
		fDate, err := parseAnalyticsFilter(reqDate, websiteID, true)
		if err != nil {
			t.Fatalf("startDate/endDate failed: %v", err)
		}
		if fDate.Limit != 500 {
			t.Fatalf("expected default limit 500, got %d", fDate.Limit)
		}
		if fDate.StartAt.Format(time.RFC3339) != "2026-05-01T00:00:00Z" {
			t.Fatalf("unexpected StartAt: %v", fDate.StartAt)
		}
		if fDate.EndAt.Format("2006-01-02T15:04:05") != "2026-05-02T23:59:59" {
			t.Fatalf("unexpected EndAt: %v", fDate.EndAt)
		}

		reqPeriod := httptest.NewRequest(http.MethodGet, "/?period=7d", nil)
		fPeriod, err := parseAnalyticsFilter(reqPeriod, websiteID, true)
		if err != nil {
			t.Fatalf("period=7d failed: %v", err)
		}
		if fPeriod.EndAt.Sub(fPeriod.StartAt) < 6*24*time.Hour {
			t.Fatalf("unexpected 7d range: %v .. %v", fPeriod.StartAt, fPeriod.EndAt)
		}

		reqDefault := httptest.NewRequest(http.MethodGet, "/", nil)
		fDef, err := parseAnalyticsFilter(reqDefault, websiteID, false)
		if err != nil {
			t.Fatalf("requireDateRange=false failed: %v", err)
		}
		diff := fDef.EndAt.Sub(fDef.StartAt)
		if diff < 23*time.Hour || diff > 25*time.Hour {
			t.Fatalf("expected ~24h default range, got %v", diff)
		}
	})

	t.Run("rejects invalid filter inputs with ErrValidation", func(t *testing.T) {
		badURLs := []struct {
			name    string
			url     string
			reqDate bool
		}{
			{"missing required dates", "/", true},
			{"period combined with startAt", "/?period=24h&startAt=1777593600000&endAt=1777680000000", true},
			{"period combined with startDate", "/?period=24h&startDate=2026-05-01&endDate=2026-05-02", true},
			{"reversed range", "/?startAt=1777680000000&endAt=1777593600000", true},
			{"unknown timezone", "/?period=24h&timezone=Mars/Olympus", true},
			{"local timezone", "/?period=24h&timezone=Local", true},
			{"invalid period", "/?period=999y", true},
			{"invalid unit", "/?period=24h&unit=week", true},
			{"invalid compare", "/?period=24h&compare=next", true},
			{"invalid match", "/?period=24h&match=none", true},
			{"invalid segment uuid", "/?period=24h&segment=not-a-uuid", true},
			{"invalid cohort uuid", "/?period=24h&cohort=not-a-uuid", true},
			{"invalid limit", "/?period=24h&limit=0", true},
			{"invalid offset", "/?period=24h&offset=-1", true},
			{"offset exceeds max", "/?period=24h&offset=10000001", true},
			{"unknown column operator", "/?period=24h&browser=gt.Chrome", true},
			{"invalid column regex", "/?period=24h&path=re.[bad", true},
			{"invalid column nre regex", "/?period=24h&path=nre.[bad", true},
			{"empty column regex", "/?period=24h&path=re.", true},
			{"too long column regex", "/?period=24h&path=re." + strings.Repeat("a", 257), true},
			{"invalid eventType operator", "/?period=24h&eventType=c.1", true},
			{"non-integer eventType", "/?period=24h&eventType=abc", true},
			{"zero eventType", "/?period=24h&eventType=0", true},
			{"negative eventType", "/?period=24h&eventType=eq.-1", true},
			{"bad epf format", "/?period=24h&epf0=1.eq.onlythree", true},
			{"bad epf dataType", "/?period=24h&epf0=9.eq.key.val", true},
			{"bad epf operator", "/?period=24h&epf0=1.gt.key.val", true},
			{"bad epf string regex", "/?period=24h&epf0=1.re.plan.[bad", true},
			{"too long epf string regex", "/?period=24h&epf0=1.nre.plan." + strings.Repeat("a", 257), true},
			{"bad epf number value", "/?period=24h&epf0=2.gte.score.notanumber", true},
			{"bad epf date value", "/?period=24h&epf0=4.eq.created.not-a-date", true},
			{"empty epf array value", "/?period=24h&epf0=5.c.tags.", true},
		}
		for _, tc := range badURLs {
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			if _, err := parseAnalyticsFilter(req, websiteID, tc.reqDate); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("%s: expected ErrValidation, got %v", tc.name, err)
			}
		}

		goodURLs := []string{
			"/?period=24h&path=re.^/docs&eventType=1",
			"/?period=24h&eventType=neq.1,2",
			"/?period=24h&offset=10000000",
			"/?period=24h&epf0=4.eq.created.2026-05-01&spf1=4.af.seen.2026-05-01T12:00:00Z&epf2=5.c.tags.vip",
		}
		for _, good := range goodURLs {
			req := httptest.NewRequest(http.MethodGet, good, nil)
			if _, err := parseAnalyticsFilter(req, websiteID, true); err != nil {
				t.Fatalf("expected valid filter %s, got %v", good, err)
			}
		}
	})

	t.Run("parsePagination defaults and bounds", func(t *testing.T) {
		p, ps, err := parsePagination(httptest.NewRequest(http.MethodGet, "/", nil))
		if err != nil || p != 1 || ps != 20 {
			t.Fatalf("unexpected defaults: p=%d ps=%d err=%v", p, ps, err)
		}
		p, ps, err = parsePagination(httptest.NewRequest(http.MethodGet, "/?page=3&pageSize=100", nil))
		if err != nil || p != 3 || ps != 100 {
			t.Fatalf("unexpected bounds: p=%d ps=%d err=%v", p, ps, err)
		}
		p, ps, err = parsePagination(httptest.NewRequest(http.MethodGet, "/?page=100000", nil))
		if err != nil || p != 100000 || ps != 20 {
			t.Fatalf("unexpected maxPage bound: p=%d ps=%d err=%v", p, ps, err)
		}
		for _, bad := range []string{"/?page=0", "/?page=-2", "/?page=100001", "/?page=999999999", "/?pageSize=0", "/?pageSize=101", "/?page=abc"} {
			if _, _, err := parsePagination(httptest.NewRequest(http.MethodGet, bad, nil)); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("expected ErrValidation for %s, got %v", bad, err)
			}
		}
	})
}

func seedAnalyticsHTTPFixture(t *testing.T) (
	mux *http.ServeMux,
	st *service.MemStore,
	aliceCookie *http.Cookie,
	aliceCSRF string,
	aliceAPIKey string,
	bobCookie *http.Cookie,
	viewerCookie *http.Cookie,
	websiteID uuid.UUID,
) {
	t.Helper()
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, _, st = newTestMux(t, cfg, prov)

	aliceCookie, _ = loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-alice",
		Username: "alice",
		Email:    "alice@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	aliceCSRF = fetchCSRFToken(t, mux, aliceCookie)

	// Create API key for Alice
	keyReq := httptest.NewRequest(http.MethodPost, "/api/me/api-keys", strings.NewReader(`{"name":"Analytics Key"}`))
	keyReq.Header.Set("Content-Type", "application/json")
	keyReq.Header.Set("X-CSRF-Token", aliceCSRF)
	keyReq.AddCookie(aliceCookie)
	keyRec := httptest.NewRecorder()
	mux.ServeHTTP(keyRec, keyReq)
	if keyRec.Code != http.StatusCreated {
		t.Fatalf("create API key failed: %d %s", keyRec.Code, keyRec.Body.String())
	}
	var keyResp struct {
		RawKey string `json:"rawKey"`
	}
	_ = json.Unmarshal(keyRec.Body.Bytes(), &keyResp)
	aliceAPIKey = keyResp.RawKey

	// Create a team owned by Alice with a team-view-only viewer user, and a team website
	teamReq := httptest.NewRequest(http.MethodPost, "/api/teams", strings.NewReader(`{"name":"Core Team"}`))
	teamReq.Header.Set("Content-Type", "application/json")
	teamReq.Header.Set("X-CSRF-Token", aliceCSRF)
	teamReq.AddCookie(aliceCookie)
	teamRec := httptest.NewRecorder()
	mux.ServeHTTP(teamRec, teamReq)
	if teamRec.Code != http.StatusCreated {
		t.Fatalf("create team failed: %d %s", teamRec.Code, teamRec.Body.String())
	}
	var teamResp struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(teamRec.Body.Bytes(), &teamResp)

	siteBody := strings.NewReader(fmt.Sprintf(`{"name":"Docs","domain":"docs.example.com","teamId":%q}`, teamResp.ID))
	siteReq := httptest.NewRequest(http.MethodPost, "/api/websites", siteBody)
	siteReq.Header.Set("Content-Type", "application/json")
	siteReq.Header.Set("X-CSRF-Token", aliceCSRF)
	siteReq.AddCookie(aliceCookie)
	siteRec := httptest.NewRecorder()
	mux.ServeHTTP(siteRec, siteReq)
	if siteRec.Code != http.StatusCreated {
		t.Fatalf("create website failed: %d %s", siteRec.Code, siteRec.Body.String())
	}
	var siteResp struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(siteRec.Body.Bytes(), &siteResp)
	websiteID = siteResp.ID

	// Bob (unrelated user)
	bobCookie, _ = loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-bob",
		Username: "bob",
		Email:    "bob@example.com",
		Groups:   []string{"fathom-users"},
	}, "")

	// Viewer (global view-only + team-view-only member of Alice's team)
	viewerCookie, _ = loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-viewer",
		Username: "viewer",
		Email:    "viewer@example.com",
		Groups:   []string{"fathom-viewers"},
	}, "")
	viewerUser, err := st.GetUserByUsername(context.Background(), "viewer")
	if err != nil {
		t.Fatalf("lookup viewer user: %v", err)
	}
	addMemberReq := httptest.NewRequest(
		http.MethodPost,
		fmt.Sprintf("/api/teams/%s/users", teamResp.ID),
		strings.NewReader(fmt.Sprintf(`{"userId":%q,"role":"team-view-only"}`, viewerUser.ID)),
	)
	addMemberReq.Header.Set("Content-Type", "application/json")
	addMemberReq.Header.Set("X-CSRF-Token", aliceCSRF)
	addMemberReq.AddCookie(aliceCookie)
	addMemberRec := httptest.NewRecorder()
	mux.ServeHTTP(addMemberRec, addMemberReq)
	if addMemberRec.Code != http.StatusCreated {
		t.Fatalf("add viewer to team failed: %d %s", addMemberRec.Code, addMemberRec.Body.String())
	}

	// Seed analytics events in the last 15 minutes so realtime, active, and period=24h all see data
	now := time.Now().UTC()
	sess1 := uuid.New()
	visit1 := uuid.New()
	sess2 := uuid.New()
	visit2 := uuid.New()
	err = st.IngestEvents(context.Background(), []store.EventEnvelope{
		{
			EventID:        uuid.New(),
			WebsiteID:      websiteID,
			SessionID:      sess1,
			VisitID:        visit1,
			EventType:      1,
			URLPath:        "/pricing",
			PageTitle:      "Pricing",
			Hostname:       "docs.example.com",
			ReferrerDomain: "google.com",
			Browser:        "Chrome",
			OS:             "Linux",
			Device:         "desktop",
			Country:        "US",
			CreatedAt:      now.Add(-3 * time.Minute),
		},
		{
			EventID:   uuid.New(),
			WebsiteID: websiteID,
			SessionID: sess1,
			VisitID:   visit1,
			EventType: 1,
			URLPath:   "/docs",
			PageTitle: "Docs",
			Hostname:  "docs.example.com",
			Browser:   "Chrome",
			OS:        "Linux",
			Device:    "desktop",
			Country:   "US",
			CreatedAt: now.Add(-2 * time.Minute),
		},
		{
			EventID:   uuid.New(),
			WebsiteID: websiteID,
			SessionID: sess2,
			VisitID:   visit2,
			EventType: 2,
			EventName: "signup",
			URLPath:   "/pricing",
			Hostname:  "docs.example.com",
			Browser:   "Firefox",
			OS:        "macOS",
			Device:    "laptop",
			Country:   "DE",
			Properties: []store.DataProperty{
				{Key: "user.plan", DataType: store.DataTypeString, StringValue: strPtr("pro")},
			},
			CreatedAt: now.Add(-1 * time.Minute),
		},
	})
	if err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	return mux, st, aliceCookie, aliceCSRF, aliceAPIKey, bobCookie, viewerCookie, websiteID
}

func strPtr(s string) *string { return &s }

func TestAnalyticsEndpointsAndExportFormats(t *testing.T) {
	mux, _, aliceCookie, _, _, bobCookie, viewerCookie, websiteID := seedAnalyticsHTTPFixture(t)

	// Unauthenticated -> 401
	unauthRec := httptest.NewRecorder()
	mux.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/stats?period=24h", websiteID), nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", unauthRec.Code)
	}

	// Bob (unauthorized) gets 404 across analytics & export endpoints
	for _, path := range []string{
		fmt.Sprintf("/api/websites/%s/stats?period=24h", websiteID),
		fmt.Sprintf("/api/websites/%s/pageviews?period=24h", websiteID),
		fmt.Sprintf("/api/websites/%s/metrics?type=path&period=24h", websiteID),
		fmt.Sprintf("/api/websites/%s/metrics/expanded?type=browser&period=24h", websiteID),
		fmt.Sprintf("/api/websites/%s/values?type=path&period=24h", websiteID),
		fmt.Sprintf("/api/websites/%s/active", websiteID),
		fmt.Sprintf("/api/websites/%s/daterange", websiteID),
		fmt.Sprintf("/api/realtime/%s", websiteID),
		fmt.Sprintf("/api/websites/%s/export?period=24h", websiteID),
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(bobCookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for Bob on %s, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	// Viewer CAN read analytics endpoints
	viewerStatsReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/stats?period=24h", websiteID), nil)
	viewerStatsReq.AddCookie(viewerCookie)
	viewerStatsRec := httptest.NewRecorder()
	mux.ServeHTTP(viewerStatsRec, viewerStatsReq)
	if viewerStatsRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for team viewer on stats, got %d: %s", viewerStatsRec.Code, viewerStatsRec.Body.String())
	}

	// Stats
	statsReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/stats?period=24h&compare=prev", websiteID), nil)
	statsReq.AddCookie(aliceCookie)
	statsRec := httptest.NewRecorder()
	mux.ServeHTTP(statsRec, statsReq)
	if statsRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from stats, got %d: %s", statsRec.Code, statsRec.Body.String())
	}
	var statsResp domain.StatsWithComparison
	if err := json.Unmarshal(statsRec.Body.Bytes(), &statsResp); err != nil {
		t.Fatalf("decode stats: %v", err)
	}
	if statsResp.Pageviews != 2 || statsResp.Visitors < 1 {
		t.Fatalf("unexpected stats response: %+v", statsResp)
	}

	// Pageviews
	pvReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/pageviews?period=24h&unit=hour&compare=prev", websiteID), nil)
	pvReq.AddCookie(aliceCookie)
	pvRec := httptest.NewRecorder()
	mux.ServeHTTP(pvRec, pvReq)
	if pvRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from pageviews, got %d: %s", pvRec.Code, pvRec.Body.String())
	}
	var pvResp domain.PageviewsSeries
	if err := json.Unmarshal(pvRec.Body.Bytes(), &pvResp); err != nil {
		t.Fatalf("decode pageviews: %v", err)
	}
	if pvResp.Compare == nil {
		t.Fatalf("expected compare series when compare=prev")
	}

	// Metrics + validation
	badMetricReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/metrics?type=bogus&period=24h", websiteID), nil)
	badMetricReq.AddCookie(aliceCookie)
	badMetricRec := httptest.NewRecorder()
	mux.ServeHTTP(badMetricRec, badMetricReq)
	if badMetricRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid metric type, got %d", badMetricRec.Code)
	}

	metricsReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/metrics?type=path&period=24h", websiteID), nil)
	metricsReq.AddCookie(aliceCookie)
	metricsRec := httptest.NewRecorder()
	mux.ServeHTTP(metricsRec, metricsReq)
	if metricsRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from metrics, got %d: %s", metricsRec.Code, metricsRec.Body.String())
	}
	var metricRows []domain.MetricRow
	if err := json.Unmarshal(metricsRec.Body.Bytes(), &metricRows); err != nil || len(metricRows) == 0 {
		t.Fatalf("expected non-empty metric rows, got %v err=%v", metricRows, err)
	}

	// Expanded metrics
	expReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/metrics/expanded?type=browser&period=24h", websiteID), nil)
	expReq.AddCookie(aliceCookie)
	expRec := httptest.NewRecorder()
	mux.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from metrics/expanded, got %d: %s", expRec.Code, expRec.Body.String())
	}

	// Values + validation
	badValReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/values?type=channel&period=24h", websiteID), nil)
	badValReq.AddCookie(aliceCookie)
	badValRec := httptest.NewRecorder()
	mux.ServeHTTP(badValRec, badValReq)
	if badValRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid value field channel, got %d", badValRec.Code)
	}

	for _, badQuery := range []string{
		"type=path&period=24h&path=re.[bad",
		"type=path&period=24h&epf0=2.gte.score.notanumber",
		"type=path&period=24h&epf0=4.eq.created.notadate",
		"type=path&period=24h&epf0=5.c.tags.",
		"type=path&period=24h&eventType=0",
	} {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/values?%s", websiteID, badQuery), nil)
		req.AddCookie(aliceCookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for /values?%s, got %d: %s", badQuery, rec.Code, rec.Body.String())
		}
	}

	valReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/values?type=path&period=24h", websiteID), nil)
	valReq.AddCookie(aliceCookie)
	valRec := httptest.NewRecorder()
	mux.ServeHTTP(valRec, valReq)
	if valRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from values, got %d: %s", valRec.Code, valRec.Body.String())
	}

	// Active -> {"visitors": n}
	activeReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/active", websiteID), nil)
	activeReq.AddCookie(aliceCookie)
	activeRec := httptest.NewRecorder()
	mux.ServeHTTP(activeRec, activeReq)
	if activeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from active, got %d: %s", activeRec.Code, activeRec.Body.String())
	}
	var activeResp struct {
		Visitors int64 `json:"visitors"`
	}
	if err := json.Unmarshal(activeRec.Body.Bytes(), &activeResp); err != nil || activeResp.Visitors < 1 {
		t.Fatalf("unexpected active response: %+v err=%v", activeResp, err)
	}

	// DateRange
	drReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/daterange", websiteID), nil)
	drReq.AddCookie(aliceCookie)
	drRec := httptest.NewRecorder()
	mux.ServeHTTP(drRec, drReq)
	if drRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from daterange, got %d: %s", drRec.Code, drRec.Body.String())
	}
	var drResp domain.DateRange
	if err := json.Unmarshal(drRec.Body.Bytes(), &drResp); err != nil || drResp.StartDate == nil || drResp.EndDate == nil {
		t.Fatalf("unexpected daterange response: %+v err=%v", drResp, err)
	}

	// Realtime (works without explicit dates)
	rtReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/realtime/%s", websiteID), nil)
	rtReq.AddCookie(aliceCookie)
	rtRec := httptest.NewRecorder()
	mux.ServeHTTP(rtRec, rtReq)
	if rtRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from realtime, got %d: %s", rtRec.Code, rtRec.Body.String())
	}
	var rtResp domain.RealtimeData
	if err := json.Unmarshal(rtRec.Body.Bytes(), &rtResp); err != nil || len(rtResp.Events) == 0 {
		t.Fatalf("unexpected realtime response: %+v err=%v", rtResp, err)
	}

	// Export (JSON base64 default)
	expJSONReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/export?period=24h", websiteID), nil)
	expJSONReq.AddCookie(aliceCookie)
	expJSONRec := httptest.NewRecorder()
	mux.ServeHTTP(expJSONRec, expJSONReq)
	if expJSONRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from export JSON, got %d: %s", expJSONRec.Code, expJSONRec.Body.String())
	}
	var expJSONResp struct {
		ZIP string `json:"zip"`
	}
	if err := json.Unmarshal(expJSONRec.Body.Bytes(), &expJSONResp); err != nil || expJSONResp.ZIP == "" {
		t.Fatalf("expected base64 zip field, got %s err=%v", expJSONRec.Body.String(), err)
	}
	decodedZIP, err := base64.StdEncoding.DecodeString(expJSONResp.ZIP)
	if err != nil {
		t.Fatalf("base64 decode export zip: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(decodedZIP), int64(len(decodedZIP)))
	if err != nil || len(zr.File) == 0 {
		t.Fatalf("expected valid non-empty zip archive from JSON export, got len=%d err=%v", len(zr.File), err)
	}

	// Export (?format=zip binary stream)
	expZipReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/export?period=24h&format=zip", websiteID), nil)
	expZipReq.AddCookie(aliceCookie)
	expZipRec := httptest.NewRecorder()
	mux.ServeHTTP(expZipRec, expZipReq)
	if expZipRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from export format=zip, got %d: %s", expZipRec.Code, expZipRec.Body.String())
	}
	if ct := expZipRec.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("expected Content-Type application/zip, got %q", ct)
	}
	if cd := expZipRec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, `attachment; filename="`) {
		t.Fatalf("expected attachment Content-Disposition, got %q", cd)
	}
	if xcto := expZipRec.Header().Get("X-Content-Type-Options"); xcto != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options nosniff, got %q", xcto)
	}
	rawZIP, _ := io.ReadAll(expZipRec.Result().Body)
	if _, err := zip.NewReader(bytes.NewReader(rawZIP), int64(len(rawZIP))); err != nil {
		t.Fatalf("expected valid zip binary stream: %v", err)
	}
}

func TestSegmentsCohortsAnnotationsCRUDAndSecurity(t *testing.T) {
	mux, _, aliceCookie, aliceCSRF, aliceAPIKey, bobCookie, viewerCookie, websiteID := seedAnalyticsHTTPFixture(t)

	// 1. CSRF rejection on browser session POST without X-CSRF-Token
	noCSRFReq := httptest.NewRequest(
		http.MethodPost,
		fmt.Sprintf("/api/websites/%s/segments", websiteID),
		strings.NewReader(`{"name":"US Traffic","parameters":{"filters":[{"name":"country","operator":"eq","value":"US"}]}}`),
	)
	noCSRFReq.Header.Set("Content-Type", "application/json")
	noCSRFReq.AddCookie(aliceCookie)
	noCSRFRec := httptest.NewRecorder()
	mux.ServeHTTP(noCSRFRec, noCSRFReq)
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when CSRF missing on segment POST, got %d", noCSRFRec.Code)
	}

	// 2. Bearer API key succeeds on POST without CSRF
	createSegReq := httptest.NewRequest(
		http.MethodPost,
		fmt.Sprintf("/api/websites/%s/segments", websiteID),
		strings.NewReader(`{"name":"US Traffic","parameters":{"filters":[{"name":"country","operator":"eq","value":"US"}]}}`),
	)
	createSegReq.Header.Set("Content-Type", "application/json")
	createSegReq.Header.Set("Authorization", "Bearer "+aliceAPIKey)
	createSegRec := httptest.NewRecorder()
	mux.ServeHTTP(createSegRec, createSegReq)
	if createSegRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating segment via API key, got %d: %s", createSegRec.Code, createSegRec.Body.String())
	}
	var seg domain.Segment
	if err := json.Unmarshal(createSegRec.Body.Bytes(), &seg); err != nil || seg.ID == uuid.Nil {
		t.Fatalf("decode created segment: %+v err=%v", seg, err)
	}

	// 3. Create cohort via unified POST /segments with type="cohort"
	createCohReq := httptest.NewRequest(
		http.MethodPost,
		fmt.Sprintf("/api/websites/%s/segments", websiteID),
		strings.NewReader(`{"type":"cohort","name":"Pricing Visitors","definition":{"filters":[],"dateRange":"30day","action":{"type":"path","value":"/pricing"}}}`),
	)
	createCohReq.Header.Set("Content-Type", "application/json")
	createCohReq.Header.Set("X-CSRF-Token", aliceCSRF)
	createCohReq.AddCookie(aliceCookie)
	createCohRec := httptest.NewRecorder()
	mux.ServeHTTP(createCohRec, createCohReq)
	if createCohRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating cohort via /segments, got %d: %s", createCohRec.Code, createCohRec.Body.String())
	}
	var coh domain.Cohort
	if err := json.Unmarshal(createCohRec.Body.Bytes(), &coh); err != nil || coh.ID == uuid.Nil {
		t.Fatalf("decode created cohort: %+v err=%v", coh, err)
	}

	// 4. Unified GET /segments and GET /segments?type=cohort
	listSegReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/segments?search=US", websiteID), nil)
	listSegReq.AddCookie(aliceCookie)
	listSegRec := httptest.NewRecorder()
	mux.ServeHTTP(listSegRec, listSegReq)
	if listSegRec.Code != http.StatusOK {
		t.Fatalf("list segments failed: %d %s", listSegRec.Code, listSegRec.Body.String())
	}
	var segList pagedListResponse[domain.Segment]
	if err := json.Unmarshal(listSegRec.Body.Bytes(), &segList); err != nil || segList.Count != 1 || len(segList.Data) != 1 {
		t.Fatalf("unexpected segment list: %+v err=%v", segList, err)
	}

	listCohReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/segments?type=cohort", websiteID), nil)
	listCohReq.AddCookie(aliceCookie)
	listCohRec := httptest.NewRecorder()
	mux.ServeHTTP(listCohRec, listCohReq)
	if listCohRec.Code != http.StatusOK {
		t.Fatalf("list cohorts via /segments?type=cohort failed: %d %s", listCohRec.Code, listCohRec.Body.String())
	}
	var cohList pagedListResponse[domain.Cohort]
	if err := json.Unmarshal(listCohRec.Body.Bytes(), &cohList); err != nil || cohList.Count != 1 || len(cohList.Data) != 1 {
		t.Fatalf("unexpected cohort list: %+v err=%v", cohList, err)
	}

	// 5. Unified GET /segments/{cohortId} falls back to cohort
	getCohViaSegReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/segments/%s", websiteID, coh.ID), nil)
	getCohViaSegReq.AddCookie(aliceCookie)
	getCohViaSegRec := httptest.NewRecorder()
	mux.ServeHTTP(getCohViaSegRec, getCohViaSegReq)
	if getCohViaSegRec.Code != http.StatusOK {
		t.Fatalf("expected 200 getting cohort via /segments/{id}, got %d: %s", getCohViaSegRec.Code, getCohViaSegRec.Body.String())
	}

	// 6. PATCH /segments/{segmentId} and dedicated /cohorts/{cohortId}
	patchSegReq := httptest.NewRequest(
		http.MethodPatch,
		fmt.Sprintf("/api/websites/%s/segments/%s", websiteID, seg.ID),
		strings.NewReader(`{"name":"US Visitors Updated"}`),
	)
	patchSegReq.Header.Set("Content-Type", "application/json")
	patchSegReq.Header.Set("X-CSRF-Token", aliceCSRF)
	patchSegReq.AddCookie(aliceCookie)
	patchSegRec := httptest.NewRecorder()
	mux.ServeHTTP(patchSegRec, patchSegReq)
	if patchSegRec.Code != http.StatusOK {
		t.Fatalf("expected 200 patching segment, got %d: %s", patchSegRec.Code, patchSegRec.Body.String())
	}
	var updatedSeg domain.Segment
	_ = json.Unmarshal(patchSegRec.Body.Bytes(), &updatedSeg)
	if updatedSeg.Name != "US Visitors Updated" || len(updatedSeg.Parameters.Filters) != 1 {
		t.Fatalf("expected partial patch to preserve filters and update name: %+v", updatedSeg)
	}

	// Dedicated GET/PATCH /cohorts/{cohortId}
	patchCohReq := httptest.NewRequest(
		http.MethodPatch,
		fmt.Sprintf("/api/websites/%s/cohorts/%s", websiteID, coh.ID),
		strings.NewReader(`{"name":"Pricing Cohort v2"}`),
	)
	patchCohReq.Header.Set("Content-Type", "application/json")
	patchCohReq.Header.Set("Authorization", "Bearer "+aliceAPIKey)
	patchCohRec := httptest.NewRecorder()
	mux.ServeHTTP(patchCohRec, patchCohReq)
	if patchCohRec.Code != http.StatusOK {
		t.Fatalf("expected 200 patching cohort, got %d: %s", patchCohRec.Code, patchCohRec.Body.String())
	}

	// 7. RBAC: Bob gets 404; team viewer can GET (200) but cannot POST/PATCH/DELETE (403)
	bobGetSeg := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/segments/%s", websiteID, seg.ID), nil)
	bobGetSeg.AddCookie(bobCookie)
	bobGetSegRec := httptest.NewRecorder()
	mux.ServeHTTP(bobGetSegRec, bobGetSeg)
	if bobGetSegRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for Bob on segment, got %d", bobGetSegRec.Code)
	}

	viewerGetSeg := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/segments/%s", websiteID, seg.ID), nil)
	viewerGetSeg.AddCookie(viewerCookie)
	viewerGetSegRec := httptest.NewRecorder()
	mux.ServeHTTP(viewerGetSegRec, viewerGetSeg)
	if viewerGetSegRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for team viewer reading segment, got %d: %s", viewerGetSegRec.Code, viewerGetSegRec.Body.String())
	}

	viewerCSRF := fetchCSRFToken(t, mux, viewerCookie)
	viewerDelSeg := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/websites/%s/segments/%s", websiteID, seg.ID), nil)
	viewerDelSeg.Header.Set("X-CSRF-Token", viewerCSRF)
	viewerDelSeg.AddCookie(viewerCookie)
	viewerDelSegRec := httptest.NewRecorder()
	mux.ServeHTTP(viewerDelSegRec, viewerDelSeg)
	if viewerDelSegRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for team viewer deleting segment, got %d: %s", viewerDelSegRec.Code, viewerDelSegRec.Body.String())
	}

	// 8. Annotations CRUD (note/title, epoch ms & RFC3339, allDay default true)
	createAnnReq := httptest.NewRequest(
		http.MethodPost,
		fmt.Sprintf("/api/websites/%s/annotations", websiteID),
		strings.NewReader(`{"note":"v2.0 Launch","date":1777636800000,"description":"Big release"}`),
	)
	createAnnReq.Header.Set("Content-Type", "application/json")
	createAnnReq.Header.Set("Authorization", "Bearer "+aliceAPIKey)
	createAnnRec := httptest.NewRecorder()
	mux.ServeHTTP(createAnnRec, createAnnReq)
	if createAnnRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating annotation, got %d: %s", createAnnRec.Code, createAnnRec.Body.String())
	}
	var ann annotationDTO
	if err := json.Unmarshal(createAnnRec.Body.Bytes(), &ann); err != nil {
		t.Fatalf("decode annotation: %v", err)
	}
	if ann.Note != "v2.0 Launch" || ann.Title != "v2.0 Launch" || !ann.AllDay || ann.Description != "Big release" {
		t.Fatalf("unexpected annotation DTO: %+v", ann)
	}

	patchAnnReq := httptest.NewRequest(
		http.MethodPatch,
		fmt.Sprintf("/api/websites/%s/annotations/%s", websiteID, ann.ID),
		strings.NewReader(`{"title":"v2.1 Hotfix","date":"2026-05-02T15:00:00Z","allDay":false}`),
	)
	patchAnnReq.Header.Set("Content-Type", "application/json")
	patchAnnReq.Header.Set("X-CSRF-Token", aliceCSRF)
	patchAnnReq.AddCookie(aliceCookie)
	patchAnnRec := httptest.NewRecorder()
	mux.ServeHTTP(patchAnnRec, patchAnnReq)
	if patchAnnRec.Code != http.StatusOK {
		t.Fatalf("expected 200 patching annotation, got %d: %s", patchAnnRec.Code, patchAnnRec.Body.String())
	}
	var annUpdated annotationDTO
	_ = json.Unmarshal(patchAnnRec.Body.Bytes(), &annUpdated)
	if annUpdated.Note != "v2.1 Hotfix" || annUpdated.Title != "v2.1 Hotfix" || annUpdated.AllDay {
		t.Fatalf("unexpected updated annotation DTO: %+v", annUpdated)
	}

	listAnnReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/annotations", websiteID), nil)
	listAnnReq.AddCookie(aliceCookie)
	listAnnRec := httptest.NewRecorder()
	mux.ServeHTTP(listAnnRec, listAnnReq)
	if listAnnRec.Code != http.StatusOK {
		t.Fatalf("expected 200 listing annotations, got %d: %s", listAnnRec.Code, listAnnRec.Body.String())
	}
	var annList pagedListResponse[annotationDTO]
	if err := json.Unmarshal(listAnnRec.Body.Bytes(), &annList); err != nil || annList.Count != 1 {
		t.Fatalf("unexpected annotations list: %+v err=%v", annList, err)
	}

	// Delete annotation, segment, cohort
	for _, delPath := range []string{
		fmt.Sprintf("/api/websites/%s/annotations/%s", websiteID, ann.ID),
		fmt.Sprintf("/api/websites/%s/segments/%s", websiteID, seg.ID),
		fmt.Sprintf("/api/websites/%s/cohorts/%s", websiteID, coh.ID),
	} {
		req := httptest.NewRequest(http.MethodDelete, delPath, nil)
		req.Header.Set("X-CSRF-Token", aliceCSRF)
		req.AddCookie(aliceCookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 deleting %s, got %d: %s", delPath, rec.Code, rec.Body.String())
		}
		var okResp struct {
			OK bool `json:"ok"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &okResp)
		if !okResp.OK {
			t.Fatalf("expected {ok:true} deleting %s, got %s", delPath, rec.Body.String())
		}
	}
}

func TestAnalyticsCacheControlBoundsDomainParityAndValues(t *testing.T) {
	mux, st, aliceCookie, _, _, _, _, websiteID := seedAnalyticsHTTPFixture(t)

	// 1. Cache-Control: no-store on all analytics JSON & ZIP endpoints
	analyticsPaths := []string{
		fmt.Sprintf("/api/websites/%s/stats?period=24h", websiteID),
		fmt.Sprintf("/api/websites/%s/pageviews?period=24h", websiteID),
		fmt.Sprintf("/api/websites/%s/metrics?type=path&period=24h", websiteID),
		fmt.Sprintf("/api/websites/%s/metrics/expanded?type=path&period=24h", websiteID),
		fmt.Sprintf("/api/websites/%s/values?type=path&period=24h", websiteID),
		fmt.Sprintf("/api/websites/%s/active", websiteID),
		fmt.Sprintf("/api/websites/%s/daterange", websiteID),
		fmt.Sprintf("/api/realtime/%s", websiteID),
		fmt.Sprintf("/api/websites/%s/export?period=24h", websiteID),
		fmt.Sprintf("/api/websites/%s/export?period=24h&format=zip", websiteID),
	}
	for _, p := range analyticsPaths {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.AddCookie(aliceCookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: expected 200, got %d: %s", p, rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("GET %s: expected Cache-Control no-store, got %q", p, cc)
		}
	}

	// 2. HTTP 400 for page > maxPage (100001, 999999999) and offset > maxFilterOffset (10000001)
	for _, badURL := range []string{
		fmt.Sprintf("/api/websites/%s/segments?page=100001", websiteID),
		fmt.Sprintf("/api/websites/%s/segments?page=999999999", websiteID),
		fmt.Sprintf("/api/websites/%s/metrics?type=path&period=24h&offset=10000001", websiteID),
	} {
		req := httptest.NewRequest(http.MethodGet, badURL, nil)
		req.AddCookie(aliceCookie)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s: expected 400, got %d: %s", badURL, rec.Code, rec.Body.String())
		}
	}

	// Seed events with grouped referrer domains, distinct countries, and regional language tags.
	now := time.Now().UTC()
	sessFR := uuid.New()
	visitFR := uuid.New()
	sessCA := uuid.New()
	visitCA := uuid.New()
	err := st.IngestEvents(context.Background(), []store.EventEnvelope{
		{
			EventID:        uuid.New(),
			WebsiteID:      websiteID,
			SessionID:      sessFR,
			VisitID:        visitFR,
			EventType:      1,
			URLPath:        "/fr-landing",
			Hostname:       "docs.example.com",
			ReferrerDomain: "google.co.uk",
			Country:        "FR",
			Language:       "fr-FR",
			CreatedAt:      now.Add(-4 * time.Minute),
		},
		{
			EventID:        uuid.New(),
			WebsiteID:      websiteID,
			SessionID:      sessCA,
			VisitID:        visitCA,
			EventType:      1,
			URLPath:        "/ca-landing",
			Hostname:       "docs.example.com",
			ReferrerDomain: "t.co",
			Country:        "CA",
			Language:       "en-US",
			CreatedAt:      now.Add(-3 * time.Minute),
		},
	})
	if err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	// 3. Domain parity between /metrics?type=domain and /metrics/expanded?type=domain
	mReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/metrics?type=domain&period=24h", websiteID), nil)
	mReq.AddCookie(aliceCookie)
	mRec := httptest.NewRecorder()
	mux.ServeHTTP(mRec, mReq)
	if mRec.Code != http.StatusOK {
		t.Fatalf("metrics?type=domain failed: %d %s", mRec.Code, mRec.Body.String())
	}
	var mRows []domain.MetricRow
	if err := json.Unmarshal(mRec.Body.Bytes(), &mRows); err != nil {
		t.Fatalf("decode metrics?type=domain: %v", err)
	}

	eReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/metrics/expanded?type=domain&period=24h", websiteID), nil)
	eReq.AddCookie(aliceCookie)
	eRec := httptest.NewRecorder()
	mux.ServeHTTP(eRec, eReq)
	if eRec.Code != http.StatusOK {
		t.Fatalf("metrics/expanded?type=domain failed: %d %s", eRec.Code, eRec.Body.String())
	}
	var eRows []domain.ExpandedMetricRow
	if err := json.Unmarshal(eRec.Body.Bytes(), &eRows); err != nil {
		t.Fatalf("decode metrics/expanded?type=domain: %v", err)
	}

	if len(mRows) != len(eRows) || len(mRows) == 0 {
		t.Fatalf("domain parity mismatch: metrics=%+v expanded=%+v", mRows, eRows)
	}
	for i := range mRows {
		if mRows[i].X != eRows[i].Name || mRows[i].Y != eRows[i].Visitors {
			t.Fatalf("domain parity row[%d] mismatch: metrics=%+v expanded=%+v", i, mRows[i], eRows[i])
		}
	}
	gotDomains := map[string]int64{}
	for _, r := range mRows {
		gotDomains[r.X] = r.Y
	}
	if gotDomains["google.com"] != 2 || gotDomains["twitter.com"] != 1 {
		t.Fatalf("expected grouped domains google.com=2, twitter.com=1, got %+v", gotDomains)
	}

	// 4. /values honors active filters and normalized 2-letter language
	valFilteredReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/values?type=path&period=24h&country=FR", websiteID), nil)
	valFilteredReq.AddCookie(aliceCookie)
	valFilteredRec := httptest.NewRecorder()
	mux.ServeHTTP(valFilteredRec, valFilteredReq)
	if valFilteredRec.Code != http.StatusOK {
		t.Fatalf("values filtered failed: %d %s", valFilteredRec.Code, valFilteredRec.Body.String())
	}
	var pathVals []domain.ValueRow
	if err := json.Unmarshal(valFilteredRec.Body.Bytes(), &pathVals); err != nil {
		t.Fatalf("decode filtered path values: %v", err)
	}
	if len(pathVals) != 1 || pathVals[0].Value != "/fr-landing" {
		t.Fatalf("expected only /fr-landing when country=FR, got %+v", pathVals)
	}

	valLangReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/websites/%s/values?type=language&period=24h&country=FR", websiteID), nil)
	valLangReq.AddCookie(aliceCookie)
	valLangRec := httptest.NewRecorder()
	mux.ServeHTTP(valLangRec, valLangReq)
	if valLangRec.Code != http.StatusOK {
		t.Fatalf("values language failed: %d %s", valLangRec.Code, valLangRec.Body.String())
	}
	var langVals []domain.ValueRow
	if err := json.Unmarshal(valLangRec.Body.Bytes(), &langVals); err != nil {
		t.Fatalf("decode language values: %v", err)
	}
	if len(langVals) != 1 || langVals[0].Value != "fr" {
		t.Fatalf("expected normalized language [fr] when country=FR, got %+v", langVals)
	}
}
