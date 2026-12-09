package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func strPtr(s string) *string { return &s }

func floatPtr(f float64) *float64 { return &f }

func approxEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestReportsAllowlistsAndHelpers(t *testing.T) {
	if !slices.Equal(store.FunnelBreakdownFields, []string{"device", "browser", "os", "country"}) {
		t.Fatalf("unexpected FunnelBreakdownFields: %v", store.FunnelBreakdownFields)
	}
	for _, f := range store.FunnelBreakdownFields {
		if !store.IsValidFunnelBreakdownField(f) {
			t.Fatalf("expected %q to be valid funnel breakdown field", f)
		}
	}
	if store.IsValidFunnelBreakdownField("city") {
		t.Fatalf("expected city to be rejected for funnel breakdown")
	}

	validBreakdown := []string{
		"path", "referrer", "title", "query", "os", "browser", "device",
		"country", "region", "city", "tag", "hostname", "distinctId",
		"language", "event", "utmSource", "utmMedium", "utmCampaign",
		"utmContent", "utmTerm",
	}
	for _, f := range validBreakdown {
		if !store.IsValidBreakdownField(f) {
			t.Fatalf("expected %q to be valid breakdown field", f)
		}
	}
	if store.IsValidBreakdownField("channel") || store.IsValidBreakdownField("bogus") {
		t.Fatalf("expected invalid breakdown fields to be rejected")
	}

	for _, u := range []string{"utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content"} {
		if !store.IsValidUTMType(u) {
			t.Fatalf("expected %q to be valid UTM type", u)
		}
	}
	if store.IsValidUTMType("utmSource") {
		t.Fatalf("expected camelCase utmSource to be rejected by IsValidUTMType")
	}

	for _, rm := range []string{"country", "region", "referrer", "channel"} {
		if !store.IsValidRevenueMetricType(rm) {
			t.Fatalf("expected %q to be valid revenue metric type", rm)
		}
	}
	if store.IsValidRevenueMetricType("city") {
		t.Fatalf("expected city to be rejected for revenue metric type")
	}

	for _, pm := range []string{"lcp", "inp", "cls", "fcp", "ttfb"} {
		if !store.IsValidPerformanceMetric(pm) {
			t.Fatalf("expected %q to be valid performance metric", pm)
		}
	}
	if store.IsValidPerformanceMetric("fid") {
		t.Fatalf("expected fid to be rejected for performance metric")
	}

	for _, pmt := range []string{"path", "title", "device", "browser"} {
		if !store.IsValidPerformanceMetricType(pmt) {
			t.Fatalf("expected %q to be valid performance metric type", pmt)
		}
	}
	if store.IsValidPerformanceMetricType("country") {
		t.Fatalf("expected country to be rejected for performance metric type")
	}

	// BreakdownRow custom MarshalJSON / UnmarshalJSON flattens dimension keys at top level.
	row := domain.BreakdownRow{
		Fields:    map[string]string{"country": "US", "path": "/pricing"},
		Views:     12,
		Visitors:  5,
		Visits:    6,
		Bounces:   2,
		TotalTime: 180,
	}
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatalf("Marshal BreakdownRow failed: %v", err)
	}
	var flat map[string]any
	if err := json.Unmarshal(raw, &flat); err != nil {
		t.Fatalf("Unmarshal flat map failed: %v", err)
	}
	if flat["country"] != "US" || flat["path"] != "/pricing" ||
		flat["views"] != float64(12) || flat["visitors"] != float64(5) ||
		flat["visits"] != float64(6) || flat["bounces"] != float64(2) ||
		flat["totaltime"] != float64(180) {
		t.Fatalf("unexpected flattened BreakdownRow JSON: %s", raw)
	}
	var roundTrip domain.BreakdownRow
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatalf("Unmarshal BreakdownRow failed: %v", err)
	}
	if roundTrip.Fields["country"] != "US" || roundTrip.Fields["path"] != "/pricing" ||
		roundTrip.Views != 12 || roundTrip.TotalTime != 180 {
		t.Fatalf("round-trip BreakdownRow mismatch: %+v", roundTrip)
	}

	// combineSequentialDuplicates
	seq := combineSequentialDuplicates([]string{"/", "/", "/docs", "/docs", "/", "/pricing", "/pricing"})
	if !slices.Equal(seq, []string{"/", "/docs", "/", "/pricing"}) {
		t.Fatalf("unexpected collapsed journey sequence: %v", seq)
	}

	// Validation errors (no DB required)
	if _, err := domain.ValidateFunnelParameters(domain.FunnelParameters{Window: 0, Steps: []domain.FunnelStep{{Type: "path", Value: "/"}, {Type: "path", Value: "/b"}}}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for window<=0, got %v", err)
	}
	if _, err := domain.ValidateFunnelParameters(domain.FunnelParameters{Window: domain.MaxFunnelWindowMinutes + 1, Steps: []domain.FunnelStep{{Type: "path", Value: "/"}, {Type: "path", Value: "/b"}}}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for window>max, got %v", err)
	}
	if _, err := domain.ValidateFunnelParameters(domain.FunnelParameters{Window: 30, Steps: []domain.FunnelStep{{Type: "path", Value: "/"}}}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for <2 steps, got %v", err)
	}
	if _, err := domain.ValidateFunnelParameters(domain.FunnelParameters{
		Window: 30,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/"},
			{Type: "event", Value: "buy", Filters: []domain.FunnelStepFilter{{Property: "plan", Operator: "bad", Value: "pro"}}},
		},
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for bad step filter operator, got %v", err)
	}
	if _, err := domain.ValidateGoalParameters(domain.GoalParameters{Type: "click", Value: "/a"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid goal type, got %v", err)
	}
}

