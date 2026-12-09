package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func setupAnalyticsTestPrincipals(t *testing.T) (ctx context.Context, svc *Service, st *MemStore, now *time.Time, ownerP, memberP, viewerP, outsiderP domain.Principal, site domain.Website) {
	t.Helper()
	ctx = context.Background()
	svc, st, now = newTestService(t, baseConfig())

	mkUser := func(sub string, groups []string) domain.Principal {
		res, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  sub,
			Username: sub,
			Email:    sub + "@example.com",
			Groups:   groups,
		}, "127.0.0.1", "test")
		if err != nil {
			t.Fatalf("login %s: %v", sub, err)
		}
		return domain.Principal{User: res.User, AuthMethod: domain.AuthSession, SessionID: res.Session.ID}
	}

	// Seed admin so bootstrap does not promote owner.
	_ = mkUser("seed-admin", []string{"fathom-admins"})
	ownerP = mkUser("owner", []string{"fathom-users"})
	memberP = mkUser("member", []string{"fathom-users"})
	viewerP = mkUser("viewer", []string{"fathom-viewers"})
	outsiderP = mkUser("outsider", []string{"fathom-users"})

	team, err := svc.CreateTeam(ctx, ownerP, "Analytics Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := svc.JoinTeamByAccessCode(ctx, memberP, team.AccessCode); err != nil {
		t.Fatalf("member join: %v", err)
	}
	if _, err := svc.JoinTeamByAccessCode(ctx, viewerP, team.AccessCode); err != nil {
		t.Fatalf("viewer join: %v", err)
	}
	site, err = svc.CreateWebsite(ctx, ownerP, "Main Site", "example.com", &team.ID)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	return
}

func strPtr(s string) *string   { return &s }
func numPtr(f float64) *float64 { return &f }

func seedAnalyticsData(t *testing.T, ctx context.Context, st *MemStore, siteID uuid.UUID, base time.Time) (s1, s2, s3 uuid.UUID) {
	t.Helper()
	s1 = uuid.New()
	s2 = uuid.New()
	s3 = uuid.New()
	v1 := uuid.New()
	v2 := uuid.New()
	v3 := uuid.New()
	v4 := uuid.New() // second visit for s1

	// Session 1: 2 pageviews + 1 custom event in v1 (non-bounce, 120s), plus 1 pageview in v4 (prev day)
	// Session 2: 1 pageview + 1 custom event in v2 (NOT bounce because custom event > 0, 30s)
	// Session 3: 1 pageview in v3 (BOUNCE)
	err := st.IngestIdentify(ctx, []store.IdentifyEnvelope{
		{
			WebsiteID:  siteID,
			SessionID:  s1,
			DistinctID: "user-1",
			Browser:    "Chrome",
			OS:         "Linux",
			Device:     "desktop",
			Screen:     "1920x1080",
			Language:   "en-US",
			Country:    "US ",
			Region:     "CA",
			City:       "San Francisco",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("pro"), DataType: store.DataTypeString},
				{Key: "seats", NumberValue: numPtr(10), DataType: store.DataTypeNumber},
			},
			CreatedAt: base.Add(-25 * time.Hour),
		},
		{
			WebsiteID:  siteID,
			SessionID:  s2,
			DistinctID: "user-2",
			Browser:    "Firefox",
			OS:         "macOS",
			Device:     "desktop",
			Screen:     "1440x900",
			Language:   "de-DE",
			Country:    "DE",
			Region:     "BE",
			City:       "Berlin",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("free"), DataType: store.DataTypeString},
				{Key: "seats", NumberValue: numPtr(1), DataType: store.DataTypeNumber},
			},
			CreatedAt: base.Add(-3 * time.Hour),
		},
		{
			WebsiteID: siteID,
			SessionID: s3,
			Browser:   "Safari",
			OS:        "iOS",
			Device:    "mobile",
			Language:  "en-GB",
			Country:   "GB",
			Region:    "ENG",
			City:      "London",
			CreatedAt: base.Add(-2 * time.Hour),
		},
	})
	if err != nil {
		t.Fatalf("IngestIdentify: %v", err)
	}

	err = st.IngestEvents(ctx, []store.EventEnvelope{
		// Previous period visit (yesterday relative to base)
		{
			EventID:   uuid.New(),
			WebsiteID: siteID,
			SessionID: s1,
			VisitID:   v4,
			EventType: 1,
			URLPath:   "/old",
			Hostname:  "www.example.com",
			CreatedAt: base.Add(-25 * time.Hour),
		},
		// Current period visit 1 (s1, v1): /pricing -> /signup -> event "signup"
		{
			EventID:        uuid.New(),
			WebsiteID:      siteID,
			SessionID:      s1,
			VisitID:        v1,
			EventType:      1,
			URLPath:        "/pricing",
			URLQuery:       "ref=1",
			ReferrerDomain: "google.com",
			PageTitle:      "Pricing",
			Hostname:       "www.example.com",
			UTMSource:      "google",
			UTMMedium:      "ppc",
			CreatedAt:      base.Add(-4 * time.Hour),
		},
		{
			EventID:        uuid.New(),
			WebsiteID:      siteID,
			SessionID:      s1,
			VisitID:        v1,
			EventType:      1,
			URLPath:        "/signup",
			ReferrerDomain: "example.com", // self-referral
			PageTitle:      "Sign Up",
			Hostname:       "www.example.com",
			CreatedAt:      base.Add(-4*time.Hour + 90*time.Second),
		},
		{
			EventID:   uuid.New(),
			WebsiteID: siteID,
			SessionID: s1,
			VisitID:   v1,
			EventType: 2,
			EventName: "signup",
			URLPath:   "/signup",
			Hostname:  "www.example.com",
			Properties: []store.DataProperty{
				{Key: "tier", StringValue: strPtr("enterprise"), DataType: store.DataTypeString},
				{Key: "tags", StringValue: strPtr(`["b2b","annual"]`), DataType: store.DataTypeArray},
				{Key: "annual", StringValue: strPtr("true"), DataType: store.DataTypeBoolean},
			},
			CreatedAt: base.Add(-4*time.Hour + 120*time.Second),
		},
		// Web vital event_type=5 should be excluded from traffic stats
		{
			EventID:   uuid.New(),
			WebsiteID: siteID,
			SessionID: s1,
			VisitID:   v1,
			EventType: 5,
			URLPath:   "/signup",
			Hostname:  "www.example.com",
			CreatedAt: base.Add(-4*time.Hour + 125*time.Second),
		},
		// Current period visit 2 (s2, v2): 1 pv + 1 event -> not a bounce
		{
			EventID:        uuid.New(),
			WebsiteID:      siteID,
			SessionID:      s2,
			VisitID:        v2,
			EventType:      1,
			URLPath:        "/docs",
			ReferrerDomain: "chatgpt.com",
			PageTitle:      "Docs",
			Hostname:       "www.example.com",
			CreatedAt:      base.Add(-3 * time.Hour),
		},
		{
			EventID:   uuid.New(),
			WebsiteID: siteID,
			SessionID: s2,
			VisitID:   v2,
			EventType: 2,
			EventName: "copy_snippet",
			URLPath:   "/docs",
			Hostname:  "www.example.com",
			CreatedAt: base.Add(-3*time.Hour + 30*time.Second),
		},
		// Current period visit 3 (s3, v3): 1 pv, 0 events -> BOUNCE, formula-like path for CSV export test
		{
			EventID:        uuid.New(),
			WebsiteID:      siteID,
			SessionID:      s3,
			VisitID:        v3,
			EventType:      1,
			URLPath:        "=CMD|'/C calc'!A0",
			ReferrerDomain: "t.co",
			PageTitle:      "Landing",
			Hostname:       "www.example.com",
			CreatedAt:      base.Add(-2 * time.Hour),
		},
	})
	if err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}
	return
}

