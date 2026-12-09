package service

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type seededEventsSessions struct {
	site       domain.Website
	otherSite  domain.Website
	tSun       time.Time
	tMonUTC    time.Time
	tPrevMonth time.Time
	sess1      uuid.UUID
	sess2      uuid.UUID
	sess3      uuid.UUID
	sessColl   uuid.UUID
	ev1ID      uuid.UUID
	ev2ID      uuid.UUID
	ev5ID      uuid.UUID
	evPrevID   uuid.UUID
	evPerfID   uuid.UUID
}

func seedEventsSessionsData(t *testing.T, ctx context.Context, st *MemStore, ownerP domain.Principal, site domain.Website) seededEventsSessions {
	t.Helper()

	otherSite, err := st.GetWebsiteByID(ctx, site.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = otherSite

	// Sunday 2026-06-07 14:15:00 UTC -> Sun 10:15 EDT (dow=0, hr=10)
	// Monday 2026-06-08 02:30:00 UTC -> Sun 22:30 EDT (dow=0, hr=22)
	// Previous month 2026-05-15 12:00:00 UTC (for month-boundary widening in GetSessionActivity)
	tSun := time.Date(2026, 6, 7, 14, 15, 0, 0, time.UTC)
	tMonUTC := time.Date(2026, 6, 8, 2, 30, 0, 0, time.UTC)
	tPrevMonth := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)

	sess1, visit1, visit1b := uuid.New(), uuid.New(), uuid.New()
	sess2, visit2 := uuid.New(), uuid.New()
	sess3, visit3 := uuid.New(), uuid.New()
	sessColl, visitColl := uuid.New(), uuid.New()

	ev1ID := uuid.New()
	ev2ID := uuid.New()
	ev3ID := uuid.New()
	ev4ID := uuid.New()
	ev5ID := uuid.New()
	evPrevID := uuid.New()
	evPerfID := uuid.New()

	date1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	date2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)

	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		// sess1: self-referral first, then external referrer, 2 visits (10s + 20s = 30s totaltime), custom event purchase
		{
			EventID: ev1ID, WebsiteID: site.ID, SessionID: sess1, VisitID: visit1, EventType: 1,
			URLPath: "/home", URLQuery: "src=nav", ReferrerDomain: "example.com", Hostname: "www.example.com",
			Browser: "firefox", OS: "linux", Device: "desktop", Screen: "1920x1080", Language: "en-US", Country: "US ", Region: "CA", City: "San Francisco",
			CreatedAt: tSun,
		},
		{
			EventID: ev2ID, WebsiteID: site.ID, SessionID: sess1, VisitID: visit1, EventType: 2, EventName: "purchase",
			URLPath: "/checkout", ReferrerDomain: "google.com", Hostname: "www.example.com",
			Browser: "firefox", OS: "linux", Device: "desktop", Screen: "1920x1080", Language: "en-US", Country: "US ", Region: "CA", City: "San Francisco",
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
			URLPath: "/account", Hostname: "www.example.com",
			Browser: "firefox", OS: "linux", Device: "desktop", Screen: "1920x1080", Language: "en-US", Country: "US ", Region: "CA", City: "San Francisco",
			CreatedAt: tSun.Add(1 * time.Minute),
		},
		{
			EventID: ev4ID, WebsiteID: site.ID, SessionID: sess1, VisitID: visit1b, EventType: 2, EventName: "purchase",
			URLPath: "/upgrade", Hostname: "www.example.com",
			Browser: "firefox", OS: "linux", Device: "desktop", Screen: "1920x1080", Language: "en-US", Country: "US ", Region: "CA", City: "San Francisco",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("enterprise"), DataType: store.DataTypeString},
				{Key: "amount", NumberValue: numPtr(200), DataType: store.DataTypeNumber},
				{Key: "vip", StringValue: strPtr("false"), DataType: store.DataTypeBoolean},
				{Key: "renew_at", DateValue: &date2, DataType: store.DataTypeDate},
				{Key: "tags", StringValue: strPtr(`["annual","priority"]`), DataType: store.DataTypeArray},
			},
			CreatedAt: tSun.Add(1*time.Minute + 20*time.Second),
		},
		// Performance event (event_type = 5) — excluded from ListWebsiteEvents, GetSessionActivity, sessions stats, weekly traffic
		{
			EventID: evPerfID, WebsiteID: site.ID, SessionID: sess1, VisitID: visit1b, EventType: 5,
			URLPath: "/upgrade", Hostname: "www.example.com", LCP: numPtr(900),
			CreatedAt: tSun.Add(1*time.Minute + 25*time.Second),
		},
		// Previous month event on sess2 (linked to "alice" for month-boundary widening test)
		{
			EventID: evPrevID, WebsiteID: site.ID, SessionID: sess2, VisitID: uuid.New(), EventType: 1,
			URLPath: "/may-landing", Hostname: "www.example.com",
			Browser: "safari", OS: "ios", Device: "mobile", Screen: "390x844", Language: "en-GB", Country: "GB", Region: "ENG", City: "London",
			CreatedAt: tPrevMonth,
		},
		// sess2: stitched to same distinct_id ("alice"), empty array string_value edge case
		{
			EventID: ev5ID, WebsiteID: site.ID, SessionID: sess2, VisitID: visit2, EventType: 2, EventName: "purchase",
			URLPath: "/mobile-buy", Hostname: "www.example.com",
			Browser: "safari", OS: "ios", Device: "mobile", Screen: "390x844", Language: "en-GB", Country: "GB", Region: "ENG", City: "London",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: strPtr("pro"), DataType: store.DataTypeString},
				{Key: "amount", NumberValue: numPtr(300), DataType: store.DataTypeNumber},
				{Key: "tags", StringValue: strPtr(""), DataType: store.DataTypeArray},
			},
			CreatedAt: tMonUTC,
		},
		// sess3: blank country, single pageview
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sess3, VisitID: visit3, EventType: 1,
			URLPath: "/pricing", Hostname: "www.example.com",
			Browser: "chrome", OS: "windows", Device: "desktop", Language: "fr-FR", Country: "", City: "Paris",
			CreatedAt: tMonUTC.Add(5 * time.Minute),
		},
		// sessColl: session with colliding distinct_ids
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessColl, VisitID: visitColl, EventType: 1,
			URLPath: "/shared-kiosk", Hostname: "www.example.com",
			Browser: "chrome", OS: "linux", Device: "desktop", Country: "CA", City: "Toronto",
			CreatedAt: tMonUTC.Add(10 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	if err := st.IngestIdentify(ctx, []store.IdentifyEnvelope{
		{
			WebsiteID: site.ID, SessionID: sess1, DistinctID: "alice",
			Browser: "firefox", Country: "US ",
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
		// Collision on sessColl: linked to both "kiosk-user-1" and "kiosk-user-2"
		{
			WebsiteID: site.ID, SessionID: sessColl, DistinctID: "kiosk-user-1",
			CreatedAt: tMonUTC.Add(11 * time.Minute),
		},
		{
			WebsiteID: site.ID, SessionID: sessColl, DistinctID: "kiosk-user-2",
			CreatedAt: tMonUTC.Add(12 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestIdentify failed: %v", err)
	}

	return seededEventsSessions{
		site:       site,
		tSun:       tSun,
		tMonUTC:    tMonUTC,
		tPrevMonth: tPrevMonth,
		sess1:      sess1,
		sess2:      sess2,
		sess3:      sess3,
		sessColl:   sessColl,
		ev1ID:      ev1ID,
		ev2ID:      ev2ID,
		ev5ID:      ev5ID,
		evPrevID:   evPrevID,
		evPerfID:   evPerfID,
	}
}

func TestEventsSessionsRBACAndValidation(t *testing.T) {
	ctx, svc, st, now, ownerP, memberP, viewerP, outsiderP, site := setupAnalyticsTestPrincipals(t)
	seed := seedEventsSessionsData(t, ctx, st, ownerP, site)
	*now = seed.tMonUTC.Add(time.Hour)

	f := store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   seed.tSun.Add(-time.Hour),
		EndAt:     seed.tMonUTC.Add(time.Hour),
		Timezone:  "UTC",
		Unit:      "day",
	}
	pq := store.PivotQuery{EventName: "purchase", PropertyName: "amount"}

	// Outsider receives ErrNotFound across all read & delete endpoints.
	if _, _, _, err := svc.ListWebsiteEvents(ctx, outsiderP, f, 1, 20, 0); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("ListWebsiteEvents outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetEventsSeries(ctx, outsiderP, f); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetEventsSeries outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetWebsiteEventStats(ctx, outsiderP, f); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetWebsiteEventStats outsider: got %v, want ErrNotFound", err)
	}
	if _, _, err := svc.ListEventData(ctx, outsiderP, f, 1, 20); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("ListEventData outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetEventDataEvents(ctx, outsiderP, f, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetEventDataEvents outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetEventDataFields(ctx, outsiderP, f, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetEventDataFields outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetEventDataProperties(ctx, outsiderP, f); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetEventDataProperties outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetEventDataStats(ctx, outsiderP, f); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetEventDataStats outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetEventDataValues(ctx, outsiderP, f, "purchase", "plan", store.DataTypeString); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetEventDataValues outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetEventDataByID(ctx, outsiderP, site.ID, seed.ev2ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetEventDataByID outsider: got %v, want ErrNotFound", err)
	}
	if _, _, err := svc.GetEventDataPivot(ctx, outsiderP, f, pq, 1, 20); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetEventDataPivot outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetEventDataNumericSeries(ctx, outsiderP, f, pq); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetEventDataNumericSeries outsider: got %v, want ErrNotFound", err)
	}
	if _, _, _, err := svc.ListWebsiteSessions(ctx, outsiderP, f, 1, 20, 0); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("ListWebsiteSessions outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetWebsiteSessionStats(ctx, outsiderP, f); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetWebsiteSessionStats outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetWebsiteWeeklyTraffic(ctx, outsiderP, f); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetWebsiteWeeklyTraffic outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetWebsiteSession(ctx, outsiderP, site.ID, seed.sess1); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetWebsiteSession outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetSessionActivity(ctx, outsiderP, site.ID, seed.sess1, f.StartAt, f.EndAt, "UTC", ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetSessionActivity outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetSessionProperties(ctx, outsiderP, site.ID, seed.sess1); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetSessionProperties outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetSessionDataProperties(ctx, outsiderP, f, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetSessionDataProperties outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetSessionDataValues(ctx, outsiderP, f, "tier", store.DataTypeString); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetSessionDataValues outsider: got %v, want ErrNotFound", err)
	}
	if _, _, err := svc.GetSessionDataPivot(ctx, outsiderP, f, store.PivotQuery{PropertyName: "tier"}, 1, 20); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetSessionDataPivot outsider: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetSessionDataActivityStats(ctx, outsiderP, f, store.PivotQuery{PropertyName: "tier"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetSessionDataActivityStats outsider: got %v, want ErrNotFound", err)
	}
	if err := svc.DeleteWebsiteSession(ctx, outsiderP, site.ID, seed.sess3); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("DeleteWebsiteSession outsider: got %v, want ErrNotFound", err)
	}

	// Viewer CAN read, but non-managers (member/viewer) receive ErrForbidden on DeleteWebsiteSession.
	if _, total, _, err := svc.ListWebsiteEvents(ctx, viewerP, f, 1, 20, 0); err != nil || total != 7 {
		t.Fatalf("viewer ListWebsiteEvents: total=%d err=%v", total, err)
	}
	if err := svc.DeleteWebsiteSession(ctx, memberP, site.ID, seed.sess3); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("member DeleteWebsiteSession: got %v, want ErrForbidden", err)
	}
	if err := svc.DeleteWebsiteSession(ctx, viewerP, site.ID, seed.sess3); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer DeleteWebsiteSession: got %v, want ErrForbidden", err)
	}

	// Validation checks: invalid timezone, invalid unit, invalid PivotQuery.Metric, endAt < startAt.
	badTZ := f
	badTZ.Timezone = "Mars/Olympus"
	if _, _, _, err := svc.ListWebsiteEvents(ctx, ownerP, badTZ, 1, 20, 0); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("invalid timezone: got %v, want ErrValidation", err)
	}
	badUnit := f
	badUnit.Unit = "week"
	if _, err := svc.GetEventsSeries(ctx, ownerP, badUnit); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("invalid unit: got %v, want ErrValidation", err)
	}
	badMetric := pq
	badMetric.Metric = "median"
	if _, err := svc.GetEventDataNumericSeries(ctx, ownerP, f, badMetric); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("invalid metric: got %v, want ErrValidation", err)
	}
	if _, err := svc.GetSessionDataNumericSeries(ctx, ownerP, f, store.PivotQuery{PropertyName: "seats", Metric: "p99"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("invalid session metric: got %v, want ErrValidation", err)
	}
	badRange := f
	badRange.EndAt = badRange.StartAt.Add(-time.Minute)
	if _, _, _, err := svc.ListWebsiteEvents(ctx, ownerP, badRange, 1, 20, 0); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("endAt < startAt: got %v, want ErrValidation", err)
	}

	// ResetAt clamping (set ResetAt between tSun+2m and tMonUTC so sess1 events are clamped out).
	resetAt := seed.tSun.Add(10 * time.Minute)
	if err := st.ResetWebsite(ctx, site.ID, resetAt); err != nil {
		t.Fatalf("ResetWebsite: %v", err)
	}
	clampedEvents, clampedTotal, _, err := svc.ListWebsiteEvents(ctx, ownerP, f, 1, 20, 0)
	if err != nil {
		t.Fatalf("clamped ListWebsiteEvents: %v", err)
	}
	// Only tMonUTC (sess2), tMonUTC+5m (sess3), tMonUTC+10m (sessColl) remain.
	if clampedTotal != 3 || len(clampedEvents) != 3 {
		t.Fatalf("expected 3 clamped events after ResetAt, got total=%d len=%d", clampedTotal, len(clampedEvents))
	}
	// GetWebsiteSession for sess1 (LastAt before ResetAt) -> ErrNotFound.
	if _, err := svc.GetWebsiteSession(ctx, ownerP, site.ID, seed.sess1); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("clamped GetWebsiteSession(sess1): got %v, want ErrNotFound", err)
	}
	// GetEventDataByID for ev2ID (CreatedAt before ResetAt) -> empty.
	if items, err := svc.GetEventDataByID(ctx, ownerP, site.ID, seed.ev2ID); err != nil || len(items) != 0 {
		t.Fatalf("clamped GetEventDataByID: got %+v err=%v", items, err)
	}
	// GetSessionProperties for sess1 (CreatedAt before ResetAt) -> empty.
	if props, err := svc.GetSessionProperties(ctx, ownerP, site.ID, seed.sess1); err != nil || len(props) != 0 {
		t.Fatalf("clamped GetSessionProperties: got %+v err=%v", props, err)
	}
}

