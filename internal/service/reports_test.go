package service

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func approxReportEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func seedReportsGoldenData(t *testing.T, ctx context.Context, st *MemStore, siteID uuid.UUID) (day0, day1, day2, winStart, winEnd time.Time, sess1, sess2, sess3, sess4 uuid.UUID) {
	t.Helper()

	day0 = time.Date(2026, 5, 10, 10, 0, 0, 0, time.UTC)
	day1 = time.Date(2026, 5, 11, 10, 0, 0, 0, time.UTC)
	day2 = time.Date(2026, 5, 12, 10, 0, 0, 0, time.UTC)
	winStart = time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
	winEnd = time.Date(2026, 5, 12, 23, 59, 59, 0, time.UTC)

	sess1 = uuid.New()
	sess2 = uuid.New()
	sess3 = uuid.New()
	sess4 = uuid.New()

	v1d0 := uuid.New()
	v1d1 := uuid.New()
	v1d2 := uuid.New()
	v2d0 := uuid.New()
	v3d0 := uuid.New()
	v3d1 := uuid.New()
	v4d1 := uuid.New()

	// Previous period revenue (2026-05-08) for comparison period verification.
	prevSess := uuid.New()
	prevVisit := uuid.New()
	prevDay := time.Date(2026, 5, 8, 12, 0, 0, 0, time.UTC)

	batch := []store.EventEnvelope{
		// Previous period session + revenue ($40 USD)
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: prevSess, VisitID: prevVisit,
			EventType: 1, URLPath: "/", Hostname: "reports.example",
			Browser: "Chrome", OS: "Linux", Device: "desktop", Country: "US",
			CreatedAt: prevDay,
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: prevSess, VisitID: prevVisit,
			EventType: 2, EventName: "checkout", URLPath: "/pricing/pro", Hostname: "reports.example",
			Browser: "Chrome", OS: "Linux", Device: "desktop", Country: "US",
			Revenue:   &store.RevenueRecord{EventName: "checkout", Currency: "USD", Amount: 40.0},
			CreatedAt: prevDay.Add(30 * time.Second),
		},

		// --- Session 1 (US, Chrome, desktop): strict funnel / -> /pricing/pro -> checkout(plan=pro, seats=5, $100) ---
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess1, VisitID: v1d0,
			EventType: 1, URLPath: "/", URLQuery: "gclid=g-1",
			UTMSource: "google", UTMMedium: "cpc", UTMCampaign: "spring", UTMContent: "hero", UTMTerm: "analytics",
			ReferrerDomain: "google.com", Hostname: "reports.example", PageTitle: "Home",
			GCLID: "g-1", Browser: "Chrome", OS: "macOS", Device: "desktop", Country: "US", Region: "CA", City: "SF",
			Language: "en-US", DistinctID: "alice", CreatedAt: day0,
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess1, VisitID: v1d0,
			EventType: 1, URLPath: "/pricing/pro", Hostname: "reports.example", PageTitle: "Pricing Pro",
			Browser: "Chrome", OS: "macOS", Device: "desktop", Country: "US", Region: "CA", City: "SF",
			Language: "en-US", DistinctID: "alice", CreatedAt: day0.Add(60 * time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess1, VisitID: v1d0,
			EventType: 2, EventName: "checkout", URLPath: "/pricing/pro", Hostname: "reports.example",
			Browser: "Chrome", OS: "macOS", Device: "desktop", Country: "US", Region: "CA", City: "SF",
			Language: "en-US", DistinctID: "alice",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("pro"), DataType: store.DataTypeString},
				{Key: "seats", NumberValue: numPtr(5), DataType: store.DataTypeNumber},
			},
			Revenue:   &store.RevenueRecord{EventName: "checkout", Currency: "USD", Amount: 100.0},
			CreatedAt: day0.Add(180 * time.Second),
		},
		// Performance event (event_type = 5) must not leak into traffic/funnels/goals/journeys
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess1, VisitID: v1d0,
			EventType: 5, URLPath: "/", PageTitle: "Home", Hostname: "reports.example",
			LCP: numPtr(1200.0), INP: numPtr(50.0), CLS: numPtr(0.02), FCP: numPtr(800.0), TTFB: numPtr(120.0),
			Browser: "Chrome", OS: "macOS", Device: "desktop", Country: "US",
			CreatedAt: day0.Add(5 * time.Second),
		},
		// Session 1 returns Day 1 & Day 2 (sequential "/" -> "/" in v1d1? single "/" then Day 2 "/docs")
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess1, VisitID: v1d1,
			EventType: 1, URLPath: "/", Hostname: "reports.example", PageTitle: "Home",
			Browser: "Chrome", OS: "macOS", Device: "desktop", Country: "US",
			CreatedAt: day1,
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess1, VisitID: v1d2,
			EventType: 1, URLPath: "/docs", Hostname: "reports.example", PageTitle: "Docs",
			Browser: "Chrome", OS: "macOS", Device: "desktop", Country: "US",
			CreatedAt: day2,
		},

		// --- Session 2 (US, Firefox, mobile): non-strict funnel (/ -> /faq -> /pricing/team -> checkout + refund) ---
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess2, VisitID: v2d0,
			EventType: 1, URLPath: "/", URLQuery: "utm_source=newsletter",
			UTMSource: "newsletter", UTMMedium: "email", UTMCampaign: "may_digest",
			ReferrerDomain: "mail.yahoo.com", Hostname: "reports.example", PageTitle: "Home",
			Browser: "Firefox", OS: "iOS", Device: "mobile", Country: "US", Region: "NY", City: "NYC",
			Language: "en-GB", DistinctID: "bob", CreatedAt: day0.Add(1 * time.Hour),
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess2, VisitID: v2d0,
			EventType: 1, URLPath: "/faq", Hostname: "reports.example", PageTitle: "FAQ",
			Browser: "Firefox", OS: "iOS", Device: "mobile", Country: "US", Region: "NY", City: "NYC",
			CreatedAt: day0.Add(1*time.Hour + 30*time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess2, VisitID: v2d0,
			EventType: 1, URLPath: "/pricing/team", Hostname: "reports.example", PageTitle: "Pricing Team",
			Browser: "Firefox", OS: "iOS", Device: "mobile", Country: "US", Region: "NY", City: "NYC",
			CreatedAt: day0.Add(1*time.Hour + 90*time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess2, VisitID: v2d0,
			EventType: 2, EventName: "checkout", URLPath: "/pricing/team", Hostname: "reports.example",
			Browser: "Firefox", OS: "iOS", Device: "mobile", Country: "US", Region: "NY", City: "NYC",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("pro_annual"), DataType: store.DataTypeString},
				{Key: "seats", NumberValue: numPtr(10), DataType: store.DataTypeNumber},
			},
			Revenue:   &store.RevenueRecord{EventName: "checkout", Currency: "usd", Amount: 50.0},
			CreatedAt: day0.Add(1*time.Hour + 150*time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess2, VisitID: v2d0,
			EventType: 2, EventName: "refund", URLPath: "/pricing/team", Hostname: "reports.example",
			Browser: "Firefox", OS: "iOS", Device: "mobile", Country: "US", Region: "NY", City: "NYC",
			Revenue:   &store.RevenueRecord{EventName: "refund", Currency: "USD", Amount: -10.0},
			CreatedAt: day0.Add(1*time.Hour + 200*time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess2, VisitID: v2d0,
			EventType: 5, URLPath: "/pricing/team", PageTitle: "Pricing Team", Hostname: "reports.example",
			LCP: numPtr(2600.0), INP: numPtr(150.0), CLS: numPtr(0.12), FCP: numPtr(1400.0), TTFB: numPtr(300.0),
			Browser: "Firefox", OS: "iOS", Device: "mobile", Country: "US",
			CreatedAt: day0.Add(1*time.Hour + 95*time.Second),
		},

		// --- Session 3 (DE, Chrome, desktop): Day 0 single bounce on /, Day 1 returns + EUR 80 ---
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess3, VisitID: v3d0,
			EventType: 1, URLPath: "/", ReferrerDomain: "reddit.com", Hostname: "reports.example", PageTitle: "Home",
			Browser: "Chrome", OS: "Linux", Device: "desktop", Country: "DE", Region: "BE", City: "Berlin",
			Language: "de-DE", CreatedAt: day0.Add(2 * time.Hour),
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess3, VisitID: v3d1,
			EventType: 1, URLPath: "/", Hostname: "reports.example", PageTitle: "Home",
			UTMSource: "google", UTMMedium: "organic",
			Browser: "Chrome", OS: "Linux", Device: "desktop", Country: "DE", Region: "BE", City: "Berlin",
			CreatedAt: day1.Add(2 * time.Hour),
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess3, VisitID: v3d1,
			EventType: 2, EventName: "checkout", URLPath: "/pricing/pro", Hostname: "reports.example",
			Browser: "Chrome", OS: "Linux", Device: "desktop", Country: "DE", Region: "BE", City: "Berlin",
			Revenue:   &store.RevenueRecord{EventName: "checkout", Currency: "EUR", Amount: 80.0},
			CreatedAt: day1.Add(2*time.Hour + 40*time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess3, VisitID: v3d0,
			EventType: 5, URLPath: "/", PageTitle: "Home", Hostname: "reports.example",
			LCP: numPtr(1800.0), INP: numPtr(90.0), CLS: numPtr(0.05), FCP: numPtr(1000.0), TTFB: numPtr(200.0),
			Browser: "Chrome", OS: "Linux", Device: "desktop", Country: "DE",
			CreatedAt: day0.Add(2*time.Hour + 5*time.Second),
		},

		// --- Session 4 (CA, Safari, mobile): Day 1 fbclid -> / -> /pricing/pro -> checkout(plan=free) ---
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess4, VisitID: v4d1,
			EventType: 1, URLPath: "/", URLQuery: "fbclid=fb-99",
			UTMSource: "facebook", UTMMedium: "paid_social", UTMCampaign: "retarget",
			ReferrerDomain: "facebook.com", Hostname: "reports.example", PageTitle: "Home",
			FBCLID: "fb-99", Browser: "Safari", OS: "iOS", Device: "mobile", Country: "CA", Region: "ON", City: "Toronto",
			CreatedAt: day1.Add(3 * time.Hour),
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess4, VisitID: v4d1,
			EventType: 1, URLPath: "/pricing/pro", Hostname: "reports.example", PageTitle: "Pricing Pro",
			Browser: "Safari", OS: "iOS", Device: "mobile", Country: "CA", Region: "ON", City: "Toronto",
			CreatedAt: day1.Add(3*time.Hour + 20*time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: siteID, SessionID: sess4, VisitID: v4d1,
			EventType: 2, EventName: "checkout", URLPath: "/pricing/pro", Hostname: "reports.example",
			Browser: "Safari", OS: "iOS", Device: "mobile", Country: "CA", Region: "ON", City: "Toronto",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("free"), DataType: store.DataTypeString},
			},
			CreatedAt: day1.Add(3*time.Hour + 40*time.Second),
		},
	}

	if err := st.IngestEvents(ctx, batch); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}
	return
}

