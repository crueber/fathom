package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/ratelimit"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

const (
	defaultPhase7PageSize    = 20
	maxPhase7PageSize        = 1000
	maxSavedReplayName       = 100
	maxSavedReplayNotes      = 500
	maxErrorMessageBytes     = 2_000
	maxErrorStackBytes       = 8_192
	maxErrorJSONBytes        = 8_192
	maxErrorBreadcrumbsBytes = maxErrorJSONBytes
	maxErrorContextBytes     = maxErrorJSONBytes
	maxErrorTypeBytes        = 512
	maxErrorURLPathBytes     = 2_048
	maxJSONScrubDepth        = 16

	errorIPLimitPerSec     = 0.5
	errorIPLimitBurst      = 10
	maxTrackedServiceQuota = 256
)

type dailyErrorKey struct {
	websiteID uuid.UUID
	utcDay    string
}

type errorQuotaTracker struct {
	ipLimiter   *ratelimit.IPLimiter
	dailyMu     sync.Mutex
	dailyCounts map[dailyErrorKey]int
}

var (
	errorQuotaMu       sync.Mutex
	errorQuotaTrackers = make(map[*Service]*errorQuotaTracker)
	errorQuotaOrder    []*Service
)

func (s *Service) getErrorQuotaTracker() *errorQuotaTracker {
	errorQuotaMu.Lock()
	defer errorQuotaMu.Unlock()
	if tr, ok := errorQuotaTrackers[s]; ok {
		return tr
	}
	if len(errorQuotaOrder) >= maxTrackedServiceQuota {
		evict := errorQuotaOrder[0]
		errorQuotaOrder = errorQuotaOrder[1:]
		delete(errorQuotaTrackers, evict)
	}
	tr := &errorQuotaTracker{
		ipLimiter:   ratelimit.NewIPLimiter(errorIPLimitPerSec, errorIPLimitBurst),
		dailyCounts: make(map[dailyErrorKey]int),
	}
	errorQuotaTrackers[s] = tr
	errorQuotaOrder = append(errorQuotaOrder, s)
	return tr
}

func (t *errorQuotaTracker) isDailyLimitReached(websiteID uuid.UUID, utcDay string, limit int) bool {
	if limit <= 0 {
		return false
	}
	t.dailyMu.Lock()
	defer t.dailyMu.Unlock()
	return t.dailyCounts[dailyErrorKey{websiteID: websiteID, utcDay: utcDay}] >= limit
}

func (t *errorQuotaTracker) acquireDailyQuota(websiteID uuid.UUID, utcDay string, limit int) bool {
	if limit <= 0 {
		return true
	}
	t.dailyMu.Lock()
	defer t.dailyMu.Unlock()
	if len(t.dailyCounts) > 4096 {
		for k := range t.dailyCounts {
			if k.utcDay != utcDay {
				delete(t.dailyCounts, k)
			}
		}
	}
	key := dailyErrorKey{websiteID: websiteID, utcDay: utcDay}
	cur := t.dailyCounts[key]
	if cur >= limit {
		return false
	}
	t.dailyCounts[key] = cur + 1
	return true
}

// RawErrorInput carries an un-scrubbed error report before fingerprinting and persistence.
type RawErrorInput struct {
	WebsiteID   uuid.UUID
	SessionID   *uuid.UUID
	VisitID     *uuid.UUID
	ClientIP    string
	URLPath     string
	Browser     string
	OS          string
	Device      string
	Country     string
	ErrorType   string
	Message     string
	Stack       string
	Release     string
	Environment string
	Severity    string
	Breadcrumbs json.RawMessage
	Context     json.RawMessage
	Now         time.Time
}

func normalizePhase7Pagination(page, pageSize int) (int, int) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = defaultPhase7PageSize
	} else if pageSize > maxPhase7PageSize {
		pageSize = maxPhase7PageSize
	}
	return page, pageSize
}