func TestAnalyticsRBACAndResetAtClamping(t *testing.T) {
	ctx, svc, st, now, ownerP, _, viewerP, outsiderP, site := setupAnalyticsTestPrincipals(t)
	seedAnalyticsData(t, ctx, st, site.ID, *now)

	f := store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(-12 * time.Hour),
		EndAt:     *now,
	}

	// Outsider receives default-deny ErrNotFound on every analytics read.
	if _, err := svc.GetWebsiteStats(ctx, outsiderP, f); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetWebsiteStats outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetWebsitePageviews(ctx, outsiderP, f); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetWebsitePageviews outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetWebsiteMetrics(ctx, outsiderP, "path", f); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetWebsiteMetrics outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetWebsiteExpandedMetrics(ctx, outsiderP, "path", f); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetWebsiteExpandedMetrics outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetWebsiteValues(ctx, outsiderP, "path", f); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetWebsiteValues outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetWebsiteActive(ctx, outsiderP, site.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetWebsiteActive outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetWebsiteDateRange(ctx, outsiderP, site.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetWebsiteDateRange outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetWebsiteRealtime(ctx, outsiderP, f); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetWebsiteRealtime outsider: got %v, want ErrNotFound", err)
	}
	if _, _, err := svc.ExportWebsiteZIP(ctx, outsiderP, f); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("ExportWebsiteZIP outsider: got %v, want ErrNotFound", err)
	}

	// View-only team member CAN read analytics.
	stats, err := svc.GetWebsiteStats(ctx, viewerP, f)
	if err != nil {
		t.Fatalf("viewer GetWebsiteStats: %v", err)
	}
	if stats.Pageviews != 4 || stats.Visitors != 3 || stats.Visits != 3 || stats.Bounces != 1 || stats.TotalTime != 150 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	// Invalid date range rejected.
	badRange := f
	badRange.EndAt = badRange.StartAt.Add(-time.Minute)
	if _, err := svc.GetWebsiteStats(ctx, ownerP, badRange); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for endAt < startAt, got %v", err)
	}

	// ResetAt clamping (simulate ResetWebsite timestamp without deleting events to verify service clamping).
	resetAt := now.Add(-3*time.Hour - 30*time.Minute)
	if err := st.ResetWebsite(ctx, site.ID, resetAt); err != nil {
		t.Fatalf("ResetWebsite: %v", err)
	}
	clampedStats, err := svc.GetWebsiteStats(ctx, ownerP, f)
	if err != nil {
		t.Fatalf("clamped GetWebsiteStats: %v", err)
	}
	// s1's events were at -4h (before resetAt), so only s2 and s3 remain.
	if clampedStats.Pageviews != 2 || clampedStats.Visitors != 2 || clampedStats.Bounces != 1 || clampedStats.TotalTime != 30 {
		t.Fatalf("expected clamped stats {2,2,2,1,30}, got %+v", clampedStats.StatsSummary)
	}
	dr, err := svc.GetWebsiteDateRange(ctx, ownerP, site.ID)
	if err != nil || dr.StartDate == nil || !dr.StartDate.Equal(resetAt) {
		t.Fatalf("expected clamped DateRange startDate=%v, got %+v (err=%v)", resetAt, dr, err)
	}
}

