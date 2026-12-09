package ingest

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
	"github.com/google/uuid"
)

const (
	maxRecordBodyBytes   int64 = 1_000_000
	maxErrorBodyBytes    int64 = 48_000
	maxRecordChunkItems        = 200
	maxRecordChunkIndex        = 511
	defaultRecordWorker        = 4
	defaultRecordQueue         = 256
	maxQueuedReplayBytes int64 = 32 << 20 // 32 MiB
	recordPersistTimeout       = 30 * time.Second
)

var (
	// ErrRecordQueueFull is returned when the bounded replay worker pool queue is saturated.
	ErrRecordQueueFull = errors.New("record worker queue is full")
	// ErrRecordPoolClosed is returned when enqueuing after the worker pool has closed.
	ErrRecordPoolClosed = errors.New("record worker pool is closed")

	heatmapSensitiveQueryRe = regexp.MustCompile(`(?i)([?&](?:token|code|key|api_key|apikey|secret|client_secret|password|passwd|pwd|auth|access_token|refresh_token|id_token|session|session_id|ticket|sig|signature|jwt|bearer|otp|csrf)=)([^&#]*)`)
)

// Phase7IngestService defines the service operations required by Phase 7 ingestion
// (/api/record and /api/send type:"error").
type Phase7IngestService interface {
	GetRecorderPublicConfig(ctx context.Context, websiteID uuid.UUID) (domain.RecorderPublicConfig, error)
	RecordReplayChunk(ctx context.Context, chunk domain.ReplayChunkInput) error
	RecordHeatmapEvents(ctx context.Context, events []domain.HeatmapEventInput) error
	IngestError(ctx context.Context, input service.RawErrorInput) (domain.ErrorIssue, domain.ErrorEvent, error)
}

var _ Phase7IngestService = (*service.Service)(nil)

// RecordWorkerPool manages bounded background goroutines that gzip-compress
// incoming replay chunks and persist them via a Phase7IngestService.
type RecordWorkerPool struct {
	workers        int
	queueSize      int
	maxQueuedBytes int64
	persistFn      func(context.Context, domain.ReplayChunkInput) error

	mu            sync.Mutex
	started       bool
	closed        bool
	closing       atomic.Bool
	reserved      int
	queue         chan domain.ReplayChunkInput
	wg            sync.WaitGroup
	inFlight      int
	idleNotify    chan struct{}
	workerCtx     context.Context
	cancelFn      context.CancelFunc
	queuedBytes   atomic.Int64
	droppedChunks atomic.Int64

	gzipPool sync.Pool
}

type replayReservation struct {
	pool  *RecordWorkerPool
	chunk domain.ReplayChunkInput
	bytes int64
	done  bool
}

// NewRecordWorkerPool constructs and starts a bounded worker pool for gzip-compressing
// and persisting session replay chunks.
func NewRecordWorkerPool(workers, queueSize int, persistFn func(context.Context, domain.ReplayChunkInput) error) *RecordWorkerPool {
	if workers <= 0 {
		workers = defaultRecordWorker
	}
	if queueSize <= 0 {
		queueSize = defaultRecordQueue
	}
	wCtx, cancel := context.WithCancel(context.Background())
	p := &RecordWorkerPool{
		workers:        workers,
		queueSize:      queueSize,
		maxQueuedBytes: maxQueuedReplayBytes,
		persistFn:      persistFn,
		queue:          make(chan domain.ReplayChunkInput, queueSize),
		workerCtx:      wCtx,
		cancelFn:       cancel,
		gzipPool: sync.Pool{
			New: func() any {
				return gzip.NewWriter(io.Discard)
			},
		},
	}
	p.startLocked()
	return p
}

func (p *RecordWorkerPool) startLocked() {
	if p.started {
		return
	}
	p.started = true
	for i := 0; i < p.workers; i++ {
		p.wg.Add(1)
		go p.runWorker()
	}
}

