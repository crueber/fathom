package postgres

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestPostgresReplaysErrorsIntegration(t *testing.T) {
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

	// Verify 0008_replays_errors.sql created all Phase 7 tables.
	phase7Tables := []string{
		"session_replays",
		"saved_replays",
		"heatmap_events",
		"error_issues",
		"error_events",
		"error_rate_limits",
	}
	for _, tbl := range phase7Tables {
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
		OIDCSubject: "p7-" + uuid.NewString()[:8],
		Username:    "p7test-" + uuid.NewString()[:8],
		Email:       "p7@example.com",
		DisplayName: "Phase7 Tester",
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

	site1 := domain.Website{
		ID:        uuid.New(),
		Name:      "Replay Site",
		Domain:    "replays.example",
		UserID:    &owner.ID,
		CreatedBy: owner.ID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	site2 := domain.Website{
		ID:        uuid.New(),
		Name:      "Other Site",
		Domain:    "other.example",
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

	// 1. Website recorder config defaults & updates
	pubCfg, err := st.GetRecorderPublicConfig(ctx, site1.ID)
	if err != nil {
		t.Fatalf("GetRecorderPublicConfig failed: %v", err)
	}
	if pubCfg.Enabled || pubCfg.MaxDuration != domain.DefaultReplayMaxDuration || pubCfg.MaskLevel != domain.MaskLevelBalanced {
		t.Fatalf("unexpected default recorder config: %+v", pubCfg)
	}

	updatedSite, err := st.UpdateWebsiteRecorderConfig(ctx, site1.ID, true, domain.ReplayConfig{
		ReplayEnabled:     true,
		HeatmapEnabled:    true,
		SampleRate:        0.5,
		HeatmapSampleRate: 0.75,
		MaskLevel:         domain.MaskLevelStrict,
		MaxDuration:       900,
		BlockSelector:     ".secret",
	}, now.Add(time.Second))
	if err != nil {
		t.Fatalf("UpdateWebsiteRecorderConfig failed: %v", err)
	}
	if !updatedSite.RecorderEnabled || updatedSite.ReplayConfig.SampleRate != 0.5 || updatedSite.ReplayConfig.MaskLevel != domain.MaskLevelStrict {
		t.Fatalf("unexpected updated site recorder config: %+v", updatedSite)
	}

	// Invalid maskLevel rejected
	if _, err := st.UpdateWebsiteRecorderConfig(ctx, site1.ID, true, domain.ReplayConfig{MaskLevel: "invalid"}, now); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid maskLevel, got %v", err)
	}

	// 2. Session Replays lifecycle (multi-chunk, entry page, save/unsave, filter, get, delete)
	sess1 := uuid.New()
	visit1 := uuid.New()
	sess2 := uuid.New()
	visit2 := uuid.New()
	otherVisit := uuid.New()
	otherSess := uuid.New()

	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID:   uuid.New(),
			WebsiteID: site1.ID,
			SessionID: sess1,
			VisitID:   visit1,
			EventType: 1,
			URLPath:   "/landing",
			Browser:   "chrome",
			OS:        "linux",
			Device:    "desktop",
			Country:   "US",
			CreatedAt: now,
		},
		{
			EventID:   uuid.New(),
			WebsiteID: site1.ID,
			SessionID: sess2,
			VisitID:   visit2,
			EventType: 1,
			URLPath:   "/checkout",
			Browser:   "safari",
			OS:        "ios",
			Device:    "mobile",
			Country:   "CA",
			CreatedAt: now.Add(time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	chunk0 := gzipBytes(t, []byte(`[{"type":2,"timestamp":1000},{"type":3,"timestamp":1010}]`))
	chunk1 := []byte(`[{"type":3,"timestamp":2000}]`) // raw JSON gets gzipped by RecordReplayChunk

	if err := st.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID:  site1.ID,
		VisitID:    visit1,
		SessionID:  sess1,
		ChunkIndex: 0,
		EventCount: 2,
		Events:     chunk0,
		StartedAt:  now,
		EndedAt:    now.Add(10 * time.Second),
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("RecordReplayChunk chunk0 failed: %v", err)
	}
	if err := st.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID:  site1.ID,
		VisitID:    visit1,
		SessionID:  sess1,
		ChunkIndex: 1,
		EventCount: 1,
		Events:     chunk1,
		StartedAt:  now.Add(10 * time.Second),
		EndedAt:    now.Add(25 * time.Second),
		CreatedAt:  now.Add(25 * time.Second),
	}); err != nil {
		t.Fatalf("RecordReplayChunk chunk1 failed: %v", err)
	}
	if err := st.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID:  site1.ID,
		VisitID:    visit2,
		SessionID:  sess2,
		ChunkIndex: 0,
		EventCount: 1,
		Events:     []byte(`[{"type":2,"timestamp":3000}]`),
		StartedAt:  now.Add(time.Minute),
		EndedAt:    now.Add(75 * time.Second),
		CreatedAt:  now.Add(time.Minute),
	}); err != nil {
		t.Fatalf("RecordReplayChunk visit2 failed: %v", err)
	}
	// Site 2 replay (must survive ResetWebsiteData for site1)
	if err := st.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID:  site2.ID,
		VisitID:    otherVisit,
		SessionID:  otherSess,
		ChunkIndex: 0,
		EventCount: 1,
		Events:     []byte(`[{"type":2,"timestamp":4000}]`),
		StartedAt:  now,
		EndedAt:    now.Add(5 * time.Second),
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("RecordReplayChunk site2 failed: %v", err)
	}

	saved, err := st.SaveReplay(ctx, domain.SavedReplay{
		WebsiteID: site1.ID,
		VisitID:   visit1,
		UserID:    &owner.ID,
		Name:      "Checkout bug",
		Notes:     "Button stalled",
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("SaveReplay failed: %v", err)
	}
	if saved.SessionID != sess1 || saved.Name != "Checkout bug" {
		t.Fatalf("unexpected saved replay: %+v", saved)
	}

	listRes, err := st.ListReplays(ctx, domain.ReplayListQuery{
		WebsiteID: site1.ID,
		SavedOnly: true,
		Search:    "landing",
	})
	if err != nil {
		t.Fatalf("ListReplays failed: %v", err)
	}
	if listRes.Total != 1 || len(listRes.Data) != 1 {
		t.Fatalf("expected 1 saved replay matching search, got %+v", listRes)
	}
	gotSum := listRes.Data[0]
	if gotSum.ReplayID != visit1 || gotSum.ChunkCount != 2 || gotSum.EventCount != 3 || gotSum.DurationSeconds != 25 || gotSum.EntryPage != "/landing" || !gotSum.IsSaved {
		t.Fatalf("unexpected replay summary: %+v", gotSum)
	}

	detail, err := st.GetReplayByVisit(ctx, site1.ID, visit1)
	if err != nil {
		t.Fatalf("GetReplayByVisit failed: %v", err)
	}
	if len(detail.Events) != 3 {
		t.Fatalf("expected 3 merged replay events across 2 chunks, got %d", len(detail.Events))
	}

	if err := st.UnsaveReplay(ctx, site1.ID, visit1); err != nil {
		t.Fatalf("UnsaveReplay failed: %v", err)
	}
	if err := st.DeleteReplayByVisit(ctx, site1.ID, visit2); err != nil {
		t.Fatalf("DeleteReplayByVisit failed: %v", err)
	}
	if _, err := st.GetReplayByVisit(ctx, site1.ID, visit2); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after DeleteReplayByVisit, got %v", err)
	}

	// 3. Heatmaps lifecycle
	if err := st.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1, EventType: 99},
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid heatmap event_type, got %v", err)
	}

	if err := st.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{
			WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1,
			EventType: domain.HeatmapEventClick, URLPath: "/landing",
			X: 500, Y: 250, ViewportW: 1000, ViewportH: 1000,
			Selector: "#buy-btn", Device: "desktop", CreatedAt: now,
		},
		{
			WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1,
			EventType: domain.HeatmapEventClick, URLPath: "/landing",
			X: 505, Y: 255, ViewportW: 1000, ViewportH: 1000,
			Selector: "#buy-btn", Device: "desktop", CreatedAt: now.Add(time.Second),
		},
		{
			WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1,
			EventType: domain.HeatmapEventScroll, URLPath: "/landing",
			ScrollPct: 80, Device: "desktop", CreatedAt: now.Add(2 * time.Second),
		},
		{
			WebsiteID: site2.ID, SessionID: otherSess, VisitID: otherVisit,
			EventType: domain.HeatmapEventClick, URLPath: "/other",
			X: 100, Y: 100, ViewportW: 1000, ViewportH: 1000,
			Selector: "a.home", Device: "desktop", CreatedAt: now,
		},
	}); err != nil {
		t.Fatalf("RecordHeatmapEvents failed: %v", err)
	}

	hmPages, err := st.ListHeatmapPages(ctx, site1.ID, now.Add(-time.Hour), now.Add(time.Hour), "desktop", 10)
	if err != nil {
		t.Fatalf("ListHeatmapPages failed: %v", err)
	}
	if len(hmPages) != 1 || hmPages[0].URLPath != "/landing" || hmPages[0].Clicks != 2 || hmPages[0].Scrolls != 1 || hmPages[0].AvgScrollPct != 80 {
		t.Fatalf("unexpected ListHeatmapPages: %+v", hmPages)
	}

	hmSum, err := st.GetHeatmapSummary(ctx, site1.ID, "/landing", now.Add(-time.Hour), now.Add(time.Hour), "desktop")
	if err != nil {
		t.Fatalf("GetHeatmapSummary failed: %v", err)
	}
	if hmSum.TotalClicks != 2 || hmSum.TotalScrolls != 1 || len(hmSum.Buckets) != 1 || hmSum.Buckets[0].XPct != 50 || hmSum.Buckets[0].YPct != 25 || hmSum.Buckets[0].Count != 2 {
		t.Fatalf("unexpected GetHeatmapSummary buckets/totals: %+v", hmSum)
	}
	if len(hmSum.ScrollBands) != 4 || hmSum.ScrollBands[3].Band != "75-100%" || hmSum.ScrollBands[3].Count != 1 {
		t.Fatalf("unexpected GetHeatmapSummary scroll bands: %+v", hmSum.ScrollBands)
	}
	if len(hmSum.TopSelectors) != 1 || hmSum.TopSelectors[0].Selector != "#buy-btn" || hmSum.TopSelectors[0].Count != 2 {
		t.Fatalf("unexpected GetHeatmapSummary top selectors: %+v", hmSum.TopSelectors)
	}

	// 4. Error rate limits & Error tracking lifecycle
	bucket1 := now.Truncate(time.Minute)
	for i := 1; i <= 2; i++ {
		allowed, cnt, err := st.AcquireErrorRateQuota(ctx, site1.ID, bucket1, 2)
		if err != nil || !allowed || cnt != i {
			t.Fatalf("AcquireErrorRateQuota #%d failed: allowed=%v cnt=%d err=%v", i, allowed, cnt, err)
		}
	}
	allowed3, cnt3, err := st.AcquireErrorRateQuota(ctx, site1.ID, bucket1, 2)
	if err != nil || allowed3 || cnt3 != 2 {
		t.Fatalf("expected 3rd AcquireErrorRateQuota to be denied at limit 2, got allowed=%v cnt=%d err=%v", allowed3, cnt3, err)
	}
	allowedNextMin, cntNextMin, err := st.AcquireErrorRateQuota(ctx, site1.ID, bucket1.Add(time.Minute), 2)
	if err != nil || !allowedNextMin || cntNextMin != 1 {
		t.Fatalf("expected next minute quota to succeed, got allowed=%v cnt=%d err=%v", allowedNextMin, cntNextMin, err)
	}

	// Site 2 rate quota row to verify ResetWebsiteData isolation
	if allowed, _, err := st.AcquireErrorRateQuota(ctx, site2.ID, bucket1, 10); err != nil || !allowed {
		t.Fatalf("site2 AcquireErrorRateQuota failed: allowed=%v err=%v", allowed, err)
	}

	fp1 := sha256Hex("TypeError: undefined is not a function")
	issue1, ev1, err := st.RecordErrorEvent(ctx, domain.ErrorEventInput{
		WebsiteID:   site1.ID,
		Fingerprint: fp1,
		ErrorType:   "TypeError",
		Message:     "undefined is not a function",
		SampleStack: "TypeError: undefined is not a function\n    at app.js:12:4",
		SessionID:   &sess1,
		VisitID:     &visit1,
		URLPath:     "/landing",
		Browser:     "chrome",
		OS:          "linux",
		Device:      "desktop",
		Country:     "US",
		Release:     "v1.0.0",
		Environment: "prod",
		Severity:    "error",
		Frames: []domain.ErrorFrame{
			{Function: "handleClick", File: "app.js", Line: 12, Col: 4, InApp: true},
		},
		Breadcrumbs: json.RawMessage(`[{"type":"click","message":"#buy-btn"}]`),
		Context:     json.RawMessage(`{"plan":"pro"}`),
		CreatedAt:   now,
	})
	if err != nil {
		t.Fatalf("RecordErrorEvent #1 failed: %v", err)
	}
	if issue1.Occurrences != 1 || issue1.Status != domain.ErrorStatusUnresolved || ev1.IssueID != issue1.ID {
		t.Fatalf("unexpected issue1/ev1: issue=%+v ev=%+v", issue1, ev1)
	}
	wantIssue1ID := domain.DeterministicIssueID(site1.ID, fp1)
	if issue1.ID != wantIssue1ID {
		t.Fatalf("expected deterministic issue1.ID %s, got %s", wantIssue1ID, issue1.ID)
	}

	// Resolve issue, then report a regression event -> reopens to unresolved!
	resolvedIssue, err := st.UpdateErrorIssueStatus(ctx, site1.ID, issue1.ID, domain.ErrorStatusResolved, &owner.ID, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("UpdateErrorIssueStatus failed: %v", err)
	}
	if resolvedIssue.Status != domain.ErrorStatusResolved || resolvedIssue.ResolvedAt == nil || resolvedIssue.ResolvedBy == nil {
		t.Fatalf("unexpected resolvedIssue: %+v", resolvedIssue)
	}

	reopenedIssue, _, err := st.RecordErrorEvent(ctx, domain.ErrorEventInput{
		WebsiteID:   site1.ID,
		Fingerprint: fp1,
		ErrorType:   "TypeError",
		Message:     "undefined is not a function",
		SessionID:   &sess2,
		CreatedAt:   now.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("RecordErrorEvent regression failed: %v", err)
	}
	if reopenedIssue.Occurrences != 2 || reopenedIssue.Status != domain.ErrorStatusUnresolved || reopenedIssue.ResolvedAt != nil {
		t.Fatalf("expected resolved issue to reopen on new event, got %+v", reopenedIssue)
	}
	if reopenedIssue.ID != wantIssue1ID {
		t.Fatalf("expected deterministic reopenedIssue.ID %s, got %s", wantIssue1ID, reopenedIssue.ID)
	}

	// Second issue for site2
	if _, _, err := st.RecordErrorEvent(ctx, domain.ErrorEventInput{
		WebsiteID: site2.ID,
		ErrorType: "RangeError",
		Message:   "out of range",
		SessionID: &otherSess,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("RecordErrorEvent site2 failed: %v", err)
	}

	issuesRes, err := st.ListErrorIssues(ctx, domain.ErrorListQuery{
		WebsiteID: site1.ID,
		Status:    domain.ErrorStatusUnresolved,
		Search:    "TypeError",
	})
	if err != nil || issuesRes.Total != 1 || len(issuesRes.Data) != 1 {
		t.Fatalf("ListErrorIssues failed: res=%+v err=%v", issuesRes, err)
	}

	eventsPage, evTotal, err := st.ListErrorEventsByIssue(ctx, site1.ID, issue1.ID, 1, 10)
	if err != nil || evTotal != 2 || len(eventsPage) != 2 {
		t.Fatalf("ListErrorEventsByIssue failed: total=%d len=%d err=%v", evTotal, len(eventsPage), err)
	}

	errStats, err := st.GetErrorStats(ctx, site1.ID, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatalf("GetErrorStats failed: %v", err)
	}
	if errStats.TotalIssues != 1 || errStats.UnresolvedIssues != 1 || errStats.TotalEvents != 2 || errStats.AffectedSessions != 2 {
		t.Fatalf("unexpected GetErrorStats: %+v", errStats)
	}

	series, err := st.GetErrorSeries(ctx, site1.ID, &issue1.ID, now.Add(-time.Hour), now.Add(time.Hour), "UTC", "hour")
	if err != nil || len(series) == 0 {
		t.Fatalf("GetErrorSeries failed: len=%d err=%v", len(series), err)
	}

	// 5. ResetWebsiteData cleans all Phase 7 tables for site1 while leaving site2 intact
	if err := st.ResetWebsiteData(ctx, site1.ID, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("ResetWebsiteData failed: %v", err)
	}

	for _, tbl := range phase7Tables {
		var cnt int
		if err := st.pool.QueryRow(ctx, `SELECT COUNT(*) FROM `+tbl+` WHERE website_id = $1`, site1.ID).Scan(&cnt); err != nil {
			t.Fatalf("count %s for site1 after reset: %v", tbl, err)
		}
		if cnt != 0 {
			t.Fatalf("expected 0 rows in %s for site1 after reset, got %d", tbl, cnt)
		}
	}

	// Verify site2 rows remain intact
	for _, tbl := range []string{"session_replays", "heatmap_events", "error_issues", "error_events", "error_rate_limits"} {
		var cnt int
		if err := st.pool.QueryRow(ctx, `SELECT COUNT(*) FROM `+tbl+` WHERE website_id = $1`, site2.ID).Scan(&cnt); err != nil {
			t.Fatalf("count %s for site2 after reset: %v", tbl, err)
		}
		if cnt == 0 {
			t.Fatalf("expected site2 rows in %s to remain after site1 reset, got 0", tbl)
		}
	}
}

func TestPostgresBoundedGzipAndUnmarshalReplayConfig(t *testing.T) {
	// 1. Gzip bomb exceeding MaxDecompressedReplayBytes is rejected with domain.ErrValidation.
	oversizedJSON := append([]byte(`["`), bytes.Repeat([]byte("a"), domain.MaxDecompressedReplayBytes+64)...)
	oversizedJSON = append(oversizedJSON, []byte(`"]`)...)
	compressedBomb := gzipBytes(t, oversizedJSON)

	if _, err := ensureGzippedJSON(compressedBomb); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("ensureGzippedJSON: expected ErrValidation for oversized gzip payload, got %v", err)
	}
	if _, err := decodeReplayChunkEvents(compressedBomb); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("decodeReplayChunkEvents: expected ErrValidation for oversized gzip payload, got %v", err)
	}

	// 2. unmarshalReplayConfig preserves explicit 0 while defaulting omitted fields to 1.0.
	defCfg, err := unmarshalReplayConfig([]byte(`{}`))
	if err != nil {
		t.Fatalf("unmarshalReplayConfig({}): %v", err)
	}
	if defCfg.SampleRate != 1.0 || defCfg.HeatmapSampleRate != 1.0 || !defCfg.ReplayEnabled || !defCfg.HeatmapEnabled {
		t.Fatalf("expected defaults for {}, got %+v", defCfg)
	}

	zeroCfg, err := unmarshalReplayConfig([]byte(`{"replayEnabled":true,"heatmapEnabled":true,"sampleRate":0,"heatmapSampleRate":0}`))
	if err != nil {
		t.Fatalf("unmarshalReplayConfig(explicit 0): %v", err)
	}
	if zeroCfg.SampleRate != 0 || zeroCfg.HeatmapSampleRate != 0 {
		t.Fatalf("expected explicit 0 sample rates preserved, got %+v", zeroCfg)
	}

	partialCfg, err := unmarshalReplayConfig([]byte(`{"replayEnabled":true,"sampleRate":0}`))
	if err != nil {
		t.Fatalf("unmarshalReplayConfig(partial): %v", err)
	}
	if partialCfg.SampleRate != 0 || partialCfg.HeatmapSampleRate != 1.0 {
		t.Fatalf("expected explicit sampleRate=0 and defaulted heatmapSampleRate=1.0, got %+v", partialCfg)
	}
}

