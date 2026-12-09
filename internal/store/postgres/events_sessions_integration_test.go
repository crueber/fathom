package postgres

import (
	"context"
	"errors"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestEventsSessionsHelpers(t *testing.T) {
	lim, off := normalizePagePagination(0, 0)
	if lim != 20 || off != 0 {
		t.Fatalf("expected default (20, 0), got (%d, %d)", lim, off)
	}
	lim, off = normalizePagePagination(3, 25)
	if lim != 25 || off != 50 {
		t.Fatalf("expected (25, 50), got (%d, %d)", lim, off)
	}
	lim, off = normalizePagePagination(1, 50000)
	if lim != maxPageSize || off != 0 {
		t.Fatalf("expected capped (%d, 0), got (%d, %d)", maxPageSize, lim, off)
	}
	lim, off = normalizePagePagination(999999, 20)
	if lim != 20 || off != (maxPage-1)*20 {
		t.Fatalf("expected page clamped to %d (off=%d), got (%d, %d)", maxPage, (maxPage-1)*20, lim, off)
	}

	if err := mapPGError(&pgconn.PgError{Code: "2201X"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected SQLSTATE 2201X mapped to ErrValidation, got %v", err)
	}

	unit, fmtStr, err := resolveUnitFormat("")
	if err != nil || unit != "day" || fmtStr == "" {
		t.Fatalf("resolveUnitFormat('') = (%q, %q, %v)", unit, fmtStr, err)
	}
	if _, _, err := resolveUnitFormat("week"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for unsupported unit, got %v", err)
	}

	for _, m := range []string{"", "sum", "avg", "count"} {
		expr, err := numericAggExpr(m, "ed.number_value", false)
		if err != nil || expr == "" {
			t.Fatalf("numericAggExpr(%q) failed: expr=%q err=%v", m, expr, err)
		}
	}
	if _, err := numericAggExpr("median", "ed.number_value", false); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for unsupported metric, got %v", err)
	}

	merged := mergePivotPropertyFilters(
		[]store.PropertyFilterPredicate{{Scope: "event", Key: "a", DataType: store.DataTypeString, Operator: store.OpEq, Value: "1"}},
		[]store.PropertyFilterPredicate{{Key: "b", DataType: store.DataTypeNumber, Operator: store.OpGT, Value: "2"}},
		"session",
	)
	if len(merged) != 2 || merged[1].Scope != "session" {
		t.Fatalf("unexpected merged property filters: %+v", merged)
	}

	var ab argBuilder
	ph1 := ab.tzPlaceholder("America/New_York")
	ph2 := ab.tzPlaceholder("America/New_York")
	if ph1 != "$1" || ph2 != "$1" || len(ab.args) != 1 {
		t.Fatalf("expected lazy tzPlaceholder reuse, got ph1=%s ph2=%s args=%v", ph1, ph2, ab.args)
	}

	arrExpr := safeJSONArrayExpr("ed.string_value")
	if !strings.Contains(arrExpr, "LEFT(BTRIM(ed.string_value), 1) = '['") {
		t.Fatalf("unexpected safeJSONArrayExpr: %s", arrExpr)
	}
}

func TestPostgresEventsSessionsIntegration(t *testing.T) {
	dsn := os.Getenv("FATHOM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("FATHOM_TEST_DATABASE_URL not set; skipping real PostgreSQL integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	st, err := New(ctx, dsn)
	if err != nil {
		t.Fatalf("postgres.New failed: %v", err)
	}
	defer st.Close()

	// Verify 0004/0006 indexes: tuned event_data and session_data indexes exist,
	// and redundant idx_session_links_website_distinct was dropped.
	for _, idx := range []string{
		"idx_event_data_event_website_created",
		"idx_session_data_website_key",
	} {
		var reg *string
		if err := st.pool.QueryRow(ctx, `SELECT to_regclass($1)::text`, idx).Scan(&reg); err != nil {
			t.Fatalf("check index %s failed: %v", idx, err)
		}
		if reg == nil || *reg != idx {
			t.Fatalf("expected index %s to exist, got %v", idx, reg)
		}
	}
	var droppedReg *string
	if err := st.pool.QueryRow(ctx, `SELECT to_regclass($1)::text`, "idx_session_links_website_distinct").Scan(&droppedReg); err != nil {
		t.Fatalf("check dropped index failed: %v", err)
	}
	if droppedReg != nil {
		t.Fatalf("expected idx_session_links_website_distinct to be dropped, got %q", *droppedReg)
	}

	now := time.Now().UTC().Truncate(time.Second)
	owner := domain.User{
		ID:          uuid.New(),
		OIDCIssuer:  "https://idp.example.com",
		OIDCSubject: "evsess-" + uuid.NewString()[:8],
		Username:    "evsess-" + uuid.NewString()[:8],
		Email:       "evsess@example.com",
		DisplayName: "Events Sessions Tester",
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
		Name:      "Events Sessions Site",
		Domain:    "evsess.example",
		UserID:    &owner.ID,
		CreatedBy: owner.ID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	otherSite := domain.Website{
		ID:        uuid.New(),
		Name:      "Other Isolation Site",
		Domain:    "isolated.example",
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

	// Deterministic UTC timestamp: Sunday 2026-06-07 14:15:00 UTC (DOW=0, Hour=14 in UTC; DOW=0, Hour=10 in America/New_York)
	tSun := time.Date(2026, 6, 7, 14, 15, 0, 0, time.UTC)
	// Monday 2026-06-08 02:30:00 UTC (DOW=1, Hour=2 in UTC; DOW=0, Hour=22 in America/New_York!)
	tMonUTC := time.Date(2026, 6, 8, 2, 30, 0, 0, time.UTC)

	sess1, visit1 := uuid.New(), uuid.New()
	visit1b := uuid.New()
	sess2, visit2 := uuid.New(), uuid.New()
	sess3, visit3 := uuid.New(), uuid.New()

	ev1ID := uuid.New()
	ev2ID := uuid.New()
	ev3ID := uuid.New()
	ev4ID := uuid.New()
	ev5ID := uuid.New()
	evSess3ID := uuid.New()
	evPerfID := uuid.New()

	strPtr := func(v string) *string { return &v }
	numPtr := func(v float64) *float64 { return &v }
	date1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	date2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)

	err = st.IngestEvents(ctx, []store.EventEnvelope{
		// sess1: self-referral first, then external referrer, 2 visits (10s + 20s = 30s totaltime), custom event purchase
		{
			EventID: ev1ID, WebsiteID: site.ID, SessionID: sess1, VisitID: visit1, EventType: 1,
			URLPath: "/home", URLQuery: "src=nav", ReferrerDomain: "evsess.example", Hostname: "www.evsess.example",
			Browser: "firefox", OS: "linux", Device: "desktop", Screen: "1920x1080", Language: "en-US", Country: "US", Region: "CA", City: "San Francisco",
			CreatedAt: tSun,
		},
		{
			EventID: ev2ID, WebsiteID: site.ID, SessionID: sess1, VisitID: visit1, EventType: 2, EventName: "purchase",
			URLPath: "/checkout", ReferrerDomain: "google.com", Hostname: "www.evsess.example",
			Browser: "firefox", OS: "linux", Device: "desktop", Screen: "1920x1080", Language: "en-US", Country: "US", Region: "CA", City: "San Francisco",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("pro"), DataType: store.DataTypeString},
				{Key: "amount", NumberValue: numPtr(100), DataType: store.DataTypeNumber},
				{Key: "vip", StringValue: strPtr("true"), DataType: store.DataTypeBoolean},
				{Key: "renew_at", DateValue: &date1, DataType: store.DataTypeDate},
				{Key: "tags", StringValue: strPtr(`["saas","annual"]`), DataType: store.DataTypeArray},
			},
			CreatedAt: tSun.Add(10 * time.Second),
		},
		{
			EventID: ev3ID, WebsiteID: site.ID, SessionID: sess1, VisitID: visit1b, EventType: 1,
			URLPath: "/account", Hostname: "www.evsess.example",
			Browser: "firefox", OS: "linux", Device: "desktop", Screen: "1920x1080", Language: "en-US", Country: "US", Region: "CA", City: "San Francisco",
			CreatedAt: tSun.Add(1 * time.Minute),
		},
		{
			EventID: ev4ID, WebsiteID: site.ID, SessionID: sess1, VisitID: visit1b, EventType: 2, EventName: "purchase",
			URLPath: "/upgrade", Hostname: "www.evsess.example",
			Browser: "firefox", OS: "linux", Device: "desktop", Screen: "1920x1080", Language: "en-US", Country: "US", Region: "CA", City: "San Francisco",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("enterprise"), DataType: store.DataTypeString},
				{Key: "amount", NumberValue: numPtr(200), DataType: store.DataTypeNumber},
				{Key: "vip", StringValue: strPtr("false"), DataType: store.DataTypeBoolean},
				{Key: "renew_at", DateValue: &date2, DataType: store.DataTypeDate},
				{Key: "tags", StringValue: strPtr(`["annual","priority"]`), DataType: store.DataTypeArray},
			},
			CreatedAt: tSun.Add(1*time.Minute + 20*time.Second),
		},
		// Performance event (event_type = 5) — must be excluded from ListWebsiteEvents, GetSessionActivity, sessions stats, weekly traffic
		{
			EventID: evPerfID, WebsiteID: site.ID, SessionID: sess1, VisitID: visit1b, EventType: 5,
			URLPath: "/upgrade", Hostname: "www.evsess.example", LCP: numPtr(900),
			CreatedAt: tSun.Add(1*time.Minute + 25*time.Second),
		},
		// sess2: stitched to same distinct_id as sess1; has empty array string_value edge case for data_type=5
		{
			EventID: ev5ID, WebsiteID: site.ID, SessionID: sess2, VisitID: visit2, EventType: 2, EventName: "purchase",
			URLPath: "/mobile-buy", Hostname: "www.evsess.example",
			Browser: "safari", OS: "ios", Device: "mobile", Screen: "390x844", Language: "en-GB", Country: "GB", Region: "ENG", City: "London",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("pro"), DataType: store.DataTypeString},
				{Key: "amount", NumberValue: numPtr(300), DataType: store.DataTypeNumber},
				{Key: "tags", StringValue: strPtr(""), DataType: store.DataTypeArray},
			},
			CreatedAt: tMonUTC,
		},
		// sess3: blank country, single pageview (for countries count & deletion test)
		{
			EventID: evSess3ID, WebsiteID: site.ID, SessionID: sess3, VisitID: visit3, EventType: 1,
			URLPath: "/pricing", Hostname: "www.evsess.example",
			Browser: "chrome", OS: "windows", Device: "desktop", Language: "fr-FR", Country: "", City: "Paris",
			CreatedAt: tMonUTC.Add(5 * time.Minute),
		},
	})
	if err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	// Identify sess1 and sess2 with same distinct_id ("alice"), and sess3 with "bob"
	if err := st.IngestIdentify(ctx, []store.IdentifyEnvelope{
		{
			WebsiteID: site.ID, SessionID: sess1, DistinctID: "alice",
			Browser: "firefox", Country: "US",
			Properties: []store.DataProperty{
				{Key: "tier", StringValue: strPtr("gold"), DataType: store.DataTypeString},
				{Key: "seats", NumberValue: numPtr(10), DataType: store.DataTypeNumber},
				{Key: "flag", StringValue: strPtr("true"), DataType: store.DataTypeBoolean},
				{Key: "joined_at", DateValue: &date1, DataType: store.DataTypeDate},
				{Key: "roles", StringValue: strPtr(`["admin","billing"]`), DataType: store.DataTypeArray},
			},
			CreatedAt: tSun.Add(2 * time.Minute),
		},
		{
			WebsiteID: site.ID, SessionID: sess2, DistinctID: "alice",
			Browser: "safari", Country: "GB",
			Properties: []store.DataProperty{
				{Key: "tier", StringValue: strPtr("gold"), DataType: store.DataTypeString},
				{Key: "seats", NumberValue: numPtr(30), DataType: store.DataTypeNumber},
				{Key: "flag", StringValue: strPtr("false"), DataType: store.DataTypeBoolean},
				{Key: "joined_at", DateValue: &date2, DataType: store.DataTypeDate},
				{Key: "roles", StringValue: strPtr(`["billing","viewer"]`), DataType: store.DataTypeArray},
			},
			CreatedAt: tMonUTC.Add(time.Minute),
		},
		{
			WebsiteID: site.ID, SessionID: sess3, DistinctID: "bob",
			Properties: []store.DataProperty{
				{Key: "tier", StringValue: strPtr("free"), DataType: store.DataTypeString},
				{Key: "seats", NumberValue: numPtr(20), DataType: store.DataTypeNumber},
				{Key: "roles", StringValue: strPtr(""), DataType: store.DataTypeArray},
			},
			CreatedAt: tMonUTC.Add(6 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestIdentify failed: %v", err)
	}

	baseFilter := store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   tSun.Add(-time.Hour),
		EndAt:     tMonUTC.Add(time.Hour),
		Timezone:  "UTC",
		Unit:      "day",
	}

	// 1. ListWebsiteEvents: total 6 non-perf events, page=1 pageSize=2, maxResults=4 -> isCapped=true
	evRows, evTotal, evCapped, err := st.ListWebsiteEvents(ctx, baseFilter, 1, 2, 4)
	if err != nil {
		t.Fatalf("ListWebsiteEvents failed: %v", err)
	}
	if len(evRows) != 2 || evTotal != 4 || !evCapped {
		t.Fatalf("unexpected ListWebsiteEvents capped result: len=%d total=%d capped=%v", len(evRows), evTotal, evCapped)
	}
	allEvRows, allTotal, allCapped, err := st.ListWebsiteEvents(ctx, baseFilter, 1, 20, 0)
	if err != nil {
		t.Fatalf("ListWebsiteEvents uncapped failed: %v", err)
	}
	if allTotal != 6 || len(allEvRows) != 6 || allCapped {
		t.Fatalf("unexpected ListWebsiteEvents uncapped result: len=%d total=%d capped=%v", len(allEvRows), allTotal, allCapped)
	}
	for _, r := range allEvRows {
		if r.ID == evPerfID || r.EventType == 5 {
			t.Fatalf("performance event leaked into ListWebsiteEvents: %+v", r)
		}
		if r.ID == ev2ID && !r.HasData {
			t.Fatalf("expected ev2ID to have HasData=true")
		}
		if r.ID == ev1ID && r.HasData {
			t.Fatalf("expected ev1ID to have HasData=false")
		}
	}

	searchFilter := baseFilter
	searchFilter.Search = "purchase"
	searchedEvents, searchTotal, _, err := st.ListWebsiteEvents(ctx, searchFilter, 1, 20, 0)
	if err != nil || searchTotal != 3 || len(searchedEvents) != 3 {
		t.Fatalf("ListWebsiteEvents search='purchase' got len=%d total=%d err=%v", len(searchedEvents), searchTotal, err)
	}

	// 2. GetEventsSeries & GetWebsiteEventStats
	evSeries, err := st.GetEventsSeries(ctx, baseFilter)
	if err != nil || len(evSeries) != 2 {
		t.Fatalf("GetEventsSeries failed: len=%d err=%v data=%+v", len(evSeries), err, evSeries)
	}
	evStats, err := st.GetWebsiteEventStats(ctx, baseFilter)
	if err != nil {
		t.Fatalf("GetWebsiteEventStats failed: %v", err)
	}
	if evStats.Events != 3 || evStats.Visitors != 2 || evStats.Visits != 3 || evStats.UniqueEvents != 1 {
		t.Fatalf("unexpected GetWebsiteEventStats: %+v", evStats)
	}

	// 3. ListEventData, GetEventDataEvents, Fields, Properties, Stats, Values, ByID
	edGroups, edTotal, err := st.ListEventData(ctx, baseFilter, 1, 2)
	if err != nil || edTotal != 3 || len(edGroups) != 2 {
		t.Fatalf("ListEventData failed: len=%d total=%d err=%v", len(edGroups), edTotal, err)
	}

	edEventsSummary, err := st.GetEventDataEvents(ctx, baseFilter, "")
	if err != nil || len(edEventsSummary) != 5 {
		t.Fatalf("GetEventDataEvents('') failed: len=%d err=%v data=%+v", len(edEventsSummary), err, edEventsSummary)
	}
	edEventsDetail, err := st.GetEventDataEvents(ctx, baseFilter, "purchase")
	if err != nil || len(edEventsDetail) == 0 {
		t.Fatalf("GetEventDataEvents('purchase') failed: len=%d err=%v", len(edEventsDetail), err)
	}

	edFields, err := st.GetEventDataFields(ctx, baseFilter, "purchase")
	if err != nil || len(edFields) != 5 {
		t.Fatalf("GetEventDataFields failed: len=%d err=%v", len(edFields), err)
	}

	edProps, err := st.GetEventDataProperties(ctx, baseFilter)
	if err != nil || len(edProps) != 5 {
		t.Fatalf("GetEventDataProperties failed: len=%d err=%v", len(edProps), err)
	}

	edStats, err := st.GetEventDataStats(ctx, baseFilter)
	if err != nil {
		t.Fatalf("GetEventDataStats failed: %v", err)
	}
	if edStats.Events != 3 || edStats.Properties != 5 || edStats.Records != 13 {
		t.Fatalf("unexpected GetEventDataStats: %+v", edStats)
	}

	edStrVals, err := st.GetEventDataValues(ctx, baseFilter, "purchase", "plan", store.DataTypeString)
	if err != nil || len(edStrVals) != 2 || edStrVals[0].Value != "pro" || edStrVals[0].Total != 2 || edStrVals[0].GrandTotal != 3 {
		t.Fatalf("unexpected GetEventDataValues(string): %+v err=%v", edStrVals, err)
	}

	edNumVals, err := st.GetEventDataValues(ctx, baseFilter, "purchase", "amount", store.DataTypeNumber)
	if err != nil || len(edNumVals) != 3 || edNumVals[0].GrandTotal != 3 {
		t.Fatalf("unexpected GetEventDataValues(number): %+v err=%v", edNumVals, err)
	}

	edArrVals, err := st.GetEventDataValues(ctx, baseFilter, "purchase", "tags", store.DataTypeArray)
	if err != nil || len(edArrVals) != 3 || edArrVals[0].Value != "annual" || edArrVals[0].Total != 2 || edArrVals[0].GrandTotal != 4 {
		t.Fatalf("unexpected GetEventDataValues(array): %+v err=%v", edArrVals, err)
	}

	byID, err := st.GetEventDataByID(ctx, site.ID, ev2ID)
	if err != nil || len(byID) != 5 {
		t.Fatalf("GetEventDataByID failed: len=%d err=%v", len(byID), err)
	}
	isoByID, err := st.GetEventDataByID(ctx, otherSite.ID, ev2ID)
	if err != nil || len(isoByID) != 0 {
		t.Fatalf("expected tenant isolation on GetEventDataByID, got len=%d err=%v", len(isoByID), err)
	}

	// 4. EventData Pivot, ArraySeries, DateSeries, NumericSeries, NumericStats, PropertySeries
	edPivot, edPivotTotal, err := st.GetEventDataPivot(ctx, baseFilter, store.PivotQuery{
		EventName: "purchase",
		PropertyFilters: []store.PropertyFilterPredicate{
			{Key: "plan", DataType: store.DataTypeString, Operator: store.OpEq, Value: "pro"},
		},
	}, 1, 10)
	if err != nil || edPivotTotal != 2 || len(edPivot) != 2 {
		t.Fatalf("GetEventDataPivot failed: len=%d total=%d err=%v", len(edPivot), edPivotTotal, err)
	}
	if len(edPivot[0].PropertyKeys) == 0 || len(edPivot[0].PropertyKeys) != len(edPivot[0].PropertyValues) {
		t.Fatalf("mismatched pivot keys/values: %+v", edPivot[0])
	}

	edArrPivot, edArrTotal, err := st.GetEventDataPivot(ctx, baseFilter, store.PivotQuery{
		EventName: "purchase",
		PropertyFilters: []store.PropertyFilterPredicate{
			{Key: "tags", DataType: store.DataTypeArray, Operator: store.OpContains, Value: "annual"},
		},
	}, 1, 10)
	if err != nil || edArrTotal != 2 || len(edArrPivot) != 2 {
		t.Fatalf("GetEventDataPivot(array contains) failed: len=%d total=%d err=%v", len(edArrPivot), edArrTotal, err)
	}
	edNotArrPivot, edNotArrTotal, err := st.GetEventDataPivot(ctx, baseFilter, store.PivotQuery{
		EventName: "purchase",
		PropertyFilters: []store.PropertyFilterPredicate{
			{Key: "tags", DataType: store.DataTypeArray, Operator: store.OpNotContains, Value: "saas"},
		},
	}, 1, 10)
	if err != nil || edNotArrTotal != 2 || len(edNotArrPivot) != 2 {
		t.Fatalf("GetEventDataPivot(array not_contains) failed: len=%d total=%d err=%v", len(edNotArrPivot), edNotArrTotal, err)
	}
	edDatePivot, edDateTotal, err := st.GetEventDataPivot(ctx, baseFilter, store.PivotQuery{
		EventName: "purchase",
		PropertyFilters: []store.PropertyFilterPredicate{
			{Key: "renew_at", DataType: store.DataTypeDate, Operator: store.OpEq, Value: "2026-06-01"},
		},
	}, 1, 10)
	if err != nil || edDateTotal != 1 || len(edDatePivot) != 1 {
		t.Fatalf("GetEventDataPivot(date) failed: len=%d total=%d err=%v", len(edDatePivot), edDateTotal, err)
	}

	edArrSeries, err := st.GetEventDataArraySeries(ctx, baseFilter, store.PivotQuery{
		EventName: "purchase", PropertyName: "tags",
	})
	if err != nil || len(edArrSeries) == 0 {
		t.Fatalf("GetEventDataArraySeries failed: %+v err=%v", edArrSeries, err)
	}

	edDateSeries, err := st.GetEventDataDateSeries(ctx, baseFilter, store.PivotQuery{
		EventName: "purchase", PropertyName: "renew_at",
	})
	if err != nil || len(edDateSeries) != 2 {
		t.Fatalf("GetEventDataDateSeries failed: %+v err=%v", edDateSeries, err)
	}

	edNumAvg, err := st.GetEventDataNumericSeries(ctx, baseFilter, store.PivotQuery{
		EventName: "purchase", PropertyName: "amount", Metric: "avg",
	})
	if err != nil || len(edNumAvg) != 2 || math.Abs(edNumAvg[0].Y-150) > 0.001 || math.Abs(edNumAvg[1].Y-300) > 0.001 {
		t.Fatalf("GetEventDataNumericSeries(avg) unexpected: %+v err=%v", edNumAvg, err)
	}

	edNumStats, err := st.GetEventDataNumericStats(ctx, baseFilter, store.PivotQuery{
		EventName: "purchase", PropertyName: "amount",
	})
	if err != nil {
		t.Fatalf("GetEventDataNumericStats failed: %v", err)
	}
	if edNumStats.Total != 600 || edNumStats.Average != 200 || edNumStats.Median != 200 || edNumStats.Min != 100 || edNumStats.Max != 300 {
		t.Fatalf("unexpected GetEventDataNumericStats: %+v", edNumStats)
	}

	edPropSeries, err := st.GetEventDataPropertySeries(ctx, baseFilter, store.PivotQuery{
		EventName: "purchase", PropertyName: "vip",
	})
	if err != nil || len(edPropSeries) != 2 {
		t.Fatalf("GetEventDataPropertySeries failed: %+v err=%v", edPropSeries, err)
	}

	// 5. Sessions: ListWebsiteSessions, GetWebsiteSessionStats, GetWeeklyTraffic
	sessRows, sessTotal, sessCapped, err := st.ListWebsiteSessions(ctx, baseFilter, 1, 2, 2)
	if err != nil || sessTotal != 2 || len(sessRows) != 2 || !sessCapped {
		t.Fatalf("ListWebsiteSessions capped failed: len=%d total=%d capped=%v err=%v", len(sessRows), sessTotal, sessCapped, err)
	}
	sessSearch := baseFilter
	sessSearch.Search = "alice"
	aliceRows, aliceTotal, _, err := st.ListWebsiteSessions(ctx, sessSearch, 1, 10, 0)
	if err != nil || aliceTotal != 2 || len(aliceRows) != 2 {
		t.Fatalf("ListWebsiteSessions search='alice' failed: len=%d total=%d err=%v", len(aliceRows), aliceTotal, err)
	}

	sessStats, err := st.GetWebsiteSessionStats(ctx, baseFilter)
	if err != nil {
		t.Fatalf("GetWebsiteSessionStats failed: %v", err)
	}
	if sessStats.Pageviews != 3 || sessStats.Visitors != 3 || sessStats.Visits != 4 || sessStats.Countries != 2 || sessStats.Events != 3 {
		t.Fatalf("unexpected GetWebsiteSessionStats: %+v", sessStats)
	}

	// Weekly traffic in America/New_York:
	// - tSun (2026-06-07 14:15 UTC) = Sun 10:15 EDT -> dow=0, hr=10 (sess1)
	// - tMonUTC+5m (2026-06-08 02:35 UTC) = Sun 22:35 EDT -> dow=0, hr=22 (sess3; sess2 was customEvent only so excluded from NOT IN (2,5))
	nyFilter := baseFilter
	nyFilter.Timezone = "America/New_York"
	weekly, err := st.GetWeeklyTraffic(ctx, nyFilter)
	if err != nil {
		t.Fatalf("GetWeeklyTraffic failed: %v", err)
	}
	if weekly[0][10] != 1 || weekly[0][22] != 1 {
		t.Fatalf("unexpected weekly matrix for NY: sun10=%d sun22=%d", weekly[0][10], weekly[0][22])
	}

	// 6. GetWebsiteSession, session_links stitching, GetSessionActivity, GetSessionProperties
	detail, err := st.GetWebsiteSession(ctx, site.ID, sess1)
	if err != nil {
		t.Fatalf("GetWebsiteSession failed: %v", err)
	}
	if detail.DistinctID != "alice" || detail.StitchedSessionCount != 2 || detail.ReferrerDomain != "google.com" ||
		detail.Visits != 2 || detail.Views != 2 || detail.Events != 2 || detail.TotalTime != 30 || detail.Country != "US" {
		t.Fatalf("unexpected GetWebsiteSession detail: %+v", detail)
	}

	linkedDIDs, err := st.GetLinkedDistinctIDs(ctx, site.ID, sess1)
	if err != nil || !slices.Equal(linkedDIDs, []string{"alice"}) {
		t.Fatalf("GetLinkedDistinctIDs unexpected: %+v err=%v", linkedDIDs, err)
	}
	linkedSess, err := st.GetLinkedSessionIDs(ctx, site.ID, "alice")
	if err != nil || len(linkedSess) != 2 {
		t.Fatalf("GetLinkedSessionIDs unexpected: %+v err=%v", linkedSess, err)
	}

	activity, err := st.GetSessionActivity(ctx, site.ID, []uuid.UUID{sess1, sess2}, baseFilter.StartAt, baseFilter.EndAt)
	if err != nil || len(activity) != 5 {
		t.Fatalf("GetSessionActivity expected 5 non-perf stitched events, got len=%d err=%v", len(activity), err)
	}

	sessProps, err := st.GetSessionProperties(ctx, site.ID, sess1)
	if err != nil || len(sessProps) != 5 {
		t.Fatalf("GetSessionProperties expected 5 rows, got len=%d err=%v", len(sessProps), err)
	}

	// 7. SessionData Properties, Values, Pivot, ActivityStats, Series, NumericStats
	sdProps, err := st.GetSessionDataProperties(ctx, baseFilter, "tier")
	if err != nil || len(sdProps) != 5 {
		t.Fatalf("GetSessionDataProperties failed: len=%d err=%v data=%+v", len(sdProps), err, sdProps)
	}

	sdStrVals, err := st.GetSessionDataValues(ctx, baseFilter, "tier", store.DataTypeString)
	if err != nil || len(sdStrVals) != 2 || sdStrVals[0].Value != "gold" {
		t.Fatalf("GetSessionDataValues(string) failed: %+v err=%v", sdStrVals, err)
	}
	sdArrVals, err := st.GetSessionDataValues(ctx, baseFilter, "roles", store.DataTypeArray)
	if err != nil || len(sdArrVals) != 3 {
		t.Fatalf("GetSessionDataValues(array) failed: %+v err=%v", sdArrVals, err)
	}

	sdPivot, sdPivotTotal, err := st.GetSessionDataPivot(ctx, baseFilter, store.PivotQuery{
		PropertyName: "tier",
		PropertyFilters: []store.PropertyFilterPredicate{
			{Key: "tier", DataType: store.DataTypeString, Operator: store.OpEq, Value: "gold"},
		},
	}, 1, 10)
	if err != nil || sdPivotTotal != 2 || len(sdPivot) != 2 {
		t.Fatalf("GetSessionDataPivot failed: len=%d total=%d err=%v", len(sdPivot), sdPivotTotal, err)
	}
	if sdPivot[0].DistinctID != "alice" || len(sdPivot[0].PropertyKeys) != 5 || len(sdPivot[0].PropertyValues) != 5 {
		t.Fatalf("unexpected GetSessionDataPivot row: %+v", sdPivot[0])
	}

	sdArrPivot, sdArrTotal, err := st.GetSessionDataPivot(ctx, baseFilter, store.PivotQuery{
		PropertyName: "roles",
		PropertyFilters: []store.PropertyFilterPredicate{
			{Key: "roles", DataType: store.DataTypeArray, Operator: store.OpContains, Value: "billing"},
		},
	}, 1, 10)
	if err != nil || sdArrTotal != 2 || len(sdArrPivot) != 2 {
		t.Fatalf("GetSessionDataPivot(array contains) failed: len=%d total=%d err=%v", len(sdArrPivot), sdArrTotal, err)
	}
	sdNotArrPivot, sdNotArrTotal, err := st.GetSessionDataPivot(ctx, baseFilter, store.PivotQuery{
		PropertyName: "roles",
		PropertyFilters: []store.PropertyFilterPredicate{
			{Key: "roles", DataType: store.DataTypeArray, Operator: store.OpNotContains, Value: "admin"},
		},
	}, 1, 10)
	if err != nil || sdNotArrTotal != 2 || len(sdNotArrPivot) != 2 {
		t.Fatalf("GetSessionDataPivot(array not_contains) failed: len=%d total=%d err=%v", len(sdNotArrPivot), sdNotArrTotal, err)
	}
	sdDatePivot, sdDateTotal, err := st.GetSessionDataPivot(ctx, baseFilter, store.PivotQuery{
		PropertyFilters: []store.PropertyFilterPredicate{
			{Key: "joined_at", DataType: store.DataTypeDate, Operator: store.OpEq, Value: "2026-06-02"},
		},
	}, 1, 10)
	if err != nil || sdDateTotal != 1 || len(sdDatePivot) != 1 {
		t.Fatalf("GetSessionDataPivot(date) failed: len=%d total=%d err=%v", len(sdDatePivot), sdDateTotal, err)
	}

	actStats, err := st.GetSessionDataActivityStats(ctx, baseFilter, store.PivotQuery{PropertyName: "tier"})
	if err != nil || len(actStats) != 2 || actStats[0].Label != "gold" || actStats[0].Sessions != 2 || actStats[0].Activity != 5 {
		t.Fatalf("unexpected GetSessionDataActivityStats: %+v err=%v", actStats, err)
	}

	sdArrSeries, err := st.GetSessionDataArraySeries(ctx, baseFilter, store.PivotQuery{PropertyName: "roles"})
	if err != nil || len(sdArrSeries) == 0 {
		t.Fatalf("GetSessionDataArraySeries failed: %+v err=%v", sdArrSeries, err)
	}
	sdDateSeries, err := st.GetSessionDataDateSeries(ctx, baseFilter, store.PivotQuery{PropertyName: "joined_at"})
	if err != nil || len(sdDateSeries) != 2 {
		t.Fatalf("GetSessionDataDateSeries failed: %+v err=%v", sdDateSeries, err)
	}
	sdNumSeries, err := st.GetSessionDataNumericSeries(ctx, baseFilter, store.PivotQuery{PropertyName: "seats", Metric: "avg"})
	if err != nil || len(sdNumSeries) != 2 {
		t.Fatalf("GetSessionDataNumericSeries(avg) failed: %+v err=%v", sdNumSeries, err)
	}
	sdNumStats, err := st.GetSessionDataNumericStats(ctx, baseFilter, store.PivotQuery{PropertyName: "seats"})
	if err != nil {
		t.Fatalf("GetSessionDataNumericStats failed: %v", err)
	}
	if sdNumStats.Total != 60 || sdNumStats.Average != 20 || sdNumStats.Median != 20 || sdNumStats.Min != 10 || sdNumStats.Max != 30 {
		t.Fatalf("unexpected GetSessionDataNumericStats: %+v", sdNumStats)
	}
	sdPropSeries, err := st.GetSessionDataPropertySeries(ctx, baseFilter, store.PivotQuery{PropertyName: "flag"})
	if err != nil || len(sdPropSeries) != 2 {
		t.Fatalf("GetSessionDataPropertySeries failed: %+v err=%v", sdPropSeries, err)
	}

	// 8. DeleteWebsiteSession: deletes sess3 and its session_links, leaves sess1/sess2 intact, 2nd delete -> ErrNotFound
	if err := st.DeleteWebsiteSession(ctx, site.ID, sess3); err != nil {
		t.Fatalf("DeleteWebsiteSession(sess3) failed: %v", err)
	}
	if err := st.DeleteWebsiteSession(ctx, site.ID, sess3); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on second DeleteWebsiteSession, got %v", err)
	}
	if _, err := st.GetWebsiteSession(ctx, site.ID, sess3); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after session delete, got %v", err)
	}
	if d1, err := st.GetWebsiteSession(ctx, site.ID, sess1); err != nil || d1.ID != sess1 {
		t.Fatalf("expected sibling session sess1 intact after deleting sess3, got %+v err=%v", d1, err)
	}

	// Verify 0002 FK cascades + session_links delete removed all rows for sess3 and its event.
	for _, tc := range []struct {
		name  string
		query string
		arg   uuid.UUID
	}{
		{"website_events", `SELECT COUNT(*) FROM website_events WHERE website_id = $1 AND session_id = $2`, sess3},
		{"event_data", `SELECT COUNT(*) FROM event_data WHERE website_id = $1 AND website_event_id = $2`, evSess3ID},
		{"session_data", `SELECT COUNT(*) FROM session_data WHERE website_id = $1 AND session_id = $2`, sess3},
		{"session_links", `SELECT COUNT(*) FROM session_links WHERE website_id = $1 AND session_id = $2`, sess3},
	} {
		var cnt int
		if err := st.pool.QueryRow(ctx, tc.query, site.ID, tc.arg).Scan(&cnt); err != nil {
			t.Fatalf("count %s for deleted sess3 failed: %v", tc.name, err)
		}
		if cnt != 0 {
			t.Fatalf("expected 0 %s rows after deleting sess3, got %d", tc.name, cnt)
		}
	}

	// 9. Exact cap boundary: total == maxResults -> isCapped=false; total > maxResults -> isCapped=true.
	_, exactEvTot, exactEvCapped, err := st.ListWebsiteEvents(ctx, baseFilter, 1, 10, 5)
	if err != nil || exactEvTot != 5 || exactEvCapped {
		t.Fatalf("ListWebsiteEvents exact boundary: total=%d capped=%v err=%v", exactEvTot, exactEvCapped, err)
	}
	_, exactSessTot, exactSessCapped, err := st.ListWebsiteSessions(ctx, baseFilter, 1, 10, 2)
	if err != nil || exactSessTot != 2 || exactSessCapped {
		t.Fatalf("ListWebsiteSessions exact boundary: total=%d capped=%v err=%v", exactSessTot, exactSessCapped, err)
	}
}