func TestEventsAndEventDataPivots(t *testing.T) {
	ctx, svc, st, now, ownerP, _, _, _, site := setupAnalyticsTestPrincipals(t)
	seed := seedEventsSessionsData(t, ctx, st, ownerP, site)
	*now = seed.tMonUTC.Add(time.Hour)

	otherSite, err := svc.CreateWebsite(ctx, ownerP, "Isolated", "isolated.example", nil)
	if err != nil {
		t.Fatalf("CreateWebsite otherSite: %v", err)
	}

	f := store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   seed.tSun.Add(-time.Hour),
		EndAt:     seed.tMonUTC.Add(time.Hour),
		Timezone:  "UTC",
		Unit:      "day",
	}

	// 1. ListWebsiteEvents: pagination, maxResults cap, search, HasData, excludes event_type=5
	rows, total, capped, err := svc.ListWebsiteEvents(ctx, ownerP, f, 1, 2, 4)
	if err != nil {
		t.Fatalf("ListWebsiteEvents capped: %v", err)
	}
	if len(rows) != 2 || total != 4 || !capped {
		t.Fatalf("unexpected capped result: len=%d total=%d capped=%v", len(rows), total, capped)
	}
	allRows, allTotal, allCapped, err := svc.ListWebsiteEvents(ctx, ownerP, f, 1, 20, 0)
	if err != nil {
		t.Fatalf("ListWebsiteEvents uncapped: %v", err)
	}
	if allTotal != 7 || len(allRows) != 7 || allCapped {
		t.Fatalf("unexpected uncapped result: len=%d total=%d capped=%v", len(allRows), allTotal, allCapped)
	}
	for _, r := range allRows {
		if r.ID == seed.evPerfID || r.EventType == 5 {
			t.Fatalf("performance event leaked: %+v", r)
		}
		if r.ID == seed.ev2ID && !r.HasData {
			t.Fatalf("expected ev2ID HasData=true")
		}
		if r.ID == seed.ev1ID && r.HasData {
			t.Fatalf("expected ev1ID HasData=false")
		}
	}

	searchF := f
	searchF.Search = "purchase"
	searched, sTotal, _, err := svc.ListWebsiteEvents(ctx, ownerP, searchF, 1, 20, 0)
	if err != nil || sTotal != 3 || len(searched) != 3 {
		t.Fatalf("ListWebsiteEvents search='purchase': len=%d total=%d err=%v", len(searched), sTotal, err)
	}

	// 2. GetEventsSeries & GetWebsiteEventStats (including comparison period)
	series, err := svc.GetEventsSeries(ctx, ownerP, f)
	if err != nil || len(series) != 2 {
		t.Fatalf("GetEventsSeries: len=%d data=%+v err=%v", len(series), series, err)
	}
	evStats, err := svc.GetWebsiteEventStats(ctx, ownerP, f)
	if err != nil {
		t.Fatalf("GetWebsiteEventStats: %v", err)
	}
	if evStats.Events != 3 || evStats.Visitors != 2 || evStats.Visits != 3 || evStats.UniqueEvents != 1 {
		t.Fatalf("unexpected GetWebsiteEventStats: %+v", evStats.EventStatsSummary)
	}
	if evStats.Comparison.Events != 0 {
		t.Fatalf("expected empty comparison period, got %+v", evStats.Comparison)
	}

	// 3. ListEventData, Events, Fields, Properties, Stats, Values, ByID
	edGroups, edTotal, err := svc.ListEventData(ctx, ownerP, f, 1, 2)
	if err != nil || edTotal != 3 || len(edGroups) != 2 {
		t.Fatalf("ListEventData: len=%d total=%d err=%v", len(edGroups), edTotal, err)
	}
	edSummary, err := svc.GetEventDataEvents(ctx, ownerP, f, "")
	if err != nil || len(edSummary) != 5 {
		t.Fatalf("GetEventDataEvents(''): len=%d err=%v", len(edSummary), err)
	}
	edDetail, err := svc.GetEventDataEvents(ctx, ownerP, f, "purchase")
	if err != nil || len(edDetail) == 0 {
		t.Fatalf("GetEventDataEvents('purchase'): len=%d err=%v", len(edDetail), err)
	}
	edFields, err := svc.GetEventDataFields(ctx, ownerP, f, "purchase")
	if err != nil || len(edFields) != 5 {
		t.Fatalf("GetEventDataFields: len=%d err=%v", len(edFields), err)
	}
	edProps, err := svc.GetEventDataProperties(ctx, ownerP, f)
	if err != nil || len(edProps) != 5 {
		t.Fatalf("GetEventDataProperties: len=%d err=%v", len(edProps), err)
	}
	edStats, err := svc.GetEventDataStats(ctx, ownerP, f)
	if err != nil {
		t.Fatalf("GetEventDataStats: %v", err)
	}
	if edStats.Events != 3 || edStats.Properties != 5 || edStats.Records != 13 {
		t.Fatalf("unexpected GetEventDataStats: %+v", edStats)
	}

	strVals, err := svc.GetEventDataValues(ctx, ownerP, f, "purchase", "plan", store.DataTypeString)
	if err != nil || len(strVals) != 2 || strVals[0].Value != "pro" || strVals[0].Total != 2 || strVals[0].GrandTotal != 3 {
		t.Fatalf("GetEventDataValues(string): %+v err=%v", strVals, err)
	}
	arrVals, err := svc.GetEventDataValues(ctx, ownerP, f, "purchase", "tags", store.DataTypeArray)
	if err != nil || len(arrVals) != 3 || arrVals[0].Value != "annual" || arrVals[0].Total != 2 || arrVals[0].GrandTotal != 4 {
		t.Fatalf("GetEventDataValues(array): %+v err=%v", arrVals, err)
	}

	byID, err := svc.GetEventDataByID(ctx, ownerP, site.ID, seed.ev2ID)
	if err != nil || len(byID) != 5 {
		t.Fatalf("GetEventDataByID: len=%d err=%v", len(byID), err)
	}
	isoByID, err := svc.GetEventDataByID(ctx, ownerP, otherSite.ID, seed.ev2ID)
	if err != nil || len(isoByID) != 0 {
		t.Fatalf("expected tenant isolation on GetEventDataByID, got len=%d err=%v", len(isoByID), err)
	}

	// 4. Event-data pivot & series
	edPivot, pivotTotal, err := svc.GetEventDataPivot(ctx, ownerP, f, store.PivotQuery{
		EventName: "purchase",
		PropertyFilters: []store.PropertyFilterPredicate{
			{Key: "plan", DataType: store.DataTypeString, Operator: store.OpEq, Value: "pro"},
		},
	}, 1, 10)
	if err != nil || pivotTotal != 2 || len(edPivot) != 2 {
		t.Fatalf("GetEventDataPivot: len=%d total=%d err=%v", len(edPivot), pivotTotal, err)
	}
	if len(edPivot[0].PropertyKeys) == 0 || len(edPivot[0].PropertyKeys) != len(edPivot[0].PropertyValues) {
		t.Fatalf("mismatched event pivot keys/values: %+v", edPivot[0])
	}

	arrSeries, err := svc.GetEventDataArraySeries(ctx, ownerP, f, store.PivotQuery{EventName: "purchase", PropertyName: "tags"})
	if err != nil || len(arrSeries) == 0 {
		t.Fatalf("GetEventDataArraySeries: %+v err=%v", arrSeries, err)
	}
	dateSeries, err := svc.GetEventDataDateSeries(ctx, ownerP, f, store.PivotQuery{EventName: "purchase", PropertyName: "renew_at"})
	if err != nil || len(dateSeries) != 2 {
		t.Fatalf("GetEventDataDateSeries: %+v err=%v", dateSeries, err)
	}
	numDefault, err := svc.GetEventDataNumericSeries(ctx, ownerP, f, store.PivotQuery{EventName: "purchase", PropertyName: "amount"})
	if err != nil || len(numDefault) != 2 || math.Abs(numDefault[0].Y-300) > 0.001 || math.Abs(numDefault[1].Y-300) > 0.001 {
		t.Fatalf("GetEventDataNumericSeries(default=sum): %+v err=%v", numDefault, err)
	}
	numAvg, err := svc.GetEventDataNumericSeries(ctx, ownerP, f, store.PivotQuery{EventName: "purchase", PropertyName: "amount", Metric: "avg"})
	if err != nil || len(numAvg) != 2 || math.Abs(numAvg[0].Y-150) > 0.001 || math.Abs(numAvg[1].Y-300) > 0.001 {
		t.Fatalf("GetEventDataNumericSeries(avg): %+v err=%v", numAvg, err)
	}
	numCount, err := svc.GetEventDataNumericSeries(ctx, ownerP, f, store.PivotQuery{EventName: "purchase", PropertyName: "amount", Metric: "count"})
	if err != nil || len(numCount) != 2 || numCount[0].Y != 2 || numCount[1].Y != 1 {
		t.Fatalf("GetEventDataNumericSeries(count): %+v err=%v", numCount, err)
	}
	numStats, err := svc.GetEventDataNumericStats(ctx, ownerP, f, store.PivotQuery{EventName: "purchase", PropertyName: "amount"})
	if err != nil {
		t.Fatalf("GetEventDataNumericStats: %v", err)
	}
	if numStats.Total != 600 || numStats.Average != 200 || numStats.Median != 200 || numStats.Min != 100 || numStats.Max != 300 {
		t.Fatalf("unexpected GetEventDataNumericStats: %+v", numStats)
	}
	propSeries, err := svc.GetEventDataPropertySeries(ctx, ownerP, f, store.PivotQuery{EventName: "purchase", PropertyName: "vip"})
	if err != nil || len(propSeries) != 2 {
		t.Fatalf("GetEventDataPropertySeries: %+v err=%v", propSeries, err)
	}
}

