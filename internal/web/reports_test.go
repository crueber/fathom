package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/crueber/fathom/internal/web"
	"github.com/google/uuid"
)

func seedPhase5ReportData(t *testing.T, st *service.MemStore, siteID uuid.UUID) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	day0 := now.Add(-48 * time.Hour)
	day1 := now.Add(-24 * time.Hour)

	s1 := uuid.New()
	s2 := uuid.New()
	v1 := uuid.New()
	v1b := uuid.New()
	v2 := uuid.New()

	fltPtr := func(f float64) *float64 { return &f }

	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		// Session 1 Day 0: / -> /pricing -> purchase ($150 USD) with UTM + Google Ads gclid
		{
			EventID:        uuid.New(),
			WebsiteID:      siteID,
			SessionID:      s1,
			VisitID:        v1,
			EventType:      1,
			URLPath:        "/",
			Hostname:       "reports.example.com",
			ReferrerDomain: "google.com",
			UTMSource:      "google",
			UTMMedium:      "cpc",
			UTMCampaign:    "spring_launch",
			UTMTerm:        "privacy_analytics",
			UTMContent:     "hero_cta",
			GCLID:          "gclid-123",
			Browser:        "Chrome",
			OS:             "macOS",
			Device:         "desktop",
			Country:        "US",
			Language:       "en-US",
			CreatedAt:      day0,
		},
		{
			EventID:        uuid.New(),
			WebsiteID:      siteID,
			SessionID:      s1,
			VisitID:        v1,
			EventType:      1,
			URLPath:        "/pricing",
			Hostname:       "reports.example.com",
			ReferrerDomain: "google.com",
			Browser:        "Chrome",
			OS:             "macOS",
			Device:         "desktop",
			Country:        "US",
			Language:       "en-US",
			CreatedAt:      day0.Add(2 * time.Minute),
		},
		{
			EventID:        uuid.New(),
			WebsiteID:      siteID,
			SessionID:      s1,
			VisitID:        v1,
			EventType:      2,
			EventName:      "purchase",
			URLPath:        "/checkout",
			Hostname:       "reports.example.com",
			ReferrerDomain: "google.com",
			Browser:        "Chrome",
			OS:             "macOS",
			Device:         "desktop",
			Country:        "US",
			Language:       "en-US",
			Revenue: &store.RevenueRecord{
				EventName: "purchase",
				Currency:  "USD",
				Amount:    150.0,
			},
			CreatedAt: day0.Add(4 * time.Minute),
		},
		// Session 1 returns on Day 1 (for Retention matrix)
		{
			EventID:   uuid.New(),
			WebsiteID: siteID,
			SessionID: s1,
			VisitID:   v1b,
			EventType: 1,
			URLPath:   "/docs",
			Hostname:  "reports.example.com",
			Browser:   "Chrome",
			OS:        "macOS",
			Device:    "desktop",
			Country:   "US",
			Language:  "en-US",
			CreatedAt: day1,
		},
		// Session 2 Day 0: / -> /pricing (drops off before purchase)
		{
			EventID:        uuid.New(),
			WebsiteID:      siteID,
			SessionID:      s2,
			VisitID:        v2,
			EventType:      1,
			URLPath:        "/",
			Hostname:       "reports.example.com",
			ReferrerDomain: "news.ycombinator.com",
			UTMSource:      "hackernews",
			UTMMedium:      "social",
			UTMCampaign:    "show_hn",
			Browser:        "Safari",
			OS:             "iOS",
			Device:         "mobile",
			Country:        "DE",
			Language:       "de-DE",
			CreatedAt:      day0.Add(10 * time.Minute),
		},
		{
			EventID:   uuid.New(),
			WebsiteID: siteID,
			SessionID: s2,
			VisitID:   v2,
			EventType: 1,
			URLPath:   "/pricing",
			Hostname:  "reports.example.com",
			Browser:   "Safari",
			OS:        "iOS",
			Device:    "mobile",
			Country:   "DE",
			Language:  "de-DE",
			CreatedAt: day0.Add(12 * time.Minute),
		},
		// Core Web Vitals samples (event_type = 5)
		{
			EventID:   uuid.New(),
			WebsiteID: siteID,
			SessionID: s1,
			VisitID:   v1,
			EventType: 5,
			URLPath:   "/pricing",
			PageTitle: "Pricing",
			Hostname:  "reports.example.com",
			Browser:   "Chrome",
			OS:        "macOS",
			Device:    "desktop",
			Country:   "US",
			LCP:       fltPtr(1800), // Good (<= 2500)
			INP:       fltPtr(320),  // Needs improvement (200 < 320 <= 500)
			CLS:       fltPtr(0.32), // Poor (> 0.25)
			FCP:       fltPtr(1100), // Good (<= 1800)
			TTFB:      fltPtr(240),  // Good (<= 800)
			CreatedAt: day0.Add(3 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}
	return s1
}