func TestReportsRBACAndValidation(t *testing.T) {
	ctx, svc, st, now, ownerP, memberP, viewerP, outsiderP, site := setupAnalyticsTestPrincipals(t)
	_, _, _, winStart, winEnd, _, _, _, _ := seedReportsGoldenData(t, ctx, st, site.ID)
	*now = winEnd.Add(time.Hour)

	baseFilter := store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   winStart,
		EndAt:     winEnd,
		Timezone:  "UTC",
		Unit:      "day",
	}
	validFunnelParams := domain.FunnelParameters{
		Window: 30,
		Strict: false,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/"},
			{Type: "event", Value: "checkout"},
		},
	}
	validGoalParams := domain.GoalParameters{Type: "path", Value: "/pricing/*"}

	// Outsider gets ErrNotFound on all report CRUD & analytics methods (even with invalid params).
	if _, _, err := svc.ListFunnels(ctx, outsiderP, site.ID, "", 1, 10); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider ListFunnels, got %v", err)
	}
	if _, err := svc.CreateFunnel(ctx, outsiderP, site.ID, "F", "", validFunnelParams); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider CreateFunnel, got %v", err)
	}
	invalidFunnelParams := domain.FunnelParameters{Window: 0, Steps: validFunnelParams.Steps[:1]}
	if _, err := svc.GetFunnelStats(ctx, outsiderP, invalidFunnelParams, baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetFunnelStats with invalid params, got %v", err)
	}
	if _, err := svc.GetFunnelChart(ctx, outsiderP, invalidFunnelParams, baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetFunnelChart with invalid params, got %v", err)
	}
	if _, err := svc.GetFunnelBreakdown(ctx, outsiderP, invalidFunnelParams, "city", baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetFunnelBreakdown with invalid params, got %v", err)
	}
	if _, err := svc.GetFunnelTimes(ctx, outsiderP, invalidFunnelParams, baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetFunnelTimes with invalid params, got %v", err)
	}
	if _, _, err := svc.ListGoals(ctx, outsiderP, site.ID, "", 1, 10); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider ListGoals, got %v", err)
	}
	if _, err := svc.CreateGoal(ctx, outsiderP, site.ID, "G", "", validGoalParams); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider CreateGoal, got %v", err)
	}
	invalidGoalParams := domain.GoalParameters{Type: "click", Value: ""}
	if _, err := svc.GetGoalStats(ctx, outsiderP, invalidGoalParams, baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetGoalStats with invalid params, got %v", err)
	}
	if _, err := svc.GetGoalSummary(ctx, outsiderP, invalidGoalParams, baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetGoalSummary with invalid params, got %v", err)
	}
	if _, err := svc.GetGoalChart(ctx, outsiderP, invalidGoalParams, baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetGoalChart with invalid params, got %v", err)
	}
	if _, err := svc.GetGoalBreakdown(ctx, outsiderP, invalidGoalParams, "region", baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetGoalBreakdown with invalid params, got %v", err)
	}
	if _, err := svc.GetWebsiteJourney(ctx, outsiderP, 1, "", "", baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetWebsiteJourney with invalid steps, got %v", err)
	}
	if _, err := svc.GetWebsiteRetention(ctx, outsiderP, baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetWebsiteRetention, got %v", err)
	}
	if _, err := svc.GetWebsiteBreakdown(ctx, outsiderP, []string{"bogus"}, baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetWebsiteBreakdown with invalid field, got %v", err)
	}
	if _, err := svc.GetWebsiteAttribution(ctx, outsiderP, "linear", "click", "", baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetWebsiteAttribution with invalid params, got %v", err)
	}
	if _, err := svc.GetWebsiteUTMMetrics(ctx, outsiderP, "bogus", baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetWebsiteUTMMetrics with invalid type, got %v", err)
	}
	badCompareFilter := baseFilter
	badCompareFilter.Compare = "bad"
	if _, err := svc.GetRevenueStats(ctx, outsiderP, "", badCompareFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetRevenueStats with empty currency/bad compare, got %v", err)
	}
	if _, err := svc.GetRevenueChart(ctx, outsiderP, "", baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetRevenueChart with empty currency, got %v", err)
	}
	if _, err := svc.GetRevenueMetrics(ctx, outsiderP, "", "city", baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetRevenueMetrics with invalid params, got %v", err)
	}
	if _, _, _, err := svc.ListRevenueSessions(ctx, outsiderP, "", baseFilter, 1, 10, 100); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider ListRevenueSessions with empty currency, got %v", err)
	}
	if _, err := svc.GetPerformanceStats(ctx, outsiderP, "fid", baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetPerformanceStats with invalid metric, got %v", err)
	}
	if _, err := svc.GetPerformanceChart(ctx, outsiderP, "fid", baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetPerformanceChart with invalid metric, got %v", err)
	}
	if _, err := svc.GetPerformanceMetrics(ctx, outsiderP, "fid", "country", baseFilter); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetPerformanceMetrics with invalid params, got %v", err)
	}
	// Owner/member still receives ErrValidation for the same invalid parameters.
	if _, err := svc.GetFunnelStats(ctx, memberP, invalidFunnelParams, baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for member GetFunnelStats with invalid params, got %v", err)
	}
	if _, err := svc.GetGoalStats(ctx, memberP, invalidGoalParams, baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for member GetGoalStats with invalid params, got %v", err)
	}
	if _, err := svc.GetRevenueStats(ctx, memberP, "USD", badCompareFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for member GetRevenueStats with invalid compare, got %v", err)
	}

	// Viewer (read-only) gets ErrForbidden on Funnel/Goal mutations, but succeeds on reads.
	if _, err := svc.CreateFunnel(ctx, viewerP, site.ID, "F", "", validFunnelParams); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer CreateFunnel, got %v", err)
	}
	if _, err := svc.UpdateFunnel(ctx, viewerP, site.ID, uuid.New(), "F", "", validFunnelParams); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer UpdateFunnel, got %v", err)
	}
	if err := svc.DeleteFunnel(ctx, viewerP, site.ID, uuid.New()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer DeleteFunnel, got %v", err)
	}
	if _, err := svc.CreateGoal(ctx, viewerP, site.ID, "G", "", validGoalParams); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer CreateGoal, got %v", err)
	}
	if _, err := svc.UpdateGoal(ctx, viewerP, site.ID, uuid.New(), "G", "", validGoalParams); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer UpdateGoal, got %v", err)
	}
	if err := svc.DeleteGoal(ctx, viewerP, site.ID, uuid.New()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer DeleteGoal, got %v", err)
	}
	if _, err := svc.GetFunnelStats(ctx, viewerP, validFunnelParams, baseFilter); err != nil {
		t.Fatalf("expected viewer GetFunnelStats to succeed, got %v", err)
	}
	if _, err := svc.GetGoalStats(ctx, viewerP, validGoalParams, baseFilter); err != nil {
		t.Fatalf("expected viewer GetGoalStats to succeed, got %v", err)
	}

	// Member can write funnels & goals; cross-website access returns ErrNotFound even for owner.
	mf, err := svc.CreateFunnel(ctx, memberP, site.ID, "Member Funnel", "desc", validFunnelParams)
	if err != nil {
		t.Fatalf("member CreateFunnel failed: %v", err)
	}
	mg, err := svc.CreateGoal(ctx, memberP, site.ID, "Member Goal", "desc", validGoalParams)
	if err != nil {
		t.Fatalf("member CreateGoal failed: %v", err)
	}
	siteB, err := svc.CreateWebsite(ctx, ownerP, "Site B", "siteb.example", nil)
	if err != nil {
		t.Fatalf("CreateWebsite Site B failed: %v", err)
	}
	if _, err := svc.GetFunnel(ctx, ownerP, siteB.ID, mf.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-website GetFunnel, got %v", err)
	}
	if _, err := svc.UpdateFunnel(ctx, ownerP, siteB.ID, mf.ID, "Cross", "", validFunnelParams); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-website UpdateFunnel, got %v", err)
	}
	if err := svc.DeleteFunnel(ctx, ownerP, siteB.ID, mf.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-website DeleteFunnel, got %v", err)
	}
	if _, err := svc.GetGoal(ctx, ownerP, siteB.ID, mg.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-website GetGoal, got %v", err)
	}
	if _, err := svc.UpdateGoal(ctx, ownerP, siteB.ID, mg.ID, "Cross", "", validGoalParams); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-website UpdateGoal, got %v", err)
	}
	if err := svc.DeleteGoal(ctx, ownerP, siteB.ID, mg.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-website DeleteGoal, got %v", err)
	}
	if err := svc.DeleteFunnel(ctx, ownerP, site.ID, mf.ID); err != nil {
		t.Fatalf("owner DeleteFunnel failed: %v", err)
	}
	if err := svc.DeleteGoal(ctx, ownerP, site.ID, mg.ID); err != nil {
		t.Fatalf("owner DeleteGoal failed: %v", err)
	}

	// Rune-based name/description validation (200 Japanese/Hebrew runes succeed despite >200 UTF-8 bytes; 201 fails).
	jp200 := strings.Repeat("あ", 200) // 600 bytes, 200 runes
	he500 := strings.Repeat("א", 500) // 1000 bytes, 500 runes
	runeFunnel, err := svc.CreateFunnel(ctx, ownerP, site.ID, jp200, he500, validFunnelParams)
	if err != nil {
		t.Fatalf("expected 200-rune Japanese name / 500-rune Hebrew description to succeed, got %v", err)
	}
	_ = svc.DeleteFunnel(ctx, ownerP, site.ID, runeFunnel.ID)
	if _, err := svc.CreateFunnel(ctx, ownerP, site.ID, strings.Repeat("あ", 201), "", validFunnelParams); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for 201-rune Japanese funnel name, got %v", err)
	}
	if _, err := svc.CreateFunnel(ctx, ownerP, site.ID, "Valid", strings.Repeat("א", 501), validFunnelParams); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for 501-rune Hebrew funnel description, got %v", err)
	}

	// Validation errors.
	longName := strings.Repeat("a", 201)
	longDesc := strings.Repeat("d", 501)
	if _, err := svc.CreateFunnel(ctx, ownerP, site.ID, "   ", "", validFunnelParams); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty funnel name, got %v", err)
	}
	if _, err := svc.CreateFunnel(ctx, ownerP, site.ID, longName, "", validFunnelParams); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for >200 funnel name, got %v", err)
	}
	if _, err := svc.CreateFunnel(ctx, ownerP, site.ID, "Valid", longDesc, validFunnelParams); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for >500 funnel description, got %v", err)
	}
	if _, err := svc.CreateFunnel(ctx, ownerP, site.ID, "Valid", "", domain.FunnelParameters{Window: 0, Steps: validFunnelParams.Steps}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for window <= 0, got %v", err)
	}
	if _, err := svc.CreateFunnel(ctx, ownerP, site.ID, "Valid", "", domain.FunnelParameters{Window: 999999999, Steps: validFunnelParams.Steps}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for window overflow, got %v", err)
	}
	if _, err := svc.GetFunnelStats(ctx, ownerP, domain.FunnelParameters{Window: 999999999, Steps: validFunnelParams.Steps}, baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for ad-hoc window overflow, got %v", err)
	}
	if _, err := svc.CreateFunnel(ctx, ownerP, site.ID, "Valid", "", domain.FunnelParameters{Window: 10, Steps: validFunnelParams.Steps[:1]}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for <2 steps, got %v", err)
	}
	nineSteps := make([]domain.FunnelStep, 9)
	for i := range nineSteps {
		nineSteps[i] = domain.FunnelStep{Type: "path", Value: "/a"}
	}
	if _, err := svc.CreateFunnel(ctx, ownerP, site.ID, "Valid", "", domain.FunnelParameters{Window: 10, Steps: nineSteps}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for >8 steps, got %v", err)
	}
	if _, err := svc.GetFunnelStats(ctx, ownerP, domain.FunnelParameters{
		Window: 10,
		Steps: []domain.FunnelStep{
			{Type: "click", Value: "/"},
			{Type: "path", Value: "/a"},
		},
	}, baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for bad step type, got %v", err)
	}
	if _, err := svc.GetFunnelStats(ctx, ownerP, domain.FunnelParameters{
		Window: 10,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/"},
			{Type: "event", Value: "checkout", Filters: []domain.FunnelStepFilter{{Property: "plan", Operator: "gt", Value: "1"}}},
		},
	}, baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for bad funnel step filter operator, got %v", err)
	}
	if _, err := svc.GetFunnelBreakdown(ctx, ownerP, validFunnelParams, "city", baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for funnel breakdown city, got %v", err)
	}

	if _, err := svc.CreateGoal(ctx, ownerP, site.ID, "", "", validGoalParams); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty goal name, got %v", err)
	}
	if _, err := svc.CreateGoal(ctx, ownerP, site.ID, "G", longDesc, validGoalParams); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for >500 goal description, got %v", err)
	}
	if _, err := svc.CreateGoal(ctx, ownerP, site.ID, "G", "", domain.GoalParameters{Type: "bad", Value: "/"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for bad goal type, got %v", err)
	}
	if _, err := svc.GetGoalBreakdown(ctx, ownerP, validGoalParams, "region", baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for goal breakdown region, got %v", err)
	}

	if _, err := svc.GetWebsiteJourney(ctx, ownerP, 1, "", "", baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for journey steps=1, got %v", err)
	}
	if _, err := svc.GetWebsiteJourney(ctx, ownerP, 8, "", "", baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for journey steps=8, got %v", err)
	}
	if _, err := svc.GetWebsiteBreakdown(ctx, ownerP, nil, baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty breakdown fields, got %v", err)
	}
	if _, err := svc.GetWebsiteBreakdown(ctx, ownerP, []string{"country", "channel"}, baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid breakdown field channel, got %v", err)
	}
	if _, err := svc.GetWebsiteAttribution(ctx, ownerP, "", "event", "checkout", baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty attribution model, got %v", err)
	}
	if _, err := svc.GetWebsiteAttribution(ctx, ownerP, "first-click", "click", "checkout", baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for bad attribution stepType, got %v", err)
	}
	if _, err := svc.GetWebsiteAttribution(ctx, ownerP, "first-click", "event", " ", baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty attribution stepValue, got %v", err)
	}
	if _, err := svc.GetWebsiteUTMMetrics(ctx, ownerP, "utmSource", baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid utmType, got %v", err)
	}
	if _, err := svc.GetRevenueStats(ctx, ownerP, " ", baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty currency, got %v", err)
	}
	if _, err := svc.GetRevenueStats(ctx, ownerP, "TOOLONGCURRENCY", baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for >10 currency, got %v", err)
	}
	if _, err := svc.GetRevenueMetrics(ctx, ownerP, "USD", "city", baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid revenue metricType, got %v", err)
	}
	if _, err := svc.GetPerformanceStats(ctx, ownerP, "fid", baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid performance metric, got %v", err)
	}
	if _, err := svc.GetPerformanceMetrics(ctx, ownerP, "lcp", "country", baseFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid performance metricType, got %v", err)
	}
}

