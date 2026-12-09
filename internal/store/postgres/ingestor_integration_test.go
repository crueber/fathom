package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func float64Ptr(v float64) *float64 { return &v }
func stringPtr(v string) *string    { return &v }

func TestPostgresIngestorIntegration(t *testing.T) {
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

	// Verify 0002_analytics_ingestion.sql created all analytical tables.
	expectedTables := []string{
		"sessions",
		"session_links",
		"website_events",
		"event_data",
		"session_data",
		"revenues",
	}
	for _, tbl := range expectedTables {
		var reg *string
		if err := st.pool.QueryRow(ctx, `SELECT to_regclass($1)::text`, tbl).Scan(&reg); err != nil {
			t.Fatalf("check table %s failed: %v", tbl, err)
		}
		if reg == nil || *reg != tbl {
			t.Fatalf("expected table %s to exist, got %v", tbl, reg)
		}
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	owner := domain.User{
		ID:          uuid.New(),
		OIDCIssuer:  "https://idp.example.com",
		OIDCSubject: "ingestor-" + uuid.NewString()[:8],
		Username:    "ingtest-" + uuid.NewString()[:8],
		Email:       "ingestor@example.com",
		DisplayName: "Ingestor Tester",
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

	team := domain.Team{
		ID:         uuid.New(),
		Name:       "Analytics Team",
		AccessCode: "ING-" + uuid.NewString()[:8],
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := st.CreateTeam(ctx, team, owner.ID, uuid.New(), "local", now); err != nil {
		t.Fatalf("CreateTeam failed: %v", err)
	}
	defer func() { _ = st.DeleteTeam(ctx, team.ID) }()

	site1 := domain.Website{
		ID:        uuid.New(),
		Name:      "Primary Site",
		Domain:    "primary.example",
		UserID:    &owner.ID,
		CreatedBy: owner.ID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	site2 := domain.Website{
		ID:        uuid.New(),
		Name:      "Secondary Site",
		Domain:    "secondary.example",
		UserID:    &owner.ID,
		CreatedBy: owner.ID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := st.CreateWebsite(ctx, site1); err != nil {
		t.Fatalf("CreateWebsite site1 failed: %v", err)
	}
	if err := st.CreateWebsite(ctx, site2); err != nil {
		t.Fatalf("CreateWebsite site2 failed: %v", err)
	}

	// 1. IngestEvents (pageview + Web Vitals + custom event with event_data + revenue)
	sess1 := uuid.New()
	visit1 := uuid.New()
	event1ID := uuid.New()
	event2ID := uuid.New()
	site2Sess := uuid.New()
	purchaseDate := now.Add(-time.Hour)

	err = st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID:        event1ID,
			WebsiteID:      site1.ID,
			SessionID:      sess1,
			VisitID:        visit1,
			EventType:      1,
			URLPath:        "/pricing",
			URLQuery:       "plan=pro",
			UTMSource:      "newsletter",
			UTMMedium:      "email",
			UTMCampaign:    "launch",
			ReferrerDomain: "search.example",
			PageTitle:      "Pricing",
			GCLID:          "gclid-1",
			Hostname:       "primary.example",
			LCP:            float64Ptr(1234.5),
			INP:            float64Ptr(42.0),
			CLS:            float64Ptr(0.0123),
			FCP:            float64Ptr(610.2),
			TTFB:           float64Ptr(95.4),
			Browser:        "firefox",
			OS:             "linux",
			Device:         "desktop",
			Screen:         "1920x1080",
			Language:       "en-US",
			Country:        "US",
			Region:         "CA",
			City:           "San Francisco",
			CreatedAt:      now,
		},
		{
			EventID:   event2ID,
			WebsiteID: site1.ID,
			SessionID: sess1,
			VisitID:   visit1,
			EventType: 2,
			EventName: "checkout_complete",
			URLPath:   "/checkout",
			Tag:       "v2",
			Hostname:  "primary.example",
			Browser:   "firefox",
			OS:        "linux",
			Device:    "desktop",
			Country:   "US",
			Properties: []store.DataProperty{
				{Key: "plan", StringValue: stringPtr("pro"), DataType: store.DataTypeString},
				{Key: "seats", NumberValue: float64Ptr(5), DataType: store.DataTypeNumber},
				{Key: "purchased_at", DateValue: &purchaseDate, DataType: store.DataTypeDate},
			},
			Revenue: &store.RevenueRecord{
				EventName: "checkout_complete",
				Currency:  "USD",
				Amount:    199.50,
			},
			CreatedAt: now.Add(time.Second),
		},
		{
			EventID:   uuid.New(),
			WebsiteID: site2.ID,
			SessionID: site2Sess,
			VisitID:   uuid.New(),
			EventType: 1,
			URLPath:   "/",
			Hostname:  "secondary.example",
			Browser:   "chrome",
			OS:        "macos",
			Device:    "laptop",
			Country:   "DE",
			CreatedAt: now,
		},
	})
	if err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	var eventCount int
	if err := st.pool.QueryRow(ctx, `SELECT COUNT(*) FROM website_events WHERE website_id = $1`, site1.ID).Scan(&eventCount); err != nil {
		t.Fatalf("count website_events failed: %v", err)
	}
	if eventCount != 2 {
		t.Fatalf("expected 2 events for site1, got %d", eventCount)
	}

	var lcp, cls float64
	if err := st.pool.QueryRow(ctx, `SELECT lcp, cls FROM website_events WHERE event_id = $1`, event1ID).Scan(&lcp, &cls); err != nil {
		t.Fatalf("query web vitals failed: %v", err)
	}
	if lcp != 1234.5 || cls != 0.0123 {
		t.Fatalf("unexpected web vitals: lcp=%v cls=%v", lcp, cls)
	}

	var dataCount int
	if err := st.pool.QueryRow(ctx, `SELECT COUNT(*) FROM event_data WHERE website_event_id = $1`, event2ID).Scan(&dataCount); err != nil {
		t.Fatalf("count event_data failed: %v", err)
	}
	if dataCount != 3 {
		t.Fatalf("expected 3 event_data rows, got %d", dataCount)
	}

	var revCurrency string
	var revAmount float64
	if err := st.pool.QueryRow(ctx, `SELECT currency, revenue FROM revenues WHERE event_id = $1`, event2ID).Scan(&revCurrency, &revAmount); err != nil {
		t.Fatalf("query revenues failed: %v", err)
	}
	if revCurrency != "USD" || revAmount != 199.5 {
		t.Fatalf("unexpected revenue row: currency=%s revenue=%v", revCurrency, revAmount)
	}

	// 2. IngestIdentify (updates empty sessions.distinct_id, inserts session_links, upserts session_data)
	err = st.IngestIdentify(ctx, []store.IdentifyEnvelope{
		{
			WebsiteID:  site1.ID,
			SessionID:  sess1,
			DistinctID: "user-42",
			Browser:    "firefox",
			Country:    "US",
			Properties: []store.DataProperty{
				{Key: "tier", StringValue: stringPtr("starter"), DataType: store.DataTypeString},
				{Key: "mrr", NumberValue: float64Ptr(49), DataType: store.DataTypeNumber},
			},
			CreatedAt: now.Add(2 * time.Second),
		},
		{
			WebsiteID:  site1.ID,
			SessionID:  sess1,
			DistinctID: "user-42",
			Properties: []store.DataProperty{
				{Key: "tier", StringValue: stringPtr("pro"), DataType: store.DataTypeString},
			},
			CreatedAt: now.Add(3 * time.Second),
		},
	})
	if err != nil {
		t.Fatalf("IngestIdentify failed: %v", err)
	}

	var sessDistinct string
	if err := st.pool.QueryRow(ctx, `SELECT distinct_id FROM sessions WHERE session_id = $1`, sess1).Scan(&sessDistinct); err != nil {
		t.Fatalf("query sessions.distinct_id failed: %v", err)
	}
	if sessDistinct != "user-42" {
		t.Fatalf("expected sessions.distinct_id='user-42', got %q", sessDistinct)
	}

	var tierVal string
	if err := st.pool.QueryRow(ctx, `SELECT string_value FROM session_data WHERE session_id = $1 AND data_key = 'tier'`, sess1).Scan(&tierVal); err != nil {
		t.Fatalf("query session_data failed: %v", err)
	}
	if tierVal != "pro" {
		t.Fatalf("expected upserted session_data tier='pro', got %q", tierVal)
	}

	// 3. ClaimAnonymousSession (first distinctId wins; same succeeds; competing fails)
	anonSess := uuid.New()
	ok, err := st.ClaimAnonymousSession(ctx, store.ClaimSessionRequest{
		WebsiteID:  site1.ID,
		SessionID:  anonSess,
		DistinctID: "anon-winner",
		CreatedAt:  now,
	})
	if err != nil || !ok {
		t.Fatalf("expected first ClaimAnonymousSession to succeed, ok=%v err=%v", ok, err)
	}

	okSame, err := st.ClaimAnonymousSession(ctx, store.ClaimSessionRequest{
		WebsiteID:  site1.ID,
		SessionID:  anonSess,
		DistinctID: "anon-winner",
		CreatedAt:  now.Add(time.Second),
	})
	if err != nil || !okSame {
		t.Fatalf("expected idempotent ClaimAnonymousSession for same distinctId to succeed, ok=%v err=%v", okSame, err)
	}

	okCompete, err := st.ClaimAnonymousSession(ctx, store.ClaimSessionRequest{
		WebsiteID:  site1.ID,
		SessionID:  anonSess,
		DistinctID: "anon-loser",
		CreatedAt:  now.Add(2 * time.Second),
	})
	if err != nil || okCompete {
		t.Fatalf("expected competing ClaimAnonymousSession to return false, ok=%v err=%v", okCompete, err)
	}

	// Already identified session via sessions.distinct_id also blocks competing claim.
	okSessClaim, err := st.ClaimAnonymousSession(ctx, store.ClaimSessionRequest{
		WebsiteID:  site1.ID,
		SessionID:  sess1,
		DistinctID: "other-user",
		CreatedAt:  now,
	})
	if err != nil || okSessClaim {
		t.Fatalf("expected claim on already-identified session to return false, ok=%v err=%v", okSessClaim, err)
	}

	// 4. TransferWebsite (personal -> team, invalid -> ErrValidation, team -> user)
	if err := st.TransferWebsite(ctx, site1.ID, nil, nil, now.Add(time.Minute)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation on nil/nil TransferWebsite, got %v", err)
	}
	if err := st.TransferWebsite(ctx, site1.ID, nil, &team.ID, now.Add(time.Minute)); err != nil {
		t.Fatalf("TransferWebsite to team failed: %v", err)
	}
	transferred, err := st.GetWebsiteByID(ctx, site1.ID)
	if err != nil {
		t.Fatalf("GetWebsiteByID after transfer failed: %v", err)
	}
	if transferred.UserID != nil || transferred.TeamID == nil || *transferred.TeamID != team.ID {
		t.Fatalf("unexpected ownership after transfer: %+v", transferred)
	}

	// 5. ResetWebsiteData clears site1 analytical rows + sets reset_at, leaving site2 intact.
	resetAt := now.Add(5 * time.Minute)
	if err := st.ResetWebsiteData(ctx, site1.ID, resetAt); err != nil {
		t.Fatalf("ResetWebsiteData failed: %v", err)
	}

	for _, tbl := range expectedTables {
		var cnt int
		if err := st.pool.QueryRow(ctx, `SELECT COUNT(*) FROM `+tbl+` WHERE website_id = $1`, site1.ID).Scan(&cnt); err != nil {
			t.Fatalf("count %s after reset failed: %v", tbl, err)
		}
		if cnt != 0 {
			t.Fatalf("expected 0 rows in %s for site1 after reset, got %d", tbl, cnt)
		}
	}

	afterReset, err := st.GetWebsiteByID(ctx, site1.ID)
	if err != nil {
		t.Fatalf("GetWebsiteByID after reset failed: %v", err)
	}
	if afterReset.ResetAt == nil || !afterReset.ResetAt.Equal(resetAt) {
		t.Fatalf("expected reset_at=%v, got %v", resetAt, afterReset.ResetAt)
	}

	var site2Events int
	if err := st.pool.QueryRow(ctx, `SELECT COUNT(*) FROM website_events WHERE website_id = $1`, site2.ID).Scan(&site2Events); err != nil {
		t.Fatalf("count site2 events failed: %v", err)
	}
	if site2Events != 1 {
		t.Fatalf("expected site2 events to remain untouched (1), got %d", site2Events)
	}

	// MetadataStore.ResetWebsite updates reset_at without clearing site2 events.
	if err := st.ResetWebsite(ctx, site2.ID, resetAt); err != nil {
		t.Fatalf("ResetWebsite failed: %v", err)
	}
	site2After, err := st.GetWebsiteByID(ctx, site2.ID)
	if err != nil || site2After.ResetAt == nil || !site2After.ResetAt.Equal(resetAt) {
		t.Fatalf("expected site2 reset_at=%v, got %+v err=%v", resetAt, site2After, err)
	}

	// 6. Chunked multi-row unnest batching (>500 event_data rows + duplicate (session_id, data_key) in IngestIdentify).
	manyProps := make([]store.DataProperty, 0, 520)
	for i := 0; i < 520; i++ {
		val := fmt.Sprintf("v-%d", i)
		manyProps = append(manyProps, store.DataProperty{
			Key:         fmt.Sprintf("k_%03d", i),
			StringValue: &val,
			DataType:    store.DataTypeString,
		})
	}
	chunkSess := uuid.New()
	chunkEvID := uuid.New()
	if err := st.IngestEvents(ctx, []store.EventEnvelope{{
		EventID:    chunkEvID,
		WebsiteID:  site2.ID,
		SessionID:  chunkSess,
		VisitID:    uuid.New(),
		EventType:  2,
		EventName:  "bulk_props",
		URLPath:    "/bulk",
		Properties: manyProps,
		CreatedAt:  now.Add(10 * time.Minute),
	}}); err != nil {
		t.Fatalf("IngestEvents(>500 props) failed: %v", err)
	}
	var edCount int
	if err := st.pool.QueryRow(ctx, `SELECT COUNT(*) FROM event_data WHERE website_event_id = $1`, chunkEvID).Scan(&edCount); err != nil {
		t.Fatalf("count event_data failed: %v", err)
	}
	if edCount != 520 {
		t.Fatalf("expected 520 chunked event_data rows, got %d", edCount)
	}

	vInitial, vFinal := "starter", "pro"
	if err := st.IngestIdentify(ctx, []store.IdentifyEnvelope{
		{
			WebsiteID:  site2.ID,
			SessionID:  chunkSess,
			DistinctID: "dedup-user",
			CreatedAt:  now.Add(11 * time.Minute),
			Properties: []store.DataProperty{{Key: "plan", StringValue: &vInitial, DataType: store.DataTypeString}},
		},
		{
			WebsiteID:  site2.ID,
			SessionID:  chunkSess,
			DistinctID: "",
			CreatedAt:  now.Add(12 * time.Minute),
			Properties: []store.DataProperty{{Key: "plan", StringValue: &vFinal, DataType: store.DataTypeString}},
		},
	}); err != nil {
		t.Fatalf("IngestIdentify(duplicate session+key) failed: %v", err)
	}
	var gotPlan, gotDistinct string
	if err := st.pool.QueryRow(ctx, `SELECT string_value, distinct_id FROM session_data WHERE session_id = $1 AND data_key = 'plan'`, chunkSess).Scan(&gotPlan, &gotDistinct); err != nil {
		t.Fatalf("query deduped session_data failed: %v", err)
	}
	if gotPlan != "pro" || gotDistinct != "dedup-user" {
		t.Fatalf("unexpected deduped session_data: plan=%q distinct_id=%q", gotPlan, gotDistinct)
	}
}
