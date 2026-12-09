package postgres

import (
	"context"
	"errors"
	"hash/fnv"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var _ store.EventIngestor = (*Store)(nil)

// PostgresIngestor is an alias for Store implementing store.EventIngestor.
type PostgresIngestor = Store

type sessionSeed struct {
	SessionID  uuid.UUID
	WebsiteID  uuid.UUID
	Browser    string
	OS         string
	Device     string
	Screen     string
	Language   string
	Country    string
	Region     string
	City       string
	DistinctID string
	CreatedAt  time.Time
}

const insertSessionSQL = `
	INSERT INTO sessions (
		session_id, website_id, browser, os, device, screen, language, country, region, city, distinct_id, created_at
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
	ON CONFLICT (session_id) DO UPDATE SET
		country = COALESCE(NULLIF(sessions.country, ''), EXCLUDED.country),
		region  = COALESCE(NULLIF(sessions.region, ''), EXCLUDED.region),
		city    = COALESCE(NULLIF(sessions.city, ''), EXCLUDED.city)
	WHERE sessions.country = '' AND EXCLUDED.country <> ''
`

const insertWebsiteEventSQL = `
	INSERT INTO website_events (
		event_id, website_id, session_id, visit_id, created_at,
		url_path, url_query,
		utm_source, utm_medium, utm_campaign, utm_content, utm_term,
		referrer_path, referrer_query, referrer_domain, page_title,
		gclid, fbclid, msclkid, ttclid, li_fat_id, twclid,
		event_type, event_name, tag, hostname,
		lcp, inp, cls, fcp, ttfb
	) VALUES (
		$1,$2,$3,$4,$5,
		$6,$7,
		$8,$9,$10,$11,$12,
		$13,$14,$15,$16,
		$17,$18,$19,$20,$21,$22,
		$23,$24,$25,$26,
		$27,$28,$29,$30,$31
	)
`

const dataInsertChunkSize = 500

const insertEventDataBatchSQL = `
	INSERT INTO event_data (
		event_data_id, website_id, website_event_id, data_key,
		string_value, number_value, date_value, data_type, created_at
	)
	SELECT * FROM unnest(
		$1::uuid[], $2::uuid[], $3::uuid[], $4::text[],
		$5::text[], $6::double precision[], $7::timestamptz[], $8::smallint[], $9::timestamptz[]
	)
`

const insertRevenueSQL = `
	INSERT INTO revenues (
		revenue_id, website_id, session_id, event_id, event_name, currency, revenue, created_at
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
`

const upsertSessionDataBatchSQL = `
	INSERT INTO session_data (
		session_data_id, website_id, session_id, data_key,
		string_value, number_value, date_value, data_type, distinct_id, created_at
	)
	SELECT * FROM unnest(
		$1::uuid[], $2::uuid[], $3::uuid[], $4::text[],
		$5::text[], $6::double precision[], $7::timestamptz[], $8::smallint[], $9::text[], $10::timestamptz[]
	)
	ON CONFLICT (session_id, data_key) DO UPDATE SET
		string_value = EXCLUDED.string_value,
		number_value = EXCLUDED.number_value,
		date_value   = EXCLUDED.date_value,
		data_type    = EXCLUDED.data_type,
		distinct_id  = CASE WHEN EXCLUDED.distinct_id <> '' THEN EXCLUDED.distinct_id ELSE session_data.distinct_id END,
		created_at   = EXCLUDED.created_at
`

type eventDataRow struct {
	ID             uuid.UUID
	WebsiteID      uuid.UUID
	WebsiteEventID uuid.UUID
	Key            string
	StringValue    *string
	NumberValue    *float64
	DateValue      *time.Time
	DataType       int16
	CreatedAt      time.Time
}

type sessionDataRow struct {
	ID          uuid.UUID
	WebsiteID   uuid.UUID
	SessionID   uuid.UUID
	Key         string
	StringValue *string
	NumberValue *float64
	DateValue   *time.Time
	DataType    int16
	DistinctID  string
	CreatedAt   time.Time
}

func queueEventDataChunks(b *pgx.Batch, rows []eventDataRow) {
	for start := 0; start < len(rows); start += dataInsertChunkSize {
		end := start + dataInsertChunkSize
		if end > len(rows) {
			end = len(rows)
		}
		chunk := rows[start:end]
		n := len(chunk)
		ids := make([]uuid.UUID, n)
		websiteIDs := make([]uuid.UUID, n)
		eventIDs := make([]uuid.UUID, n)
		keys := make([]string, n)
		strVals := make([]*string, n)
		numVals := make([]*float64, n)
		dateVals := make([]*time.Time, n)
		dataTypes := make([]int16, n)
		createdAts := make([]time.Time, n)
		for i, r := range chunk {
			ids[i] = r.ID
			websiteIDs[i] = r.WebsiteID
			eventIDs[i] = r.WebsiteEventID
			keys[i] = r.Key
			strVals[i] = r.StringValue
			numVals[i] = r.NumberValue
			dateVals[i] = r.DateValue
			dataTypes[i] = r.DataType
			createdAts[i] = r.CreatedAt
		}
		b.Queue(insertEventDataBatchSQL, ids, websiteIDs, eventIDs, keys, strVals, numVals, dateVals, dataTypes, createdAts)
	}
}

func queueSessionDataChunks(b *pgx.Batch, rows []sessionDataRow) {
	for start := 0; start < len(rows); start += dataInsertChunkSize {
		end := start + dataInsertChunkSize
		if end > len(rows) {
			end = len(rows)
		}
		chunk := rows[start:end]
		n := len(chunk)
		ids := make([]uuid.UUID, n)
		websiteIDs := make([]uuid.UUID, n)
		sessionIDs := make([]uuid.UUID, n)
		keys := make([]string, n)
		strVals := make([]*string, n)
		numVals := make([]*float64, n)
		dateVals := make([]*time.Time, n)
		dataTypes := make([]int16, n)
		distinctIDs := make([]string, n)
		createdAts := make([]time.Time, n)
		for i, r := range chunk {
			ids[i] = r.ID
			websiteIDs[i] = r.WebsiteID
			sessionIDs[i] = r.SessionID
			keys[i] = r.Key
			strVals[i] = r.StringValue
			numVals[i] = r.NumberValue
			dateVals[i] = r.DateValue
			dataTypes[i] = r.DataType
			distinctIDs[i] = r.DistinctID
			createdAts[i] = r.CreatedAt
		}
		b.Queue(upsertSessionDataBatchSQL, ids, websiteIDs, sessionIDs, keys, strVals, numVals, dateVals, dataTypes, distinctIDs, createdAts)
	}
}

// IngestEvents persists a batch of denormalized events, their parent sessions, attached
// event_data properties, and revenue records inside a single PostgreSQL transaction.
func (s *Store) IngestEvents(ctx context.Context, batch []store.EventEnvelope) error {
	if len(batch) == 0 {
		return nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Deduplicate session inserts per batch while preferring a non-empty distinct_id.
	sessionOrder := make([]uuid.UUID, 0, len(batch))
	sessions := make(map[uuid.UUID]sessionSeed, len(batch))
	for _, ev := range batch {
		existing, ok := sessions[ev.SessionID]
		if !ok {
			sessionOrder = append(sessionOrder, ev.SessionID)
			sessions[ev.SessionID] = sessionSeed{
				SessionID:  ev.SessionID,
				WebsiteID:  ev.WebsiteID,
				Browser:    ev.Browser,
				OS:         ev.OS,
				Device:     ev.Device,
				Screen:     ev.Screen,
				Language:   ev.Language,
				Country:    ev.Country,
				Region:     ev.Region,
				City:       ev.City,
				DistinctID: ev.DistinctID,
				CreatedAt:  ev.CreatedAt,
			}
			continue
		}
		if existing.DistinctID == "" && ev.DistinctID != "" {
			existing.DistinctID = ev.DistinctID
			sessions[ev.SessionID] = existing
		}
	}

	var b pgx.Batch
	for _, sid := range sessionOrder {
		sess := sessions[sid]
		b.Queue(
			insertSessionSQL,
			sess.SessionID, sess.WebsiteID, sess.Browser, sess.OS, sess.Device, sess.Screen,
			sess.Language, sess.Country, sess.Region, sess.City, sess.DistinctID, sess.CreatedAt,
		)
	}

	var eventDataRows []eventDataRow
	for _, ev := range batch {
		eventID := ev.EventID
		if eventID == uuid.Nil {
			eventID = uuid.New()
		}
		eventType := ev.EventType
		if eventType == 0 {
			eventType = 1
		}

		b.Queue(
			insertWebsiteEventSQL,
			eventID, ev.WebsiteID, ev.SessionID, ev.VisitID, ev.CreatedAt,
			ev.URLPath, ev.URLQuery,
			ev.UTMSource, ev.UTMMedium, ev.UTMCampaign, ev.UTMContent, ev.UTMTerm,
			ev.ReferrerPath, ev.ReferrerQuery, ev.ReferrerDomain, ev.PageTitle,
			ev.GCLID, ev.FBCLID, ev.MSCLKID, ev.TTCLID, ev.LIFatID, ev.TWCLID,
			eventType, ev.EventName, ev.Tag, ev.Hostname,
			ev.LCP, ev.INP, ev.CLS, ev.FCP, ev.TTFB,
		)

		for _, prop := range ev.Properties {
			eventDataRows = append(eventDataRows, eventDataRow{
				ID:             uuid.New(),
				WebsiteID:      ev.WebsiteID,
				WebsiteEventID: eventID,
				Key:            prop.Key,
				StringValue:    prop.StringValue,
				NumberValue:    prop.NumberValue,
				DateValue:      prop.DateValue,
				DataType:       prop.DataType,
				CreatedAt:      ev.CreatedAt,
			})
		}

		if ev.Revenue != nil {
			revEventName := ev.Revenue.EventName
			if revEventName == "" {
				revEventName = ev.EventName
			}
			b.Queue(
				insertRevenueSQL,
				uuid.New(), ev.WebsiteID, ev.SessionID, eventID,
				revEventName, ev.Revenue.Currency, ev.Revenue.Amount, ev.CreatedAt,
			)
		}
	}
	queueEventDataChunks(&b, eventDataRows)

	if err := executeBatch(ctx, tx, &b); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// IngestIdentify ensures session rows exist, binds distinct_id, records session_links,
// and upserts session_data properties in a single batched transaction.
func (s *Store) IngestIdentify(ctx context.Context, batch []store.IdentifyEnvelope) error {
	if len(batch) == 0 {
		return nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	type sessionDataKey struct {
		sessionID uuid.UUID
		dataKey   string
	}
	var sessionDataOrder []sessionDataKey
	sessionDataMap := make(map[sessionDataKey]sessionDataRow)

	var b pgx.Batch
	for _, env := range batch {
		b.Queue(
			insertSessionSQL,
			env.SessionID, env.WebsiteID, env.Browser, env.OS, env.Device, env.Screen,
			env.Language, env.Country, env.Region, env.City, env.DistinctID, env.CreatedAt,
		)
		if env.DistinctID != "" {
			b.Queue(`
				UPDATE sessions SET distinct_id = $2 WHERE session_id = $1 AND distinct_id = ''
			`, env.SessionID, env.DistinctID)
			b.Queue(`
				INSERT INTO session_links (website_id, session_id, distinct_id, created_at)
				VALUES ($1, $2, $3, $4)
				ON CONFLICT (website_id, distinct_id, session_id) DO NOTHING
			`, env.WebsiteID, env.SessionID, env.DistinctID, env.CreatedAt)
		}
		for _, prop := range env.Properties {
			k := sessionDataKey{sessionID: env.SessionID, dataKey: prop.Key}
			prev, exists := sessionDataMap[k]
			if !exists {
				sessionDataOrder = append(sessionDataOrder, k)
			}
			distinctID := env.DistinctID
			if distinctID == "" && exists {
				distinctID = prev.DistinctID
			}
			sessionDataMap[k] = sessionDataRow{
				ID:          uuid.New(),
				WebsiteID:   env.WebsiteID,
				SessionID:   env.SessionID,
				Key:         prop.Key,
				StringValue: prop.StringValue,
				NumberValue: prop.NumberValue,
				DateValue:   prop.DateValue,
				DataType:    prop.DataType,
				DistinctID:  distinctID,
				CreatedAt:   env.CreatedAt,
			}
		}
	}
	if len(sessionDataOrder) > 0 {
		deduped := make([]sessionDataRow, 0, len(sessionDataOrder))
		for _, k := range sessionDataOrder {
			deduped = append(deduped, sessionDataMap[k])
		}
		queueSessionDataChunks(&b, deduped)
	}

	if err := executeBatch(ctx, tx, &b); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ClaimAnonymousSession atomically claims an unclaimed (or already identically claimed)
// anonymous session_id for req.DistinctID under a transaction-scoped advisory lock.
func (s *Store) ClaimAnonymousSession(ctx context.Context, req store.ClaimSessionRequest) (bool, error) {
	if req.DistinctID == "" {
		return false, domain.ErrValidation
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, sessionLockKey(req.SessionID)); err != nil {
		return false, err
	}

	rows, err := tx.Query(ctx, `
		SELECT distinct_id FROM session_links WHERE website_id = $1 AND session_id = $2
	`, req.WebsiteID, req.SessionID)
	if err != nil {
		return false, mapPGError(err)
	}
	for rows.Next() {
		var existing string
		if err := rows.Scan(&existing); err != nil {
			rows.Close()
			return false, err
		}
		if existing != "" && existing != req.DistinctID {
			rows.Close()
			return false, nil
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, err
	}
	rows.Close()

	var sessDistinctID string
	err = tx.QueryRow(ctx, `
		SELECT distinct_id FROM sessions WHERE website_id = $1 AND session_id = $2
	`, req.WebsiteID, req.SessionID).Scan(&sessDistinctID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, mapPGError(err)
	}
	if err == nil && sessDistinctID != "" && sessDistinctID != req.DistinctID {
		return false, nil
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO session_links (website_id, session_id, distinct_id, created_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (website_id, distinct_id, session_id) DO NOTHING
	`, req.WebsiteID, req.SessionID, req.DistinctID, req.CreatedAt); err != nil {
		return false, mapPGError(err)
	}

	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// ResetWebsiteData deletes all analytical rows for websiteID and updates websites.reset_at.
func (s *Store) ResetWebsiteData(ctx context.Context, websiteID uuid.UUID, resetAt time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	deleteTables := []string{
		`DELETE FROM revenues WHERE website_id = $1`,
		`DELETE FROM event_data WHERE website_id = $1`,
		`DELETE FROM website_events WHERE website_id = $1`,
		`DELETE FROM session_data WHERE website_id = $1`,
		`DELETE FROM session_links WHERE website_id = $1`,
		`DELETE FROM saved_replays WHERE website_id = $1`,
		`DELETE FROM session_replays WHERE website_id = $1`,
		`DELETE FROM heatmap_events WHERE website_id = $1`,
		`DELETE FROM error_events WHERE website_id = $1`,
		`DELETE FROM error_issues WHERE website_id = $1`,
		`DELETE FROM error_rate_limits WHERE website_id = $1`,
		`DELETE FROM sessions WHERE website_id = $1`,
	}
	for _, q := range deleteTables {
		if _, err := tx.Exec(ctx, q, websiteID); err != nil {
			return mapPGError(err)
		}
	}

	tag, err := tx.Exec(ctx, `
		UPDATE websites SET reset_at = $2, updated_at = $2 WHERE website_id = $1
	`, websiteID, resetAt)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}

	return tx.Commit(ctx)
}

func executeBatch(ctx context.Context, tx pgx.Tx, b *pgx.Batch) error {
	if b.Len() == 0 {
		return nil
	}
	br := tx.SendBatch(ctx, b)
	for i := 0; i < b.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return mapPGError(err)
		}
	}
	return mapPGError(br.Close())
}

func sessionLockKey(sessionID uuid.UUID) int64 {
	h := fnv.New64a()
	_, _ = h.Write(sessionID[:])
	return int64(h.Sum64())
}