func (p *RecordWorkerPool) runWorker() {
	defer p.wg.Done()
	for chunk := range p.queue {
		p.queuedBytes.Add(-int64(len(chunk.Events)))
		if p.workerCtx.Err() != nil {
			p.droppedChunks.Add(1)
		} else {
			p.processChunkSafe(chunk)
		}
		p.finishInFlight()
	}
}

func (p *RecordWorkerPool) finishInFlight() {
	p.mu.Lock()
	p.inFlight--
	if p.inFlight <= 0 {
		p.inFlight = 0
		if p.idleNotify != nil {
			close(p.idleNotify)
			p.idleNotify = nil
		}
	}
	p.mu.Unlock()
}

func (p *RecordWorkerPool) processChunkSafe(chunk domain.ReplayChunkInput) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("record worker panic recovered",
				"websiteId", chunk.WebsiteID,
				"visitId", chunk.VisitID,
				"panic", r,
			)
		}
	}()
	p.processChunk(chunk)
}

func (p *RecordWorkerPool) processChunk(chunk domain.ReplayChunkInput) {
	if p.persistFn == nil {
		return
	}
	compressed, err := p.compressEvents(chunk.Events)
	if err != nil {
		slog.Warn("failed to gzip replay chunk", "websiteId", chunk.WebsiteID, "visitId", chunk.VisitID, "err", err)
		return
	}
	chunk.Events = compressed

	ctx, cancel := context.WithTimeout(p.workerCtx, recordPersistTimeout)
	defer cancel()
	if err := p.persistFn(ctx, chunk); err != nil {
		if p.workerCtx.Err() != nil {
			p.droppedChunks.Add(1)
		}
		slog.Warn("failed to persist replay chunk", "websiteId", chunk.WebsiteID, "visitId", chunk.VisitID, "err", err)
	}
}

func (p *RecordWorkerPool) compressEvents(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		trimmed = []byte("[]")
	}
	if len(trimmed) >= 2 && trimmed[0] == 0x1f && trimmed[1] == 0x8b {
		return trimmed, nil
	}

	var buf bytes.Buffer
	gw := p.gzipPool.Get().(*gzip.Writer)
	gw.Reset(&buf)
	_, writeErr := gw.Write(trimmed)
	closeErr := gw.Close()
	gw.Reset(io.Discard)
	p.gzipPool.Put(gw)

	if writeErr != nil {
		return nil, writeErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return buf.Bytes(), nil
}

// BeginShutdown marks the pool as shutting down so new requests fail fast with 503
// while already-queued chunks continue draining until Close finishes.
func (p *RecordWorkerPool) BeginShutdown() {
	if p == nil {
		return
	}
	p.closing.Store(true)
}

// IsClosing reports whether shutdown has started or the pool is closed.
func (p *RecordWorkerPool) IsClosing() bool {
	if p == nil {
		return true
	}
	return p.closing.Load()
}

// DroppedChunks returns the number of accepted chunks dropped when shutdown timed out.
func (p *RecordWorkerPool) DroppedChunks() int64 {
	if p == nil {
		return 0
	}
	return p.droppedChunks.Load()
}

