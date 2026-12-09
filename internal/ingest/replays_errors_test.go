package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/detect"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
	"github.com/google/uuid"
)

func newPhase7TestSetup(t *testing.T, cfg config.Config) (*http.ServeMux, *Ingestor, *service.Service, *spyStore, domain.Principal, domain.Website) {
	t.Helper()
	st := newSpyStore()
	svc := service.New(st, cfg)

	det, err := detect.New(cfg)
	if err != nil {
		t.Fatalf("detect.New: %v", err)
	}
	t.Cleanup(func() { _ = det.Close() })

	ing := NewIngestor(st, st, det, cfg)
	ing.SetPhase7Service(svc)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = ing.Close(ctx)
	})

	h := NewHandler(ing)
	mux := http.NewServeMux()
	Register(mux, h, cfg)

	now := time.Now().UTC()
	owner := domain.User{
		ID:          uuid.New(),
		OIDCIssuer:  "https://id.example.com",
		OIDCSubject: "sub-p7-owner",
		Username:    "p7owner",
		Email:       "owner@example.com",
		Role:        domain.RoleAdmin,
		IsActive:    true,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := st.CreateUser(context.Background(), owner); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := domain.Principal{User: owner, AuthMethod: domain.AuthSession}
	site := seedTestWebsite(t, st, "app.example.com")
	if _, err := svc.UpdateWebsiteRecorderConfig(context.Background(), principal, site.ID, true, domain.DefaultReplayConfig()); err != nil {
		t.Fatalf("UpdateWebsiteRecorderConfig: %v", err)
	}

	return mux, ing, svc, st, principal, site
}

func mintCacheTokenForSite(t *testing.T, ing *Ingestor, websiteID, sessionID, visitID uuid.UUID) string {
	t.Helper()
	tok, err := SignCacheToken(CacheClaims{
		WebsiteID: websiteID.String(),
		SessionID: sessionID.String(),
		VisitID:   visitID.String(),
		IAT:       time.Now().UTC().Unix(),
		Type:      cacheTokenType,
	}, ing.secretKey)
	if err != nil {
		t.Fatalf("SignCacheToken: %v", err)
	}
	return tok
}