func (s *Service) resolvePhase7Window(access websiteAccess, startAt, endAt time.Time) (time.Time, time.Time, bool, error) {
	now := s.now()
	if startAt.IsZero() && endAt.IsZero() {
		endAt = now
		startAt = now.Add(-24 * time.Hour)
	} else if startAt.IsZero() {
		startAt = endAt.Add(-24 * time.Hour)
	} else if endAt.IsZero() {
		endAt = now
	}
	if endAt.Before(startAt) {
		return time.Time{}, time.Time{}, false, fmt.Errorf("%w: endAt must be >= startAt", domain.ErrValidation)
	}
	if access.website.ResetAt != nil && startAt.Before(*access.website.ResetAt) {
		startAt = *access.website.ResetAt
	}
	if endAt.Before(startAt) {
		return startAt, endAt, false, nil
	}
	return startAt, endAt, true, nil
}

// GetWebsiteRecorderConfig returns website recorder settings when the caller has viewer+ website access.
func (s *Service) GetWebsiteRecorderConfig(ctx context.Context, p domain.Principal, websiteID uuid.UUID) (domain.Website, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return domain.Website{}, err
	}
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Website{}, err
	}
	return wa.website, nil
}

// UpdateWebsiteRecorderConfig updates a website's recorder toggle and ReplayConfig for website managers.
func (s *Service) UpdateWebsiteRecorderConfig(
	ctx context.Context,
	p domain.Principal,
	websiteID uuid.UUID,
	enabled bool,
	cfg domain.ReplayConfig,
) (domain.Website, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return domain.Website{}, err
	}
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Website{}, err
	}
	if !wa.canManage {
		return domain.Website{}, domain.ErrForbidden
	}
	if err := cfg.Validate(); err != nil {
		return domain.Website{}, err
	}
	norm := cfg.Normalize()
	return s.replayErrors.UpdateWebsiteRecorderConfig(ctx, websiteID, enabled, norm, s.now())
}

// GetRecorderPublicConfig returns the public tracker-facing recorder configuration for websiteID.
func (s *Service) GetRecorderPublicConfig(ctx context.Context, websiteID uuid.UUID) (domain.RecorderPublicConfig, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return domain.RecorderPublicConfig{}, err
	}
	if websiteID == uuid.Nil {
		return domain.RecorderPublicConfig{}, fmt.Errorf("%w: websiteId is required", domain.ErrValidation)
	}
	return s.replayErrors.GetRecorderPublicConfig(ctx, websiteID)
}

// RecordReplayChunk validates and persists an incoming session replay chunk.
func (s *Service) RecordReplayChunk(ctx context.Context, chunk domain.ReplayChunkInput) error {
	if err := s.requireReplayErrorStore(); err != nil {
		return err
	}
	if chunk.WebsiteID == uuid.Nil || chunk.VisitID == uuid.Nil || chunk.SessionID == uuid.Nil {
		return fmt.Errorf("%w: websiteId, visitId, and sessionId are required", domain.ErrValidation)
	}
	if chunk.ChunkIndex < 0 || chunk.ChunkIndex > domain.MaxReplayChunkIndex {
		return fmt.Errorf("%w: chunkIndex must be between 0 and %d", domain.ErrValidation, domain.MaxReplayChunkIndex)
	}
	if chunk.EventCount < 0 {
		return fmt.Errorf("%w: eventCount must be >= 0", domain.ErrValidation)
	}
	if len(bytes.TrimSpace(chunk.Events)) == 0 {
		return fmt.Errorf("%w: replay events payload must not be empty", domain.ErrValidation)
	}
	if _, err := s.store.GetWebsiteByID(ctx, chunk.WebsiteID); err != nil {
		return err
	}
	return s.replayErrors.RecordReplayChunk(ctx, chunk)
}

// ListReplays returns paginated session replay summaries for a website.
func (s *Service) ListReplays(
	ctx context.Context,
	p domain.Principal,
	websiteID uuid.UUID,
	q domain.ReplayListQuery,
) (domain.ReplayListResult, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return domain.ReplayListResult{}, err
	}
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.ReplayListResult{}, err
	}
	q.WebsiteID = websiteID
	q.Page, q.PageSize = normalizePhase7Pagination(q.Page, q.PageSize)
	if wa.website.ResetAt != nil {
		if q.StartAt == nil || q.StartAt.Before(*wa.website.ResetAt) {
			t := *wa.website.ResetAt
			q.StartAt = &t
		}
		if q.EndAt != nil && q.EndAt.Before(*q.StartAt) {
			return domain.ReplayListResult{
				Data:     []domain.ReplaySummary{},
				Total:    0,
				Page:     q.Page,
				PageSize: q.PageSize,
			}, nil
		}
	}
	return s.replayErrors.ListReplays(ctx, q)
}