func TestReportsGoldenCalculations(t *testing.T) {
	ctx, svc, st, now, ownerP, _, _, _, site := setupAnalyticsTestPrincipals(t)
	day0, day1, _, winStart, winEnd, sess1, _, _, _ := seedReportsGoldenData(t, ctx, st, site.ID)
	*now = winEnd.Add(time.Hour)

	baseFilter := store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   winStart,
		EndAt:     winEnd,
		Timezone:  "UTC",
		Unit:      "day",
	}

	// 1. Funnels CRUD + Analytics
	createdFunnel, err := svc.CreateFunnel(ctx, ownerP, site.ID, "  Checkout Funnel  ", "  Landing to checkout  ", domain.FunnelParameters{
		Window: 30,
		Strict: true,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/"},
			{Type: "path", Value: "/pricing/*"},
			{Type: "event", Value: "checkout", Filters: []domain.FunnelStepFilter{{Property: "plan", Operator: "c", Value: "pro"}}},
		},
	})
	if err != nil {
		t.Fatalf("CreateFunnel failed: %v", err)
	}
	if createdFunnel.Name != "Checkout Funnel" || createdFunnel.Description != "Landing to checkout" {
		t.Fatalf("expected trimmed funnel name/desc, got %+v", createdFunnel)
	}
	gotFunnel, err := svc.GetFunnel(ctx, ownerP, site.ID, createdFunnel.ID)
	if err != nil || gotFunnel.ID != createdFunnel.ID {
		t.Fatalf("GetFunnel failed: %+v err=%v", gotFunnel, err)
	}
	funnelsList, fTotal, err := svc.ListFunnels(ctx, ownerP, site.ID, "checkout", 1, 10)
	if err != nil || fTotal != 1 || len(funnelsList) != 1 {
		t.Fatalf("ListFunnels failed: total=%d len=%d err=%v", fTotal, len(funnelsList), err)
	}
	updatedFunnel, err := svc.UpdateFunnel(ctx, ownerP, site.ID, createdFunnel.ID, "Checkout v2", "Updated", domain.FunnelParameters{
		Window: 15,
		Strict: false,
		Steps:  createdFunnel.Parameters.Steps,
	})
	if err != nil || updatedFunnel.Name != "Checkout v2" || !updatedFunnel.CreatedAt.Equal(createdFunnel.CreatedAt) {
		t.Fatalf("UpdateFunnel failed: %+v err=%v", updatedFunnel, err)
	}

	nonStrictParams := domain.FunnelParameters{
		Window: 30,
		Strict: false,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/"},
			{Type: "path", Value: "/pricing/*"},
			{Type: "event", Value: "checkout", Filters: []domain.FunnelStepFilter{{Property: "plan", Operator: "c", Value: "pro"}}},
		},
	}
	nonStrictStats, err := svc.GetFunnelStats(ctx, ownerP, nonStrictParams, baseFilter)
	if err != nil {
		t.Fatalf("GetFunnelStats non-strict failed: %v", err)
	}
	if len(nonStrictStats) != 3 || nonStrictStats[0].Visitors != 4 || nonStrictStats[1].Visitors != 3 || nonStrictStats[2].Visitors != 2 {
		t.Fatalf("unexpected non-strict funnel stats: %+v", nonStrictStats)
	}
	if nonStrictStats[0].Dropoff != nil || nonStrictStats[1].Dropped != 1 || nonStrictStats[2].Dropped != 1 || !approxReportEqual(nonStrictStats[2].Remaining, 0.5, 0.001) {
		t.Fatalf("unexpected non-strict dropoff/remaining: %+v", nonStrictStats)
	}

	strictParams := nonStrictParams
	strictParams.Strict = true
	strictStats, err := svc.GetFunnelStats(ctx, ownerP, strictParams, baseFilter)
	if err != nil || strictStats[0].Visitors != 4 || strictStats[1].Visitors != 2 || strictStats[2].Visitors != 1 {
		t.Fatalf("unexpected strict funnel stats: %+v err=%v", strictStats, err)
	}

	// Narrow 1-minute window drops step 3 (120s > 60s)
	narrowParams := strictParams
	narrowParams.Window = 1
	narrowStats, err := svc.GetFunnelStats(ctx, ownerP, narrowParams, baseFilter)
	if err != nil || narrowStats[1].Visitors != 2 || narrowStats[2].Visitors != 0 {
		t.Fatalf("unexpected narrow window funnel stats: %+v err=%v", narrowStats, err)
	}

	// Numeric property filter seats=5
	numStats, err := svc.GetFunnelStats(ctx, ownerP, domain.FunnelParameters{
		Window: 30,
		Strict: false,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/"},
			{Type: "event", Value: "checkout", Filters: []domain.FunnelStepFilter{{Property: "seats", Operator: "eq", Value: "5"}}},
		},
	}, baseFilter)
	if err != nil || numStats[1].Visitors != 1 {
		t.Fatalf("expected seats=5 to match 1 visitor, got %+v err=%v", numStats, err)
	}

	fChart, err := svc.GetFunnelChart(ctx, ownerP, nonStrictParams, baseFilter)
	if err != nil || len(fChart) != 2 {
		t.Fatalf("GetFunnelChart failed: len=%d err=%v data=%+v", len(fChart), err, fChart)
	}
	if fChart[0].T != "2026-05-10T00:00:00Z" || fChart[0].Entered != 3 || fChart[0].Converted != 2 {
		t.Fatalf("unexpected day0 funnel chart point: %+v", fChart[0])
	}
	if fChart[1].T != "2026-05-11T00:00:00Z" || fChart[1].Entered != 1 || fChart[1].Converted != 0 {
		t.Fatalf("unexpected day1 funnel chart point: %+v", fChart[1])
	}

	fTimes, err := svc.GetFunnelTimes(ctx, ownerP, strictParams, baseFilter)
	if err != nil {
		t.Fatalf("GetFunnelTimes failed: %v", err)
	}
	if fTimes.Total == nil || *fTimes.Total != 180 || len(fTimes.Steps) != 3 ||
		fTimes.Steps[0] != nil || fTimes.Steps[1] == nil || *fTimes.Steps[1] != 20 ||
		fTimes.Steps[2] == nil || *fTimes.Steps[2] != 120 {
		t.Fatalf("unexpected GetFunnelTimes: %+v", fTimes)
	}

	fBreakdown, err := svc.GetFunnelBreakdown(ctx, ownerP, nonStrictParams, "country", baseFilter)
	if err != nil || len(fBreakdown) != 3 || fBreakdown[0].Name != "US" || !slices.Equal(fBreakdown[0].Visitors, []int64{2, 2, 2}) {
		t.Fatalf("unexpected GetFunnelBreakdown: %+v err=%v", fBreakdown, err)
	}

	// 2. Goals CRUD + Analytics
	createdGoal, err := svc.CreateGoal(ctx, ownerP, site.ID, "Pro Pricing View", "Visited /pricing/*", domain.GoalParameters{Type: "path", Value: "/pricing/*"})
	if err != nil {
		t.Fatalf("CreateGoal failed: %v", err)
	}
	gotGoal, err := svc.GetGoal(ctx, ownerP, site.ID, createdGoal.ID)
	if err != nil || gotGoal.Parameters.Value != "/pricing/*" {
		t.Fatalf("GetGoal failed: %+v err=%v", gotGoal, err)
	}
	goalsList, gTotal, err := svc.ListGoals(ctx, ownerP, site.ID, "Pricing", 1, 10)
	if err != nil || gTotal != 1 || len(goalsList) != 1 {
		t.Fatalf("ListGoals failed: total=%d len=%d err=%v", gTotal, len(goalsList), err)
	}
	updatedGoal, err := svc.UpdateGoal(ctx, ownerP, site.ID, createdGoal.ID, "Checkout Goal", "", domain.GoalParameters{Type: "event", Value: "checkout"})
	if err != nil || updatedGoal.Parameters.Type != "event" {
		t.Fatalf("UpdateGoal failed: %+v err=%v", updatedGoal, err)
	}

	gStats, err := svc.GetGoalStats(ctx, ownerP, updatedGoal.Parameters, baseFilter)
	if err != nil || gStats.Num != 4 || gStats.Total != 4 {
		t.Fatalf("unexpected GetGoalStats: %+v err=%v", gStats, err)
	}
	gSummary, err := svc.GetGoalSummary(ctx, ownerP, updatedGoal.Parameters, baseFilter)
	if err != nil || gSummary.Completions != 4 || gSummary.Median == nil {
		t.Fatalf("unexpected GetGoalSummary: %+v err=%v", gSummary, err)
	}
	gChart, err := svc.GetGoalChart(ctx, ownerP, updatedGoal.Parameters, baseFilter)
	if err != nil || len(gChart) != 2 || gChart[0].Entered != 3 || gChart[0].Converted != 3 {
		t.Fatalf("unexpected GetGoalChart: %+v err=%v", gChart, err)
	}
	gBreakdown, err := svc.GetGoalBreakdown(ctx, ownerP, domain.GoalParameters{Type: "path", Value: "/pricing/*"}, "country", baseFilter)
	if err != nil || len(gBreakdown) != 3 {
		t.Fatalf("unexpected GetGoalBreakdown: %+v err=%v", gBreakdown, err)
	}

	// 3. Journeys
	journeys, err := svc.GetWebsiteJourney(ctx, ownerP, 4, "/", "checkout", baseFilter)
	if err != nil || len(journeys) == 0 {
		t.Fatalf("GetWebsiteJourney failed: %+v err=%v", journeys, err)
	}
	foundStrictSeq := false
	for _, j := range journeys {
		if slices.Equal(j.Items, []string{"/", "/pricing/pro", "checkout"}) && j.Count == 2 {
			foundStrictSeq = true
		}
	}
	if !foundStrictSeq {
		t.Fatalf("expected [/, /pricing/pro, checkout] count=2 in journeys: %+v", journeys)
	}

	// 4. Retention
	retention, err := svc.GetWebsiteRetention(ctx, ownerP, baseFilter)
	if err != nil {
		t.Fatalf("GetWebsiteRetention failed: %v", err)
	}
	var gotDay0, gotDay1, gotDay2 bool
	for _, r := range retention {
		if r.Date == "2026-05-10T00:00:00Z" {
			switch r.Day {
			case 0:
				gotDay0 = r.Visitors == 3 && r.ReturnVisitors == 3 && approxReportEqual(r.Percentage, 100.0, 0.01)
			case 1:
				gotDay1 = r.Visitors == 3 && r.ReturnVisitors == 2 && approxReportEqual(r.Percentage, 66.666, 0.1)
			case 2:
				gotDay2 = r.Visitors == 3 && r.ReturnVisitors == 1 && approxReportEqual(r.Percentage, 33.333, 0.1)
			}
		}
	}
	if !gotDay0 || !gotDay1 || !gotDay2 {
		t.Fatalf("unexpected retention rows: %+v", retention)
	}

	// 5. Breakdown
	bdRows, err := svc.GetWebsiteBreakdown(ctx, ownerP, []string{"country", "browser"}, baseFilter)
	if err != nil || len(bdRows) == 0 || bdRows[0].Fields["country"] == "" || bdRows[0].Visitors == 0 || bdRows[0].Views == 0 {
		t.Fatalf("unexpected GetWebsiteBreakdown: %+v err=%v", bdRows, err)
	}

	// 6. Attribution (first-click vs last-click)
	attrFirst, err := svc.GetWebsiteAttribution(ctx, ownerP, "first-click", "event", "checkout", baseFilter)
	if err != nil || attrFirst.Total.Visitors != 4 || attrFirst.Total.Pageviews != 4 || len(attrFirst.PaidAds) < 2 {
		t.Fatalf("unexpected GetWebsiteAttribution first-click: %+v err=%v", attrFirst, err)
	}
	attrLast, err := svc.GetWebsiteAttribution(ctx, ownerP, "last-click", "event", "checkout", baseFilter)
	if err != nil || attrLast.Total.Visitors != 4 {
		t.Fatalf("unexpected GetWebsiteAttribution last-click: %+v err=%v", attrLast, err)
	}

	// 7. UTM Metrics (event_type = 1 only)
	utmSources, err := svc.GetWebsiteUTMMetrics(ctx, ownerP, "utm_source", baseFilter)
	if err != nil || len(utmSources) != 3 || utmSources[0].UTM != "google" || utmSources[0].Views != 2 {
		t.Fatalf("unexpected GetWebsiteUTMMetrics: %+v err=%v", utmSources, err)
	}

	// 8. Revenue + Comparison
	revStats, err := svc.GetRevenueStats(ctx, ownerP, " usd ", baseFilter)
	if err != nil {
		t.Fatalf("GetRevenueStats failed: %v", err)
	}
	if !approxReportEqual(revStats.Sum, 140.0, 0.001) || revStats.Count != 2 || revStats.UniqueCount != 2 ||
		!approxReportEqual(revStats.Average, 70.0, 0.001) || !approxReportEqual(revStats.ARPU, 35.0, 0.001) {
		t.Fatalf("unexpected current GetRevenueStats: %+v", revStats.RevenueStats)
	}
	if !approxReportEqual(revStats.Comparison.Sum, 40.0, 0.001) || revStats.Comparison.Count != 1 {
		t.Fatalf("unexpected comparison GetRevenueStats: %+v", revStats.Comparison)
	}

	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: uuid.New(), VisitID: uuid.New(),
			EventType: 2, EventName: "checkout", URLPath: "/pricing/pro", Hostname: "reports.example",
			Revenue:   &store.RevenueRecord{EventName: "checkout", Currency: "USD", Amount: 75.0},
			CreatedAt: day0.AddDate(-1, 0, 0),
		},
	}); err != nil {
		t.Fatalf("IngestEvents YoY failed: %v", err)
	}
	yoyFilter := baseFilter
	yoyFilter.Compare = "yoy"
	revStatsYoY, err := svc.GetRevenueStats(ctx, ownerP, "USD", yoyFilter)
	if err != nil {
		t.Fatalf("GetRevenueStats(yoy) failed: %v", err)
	}
	if !approxReportEqual(revStatsYoY.Sum, 140.0, 0.001) || !approxReportEqual(revStatsYoY.Comparison.Sum, 75.0, 0.001) || revStatsYoY.Comparison.Count != 1 {
		t.Fatalf("unexpected YoY GetRevenueStats: %+v", revStatsYoY)
	}

	revChart, err := svc.GetRevenueChart(ctx, ownerP, "USD", baseFilter)
	if err != nil || len(revChart) != 2 {
		t.Fatalf("unexpected GetRevenueChart: %+v err=%v", revChart, err)
	}
	revCountries, err := svc.GetRevenueMetrics(ctx, ownerP, "USD", "country", baseFilter)
	if err != nil || len(revCountries) != 1 || revCountries[0].Name != "US" || !approxReportEqual(revCountries[0].Value, 140.0, 0.001) {
		t.Fatalf("unexpected GetRevenueMetrics(country): %+v err=%v", revCountries, err)
	}
	revRegions, err := svc.GetRevenueMetrics(ctx, ownerP, "USD", "region", baseFilter)
	if err != nil || len(revRegions) != 2 || revRegions[0].Country != "US" {
		t.Fatalf("unexpected GetRevenueMetrics(region): %+v err=%v", revRegions, err)
	}
	revRefs, err := svc.GetRevenueMetrics(ctx, ownerP, "USD", "referrer", baseFilter)
	if err != nil || len(revRefs) != 2 {
		t.Fatalf("unexpected GetRevenueMetrics(referrer): %+v err=%v", revRefs, err)
	}
	revChannels, err := svc.GetRevenueMetrics(ctx, ownerP, "USD", "channel", baseFilter)
	if err != nil || len(revChannels) != 2 {
		t.Fatalf("unexpected GetRevenueMetrics(channel): %+v err=%v", revChannels, err)
	}
	revSessions, revTotal, isCapped, err := svc.ListRevenueSessions(ctx, ownerP, "USD", baseFilter, 1, 10, 100)
	if err != nil || revTotal != 2 || len(revSessions) != 2 || isCapped {
		t.Fatalf("unexpected ListRevenueSessions: len=%d total=%d capped=%v err=%v", len(revSessions), revTotal, isCapped, err)
	}
	searchF := baseFilter
	searchF.Search = "alice"
	revSearched, revSearchedTotal, _, err := svc.ListRevenueSessions(ctx, ownerP, "USD", searchF, 1, 10, 100)
	if err != nil || revSearchedTotal != 1 || len(revSearched) != 1 || revSearched[0].ID != sess1 {
		t.Fatalf("unexpected ListRevenueSessions(search=alice): %+v err=%v", revSearched, err)
	}

	// 9. Web Performance (Core Web Vitals; empty metric defaults to "lcp")
	perfStats, err := svc.GetPerformanceStats(ctx, ownerP, "", baseFilter)
	if err != nil {
		t.Fatalf("GetPerformanceStats failed: %v", err)
	}
	if perfStats.Count != 3 || !approxReportEqual(perfStats.LCP.P50, 1800.0, 0.01) || !approxReportEqual(perfStats.LCP.P75, 2200.0, 0.01) ||
		!approxReportEqual(perfStats.INP.P50, 90.0, 0.01) || !approxReportEqual(perfStats.CLS.P50, 0.05, 0.001) ||
		!approxReportEqual(perfStats.FCP.P50, 1000.0, 0.01) || !approxReportEqual(perfStats.TTFB.P50, 200.0, 0.01) {
		t.Fatalf("unexpected GetPerformanceStats: %+v", perfStats)
	}
	perfChart, err := svc.GetPerformanceChart(ctx, ownerP, "lcp", baseFilter)
	if err != nil || len(perfChart) != 1 || perfChart[0].T != "2026-05-10T00:00:00Z" || !approxReportEqual(perfChart[0].P50, 1800.0, 0.01) {
		t.Fatalf("unexpected GetPerformanceChart: %+v err=%v", perfChart, err)
	}
	perfDevices, err := svc.GetPerformanceMetrics(ctx, ownerP, "lcp", "device", baseFilter)
	if err != nil || len(perfDevices) != 2 || perfDevices[0].Name != "mobile" || !approxReportEqual(perfDevices[0].P75, 2600.0, 0.01) {
		t.Fatalf("unexpected GetPerformanceMetrics(device): %+v err=%v", perfDevices, err)
	}

	// Segment filter works across reports.
	seg, err := svc.CreateSegment(ctx, ownerP, site.ID, "US Only", domain.SegmentParameters{
		Filters: []domain.FilterRule{{Name: "country", Operator: "eq", Value: "US"}},
	})
	if err != nil {
		t.Fatalf("CreateSegment failed: %v", err)
	}
	segFilter := baseFilter
	segFilter.SegmentID = &seg.ID
	segPerf, err := svc.GetPerformanceStats(ctx, ownerP, "lcp", segFilter)
	if err != nil || segPerf.Count != 2 {
		t.Fatalf("expected 2 US performance samples via segment, got %+v err=%v", segPerf, err)
	}

	// ResetWebsite clamps StartAt; ResetAt after winEnd yields empty/zero results.
	if err := st.ResetWebsite(ctx, site.ID, day1); err != nil {
		t.Fatalf("ResetWebsite day1 failed: %v", err)
	}
	postResetGoal, err := svc.GetGoalStats(ctx, ownerP, domain.GoalParameters{Type: "event", Value: "checkout"}, baseFilter)
	if err != nil || postResetGoal.Num != 2 || postResetGoal.Total != 3 {
		t.Fatalf("expected post-reset GoalStats (sess3 & sess4 converted, sess1/3/4 visited on day1+), got %+v err=%v", postResetGoal, err)
	}
	if err := st.ResetWebsite(ctx, site.ID, winEnd.Add(time.Minute)); err != nil {
		t.Fatalf("ResetWebsite future failed: %v", err)
	}
	emptyFunnel, err := svc.GetFunnelStats(ctx, ownerP, nonStrictParams, baseFilter)
	if err != nil || len(emptyFunnel) != 3 || emptyFunnel[0].Visitors != 0 {
		t.Fatalf("expected zeroed FunnelStats when ResetAt > EndAt, got %+v err=%v", emptyFunnel, err)
	}
	emptyRev, err := svc.GetRevenueStats(ctx, ownerP, "USD", baseFilter)
	if err != nil || emptyRev.Sum != 0 || emptyRev.Count != 0 {
		t.Fatalf("expected zero RevenueStats when ResetAt > EndAt, got %+v err=%v", emptyRev, err)
	}

	// DeleteGoal & DeleteWebsite cleanup in MemStore.
	if err := svc.DeleteGoal(ctx, ownerP, site.ID, createdGoal.ID); err != nil {
		t.Fatalf("DeleteGoal failed: %v", err)
	}
	if _, err := svc.GetGoal(ctx, ownerP, site.ID, createdGoal.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after DeleteGoal, got %v", err)
	}
	if err := svc.DeleteWebsite(ctx, ownerP, site.ID); err != nil {
		t.Fatalf("DeleteWebsite failed: %v", err)
	}
	if _, err := st.GetFunnel(ctx, site.ID, createdFunnel.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected funnel cleaned up on DeleteWebsite, got %v", err)
	}
}