func TestRecordEndpointValidationAuthWorkerPoolAndLeaks(t *testing.T) {
	// Measure baseline goroutines after stabilizing.
	runtime.GC()
	baselineGoroutines := runtime.NumGoroutine()

	cfg := config.Config{
		AppSecret:       "phase7-ingest-secret-1234567890",
		RecordWorkers:   2,
		RecordQueueSize: 16,
		TrustedProxies:  []string{"203.0.113.0/24"},
	}
	st := newSpyStore()
	svc := service.New(st, cfg)
	det, err := detect.New(cfg)
	if err != nil {
		t.Fatalf("detect.New: %v", err)
	}
	defer func() { _ = det.Close() }()

	ing := NewIngestor(st, st, det, cfg)
	ing.SetPhase7Service(svc)
	h := NewHandler(ing)
	mux := http.NewServeMux()
	Register(mux, h, cfg)

	now := time.Now().UTC()
	owner := domain.User{
		ID:          uuid.New(),
		OIDCIssuer:  "https://id.example.com",
		OIDCSubject: "sub-rec-owner",
		Username:    "recowner",
		Email:       "rec@example.com",
		Role:        domain.RoleAdmin,
		IsActive:    true,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := st.CreateUser(context.Background(), owner); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := domain.Principal{User: owner, AuthMethod: domain.AuthSession}
	site := seedTestWebsite(t, st, "rec.example.com")
	otherSite := seedTestWebsite(t, st, "other.example.com")

	if _, err := svc.UpdateWebsiteRecorderConfig(context.Background(), principal, site.ID, true, domain.DefaultReplayConfig()); err != nil {
		t.Fatalf("UpdateWebsiteRecorderConfig: %v", err)
	}

	sessionID := uuid.New()
	visitID := uuid.New()
	tok := mintCacheTokenForSite(t, ing, site.ID, sessionID, visitID)
	otherTok := mintCacheTokenForSite(t, ing, otherSite.ID, sessionID, visitID)
	ua := "Mozilla/5.0 (X11; Linux x86_64) Chrome/130.0.0.0 Safari/537.36"

	// 1. OPTIONS /api/record CORS preflight
	optReq := httptest.NewRequest(http.MethodOptions, "/api/record", nil)
	optRec := httptest.NewRecorder()
	mux.ServeHTTP(optRec, optReq)
	if optRec.Code != http.StatusNoContent || optRec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("unexpected OPTIONS /api/record: code=%d allow-origin=%q", optRec.Code, optRec.Header().Get("Access-Control-Allow-Origin"))
	}

	// 2. 413 Payload Too Large over 1,000,000 bytes
	oversized := bytes.Repeat([]byte("a"), 1_000_001)
	req413 := httptest.NewRequest(http.MethodPost, "/api/record", bytes.NewReader(oversized))
	req413.RemoteAddr = "203.0.113.10:1234"
	req413.Header.Set("User-Agent", ua)
	req413.Header.Set("x-fathom-cache", tok)
	rec413 := httptest.NewRecorder()
	mux.ServeHTTP(rec413, req413)
	if rec413.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for >1MB body, got %d %s", rec413.Code, rec413.Body.String())
	}

	// 3. 401 when x-fathom-cache missing or invalid
	validBody, _ := json.Marshal(map[string]any{
		"websiteId":  site.ID.String(),
		"chunkIndex": 0,
		"events":     []map[string]any{{"type": "snapshot", "timestamp": now.UnixMilli()}},
	})
	for _, badTok := range []string{"", "not.a.jwt", "a.b.c"} {
		req401 := httptest.NewRequest(http.MethodPost, "/api/record", bytes.NewReader(validBody))
		req401.RemoteAddr = "203.0.113.10:1234"
		req401.Header.Set("User-Agent", ua)
		if badTok != "" {
			req401.Header.Set("x-fathom-cache", badTok)
		}
		rec401 := httptest.NewRecorder()
		mux.ServeHTTP(rec401, req401)
		if rec401.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for token %q, got %d %s", badTok, rec401.Code, rec401.Body.String())
		}
	}

	// 4. 403 when token WebsiteID != payload websiteId
	req403 := httptest.NewRequest(http.MethodPost, "/api/record", bytes.NewReader(validBody))
	req403.RemoteAddr = "203.0.113.10:1234"
	req403.Header.Set("User-Agent", ua)
	req403.Header.Set("x-fathom-cache", otherTok)
	rec403 := httptest.NewRecorder()
	mux.ServeHTTP(rec403, req403)
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched website token, got %d %s", rec403.Code, rec403.Body.String())
	}

	// 5. 400 validation: >200 replay events, >200 heatmap events, both empty, negative chunkIndex
	tooManyEvents := make([]map[string]any, 201)
	for i := range tooManyEvents {
		tooManyEvents[i] = map[string]any{"type": "click", "x": i}
	}
	tooManyHeatmaps := make([]map[string]any, 201)
	for i := range tooManyHeatmaps {
		tooManyHeatmaps[i] = map[string]any{"eventType": 1, "urlPath": "/", "x": i, "y": 10, "viewportW": 1000, "viewportH": 800}
	}
	badPayloads := []map[string]any{
		{"websiteId": site.ID.String(), "chunkIndex": 0, "events": tooManyEvents},
		{"websiteId": site.ID.String(), "chunkIndex": 0, "heatmaps": tooManyHeatmaps},
		{"websiteId": site.ID.String(), "chunkIndex": 0, "events": []any{}, "heatmaps": []any{}},
		{"websiteId": site.ID.String(), "chunkIndex": -1, "events": []map[string]any{{"type": "click"}}},
		{"websiteId": site.ID.String(), "chunkIndex": 512, "events": []map[string]any{{"type": "click"}}},
		{"websiteId": site.ID.String(), "chunkIndex": 999, "events": []map[string]any{{"type": "click"}}},
	}
	for idx, p := range badPayloads {
		b, _ := json.Marshal(p)
		req400 := httptest.NewRequest(http.MethodPost, "/api/record", bytes.NewReader(b))
		req400.RemoteAddr = "203.0.113.10:1234"
		req400.Header.Set("User-Agent", ua)
		req400.Header.Set("x-fathom-cache", tok)
		rec400 := httptest.NewRecorder()
		mux.ServeHTTP(rec400, req400)
		if rec400.Code != http.StatusBadRequest {
			t.Fatalf("case %d: expected 400, got %d %s", idx, rec400.Code, rec400.Body.String())
		}
	}

	// 6. Bot UA is short-circuited
	botReq := httptest.NewRequest(http.MethodPost, "/api/record", bytes.NewReader(validBody))
	botReq.RemoteAddr = "203.0.113.10:1234"
	botReq.Header.Set("User-Agent", "Googlebot/2.1 (+http://www.google.com/bot.html)")
	botReq.Header.Set("x-fathom-cache", tok)
	botRec := httptest.NewRecorder()
	mux.ServeHTTP(botRec, botReq)
	if botRec.Code != http.StatusOK || !strings.Contains(botRec.Body.String(), `"beep":"boop"`) {
		t.Fatalf("expected bot beep/boop, got %d %s", botRec.Code, botRec.Body.String())
	}

	// 7. Disabled recorder returns 200 dropped:disabled without persisting
	disabledBody, _ := json.Marshal(map[string]any{
		"websiteId":  otherSite.ID.String(),
		"chunkIndex": 0,
		"events":     []map[string]any{{"type": "snapshot"}},
	})
	disReq := httptest.NewRequest(http.MethodPost, "/api/record", bytes.NewReader(disabledBody))
	disReq.RemoteAddr = "203.0.113.10:1234"
	disReq.Header.Set("User-Agent", ua)
	disReq.Header.Set("x-fathom-cache", otherTok)
	disRec := httptest.NewRecorder()
	mux.ServeHTTP(disRec, disReq)
	if disRec.Code != http.StatusOK || !strings.Contains(disRec.Body.String(), `"disabled"`) {
		t.Fatalf("expected dropped:disabled, got %d %s", disRec.Code, disRec.Body.String())
	}

	// 8. Valid replay + heatmap payload is gzipped & persisted via worker pool
	fullBody, _ := json.Marshal(map[string]any{
		"websiteId":  site.ID.String(),
		"chunkIndex": 0,
		"startedAt":  now.Add(-5 * time.Second).Format(time.RFC3339),
		"endedAt":    now.Format(time.RFC3339),
		"events": []map[string]any{
			{"type": "snapshot", "url": "/pricing", "timestamp": now.Add(-5 * time.Second).UnixMilli()},
			{"type": "click", "url": "/pricing", "x": 120, "y": 240, "timestamp": now.UnixMilli()},
		},
		"heatmaps": []map[string]any{
			{"type": "click", "eventType": 1, "urlPath": "/pricing", "x": 120, "y": 240, "viewportW": 1200, "viewportH": 800, "selector": "button.cta"},
			{"type": "scroll", "eventType": 2, "urlPath": "/pricing", "viewportW": 1200, "viewportH": 800, "scrollPct": 75},
		},
	})
	okReq := httptest.NewRequest(http.MethodPost, "/api/record", bytes.NewReader(fullBody))
	okReq.RemoteAddr = "203.0.113.10:1234"
	okReq.Header.Set("User-Agent", ua)
	okReq.Header.Set("CF-IPCountry", "US")
	okReq.Header.Set("x-fathom-cache", tok)
	okRec := httptest.NewRecorder()
	mux.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid /api/record, got %d %s", okRec.Code, okRec.Body.String())
	}

	flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer flushCancel()
	if err := ing.Flush(flushCtx); err != nil {
		t.Fatalf("ing.Flush: %v", err)
	}

	detail, err := svc.GetReplay(context.Background(), principal, site.ID, visitID)
	if err != nil {
		t.Fatalf("GetReplay: %v", err)
	}
	if detail.Summary.EventCount != 2 || len(detail.Events) != 2 || detail.Summary.Device != "desktop" {
		t.Fatalf("unexpected persisted replay detail: %+v (events=%d)", detail.Summary, len(detail.Events))
	}

	// Replay-only chunk on a fresh session populates Browser, OS, Device, and Country on session seed
	replayOnlySess := uuid.New()
	replayOnlyVisit := uuid.New()
	replayOnlyTok := mintCacheTokenForSite(t, ing, site.ID, replayOnlySess, replayOnlyVisit)
	replayOnlyBody, _ := json.Marshal(map[string]any{
		"websiteId":  site.ID.String(),
		"chunkIndex": 0,
		"events":     []map[string]any{{"type": "snapshot", "url": "/home"}},
	})
	roReq := httptest.NewRequest(http.MethodPost, "/api/record", bytes.NewReader(replayOnlyBody))
	roReq.RemoteAddr = "203.0.113.10:1234"
	roReq.Header.Set("User-Agent", ua)
	roReq.Header.Set("CF-IPCountry", "US")
	roReq.Header.Set("x-fathom-cache", replayOnlyTok)
	roRec := httptest.NewRecorder()
	mux.ServeHTTP(roRec, roReq)
	if roRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on replay-only /api/record, got %d %s", roRec.Code, roRec.Body.String())
	}
	if err := ing.WaitIdle(flushCtx); err != nil {
		t.Fatalf("ing.WaitIdle: %v", err)
	}
	roDetail, err := svc.GetReplay(context.Background(), principal, site.ID, replayOnlyVisit)
	if err != nil {
		t.Fatalf("GetReplay(replayOnly): %v", err)
	}
	if roDetail.Summary.Country != "US" || roDetail.Summary.Browser == "" || roDetail.Summary.OS == "" {
		t.Fatalf("expected session metadata from replay-only chunk, got %+v", roDetail.Summary)
	}

	hm, err := svc.GetHeatmapSummary(context.Background(), principal, site.ID, "/pricing", now.Add(-time.Hour), now.Add(time.Hour), "")
	if err != nil {
		t.Fatalf("GetHeatmapSummary: %v", err)
	}
	if hm.TotalClicks != 1 || hm.TotalScrolls != 1 {
		t.Fatalf("unexpected heatmap summary: %+v", hm)
	}

	// 9. Close & Wait must leak zero goroutines under -race
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer closeCancel()
	if err := ing.Close(closeCtx); err != nil {
		t.Fatalf("ing.Close: %v", err)
	}
	ing.Wait()

	// Enqueue after close must fail cleanly (pool closed -> 503 on HTTP)
	postCloseReq := httptest.NewRequest(http.MethodPost, "/api/record", bytes.NewReader(validBody))
	postCloseReq.RemoteAddr = "203.0.113.10:1234"
	postCloseReq.Header.Set("User-Agent", ua)
	postCloseReq.Header.Set("x-fathom-cache", tok)
	postCloseRec := httptest.NewRecorder()
	mux.ServeHTTP(postCloseRec, postCloseReq)
	if postCloseRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when pool closed, got %d %s", postCloseRec.Code, postCloseRec.Body.String())
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		runtime.Gosched()
		if runtime.NumGoroutine() <= baselineGoroutines {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > baselineGoroutines {
		t.Fatalf("goroutine leak detected: before=%d after=%d", baselineGoroutines, got)
	}
}