func TestPhase5ReportsTabOnAllWebsiteViews(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p5-tabs", "p5tabs", "p5tabs@example.com", "P5 Tabs Owner", []string{"fathom-users"})
	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "P5 Tabs Site", "p5tabs.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	sessID := seedPhase5ReportData(t, st, site.ID)

	base := "/websites/" + site.ID.String()
	paths := []string{
		base,
		base + "/realtime",
		base + "/events",
		base + "/sessions",
		base + "/sessions/" + sessID.String(),
		base + "/segments",
		base + "/annotations",
		base + "/settings",
	}
	for _, p := range paths {
		rr := doReq(t, h.mux, http.MethodGet, p, owner.RawSessionToken, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", p, rr.Code)
		}
		html := rr.Body.String()
		assertNoInlineScriptsOrHandlers(t, html)
		if strings.Contains(html, "ZgotmplZ") {
			t.Fatalf("GET %s contains ZgotmplZ", p)
		}
		if !strings.Contains(html, base+"/reports") {
			t.Fatalf("GET %s missing Reports tab link in view-tabs-strip", p)
		}
	}
}

func TestPhase5ReportsAllNineSubviews(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p5-all", "p5all", "p5all@example.com", "P5 Owner", []string{"fathom-users"})
	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "P5 Reports Site", "reports.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seedPhase5ReportData(t, st, site.ID)

	_, err = h.svc.CreateFunnel(context.Background(), ownerP, site.ID, "Checkout Funnel", "Pricing to checkout", domain.FunnelParameters{
		Window: 60,
		Strict: false,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/"},
			{Type: "path", Value: "/pricing"},
			{Type: "event", Value: "purchase"},
		},
	})
	if err != nil {
		t.Fatalf("CreateFunnel: %v", err)
	}

	_, err = h.svc.CreateGoal(context.Background(), ownerP, site.ID, "Purchase Goal", "Completed purchase", domain.GoalParameters{
		Type:  "event",
		Value: "purchase",
	})
	if err != nil {
		t.Fatalf("CreateGoal: %v", err)
	}

	base := "/websites/" + site.ID.String() + "/reports"

	cases := []struct {
		name     string
		query    string
		contains []string
	}{
		{
			name:     "default_funnels",
			query:    "?range=7d",
			contains: []string{"Checkout Funnel", "/pricing", "purchase", "funnel-step-result", `<bdi dir="ltr">`},
		},
		{
			name:     "goals",
			query:    "?report=goals&range=7d",
			contains: []string{"Purchase Goal", "Conversion rate", "50.0%", "purchase"},
		},
		{
			name:     "journeys",
			query:    "?report=journeys&range=7d&steps=3",
			contains: []string{"journey-flow", "journey-step-chip", "/pricing"},
		},
		{
			name:     "retention",
			query:    "?report=retention&range=7d",
			contains: []string{"retention-table", "ret-tier-5", "100.0%", "Day"},
		},
		{
			name:     "breakdown",
			query:    "?report=breakdown&range=7d&field=country",
			contains: []string{"US", "DE", "Views", "Visitors", "Visits"},
		},
		{
			name:     "attribution",
			query:    "?report=attribution&range=7d&model=first-click&stepType=event&stepValue=purchase",
			contains: []string{"google.com", "Google Ads", "spring_launch", "First-click"},
		},
		{
			name:     "utm",
			query:    "?report=utm&range=7d",
			contains: []string{"spring_launch", "cpc", "hackernews", "privacy_analytics", "hero_cta"},
		},
		{
			name:     "revenue",
			query:    "?report=revenue&range=7d&currency=USD",
			contains: []string{"$150.00", "Total revenue", "ARPU", "Transactions", "Unique buyers", "USD"},
		},
		{
			name:     "performance",
			query:    "?report=performance&range=7d&metric=lcp&metricType=path",
			contains: []string{"vital-good", "vital-warning", "vital-poor", "1,800 ms", "0.32", "/pricing"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := doReq(t, h.mux, http.MethodGet, base+tc.query, owner.RawSessionToken, nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("GET %s%s status = %d, want 200; body=%s", base, tc.query, rr.Code, rr.Body.String())
			}
			html := rr.Body.String()
			assertNoInlineScriptsOrHandlers(t, html)
			if strings.Contains(html, "ZgotmplZ") {
				t.Fatalf("GET %s%s contains ZgotmplZ", base, tc.query)
			}
			if strings.Contains(html, `style="`) {
				t.Fatalf("GET %s%s should not contain inline style= attribute", base, tc.query)
			}
			for _, want := range tc.contains {
				if !strings.Contains(html, want) {
					t.Fatalf("GET %s%s missing %q", base, tc.query, want)
				}
			}
		})
	}
}