func TestAnalyticsStatsComparisonSeriesMetricsAndExport(t *testing.T) {
	ctx, svc, st, now, ownerP, _, _, _, site := setupAnalyticsTestPrincipals(t)
	seedAnalyticsData(t, ctx, st, site.ID, *now)

	// Query a 6h window ending at now+2h so elapsed whole hours = 6h (compares [-12h, -6h]) or ending at *now
	// For s1's previous-day event at -25h: query [-24h, 0h] with compare=prev and s.now() = *now -> compares [-48h, -24h]!
	stats, err := svc.GetWebsiteStats(ctx, ownerP, store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(-24 * time.Hour),
		EndAt:     *now,
	})
	if err != nil {
		t.Fatalf("GetWebsiteStats: %v", err)
	}
	if stats.Pageviews != 4 || stats.Visitors != 3 || stats.Visits != 3 || stats.Bounces != 1 || stats.TotalTime != 150 {
		t.Fatalf("unexpected current stats: %+v", stats.StatsSummary)
	}
	if stats.Comparison.Pageviews != 1 || stats.Comparison.Visitors != 1 || stats.Comparison.Bounces != 1 {
		t.Fatalf("expected prev comparison {1 pv, 1 vis, 1 bounce}, got %+v", stats.Comparison)
	}

	// ExcludeBounce drops s3 (the single bounced visit).
	noBounce, err := svc.GetWebsiteStats(ctx, ownerP, store.AnalyticsFilter{
		WebsiteID:     site.ID,
		StartAt:       now.Add(-12 * time.Hour),
		EndAt:         *now,
		ExcludeBounce: true,
	})
	if err != nil {
		t.Fatalf("ExcludeBounce GetWebsiteStats: %v", err)
	}
	if noBounce.Pageviews != 3 || noBounce.Visitors != 2 || noBounce.Bounces != 0 {
		t.Fatalf("unexpected ExcludeBounce stats: %+v", noBounce.StatsSummary)
	}

	// Pageviews series with timezone & Compare="prev" (zero-filled buckets)
	series, err := svc.GetWebsitePageviews(ctx, ownerP, store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(-24 * time.Hour),
		EndAt:     *now,
		Timezone:  "America/New_York",
		Unit:      "hour",
		Compare:   "prev",
	})
	if err != nil {
		t.Fatalf("GetWebsitePageviews: %v", err)
	}
	if series.StartDate.IsZero() || series.EndDate.IsZero() || len(series.Pageviews) != 25 || len(series.Sessions) != 25 {
		t.Fatalf("expected 25 zero-filled hourly points, got pv=%d sess=%d: %+v", len(series.Pageviews), len(series.Sessions), series)
	}
	var curPVSum int64
	for _, pt := range series.Pageviews {
		curPVSum += pt.Y
	}
	if curPVSum != 4 {
		t.Fatalf("expected current series pageviews sum=4, got %d", curPVSum)
	}
	if series.Compare == nil || len(series.Compare.Pageviews) != 25 || len(series.Compare.Sessions) != 25 {
		t.Fatalf("expected compare series with 25 zero-filled points, got %+v", series.Compare)
	}
	var cmpPVSum, cmpSessSum int64
	for _, pt := range series.Compare.Pageviews {
		cmpPVSum += pt.Y
	}
	for _, pt := range series.Compare.Sessions {
		cmpSessSum += pt.Y
	}
	if cmpPVSum != 1 || cmpSessSum != 1 {
		t.Fatalf("expected compare series totals {1 pv, 1 sess}, got {%d pv, %d sess}", cmpPVSum, cmpSessSum)
	}

	// Metrics: channel, domain (grouped in expanded vs raw in GetMetrics), event, city, entry, exit
	baseFilter := store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(-12 * time.Hour),
		EndAt:     *now,
	}

	channels, err := svc.GetWebsiteMetrics(ctx, ownerP, "channel", baseFilter)
	if err != nil {
		t.Fatalf("channel metrics: %v", err)
	}
	wantChannels := map[string]int64{"paidSearch": 1, "llm": 1, "organicSocial": 1}
	gotChannels := map[string]int64{}
	for _, r := range channels {
		gotChannels[r.X] = r.Y
	}
	if !reflect.DeepEqual(gotChannels, wantChannels) {
		t.Fatalf("channel metrics = %v, want %v", gotChannels, wantChannels)
	}

	domainMetrics, err := svc.GetWebsiteMetrics(ctx, ownerP, "domain", baseFilter)
	if err != nil {
		t.Fatalf("domain metrics: %v", err)
	}
	expandedDomains, err := svc.GetWebsiteExpandedMetrics(ctx, ownerP, "domain", baseFilter)
	if err != nil {
		t.Fatalf("expanded domain metrics: %v", err)
	}
	if len(domainMetrics) != len(expandedDomains) {
		t.Fatalf("domain metrics len=%d != expanded len=%d: metrics=%+v expanded=%+v", len(domainMetrics), len(expandedDomains), domainMetrics, expandedDomains)
	}
	gotDomainCounts := map[string]int64{}
	for _, r := range domainMetrics {
		gotDomainCounts[r.X] = r.Y
	}
	wantDomainCounts := map[string]int64{"google.com": 1, "twitter.com": 1, "chatgpt.com": 1}
	if !reflect.DeepEqual(gotDomainCounts, wantDomainCounts) {
		t.Fatalf("GetWebsiteMetrics(domain) = %v, want %v", gotDomainCounts, wantDomainCounts)
	}
	gotExpandedByName := map[string]domain.ExpandedMetricRow{}
	for _, r := range expandedDomains {
		gotExpandedByName[r.Name] = r
		if gotDomainCounts[r.Name] != r.Visitors {
			t.Fatalf("domain %q mismatch: GetMetrics=%d vs GetExpandedMetrics.Visitors=%d", r.Name, gotDomainCounts[r.Name], r.Visitors)
		}
	}
	if g := gotExpandedByName["google.com"]; g.Pageviews != 1 || g.Visitors != 1 || g.Visits != 1 || g.Bounces != 0 || g.TotalTime != 120 {
		t.Fatalf("unexpected expanded domain row for google.com: %+v", g)
	}
	if c := gotExpandedByName["chatgpt.com"]; c.Pageviews != 1 || c.Visitors != 1 || c.Visits != 1 || c.Bounces != 0 || c.TotalTime != 30 {
		t.Fatalf("unexpected expanded domain row for chatgpt.com: %+v", c)
	}
	if tw := gotExpandedByName["twitter.com"]; tw.Pageviews != 1 || tw.Visitors != 1 || tw.Visits != 1 || tw.Bounces != 1 || tw.TotalTime != 0 {
		t.Fatalf("unexpected expanded domain row for twitter.com: %+v", tw)
	}

	expandedPaths, err := svc.GetWebsiteExpandedMetrics(ctx, ownerP, "path", baseFilter)
	if err != nil {
		t.Fatalf("expanded path metrics: %v", err)
	}
	pathByName := map[string]domain.ExpandedMetricRow{}
	for _, r := range expandedPaths {
		pathByName[r.Name] = r
	}
	if p := pathByName["/pricing"]; p.Pageviews != 1 || p.Bounces != 0 || p.TotalTime != 120 {
		t.Fatalf("unexpected expanded path row for /pricing: %+v", p)
	}
	if p := pathByName["/docs"]; p.Pageviews != 1 || p.Bounces != 0 || p.TotalTime != 30 {
		t.Fatalf("unexpected expanded path row for /docs: %+v", p)
	}
	if p := pathByName["=CMD|'/C calc'!A0"]; p.Pageviews != 1 || p.Bounces != 1 || p.TotalTime != 0 {
		t.Fatalf("unexpected expanded path row for bounced page: %+v", p)
	}

	cities, err := svc.GetWebsiteMetrics(ctx, ownerP, "city", baseFilter)
	if err != nil || len(cities) != 3 {
		t.Fatalf("city metrics: got %+v, err=%v", cities, err)
	}
	for _, c := range cities {
		if c.X == "San Francisco" && c.Country != "US" {
			t.Fatalf("expected trimmed country US for San Francisco, got %q", c.Country)
		}
	}

	events, err := svc.GetWebsiteMetrics(ctx, ownerP, "event", baseFilter)
	if err != nil || len(events) != 2 {
		t.Fatalf("event metrics: got %+v, err=%v", events, err)
	}

	entries, err := svc.GetWebsiteMetrics(ctx, ownerP, "entry", baseFilter)
	if err != nil || len(entries) != 3 {
		t.Fatalf("entry metrics: got %+v, err=%v", entries, err)
	}
	exits, err := svc.GetWebsiteMetrics(ctx, ownerP, "exit", baseFilter)
	if err != nil || len(exits) != 3 {
		t.Fatalf("exit metrics: got %+v, err=%v", exits, err)
	}

	// Values autocomplete: language is normalized ("en"), referrer excludes self-referral, and honors active filters
	langs, err := svc.GetWebsiteValues(ctx, ownerP, "language", store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(-30 * time.Hour),
		EndAt:     *now,
		Search:    "en",
	})
	if err != nil || len(langs) != 1 || langs[0].Value != "en" || langs[0].Count != 2 {
		t.Fatalf("language values: got %+v, err=%v", langs, err)
	}

	filteredPaths, err := svc.GetWebsiteValues(ctx, ownerP, "path", store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(-12 * time.Hour),
		EndAt:     *now,
		Predicates: []store.FilterPredicate{
			{Field: "country", Operator: store.OpEq, Value: "DE"},
		},
	})
	if err != nil || len(filteredPaths) != 1 || filteredPaths[0].Value != "/docs" || filteredPaths[0].Count != 2 {
		t.Fatalf("filtered path values: got %+v, err=%v", filteredPaths, err)
	}

	filteredEvents, err := svc.GetWebsiteValues(ctx, ownerP, "event", store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(-12 * time.Hour),
		EndAt:     *now,
		Predicates: []store.FilterPredicate{
			{Field: "country", Operator: store.OpEq, Value: "DE"},
		},
	})
	if err != nil || len(filteredEvents) != 1 || filteredEvents[0].Value != "copy_snippet" || filteredEvents[0].Count != 1 {
		t.Fatalf("filtered event values: got %+v, err=%v", filteredEvents, err)
	}

	filteredLangs, err := svc.GetWebsiteValues(ctx, ownerP, "language", store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(-30 * time.Hour),
		EndAt:     *now,
		Predicates: []store.FilterPredicate{
			{Field: "country", Operator: store.OpEq, Value: "US"},
		},
	})
	if err != nil || len(filteredLangs) != 1 || filteredLangs[0].Value != "en" || filteredLangs[0].Count != 1 {
		t.Fatalf("filtered language values: got %+v, err=%v", filteredLangs, err)
	}

	// Property filter (event + session scope)
	propStats, err := svc.GetWebsiteStats(ctx, ownerP, store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(-12 * time.Hour),
		EndAt:     *now,
		PropertyFilters: []store.PropertyFilterPredicate{
			{Scope: "session", Key: "seats", DataType: store.DataTypeNumber, Operator: store.OpGTE, Value: "5"},
			{Scope: "event", Key: "tags", DataType: store.DataTypeArray, Operator: store.OpContains, Value: "b2b"},
		},
	})
	if err != nil {
		t.Fatalf("property filter stats: %v", err)
	}
	// Only the custom event on s1 matches epf, so c == 0 in stats (pageviews has no tags prop),
	// whereas GetWebsiteMetrics("event", ...) sees the custom event!
	if propStats.Pageviews != 0 {
		t.Fatalf("expected 0 pageviews for event-scoped property filter, got %d", propStats.Pageviews)
	}
	propEvents, err := svc.GetWebsiteMetrics(ctx, ownerP, "event", store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(-12 * time.Hour),
		EndAt:     *now,
		PropertyFilters: []store.PropertyFilterPredicate{
			{Scope: "session", Key: "seats", DataType: store.DataTypeNumber, Operator: store.OpGTE, Value: "5"},
			{Scope: "event", Key: "tags", DataType: store.DataTypeArray, Operator: store.OpContains, Value: "b2b"},
			{Scope: "event", Key: "annual", DataType: store.DataTypeBoolean, Operator: store.OpTrue},
		},
	})
	if err != nil || len(propEvents) != 1 || propEvents[0].X != "signup" {
		t.Fatalf("expected event signup from epf+spf, got %+v (err=%v)", propEvents, err)
	}

	// ExportWebsiteZIP
	zipName, zipBytes, err := svc.ExportWebsiteZIP(ctx, ownerP, baseFilter)
	if err != nil {
		t.Fatalf("ExportWebsiteZIP: %v", err)
	}
	if zipName != "fathom-example.com.zip" {
		t.Fatalf("unexpected zip filename %q", zipName)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	wantFiles := map[string]bool{
		"events.csv": false, "pages.csv": false, "referrers.csv": false,
		"browsers.csv": false, "os.csv": false, "devices.csv": false, "countries.csv": false,
	}
	for _, zf := range zr.File {
		if _, ok := wantFiles[zf.Name]; !ok {
			t.Fatalf("unexpected zip entry %q", zf.Name)
		}
		wantFiles[zf.Name] = true
		if zf.Name == "pages.csv" {
			rc, err := zf.Open()
			if err != nil {
				t.Fatal(err)
			}
			recs, err := csv.NewReader(rc).ReadAll()
			rc.Close()
			if err != nil {
				t.Fatal(err)
			}
			foundSanitized := false
			for _, rec := range recs {
				if rec[0] == "'=CMD|'/C calc'!A0" {
					foundSanitized = true
				}
			}
			if !foundSanitized {
				t.Fatalf("expected formula-sanitized cell in pages.csv, got %v", recs)
			}
		}
	}
	for name, seen := range wantFiles {
		if !seen {
			t.Fatalf("missing %q in export zip", name)
		}
	}
}

