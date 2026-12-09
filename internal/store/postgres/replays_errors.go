package postgres

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var _ store.ReplayErrorStore = (*Store)(nil)

// UpdateWebsiteRecorderConfig updates a website's recorder_enabled flag and replay_config JSONB.
func (s *Store) UpdateWebsiteRecorderConfig(
	ctx context.Context,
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
	rawCfg, err := json.Marshal(norm)
	if err != nil {
		return domain.Website{}, err
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}

	row := s.pool.QueryRow(ctx, `
		UPDATE websites
		SET recorder_enabled = $2,
		    replay_config    = $3,
		    updated_at       = $4
		WHERE website_id = $1
		RETURNING `+websiteSelectCols,
		websiteID, enabled, rawCfg, updatedAt,
	)
	w, err := scanWebsite(row)
	return w, mapPGError(err)
}

// GetRecorderPublicConfig returns the tracker-facing recorder configuration for a website.
func (s *Store) GetRecorderPublicConfig(ctx context.Context, websiteID uuid.UUID) (domain.RecorderPublicConfig, error) {
	if websiteID == uuid.Nil {
		return domain.RecorderPublicConfig{}, domain.ErrValidation
	}
	var enabled bool
	var rawCfg []byte
	err := s.pool.QueryRow(ctx, `
		SELECT recorder_enabled, replay_config
		FROM websites
		WHERE website_id = $1
	`, websiteID).Scan(&enabled, &rawCfg)
	if err != nil {
		return domain.RecorderPublicConfig{}, mapPGError(err)
	}
	cfg, err := unmarshalReplayConfig(rawCfg)
	if err != nil {
		return domain.RecorderPublicConfig{}, err
	}
	return domain.RecorderPublicConfig{
		Enabled:           enabled,
		ReplayEnabled:     cfg.ReplayEnabled,
		HeatmapEnabled:    cfg.HeatmapEnabled,
		SampleRate:        cfg.SampleRate,
		HeatmapSampleRate: cfg.HeatmapSampleRate,
		MaskLevel:         cfg.MaskLevel,
		MaxDuration:       cfg.MaxDuration,
		BlockSelector:     cfg.BlockSelector,
	}, nil
}

// RecordReplayChunk persists a gzip-compressed session replay chunk in session_replays.
func (s *Store) RecordReplayChunk(ctx context.Context, chunk domain.ReplayChunkInput) error {
	if chunk.WebsiteID == uuid.Nil || chunk.VisitID == uuid.Nil || chunk.SessionID == uuid.Nil ||
		chunk.ChunkIndex < 0 || chunk.ChunkIndex > domain.MaxReplayChunkIndex || chunk.EventCount < 0 {
		return domain.ErrValidation
	}

	rawEvents := chunk.Events
	if len(bytes.TrimSpace(rawEvents)) == 0 {
		rawEvents = []byte("[]")
	}
	compressed, err := ensureGzippedJSON(rawEvents)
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

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO sessions (session_id, website_id, browser, os, device, country, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (session_id) DO NOTHING
	`, chunk.SessionID, chunk.WebsiteID,
		domain.TruncateRunes(chunk.Browser, 20),
		domain.TruncateRunes(chunk.OS, 20),
		domain.TruncateRunes(chunk.Device, 20),
		domain.TruncateRunes(chunk.Country, 2),
		createdAt,
	); err != nil {
		return mapPGError(err)
	}

	var ownerWebsiteID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT website_id FROM sessions WHERE session_id = $1`, chunk.SessionID).Scan(&ownerWebsiteID); err != nil {
		return mapPGError(err)
	}
	if ownerWebsiteID != chunk.WebsiteID {
		return fmt.Errorf("%w: session does not belong to website", domain.ErrValidation)
	}

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, replayVisitLockKey(chunk.WebsiteID, chunk.VisitID)); err != nil {
		return mapPGError(err)
	}

	var existingBytes int64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(OCTET_LENGTH(events)), 0)::bigint
		FROM session_replays
		WHERE website_id = $1 AND visit_id = $2 AND chunk_index <> $3
	`, chunk.WebsiteID, chunk.VisitID, chunk.ChunkIndex).Scan(&existingBytes); err != nil {
		return mapPGError(err)
	}
	if existingBytes+int64(len(compressed)) > domain.MaxReplayVisitBytes {
		return fmt.Errorf("%w: replay visit exceeds %d bytes", domain.ErrValidation, domain.MaxReplayVisitBytes)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO session_replays (
			replay_id, website_id, visit_id, session_id, chunk_index,
			event_count, events, started_at, ended_at, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT (website_id, visit_id, chunk_index) DO UPDATE SET
			event_count = EXCLUDED.event_count,
			events      = EXCLUDED.events,
			started_at  = LEAST(session_replays.started_at, EXCLUDED.started_at),
			ended_at    = GREATEST(session_replays.ended_at, EXCLUDED.ended_at)
	`, replayID, chunk.WebsiteID, chunk.VisitID, chunk.SessionID, chunk.ChunkIndex,
		chunk.EventCount, compressed, startedAt, endedAt, createdAt,
	); err != nil {
		return mapPGError(err)
	}

	return tx.Commit(ctx)
}

const replaySummaryBaseCTE = `
	WITH grouped AS (
		SELECT
			sr.visit_id AS replay_id,
			sr.visit_id,
			(ARRAY_AGG(sr.session_id ORDER BY sr.chunk_index ASC))[1] AS session_id,
			sr.website_id,
			COALESCE(SUM(sr.event_count), 0)::int AS event_count,
			COUNT(*)::int AS chunk_count,
			GREATEST(0, FLOOR(EXTRACT(EPOCH FROM (MAX(sr.ended_at) - MIN(sr.started_at)))))::bigint AS duration_seconds,
			MIN(sr.started_at) AS started_at,
			MAX(sr.ended_at) AS ended_at,
			COALESCE(MAX(s.browser), '') AS browser,
			COALESCE(MAX(s.os), '') AS os,
			COALESCE(MAX(s.device), '') AS device,
			COALESCE(BTRIM(MAX(s.country)), '') AS country,
			COALESCE((
				SELECT we.url_path
				FROM website_events we
				WHERE we.website_id = sr.website_id
				  AND we.visit_id = sr.visit_id
				ORDER BY (we.event_type = 1) DESC, we.created_at ASC
				LIMIT 1
			), '') AS entry_page,
			BOOL_OR(sv.saved_replay_id IS NOT NULL) AS is_saved,
			COALESCE(MAX(sv.name), '') AS saved_name,
			COALESCE(MAX(sv.notes), '') AS saved_notes
		FROM session_replays sr
		LEFT JOIN sessions s ON s.session_id = sr.session_id AND s.website_id = sr.website_id
		LEFT JOIN saved_replays sv ON sv.website_id = sr.website_id AND sv.visit_id = sr.visit_id
		WHERE sr.website_id = %s
		%s
		GROUP BY sr.website_id, sr.visit_id
	)
`