func TestPostgresReportsIntegration(t *testing.T) {
	dsn := os.Getenv("FATHOM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("FATHOM_TEST_DATABASE_URL not set; skipping real PostgreSQL integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	st, err := New(ctx, dsn)
	if err != nil {
		t.Fatalf("postgres.New failed: %v", err)
	}
	defer st.Close()

	// Idempotent second migration pass and verify 0005 indexes + columns exist.
	if err := Migrate(ctx, st.pool); err != nil {
		t.Fatalf("second Migrate failed: %v", err)
	}
	for _, idx := range []string{
		"idx_funnels_website_id",
		"idx_goals_website_id",
		"idx_revenues_website_currency_created",
		"idx_website_events_website_perf_created",
	} {
		var reg *string
		if err := st.pool.QueryRow(ctx, `SELECT to_regclass($1)::text`, idx).Scan(&reg); err != nil {
			t.Fatalf("check index %s failed: %v", idx, err)
		}
		if reg == nil || *reg != idx {
			t.Fatalf("expected index %s to exist, got %v", idx, reg)
		}
	}

	now := time.Now().UTC().Truncate(time.Second)
	u := domain.User{
		ID: uuid.New(), OIDCIssuer: "https://idp.example.com", OIDCSubject: "rep-" + uuid.NewString()[:8],
		Username: "reports-" + uuid.NewString()[:8], Email: "reports@example.com", DisplayName: "Reports",
		Role: domain.RoleAdmin, OIDCGroups: []string{"admins"}, Locale: "en-US", Theme: "dark",
		IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	defer func() { _ = st.DeleteUser(ctx, u.ID) }()

	site := domain.Website{
		ID: uuid.New(), Name: "Phase 5 Reports", Domain: "reports.example",
		UserID: &u.ID, CreatedBy: u.ID, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateWebsite(ctx, site); err != nil {
		t.Fatalf("CreateWebsite failed: %v", err)
	}

	// Deterministic 3-day golden window in UTC:
	// Day 0: 2026-05-10
	// Day 1: 2026-05-11
	// Day 2: 2026-05-12
	day0 := time.Date(2026, 5, 10, 10, 0, 0, 0, time.UTC)
	day1 := time.Date(2026, 5, 11, 10, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 5, 12, 10, 0, 0, 0, time.UTC)
	winStart := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
	winEnd := time.Date(2026, 5, 12, 23, 59, 59, 0, time.UTC)

	sess1 := uuid.New() // US / Chrome / desktop: Day 0 strict funnel convert + USD $100 revenue, returns Day 1 & Day 2
	sess2 := uuid.New() // US / Firefox / mobile: Day 0 non-strict funnel convert (intermediate /faq), Google Ads, USD $50 + -$10 refund
	sess3 := uuid.New() // DE / Chrome / desktop: Day 0 enters / only (bounces), returns Day 1 /pricing?utm..., EUR €80
	sess4 := uuid.New() // CA / Safari / mobile: Day 1 enters /pricing -> signup(plan=free) [filtered out of plan=pro funnel], fbclid

	v1d0 := uuid.New()
	v1d1 := uuid.New()
	v1d2 := uuid.New()
	v2d0 := uuid.New()
	v3d0 := uuid.New()
	v3d1 := uuid.New()
	v4d1 := uuid.New()

	batch := []store.EventEnvelope{
		// --- Session 1 (US, Chrome, desktop): strict funnel / -> /pricing/pro -> checkout(plan=pro, amount=100) ---
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess1, VisitID: v1d0,
			EventType: 1, URLPath: "/", URLQuery: "gclid=g-1",
			UTMSource: "google", UTMMedium: "cpc", UTMCampaign: "spring", UTMContent: "hero", UTMTerm: "analytics",
			ReferrerDomain: "google.com", Hostname: "reports.example", PageTitle: "Home",
			GCLID: "g-1", Browser: "Chrome", OS: "macOS", Device: "desktop", Country: "US", Region: "CA", City: "SF",
			Language: "en-US", DistinctID: "alice", CreatedAt: day0,
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess1, VisitID: v1d0,
			EventType: 1, URLPath: "/pricing/pro", Hostname: "reports.example", PageTitle: "Pricing Pro",
			Browser: "Chrome", OS: "macOS", Device: "desktop", Country: "US", Region: "CA", City: "SF",
			Language: "en-US", DistinctID: "alice", CreatedAt: day0.Add(60 * time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess1, VisitID: v1d0,
			EventType: 2, EventName: "checkout", URLPath: "/pricing/pro", Hostname: "reports.example",
			Browser: "Chrome", OS: "macOS", Device: "desktop", Country: "US", Region: "CA", City: "SF",
			Language: "en-US", DistinctID: "alice",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("pro"), DataType: store.DataTypeString},
				{Key: "seats", NumberValue: floatPtr(5), DataType: store.DataTypeNumber},
			},
			Revenue:   &store.RevenueRecord{EventName: "checkout", Currency: "USD", Amount: 100.0},
			CreatedAt: day0.Add(180 * time.Second), // 60s from step 2, 180s total
		},
		// Web Vitals performance event (event_type = 5) on sess1 - must NOT leak into traffic/funnels/goals/journeys
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess1, VisitID: v1d0,
			EventType: 5, URLPath: "/", PageTitle: "Home", Hostname: "reports.example",
			LCP: floatPtr(1200.0), INP: floatPtr(50.0), CLS: floatPtr(0.02), FCP: floatPtr(800.0), TTFB: floatPtr(120.0),
			Browser: "Chrome", OS: "macOS", Device: "desktop", Country: "US",
			CreatedAt: day0.Add(5 * time.Second),
		},
		// Session 1 returns Day 1 & Day 2 (for Retention Day 1 and Day 2)
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess1, VisitID: v1d1,
			EventType: 1, URLPath: "/", Hostname: "reports.example", PageTitle: "Home",
			Browser: "Chrome", OS: "macOS", Device: "desktop", Country: "US",
			CreatedAt: day1,
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess1, VisitID: v1d2,
			EventType: 1, URLPath: "/docs", Hostname: "reports.example", PageTitle: "Docs",
			Browser: "Chrome", OS: "macOS", Device: "desktop", Country: "US",
			CreatedAt: day2,
		},

		// --- Session 2 (US, Firefox, mobile): non-strict funnel (/ -> /faq -> /pricing/team -> checkout) ---
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess2, VisitID: v2d0,
			EventType: 1, URLPath: "/", URLQuery: "utm_source=newsletter",
			UTMSource: "newsletter", UTMMedium: "email", UTMCampaign: "may_digest",
			ReferrerDomain: "mail.yahoo.com", Hostname: "reports.example", PageTitle: "Home",
			Browser: "Firefox", OS: "iOS", Device: "mobile", Country: "US", Region: "NY", City: "NYC",
			Language: "en-GB", DistinctID: "bob", CreatedAt: day0.Add(1 * time.Hour),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess2, VisitID: v2d0,
			EventType: 1, URLPath: "/faq", Hostname: "reports.example", PageTitle: "FAQ",
			Browser: "Firefox", OS: "iOS", Device: "mobile", Country: "US", Region: "NY", City: "NYC",
			CreatedAt: day0.Add(1*time.Hour + 30*time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess2, VisitID: v2d0,
			EventType: 1, URLPath: "/pricing/team", Hostname: "reports.example", PageTitle: "Pricing Team",
			Browser: "Firefox", OS: "iOS", Device: "mobile", Country: "US", Region: "NY", City: "NYC",
			CreatedAt: day0.Add(1*time.Hour + 90*time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess2, VisitID: v2d0,
			EventType: 2, EventName: "checkout", URLPath: "/pricing/team", Hostname: "reports.example",
			Browser: "Firefox", OS: "iOS", Device: "mobile", Country: "US", Region: "NY", City: "NYC",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("pro_annual"), DataType: store.DataTypeString},
				{Key: "seats", NumberValue: floatPtr(10), DataType: store.DataTypeNumber},
			},
			Revenue:   &store.RevenueRecord{EventName: "checkout", Currency: "usd", Amount: 50.0},
			CreatedAt: day0.Add(1*time.Hour + 150*time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess2, VisitID: v2d0,
			EventType: 2, EventName: "refund", URLPath: "/pricing/team", Hostname: "reports.example",
			Browser: "Firefox", OS: "iOS", Device: "mobile", Country: "US", Region: "NY", City: "NYC",
			Revenue:   &store.RevenueRecord{EventName: "refund", Currency: "USD", Amount: -10.0},
			CreatedAt: day0.Add(1*time.Hour + 200*time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess2, VisitID: v2d0,
			EventType: 5, URLPath: "/pricing/team", PageTitle: "Pricing Team", Hostname: "reports.example",
			LCP: floatPtr(2600.0), INP: floatPtr(150.0), CLS: floatPtr(0.12), FCP: floatPtr(1400.0), TTFB: floatPtr(300.0),
			Browser: "Firefox", OS: "iOS", Device: "mobile", Country: "US",
			CreatedAt: day0.Add(1*time.Hour + 95*time.Second),
		},

		// --- Session 3 (DE, Chrome, desktop): Day 0 single bounce on /, Day 1 returns + EUR 80 ---
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess3, VisitID: v3d0,
			EventType: 1, URLPath: "/", ReferrerDomain: "reddit.com", Hostname: "reports.example", PageTitle: "Home",
			Browser: "Chrome", OS: "Linux", Device: "desktop", Country: "DE", Region: "BE", City: "Berlin",
			Language: "de-DE", CreatedAt: day0.Add(2 * time.Hour),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess3, VisitID: v3d1,
			EventType: 1, URLPath: "/", Hostname: "reports.example", PageTitle: "Home",
			UTMSource: "google", UTMMedium: "organic",
			Browser: "Chrome", OS: "Linux", Device: "desktop", Country: "DE", Region: "BE", City: "Berlin",
			CreatedAt: day1.Add(2 * time.Hour),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess3, VisitID: v3d1,
			EventType: 2, EventName: "checkout", URLPath: "/pricing/pro", Hostname: "reports.example",
			Browser: "Chrome", OS: "Linux", Device: "desktop", Country: "DE", Region: "BE", City: "Berlin",
			Revenue:   &store.RevenueRecord{EventName: "checkout", Currency: "EUR", Amount: 80.0},
			CreatedAt: day1.Add(2*time.Hour + 40*time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess3, VisitID: v3d0,
			EventType: 5, URLPath: "/", PageTitle: "Home", Hostname: "reports.example",
			LCP: floatPtr(1800.0), INP: floatPtr(90.0), CLS: floatPtr(0.05), FCP: floatPtr(1000.0), TTFB: floatPtr(200.0),
			Browser: "Chrome", OS: "Linux", Device: "desktop", Country: "DE",
			CreatedAt: day0.Add(2*time.Hour + 5*time.Second),
		},

		// --- Session 4 (CA, Safari, mobile): Day 1 fbclid -> / -> /pricing/pro -> checkout(plan=free) ---
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess4, VisitID: v4d1,
			EventType: 1, URLPath: "/", URLQuery: "fbclid=fb-99",
			UTMSource: "facebook", UTMMedium: "paid_social", UTMCampaign: "retarget",
			ReferrerDomain: "facebook.com", Hostname: "reports.example", PageTitle: "Home",
			FBCLID: "fb-99", Browser: "Safari", OS: "iOS", Device: "mobile", Country: "CA", Region: "ON", City: "Toronto",
			CreatedAt: day1.Add(3 * time.Hour),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess4, VisitID: v4d1,
			EventType: 1, URLPath: "/pricing/pro", Hostname: "reports.example", PageTitle: "Pricing Pro",
			Browser: "Safari", OS: "iOS", Device: "mobile", Country: "CA", Region: "ON", City: "Toronto",
			CreatedAt: day1.Add(3*time.Hour + 20*time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess4, VisitID: v4d1,
			EventType: 2, EventName: "checkout", URLPath: "/pricing/pro", Hostname: "reports.example",
			Browser: "Safari", OS: "iOS", Device: "mobile", Country: "CA", Region: "ON", City: "Toronto",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("free"), DataType: store.DataTypeString},
			},
			CreatedAt: day1.Add(3*time.Hour + 40*time.Second),
		},
	}

	if err := st.IngestEvents(ctx, batch); err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	baseFilter := store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   winStart,
		EndAt:     winEnd,
		Timezone:  "UTC",
		Unit:      "day",
	}

	// 1. Funnel CRUD + window_sec conversion
	createdFunnel, err := st.CreateFunnel(ctx, domain.Funnel{
		WebsiteID:   site.ID,
		UserID:      u.ID,
		Name:        "Checkout Funnel",
		Description: "Landing to checkout",
		Parameters: domain.FunnelParameters{
			Window: 30,
			Strict: true,
			Steps: []domain.FunnelStep{
				{Type: "path", Value: "/"},
				{Type: "path", Value: "/pricing/*"},
				{Type: "event", Value: "checkout", Filters: []domain.FunnelStepFilter{{Property: "plan", Operator: "c", Value: "pro"}}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateFunnel failed: %v", err)
	}
	gotFunnel, err := st.GetFunnel(ctx, site.ID, createdFunnel.ID)
	if err != nil {
		t.Fatalf("GetFunnel failed: %v", err)
	}
	if gotFunnel.Description != "Landing to checkout" || gotFunnel.Parameters.Window != 30 || !gotFunnel.Parameters.Strict || len(gotFunnel.Parameters.Steps) != 3 {
		t.Fatalf("unexpected GetFunnel result: %+v", gotFunnel)
	}
	funnelsList, fTotal, err := st.ListFunnels(ctx, site.ID, "Checkout", 10, 0)
	if err != nil || fTotal != 1 || len(funnelsList) != 1 {
		t.Fatalf("ListFunnels failed: total=%d len=%d err=%v", fTotal, len(funnelsList), err)
	}
	createdFunnel.Name = "Checkout Funnel v2"
	createdFunnel.Parameters.Strict = false
	createdFunnel.Parameters.Window = 15
	updatedFunnel, err := st.UpdateFunnel(ctx, createdFunnel)
	if err != nil || updatedFunnel.Name != "Checkout Funnel v2" || updatedFunnel.Parameters.Window != 15 {
		t.Fatalf("UpdateFunnel failed: %+v err=%v", updatedFunnel, err)
	}

	// 2. Funnel Analytics: Non-strict vs Strict
	// Step 1 (/): sess1, sess2, sess3, sess4 -> 4 visitors
	// Step 2 (/pricing/*):
	//   - Non-strict: sess1 (/pricing/pro), sess2 (/pricing/team), sess4 (/pricing/pro) -> 3 visitors
	//   - Strict: sess1 (/pricing/pro immediately after /), sess4 (/pricing/pro immediately after /) -> 2 visitors (sess2 had /faq in between)
	// Step 3 (checkout, plan contains "pro"):
	//   - Non-strict: sess1 (plan=pro), sess2 (plan=pro_annual) -> 2 visitors (sess4 had plan=free)
	//   - Strict: sess1 -> 1 visitor
	nonStrictParams := domain.FunnelParameters{
		Window: 30,
		Strict: false,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/"},
			{Type: "path", Value: "/pricing/*"},
			{Type: "event", Value: "checkout", Filters: []domain.FunnelStepFilter{{Property: "plan", Operator: "c", Value: "pro"}}},
		},
	}
	nonStrictStats, err := st.GetFunnelStats(ctx, nonStrictParams, baseFilter)
	if err != nil {
		t.Fatalf("GetFunnelStats non-strict failed: %v", err)
	}
	if len(nonStrictStats) != 3 || nonStrictStats[0].Visitors != 4 || nonStrictStats[1].Visitors != 3 || nonStrictStats[2].Visitors != 2 {
		t.Fatalf("unexpected non-strict funnel stats: %+v", nonStrictStats)
	}
	if nonStrictStats[0].Dropoff != nil || nonStrictStats[1].Dropped != 1 || nonStrictStats[2].Dropped != 1 || !approxEqual(nonStrictStats[2].Remaining, 0.5, 0.001) {
		t.Fatalf("unexpected non-strict dropoff/remaining: %+v", nonStrictStats)
	}

	strictParams := nonStrictParams
	strictParams.Strict = true
	strictStats, err := st.GetFunnelStats(ctx, strictParams, baseFilter)
	if err != nil {
		t.Fatalf("GetFunnelStats strict failed: %v", err)
	}
	if strictStats[0].Visitors != 4 || strictStats[1].Visitors != 2 || strictStats[2].Visitors != 1 {
		t.Fatalf("unexpected strict funnel stats: %+v", strictStats)
	}

	// Narrow 1-minute window excludes sess1's 120s step2->3 transition while keeping numeric seats=5 check when window is wider.
	narrowParams := strictParams
	narrowParams.Window = 1
	narrowStats, err := st.GetFunnelStats(ctx, narrowParams, baseFilter)
	if err != nil {
		t.Fatalf("GetFunnelStats narrow window failed: %v", err)
	}
	if narrowStats[1].Visitors != 2 || narrowStats[2].Visitors != 0 {
		t.Fatalf("expected 1-minute window to drop step 3 to 0, got %+v", narrowStats)
	}

	numericStepParams := domain.FunnelParameters{
		Window: 30,
		Strict: false,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/"},
			{Type: "event", Value: "checkout", Filters: []domain.FunnelStepFilter{{Property: "seats", Operator: "eq", Value: "5"}}},
		},
	}
	numStats, err := st.GetFunnelStats(ctx, numericStepParams, baseFilter)
	if err != nil || numStats[1].Visitors != 1 {
		t.Fatalf("expected numeric event_data filter seats=5 to match 1 visitor, got %+v err=%v", numStats, err)
	}

	fChart, err := st.GetFunnelChart(ctx, nonStrictParams, baseFilter)
	if err != nil || len(fChart) != 2 {
		t.Fatalf("GetFunnelChart failed: len=%d err=%v data=%+v", len(fChart), err, fChart)
	}
	if fChart[0].T != "2026-05-10T00:00:00Z" || fChart[0].Entered != 3 || fChart[0].Converted != 2 {
		t.Fatalf("unexpected day0 funnel chart point: %+v", fChart[0])
	}
	if fChart[1].T != "2026-05-11T00:00:00Z" || fChart[1].Entered != 1 || fChart[1].Converted != 0 {
		t.Fatalf("unexpected day1 funnel chart point: %+v", fChart[1])
	}

	fTimes, err := st.GetFunnelTimes(ctx, strictParams, baseFilter)
	if err != nil {
		t.Fatalf("GetFunnelTimes failed: %v", err)
	}
	// Step 2 has sess4 (20s) and sess1 (60s) -> percentile_disc(0.5) of {20, 60} = 20s.
	// Step 3 only has sess1 (plan=pro): step2->3 = 120s, total = 180s.
	deref := func(p *int64) any {
		if p == nil {
			return nil
		}
		return *p
	}
	if fTimes.Total == nil || *fTimes.Total != 180 || len(fTimes.Steps) != 3 ||
		fTimes.Steps[0] != nil || fTimes.Steps[1] == nil || *fTimes.Steps[1] != 20 ||
		fTimes.Steps[2] == nil || *fTimes.Steps[2] != 120 {
		t.Fatalf("unexpected GetFunnelTimes: total=%v steps=[%v %v %v]",
			deref(fTimes.Total), deref(fTimes.Steps[0]), deref(fTimes.Steps[1]), deref(fTimes.Steps[2]))
	}

	fBreakdown, err := st.GetFunnelBreakdown(ctx, nonStrictParams, "country", baseFilter)
	if err != nil {
		t.Fatalf("GetFunnelBreakdown failed: %v", err)
	}
	// US: [2, 2, 2], CA: [1, 1, 0], DE: [1, 0, 0]
	if len(fBreakdown) != 3 || fBreakdown[0].Name != "US" || !slices.Equal(fBreakdown[0].Visitors, []int64{2, 2, 2}) {
		t.Fatalf("unexpected GetFunnelBreakdown: %+v", fBreakdown)
	}

	if err := st.DeleteFunnel(ctx, site.ID, createdFunnel.ID); err != nil {
		t.Fatalf("DeleteFunnel failed: %v", err)
	}
	if _, err := st.GetFunnel(ctx, site.ID, createdFunnel.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after DeleteFunnel, got %v", err)
	}

	// 2b. Repeat-step funnel guard (/pricing -> /pricing): 1 visit counts 0 step-2 conversions, 2 visits count 1.
	repeatSite := domain.Website{
		ID: uuid.New(), Name: "Repeat Funnel Site", Domain: "repeat.example",
		UserID: &u.ID, CreatedBy: u.ID, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateWebsite(ctx, repeatSite); err != nil {
		t.Fatalf("CreateWebsite(repeatSite) failed: %v", err)
	}
	repSessSingle := uuid.New()
	repSessDouble := uuid.New()
	repVisitSingle := uuid.New()
	repVisitDouble := uuid.New()
	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID: uuid.New(), WebsiteID: repeatSite.ID, SessionID: repSessSingle, VisitID: repVisitSingle,
			EventType: 1, URLPath: "/pricing", Hostname: "repeat.example", Country: "JP", CreatedAt: day0,
		},
		{
			EventID: uuid.New(), WebsiteID: repeatSite.ID, SessionID: repSessDouble, VisitID: repVisitDouble,
			EventType: 1, URLPath: "/pricing", Hostname: "repeat.example", Country: "FR", CreatedAt: day0,
		},
		{
			EventID: uuid.New(), WebsiteID: repeatSite.ID, SessionID: repSessDouble, VisitID: repVisitDouble,
			EventType: 1, URLPath: "/pricing", Hostname: "repeat.example", Country: "FR", CreatedAt: day0.Add(30 * time.Second),
		},
	}); err != nil {
		t.Fatalf("IngestEvents(repeatSite) failed: %v", err)
	}
	repeatParams := domain.FunnelParameters{
		Window: 30,
		Strict: false,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/pricing"},
			{Type: "path", Value: "/pricing"},
		},
	}
	repeatFilter := store.AnalyticsFilter{WebsiteID: repeatSite.ID, StartAt: winStart, EndAt: winEnd, Timezone: "UTC"}
	repeatStats, err := st.GetFunnelStats(ctx, repeatParams, repeatFilter)
	if err != nil || len(repeatStats) != 2 || repeatStats[0].Visitors != 2 || repeatStats[1].Visitors != 1 {
		t.Fatalf("expected repeat funnel /pricing -> /pricing to yield [2, 1], got %+v err=%v", repeatStats, err)
	}
	singleVisitFilter := repeatFilter
	singleVisitFilter.Predicates = []store.FilterPredicate{{Field: "country", Operator: "eq", Value: "JP"}}
	singleRepeatStats, err := st.GetFunnelStats(ctx, repeatParams, singleVisitFilter)
	if err != nil || len(singleRepeatStats) != 2 || singleRepeatStats[0].Visitors != 1 || singleRepeatStats[1].Visitors != 0 {
		t.Fatalf("expected 1 visit to /pricing to yield [1, 0], got %+v err=%v", singleRepeatStats, err)
	}

	// 3. Goal CRUD + Analytics
	createdGoal, err := st.CreateGoal(ctx, domain.Goal{
		WebsiteID:   site.ID,
		UserID:      u.ID,
		Name:        "Pro Pricing View",
		Description: "Visited /pricing/*",
		Parameters:  domain.GoalParameters{Type: "path", Value: "/pricing/*"},
	})
	if err != nil {
		t.Fatalf("CreateGoal failed: %v", err)
	}
	gotGoal, err := st.GetGoal(ctx, site.ID, createdGoal.ID)
	if err != nil || gotGoal.Parameters.Value != "/pricing/*" || gotGoal.Description != "Visited /pricing/*" {
		t.Fatalf("GetGoal failed: %+v err=%v", gotGoal, err)
	}
	goalsList, gTotal, err := st.ListGoals(ctx, site.ID, "Pricing", 10, 0)
	if err != nil || gTotal != 1 || len(goalsList) != 1 {
		t.Fatalf("ListGoals failed: total=%d len=%d err=%v", gTotal, len(goalsList), err)
	}
	createdGoal.Name = "Checkout Goal"
	createdGoal.Parameters = domain.GoalParameters{Type: "event", Value: "checkout"}
	updatedGoal, err := st.UpdateGoal(ctx, createdGoal)
	if err != nil || updatedGoal.Parameters.Type != "event" || updatedGoal.Parameters.Value != "checkout" {
		t.Fatalf("UpdateGoal failed: %+v err=%v", updatedGoal, err)
	}

	// All 4 sessions have traffic; sess1, sess2, sess3, sess4 all fire "checkout" event once each.
	gStats, err := st.GetGoalStats(ctx, updatedGoal.Parameters, baseFilter)
	if err != nil {
		t.Fatalf("GetGoalStats failed: %v", err)
	}
	if gStats.Num != 4 || gStats.Total != 4 {
		t.Fatalf("unexpected GetGoalStats: %+v", gStats)
	}
	gSummary, err := st.GetGoalSummary(ctx, updatedGoal.Parameters, baseFilter)
	if err != nil || gSummary.Completions != 4 || gSummary.Median == nil {
		t.Fatalf("unexpected GetGoalSummary: %+v err=%v", gSummary, err)
	}
	gChart, err := st.GetGoalChart(ctx, updatedGoal.Parameters, baseFilter)
	if err != nil || len(gChart) != 2 || gChart[0].Entered != 3 || gChart[0].Converted != 3 {
		t.Fatalf("unexpected GetGoalChart: %+v err=%v", gChart, err)
	}
	gBreakdown, err := st.GetGoalBreakdown(ctx, domain.GoalParameters{Type: "path", Value: "/pricing/*"}, "country", baseFilter)
	if err != nil || len(gBreakdown) != 3 {
		t.Fatalf("unexpected GetGoalBreakdown: %+v err=%v", gBreakdown, err)
	}
	if err := st.DeleteGoal(ctx, site.ID, createdGoal.ID); err != nil {
		t.Fatalf("DeleteGoal failed: %v", err)
	}

	// 4. Journeys
	journeys, err := st.GetJourney(ctx, 4, "/", "checkout", baseFilter)
	if err != nil {
		t.Fatalf("GetJourney failed: %v", err)
	}
	if len(journeys) == 0 {
		t.Fatalf("expected non-empty journey sequences")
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

	// 5. Retention (Day 0 cohort has 3 visitors: sess1, sess2, sess3; Day 1 has 2 returning: sess1, sess3; Day 2 has 1: sess1)
	retention, err := st.GetRetention(ctx, baseFilter)
	if err != nil {
		t.Fatalf("GetRetention failed: %v", err)
	}
	var gotDay0, gotDay1, gotDay2 bool
	for _, r := range retention {
		if r.Date == "2026-05-10T00:00:00Z" {
			switch r.Day {
			case 0:
				gotDay0 = r.Visitors == 3 && r.ReturnVisitors == 3 && approxEqual(r.Percentage, 100.0, 0.01)
			case 1:
				gotDay1 = r.Visitors == 3 && r.ReturnVisitors == 2 && approxEqual(r.Percentage, 66.666, 0.1)
			case 2:
				gotDay2 = r.Visitors == 3 && r.ReturnVisitors == 1 && approxEqual(r.Percentage, 33.333, 0.1)
			}
		}
	}
	if !gotDay0 || !gotDay1 || !gotDay2 {
		t.Fatalf("unexpected retention rows: %+v", retention)
	}

	// 6. Breakdown (multi-field + flat JSON serialization)
	bdRows, err := st.GetBreakdown(ctx, []string{"country", "browser"}, baseFilter)
	if err != nil || len(bdRows) == 0 {
		t.Fatalf("GetBreakdown failed: len=%d err=%v", len(bdRows), err)
	}
	if bdRows[0].Fields["country"] == "" || bdRows[0].Visitors == 0 || bdRows[0].Views == 0 {
		t.Fatalf("unexpected first breakdown row: %+v", bdRows[0])
	}

	// 7. Attribution (first-click vs last-click on "checkout")
	attrFirst, err := st.GetAttribution(ctx, "first-click", "event", "checkout", baseFilter)
	if err != nil {
		t.Fatalf("GetAttribution first-click failed: %v", err)
	}
	if attrFirst.Total.Visitors != 4 || attrFirst.Total.Pageviews != 4 {
		t.Fatalf("unexpected attribution totals: %+v", attrFirst.Total)
	}
	if len(attrFirst.PaidAds) != 2 || attrFirst.PaidAds[0].Name != "Facebook / Meta" || attrFirst.PaidAds[1].Name != "Google Ads" {
		t.Fatalf("expected PaidAds sorted [Facebook / Meta, Google Ads] on tie, got %+v", attrFirst.PaidAds)
	}
	if len(attrFirst.Referrer) != 4 || attrFirst.Referrer[0].Name != "facebook.com" || attrFirst.Referrer[3].Name != "reddit.com" {
		t.Fatalf("expected Referrer tie-break alphabetical order, got %+v", attrFirst.Referrer)
	}
	if len(attrFirst.UTMSource) != 3 || attrFirst.UTMSource[0].Name != "facebook" || attrFirst.UTMSource[2].Name != "newsletter" {
		t.Fatalf("expected UTMSource tie-break alphabetical order, got %+v", attrFirst.UTMSource)
	}
	attrLast, err := st.GetAttribution(ctx, "last-click", "event", "checkout", baseFilter)
	if err != nil {
		t.Fatalf("GetAttribution last-click failed: %v", err)
	}
	if attrLast.Total.Visitors != 4 {
		t.Fatalf("unexpected last-click totals: %+v", attrLast.Total)
	}

	// 8. UTM Metrics (event_type = 1 only)
	utmSources, err := st.GetUTMMetrics(ctx, "utm_source", baseFilter)
	if err != nil || len(utmSources) != 3 {
		t.Fatalf("GetUTMMetrics failed: %+v err=%v", utmSources, err)
	}
	if utmSources[0].UTM != "google" || utmSources[0].Views != 2 || utmSources[1].UTM != "facebook" || utmSources[2].UTM != "newsletter" {
		t.Fatalf("unexpected utm_source ordering: %+v", utmSources)
	}

	// 9. Revenue (USD: +100 + 50 - 10 = 140 sum, 2 positive orders -> avg 70, 2 unique buyers, 4 total sessions -> ARPU 35)
	revStats, err := st.GetRevenueStats(ctx, "usd", baseFilter)
	if err != nil {
		t.Fatalf("GetRevenueStats failed: %v", err)
	}
	if !approxEqual(revStats.Sum, 140.0, 0.001) || revStats.Count != 2 || revStats.UniqueCount != 2 ||
		!approxEqual(revStats.Average, 70.0, 0.001) || !approxEqual(revStats.ARPU, 35.0, 0.001) {
		t.Fatalf("unexpected GetRevenueStats: %+v", revStats)
	}
	revChart, err := st.GetRevenueChart(ctx, "USD", baseFilter)
	if err != nil || len(revChart) != 2 {
		t.Fatalf("GetRevenueChart failed: %+v err=%v", revChart, err)
	}
	revCountries, err := st.GetRevenueMetrics(ctx, "USD", "country", baseFilter)
	if err != nil || len(revCountries) != 1 || revCountries[0].Name != "US" || !approxEqual(revCountries[0].Value, 140.0, 0.001) {
		t.Fatalf("unexpected GetRevenueMetrics(country): %+v err=%v", revCountries, err)
	}
	revRegions, err := st.GetRevenueMetrics(ctx, "USD", "region", baseFilter)
	if err != nil || len(revRegions) != 2 || revRegions[0].Country != "US" {
		t.Fatalf("unexpected GetRevenueMetrics(region): %+v err=%v", revRegions, err)
	}
	revRefs, err := st.GetRevenueMetrics(ctx, "USD", "referrer", baseFilter)
	if err != nil || len(revRefs) != 2 {
		t.Fatalf("unexpected GetRevenueMetrics(referrer): %+v err=%v", revRefs, err)
	}
	revChannels, err := st.GetRevenueMetrics(ctx, "USD", "channel", baseFilter)
	if err != nil || len(revChannels) != 2 {
		t.Fatalf("unexpected GetRevenueMetrics(channel): %+v err=%v", revChannels, err)
	}
	revSessions, revTotal, isCapped, err := st.ListRevenueSessions(ctx, "USD", baseFilter, 1, 10, 100)
	if err != nil || revTotal != 2 || len(revSessions) != 2 || isCapped {
		t.Fatalf("unexpected ListRevenueSessions: len=%d total=%d capped=%v err=%v", len(revSessions), revTotal, isCapped, err)
	}
	revCapP1, revCapTotal1, revCapped1, err := st.ListRevenueSessions(ctx, "USD", baseFilter, 1, 10, 1)
	if err != nil || revCapTotal1 != 1 || len(revCapP1) != 1 || !revCapped1 {
		t.Fatalf("unexpected ListRevenueSessions capped page=1: len=%d total=%d capped=%v err=%v", len(revCapP1), revCapTotal1, revCapped1, err)
	}
	revCapP2, revCapTotal2, revCapped2, err := st.ListRevenueSessions(ctx, "USD", baseFilter, 2, 1, 1)
	if err != nil || revCapTotal2 != 1 || len(revCapP2) != 0 || !revCapped2 {
		t.Fatalf("unexpected ListRevenueSessions capped page=2: len=%d total=%d capped=%v err=%v", len(revCapP2), revCapTotal2, revCapped2, err)
	}
	revSearchFilter := baseFilter
	revSearchFilter.Search = "alice"
	revSearched, revSearchedTotal, _, err := st.ListRevenueSessions(ctx, "USD", revSearchFilter, 1, 10, 100)
	if err != nil || revSearchedTotal != 1 || len(revSearched) != 1 || revSearched[0].ID != sess1 {
		t.Fatalf("unexpected ListRevenueSessions(search=alice): len=%d total=%d err=%v", len(revSearched), revSearchedTotal, err)
	}

	// 10. Web Performance (Core Web Vitals: LCP samples = 1200, 1800, 2600 -> p50 = 1800, p75 = 2200, count = 3)
	perfStats, err := st.GetPerformanceStats(ctx, "lcp", baseFilter)
	if err != nil {
		t.Fatalf("GetPerformanceStats failed: %v", err)
	}
	if perfStats.Count != 3 || !approxEqual(perfStats.LCP.P50, 1800.0, 0.01) || !approxEqual(perfStats.LCP.P75, 2200.0, 0.01) ||
		!approxEqual(perfStats.INP.P50, 90.0, 0.01) || !approxEqual(perfStats.CLS.P50, 0.05, 0.001) ||
		!approxEqual(perfStats.FCP.P50, 1000.0, 0.01) || !approxEqual(perfStats.TTFB.P50, 200.0, 0.01) {
		t.Fatalf("unexpected GetPerformanceStats: %+v", perfStats)
	}
	perfChart, err := st.GetPerformanceChart(ctx, "lcp", baseFilter)
	if err != nil || len(perfChart) != 1 || perfChart[0].T != "2026-05-10T00:00:00Z" || !approxEqual(perfChart[0].P50, 1800.0, 0.01) {
		t.Fatalf("unexpected GetPerformanceChart: %+v err=%v", perfChart, err)
	}
	perfDevices, err := st.GetPerformanceMetrics(ctx, "lcp", "device", baseFilter)
	if err != nil || len(perfDevices) != 2 || perfDevices[0].Name != "mobile" || !approxEqual(perfDevices[0].P75, 2600.0, 0.01) {
		t.Fatalf("unexpected GetPerformanceMetrics(device): %+v err=%v", perfDevices, err)
	}
	perfPaths, err := st.GetPerformanceMetrics(ctx, "lcp", "path", baseFilter)
	if err != nil || len(perfPaths) != 2 {
		t.Fatalf("unexpected GetPerformanceMetrics(path): %+v err=%v", perfPaths, err)
	}
	perfBrowsers, err := st.GetPerformanceMetrics(ctx, "ttfb", "browser", baseFilter)
	if err != nil || len(perfBrowsers) != 2 {
		t.Fatalf("unexpected GetPerformanceMetrics(browser): %+v err=%v", perfBrowsers, err)
	}
}