func TestSegmentsCohortsAnnotationsAndRealtime(t *testing.T) {
	ctx, svc, st, now, ownerP, memberP, viewerP, outsiderP, site := setupAnalyticsTestPrincipals(t)
	seedAnalyticsData(t, ctx, st, site.ID, *now)

	// Other website for cross-site scoping checks
	otherSite, err := svc.CreateWebsite(ctx, ownerP, "Other", "other.example.com", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Segment RBAC: viewer gets ErrForbidden, outsider gets ErrNotFound, member can write.
	segParams := domain.SegmentParameters{
		Filters: []domain.FilterRule{
			{Name: "country", Operator: "eq", Value: "US,DE"},
		},
		SessionPropertyFilters: []domain.PropertyFilterRule{
			{PropertyName: "seats", DataType: store.DataTypeNumber, Operator: "gte", Value: "5"},
		},
		Match: "all",
	}
	if _, err := svc.CreateSegment(ctx, viewerP, site.ID, "Enterprise", segParams); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer CreateSegment: got %v, want ErrForbidden", err)
	}
	if _, err := svc.CreateSegment(ctx, outsiderP, site.ID, "Enterprise", segParams); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider CreateSegment: got %v, want ErrNotFound", err)
	}
	// Invalid segment inputs
	if _, err := svc.CreateSegment(ctx, memberP, site.ID, "", segParams); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("empty segment name: got %v, want ErrValidation", err)
	}
	if _, err := svc.CreateSegment(ctx, memberP, site.ID, "Empty", domain.SegmentParameters{}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("empty segment rules: got %v, want ErrValidation", err)
	}
	if _, err := svc.CreateSegment(ctx, memberP, site.ID, "BadField", domain.SegmentParameters{
		Filters: []domain.FilterRule{{Name: "bogus", Operator: "eq", Value: "x"}},
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("invalid segment field: got %v, want ErrValidation", err)
	}

	seg, err := svc.CreateSegment(ctx, memberP, site.ID, "Enterprise US", segParams)
	if err != nil {
		t.Fatalf("member CreateSegment: %v", err)
	}
	// Segment on otherSite is invisible via GetWebsiteStats on otherSite
	if _, err := svc.GetWebsiteStats(ctx, ownerP, store.AnalyticsFilter{
		WebsiteID: otherSite.ID,
		StartAt:   now.Add(-12 * time.Hour),
		EndAt:     *now,
		SegmentID: &seg.ID,
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-site SegmentID: got %v, want ErrNotFound", err)
	}
	// Apply SegmentID on site: only s1 matches (country=US, seats>=5)
	segStats, err := svc.GetWebsiteStats(ctx, viewerP, store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(-12 * time.Hour),
		EndAt:     *now,
		SegmentID: &seg.ID,
	})
	if err != nil {
		t.Fatalf("GetWebsiteStats with SegmentID: %v", err)
	}
	if segStats.Visitors != 1 || segStats.Pageviews != 2 {
		t.Fatalf("expected segment stats {2 pv, 1 vis}, got %+v", segStats.StatsSummary)
	}

	if _, err := svc.UpdateSegment(ctx, memberP, site.ID, seg.ID, "Enterprise Renamed", segParams); err != nil {
		t.Fatalf("UpdateSegment: %v", err)
	}
	segs, total, err := svc.ListSegments(ctx, viewerP, site.ID, "Renamed", 1, 10)
	if err != nil || total != 1 || len(segs) != 1 {
		t.Fatalf("ListSegments: got %v total=%d err=%v", segs, total, err)
	}

	// Cohort validation & application
	if _, err := svc.CreateCohort(ctx, viewerP, site.ID, "Signups", domain.CohortDefinition{
		DateRange: "24h", Action: domain.CohortAction{Type: "event", Value: "signup"},
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer CreateCohort: got %v, want ErrForbidden", err)
	}
	if _, err := svc.CreateCohort(ctx, memberP, site.ID, "BadRange", domain.CohortDefinition{
		DateRange: "bogus", Action: domain.CohortAction{Type: "event", Value: "signup"},
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("bad cohort dateRange: got %v, want ErrValidation", err)
	}
	if _, err := svc.CreateCohort(ctx, memberP, site.ID, "BadAction", domain.CohortDefinition{
		DateRange: "24h", Action: domain.CohortAction{Type: "click", Value: "signup"},
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("bad cohort action: got %v, want ErrValidation", err)
	}

	coh, err := svc.CreateCohort(ctx, memberP, site.ID, "Signed Up Today", domain.CohortDefinition{
		DateRange: "24h",
		Action:    domain.CohortAction{Type: "event", Value: "signup"},
	})
	if err != nil {
		t.Fatalf("CreateCohort: %v", err)
	}
	cohStats, err := svc.GetWebsiteStats(ctx, viewerP, store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(-12 * time.Hour),
		EndAt:     *now,
		CohortID:  &coh.ID,
	})
	if err != nil {
		t.Fatalf("GetWebsiteStats with CohortID: %v", err)
	}
	if cohStats.Visitors != 1 || cohStats.Pageviews != 2 {
		t.Fatalf("expected cohort stats {2 pv, 1 vis}, got %+v", cohStats.StatsSummary)
	}

	// Annotations CRUD & RBAC
	if _, err := svc.CreateAnnotation(ctx, viewerP, site.ID, *now, true, "Launch", "v1"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer CreateAnnotation: got %v, want ErrForbidden", err)
	}
	if _, err := svc.CreateAnnotation(ctx, memberP, site.ID, *now, true, "", "v1"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("empty annotation title: got %v, want ErrValidation", err)
	}
	ann, err := svc.CreateAnnotation(ctx, memberP, site.ID, now.Add(-2*time.Hour), false, "Deploy v1", "Release notes")
	if err != nil {
		t.Fatalf("CreateAnnotation: %v", err)
	}
	if ann.UserID == nil || *ann.UserID != memberP.User.ID {
		t.Fatalf("expected annotation UserID=%v, got %v", memberP.User.ID, ann.UserID)
	}
	annUpdated, err := svc.UpdateAnnotation(ctx, ownerP, site.ID, ann.ID, now.Add(-1*time.Hour), true, "Deploy v1.1", "Updated")
	if err != nil {
		t.Fatalf("UpdateAnnotation: %v", err)
	}
	if annUpdated.UserID == nil || *annUpdated.UserID != memberP.User.ID {
		t.Fatalf("expected UpdateAnnotation to preserve creator UserID, got %v", annUpdated.UserID)
	}
	anns, annTotal, err := svc.ListAnnotations(ctx, viewerP, site.ID, nil, nil, "v1.1", 1, 10)
	if err != nil || annTotal != 1 || len(anns) != 1 {
		t.Fatalf("ListAnnotations: got %v total=%d err=%v", anns, annTotal, err)
	}

	// Realtime + Active visitors (deterministic via s.now())
	rtSess := uuid.New()
	rtVisit := uuid.New()
	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID:   uuid.New(),
			WebsiteID: site.ID,
			SessionID: rtSess,
			VisitID:   rtVisit,
			EventType: 1,
			URLPath:   "/live",
			Hostname:  "www.example.com",
			Country:   "CA",
			CreatedAt: now.Add(-5 * time.Minute),
		},
		{
			EventID:   uuid.New(),
			WebsiteID: site.ID,
			SessionID: rtSess,
			VisitID:   rtVisit,
			EventType: 2,
			EventName: "ping",
			URLPath:   "/live",
			Hostname:  "www.example.com",
			Country:   "CA",
			CreatedAt: now.Add(-4 * time.Minute),
		},
		// EventType == 5 (web vital) should be excluded from GetWebsiteActive and realtime.
		{
			EventID:   uuid.New(),
			WebsiteID: site.ID,
			SessionID: uuid.New(),
			VisitID:   uuid.New(),
			EventType: 5,
			URLPath:   "/live",
			Hostname:  "www.example.com",
			CreatedAt: now.Add(-1 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("ingest realtime: %v", err)
	}

	rt, err := svc.GetWebsiteRealtime(ctx, viewerP, store.AnalyticsFilter{WebsiteID: site.ID})
	if err != nil {
		t.Fatalf("GetWebsiteRealtime: %v", err)
	}
	if rt.Totals.Views != 1 || rt.Totals.Visitors != 1 || rt.Totals.Events != 1 || rt.Totals.Countries != 1 {
		t.Fatalf("unexpected realtime totals: %+v", rt.Totals)
	}
	if len(rt.Events) != 3 || rt.Events[0].Type != "event" || rt.Events[2].Type != "session" {
		t.Fatalf("unexpected realtime feed ordering/types: %+v", rt.Events)
	}

	active, err := svc.GetWebsiteActive(ctx, viewerP, site.ID)
	if err != nil || active != 1 {
		t.Fatalf("GetWebsiteActive: got %d (err=%v), want 1", active, err)
	}

	// Delete segment, cohort, annotation & verify DeleteWebsite cascades cleanly
	if err := svc.DeleteSegment(ctx, memberP, site.ID, seg.ID); err != nil {
		t.Fatalf("DeleteSegment: %v", err)
	}
	if err := svc.DeleteCohort(ctx, memberP, site.ID, coh.ID); err != nil {
		t.Fatalf("DeleteCohort: %v", err)
	}
	if err := svc.DeleteAnnotation(ctx, memberP, site.ID, ann.ID); err != nil {
		t.Fatalf("DeleteAnnotation: %v", err)
	}
	if err := svc.DeleteWebsite(ctx, ownerP, site.ID); err != nil {
		t.Fatalf("DeleteWebsite: %v", err)
	}
}

func TestPageviewsMultiDayGapAndCompareAlignment(t *testing.T) {
	ctx, svc, st, now, ownerP, _, _, _, site := setupAnalyticsTestPrincipals(t)
	// Fix *now to 2026-05-05 12:00:00Z
	*now = time.Date(2026, 5, 5, 12, 0, 0, 0, time.UTC)

	s1 := uuid.New()
	v1 := uuid.New()
	day0 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	day3 := time.Date(2026, 5, 4, 8, 0, 0, 0, time.UTC)      // 08:00 on prev day (after ResetAt 06:00)
	day3Early := time.Date(2026, 5, 4, 2, 0, 0, 0, time.UTC) // before ResetAt 06:00
	day4 := time.Date(2026, 5, 5, 9, 0, 0, 0, time.UTC)

	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{EventID: uuid.New(), WebsiteID: site.ID, SessionID: s1, VisitID: v1, EventType: 1, URLPath: "/d0", CreatedAt: day0},
		{EventID: uuid.New(), WebsiteID: site.ID, SessionID: s1, VisitID: v1, EventType: 1, URLPath: "/d3-early", CreatedAt: day3Early},
		{EventID: uuid.New(), WebsiteID: site.ID, SessionID: s1, VisitID: v1, EventType: 1, URLPath: "/d3", CreatedAt: day3},
		{EventID: uuid.New(), WebsiteID: site.ID, SessionID: s1, VisitID: v1, EventType: 1, URLPath: "/d4", CreatedAt: day4},
	}); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}

	// 1. Multi-day range with zero-filled gap days (May 2, May 3 have 0 events)
	gapSeries, err := svc.GetWebsitePageviews(ctx, ownerP, store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
		EndAt:     time.Date(2026, 5, 5, 23, 59, 59, 999*int(time.Millisecond), time.UTC),
		Unit:      store.UnitDay,
	})
	if err != nil {
		t.Fatalf("multi-day GetWebsitePageviews: %v", err)
	}
	if len(gapSeries.Pageviews) != 5 || len(gapSeries.Sessions) != 5 {
		t.Fatalf("expected 5 day buckets, got pv=%d sess=%d", len(gapSeries.Pageviews), len(gapSeries.Sessions))
	}
	wantDays := []struct {
		x string
		y int64
	}{
		{"2026-05-01T00:00:00Z", 1},
		{"2026-05-02T00:00:00Z", 0},
		{"2026-05-03T00:00:00Z", 0},
		{"2026-05-04T00:00:00Z", 2},
		{"2026-05-05T00:00:00Z", 1},
	}
	for i, w := range wantDays {
		if gapSeries.Pageviews[i].X != w.x || gapSeries.Pageviews[i].Y != w.y {
			t.Fatalf("bucket %d = %+v, want %+v", i, gapSeries.Pageviews[i], w)
		}
	}

	// 2. Compare alignment when EndAt > s.now() AND ResetAt clamps cmpFilter.StartAt forward
	resetAt := time.Date(2026, 5, 4, 6, 0, 0, 0, time.UTC)
	if err := st.ResetWebsite(ctx, site.ID, resetAt); err != nil {
		t.Fatalf("ResetWebsite: %v", err)
	}
	aligned, err := svc.GetWebsitePageviews(ctx, ownerP, store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC),
		EndAt:     time.Date(2026, 5, 5, 23, 59, 59, 999*int(time.Millisecond), time.UTC),
		Unit:      store.UnitHour,
		Compare:   "prev",
	})
	if err != nil {
		t.Fatalf("aligned GetWebsitePageviews: %v", err)
	}
	if len(aligned.Pageviews) != 24 {
		t.Fatalf("expected 24 current hour buckets, got %d", len(aligned.Pageviews))
	}
	// Elapsed whole hours at 12:00Z = 12 -> compare covers 2026-05-04 00:00..11:59 (12 buckets),
	// even though ResetAt clamped cmpFilter.StartAt to 06:00Z.
	if aligned.Compare == nil || len(aligned.Compare.Pageviews) != 12 || len(aligned.Compare.Sessions) != 12 {
		t.Fatalf("expected 12 aligned compare hour buckets, got %+v", aligned.Compare)
	}
	if aligned.Compare.Pageviews[0].X != "2026-05-04T00:00:00Z" || aligned.Compare.Pageviews[0].Y != 0 {
		t.Fatalf("expected compare bucket 0 at 00:00 with Y=0 (clamped by ResetAt), got %+v", aligned.Compare.Pageviews[0])
	}
	if aligned.Compare.Pageviews[8].X != "2026-05-04T08:00:00Z" || aligned.Compare.Pageviews[8].Y != 1 {
		t.Fatalf("expected compare bucket 8 at 08:00 with Y=1, got %+v", aligned.Compare.Pageviews[8])
	}

	// 3. Guard cmpEnd.Before(cmpStart) when querying a future range (> s.now())
	futureSeries, err := svc.GetWebsitePageviews(ctx, ownerP, store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(1 * time.Hour),
		EndAt:     now.Add(12 * time.Hour),
		Unit:      store.UnitHour,
		Compare:   "prev",
	})
	if err != nil {
		t.Fatalf("future GetWebsitePageviews: %v", err)
	}
	if futureSeries.Compare == nil || futureSeries.Compare.Pageviews == nil || len(futureSeries.Compare.Pageviews) != 0 ||
		futureSeries.Compare.Sessions == nil || len(futureSeries.Compare.Sessions) != 0 {
		t.Fatalf("expected empty non-nil compare slices when cmpEnd < cmpStart, got %+v", futureSeries.Compare)
	}
}