// GetReplay returns a single session replay summary and merged events by visit ID.
func (s *Service) GetReplay(ctx context.Context, p domain.Principal, websiteID, replayID uuid.UUID) (domain.ReplayDetail, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return domain.ReplayDetail{}, err
	}
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return domain.ReplayDetail{}, err
	}
	if replayID == uuid.Nil {
		return domain.ReplayDetail{}, fmt.Errorf("%w: replayId is required", domain.ErrValidation)
	}
	return s.replayErrors.GetReplayByVisit(ctx, websiteID, replayID)
}

// DeleteReplay deletes all replay chunks and bookmarks for a visit for website managers.
func (s *Service) DeleteReplay(ctx context.Context, p domain.Principal, websiteID, replayID uuid.UUID) error {
	if err := s.requireReplayErrorStore(); err != nil {
		return err
	}
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return err
	}
	if !wa.canManage {
		return domain.ErrForbidden
	}
	if replayID == uuid.Nil {
		return fmt.Errorf("%w: replayId is required", domain.ErrValidation)
	}
	return s.replayErrors.DeleteReplayByVisit(ctx, websiteID, replayID)
}

// SaveReplay bookmarks a session replay with optional name and notes for writers+.
func (s *Service) SaveReplay(
	ctx context.Context,
	p domain.Principal,
	websiteID, replayID uuid.UUID,
	name, notes string,
) (domain.SavedReplay, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return domain.SavedReplay{}, err
	}
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.SavedReplay{}, err
	}
	if !wa.canWrite {
		return domain.SavedReplay{}, domain.ErrForbidden
	}
	if replayID == uuid.Nil {
		return domain.SavedReplay{}, fmt.Errorf("%w: replayId is required", domain.ErrValidation)
	}

	name = strings.TrimSpace(name)
	notes = strings.TrimSpace(notes)
	if utf8.RuneCountInString(name) > maxSavedReplayName {
		return domain.SavedReplay{}, fmt.Errorf("%w: name exceeds %d characters", domain.ErrValidation, maxSavedReplayName)
	}
	if utf8.RuneCountInString(notes) > maxSavedReplayNotes {
		return domain.SavedReplay{}, fmt.Errorf("%w: notes exceeds %d characters", domain.ErrValidation, maxSavedReplayNotes)
	}

	detail, err := s.replayErrors.GetReplayByVisit(ctx, websiteID, replayID)
	if err != nil {
		return domain.SavedReplay{}, err
	}

	userID := p.User.ID
	return s.replayErrors.SaveReplay(ctx, domain.SavedReplay{
		ID:        uuid.New(),
		WebsiteID: websiteID,
		VisitID:   replayID,
		SessionID: detail.Summary.SessionID,
		UserID:    &userID,
		Name:      name,
		Notes:     notes,
		CreatedAt: s.now(),
	})
}

// UnsaveReplay removes a saved replay bookmark for writers+.
func (s *Service) UnsaveReplay(ctx context.Context, p domain.Principal, websiteID, replayID uuid.UUID) error {
	if err := s.requireReplayErrorStore(); err != nil {
		return err
	}
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return err
	}
	if !wa.canWrite {
		return domain.ErrForbidden
	}
	if replayID == uuid.Nil {
		return fmt.Errorf("%w: replayId is required", domain.ErrValidation)
	}
	return s.replayErrors.UnsaveReplay(ctx, websiteID, replayID)
}

// RecordHeatmapEvents validates and batch-persists click and scroll heatmap events.
func (s *Service) RecordHeatmapEvents(ctx context.Context, events []domain.HeatmapEventInput) error {
	if err := s.requireReplayErrorStore(); err != nil {
		return err
	}
	if len(events) == 0 {
		return nil
	}
	seenSites := make(map[uuid.UUID]struct{}, 1)
	for _, ev := range events {
		if ev.WebsiteID == uuid.Nil || ev.SessionID == uuid.Nil || ev.VisitID == uuid.Nil {
			return fmt.Errorf("%w: websiteId, sessionId, and visitId are required", domain.ErrValidation)
		}
		if !domain.IsValidHeatmapEventType(ev.EventType) {
			return fmt.Errorf("%w: invalid heatmap eventType %d", domain.ErrValidation, ev.EventType)
		}
		if _, ok := seenSites[ev.WebsiteID]; !ok {
			if _, err := s.store.GetWebsiteByID(ctx, ev.WebsiteID); err != nil {
				return err
			}
			seenSites[ev.WebsiteID] = struct{}{}
		}
	}
	return s.replayErrors.RecordHeatmapEvents(ctx, events)
}