func TestReportsRepeatStepFunnel(t *testing.T) {
	ctx, svc, st, now, ownerP, _, _, _, site := setupAnalyticsTestPrincipals(t)
	day0 := time.Date(2026, 5, 10, 10, 0, 0, 0, time.UTC)
	winStart := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
	winEnd := time.Date(2026, 5, 10, 23, 59, 59, 0, time.UTC)
	*now = winEnd.Add(time.Hour)

	sessSingle := uuid.New()
	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessSingle, VisitID: uuid.New(),
			EventType: 1, URLPath: "/pricing", Hostname: "reports.example", CreatedAt: day0,
		},
	}); err != nil {
		t.Fatalf("IngestEvents single visit: %v", err)
	}

	repeatParams := domain.FunnelParameters{
		Window: 30,
		Strict: false,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/pricing"},
			{Type: "path", Value: "/pricing"},
		},
	}
	filter := store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   winStart,
		EndAt:     winEnd,
		Timezone:  "UTC",
		Unit:      "day",
	}

	singleStats, err := svc.GetFunnelStats(ctx, ownerP, repeatParams, filter)
	if err != nil {
		t.Fatalf("GetFunnelStats single visit failed: %v", err)
	}
	if len(singleStats) != 2 || singleStats[0].Visitors != 1 || singleStats[1].Visitors != 0 {
		t.Fatalf("expected single /pricing visit to yield [1, 0], got %+v", singleStats)
	}

	sessRepeat := uuid.New()
	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessRepeat, VisitID: uuid.New(),
			EventType: 1, URLPath: "/pricing", Hostname: "reports.example", CreatedAt: day0.Add(time.Minute),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessRepeat, VisitID: uuid.New(),
			EventType: 1, URLPath: "/pricing", Hostname: "reports.example", CreatedAt: day0.Add(3 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents repeat visits: %v", err)
	}

	bothStats, err := svc.GetFunnelStats(ctx, ownerP, repeatParams, filter)
	if err != nil {
		t.Fatalf("GetFunnelStats repeat visits failed: %v", err)
	}
	if len(bothStats) != 2 || bothStats[0].Visitors != 2 || bothStats[1].Visitors != 1 {
		t.Fatalf("expected 1 single + 1 repeat /pricing session to yield [2, 1], got %+v", bothStats)
	}
}