func TestRealtimeOver100EventsFullWindowAndFeedCap(t *testing.T) {
	ctx, svc, st, now, _, _, viewerP, _, site := setupAnalyticsTestPrincipals(t)

	var batch []store.EventEnvelope
	countries := []string{"US", "DE", "GB"}
	// 105 distinct pageview sessions + 15 custom events across 5 additional sessions = 120 events, 110 sessions
	for i := 0; i < 105; i++ {
		sid := uuid.New()
		vid := uuid.New()
		batch = append(batch, store.EventEnvelope{
			EventID:        uuid.New(),
			WebsiteID:      site.ID,
			SessionID:      sid,
			VisitID:        vid,
			EventType:      1,
			URLPath:        "/p/" + countries[i%len(countries)],
			ReferrerDomain: "ref" + countries[i%len(countries)] + ".example",
			Country:        countries[i%len(countries)],
			Hostname:       "www.example.com",
			CreatedAt:      now.Add(-time.Duration(i%20+1) * time.Minute),
		})
	}
	for i := 0; i < 15; i++ {
		sid := uuid.New()
		vid := uuid.New()
		// 5 distinct sessions, 3 events each
		if i >= 5 {
			sid = batch[105+(i%5)].SessionID
			vid = batch[105+(i%5)].VisitID
		}
		batch = append(batch, store.EventEnvelope{
			EventID:   uuid.New(),
			WebsiteID: site.ID,
			SessionID: sid,
			VisitID:   vid,
			EventType: 2,
			EventName: "click",
			URLPath:   "/cta",
			Country:   "FR",
			Hostname:  "www.example.com",
			CreatedAt: now.Add(-time.Duration(i%10+1) * time.Minute),
		})
	}
	if err := st.IngestEvents(ctx, batch); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}

	rt, err := svc.GetWebsiteRealtime(ctx, viewerP, store.AnalyticsFilter{WebsiteID: site.ID})
	if err != nil {
		t.Fatalf("GetWebsiteRealtime: %v", err)
	}
	if rt.Totals.Views != 105 || rt.Totals.Visitors != 110 || rt.Totals.Events != 15 || rt.Totals.Countries != 4 {
		t.Fatalf("unexpected full-window realtime totals: %+v", rt.Totals)
	}
	var urlTotal, refTotal, countryTotal int64
	for _, v := range rt.URLs {
		urlTotal += v
	}
	for _, v := range rt.Referrers {
		refTotal += v
	}
	for _, v := range rt.Countries {
		countryTotal += v
	}
	if urlTotal != 120 || refTotal != 105 || countryTotal != 110 {
		t.Fatalf("unexpected full-window breakdowns: urls=%d refs=%d countries=%d", urlTotal, refTotal, countryTotal)
	}
	if len(rt.Events) != 100 {
		t.Fatalf("expected realtime feed capped at 100, got %d", len(rt.Events))
	}
}