// ListHeatmapPages returns top URL paths by click and scroll heatmap activity.
func (s *Service) ListHeatmapPages(
	ctx context.Context,
	p domain.Principal,
	websiteID uuid.UUID,
	startAt, endAt time.Time,
	device string,
	limit int,
) ([]domain.HeatmapPageRow, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return nil, err
	}
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return nil, err
	}
	startAt, endAt, ok, err := s.resolvePhase7Window(wa, startAt, endAt)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []domain.HeatmapPageRow{}, nil
	}
	return s.replayErrors.ListHeatmapPages(ctx, websiteID, startAt, endAt, strings.TrimSpace(device), limit)
}

// GetHeatmapSummary returns aggregated click buckets, scroll bands, and top selectors for a URL path.
func (s *Service) GetHeatmapSummary(
	ctx context.Context,
	p domain.Principal,
	websiteID uuid.UUID,
	urlPath string,
	startAt, endAt time.Time,
	device string,
) (domain.HeatmapSummary, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return domain.HeatmapSummary{}, err
	}
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.HeatmapSummary{}, err
	}
	urlPath = strings.TrimSpace(urlPath)
	if urlPath == "" {
		return domain.HeatmapSummary{}, fmt.Errorf("%w: urlPath is required", domain.ErrValidation)
	}
	startAt, endAt, ok, err := s.resolvePhase7Window(wa, startAt, endAt)
	if err != nil {
		return domain.HeatmapSummary{}, err
	}
	if !ok {
		return domain.HeatmapSummary{
			URLPath: urlPath,
			Buckets: []domain.HeatmapBucket{},
			ScrollBands: []domain.HeatmapScrollBand{
				{Band: "0-25%"},
				{Band: "25-50%"},
				{Band: "50-75%"},
				{Band: "75-100%"},
			},
			TopSelectors: []domain.HeatmapSelectorCount{},
		}, nil
	}
	return s.replayErrors.GetHeatmapSummary(ctx, websiteID, urlPath, startAt, endAt, strings.TrimSpace(device))
}