func scanReplaySummary(scanner interface{ Scan(...any) error }) (domain.ReplaySummary, error) {
	var r domain.ReplaySummary
	err := scanner.Scan(
		&r.ReplayID, &r.VisitID, &r.SessionID, &r.WebsiteID,
		&r.EventCount, &r.ChunkCount, &r.DurationSeconds,
		&r.StartedAt, &r.EndedAt,
		&r.Browser, &r.OS, &r.Device, &r.Country, &r.EntryPage,
		&r.IsSaved, &r.SavedName, &r.SavedNotes,
	)
	return r, err
}

// ListReplays returns paginated session replay summaries grouped by visit_id.
func (s *Store) ListReplays(ctx context.Context, q domain.ReplayListQuery) (domain.ReplayListResult, error) {
	if q.WebsiteID == uuid.Nil {
		return domain.ReplayListResult{}, domain.ErrValidation
	}
	page := q.Page
	if page <= 0 {
		page = 1
	}
	limit, offset := normalizePagePagination(page, q.PageSize)

	var ab argBuilder
	wPh := ab.add(q.WebsiteID)

	var cteConds []string
	var outerConds []string
	if q.StartAt != nil || q.EndAt != nil {
		subConds := []string{fmt.Sprintf("sr_f.website_id = %s", wPh)}
		if q.StartAt != nil {
			sPh := ab.add(*q.StartAt)
			subConds = append(subConds, fmt.Sprintf("sr_f.started_at >= %s", sPh))
			outerConds = append(outerConds, fmt.Sprintf("started_at >= %s", sPh))
		}
		if q.EndAt != nil {
			ePh := ab.add(*q.EndAt)
			subConds = append(subConds, fmt.Sprintf("sr_f.started_at <= %s", ePh))
			outerConds = append(outerConds, fmt.Sprintf("started_at <= %s", ePh))
		}
		cteConds = append(cteConds, fmt.Sprintf(
			"AND sr.visit_id IN (SELECT sr_f.visit_id FROM session_replays sr_f WHERE %s)",
			strings.Join(subConds, " AND "),
		))
	}
	if dev := strings.TrimSpace(q.Device); dev != "" {
		outerConds = append(outerConds, fmt.Sprintf("device = %s", ab.add(dev)))
	}
	if q.SavedOnly {
		outerConds = append(outerConds, "is_saved = TRUE")
	}
	if search := strings.TrimSpace(q.Search); search != "" {
		schPh := ab.add("%" + escapeLike(search) + "%")
		outerConds = append(outerConds, fmt.Sprintf(
			`(saved_name ILIKE %s ESCAPE '\' OR saved_notes ILIKE %s ESCAPE '\' OR entry_page ILIKE %s ESCAPE '\' OR browser ILIKE %s ESCAPE '\' OR os ILIKE %s ESCAPE '\' OR country ILIKE %s ESCAPE '\' OR visit_id::text ILIKE %s ESCAPE '\')`,
			schPh, schPh, schPh, schPh, schPh, schPh, schPh,
		))
	}

	outerWhere := ""
	if len(outerConds) > 0 {
		outerWhere = "WHERE " + strings.Join(outerConds, " AND ")
	}

	cte := fmt.Sprintf(replaySummaryBaseCTE, wPh, strings.Join(cteConds, " "))
	countQuery := fmt.Sprintf("%s SELECT COUNT(*)::bigint FROM grouped %s", cte, outerWhere)

	var total int
	if err := s.pool.QueryRow(ctx, countQuery, ab.args...).Scan(&total); err != nil {
		return domain.ReplayListResult{}, mapPGError(err)
	}
	if total == 0 {
		return domain.ReplayListResult{
			Data:     []domain.ReplaySummary{},
			Total:    0,
			Page:     page,
			PageSize: limit,
		}, nil
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)
	dataQuery := fmt.Sprintf(`
		%s
		SELECT replay_id, visit_id, session_id, website_id,
		       event_count, chunk_count, duration_seconds,
		       started_at, ended_at,
		       browser, os, device, country, entry_page,
		       is_saved, saved_name, saved_notes
		FROM grouped
		%s
		ORDER BY started_at DESC, visit_id ASC
		LIMIT %s OFFSET %s
	`, cte, outerWhere, limPh, offPh)

	rows, err := s.pool.Query(ctx, dataQuery, ab.args...)
	if err != nil {
		return domain.ReplayListResult{}, mapPGError(err)
	}
	defer rows.Close()

	out := make([]domain.ReplaySummary, 0, limit)
	for rows.Next() {
		r, err := scanReplaySummary(rows)
		if err != nil {
			return domain.ReplayListResult{}, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return domain.ReplayListResult{}, err
	}

	return domain.ReplayListResult{
		Data:     out,
		Total:    total,
		Page:     page,
		PageSize: limit,
	}, nil
}

// GetReplayByVisit returns the replay summary and merged decompressed events for a visit.
func (s *Store) GetReplayByVisit(ctx context.Context, websiteID, visitID uuid.UUID) (domain.ReplayDetail, error) {
	if websiteID == uuid.Nil || visitID == uuid.Nil {
		return domain.ReplayDetail{}, domain.ErrValidation
	}

	var ab argBuilder
	wPh := ab.add(websiteID)
	vPh := ab.add(visitID)
	cte := fmt.Sprintf(replaySummaryBaseCTE, wPh, fmt.Sprintf("AND sr.visit_id = %s", vPh))

	summaryQuery := fmt.Sprintf(`
		%s
		SELECT replay_id, visit_id, session_id, website_id,
		       event_count, chunk_count, duration_seconds,
		       started_at, ended_at,
		       browser, os, device, country, entry_page,
		       is_saved, saved_name, saved_notes
		FROM grouped
	`, cte)

	summary, err := scanReplaySummary(s.pool.QueryRow(ctx, summaryQuery, ab.args...))
	if err != nil {
		return domain.ReplayDetail{}, mapPGError(err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT events
		FROM session_replays
		WHERE website_id = $1 AND visit_id = $2
		ORDER BY chunk_index ASC
	`, websiteID, visitID)
	if err != nil {
		return domain.ReplayDetail{}, mapPGError(err)
	}
	defer rows.Close()

	events := []json.RawMessage{}
	var totalDecompressed int64
	for rows.Next() {
		if len(events) >= domain.MaxReplayReadEvents {
			break
		}
		var compressed []byte
		if err := rows.Scan(&compressed); err != nil {
			return domain.ReplayDetail{}, err
		}
		chunkEvents, plainLen, err := decodeReplayChunkEventsWithSize(compressed)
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
		if len(chunkEvents) > remaining {
			chunkEvents = chunkEvents[:remaining]
		}
		events = append(events, chunkEvents...)
		if len(events) >= domain.MaxReplayReadEvents {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return domain.ReplayDetail{}, err
	}

	return domain.ReplayDetail{
		Summary: summary,
		Events:  events,
	}, nil
}

// DeleteReplayByVisit removes all replay chunks and saved bookmark rows for a visit.
func (s *Store) DeleteReplayByVisit(ctx context.Context, websiteID, visitID uuid.UUID) error {
	if websiteID == uuid.Nil || visitID == uuid.Nil {
		return domain.ErrValidation
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	savedTag, err := tx.Exec(ctx, `DELETE FROM saved_replays WHERE website_id = $1 AND visit_id = $2`, websiteID, visitID)
	if err != nil {
		return mapPGError(err)
	}
	chunksTag, err := tx.Exec(ctx, `DELETE FROM session_replays WHERE website_id = $1 AND visit_id = $2`, websiteID, visitID)
	if err != nil {
		return mapPGError(err)
	}
	if savedTag.RowsAffected() == 0 && chunksTag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return tx.Commit(ctx)
}

// SaveReplay bookmarks a visit's replay with optional name and notes.
func (s *Store) SaveReplay(ctx context.Context, saved domain.SavedReplay) (domain.SavedReplay, error) {
	if saved.WebsiteID == uuid.Nil || saved.VisitID == uuid.Nil {
		return domain.SavedReplay{}, domain.ErrValidation
	}
	if saved.ID == uuid.Nil {
		saved.ID = uuid.New()
	}
	if saved.CreatedAt.IsZero() {
		saved.CreatedAt = time.Now().UTC()
	}

	sessionID := saved.SessionID
	if sessionID == uuid.Nil {
		err := s.pool.QueryRow(ctx, `
			SELECT session_id
			FROM session_replays
			WHERE website_id = $1 AND visit_id = $2
			ORDER BY chunk_index ASC
			LIMIT 1
		`, saved.WebsiteID, saved.VisitID).Scan(&sessionID)
		if err != nil {
			return domain.SavedReplay{}, mapPGError(err)
		}
	} else {
		var ownerWebsiteID uuid.UUID
		if err := s.pool.QueryRow(ctx, `SELECT website_id FROM sessions WHERE session_id = $1`, sessionID).Scan(&ownerWebsiteID); err != nil {
			return domain.SavedReplay{}, mapPGError(err)
		}
		if ownerWebsiteID != saved.WebsiteID {
			return domain.SavedReplay{}, fmt.Errorf("%w: session does not belong to website", domain.ErrValidation)
		}
	}

	var out domain.SavedReplay
	err := s.pool.QueryRow(ctx, `
		INSERT INTO saved_replays (
			saved_replay_id, website_id, visit_id, session_id, user_id, name, notes, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (website_id, visit_id) DO UPDATE SET
			name    = EXCLUDED.name,
			notes   = EXCLUDED.notes,
			user_id = COALESCE(EXCLUDED.user_id, saved_replays.user_id)
		RETURNING saved_replay_id, website_id, visit_id, session_id, user_id, name, notes, created_at
	`,
		saved.ID, saved.WebsiteID, saved.VisitID, sessionID, saved.UserID,
		domain.TruncateRunes(strings.TrimSpace(saved.Name), 100),
		domain.TruncateRunes(strings.TrimSpace(saved.Notes), 500),
		saved.CreatedAt,
	).Scan(
		&out.ID, &out.WebsiteID, &out.VisitID, &out.SessionID,
		&out.UserID, &out.Name, &out.Notes, &out.CreatedAt,
	)
	return out, mapPGError(err)
}

// UnsaveReplay removes a bookmark from saved_replays for a website visit.
func (s *Store) UnsaveReplay(ctx context.Context, websiteID, visitID uuid.UUID) error {
	if websiteID == uuid.Nil || visitID == uuid.Nil {
		return domain.ErrValidation
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM saved_replays WHERE website_id = $1 AND visit_id = $2`, websiteID, visitID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// RecordHeatmapEvents validates and batch-inserts click and scroll heatmap events.
func (s *Store) RecordHeatmapEvents(ctx context.Context, events []domain.HeatmapEventInput) error {
	if len(events) == 0 {
		return nil
	}

	now := time.Now().UTC()
	batchSessions := make(map[uuid.UUID]uuid.UUID, len(events))
	for _, ev := range events {
		if ev.WebsiteID == uuid.Nil || ev.SessionID == uuid.Nil || ev.VisitID == uuid.Nil || !domain.IsValidHeatmapEventType(ev.EventType) {
			return domain.ErrValidation
		}
		if prevSite, exists := batchSessions[ev.SessionID]; exists && prevSite != ev.WebsiteID {
			return fmt.Errorf("%w: session cannot span multiple websites", domain.ErrValidation)
		}
		batchSessions[ev.SessionID] = ev.WebsiteID
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	type hmSessionSeed struct {
		SessionID uuid.UUID
		WebsiteID uuid.UUID
		Device    string
		CreatedAt time.Time
	}
	sessOrder := make([]uuid.UUID, 0, len(events))
	sessMap := make(map[uuid.UUID]hmSessionSeed, len(events))
	for _, ev := range events {
		if _, ok := sessMap[ev.SessionID]; ok {
			continue
		}
		ts := ev.CreatedAt
		if ts.IsZero() {
			ts = now
		}
		sessOrder = append(sessOrder, ev.SessionID)
		sessMap[ev.SessionID] = hmSessionSeed{
			SessionID: ev.SessionID,
			WebsiteID: ev.WebsiteID,
			Device:    domain.TruncateRunes(ev.Device, 20),
			CreatedAt: ts,
		}
	}

	var bSess pgx.Batch
	for _, sid := range sessOrder {
		seed := sessMap[sid]
		bSess.Queue(`
			INSERT INTO sessions (session_id, website_id, device, created_at)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (session_id) DO NOTHING
		`, seed.SessionID, seed.WebsiteID, seed.Device, seed.CreatedAt)
	}
	if err := executeBatch(ctx, tx, &bSess); err != nil {
		return err
	}

	ownerRows, err := tx.Query(ctx, `SELECT session_id, website_id FROM sessions WHERE session_id = ANY($1)`, sessOrder)
	if err != nil {
		return mapPGError(err)
	}
	ownerCount := 0
	for ownerRows.Next() {
		var sid, ownerSiteID uuid.UUID
		if err := ownerRows.Scan(&sid, &ownerSiteID); err != nil {
			ownerRows.Close()
			return err
		}
		ownerCount++
		if seed, ok := sessMap[sid]; !ok || ownerSiteID != seed.WebsiteID {
			ownerRows.Close()
			return fmt.Errorf("%w: session does not belong to website", domain.ErrValidation)
		}
	}
	if err := ownerRows.Err(); err != nil {
		ownerRows.Close()
		return err
	}
	ownerRows.Close()
	if ownerCount != len(sessOrder) {
		return fmt.Errorf("%w: missing session row", domain.ErrValidation)
	}

	var b pgx.Batch
	for _, ev := range events {
		id := ev.HeatmapID
		if id == uuid.Nil {
			id = uuid.New()
		}
		ts := ev.CreatedAt
		if ts.IsZero() {
			ts = now
		}
		scrollPct := ev.ScrollPct
		if scrollPct < 0 {
			scrollPct = 0
		} else if scrollPct > 100 {
			scrollPct = 100
		}
		b.Queue(`
			INSERT INTO heatmap_events (
				heatmap_id, website_id, session_id, visit_id, url_path, event_type,
				x, y, viewport_w, viewport_h, scroll_pct, selector, device, created_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		`,
			id, ev.WebsiteID, ev.SessionID, ev.VisitID,
			domain.TruncateRunes(ev.URLPath, 500), ev.EventType,
			ev.X, ev.Y, ev.ViewportW, ev.ViewportH, scrollPct,
			domain.TruncateRunes(ev.Selector, 200), domain.TruncateRunes(ev.Device, 20), ts,
		)
	}

	if err := executeBatch(ctx, tx, &b); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListHeatmapPages returns top URL paths by click and scroll heatmap activity.
func (s *Store) ListHeatmapPages(
	ctx context.Context,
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

	var ab argBuilder
	wPh := ab.add(websiteID)
	sPh := ab.add(startAt)
	ePh := ab.add(endAt)
	devClause := ""
	if dev := strings.TrimSpace(device); dev != "" {
		devClause = fmt.Sprintf("AND device = %s", ab.add(dev))
	}
	limPh := ab.add(limit)

	query := fmt.Sprintf(`
		SELECT
			url_path,
			COALESCE(SUM(CASE WHEN event_type = 1 THEN 1 ELSE 0 END), 0)::bigint AS clicks,
			COALESCE(SUM(CASE WHEN event_type = 2 THEN 1 ELSE 0 END), 0)::bigint AS scrolls,
			COALESCE(AVG(CASE WHEN event_type = 2 THEN LEAST(100, GREATEST(0, scroll_pct)) END), 0)::double precision AS avg_scroll_pct
		FROM heatmap_events
		WHERE website_id = %s
		  AND created_at BETWEEN %s AND %s
		  %s
		GROUP BY url_path
		ORDER BY clicks DESC, scrolls DESC, url_path ASC
		LIMIT %s
	`, wPh, sPh, ePh, devClause, limPh)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.HeatmapPageRow{}
	for rows.Next() {
		var r domain.HeatmapPageRow
		if err := rows.Scan(&r.URLPath, &r.Clicks, &r.Scrolls, &r.AvgScrollPct); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetHeatmapSummary aggregates binned click coordinates (40x40 virtual 100-pct grid),
// scroll depth bands, and top clicked selectors for a specific URL path.
func (s *Store) GetHeatmapSummary(
	ctx context.Context,
	websiteID uuid.UUID,
	urlPath string,
	startAt, endAt time.Time,
	device string,
) (domain.HeatmapSummary, error) {
	if websiteID == uuid.Nil {
		return domain.HeatmapSummary{}, domain.ErrValidation
	}

	var ab argBuilder
	wPh := ab.add(websiteID)
	pPh := ab.add(urlPath)
	sPh := ab.add(startAt)
	ePh := ab.add(endAt)
	devClause := ""
	if dev := strings.TrimSpace(device); dev != "" {
		devClause = fmt.Sprintf("AND device = %s", ab.add(dev))
	}

	out := domain.HeatmapSummary{
		URLPath:      urlPath,
		Buckets:      []domain.HeatmapBucket{},
		ScrollBands:  make([]domain.HeatmapScrollBand, 4),
		TopSelectors: []domain.HeatmapSelectorCount{},
	}

	var b0, b25, b50, b75 int64
	totalsQuery := fmt.Sprintf(`
		SELECT
			COALESCE(SUM(CASE WHEN event_type = 1 THEN 1 ELSE 0 END), 0)::bigint AS total_clicks,
			COALESCE(SUM(CASE WHEN event_type = 2 THEN 1 ELSE 0 END), 0)::bigint AS total_scrolls,
			COALESCE(AVG(CASE WHEN event_type = 2 THEN LEAST(100, GREATEST(0, scroll_pct)) END), 0)::double precision AS avg_scroll_pct,
			COALESCE(SUM(CASE WHEN event_type = 2 AND LEAST(100, GREATEST(0, scroll_pct)) < 25 THEN 1 ELSE 0 END), 0)::bigint AS band_0_25,
			COALESCE(SUM(CASE WHEN event_type = 2 AND LEAST(100, GREATEST(0, scroll_pct)) >= 25 AND LEAST(100, GREATEST(0, scroll_pct)) < 50 THEN 1 ELSE 0 END), 0)::bigint AS band_25_50,
			COALESCE(SUM(CASE WHEN event_type = 2 AND LEAST(100, GREATEST(0, scroll_pct)) >= 50 AND LEAST(100, GREATEST(0, scroll_pct)) < 75 THEN 1 ELSE 0 END), 0)::bigint AS band_50_75,
			COALESCE(SUM(CASE WHEN event_type = 2 AND LEAST(100, GREATEST(0, scroll_pct)) >= 75 THEN 1 ELSE 0 END), 0)::bigint AS band_75_100
		FROM heatmap_events
		WHERE website_id = %s
		  AND url_path = %s
		  AND created_at BETWEEN %s AND %s
		  %s
	`, wPh, pPh, sPh, ePh, devClause)

	if err := s.pool.QueryRow(ctx, totalsQuery, ab.args...).Scan(
		&out.TotalClicks, &out.TotalScrolls, &out.AvgScrollPct,
		&b0, &b25, &b50, &b75,
	); err != nil {
		return domain.HeatmapSummary{}, mapPGError(err)
	}
	out.ScrollBands = []domain.HeatmapScrollBand{
		{Band: "0-25%", Count: b0},
		{Band: "25-50%", Count: b25},
		{Band: "50-75%", Count: b50},
		{Band: "75-100%", Count: b75},
	}

	bucketsQuery := fmt.Sprintf(`
		WITH clicks AS (
			SELECT
				CASE
					WHEN viewport_w > 0 THEN LEAST(39, GREATEST(0, FLOOR((x::double precision / viewport_w::double precision) * 40.0)))::int
					ELSE LEAST(39, GREATEST(0, FLOOR((LEAST(100, GREATEST(0, x))::double precision / 100.0) * 40.0)))::int
				END AS bx,
				CASE
					WHEN viewport_h > 0 THEN LEAST(39, GREATEST(0, FLOOR((y::double precision / viewport_h::double precision) * 40.0)))::int
					ELSE LEAST(39, GREATEST(0, FLOOR((LEAST(100, GREATEST(0, y))::double precision / 100.0) * 40.0)))::int
				END AS by
			FROM heatmap_events
			WHERE website_id = %s
			  AND url_path = %s
			  AND event_type = 1
			  AND created_at BETWEEN %s AND %s
			  %s
		)
		SELECT (bx * 100 / 40)::int AS x_pct, (by * 100 / 40)::int AS y_pct, COUNT(*)::bigint AS cnt
		FROM clicks
		GROUP BY bx, by
		ORDER BY cnt DESC, x_pct ASC, y_pct ASC
		LIMIT 1600
	`, wPh, pPh, sPh, ePh, devClause)

	bRows, err := s.pool.Query(ctx, bucketsQuery, ab.args...)
	if err != nil {
		return domain.HeatmapSummary{}, mapPGError(err)
	}
	for bRows.Next() {
		var bk domain.HeatmapBucket
		if err := bRows.Scan(&bk.XPct, &bk.YPct, &bk.Count); err != nil {
			bRows.Close()
			return domain.HeatmapSummary{}, err
		}
		out.Buckets = append(out.Buckets, bk)
	}
	if err := bRows.Err(); err != nil {
		bRows.Close()
		return domain.HeatmapSummary{}, err
	}
	bRows.Close()

	selQuery := fmt.Sprintf(`
		SELECT selector, COUNT(*)::bigint AS cnt
		FROM heatmap_events
		WHERE website_id = %s
		  AND url_path = %s
		  AND event_type = 1
		  AND selector <> ''
		  AND created_at BETWEEN %s AND %s
		  %s
		GROUP BY selector
		ORDER BY cnt DESC, selector ASC
		LIMIT 20
	`, wPh, pPh, sPh, ePh, devClause)

	sRows, err := s.pool.Query(ctx, selQuery, ab.args...)
	if err != nil {
		return domain.HeatmapSummary{}, mapPGError(err)
	}
	defer sRows.Close()
	for sRows.Next() {
		var sc domain.HeatmapSelectorCount
		if err := sRows.Scan(&sc.Selector, &sc.Count); err != nil {
			return domain.HeatmapSummary{}, err
		}
		out.TopSelectors = append(out.TopSelectors, sc)
	}
	if err := sRows.Err(); err != nil {
		return domain.HeatmapSummary{}, err
	}

	return out, nil
}

// AcquireErrorRateQuota atomically increments the per-minute error ingestion counter for websiteID.
func (s *Store) AcquireErrorRateQuota(
	ctx context.Context,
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

	var count int
	err := s.pool.QueryRow(ctx, `
		INSERT INTO error_rate_limits (website_id, bucket_minute, request_count)
		VALUES ($1, $2, 1)
		ON CONFLICT (website_id, bucket_minute) DO UPDATE
		SET request_count = error_rate_limits.request_count + 1
		WHERE error_rate_limits.request_count < $3
		RETURNING request_count
	`, websiteID, bucket, limit).Scan(&count)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, limit, nil
	}
	if err != nil {
		return false, 0, mapPGError(err)
	}
	return true, count, nil
}

// RecordErrorEvent upserts the deduplicated error_issues row and inserts the error_events row.
func (s *Store) RecordErrorEvent(
	ctx context.Context,
	input domain.ErrorEventInput,
) (domain.ErrorIssue, domain.ErrorEvent, error) {
	if input.WebsiteID == uuid.Nil {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, domain.ErrValidation
	}

	errType := domain.TruncateRunes(input.ErrorType, 120)
	msg := domain.TruncateRunes(input.Message, domain.MaxErrorMessageRunes)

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
	severity := domain.TruncateRunes(strings.TrimSpace(input.Severity), 20)
	if severity == "" {
		severity = "error"
	}

	frames := input.Frames
	if frames == nil {
		frames = []domain.ErrorFrame{}
	}
	framesJSON, err := json.Marshal(frames)
	if err != nil {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, err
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

	urlPath := domain.TruncateRunes(input.URLPath, 500)
	browser := domain.TruncateRunes(input.Browser, 20)
	osName := domain.TruncateRunes(input.OS, 20)
	device := domain.TruncateRunes(input.Device, 20)
	country := domain.TruncateRunes(input.Country, 2)
	release := domain.TruncateRunes(input.Release, 100)
	env := domain.TruncateRunes(input.Environment, 50)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if input.SessionID != nil && *input.SessionID != uuid.Nil {
		if _, err := tx.Exec(ctx, `
			INSERT INTO sessions (session_id, website_id, browser, os, device, country, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (session_id) DO NOTHING
		`, *input.SessionID, input.WebsiteID, browser, osName, device, country, createdAt); err != nil {
			return domain.ErrorIssue{}, domain.ErrorEvent{}, mapPGError(err)
		}
		var ownerWebsiteID uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT website_id FROM sessions WHERE session_id = $1`, *input.SessionID).Scan(&ownerWebsiteID); err != nil {
			return domain.ErrorIssue{}, domain.ErrorEvent{}, mapPGError(err)
		}
		if ownerWebsiteID != input.WebsiteID {
			return domain.ErrorIssue{}, domain.ErrorEvent{}, fmt.Errorf("%w: session does not belong to website", domain.ErrValidation)
		}
	}

	issueRow := tx.QueryRow(ctx, `
		INSERT INTO error_issues (
			issue_id, website_id, fingerprint, error_type, message, sample_stack,
			status, first_seen_at, last_seen_at, occurrences
		) VALUES ($1,$2,$3,$4,$5,$6,'unresolved',$7,$7,1)
		ON CONFLICT (website_id, fingerprint) DO UPDATE SET
			error_type   = CASE WHEN error_issues.error_type = '' THEN EXCLUDED.error_type ELSE error_issues.error_type END,
			message      = CASE WHEN error_issues.message = '' THEN EXCLUDED.message ELSE error_issues.message END,
			sample_stack = CASE WHEN error_issues.sample_stack = '' THEN EXCLUDED.sample_stack ELSE error_issues.sample_stack END,
			last_seen_at = GREATEST(error_issues.last_seen_at, EXCLUDED.last_seen_at),
			occurrences  = error_issues.occurrences + 1,
			status       = CASE WHEN error_issues.status = 'resolved' THEN 'unresolved' ELSE error_issues.status END,
			resolved_at  = CASE WHEN error_issues.status = 'resolved' THEN NULL ELSE error_issues.resolved_at END,
			resolved_by  = CASE WHEN error_issues.status = 'resolved' THEN NULL ELSE error_issues.resolved_by END
		RETURNING issue_id, website_id, fingerprint, error_type, message, sample_stack,
		          status, first_seen_at, last_seen_at, occurrences, resolved_at, resolved_by
	`, domain.DeterministicIssueID(input.WebsiteID, fp), input.WebsiteID, fp, errType, msg, input.SampleStack, createdAt)

	issue, err := scanErrorIssue(issueRow)
	if err != nil {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, mapPGError(err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO error_events (
			error_event_id, issue_id, website_id, session_id, visit_id,
			url_path, browser, os, device, country,
			release, environment, severity, message,
			frames, breadcrumbs, context, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
	`,
		eventID, issue.ID, input.WebsiteID, input.SessionID, input.VisitID,
		urlPath, browser, osName, device, country,
		release, env, severity, msg,
		framesJSON, breadcrumbsJSON, contextJSON, createdAt,
	); err != nil {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, mapPGError(err)
	}

	if err := tx.Commit(ctx); err != nil {
		return domain.ErrorIssue{}, domain.ErrorEvent{}, err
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
		Breadcrumbs: breadcrumbsJSON,
		Context:     contextJSON,
		CreatedAt:   createdAt,
	}
	return issue, ev, nil
}

const errorIssueCols = `issue_id, website_id, fingerprint, error_type, message, sample_stack, status, first_seen_at, last_seen_at, occurrences, resolved_at, resolved_by`

func scanErrorIssue(scanner interface{ Scan(...any) error }) (domain.ErrorIssue, error) {
	var issue domain.ErrorIssue
	err := scanner.Scan(
		&issue.ID, &issue.WebsiteID, &issue.Fingerprint, &issue.ErrorType, &issue.Message,
		&issue.SampleStack, &issue.Status, &issue.FirstSeenAt, &issue.LastSeenAt,
		&issue.Occurrences, &issue.ResolvedAt, &issue.ResolvedBy,
	)
	if err != nil {
		return domain.ErrorIssue{}, err
	}
	issue.Fingerprint = strings.TrimSpace(issue.Fingerprint)
	return issue, nil
}

// ListErrorIssues returns paginated error issues filtered by status, date range, and search.
func (s *Store) ListErrorIssues(ctx context.Context, q domain.ErrorListQuery) (domain.ErrorListResult, error) {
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
	limit, offset := normalizePagePagination(page, q.PageSize)

	var ab argBuilder
	conds := []string{fmt.Sprintf("website_id = %s", ab.add(q.WebsiteID))}
	if q.Status != "" {
		conds = append(conds, fmt.Sprintf("status = %s", ab.add(q.Status)))
	}
	if q.StartAt != nil {
		conds = append(conds, fmt.Sprintf("last_seen_at >= %s", ab.add(*q.StartAt)))
	}
	if q.EndAt != nil {
		conds = append(conds, fmt.Sprintf("last_seen_at <= %s", ab.add(*q.EndAt)))
	}
	if search := strings.TrimSpace(q.Search); search != "" {
		schPh := ab.add("%" + escapeLike(search) + "%")
		conds = append(conds, fmt.Sprintf(
			`(error_type ILIKE %s ESCAPE '\' OR message ILIKE %s ESCAPE '\' OR sample_stack ILIKE %s ESCAPE '\')`,
			schPh, schPh, schPh,
		))
	}

	whereClause := strings.Join(conds, " AND ")
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*)::bigint FROM error_issues WHERE `+whereClause, ab.args...).Scan(&total); err != nil {
		return domain.ErrorListResult{}, mapPGError(err)
	}
	if total == 0 {
		return domain.ErrorListResult{
			Data:     []domain.ErrorIssue{},
			Total:    0,
			Page:     page,
			PageSize: limit,
		}, nil
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT %s
		FROM error_issues
		WHERE %s
		ORDER BY last_seen_at DESC, issue_id ASC
		LIMIT %s OFFSET %s
	`, errorIssueCols, whereClause, limPh, offPh), ab.args...)
	if err != nil {
		return domain.ErrorListResult{}, mapPGError(err)
	}
	defer rows.Close()

	out := make([]domain.ErrorIssue, 0, limit)
	for rows.Next() {
		issue, err := scanErrorIssue(rows)
		if err != nil {
			return domain.ErrorListResult{}, err
		}
		out = append(out, issue)
	}
	if err := rows.Err(); err != nil {
		return domain.ErrorListResult{}, err
	}

	return domain.ErrorListResult{
		Data:     out,
		Total:    total,
		Page:     page,
		PageSize: limit,
	}, nil
}

// GetErrorIssue returns a single error issue belonging to websiteID.
func (s *Store) GetErrorIssue(ctx context.Context, websiteID, issueID uuid.UUID) (domain.ErrorIssue, error) {
	if websiteID == uuid.Nil || issueID == uuid.Nil {
		return domain.ErrorIssue{}, domain.ErrValidation
	}
	row := s.pool.QueryRow(ctx, `
		SELECT `+errorIssueCols+`
		FROM error_issues
		WHERE website_id = $1 AND issue_id = $2
	`, websiteID, issueID)
	issue, err := scanErrorIssue(row)
	return issue, mapPGError(err)
}

// ListErrorEventsByIssue returns paginated error occurrences for an issue.
func (s *Store) ListErrorEventsByIssue(
	ctx context.Context,
	websiteID, issueID uuid.UUID,
	page, pageSize int,
) ([]domain.ErrorEvent, int, error) {
	if websiteID == uuid.Nil || issueID == uuid.Nil {
		return nil, 0, domain.ErrValidation
	}
	if page <= 0 {
		page = 1
	}
	limit, offset := normalizePagePagination(page, pageSize)

	var total int
	if err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*)::bigint
		FROM error_events
		WHERE website_id = $1 AND issue_id = $2
	`, websiteID, issueID).Scan(&total); err != nil {
		return nil, 0, mapPGError(err)
	}
	if total == 0 {
		return []domain.ErrorEvent{}, 0, nil
	}

	rows, err := s.pool.Query(ctx, `
		SELECT error_event_id, issue_id, website_id, session_id, visit_id,
		       url_path, browser, os, device, BTRIM(country),
		       release, environment, severity, message,
		       frames, breadcrumbs, context, created_at
		FROM error_events
		WHERE website_id = $1 AND issue_id = $2
		ORDER BY created_at DESC, error_event_id ASC
		LIMIT $3 OFFSET $4
	`, websiteID, issueID, limit, offset)
	if err != nil {
		return nil, 0, mapPGError(err)
	}
	defer rows.Close()

	out := make([]domain.ErrorEvent, 0, limit)
	for rows.Next() {
		var ev domain.ErrorEvent
		var rawFrames, rawBreadcrumbs, rawContext []byte
		if err := rows.Scan(
			&ev.ID, &ev.IssueID, &ev.WebsiteID, &ev.SessionID, &ev.VisitID,
			&ev.URLPath, &ev.Browser, &ev.OS, &ev.Device, &ev.Country,
			&ev.Release, &ev.Environment, &ev.Severity, &ev.Message,
			&rawFrames, &rawBreadcrumbs, &rawContext, &ev.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		if len(rawFrames) > 0 {
			if err := json.Unmarshal(rawFrames, &ev.Frames); err != nil {
				return nil, 0, fmt.Errorf("unmarshal error frames: %w", err)
			}
		}
		if ev.Frames == nil {
			ev.Frames = []domain.ErrorFrame{}
		}
		if len(rawBreadcrumbs) > 0 {
			ev.Breadcrumbs = json.RawMessage(rawBreadcrumbs)
		} else {
			ev.Breadcrumbs = json.RawMessage("[]")
		}
		if len(rawContext) > 0 {
			ev.Context = json.RawMessage(rawContext)
		} else {
			ev.Context = json.RawMessage("{}")
		}
		out = append(out, ev)
	}
	return out, total, rows.Err()
}

// UpdateErrorIssueStatus updates an issue's workflow status (unresolved, resolved, ignored).
func (s *Store) UpdateErrorIssueStatus(
	ctx context.Context,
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

	var resolvedAt *time.Time
	var resolvedByVal *uuid.UUID
	if status == domain.ErrorStatusResolved {
		t := now
		resolvedAt = &t
		resolvedByVal = resolvedBy
	}

	row := s.pool.QueryRow(ctx, `
		UPDATE error_issues
		SET status      = $3,
		    resolved_at = $4,
		    resolved_by = $5
		WHERE website_id = $1 AND issue_id = $2
		RETURNING `+errorIssueCols,
		websiteID, issueID, status, resolvedAt, resolvedByVal,
	)
	issue, err := scanErrorIssue(row)
	return issue, mapPGError(err)
}

// DeleteErrorIssue deletes an error issue and its cascading error_events.
func (s *Store) DeleteErrorIssue(ctx context.Context, websiteID, issueID uuid.UUID) error {
	if websiteID == uuid.Nil || issueID == uuid.Nil {
		return domain.ErrValidation
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM error_issues WHERE website_id = $1 AND issue_id = $2`, websiteID, issueID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// GetErrorStats aggregates issue counts by status, total error events, and affected sessions.
func (s *Store) GetErrorStats(ctx context.Context, websiteID uuid.UUID, startAt, endAt time.Time) (domain.ErrorStats, error) {
	if websiteID == uuid.Nil {
		return domain.ErrorStats{}, domain.ErrValidation
	}

	var out domain.ErrorStats
	if err := s.pool.QueryRow(ctx, `
		SELECT
			COUNT(*)::bigint AS total_issues,
			COALESCE(SUM(CASE WHEN status = 'unresolved' THEN 1 ELSE 0 END), 0)::bigint AS unresolved_issues,
			COALESCE(SUM(CASE WHEN status = 'resolved' THEN 1 ELSE 0 END), 0)::bigint AS resolved_issues,
			COALESCE(SUM(CASE WHEN status = 'ignored' THEN 1 ELSE 0 END), 0)::bigint AS ignored_issues
		FROM error_issues
		WHERE website_id = $1
		  AND last_seen_at BETWEEN $2 AND $3
	`, websiteID, startAt, endAt).Scan(
		&out.TotalIssues, &out.UnresolvedIssues, &out.ResolvedIssues, &out.IgnoredIssues,
	); err != nil {
		return domain.ErrorStats{}, mapPGError(err)
	}

	if err := s.pool.QueryRow(ctx, `
		SELECT
			COUNT(*)::bigint AS total_events,
			COUNT(DISTINCT session_id)::bigint AS affected_sessions
		FROM error_events
		WHERE website_id = $1
		  AND created_at BETWEEN $2 AND $3
	`, websiteID, startAt, endAt).Scan(&out.TotalEvents, &out.AffectedSessions); err != nil {
		return domain.ErrorStats{}, mapPGError(err)
	}

	return out, nil
}

// GetErrorSeries returns bucketed error event counts over startAt..endAt.
func (s *Store) GetErrorSeries(
	ctx context.Context,
	websiteID uuid.UUID,
	issueID *uuid.UUID,
	startAt, endAt time.Time,
	tz, unit string,
) ([]domain.ErrorTimePoint, error) {
	if websiteID == uuid.Nil {
		return nil, domain.ErrValidation
	}
	normTZ, err := validateTimezone(tz)
	if err != nil {
		return nil, err
	}
	resolvedUnit, dateFmt, err := resolveUnitFormat(unit)
	if err != nil {
		return nil, err
	}

	var ab argBuilder
	wPh := ab.add(websiteID)
	sPh := ab.add(startAt)
	ePh := ab.add(endAt)
	tzPh := ab.tzPlaceholder(normTZ)

	issueClause := ""
	if issueID != nil && *issueID != uuid.Nil {
		issueClause = fmt.Sprintf("AND issue_id = %s", ab.add(*issueID))
	}

	query := fmt.Sprintf(`
		SELECT
			to_char(date_trunc('%s', created_at AT TIME ZONE %s), '%s') AS t,
			COUNT(*)::bigint AS y
		FROM error_events
		WHERE website_id = %s
		  AND created_at BETWEEN %s AND %s
		  %s
		GROUP BY 1
		ORDER BY 1 ASC
	`, resolvedUnit, tzPh, dateFmt, wPh, sPh, ePh, issueClause)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.ErrorTimePoint{}
	for rows.Next() {
		var pt domain.ErrorTimePoint
		if err := rows.Scan(&pt.T, &pt.Y); err != nil {
			return nil, err
		}
		out = append(out, pt)
	}
	return out, rows.Err()
}

func ensureGzippedJSON(raw []byte) ([]byte, error) {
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
		return raw, nil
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

func replayVisitLockKey(websiteID, visitID uuid.UUID) int64 {
	h := fnv.New64a()
	_, _ = h.Write(websiteID[:])
	_, _ = h.Write(visitID[:])
	return int64(h.Sum64())
}

func decodeReplayChunkEvents(stored []byte) ([]json.RawMessage, error) {
	events, _, err := decodeReplayChunkEventsWithSize(stored)
	return events, err
}

func decodeReplayChunkEventsWithSize(stored []byte) ([]json.RawMessage, int, error) {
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

// PruneExpiredPhase7Data deletes Phase 7 rows older than cutoff while preserving saved replays
// and any error issues that still have remaining error_events.
func (s *Store) PruneExpiredPhase7Data(ctx context.Context, cutoff time.Time) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, _ = tx.Exec(ctx, "SET LOCAL statement_timeout = '120000'")

	var totalDeleted int64

	tag, err := tx.Exec(ctx, `
		DELETE FROM session_replays sr
		WHERE sr.created_at < $1
		  AND NOT EXISTS (
		      SELECT 1 FROM saved_replays sv
		      WHERE sv.website_id = sr.website_id AND sv.visit_id = sr.visit_id
		  )
	`, cutoff)
	if err != nil {
		return 0, mapPGError(err)
	}
	totalDeleted += tag.RowsAffected()

	queries := []string{
		`DELETE FROM heatmap_events WHERE created_at < $1`,
		`DELETE FROM error_events WHERE created_at < $1`,
		`DELETE FROM error_issues ei WHERE ei.last_seen_at < $1 AND NOT EXISTS (SELECT 1 FROM error_events ee WHERE ee.issue_id = ei.issue_id)`,
		`DELETE FROM error_rate_limits WHERE bucket_minute < $1`,
	}
	for _, q := range queries {
		tag, err := tx.Exec(ctx, q, cutoff)
		if err != nil {
			return 0, mapPGError(err)
		}
		totalDeleted += tag.RowsAffected()
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return totalDeleted, nil
}
