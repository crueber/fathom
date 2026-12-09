package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type memReplayChunkKey struct {
	websiteID  uuid.UUID
	visitID    uuid.UUID
	chunkIndex int
}

type memReplayVisitKey struct {
	websiteID uuid.UUID
	visitID   uuid.UUID
}

type memErrorRateKey struct {
	websiteID    uuid.UUID
	bucketMinute time.Time
}

func truncateMemRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}

func cloneMemReplayChunk(c domain.ReplayChunkInput) domain.ReplayChunkInput {
	c.Events = slices.Clone(c.Events)
	return c
}

func cloneMemSavedReplay(s domain.SavedReplay) domain.SavedReplay {
	if s.UserID != nil {
		uid := *s.UserID
		s.UserID = &uid
	}
	return s
}

func cloneMemErrorIssue(issue domain.ErrorIssue) domain.ErrorIssue {
	if issue.ResolvedAt != nil {
		t := *issue.ResolvedAt
		issue.ResolvedAt = &t
	}
	if issue.ResolvedBy != nil {
		uid := *issue.ResolvedBy
		issue.ResolvedBy = &uid
	}
	return issue
}

func cloneMemErrorEvent(ev domain.ErrorEvent) domain.ErrorEvent {
	if ev.SessionID != nil {
		sid := *ev.SessionID
		ev.SessionID = &sid
	}
	if ev.VisitID != nil {
		vid := *ev.VisitID
		ev.VisitID = &vid
	}
	ev.Frames = slices.Clone(ev.Frames)
	if ev.Frames == nil {
		ev.Frames = []domain.ErrorFrame{}
	}
	ev.Breadcrumbs = slices.Clone(ev.Breadcrumbs)
	if len(ev.Breadcrumbs) == 0 {
		ev.Breadcrumbs = json.RawMessage("[]")
	}
	ev.Context = slices.Clone(ev.Context)
	if len(ev.Context) == 0 {
		ev.Context = json.RawMessage("{}")
	}
	return ev
}

func (m *MemStore) clearWebsitePhase7Locked(websiteID uuid.UUID) {
	for k := range m.replayChunks {
		if k.websiteID == websiteID {
			delete(m.replayChunks, k)
		}
	}
	for k := range m.savedReplays {
		if k.websiteID == websiteID {
			delete(m.savedReplays, k)
		}
	}
	keptHeatmap := m.heatmapEvents[:0]
	for _, ev := range m.heatmapEvents {
		if ev.WebsiteID != websiteID {
			keptHeatmap = append(keptHeatmap, ev)
		}
	}
	clear(m.heatmapEvents[len(keptHeatmap):])
	m.heatmapEvents = keptHeatmap

	for id, issue := range m.errorIssues {
		if issue.WebsiteID == websiteID {
			delete(m.errorIssues, id)
		}
	}
	delete(m.errorIssueByFP, websiteID)

	keptErrEvents := m.errorEvents[:0]
	for _, ev := range m.errorEvents {
		if ev.WebsiteID != websiteID {
			keptErrEvents = append(keptErrEvents, ev)
		}
	}
	clear(m.errorEvents[len(keptErrEvents):])
	m.errorEvents = keptErrEvents

	for k := range m.errorRateLimits {
		if k.websiteID == websiteID {
			delete(m.errorRateLimits, k)
		}
	}
}

func (m *MemStore) clearSessionPhase7Locked(websiteID, sessionID uuid.UUID) {
	for k, ch := range m.replayChunks {
		if k.websiteID == websiteID && ch.SessionID == sessionID {
			delete(m.replayChunks, k)
		}
	}
	for k, sv := range m.savedReplays {
		if k.websiteID == websiteID && sv.SessionID == sessionID {
			delete(m.savedReplays, k)
		}
	}
	keptHeatmap := m.heatmapEvents[:0]
	for _, ev := range m.heatmapEvents {
		if ev.WebsiteID == websiteID && ev.SessionID == sessionID {
			continue
		}
		keptHeatmap = append(keptHeatmap, ev)
	}
	clear(m.heatmapEvents[len(keptHeatmap):])
	m.heatmapEvents = keptHeatmap

	keptErrEvents := m.errorEvents[:0]
	for _, ev := range m.errorEvents {
		if ev.WebsiteID == websiteID && ev.SessionID != nil && *ev.SessionID == sessionID {
			continue
		}
		keptErrEvents = append(keptErrEvents, ev)
	}
	clear(m.errorEvents[len(keptErrEvents):])
	m.errorEvents = keptErrEvents
}

func (m *MemStore) seedPhase7SessionLocked(websiteID, sessionID uuid.UUID, browser, osName, device, country string, createdAt time.Time) error {
	if sessionID == uuid.Nil {
		return nil
	}
	if existing, ok := m.analyticsSessions[sessionID]; ok {
		if existing.WebsiteID != websiteID {
			return fmt.Errorf("%w: session does not belong to website", domain.ErrValidation)
		}
		return nil
	}
	m.analyticsSessions[sessionID] = MemSession{
		SessionID: sessionID,
		WebsiteID: websiteID,
		Browser:   truncateMemRunes(browser, 20),
		OS:        truncateMemRunes(osName, 20),
		Device:    truncateMemRunes(device, 20),
		Country:   truncateMemRunes(country, 2),
		CreatedAt: createdAt,
	}
	return nil
}

// --- Recorder Configuration ---

func (m *MemStore) UpdateWebsiteRecorderConfig(
	_ context.Context,
	websiteID uuid.UUID,
	enabled bool,
	cfg domain.ReplayConfig,
	updatedAt time.Time,
) (domain.Website, error) {
	if websiteID == uuid.Nil {
		return domain.Website{}, domain.ErrValidation
	}
	if err := cfg.Validate(); err != nil {
		return domain.Website{}, err
	}
	norm := cfg.Normalize()
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.websites[websiteID]
	if !ok {
		return domain.Website{}, domain.ErrNotFound
	}
	w.RecorderEnabled = enabled
	w.ReplayConfig = norm
	w.UpdatedAt = updatedAt
	m.websites[websiteID] = w
	return cloneWebsite(w), nil
}