// IngestError validates, rate-limits, scrubs PII from, parses stack frames for,
// fingerprints, and persists an incoming error report.
func (s *Service) IngestError(ctx context.Context, input RawErrorInput) (domain.ErrorIssue, domain.ErrorEvent, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, err
	}
	if input.WebsiteID == uuid.Nil {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, fmt.Errorf("%w: websiteId is required", domain.ErrValidation)
	}

	rawErrType := truncateUTF8Bytes(strings.TrimSpace(input.ErrorType), maxErrorTypeBytes)
	rawMsg := truncateUTF8Bytes(strings.TrimSpace(input.Message), maxErrorMessageBytes)
	rawStack := truncateUTF8Bytes(strings.TrimSpace(input.Stack), maxErrorStackBytes)
	rawURLPath := truncateUTF8Bytes(strings.TrimSpace(input.URLPath), maxErrorURLPathBytes)

	if rawMsg == "" && rawErrType == "" && rawStack == "" {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, fmt.Errorf("%w: error message, type, or stack is required", domain.ErrValidation)
	}

	severity := strings.ToLower(strings.TrimSpace(input.Severity))
	if severity == "" {
		severity = "error"
	}
	switch severity {
	case "error", "warning", "info", "fatal":
	default:
		return domain.ErrorIssue{}, domain.ErrorEvent{}, fmt.Errorf("%w: invalid severity %q", domain.ErrValidation, input.Severity)
	}

	if len(bytes.TrimSpace(input.Breadcrumbs)) > maxErrorBreadcrumbsBytes {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, fmt.Errorf("%w: breadcrumbs exceed %d bytes", domain.ErrValidation, maxErrorBreadcrumbsBytes)
	}
	if len(bytes.TrimSpace(input.Context)) > maxErrorContextBytes {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, fmt.Errorf("%w: context exceeds %d bytes", domain.ErrValidation, maxErrorContextBytes)
	}

	breadcrumbs, err := scrubJSONRaw(input.Breadcrumbs, "[]")
	if err != nil {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, fmt.Errorf("%w: invalid breadcrumbs JSON: %v", domain.ErrValidation, err)
	}
	ctxJSON, err := scrubJSONRaw(input.Context, "{}")
	if err != nil {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, fmt.Errorf("%w: invalid context JSON: %v", domain.ErrValidation, err)
	}

	website, err := s.store.GetWebsiteByID(ctx, input.WebsiteID)
	if err != nil {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, err
	}

	serverNow := s.now().UTC()
	quota := s.getErrorQuotaTracker()
	if clientIP := strings.TrimSpace(input.ClientIP); clientIP != "" {
		if allowed, _ := quota.ipLimiter.Allow(clientIP); !allowed {
			return domain.ErrorIssue{}, domain.ErrorEvent{}, domain.ErrRateLimited
		}
	}

	utcDay := serverNow.Format("2006-01-02")
	if s.cfg.ErrorsDailyLimit > 0 && quota.isDailyLimitReached(input.WebsiteID, utcDay, s.cfg.ErrorsDailyLimit) {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, domain.ErrRateLimited
	}

	eventAt := serverNow
	if !input.Now.IsZero() {
		candidate := input.Now.UTC()
		if minAllowed := serverNow.Add(-5 * time.Minute); candidate.Before(minAllowed) {
			eventAt = minAllowed
		} else if !candidate.After(serverNow) {
			eventAt = candidate
		}
	}

	limit := s.cfg.ErrorsPerMinute
	if limit <= 0 {
		limit = 120
	}
	bucketMinute := serverNow.Truncate(time.Minute)
	allowed, _, err := s.replayErrors.AcquireErrorRateQuota(ctx, input.WebsiteID, bucketMinute, limit)
	if err != nil {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, err
	}
	if !allowed {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, domain.ErrRateLimited
	}
	if s.cfg.ErrorsDailyLimit > 0 && !quota.acquireDailyQuota(input.WebsiteID, utcDay, s.cfg.ErrorsDailyLimit) {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, domain.ErrRateLimited
	}

	errType := truncateUTF8Bytes(ScrubPII(rawErrType), maxErrorTypeBytes)
	msg := domain.TruncateRunes(ScrubPII(rawMsg), domain.MaxErrorMessageRunes)
	stack := truncateUTF8Bytes(ScrubPII(rawStack), maxErrorStackBytes)
	urlPath := truncateUTF8Bytes(ScrubPII(rawURLPath), maxErrorURLPathBytes)
	frames := ParseStackTrace(rawStack, website.Domain)
	fingerprint := ComputeErrorFingerprint(input.WebsiteID, errType, msg, frames)

	return s.replayErrors.RecordErrorEvent(ctx, domain.ErrorEventInput{
		EventID:     uuid.New(),
		WebsiteID:   input.WebsiteID,
		Fingerprint: fingerprint,
		ErrorType:   errType,
		Message:     msg,
		SampleStack: stack,
		SessionID:   input.SessionID,
		VisitID:     input.VisitID,
		URLPath:     urlPath,
		Browser:     strings.TrimSpace(input.Browser),
		OS:          strings.TrimSpace(input.OS),
		Device:      strings.TrimSpace(input.Device),
		Country:     strings.TrimSpace(input.Country),
		Release:     ScrubPII(strings.TrimSpace(input.Release)),
		Environment: ScrubPII(strings.TrimSpace(input.Environment)),
		Severity:    severity,
		Frames:      frames,
		Breadcrumbs: breadcrumbs,
		Context:     ctxJSON,
		CreatedAt:   eventAt,
	})
}