// PrepareEnqueue compresses chunk events and reserves queue count and byte budget
// without exposing the chunk to workers until Commit is called.
func (p *RecordWorkerPool) PrepareEnqueue(chunk domain.ReplayChunkInput) (*replayReservation, error) {
	if p == nil || p.closing.Load() {
		return nil, ErrRecordPoolClosed
	}
	compressed, err := p.compressEvents(chunk.Events)
	if err != nil {
		return nil, err
	}
	chunk.Events = compressed
	chunkBytes := int64(len(chunk.Events))

	for {
		cur := p.queuedBytes.Load()
		if p.maxQueuedBytes > 0 && cur+chunkBytes > p.maxQueuedBytes {
			return nil, ErrRecordQueueFull
		}
		if p.queuedBytes.CompareAndSwap(cur, cur+chunkBytes) {
			break
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closing.Load() || p.closed {
		p.queuedBytes.Add(-chunkBytes)
		return nil, ErrRecordPoolClosed
	}
	p.startLocked()

	if len(p.queue)+p.reserved >= cap(p.queue) {
		p.queuedBytes.Add(-chunkBytes)
		return nil, ErrRecordQueueFull
	}
	p.reserved++
	return &replayReservation{
		pool:  p,
		chunk: chunk,
		bytes: chunkBytes,
	}, nil
}

func (r *replayReservation) Commit() error {
	if r == nil || r.done {
		return nil
	}
	r.done = true
	p := r.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reserved--
	if p.closed {
		p.queuedBytes.Add(-r.bytes)
		return ErrRecordPoolClosed
	}
	select {
	case p.queue <- r.chunk:
		if p.inFlight == 0 && p.idleNotify == nil {
			p.idleNotify = make(chan struct{})
		}
		p.inFlight++
		return nil
	default:
		p.queuedBytes.Add(-r.bytes)
		return ErrRecordQueueFull
	}
}

func (r *replayReservation) Abort() {
	if r == nil || r.done {
		return
	}
	r.done = true
	p := r.pool
	p.mu.Lock()
	p.reserved--
	p.mu.Unlock()
	p.queuedBytes.Add(-r.bytes)
}

// Enqueue gzip-compresses chunk events and submits chunk to the worker pool,
// returning ErrRecordQueueFull if count or byte budget is saturated or ErrRecordPoolClosed if already closed.
func (p *RecordWorkerPool) Enqueue(chunk domain.ReplayChunkInput) error {
	res, err := p.PrepareEnqueue(chunk)
	if err != nil {
		return err
	}
	return res.Commit()
}

// Flush waits until all previously enqueued replay chunks finish compressing and persisting,
// or until ctx is canceled.
func (p *RecordWorkerPool) Flush(ctx context.Context) error {
	p.mu.Lock()
	if p.inFlight == 0 || p.idleNotify == nil {
		p.mu.Unlock()
		return nil
	}
	ch := p.idleNotify
	p.mu.Unlock()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WaitIdle is an alias for Flush for test clarity.
func (p *RecordWorkerPool) WaitIdle(ctx context.Context) error {
	return p.Flush(ctx)
}

// Close stops accepting new items, closes the queue, and waits for workers to drain
// queued chunks up to ctx before canceling workerCtx and returning.
func (p *RecordWorkerPool) Close(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.closing.Store(true)
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.queue)
	}
	p.mu.Unlock()

	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		p.cancelFn()
		return nil
	default:
	}

	select {
	case <-done:
		p.cancelFn()
		return nil
	case <-ctx.Done():
		p.cancelFn()
		<-done
		return ctx.Err()
	}
}

// Wait closes the queue if not already closed and blocks until all worker goroutines exit.
func (p *RecordWorkerPool) Wait() {
	if p == nil {
		return
	}
	_ = p.Close(context.Background())
}