func (m *MemStore) GetRecorderPublicConfig(_ context.Context, websiteID uuid.UUID) (domain.RecorderPublicConfig, error) {
	if websiteID == uuid.Nil {
		return domain.RecorderPublicConfig{}, domain.ErrValidation
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	w, ok := m.websites[websiteID]
	if !ok {
		return domain.RecorderPublicConfig{}, domain.ErrNotFound
	}
	cfg := w.ReplayConfig
	if cfg == (domain.ReplayConfig{}) {
		cfg = domain.DefaultReplayConfig()
	} else {
		cfg = cfg.Normalize()
	}
	return domain.RecorderPublicConfig{
		Enabled:           w.RecorderEnabled,
		ReplayEnabled:     cfg.ReplayEnabled,
		HeatmapEnabled:    cfg.HeatmapEnabled,
		SampleRate:        cfg.SampleRate,
		HeatmapSampleRate: cfg.HeatmapSampleRate,
		MaskLevel:         cfg.MaskLevel,
		MaxDuration:       cfg.MaxDuration,
		BlockSelector:     cfg.BlockSelector,
	}, nil
}

// --- Session Replays ---

func (m *MemStore) RecordReplayChunk(_ context.Context, chunk domain.ReplayChunkInput) error {
	if chunk.WebsiteID == uuid.Nil || chunk.VisitID == uuid.Nil || chunk.SessionID == uuid.Nil ||
		chunk.ChunkIndex < 0 || chunk.ChunkIndex > domain.MaxReplayChunkIndex || chunk.EventCount < 0 {
		return domain.ErrValidation
	}

	rawEvents := chunk.Events
	if len(bytes.TrimSpace(rawEvents)) == 0 {
		rawEvents = []byte("[]")
	}
	compressed, err := ensureMemGzippedJSON(rawEvents)
	if err != nil {
		if errors.Is(err, domain.ErrValidation) {
			return err
		}
		return fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}

	replayID := chunk.ReplayID
	if replayID == uuid.Nil {
		replayID = uuid.New()
	}
	now := time.Now().UTC()
	createdAt := chunk.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	startedAt := chunk.StartedAt
	if startedAt.IsZero() {
		startedAt = createdAt
	}
	endedAt := chunk.EndedAt
	if endedAt.IsZero() {
		endedAt = startedAt
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.websites[chunk.WebsiteID]; !ok {
		return domain.ErrNotFound
	}
	var existingBytes int64
	for k, ch := range m.replayChunks {
		if k.websiteID == chunk.WebsiteID && k.visitID == chunk.VisitID && k.chunkIndex != chunk.ChunkIndex {
			existingBytes += int64(len(ch.Events))
		}
	}
	if existingBytes+int64(len(compressed)) > domain.MaxReplayVisitBytes {
		return fmt.Errorf("%w: replay visit exceeds %d bytes", domain.ErrValidation, domain.MaxReplayVisitBytes)
	}
	if err := m.seedPhase7SessionLocked(chunk.WebsiteID, chunk.SessionID, chunk.Browser, chunk.OS, chunk.Device, chunk.Country, createdAt); err != nil {
		return err
	}

	key := memReplayChunkKey{
		websiteID:  chunk.WebsiteID,
		visitID:    chunk.VisitID,
		chunkIndex: chunk.ChunkIndex,
	}
	if existing, exists := m.replayChunks[key]; exists {
		existing.EventCount = chunk.EventCount
		existing.Events = compressed
		if startedAt.Before(existing.StartedAt) {
			existing.StartedAt = startedAt
		}
		if endedAt.After(existing.EndedAt) {
			existing.EndedAt = endedAt
		}
		m.replayChunks[key] = existing
		return nil
	}

	stored := cloneMemReplayChunk(chunk)
	stored.ReplayID = replayID
	stored.Events = compressed
	stored.CreatedAt = createdAt
	stored.StartedAt = startedAt
	stored.EndedAt = endedAt
	m.replayChunks[key] = stored
	return nil
}

func (m *MemStore) buildReplaySummaryLocked(websiteID, visitID uuid.UUID, chunks []domain.ReplayChunkInput) domain.ReplaySummary {
	sort.Slice(chunks, func(i, j int) bool {
		return chunks[i].ChunkIndex < chunks[j].ChunkIndex
	})

	var totalEvents int
	startedAt := chunks[0].StartedAt
	endedAt := chunks[0].EndedAt
	sessionID := chunks[0].SessionID
	var browser, osName, device, country string

	for _, ch := range chunks {
		totalEvents += ch.EventCount
		if ch.StartedAt.Before(startedAt) {
			startedAt = ch.StartedAt
		}
		if ch.EndedAt.After(endedAt) {
			endedAt = ch.EndedAt
		}
		if sess, ok := m.analyticsSessions[ch.SessionID]; ok && sess.WebsiteID == websiteID {
			if sess.Browser > browser {
				browser = sess.Browser
			}
			if sess.OS > osName {
				osName = sess.OS
			}
			if sess.Device > device {
				device = sess.Device
			}
			if c := strings.TrimSpace(sess.Country); c > country {
				country = c
			}
		}
	}

	durationSec := int64(math.Floor(endedAt.Sub(startedAt).Seconds()))
	if durationSec < 0 {
		durationSec = 0
	}

	entryPage := m.findVisitEntryPageLocked(websiteID, visitID)

	summary := domain.ReplaySummary{
		ReplayID:        visitID,
		VisitID:         visitID,
		SessionID:       sessionID,
		WebsiteID:       websiteID,
		EventCount:      totalEvents,
		ChunkCount:      len(chunks),
		DurationSeconds: durationSec,
		StartedAt:       startedAt,
		EndedAt:         endedAt,
		Browser:         browser,
		OS:              osName,
		Device:          device,
		Country:         country,
		EntryPage:       entryPage,
	}

	if sv, ok := m.savedReplays[memReplayVisitKey{websiteID: websiteID, visitID: visitID}]; ok {
		summary.IsSaved = true
		summary.SavedName = sv.Name
		summary.SavedNotes = sv.Notes
	}
	return summary
}

func (m *MemStore) findVisitEntryPageLocked(websiteID, visitID uuid.UUID) string {
	var bestPath string
	var bestIsPageview bool
	var bestTime time.Time
	found := false

	for _, ev := range m.events {
		if ev.WebsiteID != websiteID || ev.VisitID != visitID {
			continue
		}
		isPV := ev.EventType == 1
		if !found ||
			(isPV && !bestIsPageview) ||
			(isPV == bestIsPageview && ev.CreatedAt.Before(bestTime)) {
			bestPath = ev.URLPath
			bestIsPageview = isPV
			bestTime = ev.CreatedAt
			found = true
		}
	}
	return bestPath
}

func (m *MemStore) ListReplays(_ context.Context, q domain.ReplayListQuery) (domain.ReplayListResult, error) {
	if q.WebsiteID == uuid.Nil {
		return domain.ReplayListResult{}, domain.ErrValidation
	}
	page := q.Page
	if page <= 0 {
		page = 1
	}
	limit, offset := normalizeMemPagePagination(page, q.PageSize)

	m.mu.RLock()
	defer m.mu.RUnlock()

	grouped := make(map[uuid.UUID][]domain.ReplayChunkInput)
	for k, ch := range m.replayChunks {
		if k.websiteID == q.WebsiteID {
			grouped[k.visitID] = append(grouped[k.visitID], ch)
		}
	}

	devFilter := strings.TrimSpace(q.Device)
	searchLower := strings.ToLower(strings.TrimSpace(q.Search))

	summaries := make([]domain.ReplaySummary, 0, len(grouped))
	for visitID, chunks := range grouped {
		sum := m.buildReplaySummaryLocked(q.WebsiteID, visitID, chunks)
		if q.StartAt != nil && sum.StartedAt.Before(*q.StartAt) {
			continue
		}
		if q.EndAt != nil && sum.StartedAt.After(*q.EndAt) {
			continue
		}
		if devFilter != "" && sum.Device != devFilter {
			continue
		}
		if q.SavedOnly && !sum.IsSaved {
			continue
		}
		if searchLower != "" {
			if !memContainsAnyFold(searchLower,
				sum.SavedName, sum.SavedNotes, sum.EntryPage,
				sum.Browser, sum.OS, sum.Country, sum.VisitID.String(),
			) {
				continue
			}
		}
		summaries = append(summaries, sum)
	}

	sort.Slice(summaries, func(i, j int) bool {
		if summaries[i].StartedAt.Equal(summaries[j].StartedAt) {
			return summaries[i].VisitID.String() < summaries[j].VisitID.String()
		}
		return summaries[i].StartedAt.After(summaries[j].StartedAt)
	})

	total := len(summaries)
	if offset >= total {
		return domain.ReplayListResult{
			Data:     []domain.ReplaySummary{},
			Total:    total,
			Page:     page,
			PageSize: limit,
		}, nil
	}
	end := min(offset+limit, total)
	return domain.ReplayListResult{
		Data:     summaries[offset:end],
		Total:    total,
		Page:     page,
		PageSize: limit,
	}, nil
}

func (m *MemStore) GetReplayByVisit(_ context.Context, websiteID, visitID uuid.UUID) (domain.ReplayDetail, error) {
	if websiteID == uuid.Nil || visitID == uuid.Nil {
		return domain.ReplayDetail{}, domain.ErrValidation
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var chunks []domain.ReplayChunkInput
	for k, ch := range m.replayChunks {
		if k.websiteID == websiteID && k.visitID == visitID {
			chunks = append(chunks, ch)
		}
	}
	if len(chunks) == 0 {
		return domain.ReplayDetail{}, domain.ErrNotFound
	}

	summary := m.buildReplaySummaryLocked(websiteID, visitID, chunks)
	events := []json.RawMessage{}
	var totalDecompressed int64
	for _, ch := range chunks {
		if len(events) >= domain.MaxReplayReadEvents {
			break
		}
		decoded, plainLen, err := decodeMemReplayChunkEventsWithSize(ch.Events)
		if err != nil {
			return domain.ReplayDetail{}, err
		}
		totalDecompressed += int64(plainLen)
		if totalDecompressed > domain.MaxReplayVisitBytes {
			if len(events) > 0 {
				break
			}
			return domain.ReplayDetail{}, fmt.Errorf("%w: decompressed replay exceeds %d bytes", domain.ErrValidation, domain.MaxReplayVisitBytes)
		}
		remaining := domain.MaxReplayReadEvents - len(events)
		if len(decoded) > remaining {
			decoded = decoded[:remaining]
		}
		events = append(events, decoded...)
		if len(events) >= domain.MaxReplayReadEvents {
			break
		}
	}

	return domain.ReplayDetail{
		Summary: summary,
		Events:  events,
	}, nil
}

func (m *MemStore) DeleteReplayByVisit(_ context.Context, websiteID, visitID uuid.UUID) error {
	if websiteID == uuid.Nil || visitID == uuid.Nil {
		return domain.ErrValidation
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	deleted := false
	vk := memReplayVisitKey{websiteID: websiteID, visitID: visitID}
	if _, ok := m.savedReplays[vk]; ok {
		delete(m.savedReplays, vk)
		deleted = true
	}
	for k := range m.replayChunks {
		if k.websiteID == websiteID && k.visitID == visitID {
			delete(m.replayChunks, k)
			deleted = true
		}
	}
	if !deleted {
		return domain.ErrNotFound
	}
	return nil
}

func (m *MemStore) SaveReplay(_ context.Context, saved domain.SavedReplay) (domain.SavedReplay, error) {
	if saved.WebsiteID == uuid.Nil || saved.VisitID == uuid.Nil {
		return domain.SavedReplay{}, domain.ErrValidation
	}
	if saved.ID == uuid.Nil {
		saved.ID = uuid.New()
	}
	if saved.CreatedAt.IsZero() {
		saved.CreatedAt = time.Now().UTC()
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	sessionID := saved.SessionID
	if sessionID == uuid.Nil {
		bestChunk := -1
		for k, ch := range m.replayChunks {
			if k.websiteID == saved.WebsiteID && k.visitID == saved.VisitID {
				if bestChunk < 0 || ch.ChunkIndex < bestChunk {
					bestChunk = ch.ChunkIndex
					sessionID = ch.SessionID
				}
			}
		}
		if sessionID == uuid.Nil {
			return domain.SavedReplay{}, domain.ErrNotFound
		}
	} else if sess, ok := m.analyticsSessions[sessionID]; ok && sess.WebsiteID != saved.WebsiteID {
		return domain.SavedReplay{}, fmt.Errorf("%w: session does not belong to website", domain.ErrValidation)
	}

	vk := memReplayVisitKey{websiteID: saved.WebsiteID, visitID: saved.VisitID}
	name := truncateMemRunes(strings.TrimSpace(saved.Name), 100)
	notes := truncateMemRunes(strings.TrimSpace(saved.Notes), 500)

	if existing, ok := m.savedReplays[vk]; ok {
		existing.Name = name
		existing.Notes = notes
		if saved.UserID != nil {
			uid := *saved.UserID
			existing.UserID = &uid
		}
		m.savedReplays[vk] = existing
		return cloneMemSavedReplay(existing), nil
	}

	rec := domain.SavedReplay{
		ID:        saved.ID,
		WebsiteID: saved.WebsiteID,
		VisitID:   saved.VisitID,
		SessionID: sessionID,
		Name:      name,
		Notes:     notes,
		CreatedAt: saved.CreatedAt,
	}
	if saved.UserID != nil {
		uid := *saved.UserID
		rec.UserID = &uid
	}
	m.savedReplays[vk] = rec
	return cloneMemSavedReplay(rec), nil
}

func (m *MemStore) UnsaveReplay(_ context.Context, websiteID, visitID uuid.UUID) error {
	if websiteID == uuid.Nil || visitID == uuid.Nil {
		return domain.ErrValidation
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	vk := memReplayVisitKey{websiteID: websiteID, visitID: visitID}
	if _, ok := m.savedReplays[vk]; !ok {
		return domain.ErrNotFound
	}
	delete(m.savedReplays, vk)
	return nil
}

// --- Heatmaps ---

func (m *MemStore) RecordHeatmapEvents(_ context.Context, events []domain.HeatmapEventInput) error {
	if len(events) == 0 {
		return nil
	}
	now := time.Now().UTC()
	batchSessions := make(map[uuid.UUID]uuid.UUID, len(events))
	batchHeatmapIDs := make(map[uuid.UUID]struct{}, len(events))
	for _, ev := range events {
		if ev.WebsiteID == uuid.Nil || ev.SessionID == uuid.Nil || ev.VisitID == uuid.Nil || !domain.IsValidHeatmapEventType(ev.EventType) {
			return domain.ErrValidation
		}
		if prevSite, exists := batchSessions[ev.SessionID]; exists && prevSite != ev.WebsiteID {
			return fmt.Errorf("%w: session cannot span multiple websites", domain.ErrValidation)
		}
		batchSessions[ev.SessionID] = ev.WebsiteID
		if ev.HeatmapID != uuid.Nil {
			if _, dup := batchHeatmapIDs[ev.HeatmapID]; dup {
				return domain.ErrConflict
			}
			batchHeatmapIDs[ev.HeatmapID] = struct{}{}
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, ev := range events {
		if _, ok := m.websites[ev.WebsiteID]; !ok {
			return domain.ErrValidation
		}
		if sess, ok := m.analyticsSessions[ev.SessionID]; ok && sess.WebsiteID != ev.WebsiteID {
			return fmt.Errorf("%w: session does not belong to website", domain.ErrValidation)
		}
	}
	if len(batchHeatmapIDs) > 0 {
		for _, existing := range m.heatmapEvents {
			if _, dup := batchHeatmapIDs[existing.HeatmapID]; dup {
				return domain.ErrConflict
			}
		}
	}

	prepared := make([]domain.HeatmapEventInput, 0, len(events))
	for _, ev := range events {
		ts := ev.CreatedAt
		if ts.IsZero() {
			ts = now
		}
		rec := ev
		if rec.HeatmapID == uuid.Nil {
			rec.HeatmapID = uuid.New()
		}
		rec.CreatedAt = ts
		rec.URLPath = truncateMemRunes(rec.URLPath, 500)
		rec.Selector = truncateMemRunes(rec.Selector, 200)
		rec.Device = truncateMemRunes(rec.Device, 20)
		if rec.ScrollPct < 0 {
			rec.ScrollPct = 0
		} else if rec.ScrollPct > 100 {
			rec.ScrollPct = 100
		}
		prepared = append(prepared, rec)
	}

	for _, rec := range prepared {
		if err := m.seedPhase7SessionLocked(rec.WebsiteID, rec.SessionID, "", "", rec.Device, "", rec.CreatedAt); err != nil {
			return err
		}
	}
	m.heatmapEvents = append(m.heatmapEvents, prepared...)
	return nil
}

func (m *MemStore) ListHeatmapPages(
	_ context.Context,
	websiteID uuid.UUID,
	startAt, endAt time.Time,
	device string,
	limit int,
) ([]domain.HeatmapPageRow, error) {
	if websiteID == uuid.Nil {
		return nil, domain.ErrValidation
	}
	if limit <= 0 {
		limit = 50
	} else if limit > 500 {
		limit = 500
	}
	devFilter := strings.TrimSpace(device)

	type agg struct {
		clicks    int64
		scrolls   int64
		scrollSum int64
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	byPath := make(map[string]*agg)
	for _, ev := range m.heatmapEvents {
		if ev.WebsiteID != websiteID || ev.CreatedAt.Before(startAt) || ev.CreatedAt.After(endAt) {
			continue
		}
		if devFilter != "" && ev.Device != devFilter {
			continue
		}
		entry := byPath[ev.URLPath]
		if entry == nil {
			entry = &agg{}
			byPath[ev.URLPath] = entry
		}
		if ev.EventType == domain.HeatmapEventClick {
			entry.clicks++
		} else if ev.EventType == domain.HeatmapEventScroll {
			entry.scrolls++
			entry.scrollSum += int64(clampInt(ev.ScrollPct, 0, 100))
		}
	}

	out := make([]domain.HeatmapPageRow, 0, len(byPath))
	for path, a := range byPath {
		var avgScroll float64
		if a.scrolls > 0 {
			avgScroll = float64(a.scrollSum) / float64(a.scrolls)
		}
		out = append(out, domain.HeatmapPageRow{
			URLPath:      path,
			Clicks:       a.clicks,
			Scrolls:      a.scrolls,
			AvgScrollPct: avgScroll,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Clicks != out[j].Clicks {
			return out[i].Clicks > out[j].Clicks
		}
		if out[i].Scrolls != out[j].Scrolls {
			return out[i].Scrolls > out[j].Scrolls
		}
		return out[i].URLPath < out[j].URLPath
	})

	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemStore) GetHeatmapSummary(
	_ context.Context,
	websiteID uuid.UUID,
	urlPath string,
	startAt, endAt time.Time,
	device string,
) (domain.HeatmapSummary, error) {
	if websiteID == uuid.Nil {
		return domain.HeatmapSummary{}, domain.ErrValidation
	}
	devFilter := strings.TrimSpace(device)

	out := domain.HeatmapSummary{
		URLPath:      urlPath,
		Buckets:      []domain.HeatmapBucket{},
		ScrollBands:  make([]domain.HeatmapScrollBand, 4),
		TopSelectors: []domain.HeatmapSelectorCount{},
	}

	type gridKey struct{ bx, by int }
	bucketCounts := make(map[gridKey]int64)
	selectorCounts := make(map[string]int64)
	var scrollSum int64
	var b0, b25, b50, b75 int64

	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, ev := range m.heatmapEvents {
		if ev.WebsiteID != websiteID || ev.URLPath != urlPath || ev.CreatedAt.Before(startAt) || ev.CreatedAt.After(endAt) {
			continue
		}
		if devFilter != "" && ev.Device != devFilter {
			continue
		}
		switch ev.EventType {
		case domain.HeatmapEventClick:
			out.TotalClicks++
			bx := heatmapBin40(ev.X, ev.ViewportW)
			by := heatmapBin40(ev.Y, ev.ViewportH)
			bucketCounts[gridKey{bx: bx, by: by}]++
			if ev.Selector != "" {
				selectorCounts[ev.Selector]++
			}
		case domain.HeatmapEventScroll:
			out.TotalScrolls++
			pct := clampInt(ev.ScrollPct, 0, 100)
			scrollSum += int64(pct)
			switch {
			case pct < 25:
				b0++
			case pct < 50:
				b25++
			case pct < 75:
				b50++
			default:
				b75++
			}
		}
	}

	if out.TotalScrolls > 0 {
		out.AvgScrollPct = float64(scrollSum) / float64(out.TotalScrolls)
	}
	out.ScrollBands = []domain.HeatmapScrollBand{
		{Band: "0-25%", Count: b0},
		{Band: "25-50%", Count: b25},
		{Band: "50-75%", Count: b50},
		{Band: "75-100%", Count: b75},
	}

	for gk, cnt := range bucketCounts {
		out.Buckets = append(out.Buckets, domain.HeatmapBucket{
			XPct:  (gk.bx * 100) / 40,
			YPct:  (gk.by * 100) / 40,
			Count: cnt,
		})
	}
	sort.Slice(out.Buckets, func(i, j int) bool {
		if out.Buckets[i].Count != out.Buckets[j].Count {
			return out.Buckets[i].Count > out.Buckets[j].Count
		}
		if out.Buckets[i].XPct != out.Buckets[j].XPct {
			return out.Buckets[i].XPct < out.Buckets[j].XPct
		}
		return out.Buckets[i].YPct < out.Buckets[j].YPct
	})
	if len(out.Buckets) > 1600 {
		out.Buckets = out.Buckets[:1600]
	}

	for sel, cnt := range selectorCounts {
		out.TopSelectors = append(out.TopSelectors, domain.HeatmapSelectorCount{
			Selector: sel,
			Count:    cnt,
		})
	}
	sort.Slice(out.TopSelectors, func(i, j int) bool {
		if out.TopSelectors[i].Count != out.TopSelectors[j].Count {
			return out.TopSelectors[i].Count > out.TopSelectors[j].Count
		}
		return out.TopSelectors[i].Selector < out.TopSelectors[j].Selector
	})
	if len(out.TopSelectors) > 20 {
		out.TopSelectors = out.TopSelectors[:20]
	}

	return out, nil
}

func heatmapBin40(coord, viewport int) int {
	var ratio float64
	if viewport > 0 {
		ratio = float64(coord) / float64(viewport)
	} else {
		ratio = float64(clampInt(coord, 0, 100)) / 100.0
	}
	bin := int(math.Floor(ratio * 40.0))
	return clampInt(bin, 0, 39)
}

func clampInt(v, minVal, maxVal int) int {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

// --- Error Tracking & Rate Limits ---

func (m *MemStore) AcquireErrorRateQuota(
	_ context.Context,
	websiteID uuid.UUID,
	bucketMinute time.Time,
	limit int,
) (bool, int, error) {
	if websiteID == uuid.Nil {
		return false, 0, domain.ErrValidation
	}
	if limit <= 0 {
		return false, 0, nil
	}
	bucket := bucketMinute.UTC().Truncate(time.Minute)

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.websites[websiteID]; !ok {
		return false, 0, domain.ErrNotFound
	}
	if len(m.errorRateLimits) > 1000 {
		cutoff := bucket.Add(-2 * time.Hour)
		for k := range m.errorRateLimits {
			if k.bucketMinute.Before(cutoff) {
				delete(m.errorRateLimits, k)
			}
		}
	}
	key := memErrorRateKey{websiteID: websiteID, bucketMinute: bucket}
	cur := m.errorRateLimits[key]
	if cur >= limit {
		return false, limit, nil
	}
	cur++
	m.errorRateLimits[key] = cur
	return true, cur, nil
}

func (m *MemStore) RecordErrorEvent(_ context.Context, input domain.ErrorEventInput) (domain.ErrorIssue, domain.ErrorEvent, error) {
	if input.WebsiteID == uuid.Nil {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, domain.ErrValidation
	}

	errType := truncateMemRunes(input.ErrorType, 120)
	msg := truncateMemRunes(input.Message, domain.MaxErrorMessageRunes)

	fp := strings.TrimSpace(input.Fingerprint)
	if fp == "" {
		sum := sha256.Sum256([]byte(errType + "\n" + msg))
		fp = hex.EncodeToString(sum[:])
	}
	if len(fp) != 64 {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, fmt.Errorf("%w: fingerprint must be 64 characters", domain.ErrValidation)
	}

	eventID := input.EventID
	if eventID == uuid.Nil {
		eventID = uuid.New()
	}
	createdAt := input.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	severity := truncateMemRunes(strings.TrimSpace(input.Severity), 20)
	if severity == "" {
		severity = "error"
	}

	breadcrumbsJSON := bytes.TrimSpace(input.Breadcrumbs)
	if len(breadcrumbsJSON) == 0 {
		breadcrumbsJSON = []byte("[]")
	} else if !json.Valid(breadcrumbsJSON) {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, fmt.Errorf("%w: invalid breadcrumbs JSON", domain.ErrValidation)
	}

	contextJSON := bytes.TrimSpace(input.Context)
	if len(contextJSON) == 0 {
		contextJSON = []byte("{}")
	} else if !json.Valid(contextJSON) {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, fmt.Errorf("%w: invalid context JSON", domain.ErrValidation)
	}

	urlPath := truncateMemRunes(input.URLPath, 500)
	browser := truncateMemRunes(input.Browser, 20)
	osName := truncateMemRunes(input.OS, 20)
	device := truncateMemRunes(input.Device, 20)
	country := truncateMemRunes(input.Country, 2)
	release := truncateMemRunes(input.Release, 100)
	env := truncateMemRunes(input.Environment, 50)

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.websites[input.WebsiteID]; !ok {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, domain.ErrNotFound
	}
	if input.SessionID != nil && *input.SessionID != uuid.Nil {
		if err := m.seedPhase7SessionLocked(input.WebsiteID, *input.SessionID, browser, osName, device, country, createdAt); err != nil {
			return domain.ErrorIssue{}, domain.ErrorEvent{}, err
		}
	}

	byFP := m.errorIssueByFP[input.WebsiteID]
	if byFP == nil {
		byFP = make(map[string]uuid.UUID)
		m.errorIssueByFP[input.WebsiteID] = byFP
	}

	var issue domain.ErrorIssue
	if existingID, exists := byFP[fp]; exists {
		issue = m.errorIssues[existingID]
		if issue.ErrorType == "" {
			issue.ErrorType = errType
		}
		if issue.Message == "" {
			issue.Message = msg
		}
		if issue.SampleStack == "" {
			issue.SampleStack = input.SampleStack
		}
		if createdAt.After(issue.LastSeenAt) {
			issue.LastSeenAt = createdAt
		}
		issue.Occurrences++
		if issue.Status == domain.ErrorStatusResolved {
			issue.Status = domain.ErrorStatusUnresolved
			issue.ResolvedAt = nil
			issue.ResolvedBy = nil
		}
		m.errorIssues[existingID] = issue
	} else {
		issueID := DeterministicIssueID(input.WebsiteID, fp)
		issue = domain.ErrorIssue{
			ID:          issueID,
			WebsiteID:   input.WebsiteID,
			Fingerprint: fp,
			ErrorType:   errType,
			Message:     msg,
			SampleStack: input.SampleStack,
			Status:      domain.ErrorStatusUnresolved,
			FirstSeenAt: createdAt,
			LastSeenAt:  createdAt,
			Occurrences: 1,
		}
		m.errorIssues[issueID] = issue
		byFP[fp] = issueID
	}

	frames := slices.Clone(input.Frames)
	if frames == nil {
		frames = []domain.ErrorFrame{}
	}
	ev := domain.ErrorEvent{
		ID:          eventID,
		IssueID:     issue.ID,
		WebsiteID:   input.WebsiteID,
		SessionID:   input.SessionID,
		VisitID:     input.VisitID,
		URLPath:     urlPath,
		Browser:     browser,
		OS:          osName,
		Device:      device,
		Country:     country,
		Release:     release,
		Environment: env,
		Severity:    severity,
		Message:     msg,
		Frames:      frames,
		Breadcrumbs: slices.Clone(breadcrumbsJSON),
		Context:     slices.Clone(contextJSON),
		CreatedAt:   createdAt,
	}
	m.errorEvents = append(m.errorEvents, cloneMemErrorEvent(ev))

	return cloneMemErrorIssue(issue), cloneMemErrorEvent(ev), nil
}

func (m *MemStore) ListErrorIssues(_ context.Context, q domain.ErrorListQuery) (domain.ErrorListResult, error) {
	if q.WebsiteID == uuid.Nil {
		return domain.ErrorListResult{}, domain.ErrValidation
	}
	if q.Status != "" && !domain.IsValidErrorStatus(q.Status) {
		return domain.ErrorListResult{}, domain.ErrValidation
	}
	page := q.Page
	if page <= 0 {
		page = 1
	}
	limit, offset := normalizeMemPagePagination(page, q.PageSize)
	searchLower := strings.ToLower(strings.TrimSpace(q.Search))

	m.mu.RLock()
	defer m.mu.RUnlock()

	var matched []domain.ErrorIssue
	for _, issue := range m.errorIssues {
		if issue.WebsiteID != q.WebsiteID {
			continue
		}
		if q.Status != "" && issue.Status != q.Status {
			continue
		}
		if q.StartAt != nil && issue.LastSeenAt.Before(*q.StartAt) {
			continue
		}
		if q.EndAt != nil && issue.LastSeenAt.After(*q.EndAt) {
			continue
		}
		if searchLower != "" && !memContainsAnyFold(searchLower, issue.ErrorType, issue.Message, issue.SampleStack) {
			continue
		}
		matched = append(matched, cloneMemErrorIssue(issue))
	}

	sort.Slice(matched, func(i, j int) bool {
		if matched[i].LastSeenAt.Equal(matched[j].LastSeenAt) {
			return matched[i].ID.String() < matched[j].ID.String()
		}
		return matched[i].LastSeenAt.After(matched[j].LastSeenAt)
	})

	total := len(matched)
	if offset >= total {
		return domain.ErrorListResult{
			Data:     []domain.ErrorIssue{},
			Total:    total,
			Page:     page,
			PageSize: limit,
		}, nil
	}
	end := min(offset+limit, total)
	return domain.ErrorListResult{
		Data:     matched[offset:end],
		Total:    total,
		Page:     page,
		PageSize: limit,
	}, nil
}

func (m *MemStore) GetErrorIssue(_ context.Context, websiteID, issueID uuid.UUID) (domain.ErrorIssue, error) {
	if websiteID == uuid.Nil || issueID == uuid.Nil {
		return domain.ErrorIssue{}, domain.ErrValidation
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	issue, ok := m.errorIssues[issueID]
	if !ok || issue.WebsiteID != websiteID {
		return domain.ErrorIssue{}, domain.ErrNotFound
	}
	return cloneMemErrorIssue(issue), nil
}

func (m *MemStore) ListErrorEventsByIssue(
	_ context.Context,
	websiteID, issueID uuid.UUID,
	page, pageSize int,
) ([]domain.ErrorEvent, int, error) {
	if websiteID == uuid.Nil || issueID == uuid.Nil {
		return nil, 0, domain.ErrValidation
	}
	if page <= 0 {
		page = 1
	}
	limit, offset := normalizeMemPagePagination(page, pageSize)

	m.mu.RLock()
	defer m.mu.RUnlock()

	var matched []domain.ErrorEvent
	for _, ev := range m.errorEvents {
		if ev.WebsiteID == websiteID && ev.IssueID == issueID {
			matched = append(matched, cloneMemErrorEvent(ev))
		}
	}

	sort.Slice(matched, func(i, j int) bool {
		if matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].ID.String() < matched[j].ID.String()
		}
		return matched[i].CreatedAt.After(matched[j].CreatedAt)
	})

	total := len(matched)
	if offset >= total {
		return []domain.ErrorEvent{}, total, nil
	}
	end := min(offset+limit, total)
	return matched[offset:end], total, nil
}

func (m *MemStore) UpdateErrorIssueStatus(
	_ context.Context,
	websiteID, issueID uuid.UUID,
	status string,
	resolvedBy *uuid.UUID,
	now time.Time,
) (domain.ErrorIssue, error) {
	if websiteID == uuid.Nil || issueID == uuid.Nil || !domain.IsValidErrorStatus(status) {
		return domain.ErrorIssue{}, domain.ErrValidation
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	issue, ok := m.errorIssues[issueID]
	if !ok || issue.WebsiteID != websiteID {
		return domain.ErrorIssue{}, domain.ErrNotFound
	}
	issue.Status = status
	if status == domain.ErrorStatusResolved {
		t := now
		issue.ResolvedAt = &t
		if resolvedBy != nil {
			uid := *resolvedBy
			issue.ResolvedBy = &uid
		} else {
			issue.ResolvedBy = nil
		}
	} else {
		issue.ResolvedAt = nil
		issue.ResolvedBy = nil
	}
	m.errorIssues[issueID] = issue
	return cloneMemErrorIssue(issue), nil
}

func (m *MemStore) DeleteErrorIssue(_ context.Context, websiteID, issueID uuid.UUID) error {
	if websiteID == uuid.Nil || issueID == uuid.Nil {
		return domain.ErrValidation
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	issue, ok := m.errorIssues[issueID]
	if !ok || issue.WebsiteID != websiteID {
		return domain.ErrNotFound
	}
	delete(m.errorIssues, issueID)
	if byFP := m.errorIssueByFP[websiteID]; byFP != nil {
		delete(byFP, issue.Fingerprint)
	}

	kept := m.errorEvents[:0]
	for _, ev := range m.errorEvents {
		if ev.WebsiteID == websiteID && ev.IssueID == issueID {
			continue
		}
		kept = append(kept, ev)
	}
	clear(m.errorEvents[len(kept):])
	m.errorEvents = kept
	return nil
}

func (m *MemStore) GetErrorStats(_ context.Context, websiteID uuid.UUID, startAt, endAt time.Time) (domain.ErrorStats, error) {
	if websiteID == uuid.Nil {
		return domain.ErrorStats{}, domain.ErrValidation
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var out domain.ErrorStats
	for _, issue := range m.errorIssues {
		if issue.WebsiteID != websiteID || issue.LastSeenAt.Before(startAt) || issue.LastSeenAt.After(endAt) {
			continue
		}
		out.TotalIssues++
		switch issue.Status {
		case domain.ErrorStatusUnresolved:
			out.UnresolvedIssues++
		case domain.ErrorStatusResolved:
			out.ResolvedIssues++
		case domain.ErrorStatusIgnored:
			out.IgnoredIssues++
		}
	}

	sessions := make(map[uuid.UUID]struct{})
	for _, ev := range m.errorEvents {
		if ev.WebsiteID != websiteID || ev.CreatedAt.Before(startAt) || ev.CreatedAt.After(endAt) {
			continue
		}
		out.TotalEvents++
		if ev.SessionID != nil && *ev.SessionID != uuid.Nil {
			sessions[*ev.SessionID] = struct{}{}
		}
	}
	out.AffectedSessions = int64(len(sessions))
	return out, nil
}

func (m *MemStore) GetErrorSeries(
	_ context.Context,
	websiteID uuid.UUID,
	issueID *uuid.UUID,
	startAt, endAt time.Time,
	tz, unit string,
) ([]domain.ErrorTimePoint, error) {
	if websiteID == uuid.Nil {
		return nil, domain.ErrValidation
	}
	_, loc, err := memValidateTimezone(tz)
	if err != nil {
		return nil, err
	}
	if unit == "" {
		unit = store.UnitDay
	}
	if _, err := formatMemSeriesBucket(time.Now().UTC(), loc, unit); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	buckets := make(map[string]int64)
	for _, ev := range m.errorEvents {
		if ev.WebsiteID != websiteID || ev.CreatedAt.Before(startAt) || ev.CreatedAt.After(endAt) {
			continue
		}
		if issueID != nil && *issueID != uuid.Nil && ev.IssueID != *issueID {
			continue
		}
		t := store.FormatSeriesBucket(ev.CreatedAt, unit, loc)
		buckets[t]++
	}

	keys := make([]string, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]domain.ErrorTimePoint, 0, len(keys))
	for _, k := range keys {
		out = append(out, domain.ErrorTimePoint{
			T: k,
			Y: buckets[k],
		})
	}
	return out, nil
}

// --- Helpers ---

func memContainsAnyFold(needleLower string, fields ...string) bool {
	for _, f := range fields {
		if f != "" && strings.Contains(strings.ToLower(f), needleLower) {
			return true
		}
	}
	return false
}

func ensureMemGzippedJSON(raw []byte) ([]byte, error) {
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		gr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("invalid gzip replay payload: %w", err)
		}
		plain, err := io.ReadAll(io.LimitReader(gr, domain.MaxDecompressedReplayBytes+1))
		_ = gr.Close()
		if err != nil {
			return nil, fmt.Errorf("read gzip replay payload: %w", err)
		}
		if len(plain) > domain.MaxDecompressedReplayBytes {
			return nil, fmt.Errorf("%w: decompressed replay payload exceeds %d bytes", domain.ErrValidation, domain.MaxDecompressedReplayBytes)
		}
		if !json.Valid(bytes.TrimSpace(plain)) {
			return nil, fmt.Errorf("replay payload is not valid JSON")
		}
		return slices.Clone(raw), nil
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > domain.MaxDecompressedReplayBytes {
		return nil, fmt.Errorf("%w: replay payload exceeds %d bytes", domain.ErrValidation, domain.MaxDecompressedReplayBytes)
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("replay payload is not valid JSON")
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(trimmed); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decodeMemReplayChunkEvents(stored []byte) ([]json.RawMessage, error) {
	events, _, err := decodeMemReplayChunkEventsWithSize(stored)
	return events, err
}

func decodeMemReplayChunkEventsWithSize(stored []byte) ([]json.RawMessage, int, error) {
	plain := stored
	if len(stored) >= 2 && stored[0] == 0x1f && stored[1] == 0x8b {
		gr, err := gzip.NewReader(bytes.NewReader(stored))
		if err != nil {
			return nil, 0, fmt.Errorf("open gzip replay chunk: %w", err)
		}
		var errRead error
		plain, errRead = io.ReadAll(io.LimitReader(gr, domain.MaxDecompressedReplayBytes+1))
		_ = gr.Close()
		if errRead != nil {
			return nil, 0, fmt.Errorf("decompress replay chunk: %w", errRead)
		}
		if len(plain) > domain.MaxDecompressedReplayBytes {
			return nil, 0, fmt.Errorf("%w: decompressed replay chunk exceeds %d bytes", domain.ErrValidation, domain.MaxDecompressedReplayBytes)
		}
	} else if len(stored) > domain.MaxDecompressedReplayBytes {
		return nil, 0, fmt.Errorf("%w: replay chunk exceeds %d bytes", domain.ErrValidation, domain.MaxDecompressedReplayBytes)
	}

	trimmed := bytes.TrimSpace(plain)
	if len(trimmed) == 0 {
		return nil, len(plain), nil
	}
	if trimmed[0] == '[' {
		var arr []json.RawMessage
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return nil, 0, fmt.Errorf("unmarshal replay chunk array: %w", err)
		}
		return arr, len(plain), nil
	}
	return []json.RawMessage{json.RawMessage(trimmed)}, len(plain), nil
}