func TestCohortMatchAnyWithPathActionAndPredicates(t *testing.T) {
	ctx, svc, st, now, _, memberP, viewerP, _, site := setupAnalyticsTestPrincipals(t)

	sMatch := uuid.New()
	sNoAction := uuid.New()
	sNoPred := uuid.New()
	sVitalOnly := uuid.New()

	if err := st.IngestIdentify(ctx, []store.IdentifyEnvelope{
		{WebsiteID: site.ID, SessionID: sMatch, Country: "US", CreatedAt: now.Add(-2 * time.Hour)},
		{WebsiteID: site.ID, SessionID: sNoAction, Country: "US", CreatedAt: now.Add(-2 * time.Hour)},
		{WebsiteID: site.ID, SessionID: sNoPred, Country: "GB", CreatedAt: now.Add(-2 * time.Hour)},
		{WebsiteID: site.ID, SessionID: sVitalOnly, Country: "US", CreatedAt: now.Add(-2 * time.Hour)},
	}); err != nil {
		t.Fatalf("IngestIdentify: %v", err)
	}
	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{EventID: uuid.New(), WebsiteID: site.ID, SessionID: sMatch, VisitID: uuid.New(), EventType: 1, URLPath: "/pricing", CreatedAt: now.Add(-1 * time.Hour)},
		{EventID: uuid.New(), WebsiteID: site.ID, SessionID: sNoAction, VisitID: uuid.New(), EventType: 1, URLPath: "/docs", CreatedAt: now.Add(-1 * time.Hour)},
		{EventID: uuid.New(), WebsiteID: site.ID, SessionID: sNoPred, VisitID: uuid.New(), EventType: 1, URLPath: "/pricing", CreatedAt: now.Add(-1 * time.Hour)},
		// Web vital on /pricing should be skipped by cohort builder, while /docs is not the action path.
		{EventID: uuid.New(), WebsiteID: site.ID, SessionID: sVitalOnly, VisitID: uuid.New(), EventType: 5, URLPath: "/pricing", CreatedAt: now.Add(-1 * time.Hour)},
		{EventID: uuid.New(), WebsiteID: site.ID, SessionID: sVitalOnly, VisitID: uuid.New(), EventType: 1, URLPath: "/docs", CreatedAt: now.Add(-55 * time.Minute)},
	}); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}

	coh, err := svc.CreateCohort(ctx, memberP, site.ID, "Pricing US or Other", domain.CohortDefinition{
		DateRange: "24h",
		Match:     "any",
		Action:    domain.CohortAction{Type: "path", Value: "/pricing"},
		Filters: []domain.FilterRule{
			{Name: "path", Operator: "eq", Value: "/other"},
			{Name: "country", Operator: "eq", Value: "US"},
		},
	})
	if err != nil {
		t.Fatalf("CreateCohort: %v", err)
	}

	stats, err := svc.GetWebsiteStats(ctx, viewerP, store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now.Add(-4 * time.Hour),
		EndAt:     *now,
		CohortID:  &coh.ID,
	})
	if err != nil {
		t.Fatalf("GetWebsiteStats with cohort: %v", err)
	}
	if stats.Visitors != 1 || stats.Pageviews != 1 {
		t.Fatalf("expected only sMatch in cohort {1 pv, 1 vis}, got %+v", stats.StatsSummary)
	}
}