func TestSessionsWeeklyStitchingCollisionPivotsAndDelete(t *testing.T) {
	ctx, svc, st, now, ownerP, _, viewerP, _, site := setupAnalyticsTestPrincipals(t)
	seed := seedEventsSessionsData(t, ctx, st, ownerP, site)
	*now = seed.tMonUTC.Add(time.Hour)

	f := store.AnalyticsFilter{
		WebsiteID: site.ID,
		StartAt:   seed.tSun.Add(-time.Hour),
		EndAt:     seed.tMonUTC.Add(time.Hour),
		Timezone:  "UTC",
		Unit:      "day",
	}

	// 1. ListWebsiteSessions, cap, search, stats
	sessRows, sessTotal, sessCapped, err := svc.ListWebsiteSessions(ctx, ownerP, f, 1, 2, 2)
	if err != nil || len(sessRows) != 2 || sessTotal != 2 || !sessCapped {
		t.Fatalf("ListWebsiteSessions capped: len=%d total=%d capped=%v err=%v", len(sessRows), sessTotal, sessCapped, err)
	}
	searchSess := f
	searchSess.Search = "alice"
	aliceRows, aliceTotal, _, err := svc.ListWebsiteSessions(ctx, ownerP, searchSess, 1, 10, 0)
	if err != nil || aliceTotal != 2 || len(aliceRows) != 2 {
		t.Fatalf("ListWebsiteSessions search='alice': len=%d total=%d err=%v", len(aliceRows), aliceTotal, err)
	}

	sessStats, err := svc.GetWebsiteSessionStats(ctx, ownerP, f)
	if err != nil {
		t.Fatalf("GetWebsiteSessionStats: %v", err)
	}
	// Pageviews: ev1, ev3, sess3, sessColl = 4; Visitors: 4; Visits: 5; Countries: US, GB, CA = 3; Events: 3
	if sessStats.Pageviews != 4 || sessStats.Visitors != 4 || sessStats.Visits != 5 || sessStats.Countries != 3 || sessStats.Events != 3 {
		t.Fatalf("unexpected GetWebsiteSessionStats: %+v", sessStats)
	}

	// 2. Weekly 7x24 heatmap in America/New_York
	// - tSun (Sun 14:15 UTC) -> Sun 10:15 EDT -> [0][10] = 1 (sess1)
	// - tMonUTC+5m (Mon 02:35 UTC) -> Sun 22:35 EDT -> [0][22] = 2 (sess3 + sessColl; sess2 is event_type=2 only so excluded)
	nyF := f
	nyF.Timezone = "America/New_York"
	weekly, err := svc.GetWebsiteWeeklyTraffic(ctx, ownerP, nyF)
	if err != nil {
		t.Fatalf("GetWebsiteWeeklyTraffic: %v", err)
	}
	if weekly[0][10] != 1 || weekly[0][22] != 2 {
		t.Fatalf("unexpected weekly NY matrix: sun10=%d sun22=%d", weekly[0][10], weekly[0][22])
	}

	// 3. GetWebsiteSession stitching + collision guard + canDelete + non-nil distinctIds
	detail, err := svc.GetWebsiteSession(ctx, ownerP, site.ID, seed.sess1)
	if err != nil {
		t.Fatalf("GetWebsiteSession(sess1): %v", err)
	}
	if detail.DistinctID != "alice" || detail.StitchedSessionCount != 2 || detail.ReferrerDomain != "google.com" ||
		detail.Visits != 2 || detail.Views != 2 || detail.Events != 2 || detail.TotalTime != 30 || detail.Country != "US" ||
		!detail.CanDelete || detail.DistinctIDs == nil {
		t.Fatalf("unexpected sess1 detail: %+v", detail)
	}

	viewerDetail, err := svc.GetWebsiteSession(ctx, viewerP, site.ID, seed.sess1)
	if err != nil {
		t.Fatalf("GetWebsiteSession(sess1 viewer): %v", err)
	}
	if viewerDetail.CanDelete || viewerDetail.DistinctIDs == nil {
		t.Fatalf("expected CanDelete=false and non-nil DistinctIDs for viewer, got %+v", viewerDetail)
	}

	collDetail, err := svc.GetWebsiteSession(ctx, ownerP, site.ID, seed.sessColl)
	if err != nil {
		t.Fatalf("GetWebsiteSession(sessColl): %v", err)
	}
	if collDetail.DistinctID != "" || collDetail.StitchedSessionCount != 1 || len(collDetail.DistinctIDs) != 2 || !collDetail.CanDelete {
		t.Fatalf("expected collision guard on sessColl, got %+v", collDetail)
	}

	sess3Detail, err := svc.GetWebsiteSession(ctx, ownerP, site.ID, seed.sess3)
	if err != nil {
		t.Fatalf("GetWebsiteSession(sess3): %v", err)
	}
	if sess3Detail.DistinctIDs == nil || !slices.Equal(sess3Detail.DistinctIDs, []string{"bob"}) ||
		sess3Detail.StitchedSessionCount != 1 || !sess3Detail.CanDelete {
		t.Fatalf("unexpected sess3 detail: %+v", sess3Detail)
	}

	// 4. GetSessionActivity stitching + month-boundary widening + collision guard
	// Single session (sess3) with len(sessionIDs) == 1 must NOT widen to month boundaries.
	singleNoWiden, err := svc.GetSessionActivity(ctx, ownerP, site.ID, seed.sess3, seed.tSun.Add(5*time.Minute), seed.tSun.Add(10*time.Minute), "UTC", "")
	if err != nil {
		t.Fatalf("GetSessionActivity single session no-widen: %v", err)
	}
	if len(singleNoWiden) != 0 {
		t.Fatalf("expected 0 events when single session does not widen to month boundary, got %d (%+v)", len(singleNoWiden), singleNoWiden)
	}
	singleInWindow, err := svc.GetSessionActivity(ctx, ownerP, site.ID, seed.sess3, seed.tMonUTC, seed.tMonUTC.Add(10*time.Minute), "UTC", "")
	if err != nil {
		t.Fatalf("GetSessionActivity single session in window: %v", err)
	}
	if len(singleInWindow) != 1 {
		t.Fatalf("expected 1 event for single session in window, got %d", len(singleInWindow))
	}

	// Query only June [2026-06-07..2026-06-08]; because sess1 is stitched to sess2 (linked 2026-06-08)
	// and wait: sess2's link was created 2026-06-08, while sess2 had evPrevID in 2026-05-15!
	// If we add an earlier link timestamp in May or pass startAt in May, month widening covers the whole month.
	// Here let's test BOTH:
	// (a) Querying with startAt=2026-06-07..endAt=2026-06-08 widens June to [2026-06-01..2026-06-30] and includes sess2's June event (ev5ID) -> 5 non-perf June events across sess1+sess2.
	juneOnly, err := svc.GetSessionActivity(ctx, ownerP, site.ID, seed.sess1, seed.tSun.Add(5*time.Minute), seed.tSun.Add(10*time.Minute), "UTC", "")
	if err != nil {
		t.Fatalf("GetSessionActivity June widening: %v", err)
	}
	// Even though [startAt, endAt] was only a 5-minute slice on June 7, widening to June 1..30 returns all 5 June non-perf events across sess1 + sess2!
	if len(juneOnly) != 5 {
		t.Fatalf("expected 5 stitched June events via month-boundary widening, got %d (%+v)", len(juneOnly), juneOnly)
	}

	// (b) If a linked session has a link timestamp in May (2026-05-20), querying June 7..8 widens minTime to May 1..June 30 and includes evPrevID too (6 events total).
	maySess := uuid.New()
	if err := st.IngestIdentify(ctx, []store.IdentifyEnvelope{
		{WebsiteID: site.ID, SessionID: maySess, DistinctID: "alice", CreatedAt: seed.tPrevMonth.Add(5 * 24 * time.Hour)},
	}); err != nil {
		t.Fatal(err)
	}
	withMay, err := svc.GetSessionActivity(ctx, ownerP, site.ID, seed.sess1, seed.tSun.Add(5*time.Minute), seed.tSun.Add(10*time.Minute), "UTC", "")
	if err != nil {
		t.Fatalf("GetSessionActivity May+June widening: %v", err)
	}
	foundPrev := false
	for _, row := range withMay {
		if row.EventID == seed.evPrevID {
			foundPrev = true
		}
	}
	if !foundPrev || len(withMay) != 6 {
		t.Fatalf("expected evPrevID via May link month widening (total 6), got len=%d foundPrev=%v", len(withMay), foundPrev)
	}

	// (c) Collision guard on GetSessionActivity: sessColl has 2 distinct_ids and distinctID == "", so only sessColl's own event is queried.
	collAct, err := svc.GetSessionActivity(ctx, ownerP, site.ID, seed.sessColl, f.StartAt, f.EndAt, "UTC", "")
	if err != nil {
		t.Fatalf("GetSessionActivity collision guard: %v", err)
	}
	if len(collAct) != 1 {
		t.Fatalf("expected 1 activity event for collided session, got %d", len(collAct))
	}

	// 5. Session properties & session-data pivots
	sessProps, err := svc.GetSessionProperties(ctx, ownerP, site.ID, seed.sess1)
	if err != nil || len(sessProps) != 5 {
		t.Fatalf("GetSessionProperties: len=%d err=%v", len(sessProps), err)
	}

	sdProps, err := svc.GetSessionDataProperties(ctx, ownerP, f, "tier")
	if err != nil || len(sdProps) != 5 {
		t.Fatalf("GetSessionDataProperties: len=%d err=%v", len(sdProps), err)
	}
	sdStrVals, err := svc.GetSessionDataValues(ctx, ownerP, f, "tier", store.DataTypeString)
	if err != nil || len(sdStrVals) != 2 || sdStrVals[0].Value != "gold" {
		t.Fatalf("GetSessionDataValues(string): %+v err=%v", sdStrVals, err)
	}
	sdArrVals, err := svc.GetSessionDataValues(ctx, ownerP, f, "roles", store.DataTypeArray)
	if err != nil || len(sdArrVals) != 3 {
		t.Fatalf("GetSessionDataValues(array): %+v err=%v", sdArrVals, err)
	}

	sdPivot, sdPivotTotal, err := svc.GetSessionDataPivot(ctx, ownerP, f, store.PivotQuery{
		PropertyName: "tier",
		PropertyFilters: []store.PropertyFilterPredicate{
			{Key: "tier", DataType: store.DataTypeString, Operator: store.OpEq, Value: "gold"},
		},
	}, 1, 10)
	if err != nil || sdPivotTotal != 2 || len(sdPivot) != 2 {
		t.Fatalf("GetSessionDataPivot: len=%d total=%d err=%v", len(sdPivot), sdPivotTotal, err)
	}
	if sdPivot[0].DistinctID != "alice" || len(sdPivot[0].PropertyKeys) != 5 || len(sdPivot[0].PropertyValues) != 5 {
		t.Fatalf("unexpected GetSessionDataPivot row: %+v", sdPivot[0])
	}

	actStats, err := svc.GetSessionDataActivityStats(ctx, ownerP, f, store.PivotQuery{PropertyName: "tier"})
	if err != nil || len(actStats) != 2 || actStats[0].Label != "gold" || actStats[0].Sessions != 2 || actStats[0].Activity != 5 {
		t.Fatalf("GetSessionDataActivityStats: %+v err=%v", actStats, err)
	}

	sdArrSeries, err := svc.GetSessionDataArraySeries(ctx, ownerP, f, store.PivotQuery{PropertyName: "roles"})
	if err != nil || len(sdArrSeries) == 0 {
		t.Fatalf("GetSessionDataArraySeries: %+v err=%v", sdArrSeries, err)
	}
	sdDateSeries, err := svc.GetSessionDataDateSeries(ctx, ownerP, f, store.PivotQuery{PropertyName: "joined_at"})
	if err != nil || len(sdDateSeries) != 2 {
		t.Fatalf("GetSessionDataDateSeries: %+v err=%v", sdDateSeries, err)
	}
	sdNumAvg, err := svc.GetSessionDataNumericSeries(ctx, ownerP, f, store.PivotQuery{PropertyName: "seats", Metric: "avg"})
	if err != nil || len(sdNumAvg) != 2 {
		t.Fatalf("GetSessionDataNumericSeries(avg): %+v err=%v", sdNumAvg, err)
	}
	sdNumCount, err := svc.GetSessionDataNumericSeries(ctx, ownerP, f, store.PivotQuery{PropertyName: "seats", Metric: "count"})
	if err != nil || len(sdNumCount) != 2 {
		t.Fatalf("GetSessionDataNumericSeries(count): %+v err=%v", sdNumCount, err)
	}
	sdNumStats, err := svc.GetSessionDataNumericStats(ctx, ownerP, f, store.PivotQuery{PropertyName: "seats"})
	if err != nil {
		t.Fatalf("GetSessionDataNumericStats: %v", err)
	}
	if sdNumStats.Total != 60 || sdNumStats.Average != 20 || sdNumStats.Median != 20 || sdNumStats.Min != 10 || sdNumStats.Max != 30 {
		t.Fatalf("unexpected GetSessionDataNumericStats: %+v", sdNumStats)
	}
	sdPropSeries, err := svc.GetSessionDataPropertySeries(ctx, ownerP, f, store.PivotQuery{PropertyName: "flag"})
	if err != nil || len(sdPropSeries) != 2 {
		t.Fatalf("GetSessionDataPropertySeries: %+v err=%v", sdPropSeries, err)
	}

	// 6. DeleteWebsiteSession by owner removes sess3 and links, leaves sess1 intact
	if err := svc.DeleteWebsiteSession(ctx, ownerP, site.ID, seed.sess3); err != nil {
		t.Fatalf("DeleteWebsiteSession(sess3): %v", err)
	}
	if err := svc.DeleteWebsiteSession(ctx, ownerP, site.ID, seed.sess3); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("second DeleteWebsiteSession: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetWebsiteSession(ctx, ownerP, site.ID, seed.sess3); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetWebsiteSession after delete: got %v, want ErrNotFound", err)
	}
	if d1, err := svc.GetWebsiteSession(ctx, ownerP, site.ID, seed.sess1); err != nil || d1.ID != seed.sess1 {
		t.Fatalf("expected sibling sess1 intact, got %+v err=%v", d1, err)
	}

	// Also verify GetLinkedDistinctIDs / GetLinkedSessionIDs on MemStore directly
	dids, err := st.GetLinkedDistinctIDs(ctx, site.ID, seed.sess1)
	if err != nil || !slices.Equal(dids, []string{"alice"}) {
		t.Fatalf("GetLinkedDistinctIDs: %+v err=%v", dids, err)
	}

	// 7. Collision override with explicit distinctID stitches across sessions linked to that distinctID,
	// and an unidentified session still returns non-nil DistinctIDs.
	kioskSess2 := uuid.New()
	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: kioskSess2, VisitID: uuid.New(), EventType: 1,
			URLPath: "/kiosk-followup", Hostname: "www.example.com",
			CreatedAt: seed.tMonUTC.Add(15 * time.Minute),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.IngestIdentify(ctx, []store.IdentifyEnvelope{
		{WebsiteID: site.ID, SessionID: kioskSess2, DistinctID: "kiosk-user-1", CreatedAt: seed.tMonUTC.Add(16 * time.Minute)},
	}); err != nil {
		t.Fatal(err)
	}
	overrideAct, err := svc.GetSessionActivity(ctx, ownerP, site.ID, seed.sessColl, f.StartAt, f.EndAt, "UTC", "kiosk-user-1")
	if err != nil {
		t.Fatalf("GetSessionActivity collision override: %v", err)
	}
	if len(overrideAct) != 2 {
		t.Fatalf("expected 2 stitched activity events on distinctID override, got %d", len(overrideAct))
	}

	anonSess := uuid.New()
	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: anonSess, VisitID: uuid.New(), EventType: 1,
			URLPath: "/anon", Hostname: "www.example.com",
			CreatedAt: seed.tMonUTC.Add(20 * time.Minute),
		},
	}); err != nil {
		t.Fatal(err)
	}
	anonDetail, err := svc.GetWebsiteSession(ctx, ownerP, site.ID, anonSess)
	if err != nil {
		t.Fatalf("GetWebsiteSession(anonSess): %v", err)
	}
	if anonDetail.DistinctIDs == nil || len(anonDetail.DistinctIDs) != 0 || anonDetail.StitchedSessionCount != 1 || !anonDetail.CanDelete {
		t.Fatalf("expected non-nil empty DistinctIDs for unidentified session, got %+v", anonDetail)
	}
}
