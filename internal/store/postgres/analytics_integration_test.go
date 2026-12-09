package postgres

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestMetricColumnHelpers(t *testing.T) {
	eventTypes := []string{
		"path", "fullPath", "entry", "exit", "referrer", "domain",
		"title", "query", "event", "tag", "hostname",
		"utmSource", "utmMedium", "utmCampaign", "utmContent", "utmTerm",
	}
	sessionTypes := []string{
		"browser", "os", "device", "screen", "language",
		"country", "city", "region", "distinctId",
	}

	for _, mt := range eventTypes {
		if !store.IsEventMetric(mt) || store.IsSessionMetric(mt) || !store.IsValidMetricType(mt) {
			t.Fatalf("unexpected classification for event metric %q", mt)
		}
	}
	for _, mt := range sessionTypes {
		if !store.IsSessionMetric(mt) || store.IsEventMetric(mt) || !store.IsValidMetricType(mt) {
			t.Fatalf("unexpected classification for session metric %q", mt)
		}
	}
	if !store.IsValidMetricType("channel") || store.IsEventMetric("channel") || store.IsSessionMetric("channel") {
		t.Fatalf("unexpected classification for channel metric")
	}
	if store.IsValidMetricType("unknown") || store.IsValidValueField("channel") || store.IsValidValueField("fullPath") {
		t.Fatalf("expected invalid metric/value types to be rejected")
	}
	if !store.IsValidValueField("path") || !store.IsValidValueField("country") || !store.IsValidValueField("utmSource") {
		t.Fatalf("expected valid value fields to be accepted")
	}
}

func TestChannelClassificationAndGroupedDomains(t *testing.T) {
	if len(store.ChannelIDs) != 15 {
		t.Fatalf("expected 15 ChannelIDs, got %d", len(store.ChannelIDs))
	}
	if len(store.GroupedDomains) != 17 {
		t.Fatalf("expected 17 GroupedDomains, got %d", len(store.GroupedDomains))
	}

	cases := []struct {
		name     string
		ref      string
		query    string
		medium   string
		source   string
		hostname string
		want     string
	}{
		{"direct", "", "", "", "", "example.com", "direct"},
		{"paidAds", "google.com", "gclid=123", "", "", "example.com", "paidAds"},
		{"referral utm", "partner.io", "a=1", "referral", "", "example.com", "referral"},
		{"affiliate", "partner.io", "a=1", "affiliate", "", "example.com", "affiliate"},
		{"sms", "", "a=1", "", "sms_blast", "example.com", "sms"},
		{"llm", "chatgpt.com", "", "", "", "example.com", "llm"},
		{"organicSearch", "google.co.uk", "", "", "", "example.com", "organicSearch"},
		{"paidSearch", "google.co.uk", "", "ppc", "", "example.com", "paidSearch"},
		{"organicSocial", "reddit.com", "", "", "", "example.com", "organicSocial"},
		{"paidSocial", "facebook.com", "", "paid_social", "", "example.com", "paidSocial"},
		{"email", "mail.yahoo.com", "", "", "", "example.com", "email"},
		{"organicShopping", "amazon.de", "", "", "", "example.com", "organicShopping"},
		{"paidShopping", "amazon.de", "", "paid", "", "example.com", "paidShopping"},
		{"organicVideo", "youtube.com", "", "", "", "example.com", "organicVideo"},
		{"paidVideo", "youtube.com", "", "paid", "", "example.com", "paidVideo"},
		{"selfReferralFallback", "example.com", "page=1", "", "", "www.example.com", "direct"},
		{"externalReferral", "blog.other.org", "ref=1", "", "", "www.example.com", "referral"},
	}

	seen := make(map[string]bool)
	for _, tc := range cases {
		got := store.ClassifyChannel(tc.ref, tc.query, tc.medium, tc.source, tc.hostname)
		if got != tc.want {
			t.Fatalf("%s: ClassifyChannel = %q, want %q", tc.name, got, tc.want)
		}
		seen[got] = true
	}
	for _, id := range store.ChannelIDs {
		if !seen[id] {
			t.Fatalf("channel ID %q not covered by test cases", id)
		}
	}

	if got := store.GroupDomain("google.co.uk"); got != "google.com" {
		t.Fatalf("GroupDomain(google.co.uk) = %q, want google.com", got)
	}
	if got := store.GroupDomain("t.co"); got != "twitter.com" {
		t.Fatalf("GroupDomain(t.co) = %q, want twitter.com", got)
	}
	if got := store.GroupDomain("ig.com"); got != "instagram.com" {
		t.Fatalf("GroupDomain(ig.com) = %q, want instagram.com", got)
	}
	if got := store.GroupDomain("unlisted.example"); got != "unlisted.example" {
		t.Fatalf("GroupDomain(unlisted.example) = %q, want unlisted.example", got)
	}
}