func TestRecordWorkerPoolQueueFullReturns503(t *testing.T) {
	gate := make(chan struct{})
	pool := NewRecordWorkerPool(1, 1, func(ctx context.Context, chunk domain.ReplayChunkInput) error {
		<-gate
		return nil
	})
	defer func() {
		close(gate)
		pool.Wait()
	}()

	chunk := domain.ReplayChunkInput{
		WebsiteID: uuid.New(),
		VisitID:   uuid.New(),
		SessionID: uuid.New(),
		Events:    []byte(`[{"type":"snapshot"}]`),
	}
	// First item picked up by the single worker (or sits in queue); second fills queue of size 1; third must return ErrRecordQueueFull.
	var fullErr error
	for i := 0; i < 5; i++ {
		if err := pool.Enqueue(chunk); err != nil {
			fullErr = err
			break
		}
	}
	if fullErr != ErrRecordQueueFull {
		t.Fatalf("expected ErrRecordQueueFull, got %v", fullErr)
	}
}

func TestSendErrorIngestPIIScrubBodyLimitAndRateLimit(t *testing.T) {
	cfg := config.Config{
		AppSecret:       "phase7-error-secret-1234567890",
		ErrorsPerMinute: 2,
		RecordWorkers:   2,
		RecordQueueSize: 16,
		TrustedProxies:  []string{"198.51.100.0/24"},
	}
	mux, _, svc, _, principal, site := newPhase7TestSetup(t, cfg)
	ua := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/130.0.0.0 Safari/537.36"

	// 1. 413 Payload Too Large when type:"error" exceeds 48,000 bytes (even though < 64 KiB)
	bigPayload, _ := json.Marshal(map[string]any{
		"type": "error",
		"payload": map[string]any{
			"website": site.ID.String(),
			"message": strings.Repeat("x", 49_000),
		},
	})
	if len(bigPayload) <= 48_000 || len(bigPayload) >= 64<<10 {
		t.Fatalf("test setup error: expected 48000 < len < 65536, got %d", len(bigPayload))
	}
	req413 := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(bigPayload))
	req413.RemoteAddr = "198.51.100.20:4321"
	req413.Header.Set("User-Agent", ua)
	rec413 := httptest.NewRecorder()
	mux.ServeHTTP(rec413, req413)
	if rec413.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for >48000 error body, got %d %s", rec413.Code, rec413.Body.String())
	}

	// 2. Valid error with PII gets scrubbed, deduplicated, and returns 200 {ok:true, issueId:...}
	errPayload, _ := json.Marshal(map[string]any{
		"type": "error",
		"payload": map[string]any{
			"website":     site.ID.String(),
			"url":         "https://app.example.com/checkout?token=secret123",
			"errorType":   "TypeError",
			"message":     "Auth failed for alice@corp.example.com with Bearer supersecret_tok_999",
			"stack":       "TypeError: fail\n    at submit (https://app.example.com/app.js?password=pw123:12:4)",
			"environment": "production",
			"release":     "v1.2.3",
		},
	})
	req1 := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(errPayload))
	req1.RemoteAddr = "198.51.100.20:4321"
	req1.Header.Set("User-Agent", ua)
	req1.Header.Set("CF-IPCountry", "CA")
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 on error #1, got %d %s", rec1.Code, rec1.Body.String())
	}
	var resp1 struct {
		OK      bool   `json:"ok"`
		IssueID string `json:"issueId"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &resp1); err != nil || !resp1.OK || resp1.IssueID == "" {
		t.Fatalf("unexpected error response #1: %s", rec1.Body.String())
	}
	issueUUID, err := uuid.Parse(resp1.IssueID)
	if err != nil {
		t.Fatalf("invalid issueId %q: %v", resp1.IssueID, err)
	}

	issue, err := svc.GetErrorIssue(context.Background(), principal, site.ID, issueUUID)
	if err != nil {
		t.Fatalf("GetErrorIssue: %v", err)
	}
	if strings.Contains(issue.Message, "alice@corp.example.com") || strings.Contains(issue.Message, "supersecret_tok_999") {
		t.Fatalf("expected PII scrubbed from issue message, got %q", issue.Message)
	}
	if !strings.Contains(issue.Message, "[email]") || !strings.Contains(issue.Message, "Bearer [secret]") {
		t.Fatalf("expected scrubbed markers in issue message, got %q", issue.Message)
	}
	events, total, err := svc.ListErrorEvents(context.Background(), principal, site.ID, issueUUID, 1, 10)
	if err != nil || total != 1 || len(events) != 1 {
		t.Fatalf("ListErrorEvents: total=%d len=%d err=%v", total, len(events), err)
	}
	if events[0].Country != "CA" || events[0].URLPath != "/checkout" || events[0].SessionID == nil {
		t.Fatalf("unexpected stored error event metadata: %+v", events[0])
	}

	// 3. Second error within quota succeeds (limit=2), third returns 429 Retry-After: 60
	req2 := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(errPayload))
	req2.RemoteAddr = "198.51.100.20:4321"
	req2.Header.Set("User-Agent", ua)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 on error #2, got %d %s", rec2.Code, rec2.Body.String())
	}

	req3 := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(errPayload))
	req3.RemoteAddr = "198.51.100.20:4321"
	req3.Header.Set("User-Agent", ua)
	rec3 := httptest.NewRecorder()
	mux.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on error #3 (rate limit), got %d %s", rec3.Code, rec3.Body.String())
	}
	if ra := rec3.Header().Get("Retry-After"); ra != "60" {
		t.Fatalf("expected Retry-After: 60, got %q", ra)
	}
}

type spyPhase7ErrorGate struct {
	ingestCalls int
}

func (s *spyPhase7ErrorGate) GetRecorderPublicConfig(context.Context, uuid.UUID) (domain.RecorderPublicConfig, error) {
	cfg := domain.DefaultReplayConfig()
	return domain.RecorderPublicConfig{
		Enabled:           true,
		ReplayEnabled:     cfg.ReplayEnabled,
		HeatmapEnabled:    cfg.HeatmapEnabled,
		SampleRate:        cfg.SampleRate,
		HeatmapSampleRate: cfg.HeatmapSampleRate,
		MaskLevel:         cfg.MaskLevel,
		MaxDuration:       cfg.MaxDuration,
		BlockSelector:     cfg.BlockSelector,
	}, nil
}

func (s *spyPhase7ErrorGate) RecordReplayChunk(context.Context, domain.ReplayChunkInput) error {
	return nil
}

func (s *spyPhase7ErrorGate) RecordHeatmapEvents(context.Context, []domain.HeatmapEventInput) error {
	return nil
}

func (s *spyPhase7ErrorGate) IngestError(context.Context, service.RawErrorInput) (domain.ErrorIssue, domain.ErrorEvent, error) {
	s.ingestCalls++
	return domain.ErrorIssue{ID: uuid.New()}, domain.ErrorEvent{}, nil
}

func TestBatchErrorItemSizeCapRejectsOversizedBeforeScrubbing(t *testing.T) {
	cfg := config.Config{
		AppSecret:       "phase7-batch-secret-1234567890",
		ErrorsPerMinute: 100,
		RecordWorkers:   1,
		RecordQueueSize: 8,
	}
	st := newSpyStore()
	det, err := detect.New(cfg)
	if err != nil {
		t.Fatalf("detect.New: %v", err)
	}
	defer func() { _ = det.Close() }()

	ing := NewIngestor(st, st, det, cfg)
	gate := &spyPhase7ErrorGate{}
	ing.SetPhase7Service(gate)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = ing.Close(ctx)
	}()

	h := NewHandler(ing)
	mux := http.NewServeMux()
	Register(mux, h, cfg)

	site := seedTestWebsite(t, st, "batch-err.example.com")
	ua := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/130.0.0.0 Safari/537.36"

	// Oversized error item (>48,000 bytes) in /api/batch must be rejected with 413 without calling IngestError.
	batchBody, _ := json.Marshal([]map[string]any{
		{
			"type": "event",
			"payload": map[string]any{
				"website":  site.ID.String(),
				"hostname": "batch-err.example.com",
				"url":      "/",
			},
		},
		{
			"type": "error",
			"payload": map[string]any{
				"website": site.ID.String(),
				"message": strings.Repeat("x", 48_500),
			},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/batch", bytes.NewReader(batchBody))
	req.RemoteAddr = "198.51.100.21:1234"
	req.Header.Set("User-Agent", ua)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized error item in /api/batch, got %d %s", rec.Code, rec.Body.String())
	}
	if gate.ingestCalls != 0 {
		t.Fatalf("expected IngestError not to be called for oversized batch error item, got %d calls", gate.ingestCalls)
	}

	// Direct ProcessBatch call with oversized error item also rejects item cleanly without calling IngestError.
	directResp, err := ing.ProcessBatch(context.Background(), nil, "198.51.100.21", ua, nil, []CollectRequest{
		{
			Type: "error",
			Payload: CollectPayload{
				Website: site.ID.String(),
				Message: strings.Repeat("y", 49_000),
			},
		},
		{
			Type: "event",
			Payload: CollectPayload{
				Website:  site.ID.String(),
				Hostname: "batch-err.example.com",
				URL:      "/ok",
			},
		},
	})
	if err != nil {
		t.Fatalf("ProcessBatch returned unexpected error: %v", err)
	}
	if directResp.Errors != 1 || directResp.Processed != 1 {
		t.Fatalf("expected 1 error and 1 processed item, got %+v", directResp)
	}
	if gate.ingestCalls != 0 {
		t.Fatalf("expected IngestError not to be called in direct ProcessBatch, got %d calls", gate.ingestCalls)
	}
	if err != nil && !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRecordWorkerPoolPreGzipQueuedBytesAndPanicRecovery(t *testing.T) {
	// 1. Pre-enqueue gzip compression & queuedBytes budget enforcement
	gate := make(chan struct{})
	var persisted [][]byte
	pool := NewRecordWorkerPool(1, 64, func(ctx context.Context, chunk domain.ReplayChunkInput) error {
		<-gate
		persisted = append(persisted, chunk.Events)
		return nil
	})
	pool.maxQueuedBytes = 256

	// Highly compressible 4 KiB payload shrinks far below 256 bytes once pre-gzipped.
	compressible := []byte(`[{"type":"mutation","text":"` + strings.Repeat("a", 4096) + `"}]`)
	chunk1 := domain.ReplayChunkInput{
		WebsiteID: uuid.New(),
		VisitID:   uuid.New(),
		SessionID: uuid.New(),
		Events:    compressible,
	}
	if err := pool.Enqueue(chunk1); err != nil {
		t.Fatalf("Enqueue compressible chunk1 failed: %v", err)
	}

	// Wait briefly until the worker picks up chunk1 (blocking on gate) so queue is empty,
	// then enqueue chunks into the buffered channel and verify queuedBytes tracks compressed sizes.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && pool.queuedBytes.Load() != 0 {
		time.Sleep(time.Millisecond)
	}
	if got := pool.queuedBytes.Load(); got != 0 {
		t.Fatalf("expected queuedBytes=0 after worker dequeued chunk1, got %d", got)
	}

	// Enqueue an item while worker is blocked so it sits in p.queue.
	if err := pool.Enqueue(chunk1); err != nil {
		t.Fatalf("Enqueue queued chunk2 failed: %v", err)
	}
	queuedCompressed := pool.queuedBytes.Load()
	if queuedCompressed <= 0 || queuedCompressed >= int64(len(compressible)) {
		t.Fatalf("expected pre-gzipped queuedBytes between 1 and %d, got %d", len(compressible)-1, queuedCompressed)
	}

	// An incompressible 512-byte chunk cannot fit in the remaining 256-byte budget and returns ErrRecordQueueFull.
	incompressible := make([]byte, 512)
	for i := range incompressible {
		incompressible[i] = byte((i*73 + 19) % 251)
	}
	bigChunk := domain.ReplayChunkInput{
		WebsiteID: uuid.New(),
		VisitID:   uuid.New(),
		SessionID: uuid.New(),
		Events:    incompressible,
	}
	if err := pool.Enqueue(bigChunk); !errors.Is(err, ErrRecordQueueFull) {
		t.Fatalf("expected ErrRecordQueueFull when queuedBytes budget exceeded, got %v", err)
	}
	if pool.queuedBytes.Load() != queuedCompressed {
		t.Fatalf("failed Enqueue must not leak queuedBytes: got %d want %d", pool.queuedBytes.Load(), queuedCompressed)
	}

	close(gate)
	flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer flushCancel()
	if err := pool.Flush(flushCtx); err != nil {
		t.Fatalf("pool.Flush: %v", err)
	}
	if pool.queuedBytes.Load() != 0 {
		t.Fatalf("expected queuedBytes=0 after Flush, got %d", pool.queuedBytes.Load())
	}
	if len(persisted) != 2 || len(persisted[0]) < 2 || persisted[0][0] != 0x1f || persisted[0][1] != 0x8b {
		t.Fatalf("expected 2 gzipped persisted chunks, got len=%d", len(persisted))
	}
	pool.Wait()

	// 2. Worker panic recovery: panicking job does not crash process or stall Flush, and worker stays alive.
	var calls atomic.Int32
	var okPersisted atomic.Int32
	panicPool := NewRecordWorkerPool(1, 8, func(ctx context.Context, chunk domain.ReplayChunkInput) error {
		n := calls.Add(1)
		if n == 1 {
			panic("simulated persist panic")
		}
		okPersisted.Add(1)
		return nil
	})
	defer panicPool.Wait()

	if err := panicPool.Enqueue(domain.ReplayChunkInput{WebsiteID: uuid.New(), VisitID: uuid.New(), SessionID: uuid.New(), Events: []byte(`[{"type":"click"}]`)}); err != nil {
		t.Fatalf("Enqueue panic chunk: %v", err)
	}
	if err := panicPool.Enqueue(domain.ReplayChunkInput{WebsiteID: uuid.New(), VisitID: uuid.New(), SessionID: uuid.New(), Events: []byte(`[{"type":"click"}]`)}); err != nil {
		t.Fatalf("Enqueue post-panic chunk: %v", err)
	}
	if err := panicPool.Flush(flushCtx); err != nil {
		t.Fatalf("Flush after worker panic failed/hung: %v", err)
	}
	if okPersisted.Load() != 1 {
		t.Fatalf("expected surviving worker to persist 1 subsequent chunk, got %d", okPersisted.Load())
	}
	if panicPool.queuedBytes.Load() != 0 {
		t.Fatalf("expected queuedBytes=0 after panic recovery, got %d", panicPool.queuedBytes.Load())
	}
}

func TestRecordWorkerPoolGracefulDrainAndShutdown503(t *testing.T) {
	// 1. BeginShutdown fails new requests immediately while Close drains already-queued items cleanly.
	var persisted atomic.Int32
	gate := make(chan struct{})
	pool := NewRecordWorkerPool(1, 8, func(ctx context.Context, chunk domain.ReplayChunkInput) error {
		<-gate
		if err := ctx.Err(); err != nil {
			return err
		}
		persisted.Add(1)
		return nil
	})

	chunk := domain.ReplayChunkInput{
		WebsiteID: uuid.New(),
		VisitID:   uuid.New(),
		SessionID: uuid.New(),
		Events:    []byte(`[{"type":"snapshot"}]`),
	}
	for i := 0; i < 3; i++ {
		if err := pool.Enqueue(chunk); err != nil {
			t.Fatalf("Enqueue %d: %v", i, err)
		}
	}

	pool.BeginShutdown()
	if !pool.IsClosing() {
		t.Fatal("expected IsClosing() == true after BeginShutdown")
	}
	if err := pool.Enqueue(chunk); !errors.Is(err, ErrRecordPoolClosed) {
		t.Fatalf("expected ErrRecordPoolClosed after BeginShutdown, got %v", err)
	}

	close(gate)
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer drainCancel()
	if err := pool.Close(drainCtx); err != nil {
		t.Fatalf("pool.Close: %v", err)
	}
	if persisted.Load() != 3 || pool.DroppedChunks() != 0 {
		t.Fatalf("expected all 3 queued chunks persisted with 0 dropped, got persisted=%d dropped=%d",
			persisted.Load(), pool.DroppedChunks())
	}

	// 2. When Close times out on blocked workers, workerCtx is canceled and droppedChunks is recorded.
	blockGate := make(chan struct{})
	timeoutPool := NewRecordWorkerPool(1, 8, func(ctx context.Context, chunk domain.ReplayChunkInput) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-blockGate:
			return nil
		}
	})
	for i := 0; i < 3; i++ {
		if err := timeoutPool.Enqueue(chunk); err != nil {
			t.Fatalf("timeoutPool.Enqueue %d: %v", i, err)
		}
	}
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer shortCancel()
	if err := timeoutPool.Close(shortCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded from Close, got %v", err)
	}
	close(blockGate)
	if timeoutPool.DroppedChunks() != 3 {
		t.Fatalf("expected 3 droppedChunks when shutdown times out, got %d", timeoutPool.DroppedChunks())
	}
}

func TestHandleRecordNoPartialHeatmapCommitOnQueueFull(t *testing.T) {
	cfg := config.Config{
		AppSecret:       "partial-commit-secret-123456",
		RecordWorkers:   1,
		RecordQueueSize: 1,
	}
	st := newSpyStore()
	svc := service.New(st, cfg)
	det, err := detect.New(cfg)
	if err != nil {
		t.Fatalf("detect.New: %v", err)
	}
	defer func() { _ = det.Close() }()

	ing := NewIngestor(st, st, det, cfg)
	ing.SetPhase7Service(svc)
	// Replace recordPool with a blocked pool of size 1 so we can saturate it deterministically.
	gate := make(chan struct{})
	workerBusy := make(chan struct{}, 1)
	_ = ing.recordPool.Close(context.Background())
	ing.recordPool = NewRecordWorkerPool(1, 1, func(ctx context.Context, chunk domain.ReplayChunkInput) error {
		select {
		case workerBusy <- struct{}{}:
		default:
		}
		<-gate
		return svc.RecordReplayChunk(ctx, chunk)
	})
	defer func() {
		close(gate)
		ing.Wait()
	}()

	h := NewHandler(ing)
	mux := http.NewServeMux()
	Register(mux, h, cfg)

	now := time.Now().UTC()
	owner := domain.User{
		ID: uuid.New(), OIDCIssuer: "https://id.example.com", OIDCSubject: "sub-pc",
		Username: "pcowner", Email: "pc@example.com", Role: domain.RoleAdmin, IsActive: true,
		CreatedAt: now, UpdatedAt: now,
	}
	_ = st.CreateUser(context.Background(), owner)
	principal := domain.Principal{User: owner, AuthMethod: domain.AuthSession}
	site := seedTestWebsite(t, st, "pc.example.com")
	if _, err := svc.UpdateWebsiteRecorderConfig(context.Background(), principal, site.ID, true, domain.DefaultReplayConfig()); err != nil {
		t.Fatalf("UpdateWebsiteRecorderConfig: %v", err)
	}

	// Fill worker (Wait until dequeued) then fill the 1-slot queue deterministically.
	seedChunk := domain.ReplayChunkInput{
		WebsiteID: site.ID, VisitID: uuid.New(), SessionID: uuid.New(), Events: []byte(`[{"type":"snapshot"}]`),
	}
	if err := ing.recordPool.Enqueue(seedChunk); err != nil {
		t.Fatalf("seed Enqueue 0: %v", err)
	}
	select {
	case <-workerBusy:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for record worker to dequeue seed item 0")
	}
	if err := ing.recordPool.Enqueue(seedChunk); err != nil {
		t.Fatalf("seed Enqueue 1: %v", err)
	}

	// Now send POST /api/record containing BOTH replay events and heatmaps -> must return 503 with ZERO heatmap rows written.
	tok := mintCacheTokenForSite(t, ing, site.ID, uuid.New(), uuid.New())
	body, _ := json.Marshal(map[string]any{
		"websiteId":  site.ID.String(),
		"chunkIndex": 0,
		"events":     []map[string]any{{"type": "snapshot", "url": "/pricing"}},
		"heatmaps": []map[string]any{
			{"type": "click", "eventType": 1, "urlPath": "/pricing", "x": 100, "y": 200, "viewportW": 1000, "viewportH": 800},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/record", bytes.NewReader(body))
	req.RemoteAddr = "203.0.113.10:1234"
	req.Header.Set("User-Agent", "Mozilla/5.0 Chrome/130.0.0.0")
	req.Header.Set("x-fathom-cache", tok)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when replay queue full, got %d %s", rec.Code, rec.Body.String())
	}

	hm, err := svc.GetHeatmapSummary(context.Background(), principal, site.ID, "/pricing", now.Add(-time.Hour), now.Add(time.Hour), "")
	if err != nil {
		t.Fatalf("GetHeatmapSummary: %v", err)
	}
	if hm.TotalClicks != 0 || hm.TotalScrolls != 0 {
		t.Fatalf("expected 0 heatmap rows persisted on 503 queue-full rejection, got %+v", hm)
	}
}

func TestHandleRecordClampsTimestampsAndSanitizesHeatmapURL(t *testing.T) {
	cfg := config.Config{
		AppSecret:       "clamp-timestamps-secret-123456",
		RecordWorkers:   2,
		RecordQueueSize: 16,
	}
	mux, ing, svc, _, principal, site := newPhase7TestSetup(t, cfg)
	fixedNow := time.Now().UTC().Truncate(time.Second)
	ing.nowFn = func() time.Time { return fixedNow }

	// Configure explicit MaxDuration = 600s for deterministic clamping assertions.
	recCfg := domain.DefaultReplayConfig()
	recCfg.MaxDuration = 600
	if _, err := svc.UpdateWebsiteRecorderConfig(context.Background(), principal, site.ID, true, recCfg); err != nil {
		t.Fatalf("UpdateWebsiteRecorderConfig: %v", err)
	}

	ua := "Mozilla/5.0 (X11; Linux x86_64) Chrome/130.0.0.0 Safari/537.36"

	// 1. Future startedAt/endedAt (year 2099) and future heatmap timestamp clamp to <= fixedNow,
	//    and full-URL heatmap urlPath redacts sensitive query parameters while keeping benign ones.
	futureVisit := uuid.New()
	futureTok := mintCacheTokenForSite(t, ing, site.ID, uuid.New(), futureVisit)
	futureBody, _ := json.Marshal(map[string]any{
		"websiteId":  site.ID.String(),
		"chunkIndex": 0,
		"startedAt":  "2099-01-01T00:00:00Z",
		"endedAt":    "2099-01-01T01:00:00Z",
		"events": []map[string]any{
			{"type": "snapshot", "url": "/reset", "timestamp": fixedNow.UnixMilli()},
		},
		"heatmaps": []map[string]any{
			{
				"type":      "click",
				"eventType": 1,
				"urlPath":   "https://app.example.com/reset?token=secretTok99&refresh_token=rt88&plan=pro#access_token=fragSec",
				"x":         50,
				"y":         80,
				"viewportW": 1200,
				"viewportH": 800,
				"timestamp": "2099-06-01T00:00:00Z",
			},
		},
	})
	req1 := httptest.NewRequest(http.MethodPost, "/api/record", bytes.NewReader(futureBody))
	req1.RemoteAddr = "203.0.113.10:1234"
	req1.Header.Set("User-Agent", ua)
	req1.Header.Set("x-fathom-cache", futureTok)
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 on future timestamp record, got %d %s", rec1.Code, rec1.Body.String())
	}

	// 2. Excessively old startedAt (> MaxDuration before fixedNow) clamps startedAt to fixedNow - 600s
	//    and bounds endedAt - startedAt <= MaxDuration.
	spanVisit := uuid.New()
	spanTok := mintCacheTokenForSite(t, ing, site.ID, uuid.New(), spanVisit)
	spanBody, _ := json.Marshal(map[string]any{
		"websiteId":  site.ID.String(),
		"chunkIndex": 0,
		"startedAt":  fixedNow.Add(-2 * time.Hour).Format(time.RFC3339),
		"endedAt":    "2099-02-01T00:00:00Z",
		"events": []map[string]any{
			{"type": "snapshot", "url": "/pricing", "timestamp": fixedNow.UnixMilli()},
		},
	})
	req2 := httptest.NewRequest(http.MethodPost, "/api/record", bytes.NewReader(spanBody))
	req2.RemoteAddr = "203.0.113.10:1234"
	req2.Header.Set("User-Agent", ua)
	req2.Header.Set("x-fathom-cache", spanTok)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 on max-duration clamp record, got %d %s", rec2.Code, rec2.Body.String())
	}

	flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer flushCancel()
	if err := ing.Flush(flushCtx); err != nil {
		t.Fatalf("ing.Flush: %v", err)
	}

	futureDetail, err := svc.GetReplay(context.Background(), principal, site.ID, futureVisit)
	if err != nil {
		t.Fatalf("GetReplay(futureVisit): %v", err)
	}
	if futureDetail.Summary.StartedAt.After(fixedNow) || futureDetail.Summary.EndedAt.After(fixedNow) {
		t.Fatalf("expected future startedAt/endedAt clamped <= %v, got startedAt=%v endedAt=%v",
			fixedNow, futureDetail.Summary.StartedAt, futureDetail.Summary.EndedAt)
	}
	if !futureDetail.Summary.StartedAt.Equal(fixedNow) || !futureDetail.Summary.EndedAt.Equal(fixedNow) {
		t.Fatalf("expected future startedAt/endedAt clamped to %v, got startedAt=%v endedAt=%v",
			fixedNow, futureDetail.Summary.StartedAt, futureDetail.Summary.EndedAt)
	}

	spanDetail, err := svc.GetReplay(context.Background(), principal, site.ID, spanVisit)
	if err != nil {
		t.Fatalf("GetReplay(spanVisit): %v", err)
	}
	wantMinStart := fixedNow.Add(-600 * time.Second)
	if !spanDetail.Summary.StartedAt.Equal(wantMinStart) || !spanDetail.Summary.EndedAt.Equal(fixedNow) {
		t.Fatalf("expected startedAt=%v endedAt=%v, got startedAt=%v endedAt=%v",
			wantMinStart, fixedNow, spanDetail.Summary.StartedAt, spanDetail.Summary.EndedAt)
	}
	if spanDetail.Summary.EndedAt.Sub(spanDetail.Summary.StartedAt) > 600*time.Second {
		t.Fatalf("expected duration <= 600s, got %v", spanDetail.Summary.EndedAt.Sub(spanDetail.Summary.StartedAt))
	}

	expectedPath := "/reset?token=redacted&refresh_token=redacted&plan=pro"
	hmNow, err := svc.GetHeatmapSummary(context.Background(), principal, site.ID, expectedPath, fixedNow.Add(-time.Minute), fixedNow, "")
	if err != nil {
		t.Fatalf("GetHeatmapSummary(clamped): %v", err)
	}
	if hmNow.TotalClicks != 1 {
		t.Fatalf("expected 1 clamped & redacted heatmap click at %q, got %+v", expectedPath, hmNow)
	}
	hmFuture, err := svc.GetHeatmapSummary(context.Background(), principal, site.ID, expectedPath, fixedNow.Add(time.Minute), time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC), "")
	if err != nil {
		t.Fatalf("GetHeatmapSummary(future): %v", err)
	}
	if hmFuture.TotalClicks != 0 {
		t.Fatalf("expected 0 heatmap clicks in future window after timestamp clamping, got %+v", hmFuture)
	}
}