func scrubJSONRaw(raw json.RawMessage, fallback string) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage(fallback), nil
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("malformed JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var decoded any
	if err := dec.Decode(&decoded); err != nil {
		return nil, err
	}
	scrubbed, err := scrubJSONValue(decoded, 0)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(scrubbed)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(encoded), nil
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

var sensitiveJSONKeys = map[string]struct{}{
	"password":      {},
	"passwd":        {},
	"secret":        {},
	"token":         {},
	"access_token":  {},
	"accesstoken":   {},
	"refresh_token": {},
	"refreshtoken":  {},
	"api_key":       {},
	"apikey":        {},
	"x-api-key":     {},
	"x_api_key":     {},
	"client_secret": {},
	"clientsecret":  {},
	"authorization": {},
	"cookie":        {},
	"set-cookie":    {},
	"set_cookie":    {},
	"setcookie":     {},
	"session":       {},
	"session_id":    {},
	"sessionid":     {},
	"credential":    {},
	"credentials":   {},
	"private_key":   {},
	"privatekey":    {},
	"id_token":      {},
	"idtoken":       {},
	"auth":          {},
	"bearer":        {},
}

func isSensitiveJSONKey(key string) bool {
	_, ok := sensitiveJSONKeys[strings.ToLower(strings.TrimSpace(key))]
	return ok
}

func redactJSONLeaves(v any, depth int) (any, error) {
	if depth > maxJSONScrubDepth {
		return nil, fmt.Errorf("JSON nesting exceeds maximum depth of %d", maxJSONScrubDepth)
	}
	switch val := v.(type) {
	case string, json.Number, float64, bool:
		return "[redacted]", nil
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			redacted, err := redactJSONLeaves(item, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = redacted
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			redacted, err := redactJSONLeaves(item, depth+1)
			if err != nil {
				return nil, err
			}
			out[ScrubPII(k)] = redacted
		}
		return out, nil
	default:
		return v, nil
	}
}

func scrubJSONValue(v any, depth int) (any, error) {
	if depth > maxJSONScrubDepth {
		return nil, fmt.Errorf("JSON nesting exceeds maximum depth of %d", maxJSONScrubDepth)
	}
	switch val := v.(type) {
	case string:
		return ScrubPII(val), nil
	case json.Number:
		return scrubJSONNumber(val), nil
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			scrubbed, err := scrubJSONValue(item, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = scrubbed
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			var scrubbed any
			var err error
			if isSensitiveJSONKey(k) {
				scrubbed, err = redactJSONLeaves(item, depth+1)
			} else {
				scrubbed, err = scrubJSONValue(item, depth+1)
			}
			if err != nil {
				return nil, err
			}
			out[ScrubPII(k)] = scrubbed
		}
		return out, nil
	default:
		return v, nil
	}
}

func scrubJSONNumber(n json.Number) any {
	raw := n.String()
	if scrubbed := ScrubPII(raw); scrubbed != raw {
		return scrubbed
	}
	if len(raw) >= 20 {
		allDigits := true
		for i := 0; i < len(raw); i++ {
			if raw[i] < '0' || raw[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return "[redacted]"
		}
	}
	return n
}

// ListErrorIssues returns paginated error issues filtered by status, window, and search query.
func (s *Service) ListErrorIssues(
	ctx context.Context,
	p domain.Principal,
	websiteID uuid.UUID,
	q domain.ErrorListQuery,
) (domain.ErrorListResult, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return domain.ErrorListResult{}, err
	}
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.ErrorListResult{}, err
	}
	if q.Status != "" && !domain.IsValidErrorStatus(q.Status) {
		return domain.ErrorListResult{}, fmt.Errorf("%w: invalid error status %q", domain.ErrValidation, q.Status)
	}
	q.WebsiteID = websiteID
	q.Page, q.PageSize = normalizePhase7Pagination(q.Page, q.PageSize)
	if wa.website.ResetAt != nil {
		if q.StartAt == nil || q.StartAt.Before(*wa.website.ResetAt) {
			t := *wa.website.ResetAt
			q.StartAt = &t
		}
		if q.EndAt != nil && q.EndAt.Before(*q.StartAt) {
			return domain.ErrorListResult{
				Data:     []domain.ErrorIssue{},
				Total:    0,
				Page:     q.Page,
				PageSize: q.PageSize,
			}, nil
		}
	}
	return s.replayErrors.ListErrorIssues(ctx, q)
}

// GetErrorStats returns aggregated error issue and event counts over startAt..endAt.
func (s *Service) GetErrorStats(ctx context.Context, p domain.Principal, websiteID uuid.UUID, startAt, endAt time.Time) (domain.ErrorStats, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return domain.ErrorStats{}, err
	}
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.ErrorStats{}, err
	}
	startAt, endAt, ok, err := s.resolvePhase7Window(wa, startAt, endAt)
	if err != nil {
		return domain.ErrorStats{}, err
	}
	if !ok {
		return domain.ErrorStats{}, nil
	}
	return s.replayErrors.GetErrorStats(ctx, websiteID, startAt, endAt)
}