func TestFilterBuilderValidationAndSQL(t *testing.T) {
	now := time.Now().UTC()
	var ab argBuilder
	wPh := ab.add(uuid.New())
	sPh := ab.add(now.Add(-time.Hour))
	ePh := ab.add(now)
	tzPh := ab.add("UTC")

	built, err := buildAnalyticsFilter(&ab, store.AnalyticsFilter{
		WebsiteID:     uuid.New(),
		StartAt:       now.Add(-time.Hour),
		EndAt:         now,
		ExcludeBounce: true,
		Match:         "any",
		Predicates: []store.FilterPredicate{
			{Field: "country", Operator: store.OpEq, Value: "US,DE"},
			{Field: "language", Operator: store.OpNeq, Value: "fr"},
			{Field: "path", Operator: store.OpContains, Value: "100%_test\\path"},
			{Field: "referrer", Operator: store.OpRegex, Value: "^google\\.com$"},
			{Field: "title", Operator: store.OpNotRegex, Value: "admin"},
		},
		PropertyFilters: []store.PropertyFilterPredicate{
			{Scope: "event", Key: "plan", DataType: store.DataTypeString, Operator: store.OpEq, Value: "pro,enterprise"},
			{Scope: "session", Key: "seats", DataType: store.DataTypeNumber, Operator: store.OpGTE, Value: "5"},
		},
		CohortFilter: &store.ResolvedCohortFilter{
			StartAt:     now.Add(-24 * time.Hour),
			EndAt:       now,
			ActionType:  "path",
			ActionValue: "/pricing",
		},
	}, wPh, sPh, ePh, tzPh, false)
	if err != nil {
		t.Fatalf("buildAnalyticsFilter failed: %v", err)
	}

	if !built.needSessionJoin || built.sessionJoin == "" {
		t.Fatalf("expected session join when country/language predicates are present")
	}
	if !strings.Contains(built.whereClauses, "BTRIM(s.country) = ANY(") {
		t.Fatalf("expected BTRIM(s.country) in whereClauses: %s", built.whereClauses)
	}
	if !strings.Contains(built.whereClauses, "COALESCE(LOWER(LEFT(s.language, 2)), '') != ALL(") {
		t.Fatalf("expected COALESCE(LOWER(LEFT(s.language, 2)), '') in whereClauses: %s", built.whereClauses)
	}
	if !strings.Contains(built.whereClauses, `ESCAPE '\'`) {
		t.Fatalf("expected ESCAPE '\\' in ILIKE clause: %s", built.whereClauses)
	}
	if !strings.Contains(built.whereClauses, "regexp_replace(we.hostname") {
		t.Fatalf("expected self-referral exclusion for referrer predicate: %s", built.whereClauses)
	}
	if !strings.Contains(built.whereClauses, "FROM event_data") || !strings.Contains(built.whereClauses, "FROM session_data") {
		t.Fatalf("expected epf and spf subqueries in whereClauses: %s", built.whereClauses)
	}
	if !strings.Contains(built.cohortJoin, "we_c.url_path = ") || !strings.Contains(built.cohortJoin, "we_c.event_type != 5") {
		t.Fatalf("expected cohort subquery in cohortJoin: %s", built.cohortJoin)
	}
	if !strings.Contains(built.excludeBounceJoin, "exclude_bounce") {
		t.Fatalf("expected excludeBounce subquery: %s", built.excludeBounceJoin)
	}

	// Verify buildGroupedDomainExpr falls back to LOWER(col) rather than 'Other'.
	var abDom argBuilder
	domExpr := buildGroupedDomainExpr(&abDom, "we.referrer_domain")
	if !strings.Contains(domExpr, "ELSE LOWER(we.referrer_domain)") || strings.Contains(domExpr, "'Other'") {
		t.Fatalf("unexpected buildGroupedDomainExpr fallback: %s", domExpr)
	}

	// S9: cohort match=any must not force user predicates on "path" or "event" into AND.
	var abCohort argBuilder
	cohortOnly, err := buildCohortJoin(&abCohort, &store.ResolvedCohortFilter{
		StartAt:     now.Add(-24 * time.Hour),
		EndAt:       now,
		Match:       "any",
		ActionType:  "path",
		ActionValue: "/pricing",
		Predicates: []store.FilterPredicate{
			{Field: "path", Operator: store.OpEq, Value: "/home"},
			{Field: "country", Operator: store.OpEq, Value: "US"},
		},
	}, "$1")
	if err != nil {
		t.Fatalf("buildCohortJoin(path, match=any) failed: %v", err)
	}
	if !strings.Contains(cohortOnly, "AND we_c.url_path = ") {
		t.Fatalf("expected action path AND clause in cohortJoin: %s", cohortOnly)
	}
	if !strings.Contains(cohortOnly, "AND (\n  we_c.url_path = ANY(") || !strings.Contains(cohortOnly, "OR BTRIM(s_c.country) = ANY(") {
		t.Fatalf("expected path and country predicates inside OR group: %s", cohortOnly)
	}

	var abCohortEv argBuilder
	cohortEv, err := buildCohortJoin(&abCohortEv, &store.ResolvedCohortFilter{
		StartAt:     now.Add(-24 * time.Hour),
		EndAt:       now,
		Match:       "any",
		ActionType:  "event",
		ActionValue: "signup",
		Predicates: []store.FilterPredicate{
			{Field: "event", Operator: store.OpEq, Value: "click"},
			{Field: "country", Operator: store.OpEq, Value: "US"},
		},
	}, "$1")
	if err != nil {
		t.Fatalf("buildCohortJoin(event, match=any) failed: %v", err)
	}
	if !strings.Contains(cohortEv, "AND we_c.event_type = 2 AND we_c.event_name = ") {
		t.Fatalf("expected action event AND clause in cohortJoin: %s", cohortEv)
	}
	if !strings.Contains(cohortEv, "AND (\n  we_c.event_name = ANY(") || !strings.Contains(cohortEv, "OR BTRIM(s_c.country) = ANY(") {
		t.Fatalf("expected event and country predicates inside OR group: %s", cohortEv)
	}

	// Ensure injected SQL string never appears literally in SQL clauses.
	for _, forbidden := range []string{"US,DE", "100%_test", "pro,enterprise", "/pricing"} {
		if strings.Contains(built.whereClauses, forbidden) || strings.Contains(built.cohortJoin, forbidden) {
			t.Fatalf("raw filter value %q leaked into SQL text", forbidden)
		}
	}

	// Regex validation: > 256 chars and invalid syntax fail closed.
	var abBad argBuilder
	if _, err := buildAnalyticsFilter(&abBad, store.AnalyticsFilter{
		Predicates: []store.FilterPredicate{{Field: "path", Operator: store.OpRegex, Value: strings.Repeat("a", 257)}},
	}, "$1", "$2", "$3", "$4", false); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for >256 regex, got %v", err)
	}
	if _, err := buildAnalyticsFilter(&abBad, store.AnalyticsFilter{
		Predicates: []store.FilterPredicate{{Field: "path", Operator: store.OpNotRegex, Value: "[unclosed"}},
	}, "$1", "$2", "$3", "$4", false); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid regex, got %v", err)
	}
	if _, err := validateTimezone("Invalid/Zone'; DROP TABLE users;--"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid timezone, got %v", err)
	}
}