func TestPostgresPhase7HardeningIsolationAndIndexes(t *testing.T) {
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

	// 1. Verify 0009_phase7_indexes.sql created all expected indexes.
	expectedIndexes := []string{
		"idx_website_events_website_visit",
		"idx_session_replays_session",
		"idx_saved_replays_session",
		"idx_saved_replays_user",
		"idx_heatmap_events_session",
		"idx_error_issues_resolved_by",
		"idx_error_events_session",
	}
	for _, idx := range expectedIndexes {
		var reg *string
		if err := st.pool.QueryRow(ctx, `SELECT to_regclass($1)::text`, idx).Scan(&reg); err != nil {
			t.Fatalf("check index %s failed: %v", idx, err)
		}
		if reg == nil || *reg != idx {
			t.Fatalf("expected index %s from 0009_phase7_indexes.sql, got %v", idx, reg)
		}
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	owner := domain.User{
		ID:          uuid.New(),
		OIDCIssuer:  "https://idp.example.com",
		OIDCSubject: "p7h-" + uuid.NewString()[:8],
		Username:    "p7h-" + uuid.NewString()[:8],
		Email:       "p7h@example.com",
		DisplayName: "Phase7 Hardening",
		Role:        domain.RoleAdmin,
		Locale:      "en-US",
		Theme:       "dark",
		IsActive:    true,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := st.CreateUser(ctx, owner); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	defer func() { _ = st.DeleteUser(ctx, owner.ID) }()

	siteA := domain.Website{ID: uuid.New(), Name: "SiteA", Domain: "a.example", UserID: &owner.ID, CreatedBy: owner.ID, CreatedAt: now, UpdatedAt: now}
	siteB := domain.Website{ID: uuid.New(), Name: "SiteB", Domain: "b.example", UserID: &owner.ID, CreatedBy: owner.ID, CreatedAt: now, UpdatedAt: now}
	if err := st.CreateWebsite(ctx, siteA); err != nil {
		t.Fatalf("CreateWebsite A: %v", err)
	}
	if err := st.CreateWebsite(ctx, siteB); err != nil {
		t.Fatalf("CreateWebsite B: %v", err)
	}

	sessA := uuid.New()
	visitA := uuid.New()
	sessB := uuid.New()
	visitB := uuid.New()

	// Seed Site B baseline replay to verify ResetWebsiteData(siteA) preserves Site B
	if err := st.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID: siteB.ID, VisitID: visitB, SessionID: sessB, ChunkIndex: 0, EventCount: 1,
		Events: []byte(`[{"type":2}]`), Browser: "firefox", OS: "macos", Device: "desktop", Country: "CA",
		StartedAt: now, EndedAt: now.Add(5 * time.Second), CreatedAt: now,
	}); err != nil {
		t.Fatalf("RecordReplayChunk B0: %v", err)
	}

	// Seed multi-chunk replay on Site A for M13 date-range edge cases & S10 isolation
	if err := st.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID: siteA.ID, VisitID: visitA, SessionID: sessA, ChunkIndex: 0, EventCount: 2,
		Events:  []byte(`[{"type":2},{"type":3}]`),
		Browser: "chrome", OS: "linux", Device: "desktop", Country: "US",
		StartedAt: now, EndedAt: now.Add(10 * time.Second), CreatedAt: now,
	}); err != nil {
		t.Fatalf("RecordReplayChunk A0: %v", err)
	}
	if err := st.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID: siteA.ID, VisitID: visitA, SessionID: sessA, ChunkIndex: 1, EventCount: 1,
		Events:  []byte(`[{"type":3}]`),
		Browser: "chrome", OS: "linux", Device: "desktop", Country: "US",
		StartedAt: now.Add(10 * time.Second), EndedAt: now.Add(30 * time.Second), CreatedAt: now.Add(30 * time.Second),
	}); err != nil {
		t.Fatalf("RecordReplayChunk A1: %v", err)
	}
	if _, err := st.SaveReplay(ctx, domain.SavedReplay{
		WebsiteID: siteA.ID, VisitID: visitA, UserID: &owner.ID, Name: "Site A Secret", Notes: "Private", CreatedAt: now,
	}); err != nil {
		t.Fatalf("SaveReplay A: %v", err)
	}

	// M13: Window ending between chunk 0 and chunk 1 must still return full visitA (chunkCount=2, eventCount=3)
	endMid := now.Add(15 * time.Second)
	resMid, err := st.ListReplays(ctx, domain.ReplayListQuery{WebsiteID: siteA.ID, EndAt: &endMid})
	if err != nil || resMid.Total != 1 || resMid.Data[0].ChunkCount != 2 || resMid.Data[0].EventCount != 3 {
		t.Fatalf("M13 EndAt multi-chunk query mismatch: res=%+v err=%v", resMid, err)
	}
	// M13: Window starting between chunk 0 and chunk 1 must exclude visitA (its MIN(started_at) is now < startMid)
	startMid := now.Add(5 * time.Second)
	resStartMid, err := st.ListReplays(ctx, domain.ReplayListQuery{WebsiteID: siteA.ID, StartAt: &startMid})
	if err != nil || resStartMid.Total != 0 {
		t.Fatalf("M13 StartAt multi-chunk query expected 0 results, got %+v err=%v", resStartMid, err)
	}

	// Seed heatmap and error issue on Site A
	hmA := uuid.New()
	if err := st.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{HeatmapID: hmA, WebsiteID: siteA.ID, SessionID: sessA, VisitID: visitA, EventType: domain.HeatmapEventClick, URLPath: "/secret-a", X: 10, Y: 10, ViewportW: 100, ViewportH: 100, CreatedAt: now},
	}); err != nil {
		t.Fatalf("RecordHeatmapEvents A: %v", err)
	}
	// Duplicate HeatmapID -> ErrConflict
	if err := st.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{HeatmapID: hmA, WebsiteID: siteA.ID, SessionID: sessA, VisitID: visitA, EventType: domain.HeatmapEventClick, URLPath: "/secret-a", X: 10, Y: 10, ViewportW: 100, ViewportH: 100, CreatedAt: now},
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate HeatmapID, got %v", err)
	}

	// M7: 1500-rune message (multi-byte UTF-8) inserts cleanly without SQLSTATE 22001 and deduplicates deterministically
	prefix500 := ""
	for i := 0; i < 495; i++ {
		prefix500 += "m"
	}
	prefix500 += "ééééé"
	issueA1, evA1, err := st.RecordErrorEvent(ctx, domain.ErrorEventInput{
		WebsiteID: siteA.ID,
		ErrorType: "RangeError",
		Message:   prefix500 + "tail-one-extra-runes-" + uuid.NewString(),
		SessionID: &sessA,
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("RecordErrorEvent 1500-rune #1 failed: %v", err)
	}
	issueA2, evA2, err := st.RecordErrorEvent(ctx, domain.ErrorEventInput{
		WebsiteID: siteA.ID,
		ErrorType: "RangeError",
		Message:   prefix500 + "tail-two-different-" + uuid.NewString(),
		SessionID: &sessA,
		CreatedAt: now.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("RecordErrorEvent 1500-rune #2 failed: %v", err)
	}
	if issueA1.ID != issueA2.ID || issueA1.Fingerprint != issueA2.Fingerprint || issueA2.Occurrences != 2 {
		t.Fatalf("expected 1500-rune messages to deduplicate deterministically: #1=%+v #2=%+v", issueA1, issueA2)
	}
	if evA1.Message != evA2.Message {
		t.Fatalf("expected truncated 500-rune messages to match: %q vs %q", evA1.Message, evA2.Message)
	}

	// M8: chunkIndex >= 512 rejected with ErrValidation
	if err := st.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID: siteA.ID, VisitID: visitA, SessionID: sessA, ChunkIndex: domain.MaxReplayChunkIndex + 1,
		EventCount: 1, Events: []byte(`[{"type":2}]`), StartedAt: now, EndedAt: now, CreatedAt: now,
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for chunkIndex >= 512, got %v", err)
	}

	// S2: Cross-website session_id attachment rejected with ErrValidation
	if err := st.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID: siteB.ID, VisitID: visitB, SessionID: sessA, ChunkIndex: 0,
		EventCount: 1, Events: []byte(`[{"type":2}]`), StartedAt: now, EndedAt: now, CreatedAt: now,
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation attaching siteA session to siteB replay, got %v", err)
	}
	if err := st.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{WebsiteID: siteB.ID, SessionID: sessA, VisitID: visitB, EventType: domain.HeatmapEventClick, URLPath: "/b", CreatedAt: now},
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation attaching siteA session to siteB heatmap, got %v", err)
	}
	if _, _, err := st.RecordErrorEvent(ctx, domain.ErrorEventInput{
		WebsiteID: siteB.ID, SessionID: &sessA, ErrorType: "Error", Message: "cross", CreatedAt: now,
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation attaching siteA session to siteB error, got %v", err)
	}
	if _, err := st.SaveReplay(ctx, domain.SavedReplay{
		WebsiteID: siteB.ID, VisitID: visitA, SessionID: sessA, Name: "Cross", CreatedAt: now,
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation attaching siteA session to siteB saved_replay, got %v", err)
	}

	// S10: Foreign-website isolation — Site B cannot read, update, or delete any of Site A's records.
	if bReplays, err := st.ListReplays(ctx, domain.ReplayListQuery{WebsiteID: siteB.ID}); err != nil || bReplays.Total != 1 || bReplays.Data[0].VisitID != visitB {
		t.Fatalf("siteB ListReplays leaked siteA data: res=%+v err=%v", bReplays, err)
	}
	if _, err := st.GetReplayByVisit(ctx, siteB.ID, visitA); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("siteB GetReplayByVisit(visitA): got %v, want ErrNotFound", err)
	}
	if err := st.DeleteReplayByVisit(ctx, siteB.ID, visitA); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("siteB DeleteReplayByVisit(visitA): got %v, want ErrNotFound", err)
	}
	if err := st.UnsaveReplay(ctx, siteB.ID, visitA); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("siteB UnsaveReplay(visitA): got %v, want ErrNotFound", err)
	}
	if bPages, err := st.ListHeatmapPages(ctx, siteB.ID, now.Add(-time.Hour), now.Add(time.Hour), "", 10); err != nil || len(bPages) != 0 {
		t.Fatalf("siteB ListHeatmapPages leaked siteA data: pages=%+v err=%v", bPages, err)
	}
	if bSum, err := st.GetHeatmapSummary(ctx, siteB.ID, "/secret-a", now.Add(-time.Hour), now.Add(time.Hour), ""); err != nil || bSum.TotalClicks != 0 || bSum.TotalScrolls != 0 {
		t.Fatalf("siteB GetHeatmapSummary leaked siteA data: sum=%+v err=%v", bSum, err)
	}
	if bIssues, err := st.ListErrorIssues(ctx, domain.ErrorListQuery{WebsiteID: siteB.ID}); err != nil || bIssues.Total != 0 {
		t.Fatalf("siteB ListErrorIssues leaked siteA data: res=%+v err=%v", bIssues, err)
	}
	if _, err := st.GetErrorIssue(ctx, siteB.ID, issueA1.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("siteB GetErrorIssue(issueA1): got %v, want ErrNotFound", err)
	}
	if bEvs, bTot, err := st.ListErrorEventsByIssue(ctx, siteB.ID, issueA1.ID, 1, 10); err != nil || bTot != 0 || len(bEvs) != 0 {
		t.Fatalf("siteB ListErrorEventsByIssue(issueA1) leaked data: total=%d len=%d err=%v", bTot, len(bEvs), err)
	}
	if _, err := st.UpdateErrorIssueStatus(ctx, siteB.ID, issueA1.ID, domain.ErrorStatusResolved, &owner.ID, now); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("siteB UpdateErrorIssueStatus(issueA1): got %v, want ErrNotFound", err)
	}
	if err := st.DeleteErrorIssue(ctx, siteB.ID, issueA1.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("siteB DeleteErrorIssue(issueA1): got %v, want ErrNotFound", err)
	}
	if bStats, err := st.GetErrorStats(ctx, siteB.ID, now.Add(-time.Hour), now.Add(time.Hour)); err != nil || bStats.TotalIssues != 0 || bStats.TotalEvents != 0 {
		t.Fatalf("siteB GetErrorStats leaked siteA data: stats=%+v err=%v", bStats, err)
	}
	if bSeries, err := st.GetErrorSeries(ctx, siteB.ID, &issueA1.ID, now.Add(-time.Hour), now.Add(time.Hour), "UTC", "hour"); err != nil || len(bSeries) != 0 {
		t.Fatalf("siteB GetErrorSeries(issueA1) leaked siteA data: series=%+v err=%v", bSeries, err)
	}

	// Verify Site A data is still completely intact after Site B's cross-tenant attempts, then ResetWebsiteData cleans Site A.
	if _, err := st.GetReplayByVisit(ctx, siteA.ID, visitA); err != nil {
		t.Fatalf("siteA replay unexpectedly affected by siteB: %v", err)
	}
	if _, err := st.GetErrorIssue(ctx, siteA.ID, issueA1.ID); err != nil {
		t.Fatalf("siteA error issue unexpectedly affected by siteB: %v", err)
	}
	if err := st.ResetWebsiteData(ctx, siteA.ID, now.Add(time.Minute)); err != nil {
		t.Fatalf("ResetWebsiteData(siteA): %v", err)
	}
	if _, err := st.GetReplayByVisit(ctx, siteA.ID, visitA); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for siteA replay after reset, got %v", err)
	}

	// PruneExpiredPhase7Data on real PostgreSQL: keeps saved replays and fresh rows, deletes expired ones.
	oldTime := now.Add(-100 * 24 * time.Hour)
	freshTime := now.Add(-1 * time.Hour)
	futureEndedTime := now.Add(365 * 24 * time.Hour)
	oldSess, freshSess := uuid.New(), uuid.New()
	oldVisit, spoofedEndedVisit, savedVisit, freshVisit := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	for _, ch := range []domain.ReplayChunkInput{
		{WebsiteID: siteB.ID, SessionID: oldSess, VisitID: oldVisit, ChunkIndex: 0, EventCount: 1, Events: []byte(`[{"type":2}]`), StartedAt: oldTime, EndedAt: oldTime, CreatedAt: oldTime},
		{WebsiteID: siteB.ID, SessionID: oldSess, VisitID: spoofedEndedVisit, ChunkIndex: 0, EventCount: 1, Events: []byte(`[{"type":2}]`), StartedAt: oldTime, EndedAt: futureEndedTime, CreatedAt: oldTime},
		{WebsiteID: siteB.ID, SessionID: oldSess, VisitID: savedVisit, ChunkIndex: 0, EventCount: 1, Events: []byte(`[{"type":2}]`), StartedAt: oldTime, EndedAt: oldTime, CreatedAt: oldTime},
		{WebsiteID: siteB.ID, SessionID: freshSess, VisitID: freshVisit, ChunkIndex: 0, EventCount: 1, Events: []byte(`[{"type":2}]`), StartedAt: freshTime, EndedAt: freshTime, CreatedAt: freshTime},
	} {
		if err := st.RecordReplayChunk(ctx, ch); err != nil {
			t.Fatalf("RecordReplayChunk(prune) failed: %v", err)
		}
	}
	if _, err := st.SaveReplay(ctx, domain.SavedReplay{WebsiteID: siteB.ID, VisitID: savedVisit, SessionID: oldSess, Name: "Retain"}); err != nil {
		t.Fatalf("SaveReplay(prune) failed: %v", err)
	}
	if err := st.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{WebsiteID: siteB.ID, SessionID: oldSess, VisitID: oldVisit, URLPath: "/old", EventType: 1, X: 10, Y: 10, CreatedAt: oldTime},
		{WebsiteID: siteB.ID, SessionID: freshSess, VisitID: freshVisit, URLPath: "/fresh", EventType: 1, X: 10, Y: 10, CreatedAt: freshTime},
	}); err != nil {
		t.Fatalf("RecordHeatmapEvents(prune) failed: %v", err)
	}
	oldIssue, _, err := st.RecordErrorEvent(ctx, domain.ErrorEventInput{
		WebsiteID: siteB.ID, ErrorType: "OldPGError", Message: "old", CreatedAt: oldTime,
	})
	if err != nil {
		t.Fatalf("RecordErrorEvent(old) failed: %v", err)
	}
	freshIssue, _, err := st.RecordErrorEvent(ctx, domain.ErrorEventInput{
		WebsiteID: siteB.ID, ErrorType: "FreshPGError", Message: "fresh", CreatedAt: freshTime,
	})
	if err != nil {
		t.Fatalf("RecordErrorEvent(fresh) failed: %v", err)
	}
	if _, _, err := st.AcquireErrorRateQuota(ctx, siteB.ID, oldTime.Truncate(time.Minute), 10); err != nil {
		t.Fatalf("AcquireErrorRateQuota(old) failed: %v", err)
	}

	pruned, err := st.PruneExpiredPhase7Data(ctx, now.Add(-90*24*time.Hour))
	if err != nil || pruned < 6 {
		t.Fatalf("PruneExpiredPhase7Data = (%d, %v), want >= 6", pruned, err)
	}
	if _, err := st.GetReplayByVisit(ctx, siteB.ID, oldVisit); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected expired unsaved replay pruned, got %v", err)
	}
	if _, err := st.GetReplayByVisit(ctx, siteB.ID, spoofedEndedVisit); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected expired CreatedAt replay with future EndedAt pruned, got %v", err)
	}
	if _, err := st.GetReplayByVisit(ctx, siteB.ID, savedVisit); err != nil {
		t.Fatalf("expected saved replay kept, got %v", err)
	}
	if _, err := st.GetReplayByVisit(ctx, siteB.ID, freshVisit); err != nil {
		t.Fatalf("expected fresh replay kept, got %v", err)
	}
	if _, err := st.GetErrorIssue(ctx, siteB.ID, oldIssue.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected empty expired error issue pruned, got %v", err)
	}
	if _, err := st.GetErrorIssue(ctx, siteB.ID, freshIssue.ID); err != nil {
		t.Fatalf("expected fresh error issue kept, got %v", err)
	}
}