func TestGetWebsiteActiveDeterministicAndResetAt(t *testing.T) {
	ctx, svc, st, now, _, _, viewerP, _, site := setupAnalyticsTestPrincipals(t)

	sOld := uuid.New()
	sActive := uuid.New()
	sVital := uuid.New()
	sAfterReset := uuid.New()

	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{EventID: uuid.New(), WebsiteID: site.ID, SessionID: sOld, VisitID: uuid.New(), EventType: 1, URLPath: "/a", CreatedAt: now.Add(-6 * time.Minute)},
		{EventID: uuid.New(), WebsiteID: site.ID, SessionID: sActive, VisitID: uuid.New(), EventType: 1, URLPath: "/b", CreatedAt: now.Add(-4 * time.Minute)},
		{EventID: uuid.New(), WebsiteID: site.ID, SessionID: sVital, VisitID: uuid.New(), EventType: 5, URLPath: "/c", CreatedAt: now.Add(-1 * time.Minute)},
	}); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}

	active, err := svc.GetWebsiteActive(ctx, viewerP, site.ID)
	if err != nil || active != 1 {
		t.Fatalf("GetWebsiteActive before ResetAt: got %d (err=%v), want 1", active, err)
	}

	resetAt := now.Add(-2 * time.Minute)
	if err := st.ResetWebsite(ctx, site.ID, resetAt); err != nil {
		t.Fatalf("ResetWebsite: %v", err)
	}
	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{EventID: uuid.New(), WebsiteID: site.ID, SessionID: sAfterReset, VisitID: uuid.New(), EventType: 1, URLPath: "/d", CreatedAt: now.Add(-1 * time.Minute)},
	}); err != nil {
		t.Fatalf("IngestEvents after reset: %v", err)
	}

	activeAfter, err := svc.GetWebsiteActive(ctx, viewerP, site.ID)
	if err != nil || activeAfter != 1 {
		t.Fatalf("GetWebsiteActive after ResetAt: got %d (err=%v), want 1", activeAfter, err)
	}
}