func TestMapPGError(t *testing.T) {
	for _, code := range []string{"2201B", "2201T", "2201W", "23503", "23514"} {
		if err := mapPGError(&pgconn.PgError{Code: code}); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("SQLSTATE %s: got %v, want ErrValidation", code, err)
		}
	}
	if err := mapPGError(&pgconn.PgError{Code: "23505"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("SQLSTATE 23505: got %v, want ErrConflict", err)
	}
	if err := mapPGError(pgx.ErrNoRows); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("pgx.ErrNoRows: got %v, want ErrNotFound", err)
	}
}

func TestPostgresAnalyticsIntegration(t *testing.T) {
	dsn := os.Getenv("FATHOM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("FATHOM_TEST_DATABASE_URL not set; skipping real PostgreSQL integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	st, err := New(ctx, dsn)
	if err != nil {
		t.Fatalf("postgres.New failed: %v", err)
	}
	defer st.Close()

	// Verify 0003_analytics_indexes.sql columns and indexes exist.
	for _, idx := range []string{
		"idx_segments_website_id",
		"idx_cohorts_website_id",
		"idx_annotations_website_date",
		"idx_website_events_website_event_type_created",
	} {
		var reg *string
		if err := st.pool.QueryRow(ctx, `SELECT to_regclass($1)::text`, idx).Scan(&reg); err != nil {
			t.Fatalf("check index %s failed: %v", idx, err)
		}
		if reg == nil || *reg != idx {
			t.Fatalf("expected index %s to exist, got %v", idx, reg)
		}
	}

	var colCount int
	if err := st.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM information_schema.columns
		WHERE table_name = 'annotations' AND column_name IN ('user_id', 'all_day')
	`).Scan(&colCount); err != nil || colCount != 2 {
		t.Fatalf("expected annotations user_id & all_day columns, got count=%d err=%v", colCount, err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	owner := domain.User{
		ID:          uuid.New(),
		OIDCIssuer:  "https://idp.example.com",
		OIDCSubject: "analytics-" + uuid.NewString()[:8],
		Username:    "anatst-" + uuid.NewString()[:8],
		Email:       "analytics@example.com",
		DisplayName: "Analytics Tester",
		Role:        domain.RoleAdmin,
		Locale:      "en-US",
		Theme:       "dark",
		IsActive:    true,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := st.CreateUser(ctx, owner); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	defer func() { _ = st.DeleteUser(ctx, owner.ID) }()

	site := domain.Website{
		ID:        uuid.New(),
		Name:      "Analytics Site",
		Domain:    "analytics.example",
		UserID:    &owner.ID,
		CreatedBy: owner.ID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	otherSite := domain.Website{
		ID:        uuid.New(),
		Name:      "Other Site",
		Domain:    "other.example",
		UserID:    &owner.ID,
		CreatedBy: owner.ID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := st.CreateWebsite(ctx, site); err != nil {
		t.Fatalf("CreateWebsite site failed: %v", err)
	}
	if err := st.CreateWebsite(ctx, otherSite); err != nil {
		t.Fatalf("CreateWebsite otherSite failed: %v", err)
	}

	// Ingest test traffic across 4 sessions:
	// - sessA: 2 pageviews (/home -> /pricing), 10s apart, organicSearch via google.co.uk
	// - sessB: 1 pageview (/landing) + 1 custom event (signup) 5s apart -> bounce suppressed! channel=llm (chatgpt.com)
	// - sessC: 1 pageview (/blog) only -> bounce! channel=paidAds (gclid=1), self-referral ignored in referrer/domain metrics
	// - sessD: 2 pageviews (/docs -> /api), 4s apart, paidSocial via t.co + utm_medium=paid_social
	sessA, visitA := uuid.New(), uuid.New()
	sessB, visitB := uuid.New(), uuid.New()
	sessC, visitC := uuid.New(), uuid.New()
	sessD, visitD := uuid.New(), uuid.New()

	strPtr := func(v string) *string { return &v }
	numPtr := func(v float64) *float64 { return &v }

	tBase := now.Add(-10 * time.Minute)
	err = st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessA, VisitID: visitA, EventType: 1,
			URLPath: "/home", URLQuery: "ref=nav", ReferrerDomain: "google.co.uk", Hostname: "www.analytics.example",
			Browser: "firefox", OS: "linux", Device: "desktop", Language: "en-US", Country: "US", Region: "CA", City: "San Francisco",
			CreatedAt: tBase,
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessA, VisitID: visitA, EventType: 1,
			URLPath: "/pricing", Hostname: "www.analytics.example",
			Browser: "firefox", OS: "linux", Device: "desktop", Language: "en-US", Country: "US", Region: "CA", City: "San Francisco",
			Properties: []store.DataProperty{{Key: "tier", StringValue: strPtr("pro"), DataType: store.DataTypeString}},
			CreatedAt:  tBase.Add(10 * time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessB, VisitID: visitB, EventType: 1,
			URLPath: "/landing", ReferrerDomain: "chatgpt.com", Hostname: "www.analytics.example",
			Browser: "chrome", OS: "macos", Device: "laptop", Language: "en-GB", Country: "GB", Region: "ENG", City: "London",
			CreatedAt: tBase.Add(1 * time.Minute),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessB, VisitID: visitB, EventType: 2, EventName: "signup",
			URLPath: "/landing", Hostname: "www.analytics.example",
			Browser: "chrome", OS: "macos", Device: "laptop", Language: "en-GB", Country: "GB", Region: "ENG", City: "London",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("team"), DataType: store.DataTypeString},
				{Key: "seats", NumberValue: numPtr(10), DataType: store.DataTypeNumber},
			},
			CreatedAt: tBase.Add(1*time.Minute + 5*time.Second),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessC, VisitID: visitC, EventType: 1,
			URLPath: "/blog", URLQuery: "gclid=xyz", ReferrerDomain: "analytics.example", Hostname: "www.analytics.example",
			Browser: "safari", OS: "ios", Device: "mobile", Language: "de-DE", Country: "DE", Region: "BE", City: "Berlin",
			CreatedAt: tBase.Add(2 * time.Minute),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessD, VisitID: visitD, EventType: 1,
			URLPath: "/docs", ReferrerDomain: "t.co", UTMMedium: "paid_social", Hostname: "www.analytics.example",
			Browser: "firefox", OS: "linux", Device: "desktop", Language: "en-US", Country: "US", Region: "NY", City: "New York",
			CreatedAt: tBase.Add(3 * time.Minute),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessD, VisitID: visitD, EventType: 1,
			URLPath: "/api", Hostname: "www.analytics.example",
			Browser: "firefox", OS: "linux", Device: "desktop", Language: "en-US", Country: "US", Region: "NY", City: "New York",
			CreatedAt: tBase.Add(3*time.Minute + 4*time.Second),
		},
	})
	if err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	if err := st.IngestIdentify(ctx, []store.IdentifyEnvelope{
		{
			WebsiteID: site.ID, SessionID: sessA, DistinctID: "alice",
			Properties: []store.DataProperty{{Key: "org_size", NumberValue: numPtr(50), DataType: store.DataTypeNumber}},
			CreatedAt:  tBase,
		},
	}); err != nil {
		t.Fatalf("IngestIdentify failed: %v", err)
	}

	baseFilter := store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   tBase.Add(-time.Minute),
		EndAt:     now.Add(time.Minute),
		Timezone:  "America/New_York",
		Unit:      "day",
	}

	// 1. GetWebsiteStats: pageviews=6, visitors=4, visits=4, bounces=1 (sessC only!), totaltime=10+5+0+4=19
	stats, err := st.GetWebsiteStats(ctx, baseFilter)
	if err != nil {
		t.Fatalf("GetWebsiteStats failed: %v", err)
	}
	if stats.Pageviews != 6 || stats.Visitors != 4 || stats.Visits != 4 || stats.Bounces != 1 || stats.TotalTime != 19 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	// ExcludeBounce drops sessC -> pageviews=5, visitors=3, visits=3, bounces=0, totaltime=19
	noBounceFilter := baseFilter
	noBounceFilter.ExcludeBounce = true
	noBounceStats, err := st.GetWebsiteStats(ctx, noBounceFilter)
	if err != nil {
		t.Fatalf("GetWebsiteStats(ExcludeBounce) failed: %v", err)
	}
	if noBounceStats.Pageviews != 5 || noBounceStats.Visitors != 3 || noBounceStats.Visits != 3 || noBounceStats.Bounces != 0 {
		t.Fatalf("unexpected ExcludeBounce stats: %+v", noBounceStats)
	}

	// 2. GetPageviewsSeries with Compare="prev" and multi-day gap zero-fill (M2)
	cmpFilter := baseFilter
	cmpFilter.Compare = "prev"
	series, err := st.GetPageviewsSeries(ctx, cmpFilter)
	if err != nil {
		t.Fatalf("GetPageviewsSeries failed: %v", err)
	}
	if len(series.Pageviews) == 0 || len(series.Sessions) == 0 || series.Compare == nil {
		t.Fatalf("unexpected PageviewsSeries: %+v", series)
	}

	multiDayStart := time.Date(tBase.UTC().Year(), tBase.UTC().Month(), tBase.UTC().Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -2)
	multiDayEnd := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 23, 59, 59, 0, time.UTC)
	multiDaySeries, err := st.GetPageviewsSeries(ctx, store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   multiDayStart,
		EndAt:     multiDayEnd,
		Timezone:  "UTC",
		Unit:      "day",
		Compare:   "prev",
	})
	if err != nil {
		t.Fatalf("GetPageviewsSeries(multi-day) failed: %v", err)
	}
	wantBuckets := int(multiDayEnd.Truncate(24*time.Hour).Sub(multiDayStart)/24/time.Hour) + 1
	if len(multiDaySeries.Pageviews) != wantBuckets || len(multiDaySeries.Sessions) != wantBuckets {
		t.Fatalf("expected %d zero-filled buckets, got pv=%d sess=%d", wantBuckets, len(multiDaySeries.Pageviews), len(multiDaySeries.Sessions))
	}
	if multiDaySeries.Pageviews[0].Y != 0 {
		t.Fatalf("expected zero-filled gap day, got %+v", multiDaySeries.Pageviews[0])
	}
	if multiDaySeries.Compare == nil || len(multiDaySeries.Compare.Pageviews) != wantBuckets || len(multiDaySeries.Compare.Sessions) != wantBuckets {
		t.Fatalf("expected zero-filled compare series of length %d, got %+v", wantBuckets, multiDaySeries.Compare)
	}

	// Inverted range with Compare="prev" guards cmpEnd.Before(cmpStart) and returns empty slices.
	invSeries, err := st.GetPageviewsSeries(ctx, store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   now,
		EndAt:     now.Add(-time.Hour),
		Timezone:  "UTC",
		Unit:      "day",
		Compare:   "prev",
	})
	if err != nil {
		t.Fatalf("GetPageviewsSeries(inverted) failed: %v", err)
	}
	if invSeries.Compare == nil || len(invSeries.Compare.Pageviews) != 0 || len(invSeries.Compare.Sessions) != 0 {
		t.Fatalf("expected empty compare series for cmpEnd < cmpStart, got %+v", invSeries.Compare)
	}

	// 3. GetMetrics: channel, language, country, city, domain, entry, exit, event, fullPath
	chanMetrics, err := st.GetMetrics(ctx, "channel", baseFilter)
	if err != nil {
		t.Fatalf("GetMetrics(channel) failed: %v", err)
	}
	chanMap := make(map[string]int64)
	for _, r := range chanMetrics {
		chanMap[r.X] = r.Y
	}
	if chanMap["organicSearch"] != 1 || chanMap["llm"] != 1 || chanMap["paidAds"] != 1 || chanMap["paidSocial"] != 1 {
		t.Fatalf("unexpected channel metrics: %+v", chanMap)
	}

	langMetrics, err := st.GetMetrics(ctx, "language", baseFilter)
	if err != nil {
		t.Fatalf("GetMetrics(language) failed: %v", err)
	}
	if len(langMetrics) == 0 || langMetrics[0].X != "en" || langMetrics[0].Y != 3 {
		t.Fatalf("expected top language 'en' with count 3, got %+v", langMetrics)
	}

	cityMetrics, err := st.GetMetrics(ctx, "city", baseFilter)
	if err != nil {
		t.Fatalf("GetMetrics(city) failed: %v", err)
	}
	if len(cityMetrics) == 0 || cityMetrics[0].Country == "" {
		t.Fatalf("expected city metrics with country populated, got %+v", cityMetrics)
	}

	// 4. GetMetrics(domain) & GetExpandedMetrics(domain/path): domain groups google.co.uk -> google.com
	// and t.co -> twitter.com; self-referral analytics.example is excluded; real bounces & totaltime computed.
	domainMetrics, err := st.GetMetrics(ctx, "domain", baseFilter)
	if err != nil {
		t.Fatalf("GetMetrics(domain) failed: %v", err)
	}
	domMetricMap := make(map[string]int64)
	for _, r := range domainMetrics {
		domMetricMap[r.X] = r.Y
	}
	for _, wantDom := range []string{"google.com", "twitter.com", "chatgpt.com"} {
		if domMetricMap[wantDom] != 1 {
			t.Fatalf("expected GetMetrics(domain)[%s]=1, got %+v", wantDom, domMetricMap)
		}
	}
	if _, ok := domMetricMap["analytics.example"]; ok {
		t.Fatalf("expected self-referral analytics.example to be excluded from GetMetrics(domain): %+v", domMetricMap)
	}

	expDomain, err := st.GetExpandedMetrics(ctx, "domain", baseFilter)
	if err != nil {
		t.Fatalf("GetExpandedMetrics(domain) failed: %v", err)
	}
	domainNames := make(map[string]domain.ExpandedMetricRow)
	for _, r := range expDomain {
		domainNames[r.Name] = r
	}
	if r, ok := domainNames["google.com"]; !ok || r.TotalTime != 10 || r.Bounces != 0 {
		t.Fatalf("expected google.com totaltime=10 bounces=0, got %+v (ok=%v)", r, ok)
	}
	if r, ok := domainNames["twitter.com"]; !ok || r.TotalTime != 4 || r.Bounces != 0 {
		t.Fatalf("expected twitter.com totaltime=4 bounces=0, got %+v (ok=%v)", r, ok)
	}
	if r, ok := domainNames["chatgpt.com"]; !ok || r.TotalTime != 5 || r.Bounces != 0 {
		t.Fatalf("expected chatgpt.com totaltime=5 bounces=0, got %+v (ok=%v)", r, ok)
	}
	if _, ok := domainNames["analytics.example"]; ok {
		t.Fatalf("expected self-referral analytics.example to be excluded: %+v", expDomain)
	}

	expPath, err := st.GetExpandedMetrics(ctx, "path", baseFilter)
	if err != nil {
		t.Fatalf("GetExpandedMetrics(path) failed: %v", err)
	}
	pathMap := make(map[string]domain.ExpandedMetricRow)
	for _, r := range expPath {
		pathMap[r.Name] = r
	}
	if r, ok := pathMap["/blog"]; !ok || r.Bounces != 1 || r.TotalTime != 0 {
		t.Fatalf("expected /blog bounces=1 totaltime=0, got %+v (ok=%v)", r, ok)
	}

	// Channel & session expanded metrics compute real bounces & totaltime.
	expCountry, err := st.GetExpandedMetrics(ctx, "country", baseFilter)
	if err != nil {
		t.Fatalf("GetExpandedMetrics(country) failed: %v", err)
	}
	countryMap := make(map[string]domain.ExpandedMetricRow)
	for _, r := range expCountry {
		countryMap[r.Name] = r
	}
	if countryMap["DE"].Bounces != 1 || countryMap["GB"].Bounces != 0 || countryMap["GB"].TotalTime != 5 {
		t.Fatalf("unexpected country expanded metrics: %+v", countryMap)
	}

	expChannel, err := st.GetExpandedMetrics(ctx, "channel", baseFilter)
	if err != nil {
		t.Fatalf("GetExpandedMetrics(channel) failed: %v", err)
	}
	if len(expChannel) != 4 {
		t.Fatalf("expected 4 channels in expanded metrics, got %+v", expChannel)
	}

	// 5. Property filters (epf + spf) and CohortFilter
	epfFilter := baseFilter
	epfFilter.PropertyFilters = []store.PropertyFilterPredicate{
		{Scope: "event", Key: "plan", DataType: store.DataTypeString, Operator: store.OpEq, Value: "team"},
		{Scope: "event", Key: "seats", DataType: store.DataTypeNumber, Operator: store.OpGTE, Value: "10"},
	}
	epfEvents, err := st.GetMetrics(ctx, "event", epfFilter)
	if err != nil || len(epfEvents) != 1 || epfEvents[0].X != "signup" {
		t.Fatalf("unexpected epf event metrics: %+v err=%v", epfEvents, err)
	}

	spfFilter := baseFilter
	spfFilter.PropertyFilters = []store.PropertyFilterPredicate{
		{Scope: "session", Key: "org_size", DataType: store.DataTypeNumber, Operator: store.OpGTE, Value: "50"},
	}
	spfStats, err := st.GetWebsiteStats(ctx, spfFilter)
	if err != nil || spfStats.Visitors != 1 || spfStats.Pageviews != 2 {
		t.Fatalf("unexpected spf stats: %+v err=%v", spfStats, err)
	}

	cohortFilter := baseFilter
	cohortFilter.CohortFilter = &store.ResolvedCohortFilter{
		StartAt:     tBase.Add(-time.Minute),
		EndAt:       now.Add(time.Minute),
		ActionType:  "event",
		ActionValue: "signup",
	}
	cohortStats, err := st.GetWebsiteStats(ctx, cohortFilter)
	if err != nil || cohortStats.Visitors != 1 || cohortStats.Pageviews != 1 {
		t.Fatalf("unexpected cohort stats: %+v err=%v", cohortStats, err)
	}

	// S9: cohort match=any with ActionType="path" and Predicates on path + country.
	cohortAnyFilter := baseFilter
	cohortAnyFilter.CohortFilter = &store.ResolvedCohortFilter{
		StartAt:     tBase.Add(-time.Minute),
		EndAt:       now.Add(time.Minute),
		Match:       "any",
		ActionType:  "path",
		ActionValue: "/pricing",
		Predicates: []store.FilterPredicate{
			{Field: "path", Operator: store.OpEq, Value: "/home"},
			{Field: "country", Operator: store.OpEq, Value: "US"},
		},
	}
	cohortAnyStats, err := st.GetWebsiteStats(ctx, cohortAnyFilter)
	if err != nil || cohortAnyStats.Visitors != 1 || cohortAnyStats.Pageviews != 2 {
		t.Fatalf("unexpected cohort match=any stats: %+v err=%v", cohortAnyStats, err)
	}

	// S7: Go-valid / PostgreSQL-invalid regex returns domain.ErrValidation.
	pgInvalidRegexFilter := baseFilter
	pgInvalidRegexFilter.Predicates = []store.FilterPredicate{
		{Field: "path", Operator: store.OpRegex, Value: "(?P<n>foo)"},
	}
	if _, err := st.GetWebsiteStats(ctx, pgInvalidRegexFilter); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for PG-invalid regex, got %v", err)
	}

	// 6. GetValues (S2), GetActiveVisitors, GetDateRange, GetRealtimeActivity
	vals, err := st.GetValues(ctx, "path", baseFilter)
	if err != nil || len(vals) == 0 {
		t.Fatalf("GetValues(path) failed: vals=%+v err=%v", vals, err)
	}
	langVals, err := st.GetValues(ctx, "language", baseFilter)
	if err != nil || len(langVals) != 2 || langVals[0].Value != "en" || langVals[0].Count != 3 {
		t.Fatalf("expected normalized GetValues(language) top 'en'=3, got vals=%+v err=%v", langVals, err)
	}
	usValFilter := baseFilter
	usValFilter.Predicates = []store.FilterPredicate{{Field: "country", Operator: store.OpEq, Value: "US"}}
	usPathVals, err := st.GetValues(ctx, "path", usValFilter)
	if err != nil || len(usPathVals) != 4 {
		t.Fatalf("expected 4 US paths from filtered GetValues(path), got vals=%+v err=%v", usPathVals, err)
	}
	for _, v := range usPathVals {
		if v.Value == "/landing" || v.Value == "/blog" {
			t.Fatalf("unexpected non-US path %q in filtered GetValues(path): %+v", v.Value, usPathVals)
		}
	}

	active, err := st.GetActiveVisitors(ctx, site.ID, time.Time{})
	if err != nil {
		t.Fatalf("GetActiveVisitors failed: %v", err)
	}
	_ = active

	dr, err := st.GetDateRange(ctx, site.ID)
	if err != nil || dr.StartDate == nil || dr.EndDate == nil {
		t.Fatalf("GetDateRange failed: dr=%+v err=%v", dr, err)
	}

	rtFilter := baseFilter
	rtFilter.Unit = "minute"
	rt, err := st.GetRealtimeActivity(ctx, rtFilter)
	if err != nil {
		t.Fatalf("GetRealtimeActivity failed: %v", err)
	}
	if rt.Totals.Views != 6 || rt.Totals.Visitors != 4 || rt.Totals.Events != 1 || rt.Totals.Countries != 3 {
		t.Fatalf("unexpected realtime totals: %+v", rt.Totals)
	}

	// 7. Segment, Cohort, and Annotation CRUD + tenant isolation
	seg, err := st.CreateSegment(ctx, domain.Segment{
		WebsiteID: site.ID,
		Name:      "US Firefox",
		Parameters: domain.SegmentParameters{
			Filters: []domain.FilterRule{
				{Name: "country", Operator: "eq", Value: "US"},
				{Name: "browser", Operator: "eq", Value: "firefox"},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateSegment failed: %v", err)
	}
	gotSeg, err := st.GetSegment(ctx, site.ID, seg.ID)
	if err != nil || gotSeg.Name != "US Firefox" || gotSeg.Type != "segment" {
		t.Fatalf("GetSegment failed: %+v err=%v", gotSeg, err)
	}
	if _, err := st.GetSegment(ctx, otherSite.ID, seg.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-website segment access, got %v", err)
	}
	segFilter := baseFilter
	segFilter.SegmentID = &seg.ID
	segStats, err := st.GetWebsiteStats(ctx, segFilter)
	if err != nil || segStats.Visitors != 2 || segStats.Pageviews != 4 {
		t.Fatalf("unexpected SegmentID stats: %+v err=%v", segStats, err)
	}

	seg.Name = "US Firefox Updated"
	if _, err := st.UpdateSegment(ctx, seg); err != nil {
		t.Fatalf("UpdateSegment failed: %v", err)
	}
	segs, segTotal, err := st.ListSegments(ctx, site.ID, "Updated", 10, 0)
	if err != nil || segTotal != 1 || len(segs) != 1 {
		t.Fatalf("ListSegments failed: total=%d len=%d err=%v", segTotal, len(segs), err)
	}
	if err := st.DeleteSegment(ctx, site.ID, seg.ID); err != nil {
		t.Fatalf("DeleteSegment failed: %v", err)
	}

	coh, err := st.CreateCohort(ctx, domain.Cohort{
		WebsiteID: site.ID,
		Name:      "Pricing Viewers",
		Definition: domain.CohortDefinition{
			DateRange: "24hour",
			Action:    domain.CohortAction{Type: "path", Value: "/pricing"},
			Filters:   []domain.FilterRule{{Name: "country", Operator: "eq", Value: "US"}},
		},
	})
	if err != nil {
		t.Fatalf("CreateCohort failed: %v", err)
	}
	gotCoh, err := st.GetCohort(ctx, site.ID, coh.ID)
	if err != nil || gotCoh.Type != "cohort" || gotCoh.Definition.Action.Value != "/pricing" {
		t.Fatalf("GetCohort failed: %+v err=%v", gotCoh, err)
	}
	coh.Name = "Pricing Visitors"
	if _, err := st.UpdateCohort(ctx, coh); err != nil {
		t.Fatalf("UpdateCohort failed: %v", err)
	}
	cohs, cohTotal, err := st.ListCohorts(ctx, site.ID, "Pricing", 10, 0)
	if err != nil || cohTotal != 1 || len(cohs) != 1 {
		t.Fatalf("ListCohorts failed: total=%d len=%d err=%v", cohTotal, len(cohs), err)
	}
	if err := st.DeleteCohort(ctx, site.ID, coh.ID); err != nil {
		t.Fatalf("DeleteCohort failed: %v", err)
	}

	ann, err := st.CreateAnnotation(ctx, domain.Annotation{
		WebsiteID:   site.ID,
		UserID:      &owner.ID,
		Title:       "v3.0 Release",
		Description: "Deployed new pricing page",
		EventDate:   now,
		AllDay:      false,
	})
	if err != nil {
		t.Fatalf("CreateAnnotation failed: %v", err)
	}
	gotAnn, err := st.GetAnnotation(ctx, site.ID, ann.ID)
	if err != nil || gotAnn.Title != "v3.0 Release" || gotAnn.AllDay {
		t.Fatalf("GetAnnotation failed: %+v err=%v", gotAnn, err)
	}
	ann.Title = "v3.0.1 Hotfix"
	ann.AllDay = true
	if _, err := st.UpdateAnnotation(ctx, ann); err != nil {
		t.Fatalf("UpdateAnnotation failed: %v", err)
	}
	from := now.Add(-time.Hour)
	to := now.Add(time.Hour)
	anns, annTotal, err := st.ListAnnotations(ctx, site.ID, &from, &to, "Hotfix", 10, 0)
	if err != nil || annTotal != 1 || len(anns) != 1 {
		t.Fatalf("ListAnnotations failed: total=%d len=%d err=%v", annTotal, len(anns), err)
	}
	if err := st.DeleteAnnotation(ctx, site.ID, ann.ID); err != nil {
		t.Fatalf("DeleteAnnotation failed: %v", err)
	}

	// 8. S4: >100 events realtime full-window totals/breakdowns + 100-cap feed.
	rtSite := domain.Website{
		ID:        uuid.New(),
		Name:      "Realtime Scale Site",
		Domain:    "rt.example",
		UserID:    &owner.ID,
		CreatedBy: owner.ID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := st.CreateWebsite(ctx, rtSite); err != nil {
		t.Fatalf("CreateWebsite rtSite failed: %v", err)
	}

	rtBatch := make([]store.EventEnvelope, 0, 110)
	rtBase := now.Add(-5 * time.Minute)
	for i := 0; i < 55; i++ {
		sid := uuid.New()
		vid := uuid.New()
		country := "US"
		if i >= 30 {
			country = "FR"
		}
		rtBatch = append(rtBatch, store.EventEnvelope{
			EventID: uuid.New(), WebsiteID: rtSite.ID, SessionID: sid, VisitID: vid, EventType: 1,
			URLPath: "/p1", ReferrerDomain: "google.com", Hostname: "rt.example",
			Browser: "chrome", OS: "linux", Device: "desktop", Language: "en-US", Country: country,
			CreatedAt: rtBase.Add(time.Duration(i*2) * time.Second),
		})
		if i < 50 {
			rtBatch = append(rtBatch, store.EventEnvelope{
				EventID: uuid.New(), WebsiteID: rtSite.ID, SessionID: sid, VisitID: vid, EventType: 1,
				URLPath: "/p2", ReferrerDomain: "bing.com", Hostname: "rt.example",
				Browser: "chrome", OS: "linux", Device: "desktop", Language: "en-US", Country: country,
				CreatedAt: rtBase.Add(time.Duration(i*2+1) * time.Second),
			})
		} else {
			rtBatch = append(rtBatch, store.EventEnvelope{
				EventID: uuid.New(), WebsiteID: rtSite.ID, SessionID: sid, VisitID: vid, EventType: 2, EventName: "cta",
				URLPath: "/p2", ReferrerDomain: "bing.com", Hostname: "rt.example",
				Browser: "chrome", OS: "linux", Device: "desktop", Language: "en-US", Country: country,
				CreatedAt: rtBase.Add(time.Duration(i*2+1) * time.Second),
			})
		}
	}
	if err := st.IngestEvents(ctx, rtBatch); err != nil {
		t.Fatalf("IngestEvents rtBatch failed: %v", err)
	}
	rtLarge, err := st.GetRealtimeActivity(ctx, store.AnalyticsFilter{
		WebsiteID: rtSite.ID,
		StartAt:   rtBase.Add(-time.Minute),
		EndAt:     now.Add(time.Minute),
		Timezone:  "UTC",
		Unit:      "minute",
	})
	if err != nil {
		t.Fatalf("GetRealtimeActivity(>100 events) failed: %v", err)
	}
	if len(rtLarge.Events) != 100 {
		t.Fatalf("expected realtime feed capped at 100, got %d", len(rtLarge.Events))
	}
	if rtLarge.Totals.Views != 105 || rtLarge.Totals.Visitors != 55 || rtLarge.Totals.Events != 5 || rtLarge.Totals.Countries != 2 {
		t.Fatalf("unexpected full-window realtime totals: %+v", rtLarge.Totals)
	}
	if rtLarge.Countries["US"] != 30 || rtLarge.Countries["FR"] != 25 {
		t.Fatalf("unexpected full-window realtime countries: %+v", rtLarge.Countries)
	}
	if rtLarge.URLs["/p1"] != 55 || rtLarge.URLs["/p2"] != 55 {
		t.Fatalf("unexpected full-window realtime URLs: %+v", rtLarge.URLs)
	}
	if rtLarge.Referrers["google.com"] != 55 || rtLarge.Referrers["bing.com"] != 55 {
		t.Fatalf("unexpected full-window realtime referrers: %+v", rtLarge.Referrers)
	}
}