func TestPhase5ReportsFunnelAndGoalMutationsCSRFAndRBAC(t *testing.T) {
	h, _ := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p5-own", "p5own", "p5own@example.com", "Owner", []string{"fathom-users"})
	viewer := h.loginUser(t, "sub-p5-view", "p5view", "p5view@example.com", "Viewer", []string{"fathom-users"})
	outsider := h.loginUser(t, "sub-p5-out", "p5out", "p5out@example.com", "Outsider", []string{"fathom-users"})

	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	team, err := h.svc.CreateTeam(context.Background(), ownerP, "Reports Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := h.svc.AddTeamMember(context.Background(), ownerP, team.ID, viewer.User.ID, domain.TeamRoleViewOnly); err != nil {
		t.Fatalf("AddTeamMember: %v", err)
	}
	teamID := team.ID
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Team Reports Site", "teamrep.example.com", &teamID)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}

	base := "/websites/" + site.ID.String() + "/reports"

	// 1. CSRF rejected on Funnel/Goal POST and DELETE
	badCSRF := url.Values{
		"_csrf":     {"invalid-csrf"},
		"name":      {"Bad CSRF Funnel"},
		"window":    {"30"},
		"stepType":  {"path", "path"},
		"stepValue": {"/", "/pricing"},
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/funnels", owner.RawSessionToken, badCSRF); rr.Code != http.StatusForbidden {
		t.Fatalf("Funnel create bad CSRF = %d, want 403", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/goals", owner.RawSessionToken, url.Values{
		"_csrf": {"invalid-csrf"},
		"name":  {"Bad CSRF Goal"},
		"type":  {"path"},
		"value": {"/pricing"},
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("Goal create bad CSRF = %d, want 403", rr.Code)
	}

	// 2. Owner creates Funnel via HTTP POST
	createFunnelForm := url.Values{
		"_csrf":       {owner.Session.CSRFToken},
		"name":        {"Onboarding Funnel"},
		"description": {"Home to signup"},
		"window":      {"45"},
		"strict":      {"true"},
		"stepType":    {"path", "event"},
		"stepValue":   {"/", "signup"},
	}
	fCreateRR := doReq(t, h.mux, http.MethodPost, base+"/funnels", owner.RawSessionToken, createFunnelForm)
	if fCreateRR.Code != http.StatusSeeOther {
		t.Fatalf("Owner Funnel create = %d, want 303; body=%s", fCreateRR.Code, fCreateRR.Body.String())
	}
	funnels, _, err := h.svc.ListFunnels(context.Background(), ownerP, site.ID, "", 1, 20)
	if err != nil || len(funnels) != 1 || funnels[0].Name != "Onboarding Funnel" || !funnels[0].Parameters.Strict {
		t.Fatalf("unexpected persisted funnels: %+v err=%v", funnels, err)
	}
	funnelID := funnels[0].ID

	// 3. Owner creates Goal via HTTP POST
	createGoalForm := url.Values{
		"_csrf":       {owner.Session.CSRFToken},
		"name":        {"Signup Goal"},
		"description": {"Completed signup"},
		"type":        {"event"},
		"value":       {"signup"},
	}
	gCreateRR := doReq(t, h.mux, http.MethodPost, base+"/goals", owner.RawSessionToken, createGoalForm)
	if gCreateRR.Code != http.StatusSeeOther {
		t.Fatalf("Owner Goal create = %d, want 303; body=%s", gCreateRR.Code, gCreateRR.Body.String())
	}
	goals, _, err := h.svc.ListGoals(context.Background(), ownerP, site.ID, "", 1, 20)
	if err != nil || len(goals) != 1 || goals[0].Name != "Signup Goal" {
		t.Fatalf("unexpected persisted goals: %+v err=%v", goals, err)
	}
	goalID := goals[0].ID

	// 4. Read-only viewer can GET /reports (200) without create forms, and gets 403 on mutations
	vGetRR := doReq(t, h.mux, http.MethodGet, base+"?report=funnels", viewer.RawSessionToken, nil)
	if vGetRR.Code != http.StatusOK {
		t.Fatalf("Viewer GET /reports = %d, want 200", vGetRR.Code)
	}
	if strings.Contains(vGetRR.Body.String(), base+"/funnels\"") {
		t.Fatalf("Viewer HTML should not render Create Funnel form action")
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/funnels", viewer.RawSessionToken, url.Values{
		"_csrf":     {viewer.Session.CSRFToken},
		"name":      {"Viewer Funnel"},
		"window":    {"30"},
		"stepType":  {"path", "path"},
		"stepValue": {"/", "/pricing"},
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("Viewer Funnel create = %d, want 403", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/funnels/"+funnelID.String()+"/delete", viewer.RawSessionToken, url.Values{
		"_csrf": {viewer.Session.CSRFToken},
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("Viewer Funnel delete = %d, want 403", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/goals", viewer.RawSessionToken, url.Values{
		"_csrf": {viewer.Session.CSRFToken},
		"name":  {"Viewer Goal"},
		"type":  {"path"},
		"value": {"/pricing"},
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("Viewer Goal create = %d, want 403", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/goals/"+goalID.String()+"/delete", viewer.RawSessionToken, url.Values{
		"_csrf": {viewer.Session.CSRFToken},
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("Viewer Goal delete = %d, want 403", rr.Code)
	}

	// 5. Outsider gets 404 on GET and all mutations
	if rr := doReq(t, h.mux, http.MethodGet, base, outsider.RawSessionToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("Outsider GET /reports = %d, want 404", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/funnels", outsider.RawSessionToken, url.Values{
		"_csrf":     {outsider.Session.CSRFToken},
		"name":      {"Outsider Funnel"},
		"window":    {"30"},
		"stepType":  {"path", "path"},
		"stepValue": {"/", "/pricing"},
	}); rr.Code != http.StatusNotFound {
		t.Fatalf("Outsider Funnel create = %d, want 404", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/funnels/"+funnelID.String()+"/delete", outsider.RawSessionToken, url.Values{
		"_csrf": {outsider.Session.CSRFToken},
	}); rr.Code != http.StatusNotFound {
		t.Fatalf("Outsider Funnel delete = %d, want 404", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/goals/"+goalID.String()+"/delete", outsider.RawSessionToken, url.Values{
		"_csrf": {outsider.Session.CSRFToken},
	}); rr.Code != http.StatusNotFound {
		t.Fatalf("Outsider Goal delete = %d, want 404", rr.Code)
	}

	// 6. Owner validation error (<2 steps or window overflow/non-positive) returns 400
	invalidFunnelRR := doReq(t, h.mux, http.MethodPost, base+"/funnels", owner.RawSessionToken, url.Values{
		"_csrf":     {owner.Session.CSRFToken},
		"name":      {"Single Step"},
		"window":    {"30"},
		"stepType":  {"path"},
		"stepValue": {"/"},
	})
	if invalidFunnelRR.Code != http.StatusBadRequest {
		t.Fatalf("Invalid Funnel create = %d, want 400", invalidFunnelRR.Code)
	}
	overflowFunnelRR := doReq(t, h.mux, http.MethodPost, base+"/funnels", owner.RawSessionToken, url.Values{
		"_csrf":     {owner.Session.CSRFToken},
		"name":      {"Overflow Window"},
		"window":    {"999999999"},
		"stepType":  {"path", "path"},
		"stepValue": {"/", "/pricing"},
	})
	if overflowFunnelRR.Code != http.StatusBadRequest {
		t.Fatalf("Overflow Window Funnel create = %d, want 400", overflowFunnelRR.Code)
	}
	zeroWindowFunnelRR := doReq(t, h.mux, http.MethodPost, base+"/funnels", owner.RawSessionToken, url.Values{
		"_csrf":     {owner.Session.CSRFToken},
		"name":      {"Zero Window"},
		"window":    {"0"},
		"stepType":  {"path", "path"},
		"stepValue": {"/", "/pricing"},
	})
	if zeroWindowFunnelRR.Code != http.StatusBadRequest {
		t.Fatalf("Zero Window Funnel create = %d, want 400", zeroWindowFunnelRR.Code)
	}

	// 7. Owner deletes Funnel and Goal
	if rr := doReq(t, h.mux, http.MethodPost, base+"/funnels/"+funnelID.String()+"/delete", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
	}); rr.Code != http.StatusSeeOther {
		t.Fatalf("Owner Funnel delete = %d, want 303", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/goals/"+goalID.String()+"/delete", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
	}); rr.Code != http.StatusSeeOther {
		t.Fatalf("Owner Goal delete = %d, want 303", rr.Code)
	}
}

func TestPhase5ReportsRTLHebrew(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p5-rtl", "p5rtl", "p5rtl@example.com", "RTL Owner", []string{"fathom-users"})
	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "RTL Reports", "rtl.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seedPhase5ReportData(t, st, site.ID)

	base := "/websites/" + site.ID.String() + "/reports"
	for _, rep := range []string{"funnels", "retention", "performance", "revenue"} {
		rr := doReq(t, h.mux, http.MethodGet, base+"?report="+rep+"&range=7d&lang=he-IL", owner.RawSessionToken, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s RTL status = %d, want 200", rep, rr.Code)
		}
		html := rr.Body.String()
		assertNoInlineScriptsOrHandlers(t, html)
		if strings.Contains(html, "ZgotmplZ") {
			t.Fatalf("RTL %s contains ZgotmplZ", rep)
		}
		if !strings.Contains(html, `dir="rtl"`) {
			t.Fatalf("RTL %s missing dir=\"rtl\"", rep)
		}
		if !strings.Contains(html, `<bdi dir="ltr">`) {
			t.Fatalf("RTL %s missing <bdi dir=\"ltr\">", rep)
		}
	}
}

func TestPhase5AppJSAndCSSStaticAssets(t *testing.T) {
	h, _ := newAnalyticsHarness(t)

	jsRR := doReq(t, h.mux, http.MethodGet, "/static/app.js", "", nil)
	if jsRR.Code != http.StatusOK {
		t.Fatalf("GET /static/app.js = %d, want 200", jsRR.Code)
	}
	if !strings.Contains(jsRR.Body.String(), "realtime|events|sessions|reports|replays|heatmaps|errors|segments|annotations|shares|settings") {
		t.Fatalf("app.js missing replays/heatmaps/errors in activeSubviewSuffix regex")
	}

	cssRR := doReq(t, h.mux, http.MethodGet, "/static/app.css", "", nil)
	if cssRR.Code != http.StatusOK {
		t.Fatalf("GET /static/app.css = %d, want 200", cssRR.Code)
	}
	css := cssRR.Body.String()
	if strings.Contains(css, "<<<<<<<") || strings.Contains(css, ">>>>>>>") {
		t.Fatalf("app.css contains leftover conflict markers")
	}
	for _, want := range []string{".vital-good", ".vital-warning", ".vital-poor", ".ret-tier-1", ".ret-tier-5", ".funnel-step-result"} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing %q", want)
		}
	}
}

func TestPhase5FunnelBarsSVGUTF8Truncation(t *testing.T) {
	longHebrew := strings.Repeat("א", 30)
	longJapanese := strings.Repeat("日", 30)
	svg := string(web.BuildFunnelBarsSVG("en-US", []domain.FunnelStepResult{
		{Type: "path", Value: longHebrew, Visitors: 10, Remaining: 1.0},
		{Type: "path", Value: longJapanese, Visitors: 5, Remaining: 0.5},
	}, domain.FunnelTimesResult{}))
	if !utf8.ValidString(svg) {
		t.Fatalf("BuildFunnelBarsSVG produced invalid UTF-8: %q", svg)
	}
	if !strings.Contains(svg, "…") {
		t.Fatalf("BuildFunnelBarsSVG missing ellipsis on truncated multibyte label")
	}
}

func TestPhase5ReportsReviewFixes(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p5-rev", "p5rev", "p5rev@example.com", "Review Owner", []string{"fathom-users"})
	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Review Site", "review.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}

	// 1. Negative USD and EUR revenue formatting
	now := time.Now().UTC().Add(-2 * time.Hour)
	s1 := uuid.New()
	v1 := uuid.New()
	if err := st.IngestEvents(context.Background(), []store.EventEnvelope{
		{
			EventID:   uuid.New(),
			WebsiteID: site.ID,
			SessionID: s1,
			VisitID:   v1,
			EventType: 2,
			EventName: "refund_usd",
			URLPath:   "/checkout",
			Hostname:  "review.example.com",
			Revenue: &store.RevenueRecord{
				EventName: "refund_usd",
				Currency:  "USD",
				Amount:    -150.0,
			},
			CreatedAt: now,
		},
		{
			EventID:   uuid.New(),
			WebsiteID: site.ID,
			SessionID: s1,
			VisitID:   v1,
			EventType: 2,
			EventName: "refund_eur",
			URLPath:   "/checkout",
			Hostname:  "review.example.com",
			Revenue: &store.RevenueRecord{
				EventName: "refund_eur",
				Currency:  "EUR",
				Amount:    -150.0,
			},
			CreatedAt: now.Add(time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents negative revenue: %v", err)
	}

	base := "/websites/" + site.ID.String() + "/reports"
	usdRR := doReq(t, h.mux, http.MethodGet, base+"?report=revenue&range=7d&currency=USD", owner.RawSessionToken, nil)
	if usdRR.Code != http.StatusOK {
		t.Fatalf("GET negative USD revenue = %d, want 200", usdRR.Code)
	}
	usdHTML := usdRR.Body.String()
	if !strings.Contains(usdHTML, "-$150.00") || strings.Contains(usdHTML, "$-150.00") {
		t.Fatalf("USD negative formatting incorrect in HTML; want -$150.00 without $-150.00")
	}

	eurRR := doReq(t, h.mux, http.MethodGet, base+"?report=revenue&range=7d&currency=EUR", owner.RawSessionToken, nil)
	if eurRR.Code != http.StatusOK {
		t.Fatalf("GET negative EUR revenue = %d, want 200", eurRR.Code)
	}
	if !strings.Contains(eurRR.Body.String(), "EUR -150.00") {
		t.Fatalf("EUR negative formatting incorrect in HTML; want EUR -150.00")
	}

	// 2. Notice flash banners use dedicated created/deleted messages
	noticeCases := []struct {
		notice string
		want   string
	}{
		{"funnel_created", `<div class="alert alert-success" role="status">Funnel created.</div>`},
		{"funnel_deleted", `<div class="alert alert-success" role="status">Funnel deleted.</div>`},
		{"goal_created", `<div class="alert alert-success" role="status">Goal created.</div>`},
		{"goal_deleted", `<div class="alert alert-success" role="status">Goal deleted.</div>`},
	}
	for _, tc := range noticeCases {
		rr := doReq(t, h.mux, http.MethodGet, base+"?report=funnels&notice="+tc.notice, owner.RawSessionToken, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET notice=%s status = %d, want 200", tc.notice, rr.Code)
		}
		if !strings.Contains(rr.Body.String(), tc.want) {
			t.Fatalf("notice=%s missing expected flash banner %q", tc.notice, tc.want)
		}
	}

	// 3. Tab switching preserves active report query params
	f, err := h.svc.CreateFunnel(context.Background(), ownerP, site.ID, "Tab Funnel", "", domain.FunnelParameters{
		Window: 60,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/"},
			{Type: "event", Value: "refund_usd"},
		},
	})
	if err != nil {
		t.Fatalf("CreateFunnel: %v", err)
	}
	g, err := h.svc.CreateGoal(context.Background(), ownerP, site.ID, "Tab Goal", "", domain.GoalParameters{
		Type:  "path",
		Value: "/checkout",
	})
	if err != nil {
		t.Fatalf("CreateGoal: %v", err)
	}

	tabQuery := base + "?report=funnels&range=7d&funnelId=" + f.ID.String() + "&goalId=" + g.ID.String() + "&breakdownField=browser&metric=cls&currency=EUR"
	tabRR := doReq(t, h.mux, http.MethodGet, tabQuery, owner.RawSessionToken, nil)
	if tabRR.Code != http.StatusOK {
		t.Fatalf("GET tab preservation status = %d, want 200", tabRR.Code)
	}
	tabHTML := tabRR.Body.String()
	for _, wantParam := range []string{
		"funnelId=" + f.ID.String(),
		"goalId=" + g.ID.String(),
		"breakdownField=browser",
		"metric=cls",
		"currency=EUR",
	} {
		if !strings.Contains(tabHTML, `report=goals`) || !strings.Contains(tabHTML, wantParam) {
			t.Fatalf("report tabs missing preserved param %q", wantParam)
		}
	}
	// Verify goals tab link itself carries the preserved parameters
	goalsTabMarker := "report=goals"
	idx := strings.Index(tabHTML, goalsTabMarker)
	if idx < 0 {
		t.Fatalf("missing goals report tab link")
	}
	lineStart := strings.LastIndex(tabHTML[:idx], "<a ")
	lineEnd := strings.Index(tabHTML[idx:], "</a>")
	goalsLink := tabHTML[lineStart : idx+lineEnd]
	for _, wantParam := range []string{"funnelId=" + f.ID.String(), "goalId=" + g.ID.String(), "breakdownField=browser", "metric=cls", "currency=EUR"} {
		if !strings.Contains(goalsLink, wantParam) {
			t.Fatalf("goals tab link %q missing preserved param %q", goalsLink, wantParam)
		}
	}

	// 4. Funnel builder max="525600", accessible aria-labelledby, and localized step type badges
	for _, want := range []string{
		`max="525600"`,
		`id="funnelStepNum-0"`,
		`id="funnelStepType-0"`,
		`aria-labelledby="funnelStepNum-0 funnelStepTypeLabel"`,
		`id="funnelStepValue-0"`,
		`aria-labelledby="funnelStepNum-0 funnelStepValueLabel"`,
		`aria-labelledby="funnelStepNum-0 funnelStepDeleteLabel"`,
		`<span class="type-badge">Page path</span>`,
		`<span class="type-badge">Event</span>`,
	} {
		if !strings.Contains(tabHTML, want) {
			t.Fatalf("funnel builder/results HTML missing %q", want)
		}
	}
}