// GetErrorSeries returns bucketed error event counts over startAt..endAt for hour, day, or month units.
func (s *Service) GetErrorSeries(
	ctx context.Context,
	p domain.Principal,
	websiteID uuid.UUID,
	issueID *uuid.UUID,
	startAt, endAt time.Time,
	tz, unit string,
) ([]domain.ErrorTimePoint, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return nil, err
	}
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return nil, err
	}
	normTZ, _, err := validateServiceTimezone(tz)
	if err != nil {
		return nil, err
	}
	unit = strings.ToLower(strings.TrimSpace(unit))
	if unit == "" {
		unit = store.UnitDay
	}
	switch unit {
	case store.UnitHour, store.UnitDay, store.UnitMonth:
	default:
		return nil, fmt.Errorf("%w: unsupported time unit %q (must be hour, day, or month)", domain.ErrValidation, unit)
	}
	startAt, endAt, ok, err := s.resolvePhase7Window(wa, startAt, endAt)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []domain.ErrorTimePoint{}, nil
	}
	return s.replayErrors.GetErrorSeries(ctx, websiteID, issueID, startAt, endAt, normTZ, unit)
}

// GetErrorIssue returns a single error issue for websiteID.
func (s *Service) GetErrorIssue(ctx context.Context, p domain.Principal, websiteID, issueID uuid.UUID) (domain.ErrorIssue, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return domain.ErrorIssue{}, err
	}
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return domain.ErrorIssue{}, err
	}
	if issueID == uuid.Nil {
		return domain.ErrorIssue{}, fmt.Errorf("%w: issueId is required", domain.ErrValidation)
	}
	return s.replayErrors.GetErrorIssue(ctx, websiteID, issueID)
}

// ListErrorEvents returns paginated error occurrences belonging to issueID.
func (s *Service) ListErrorEvents(
	ctx context.Context,
	p domain.Principal,
	websiteID, issueID uuid.UUID,
	page, pageSize int,
) ([]domain.ErrorEvent, int, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return nil, 0, err
	}
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return nil, 0, err
	}
	if issueID == uuid.Nil {
		return nil, 0, fmt.Errorf("%w: issueId is required", domain.ErrValidation)
	}
	if _, err := s.replayErrors.GetErrorIssue(ctx, websiteID, issueID); err != nil {
		return nil, 0, err
	}
	page, pageSize = normalizePhase7Pagination(page, pageSize)
	return s.replayErrors.ListErrorEventsByIssue(ctx, websiteID, issueID, page, pageSize)
}

// UpdateErrorIssueStatus updates an issue's workflow status for writers+.
func (s *Service) UpdateErrorIssueStatus(
	ctx context.Context,
	p domain.Principal,
	websiteID, issueID uuid.UUID,
	status string,
) (domain.ErrorIssue, error) {
	if err := s.requireReplayErrorStore(); err != nil {
		return domain.ErrorIssue{}, err
	}
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.ErrorIssue{}, err
	}
	if !wa.canWrite {
		return domain.ErrorIssue{}, domain.ErrForbidden
	}
	if issueID == uuid.Nil || !domain.IsValidErrorStatus(status) {
		return domain.ErrorIssue{}, fmt.Errorf("%w: valid issueId and status are required", domain.ErrValidation)
	}
	userID := p.User.ID
	return s.replayErrors.UpdateErrorIssueStatus(ctx, websiteID, issueID, status, &userID, s.now())
}

// DeleteErrorIssue deletes an error issue and its events for website managers.
func (s *Service) DeleteErrorIssue(ctx context.Context, p domain.Principal, websiteID, issueID uuid.UUID) error {
	if err := s.requireReplayErrorStore(); err != nil {
		return err
	}
	wa, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return err
	}
	if !wa.canManage {
		return domain.ErrForbidden
	}
	if issueID == uuid.Nil {
		return fmt.Errorf("%w: issueId is required", domain.ErrValidation)
	}
	return s.replayErrors.DeleteErrorIssue(ctx, websiteID, issueID)
}