type recordHeatmapPayload struct {
	Type      string `json:"type"`
	EventType int16  `json:"eventType"`
	URLPath   string `json:"urlPath"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	ViewportW int    `json:"viewportW"`
	ViewportH int    `json:"viewportH"`
	ScrollPct int    `json:"scrollPct"`
	Selector  string `json:"selector"`
	Device    string `json:"device"`
	Timestamp any    `json:"timestamp,omitempty"`
}

type recordRequest struct {
	WebsiteID  string                 `json:"websiteId"`
	ChunkIndex int                    `json:"chunkIndex"`
	StartedAt  any                    `json:"startedAt,omitempty"`
	EndedAt    any                    `json:"endedAt,omitempty"`
	Events     []json.RawMessage      `json:"events"`
	Heatmaps   []recordHeatmapPayload `json:"heatmaps"`
}

// HandleRecord processes POST /api/record for session replay chunks and heatmap events.
func (h *Handler) HandleRecord(w http.ResponseWriter, r *http.Request) {
	body, ip, ua, ok := h.preflightAndRead(w, r, maxRecordBodyBytes)
	if !ok {
		return
	}

	rawToken := strings.TrimSpace(r.Header.Get("x-fathom-cache"))
	claims, err := verifyCacheTokenAt(rawToken, h.svc.secretKey, h.svc.now())
	if err != nil || !validateCacheBinding(claims, ip, ua) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or missing cache token"})
		return
	}
	sessionID, err1 := uuid.Parse(claims.SessionID)
	visitID, err2 := uuid.Parse(claims.VisitID)
	if err1 != nil || err2 != nil || sessionID == uuid.Nil || visitID == uuid.Nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid cache token session claims"})
		return
	}
	if h.svc.isShuttingDown() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "recorder queue is busy"})
		return
	}

	var req recordRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json payload"})
		return
	}

	websiteID, err := uuid.Parse(strings.TrimSpace(req.WebsiteID))
	if err != nil || websiteID == uuid.Nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid websiteId"})
		return
	}
	if claims.WebsiteID != websiteID.String() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cache token website mismatch"})
		return
	}

	if req.ChunkIndex < 0 || req.ChunkIndex > maxRecordChunkIndex {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("chunkIndex must be between 0 and %d", maxRecordChunkIndex)})
		return
	}
	if len(req.Events) > maxRecordChunkItems {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("events exceed maximum of %d items", maxRecordChunkItems)})
		return
	}
	if len(req.Heatmaps) > maxRecordChunkItems {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("heatmaps exceed maximum of %d items", maxRecordChunkItems)})
		return
	}
	if len(req.Events) == 0 && len(req.Heatmaps) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chunk must contain replay events or heatmap events"})
		return
	}

	now := h.svc.now()
	startedAt, _, err := parseTimestamp(req.StartedAt, now)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid startedAt timestamp"})
		return
	}
	endedAt, _, err := parseTimestamp(req.EndedAt, startedAt)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid endedAt timestamp"})
		return
	}
	if endedAt.Before(startedAt) {
		endedAt = startedAt
	}

	phase7 := h.svc.getPhase7()
	if phase7 == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dropped": "unavailable"})
		return
	}

	pubCfg, err := phase7.GetRecorderPublicConfig(r.Context(), websiteID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "website not found"})
			return
		}
		if errors.Is(err, domain.ErrValidation) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}

	if !pubCfg.Enabled {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dropped": "disabled"})
		return
	}

	maxDur := time.Duration(pubCfg.MaxDuration) * time.Second
	if maxDur <= 0 {
		maxDur = 1800 * time.Second
	}
	if startedAt.After(now) {
		startedAt = now
	}
	if minStartedAt := now.Add(-maxDur); startedAt.Before(minStartedAt) {
		startedAt = minStartedAt
	}
	if endedAt.After(now) {
		endedAt = now
	}
	if endedAt.Before(startedAt) {
		endedAt = startedAt
	}
	if endedAt.Sub(startedAt) > maxDur {
		endedAt = startedAt.Add(maxDur)
	}

	uaInfo := h.svc.det.ParseUA(ua, "")
	trustCDN := h.svc.det.IsTrustedProxy(r)
	geoInfo := h.svc.det.LookupLocation(r, ip, trustCDN)

	var heatmaps []domain.HeatmapEventInput
	if pubCfg.HeatmapEnabled && len(req.Heatmaps) > 0 {
		heatmaps, err = mapHeatmapInputs(websiteID, sessionID, visitID, uaInfo.Device, now, req.Heatmaps)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}

	var replayRes *replayReservation
	if pubCfg.ReplayEnabled && len(req.Events) > 0 {
		eventsJSON, err := json.Marshal(req.Events)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid replay events json"})
			return
		}
		chunk := domain.ReplayChunkInput{
			ReplayID:   uuid.New(),
			WebsiteID:  websiteID,
			VisitID:    visitID,
			SessionID:  sessionID,
			ChunkIndex: req.ChunkIndex,
			EventCount: len(req.Events),
			Events:     eventsJSON,
			StartedAt:  startedAt,
			EndedAt:    endedAt,
			CreatedAt:  now,
			Browser:    uaInfo.Browser,
			OS:         uaInfo.OS,
			Device:     uaInfo.Device,
			Country:    geoInfo.Country,
		}
		replayRes, err = h.svc.prepareReplayChunk(chunk)
		if err != nil {
			if errors.Is(err, ErrRecordQueueFull) || errors.Is(err, ErrRecordPoolClosed) {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "recorder queue is busy"})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}
	}

	if len(heatmaps) > 0 {
		if err := phase7.RecordHeatmapEvents(r.Context(), heatmaps); err != nil {
			replayRes.Abort()
			h.writeProcessError(w, err)
			return
		}
	}

	if replayRes != nil {
		if err := replayRes.Commit(); err != nil {
			if errors.Is(err, ErrRecordQueueFull) || errors.Is(err, ErrRecordPoolClosed) {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "recorder queue is busy"})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func mapHeatmapInputs(
	websiteID, sessionID, visitID uuid.UUID,
	detectedDevice string,
	fallbackTime time.Time,
	raw []recordHeatmapPayload,
) ([]domain.HeatmapEventInput, error) {
	out := make([]domain.HeatmapEventInput, 0, len(raw))
	for i, item := range raw {
		evType := item.EventType
		if evType == 0 {
			switch strings.ToLower(strings.TrimSpace(item.Type)) {
			case "click":
				evType = domain.HeatmapEventClick
			case "scroll":
				evType = domain.HeatmapEventScroll
			}
		}
		if !domain.IsValidHeatmapEventType(evType) {
			return nil, fmt.Errorf("invalid heatmap eventType at index %d", i)
		}

		ts, _, err := parseTimestamp(item.Timestamp, fallbackTime)
		if err != nil {
			return nil, fmt.Errorf("invalid heatmap timestamp at index %d", i)
		}
		if ts.After(fallbackTime) {
			ts = fallbackTime
		}

		urlPath := sanitizeHeatmapURLPath(item.URLPath)

		scrollPct := item.ScrollPct
		if scrollPct < 0 {
			scrollPct = 0
		} else if scrollPct > 100 {
			scrollPct = 100
		}

		device := strings.TrimSpace(detectedDevice)
		if device == "" {
			device = truncateRunes(strings.TrimSpace(item.Device), 20)
		}

		out = append(out, domain.HeatmapEventInput{
			HeatmapID: uuid.New(),
			WebsiteID: websiteID,
			SessionID: sessionID,
			VisitID:   visitID,
			EventType: evType,
			URLPath:   urlPath,
			X:         item.X,
			Y:         item.Y,
			ViewportW: item.ViewportW,
			ViewportH: item.ViewportH,
			ScrollPct: scrollPct,
			Selector:  truncateRunes(strings.TrimSpace(item.Selector), 200),
			Device:    device,
			CreatedAt: ts,
		})
	}
	return out, nil
}

func sanitizeHeatmapURLPath(raw string) string {
	urlPath := strings.TrimSpace(raw)
	if urlPath == "" {
		return "/"
	}
	lower := strings.ToLower(urlPath)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		parsed := ParseURLAndMarketing(urlPath, false)
		urlPath = parsed.Path
		if parsed.Query != "" {
			urlPath += "?" + parsed.Query
		}
	} else if beforeHash, _, hasHash := strings.Cut(urlPath, "#"); hasHash {
		urlPath = beforeHash
	}
	urlPath = service.ScrubPII(urlPath)
	urlPath = heatmapSensitiveQueryRe.ReplaceAllString(urlPath, "${1}redacted")
	if urlPath == "" {
		return "/"
	}
	return truncateRunes(urlPath, 500)
}
