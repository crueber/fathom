package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type reportsHTTPFixture struct {
	mux          *http.ServeMux
	st           *service.MemStore
	aliceCookie  *http.Cookie
	aliceCSRF    string
	aliceAPIKey  string
	bobCookie    *http.Cookie
	bobCSRF      string
	viewerCookie *http.Cookie
	viewerCSRF   string
	websiteID    uuid.UUID
}

func seedReportsHTTPFixture(t *testing.T) reportsHTTPFixture {
	t.Helper()
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, _, st := newTestMux(t, cfg, prov)

	aliceCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-alice-rep",
		Username: "alice",
		Email:    "alice@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	aliceCSRF := fetchCSRFToken(t, mux, aliceCookie)

	keyReq := httptest.NewRequest(http.MethodPost, "/api/me/api-keys", strings.NewReader(`{"name":"Phase5 Key"}`))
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

	teamReq := httptest.NewRequest(http.MethodPost, "/api/teams", strings.NewReader(`{"name":"Phase5 Team"}`))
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

	siteReq := httptest.NewRequest(
		http.MethodPost,
		"/api/websites",
		strings.NewReader(fmt.Sprintf(`{"name":"Reports App","domain":"reports.example.com","teamId":%q}`, teamResp.ID)),
	)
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
	websiteID := siteResp.ID

	bobCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-bob-rep",
		Username: "bob",
		Email:    "bob@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	bobCSRF := fetchCSRFToken(t, mux, bobCookie)

	viewerCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-viewer-rep",
		Username: "viewer",
		Email:    "viewer@example.com",
		Groups:   []string{"fathom-viewers"},
	}, "")
	viewerCSRF := fetchCSRFToken(t, mux, viewerCookie)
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
		t.Fatalf("add viewer failed: %d %s", addMemberRec.Code, addMemberRec.Body.String())
	}

	now := time.Now().UTC().Truncate(time.Second)
	day0 := now.Add(-26 * time.Hour)
	day1 := now.Add(-2 * time.Hour)
	sess1 := uuid.New()
	sess2 := uuid.New()
	v1d0 := uuid.New()
	v1d1 := uuid.New()
	v2d1 := uuid.New()
	floatPtr := func(f float64) *float64 { return &f }

	err = st.IngestEvents(context.Background(), []store.EventEnvelope{
		// Session 1 (US, Chrome, desktop): strict / -> /pricing -> checkout (plan=pro), USD $100, returns next day
		{
			EventID: uuid.New(), WebsiteID: websiteID, SessionID: sess1, VisitID: v1d0,
			EventType: 1, URLPath: "/", URLQuery: "gclid=g-1", PageTitle: "Home",
			Hostname: "reports.example.com", ReferrerDomain: "google.com",
			UTMSource: "google", UTMMedium: "cpc", UTMCampaign: "spring", UTMContent: "hero", UTMTerm: "analytics",
			GCLID: "g-1", Browser: "Chrome", OS: "macOS", Device: "desktop",
			Country: "US", Region: "CA", City: "SF", Language: "en-US", DistinctID: "alice",
			CreatedAt: day0,
		},
		{
			EventID: uuid.New(), WebsiteID: websiteID, SessionID: sess1, VisitID: v1d0,
			EventType: 1, URLPath: "/pricing", PageTitle: "Pricing",
			Hostname: "reports.example.com", Browser: "Chrome", OS: "macOS", Device: "desktop",
			Country: "US", Region: "CA", City: "SF", Language: "en-US", DistinctID: "alice",
			CreatedAt: day0.Add(30 * time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: websiteID, SessionID: sess1, VisitID: v1d0,
			EventType: 2, EventName: "checkout", URLPath: "/pricing",
			Hostname: "reports.example.com", Browser: "Chrome", OS: "macOS", Device: "desktop",
			Country: "US", Region: "CA", City: "SF", Language: "en-US", DistinctID: "alice",
			Properties: []store.DataProperty{
				{Key: "plan", DataType: store.DataTypeString, StringValue: strPtr("pro")},
			},
			Revenue:   &store.RevenueRecord{EventName: "checkout", Currency: "USD", Amount: 100.0},
			CreatedAt: day0.Add(90 * time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: websiteID, SessionID: sess1, VisitID: v1d0,
			EventType: 5, URLPath: "/", PageTitle: "Home", Hostname: "reports.example.com",
			LCP: floatPtr(1200), INP: floatPtr(40), CLS: floatPtr(0.02), FCP: floatPtr(800), TTFB: floatPtr(110),
			Browser: "Chrome", OS: "macOS", Device: "desktop", Country: "US",
			CreatedAt: day0.Add(5 * time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: websiteID, SessionID: sess1, VisitID: v1d1,
			EventType: 1, URLPath: "/docs", PageTitle: "Docs",
			Hostname: "reports.example.com", Browser: "Chrome", OS: "macOS", Device: "desktop",
			Country: "US", Region: "CA", City: "SF", Language: "en-US", DistinctID: "alice",
			CreatedAt: day1,
		},
		// Session 2 (DE, Firefox, mobile): non-strict / -> /faq -> /pricing -> checkout, USD $50
		{
			EventID: uuid.New(), WebsiteID: websiteID, SessionID: sess2, VisitID: v2d1,
			EventType: 1, URLPath: "/", PageTitle: "Home",
			Hostname: "reports.example.com", ReferrerDomain: "newsletter.example",
			UTMSource: "newsletter", UTMMedium: "email", UTMCampaign: "digest",
			Browser: "Firefox", OS: "iOS", Device: "mobile",
			Country: "DE", Region: "BE", City: "Berlin", Language: "de-DE",
			CreatedAt: day1.Add(10 * time.Minute),
		},
		{
			EventID: uuid.New(), WebsiteID: websiteID, SessionID: sess2, VisitID: v2d1,
			EventType: 1, URLPath: "/faq", PageTitle: "FAQ",
			Hostname: "reports.example.com", Browser: "Firefox", OS: "iOS", Device: "mobile",
			Country: "DE", Region: "BE", City: "Berlin",
			CreatedAt: day1.Add(11 * time.Minute),
		},
		{
			EventID: uuid.New(), WebsiteID: websiteID, SessionID: sess2, VisitID: v2d1,
			EventType: 1, URLPath: "/pricing", PageTitle: "Pricing",
			Hostname: "reports.example.com", Browser: "Firefox", OS: "iOS", Device: "mobile",
			Country: "DE", Region: "BE", City: "Berlin",
			CreatedAt: day1.Add(12 * time.Minute),
		},
		{
			EventID: uuid.New(), WebsiteID: websiteID, SessionID: sess2, VisitID: v2d1,
			EventType: 2, EventName: "checkout", URLPath: "/pricing",
			Hostname: "reports.example.com", Browser: "Firefox", OS: "iOS", Device: "mobile",
			Country: "DE", Region: "BE", City: "Berlin",
			Properties: []store.DataProperty{
				{Key: "plan", DataType: store.DataTypeString, StringValue: strPtr("starter")},
			},
			Revenue:   &store.RevenueRecord{EventName: "checkout", Currency: "USD", Amount: 50.0},
			CreatedAt: day1.Add(13 * time.Minute),
		},
		{
			EventID: uuid.New(), WebsiteID: websiteID, SessionID: sess2, VisitID: v2d1,
			EventType: 5, URLPath: "/pricing", PageTitle: "Pricing", Hostname: "reports.example.com",
			LCP: floatPtr(2400), INP: floatPtr(120), CLS: floatPtr(0.08), FCP: floatPtr(1400), TTFB: floatPtr(250),
			Browser: "Firefox", OS: "iOS", Device: "mobile", Country: "DE",
			CreatedAt: day1.Add(12*time.Minute + 5*time.Second),
		},
	})
	if err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	return reportsHTTPFixture{
		mux:          mux,
		st:           st,
		aliceCookie:  aliceCookie,
		aliceCSRF:    aliceCSRF,
		aliceAPIKey:  keyResp.RawKey,
		bobCookie:    bobCookie,
		bobCSRF:      bobCSRF,
		viewerCookie: viewerCookie,
		viewerCSRF:   viewerCSRF,
		websiteID:    websiteID,
	}
}

func doReportReq(
	mux *http.ServeMux,
	method, path, body string,
	cookie *http.Cookie,
	csrf, bearer string,
) *httptest.ResponseRecorder {
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestPhase5FunnelsAndGoalsHTTP(t *testing.T) {
	fx := seedReportsHTTPFixture(t)
	base := fmt.Sprintf("/api/websites/%s", fx.websiteID)
	stepsJSON := url.QueryEscape(`[{"type":"path","value":"/"},{"type":"path","value":"/pricing"},{"type":"event","value":"checkout"}]`)

	t.Run("funnel CRUD, CSRF, RBAC, and partial PATCH", func(t *testing.T) {
		createPayload := `{"name":"Checkout Funnel","description":"Main conversion","parameters":{"window":30,"strict":false,"steps":[{"type":"path","value":"/"},{"type":"path","value":"/pricing"},{"type":"event","value":"checkout"}]}}`

		// Unauthenticated -> 401 + no-store
		unauth := doReportReq(fx.mux, http.MethodGet, base+"/funnels", "", nil, "", "")
		if unauth.Code != http.StatusUnauthorized || unauth.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("expected 401 + no-store, got %d %q", unauth.Code, unauth.Header().Get("Cache-Control"))
		}

		// Cookie POST without CSRF -> 403
		noCSRF := doReportReq(fx.mux, http.MethodPost, base+"/funnels", createPayload, fx.aliceCookie, "", "")
		if noCSRF.Code != http.StatusForbidden {
			t.Fatalf("expected 403 without CSRF, got %d: %s", noCSRF.Code, noCSRF.Body.String())
		}

		// Viewer POST -> 403
		viewerCreate := doReportReq(fx.mux, http.MethodPost, base+"/funnels", createPayload, fx.viewerCookie, fx.viewerCSRF, "")
		if viewerCreate.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for viewer POST funnel, got %d: %s", viewerCreate.Code, viewerCreate.Body.String())
		}

		// Bob POST -> 404
		bobCreate := doReportReq(fx.mux, http.MethodPost, base+"/funnels", createPayload, fx.bobCookie, fx.bobCSRF, "")
		if bobCreate.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for Bob POST funnel, got %d: %s", bobCreate.Code, bobCreate.Body.String())
		}

		// Alice creates funnel -> 201
		createRec := doReportReq(fx.mux, http.MethodPost, base+"/funnels", createPayload, fx.aliceCookie, fx.aliceCSRF, "")
		if createRec.Code != http.StatusCreated {
			t.Fatalf("create funnel failed: %d %s", createRec.Code, createRec.Body.String())
		}
		if createRec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("expected Cache-Control: no-store, got %q", createRec.Header().Get("Cache-Control"))
		}
		var created domain.Funnel
		if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode created funnel: %v", err)
		}
		if created.ID == uuid.Nil || created.Name != "Checkout Funnel" || len(created.Parameters.Steps) != 3 {
			t.Fatalf("unexpected created funnel: %+v", created)
		}

		// Viewer can list & get saved funnel
		listRec := doReportReq(fx.mux, http.MethodGet, base+"/funnels?search=Checkout&page=1&pageSize=10", "", fx.viewerCookie, "", "")
		if listRec.Code != http.StatusOK {
			t.Fatalf("viewer list funnels failed: %d %s", listRec.Code, listRec.Body.String())
		}
		var listResp pagedListResponse[domain.Funnel]
		if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("decode funnel list: %v", err)
		}
		if listResp.Count != 1 || len(listResp.Data) != 1 || listResp.Data[0].ID != created.ID {
			t.Fatalf("unexpected funnel list: %+v", listResp)
		}

		getRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("%s/funnels/%s", base, created.ID), "", fx.viewerCookie, "", "")
		if getRec.Code != http.StatusOK {
			t.Fatalf("viewer get funnel failed: %d %s", getRec.Code, getRec.Body.String())
		}

		// Bob gets 404 on GET, PATCH, DELETE
		for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodPost, http.MethodDelete} {
			body := ""
			if method == http.MethodPatch || method == http.MethodPost {
				body = `{"name":"Hack"}`
			}
			bobRec := doReportReq(fx.mux, method, fmt.Sprintf("%s/funnels/%s", base, created.ID), body, fx.bobCookie, fx.bobCSRF, "")
			if bobRec.Code != http.StatusNotFound {
				t.Fatalf("expected 404 for Bob %s funnel, got %d", method, bobRec.Code)
			}
		}

		// Viewer gets 403 on PATCH, POST, DELETE
		for _, method := range []string{http.MethodPatch, http.MethodPost, http.MethodDelete} {
			body := ""
			if method != http.MethodDelete {
				body = `{"name":"Hack"}`
			}
			vRec := doReportReq(fx.mux, method, fmt.Sprintf("%s/funnels/%s", base, created.ID), body, fx.viewerCookie, fx.viewerCSRF, "")
			if vRec.Code != http.StatusForbidden {
				t.Fatalf("expected 403 for Viewer %s funnel, got %d", method, vRec.Code)
			}
		}

		// Cookie PATCH without CSRF -> 403
		patchNoCSRF := doReportReq(fx.mux, http.MethodPatch, fmt.Sprintf("%s/funnels/%s", base, created.ID), `{"name":"Updated"}`, fx.aliceCookie, "", "")
		if patchNoCSRF.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for PATCH without CSRF, got %d", patchNoCSRF.Code)
		}

		// Partial PATCH with API key (bypasses CSRF) preserves description & parameters
		patchRec := doReportReq(fx.mux, http.MethodPatch, fmt.Sprintf("%s/funnels/%s", base, created.ID), `{"name":"Checkout v2"}`, nil, "", fx.aliceAPIKey)
		if patchRec.Code != http.StatusOK {
			t.Fatalf("PATCH funnel failed: %d %s", patchRec.Code, patchRec.Body.String())
		}
		var patched domain.Funnel
		_ = json.Unmarshal(patchRec.Body.Bytes(), &patched)
		if patched.Name != "Checkout v2" || patched.Description != "Main conversion" || len(patched.Parameters.Steps) != 3 {
			t.Fatalf("partial PATCH did not preserve fields: %+v", patched)
		}

		// Nested parameters PATCH merge: {"parameters":{"strict":true}} preserves window and steps
		nestedPatchRec := doReportReq(fx.mux, http.MethodPatch, fmt.Sprintf("%s/funnels/%s", base, created.ID), `{"parameters":{"strict":true}}`, nil, "", fx.aliceAPIKey)
		if nestedPatchRec.Code != http.StatusOK {
			t.Fatalf("nested PATCH funnel failed: %d %s", nestedPatchRec.Code, nestedPatchRec.Body.String())
		}
		var nestedPatched domain.Funnel
		_ = json.Unmarshal(nestedPatchRec.Body.Bytes(), &nestedPatched)
		if !nestedPatched.Parameters.Strict || nestedPatched.Parameters.Window != 30 || len(nestedPatched.Parameters.Steps) != 3 {
			t.Fatalf("nested PATCH funnel did not preserve window/steps: %+v", nestedPatched)
		}
		// Reset strict back to false for subsequent saved-funnel assertions
		resetRec := doReportReq(fx.mux, http.MethodPatch, fmt.Sprintf("%s/funnels/%s", base, created.ID), `{"parameters":{"strict":false}}`, nil, "", fx.aliceAPIKey)
		if resetRec.Code != http.StatusOK {
			t.Fatalf("reset PATCH funnel failed: %d %s", resetRec.Code, resetRec.Body.String())
		}

		// POST update also works with CSRF
		postUpdateRec := doReportReq(fx.mux, http.MethodPost, fmt.Sprintf("%s/funnels/%s", base, created.ID), `{"description":"Updated desc"}`, fx.aliceCookie, fx.aliceCSRF, "")
		if postUpdateRec.Code != http.StatusOK {
			t.Fatalf("POST update funnel failed: %d %s", postUpdateRec.Code, postUpdateRec.Body.String())
		}

		// Saved funnel analytics: stats, chart, breakdown, times
		statsRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("%s/funnels/%s/stats?period=7d", base, created.ID), "", fx.viewerCookie, "", "")
		if statsRec.Code != http.StatusOK {
			t.Fatalf("saved funnel stats failed: %d %s", statsRec.Code, statsRec.Body.String())
		}
		var stepResults []domain.FunnelStepResult
		if err := json.Unmarshal(statsRec.Body.Bytes(), &stepResults); err != nil {
			t.Fatalf("decode saved funnel stats: %v", err)
		}
		if len(stepResults) != 3 || stepResults[0].Visitors != 2 || stepResults[2].Visitors != 2 {
			t.Fatalf("unexpected non-strict funnel stats: %+v", stepResults)
		}

		chartRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("%s/funnels/%s/chart?period=7d&unit=day", base, created.ID), "", fx.aliceCookie, "", "")
		if chartRec.Code != http.StatusOK {
			t.Fatalf("saved funnel chart failed: %d %s", chartRec.Code, chartRec.Body.String())
		}
		var chartPts []domain.FunnelChartPoint
		if err := json.Unmarshal(chartRec.Body.Bytes(), &chartPts); err != nil || len(chartPts) == 0 {
			t.Fatalf("unexpected funnel chart: %v %s", err, chartRec.Body.String())
		}

		bdRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("%s/funnels/%s/breakdown?period=7d&field=country", base, created.ID), "", fx.aliceCookie, "", "")
		if bdRec.Code != http.StatusOK {
			t.Fatalf("saved funnel breakdown failed: %d %s", bdRec.Code, bdRec.Body.String())
		}
		var bdRows []domain.FunnelBreakdownRow
		if err := json.Unmarshal(bdRec.Body.Bytes(), &bdRows); err != nil || len(bdRows) != 2 {
			t.Fatalf("unexpected funnel breakdown: %v %s", err, bdRec.Body.String())
		}

		timesRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("%s/funnels/%s/times?period=7d", base, created.ID), "", fx.aliceCookie, "", "")
		if timesRec.Code != http.StatusOK {
			t.Fatalf("saved funnel times failed: %d %s", timesRec.Code, timesRec.Body.String())
		}
		var timesRes domain.FunnelTimesResult
		if err := json.Unmarshal(timesRec.Body.Bytes(), &timesRes); err != nil || timesRes.Total == nil || len(timesRes.Steps) != 3 {
			t.Fatalf("unexpected funnel times: %v %+v", err, timesRes)
		}

		// Bob gets 404 on saved funnel analytics & invalid-param ad-hoc/breakdown routes
		for _, bobPath := range []string{
			fmt.Sprintf("%s/funnels/%s/stats?period=7d", base, created.ID),
			fmt.Sprintf("%s/funnels/%s/chart?period=7d&unit=day", base, created.ID),
			fmt.Sprintf("%s/funnels/%s/breakdown?period=7d&field=city", base, created.ID),
			fmt.Sprintf("%s/funnels/%s/times?period=7d", base, created.ID),
			fmt.Sprintf("%s/funnels/stats?period=7d&window=0&steps=%s", base, stepsJSON),
		} {
			if bobRec := doReportReq(fx.mux, http.MethodGet, bobPath, "", fx.bobCookie, "", ""); bobRec.Code != http.StatusNotFound {
				t.Fatalf("expected 404 for Bob on %s, got %d: %s", bobPath, bobRec.Code, bobRec.Body.String())
			}
		}

		// Ad-hoc funnel stats (strict=true excludes sess2 due to intermediate /faq)
		adHocStrict := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("%s/funnels/stats?period=7d&window=30&strict=true&steps=%s", base, stepsJSON), "", fx.aliceCookie, "", "")
		if adHocStrict.Code != http.StatusOK {
			t.Fatalf("ad-hoc strict funnel stats failed: %d %s", adHocStrict.Code, adHocStrict.Body.String())
		}
		var strictRes []domain.FunnelStepResult
		_ = json.Unmarshal(adHocStrict.Body.Bytes(), &strictRes)
		if len(strictRes) != 3 || strictRes[0].Visitors != 2 || strictRes[1].Visitors != 1 || strictRes[2].Visitors != 1 {
			t.Fatalf("expected strict conversion 2 -> 1 -> 1, got %+v", strictRes)
		}

		// DELETE without CSRF -> 403
		delNoCSRF := doReportReq(fx.mux, http.MethodDelete, fmt.Sprintf("%s/funnels/%s", base, created.ID), "", fx.aliceCookie, "", "")
		if delNoCSRF.Code != http.StatusForbidden {
			t.Fatalf("expected 403 DELETE without CSRF, got %d", delNoCSRF.Code)
		}

		// DELETE with CSRF -> 200 {"ok":true}, then GET -> 404
		delRec := doReportReq(fx.mux, http.MethodDelete, fmt.Sprintf("%s/funnels/%s", base, created.ID), "", fx.aliceCookie, fx.aliceCSRF, "")
		if delRec.Code != http.StatusOK || !strings.Contains(delRec.Body.String(), `"ok":true`) {
			t.Fatalf("DELETE funnel failed: %d %s", delRec.Code, delRec.Body.String())
		}
		afterDel := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("%s/funnels/%s", base, created.ID), "", fx.aliceCookie, "", "")
		if afterDel.Code != http.StatusNotFound {
			t.Fatalf("expected 404 after delete, got %d", afterDel.Code)
		}
	})

	t.Run("goal CRUD, CSRF, RBAC, ad-hoc and saved analytics", func(t *testing.T) {
		createPayload := `{"name":"Checkout Goal","description":"Reach checkout","parameters":{"type":"event","value":"checkout"}}`

		// CSRF check
		if rec := doReportReq(fx.mux, http.MethodPost, base+"/goals", createPayload, fx.aliceCookie, "", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 goal POST without CSRF, got %d", rec.Code)
		}
		// Viewer forbidden
		if rec := doReportReq(fx.mux, http.MethodPost, base+"/goals", createPayload, fx.viewerCookie, fx.viewerCSRF, ""); rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 viewer POST goal, got %d", rec.Code)
		}
		// Bob not found
		if rec := doReportReq(fx.mux, http.MethodPost, base+"/goals", createPayload, fx.bobCookie, fx.bobCSRF, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 Bob POST goal, got %d", rec.Code)
		}

		createRec := doReportReq(fx.mux, http.MethodPost, base+"/goals", createPayload, fx.aliceCookie, fx.aliceCSRF, "")
		if createRec.Code != http.StatusCreated {
			t.Fatalf("create goal failed: %d %s", createRec.Code, createRec.Body.String())
		}
		var created domain.Goal
		_ = json.Unmarshal(createRec.Body.Bytes(), &created)

		// List & Get
		listRec := doReportReq(fx.mux, http.MethodGet, base+"/goals?search=Checkout", "", fx.viewerCookie, "", "")
		if listRec.Code != http.StatusOK {
			t.Fatalf("list goals failed: %d %s", listRec.Code, listRec.Body.String())
		}
		getRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("%s/goals/%s", base, created.ID), "", fx.viewerCookie, "", "")
		if getRec.Code != http.StatusOK {
			t.Fatalf("get goal failed: %d %s", getRec.Code, getRec.Body.String())
		}

		// PATCH & POST update
		patchRec := doReportReq(fx.mux, http.MethodPatch, fmt.Sprintf("%s/goals/%s", base, created.ID), `{"name":"Checkout Goal v2"}`, fx.aliceCookie, fx.aliceCSRF, "")
		if patchRec.Code != http.StatusOK {
			t.Fatalf("PATCH goal failed: %d %s", patchRec.Code, patchRec.Body.String())
		}
		var patched domain.Goal
		_ = json.Unmarshal(patchRec.Body.Bytes(), &patched)
		if patched.Name != "Checkout Goal v2" || patched.Parameters.Type != "event" || patched.Parameters.Value != "checkout" {
			t.Fatalf("unexpected patched goal: %+v", patched)
		}

		// Nested parameters PATCH merge: {"parameters":{"value":"/upgraded"}} preserves type
		nestedGoalPatch := doReportReq(fx.mux, http.MethodPatch, fmt.Sprintf("%s/goals/%s", base, created.ID), `{"parameters":{"value":"/upgraded"}}`, fx.aliceCookie, fx.aliceCSRF, "")
		if nestedGoalPatch.Code != http.StatusOK {
			t.Fatalf("nested PATCH goal failed: %d %s", nestedGoalPatch.Code, nestedGoalPatch.Body.String())
		}
		var nestedGoal domain.Goal
		_ = json.Unmarshal(nestedGoalPatch.Body.Bytes(), &nestedGoal)
		if nestedGoal.Parameters.Type != "event" || nestedGoal.Parameters.Value != "/upgraded" {
			t.Fatalf("nested PATCH goal did not preserve type: %+v", nestedGoal)
		}
		restoreGoalPatch := doReportReq(fx.mux, http.MethodPatch, fmt.Sprintf("%s/goals/%s", base, created.ID), `{"parameters":{"value":"checkout"}}`, fx.aliceCookie, fx.aliceCSRF, "")
		if restoreGoalPatch.Code != http.StatusOK {
			t.Fatalf("restore PATCH goal failed: %d %s", restoreGoalPatch.Code, restoreGoalPatch.Body.String())
		}

		// Ad-hoc goal stats
		adHocRec := doReportReq(fx.mux, http.MethodGet, base+"/goals/stats?period=7d&type=path&value=/pricing", "", fx.aliceCookie, "", "")
		if adHocRec.Code != http.StatusOK {
			t.Fatalf("ad-hoc goal stats failed: %d %s", adHocRec.Code, adHocRec.Body.String())
		}
		var adHocStats domain.GoalStats
		_ = json.Unmarshal(adHocRec.Body.Bytes(), &adHocStats)
		if adHocStats.Num != 2 || adHocStats.Total != 2 {
			t.Fatalf("unexpected ad-hoc goal stats: %+v", adHocStats)
		}

		// Saved goal stats, summary, chart, breakdown
		for _, ep := range []string{"stats", "summary", "chart", "breakdown?field=device"} {
			sep := "?"
			if strings.Contains(ep, "?") {
				sep = "&"
			}
			u := fmt.Sprintf("%s/goals/%s/%s%speriod=7d", base, created.ID, ep, sep)
			rec := doReportReq(fx.mux, http.MethodGet, u, "", fx.viewerCookie, "", "")
			if rec.Code != http.StatusOK {
				t.Fatalf("saved goal %s failed: %d %s", ep, rec.Code, rec.Body.String())
			}
			if bobRec := doReportReq(fx.mux, http.MethodGet, u, "", fx.bobCookie, "", ""); bobRec.Code != http.StatusNotFound {
				t.Fatalf("expected 404 for Bob on saved goal %s, got %d", ep, bobRec.Code)
			}
		}

		// Bob gets 404 on invalid goal ad-hoc & breakdown routes
		for _, bobPath := range []string{
			base + "/goals/stats?period=7d&type=click&value=/",
			fmt.Sprintf("%s/goals/%s/breakdown?period=7d&field=region", base, created.ID),
		} {
			if bobRec := doReportReq(fx.mux, http.MethodGet, bobPath, "", fx.bobCookie, "", ""); bobRec.Code != http.StatusNotFound {
				t.Fatalf("expected 404 for Bob on %s, got %d: %s", bobPath, bobRec.Code, bobRec.Body.String())
			}
		}

		// Delete with API key (bypasses CSRF) -> 200 {"ok":true}
		delRec := doReportReq(fx.mux, http.MethodDelete, fmt.Sprintf("%s/goals/%s", base, created.ID), "", nil, "", fx.aliceAPIKey)
		if delRec.Code != http.StatusOK || !strings.Contains(delRec.Body.String(), `"ok":true`) {
			t.Fatalf("DELETE goal failed: %d %s", delRec.Code, delRec.Body.String())
		}
	})

	t.Run("cross-website funnel and goal IDs return 404 even for owner", func(t *testing.T) {
		fCreate := doReportReq(fx.mux, http.MethodPost, base+"/funnels", `{"name":"Site A Funnel","parameters":{"window":30,"steps":[{"type":"path","value":"/"},{"type":"path","value":"/pricing"}]}}`, fx.aliceCookie, fx.aliceCSRF, "")
		if fCreate.Code != http.StatusCreated {
			t.Fatalf("create site A funnel failed: %d %s", fCreate.Code, fCreate.Body.String())
		}
		var fA domain.Funnel
		_ = json.Unmarshal(fCreate.Body.Bytes(), &fA)

		gCreate := doReportReq(fx.mux, http.MethodPost, base+"/goals", `{"name":"Site A Goal","parameters":{"type":"path","value":"/pricing"}}`, fx.aliceCookie, fx.aliceCSRF, "")
		if gCreate.Code != http.StatusCreated {
			t.Fatalf("create site A goal failed: %d %s", gCreate.Code, gCreate.Body.String())
		}
		var gA domain.Goal
		_ = json.Unmarshal(gCreate.Body.Bytes(), &gA)

		siteBRec := doReportReq(fx.mux, http.MethodPost, "/api/websites", `{"name":"Site B","domain":"siteb.example.com"}`, fx.aliceCookie, fx.aliceCSRF, "")
		if siteBRec.Code != http.StatusCreated {
			t.Fatalf("create site B failed: %d %s", siteBRec.Code, siteBRec.Body.String())
		}
		var siteB struct {
			ID uuid.UUID `json:"id"`
		}
		_ = json.Unmarshal(siteBRec.Body.Bytes(), &siteB)
		baseB := fmt.Sprintf("/api/websites/%s", siteB.ID)

		for _, tc := range []struct {
			method string
			path   string
			body   string
		}{
			{http.MethodGet, fmt.Sprintf("%s/funnels/%s", baseB, fA.ID), ""},
			{http.MethodPatch, fmt.Sprintf("%s/funnels/%s", baseB, fA.ID), `{"name":"Cross"}`},
			{http.MethodDelete, fmt.Sprintf("%s/funnels/%s", baseB, fA.ID), ""},
			{http.MethodGet, fmt.Sprintf("%s/funnels/%s/stats?period=7d", baseB, fA.ID), ""},
			{http.MethodGet, fmt.Sprintf("%s/goals/%s", baseB, gA.ID), ""},
			{http.MethodPatch, fmt.Sprintf("%s/goals/%s", baseB, gA.ID), `{"name":"Cross"}`},
			{http.MethodDelete, fmt.Sprintf("%s/goals/%s", baseB, gA.ID), ""},
			{http.MethodGet, fmt.Sprintf("%s/goals/%s/stats?period=7d", baseB, gA.ID), ""},
		} {
			rec := doReportReq(fx.mux, tc.method, tc.path, tc.body, fx.aliceCookie, fx.aliceCSRF, "")
			if rec.Code != http.StatusNotFound {
				t.Fatalf("cross-website %s %s: expected 404, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("funnel and goal validation errors return 400", func(t *testing.T) {
		fCreate := doReportReq(fx.mux, http.MethodPost, base+"/funnels", `{"name":"Val Funnel","parameters":{"window":30,"steps":[{"type":"path","value":"/"},{"type":"path","value":"/pricing"}]}}`, fx.aliceCookie, fx.aliceCSRF, "")
		if fCreate.Code != http.StatusCreated {
			t.Fatalf("create validation funnel failed: %d %s", fCreate.Code, fCreate.Body.String())
		}
		var valFunnel domain.Funnel
		_ = json.Unmarshal(fCreate.Body.Bytes(), &valFunnel)

		gCreate := doReportReq(fx.mux, http.MethodPost, base+"/goals", `{"name":"Val Goal","parameters":{"type":"path","value":"/pricing"}}`, fx.aliceCookie, fx.aliceCSRF, "")
		if gCreate.Code != http.StatusCreated {
			t.Fatalf("create validation goal failed: %d %s", gCreate.Code, gCreate.Body.String())
		}
		var valGoal domain.Goal
		_ = json.Unmarshal(gCreate.Body.Bytes(), &valGoal)

		badRequests := []struct {
			method string
			path   string
			body   string
		}{
			{http.MethodGet, "/api/websites/not-a-uuid/funnels", ""},
			{http.MethodGet, base + "/funnels/not-a-uuid", ""},
			{http.MethodPost, base + "/funnels", `{invalid`},
			{http.MethodPost, base + "/funnels", `{"name":"","parameters":{"window":30,"steps":[{"type":"path","value":"/"},{"type":"path","value":"/b"}]}}`},
			{http.MethodPost, base + "/funnels", `{"name":"Overflow Funnel","parameters":{"window":999999999,"steps":[{"type":"path","value":"/"},{"type":"path","value":"/b"}]}}`},
			{http.MethodGet, base + "/funnels/stats?window=30&steps=" + stepsJSON, ""}, // missing date range
			{http.MethodGet, base + "/funnels/stats?period=7d&steps=" + stepsJSON, ""},
			{http.MethodGet, base + "/funnels/stats?period=7d&window=abc&steps=" + stepsJSON, ""},
			{http.MethodGet, base + "/funnels/stats?period=7d&window=0&steps=" + stepsJSON, ""},
			{http.MethodGet, base + "/funnels/stats?period=7d&window=999999999&steps=" + stepsJSON, ""},
			{http.MethodGet, base + "/funnels/stats?period=7d&window=30&strict=maybe&steps=" + stepsJSON, ""},
			{http.MethodGet, base + "/funnels/stats?period=7d&window=30", ""},
			{http.MethodGet, base + "/funnels/stats?period=7d&window=30&steps=not-json", ""},
			{http.MethodGet, base + "/funnels/stats?period=7d&window=30&steps=" + url.QueryEscape(`[{"type":"path","value":"/"}]`), ""},
			{http.MethodGet, fmt.Sprintf("%s/funnels/%s/breakdown?period=7d&field=city", base, valFunnel.ID), ""},
			{http.MethodGet, base + "/goals/stats?period=7d&type=click&value=/", ""},
			{http.MethodGet, base + "/goals/stats?period=7d&type=path&value=", ""},
			{http.MethodGet, fmt.Sprintf("%s/goals/%s/breakdown?period=7d&field=region", base, valGoal.ID), ""},
			{http.MethodPost, base + "/goals", `{"name":"G","parameters":{"type":"bad","value":"x"}}`},
		}
		for _, tc := range badRequests {
			rec := doReportReq(fx.mux, tc.method, tc.path, tc.body, fx.aliceCookie, fx.aliceCSRF, "")
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s %s: expected 400, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		}
	})
}

func TestPhase5ProductReportRoutesHTTP(t *testing.T) {
	fx := seedReportsHTTPFixture(t)
	base := fmt.Sprintf("/api/websites/%s", fx.websiteID)

	t.Run("journeys, retention, breakdown, attribution, utm", func(t *testing.T) {
		// Journeys (default steps=5 and explicit steps=3 + startStep/endStep)
		jRec := doReportReq(fx.mux, http.MethodGet, base+"/journeys?period=7d", "", fx.viewerCookie, "", "")
		if jRec.Code != http.StatusOK || jRec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("journeys failed: %d %q %s", jRec.Code, jRec.Header().Get("Cache-Control"), jRec.Body.String())
		}
		var jRows []domain.JourneyStepSequence
		if err := json.Unmarshal(jRec.Body.Bytes(), &jRows); err != nil || len(jRows) == 0 {
			t.Fatalf("unexpected journeys: %v %s", err, jRec.Body.String())
		}

		jFiltered := doReportReq(fx.mux, http.MethodGet, base+"/journeys?period=7d&steps=3&startStep=/&endStep=checkout", "", fx.aliceCookie, "", "")
		if jFiltered.Code != http.StatusOK {
			t.Fatalf("filtered journeys failed: %d %s", jFiltered.Code, jFiltered.Body.String())
		}

		// Retention
		rRec := doReportReq(fx.mux, http.MethodGet, base+"/retention?period=7d", "", fx.aliceCookie, "", "")
		if rRec.Code != http.StatusOK {
			t.Fatalf("retention failed: %d %s", rRec.Code, rRec.Body.String())
		}
		var rRows []domain.RetentionRow
		if err := json.Unmarshal(rRec.Body.Bytes(), &rRows); err != nil || len(rRows) == 0 {
			t.Fatalf("unexpected retention: %v %s", err, rRec.Body.String())
		}

		// Breakdown (JSON array and comma-separated)
		bdJSONRec := doReportReq(fx.mux, http.MethodGet, base+"/breakdown?period=7d&fields="+url.QueryEscape(`["path","country"]`), "", fx.aliceCookie, "", "")
		if bdJSONRec.Code != http.StatusOK {
			t.Fatalf("breakdown JSON fields failed: %d %s", bdJSONRec.Code, bdJSONRec.Body.String())
		}
		var bdFlat []map[string]any
		if err := json.Unmarshal(bdJSONRec.Body.Bytes(), &bdFlat); err != nil || len(bdFlat) == 0 {
			t.Fatalf("unexpected breakdown JSON: %v %s", err, bdJSONRec.Body.String())
		}
		if _, ok := bdFlat[0]["path"]; !ok {
			t.Fatalf("expected flattened path key in BreakdownRow JSON, got %+v", bdFlat[0])
		}
		if _, ok := bdFlat[0]["views"]; !ok {
			t.Fatalf("expected views key in BreakdownRow JSON, got %+v", bdFlat[0])
		}

		bdCSVRec := doReportReq(fx.mux, http.MethodGet, base+"/breakdown?period=7d&fields=browser,device", "", fx.viewerCookie, "", "")
		if bdCSVRec.Code != http.StatusOK {
			t.Fatalf("breakdown CSV fields failed: %d %s", bdCSVRec.Code, bdCSVRec.Body.String())
		}

		// Attribution (first-click and last-click)
		attrRec := doReportReq(fx.mux, http.MethodGet, base+"/attribution?period=7d&model=first-click&type=event&step=checkout", "", fx.aliceCookie, "", "")
		if attrRec.Code != http.StatusOK {
			t.Fatalf("attribution failed: %d %s", attrRec.Code, attrRec.Body.String())
		}
		var attrRes domain.AttributionResult
		if err := json.Unmarshal(attrRec.Body.Bytes(), &attrRes); err != nil || attrRes.Total.Visitors != 2 {
			t.Fatalf("unexpected attribution: %v %+v", err, attrRes)
		}

		attrLastRec := doReportReq(fx.mux, http.MethodGet, base+"/attribution?period=7d&model=last-click&type=path&step=/pricing", "", fx.aliceCookie, "", "")
		if attrLastRec.Code != http.StatusOK {
			t.Fatalf("last-click attribution failed: %d %s", attrLastRec.Code, attrLastRec.Body.String())
		}

		// UTM metrics
		utmRec := doReportReq(fx.mux, http.MethodGet, base+"/utm/metrics?period=7d&type=utm_source", "", fx.aliceCookie, "", "")
		if utmRec.Code != http.StatusOK {
			t.Fatalf("utm metrics failed: %d %s", utmRec.Code, utmRec.Body.String())
		}
		var utmRows []domain.UTMMetric
		if err := json.Unmarshal(utmRec.Body.Bytes(), &utmRows); err != nil || len(utmRows) != 2 {
			t.Fatalf("unexpected utm metrics: %v %s", err, utmRec.Body.String())
		}
	})

	t.Run("revenue and performance endpoints", func(t *testing.T) {
		// Revenue stats (default prev + YoY comparison)
		revStats := doReportReq(fx.mux, http.MethodGet, base+"/revenue/stats?period=7d&currency=usd", "", fx.aliceCookie, "", "")
		if revStats.Code != http.StatusOK {
			t.Fatalf("revenue stats failed: %d %s", revStats.Code, revStats.Body.String())
		}
		var revStatsResp domain.RevenueStatsWithComparison
		if err := json.Unmarshal(revStats.Body.Bytes(), &revStatsResp); err != nil || revStatsResp.Sum != 150 || revStatsResp.Count != 2 {
			t.Fatalf("unexpected revenue stats: %v %+v", err, revStatsResp)
		}

		yoyTS := time.Now().UTC().Truncate(time.Second).AddDate(-1, 0, 0).Add(-48 * time.Hour)
		if err := fx.st.IngestEvents(context.Background(), []store.EventEnvelope{
			{
				EventID: uuid.New(), WebsiteID: fx.websiteID, SessionID: uuid.New(), VisitID: uuid.New(),
				EventType: 2, EventName: "checkout", URLPath: "/pricing", Hostname: "reports.example.com",
				Revenue:   &store.RevenueRecord{EventName: "checkout", Currency: "USD", Amount: 75.0},
				CreatedAt: yoyTS,
			},
		}); err != nil {
			t.Fatalf("seed YoY revenue failed: %v", err)
		}
		revYoY := doReportReq(fx.mux, http.MethodGet, base+"/revenue/stats?period=7d&currency=USD&compare=yoy", "", fx.aliceCookie, "", "")
		if revYoY.Code != http.StatusOK {
			t.Fatalf("revenue stats compare=yoy failed: %d %s", revYoY.Code, revYoY.Body.String())
		}
		var revYoYResp domain.RevenueStatsWithComparison
		if err := json.Unmarshal(revYoY.Body.Bytes(), &revYoYResp); err != nil || revYoYResp.Sum != 150 || revYoYResp.Comparison.Sum != 75 || revYoYResp.Comparison.Count != 1 {
			t.Fatalf("unexpected revenue stats compare=yoy: %v %+v", err, revYoYResp)
		}

		// Revenue chart -> {"chart": [...]}
		revChart := doReportReq(fx.mux, http.MethodGet, base+"/revenue/chart?period=7d&currency=USD&unit=day", "", fx.aliceCookie, "", "")
		if revChart.Code != http.StatusOK {
			t.Fatalf("revenue chart failed: %d %s", revChart.Code, revChart.Body.String())
		}
		var revChartResp struct {
			Chart []domain.RevenueChartPoint `json:"chart"`
		}
		if err := json.Unmarshal(revChart.Body.Bytes(), &revChartResp); err != nil || len(revChartResp.Chart) == 0 {
			t.Fatalf("unexpected revenue chart: %v %s", err, revChart.Body.String())
		}

		// Revenue metrics
		for _, typ := range []string{"country", "region", "referrer", "channel"} {
			mRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("%s/revenue/metrics?period=7d&currency=USD&type=%s", base, typ), "", fx.viewerCookie, "", "")
			if mRec.Code != http.StatusOK {
				t.Fatalf("revenue metrics %s failed: %d %s", typ, mRec.Code, mRec.Body.String())
			}
		}

		// Revenue sessions (paged + isCapped)
		rsRec := doReportReq(fx.mux, http.MethodGet, base+"/revenue/sessions?period=7d&currency=USD&page=1&pageSize=1&maxResults=1", "", fx.aliceCookie, "", "")
		if rsRec.Code != http.StatusOK {
			t.Fatalf("revenue sessions failed: %d %s", rsRec.Code, rsRec.Body.String())
		}
		var rsResp cappedPagedResponse[domain.WebsiteSessionRow]
		if err := json.Unmarshal(rsRec.Body.Bytes(), &rsResp); err != nil || len(rsResp.Data) != 1 || !rsResp.IsCapped {
			t.Fatalf("unexpected revenue sessions: %v %+v", err, rsResp)
		}

		// Performance stats
		pStats := doReportReq(fx.mux, http.MethodGet, base+"/performance/stats?period=7d&metric=lcp", "", fx.aliceCookie, "", "")
		if pStats.Code != http.StatusOK {
			t.Fatalf("performance stats failed: %d %s", pStats.Code, pStats.Body.String())
		}
		var pStatsResp domain.PerformanceStats
		if err := json.Unmarshal(pStats.Body.Bytes(), &pStatsResp); err != nil || pStatsResp.Count != 2 {
			t.Fatalf("unexpected performance stats: %v %+v", err, pStatsResp)
		}

		// Performance chart -> {"chart": [...]}
		pChart := doReportReq(fx.mux, http.MethodGet, base+"/performance/chart?period=7d&metric=cls&unit=day", "", fx.viewerCookie, "", "")
		if pChart.Code != http.StatusOK {
			t.Fatalf("performance chart failed: %d %s", pChart.Code, pChart.Body.String())
		}
		var pChartResp struct {
			Chart []domain.PerformanceChartPoint `json:"chart"`
		}
		if err := json.Unmarshal(pChart.Body.Bytes(), &pChartResp); err != nil || len(pChartResp.Chart) == 0 {
			t.Fatalf("unexpected performance chart: %v %s", err, pChart.Body.String())
		}

		// Performance metrics
		for _, typ := range []string{"path", "title", "device", "browser"} {
			pmRec := doReportReq(fx.mux, http.MethodGet, fmt.Sprintf("%s/performance/metrics?period=7d&metric=ttfb&type=%s", base, typ), "", fx.aliceCookie, "", "")
			if pmRec.Code != http.StatusOK {
				t.Fatalf("performance metrics %s failed: %d %s", typ, pmRec.Code, pmRec.Body.String())
			}
		}
	})

	t.Run("RBAC 404 for Bob and 401 unauthenticated across all report routes", func(t *testing.T) {
		paths := []string{
			base + "/journeys?period=7d",
			base + "/journeys?period=7d&steps=1",
			base + "/retention?period=7d",
			base + "/breakdown?period=7d&fields=path",
			base + "/breakdown?period=7d&fields=path,bogus",
			base + "/attribution?period=7d&model=first-click&type=path&step=/",
			base + "/attribution?period=7d&model=linear&type=click&step=",
			base + "/utm/metrics?period=7d&type=utm_source",
			base + "/utm/metrics?period=7d&type=utmSource",
			base + "/revenue/stats?period=7d&currency=USD",
			base + "/revenue/stats?period=7d",
			base + "/revenue/chart?period=7d&currency=USD",
			base + "/revenue/chart?period=7d",
			base + "/revenue/metrics?period=7d&currency=USD&type=country",
			base + "/revenue/metrics?period=7d&currency=USD&type=city",
			base + "/revenue/sessions?period=7d&currency=USD",
			base + "/revenue/sessions?period=7d",
			base + "/performance/stats?period=7d",
			base + "/performance/stats?period=7d&metric=fid",
			base + "/performance/chart?period=7d",
			base + "/performance/chart?period=7d&metric=fid",
			base + "/performance/metrics?period=7d&type=path",
			base + "/performance/metrics?period=7d&type=country",
		}
		for _, p := range paths {
			if unauth := doReportReq(fx.mux, http.MethodGet, p, "", nil, "", ""); unauth.Code != http.StatusUnauthorized || unauth.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("expected 401 + no-store for %s, got %d %q", p, unauth.Code, unauth.Header().Get("Cache-Control"))
			}
			if bob := doReportReq(fx.mux, http.MethodGet, p, "", fx.bobCookie, "", ""); bob.Code != http.StatusNotFound {
				t.Fatalf("expected 404 for Bob on %s, got %d: %s", p, bob.Code, bob.Body.String())
			}
		}
	})

	t.Run("validation errors 400 across report routes", func(t *testing.T) {
		badPaths := []string{
			base + "/journeys?period=7d&steps=1",
			base + "/journeys?period=7d&steps=8",
			base + "/journeys?period=7d&steps=abc",
			base + "/journeys", // missing date range
			base + "/retention",
			base + "/breakdown?period=7d",
			base + "/breakdown?period=7d&fields=[]",
			base + "/breakdown?period=7d&fields=[bad",
			base + "/breakdown?period=7d&fields=path,bogus",
			base + "/attribution?period=7d&model=linear&type=path&step=/",
			base + "/attribution?period=7d&model=first-click&type=click&step=/",
			base + "/attribution?period=7d&model=first-click&type=path",
			base + "/utm/metrics?period=7d",
			base + "/utm/metrics?period=7d&type=utmSource",
			base + "/revenue/stats?period=7d",
			base + "/revenue/stats?period=7d&currency=TOOLONGCURRENCY",
			base + "/revenue/chart?period=7d",
			base + "/revenue/metrics?period=7d&currency=USD&type=city",
			base + "/revenue/sessions?period=7d&currency=USD&page=0",
			base + "/revenue/sessions?period=7d&currency=USD&maxResults=0",
			base + "/performance/stats?period=7d&metric=fid",
			base + "/performance/chart?period=7d&metric=fid",
			base + "/performance/metrics?period=7d&type=country",
			base + "/performance/metrics?period=7d&metric=bad&type=path",
		}
		for _, p := range badPaths {
			rec := doReportReq(fx.mux, http.MethodGet, p, "", fx.aliceCookie, "", "")
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for %s, got %d: %s", p, rec.Code, rec.Body.String())
			}
		}
	})
}
