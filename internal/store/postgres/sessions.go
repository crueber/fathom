package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

var _ store.EventSessionStore = (*Store)(nil)

func (s *Store) CreateSession(ctx context.Context, sess domain.Session) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO user_sessions (
			session_id, user_id, token_hash, csrf_token,
			ip_address, user_agent, expires_at, created_at, last_seen_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
	`,
		sess.ID, sess.UserID, sess.TokenHash, sess.CSRFToken,
		sess.IPAddress, sess.UserAgent, sess.ExpiresAt, sess.CreatedAt, sess.LastSeenAt,
	)
	return mapPGError(err)
}

func (s *Store) GetSessionByTokenHash(ctx context.Context, tokenHash string) (domain.Session, error) {
	var sess domain.Session
	err := s.pool.QueryRow(ctx, `
		SELECT session_id, user_id, token_hash, csrf_token,
		       ip_address, user_agent, expires_at, created_at, last_seen_at
		FROM user_sessions
		WHERE token_hash = $1
	`, tokenHash).Scan(
		&sess.ID, &sess.UserID, &sess.TokenHash, &sess.CSRFToken,
		&sess.IPAddress, &sess.UserAgent, &sess.ExpiresAt, &sess.CreatedAt, &sess.LastSeenAt,
	)
	return sess, mapPGError(err)
}

func (s *Store) TouchSession(ctx context.Context, id uuid.UUID, lastSeen time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE user_sessions SET last_seen_at = $2 WHERE session_id = $1`, id, lastSeen)
	return err
}

func (s *Store) DeleteSession(ctx context.Context, id uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM user_sessions WHERE session_id = $1`, id)
	return mapPGError(err)
}

func (s *Store) DeleteUserSessions(ctx context.Context, userID uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM user_sessions WHERE user_id = $1`, userID)
	return mapPGError(err)
}

// ListWebsiteSessions returns paginated session summaries with visit/view/event rollups.
func (s *Store) ListWebsiteSessions(
	ctx context.Context,
	f store.AnalyticsFilter,
	page, pageSize, maxResults int,
) ([]domain.WebsiteSessionRow, int, bool, error) {
	resolved, err := s.resolveAnalyticsFilter(ctx, f)
	if err != nil {
		return nil, 0, false, err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return nil, 0, false, err
	}
	limit, offset := normalizePagePagination(page, pageSize)

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	resolved.ExcludeBounce = false
	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, true)
	if err != nil {
		return nil, 0, false, err
	}

	searchClause := ""
	if strings.TrimSpace(resolved.Search) != "" {
		schPh := ab.add("%" + escapeLike(strings.TrimSpace(resolved.Search)) + "%")
		searchClause = fmt.Sprintf(
			`AND (s.distinct_id ILIKE %s ESCAPE '\' OR s.city ILIKE %s ESCAPE '\' OR s.browser ILIKE %s ESCAPE '\' OR s.os ILIKE %s ESCAPE '\' OR s.device ILIKE %s ESCAPE '\')`,
			schPh, schPh, schPh, schPh, schPh,
		)
	}

	baseQuery := fmt.Sprintf(`
		SELECT
			s.session_id AS id,
			s.website_id,
			we.hostname,
			s.browser,
			s.os,
			s.device,
			s.screen,
			s.language,
			BTRIM(s.country) AS country,
			s.region,
			s.city,
			MIN(we.created_at) AS first_at,
			MAX(we.created_at) AS last_at,
			COUNT(DISTINCT we.visit_id)::bigint AS visits,
			SUM(CASE WHEN we.event_type = 1 THEN 1 ELSE 0 END)::bigint AS views,
			SUM(CASE WHEN we.event_type = 2 THEN 1 ELSE 0 END)::bigint AS events,
			MAX(we.created_at) AS created_at
		FROM website_events we
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type != 5
		  %s
		  %s
		GROUP BY s.session_id, s.website_id, we.hostname, s.browser, s.os, s.device, s.screen, s.language, BTRIM(s.country), s.region, s.city
	`, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses, searchClause)

	var countQuery string
	countArgs := ab.args
	if maxResults > 0 {
		capPh := fmt.Sprintf("$%d", len(ab.args)+1)
		countArgs = append(append([]any(nil), ab.args...), maxResults+1)
		countQuery = fmt.Sprintf(`SELECT COUNT(*)::bigint FROM (SELECT 1 FROM (%s) t LIMIT %s) t2`, baseQuery, capPh)
	} else {
		countQuery = fmt.Sprintf(`SELECT COUNT(*)::bigint FROM (%s) t`, baseQuery)
	}

	var total int
	if err := s.pool.QueryRow(ctx, countQuery, countArgs...).Scan(&total); err != nil {
		return nil, 0, false, mapPGError(err)
	}

	isCapped := maxResults > 0 && total > maxResults
	if maxResults > 0 && total > maxResults {
		total = maxResults
	}
	if total == 0 {
		return []domain.WebsiteSessionRow{}, 0, isCapped, nil
	}
	if offset >= total {
		return []domain.WebsiteSessionRow{}, total, isCapped, nil
	}

	effectiveLimit := limit
	if maxResults > 0 && offset+effectiveLimit > total {
		effectiveLimit = total - offset
	}
	limPh := ab.add(effectiveLimit)
	offPh := ab.add(offset)
	dataQuery := fmt.Sprintf(`%s ORDER BY last_at DESC, id ASC LIMIT %s OFFSET %s`, baseQuery, limPh, offPh)

	rows, err := s.pool.Query(ctx, dataQuery, ab.args...)
	if err != nil {
		return nil, 0, false, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.WebsiteSessionRow{}
	for rows.Next() {
		var r domain.WebsiteSessionRow
		if err := rows.Scan(
			&r.ID, &r.WebsiteID, &r.Hostname, &r.Browser, &r.OS, &r.Device,
			&r.Screen, &r.Language, &r.Country, &r.Region, &r.City,
			&r.FirstAt, &r.LastAt, &r.Visits, &r.Views, &r.Events, &r.CreatedAt,
		); err != nil {
			return nil, 0, false, err
		}
		out = append(out, r)
	}
	return out, total, isCapped, rows.Err()
}

// GetWebsiteSessionStats aggregates pageviews, visitors, visits, distinct countries, and custom events.
func (s *Store) GetWebsiteSessionStats(ctx context.Context, f store.AnalyticsFilter) (domain.SessionStats, error) {
	resolved, err := s.resolveAnalyticsFilter(ctx, f)
	if err != nil {
		return domain.SessionStats{}, err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return domain.SessionStats{}, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	resolved.ExcludeBounce = false
	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, true)
	if err != nil {
		return domain.SessionStats{}, err
	}

	query := fmt.Sprintf(`
		SELECT
			COALESCE(SUM(CASE WHEN we.event_type = 1 THEN 1 ELSE 0 END), 0)::bigint AS pageviews,
			COUNT(DISTINCT we.session_id)::bigint AS visitors,
			COUNT(DISTINCT we.visit_id)::bigint AS visits,
			COUNT(DISTINCT NULLIF(BTRIM(s.country), ''))::bigint AS countries,
			COALESCE(SUM(CASE WHEN we.event_type = 2 THEN 1 ELSE 0 END), 0)::bigint AS events
		FROM website_events we
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type != 5
		  %s
	`, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

	var out domain.SessionStats
	err = s.pool.QueryRow(ctx, query, ab.args...).Scan(
		&out.Pageviews, &out.Visitors, &out.Visits, &out.Countries, &out.Events,
	)
	if err != nil {
		return domain.SessionStats{}, mapPGError(err)
	}
	return out, nil
}

// GetWeeklyTraffic returns a 7x24 matrix (0=Sunday..6=Saturday, 0..23 hours) of distinct session counts.
func (s *Store) GetWeeklyTraffic(ctx context.Context, f store.AnalyticsFilter) ([7][24]int64, error) {
	var matrix [7][24]int64

	resolved, err := s.resolveAnalyticsFilter(ctx, f)
	if err != nil {
		return matrix, err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return matrix, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)
	tzPh := ab.tzPlaceholder(tz)

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return matrix, err
	}

	query := fmt.Sprintf(`
		SELECT
			EXTRACT(DOW FROM (we.created_at AT TIME ZONE %s))::int AS dow,
			EXTRACT(HOUR FROM (we.created_at AT TIME ZONE %s))::int AS hr,
			COUNT(DISTINCT we.session_id)::bigint AS cnt
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type NOT IN (2, 5)
		  %s
		GROUP BY 1, 2
	`, tzPh, tzPh, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return matrix, mapPGError(err)
	}
	defer rows.Close()

	for rows.Next() {
		var dow, hr int
		var cnt int64
		if err := rows.Scan(&dow, &hr, &cnt); err != nil {
			return matrix, err
		}
		if dow >= 0 && dow < 7 && hr >= 0 && hr < 24 {
			matrix[dow][hr] = cnt
		}
	}
	return matrix, rows.Err()
}

// GetWebsiteSession returns detailed session metadata, visit rollup, referrer domain, and session-link stitching info.
func (s *Store) GetWebsiteSession(ctx context.Context, websiteID, sessionID uuid.UUID) (domain.WebsiteSessionDetail, error) {
	var detail domain.WebsiteSessionDetail
	err := s.pool.QueryRow(ctx, `
		SELECT
			id,
			website_id,
			distinct_id,
			COALESCE((
				SELECT we_h.hostname
				FROM website_events we_h
				WHERE we_h.website_id = $1
				  AND we_h.session_id = $2
				  AND we_h.event_type != 5
				  AND we_h.hostname != ''
				ORDER BY we_h.created_at DESC, we_h.event_id DESC
				LIMIT 1
			), '') AS hostname,
			browser,
			os,
			device,
			screen,
			language,
			BTRIM(country) AS country,
			region,
			city,
			COALESCE((
				SELECT first_event.referrer_domain
				FROM website_events first_event
				WHERE first_event.website_id = $1
				  AND first_event.session_id = $2
				  AND first_event.event_type != 5
				  AND first_event.referrer_domain != ''
				  AND first_event.referrer_domain != regexp_replace(first_event.hostname, '^www\.', '')
				ORDER BY first_event.created_at ASC, first_event.event_id ASC
				LIMIT 1
			), '') AS referrer_domain,
			MIN(min_time) AS first_at,
			MAX(max_time) AS last_at,
			COUNT(DISTINCT visit_id)::bigint AS visits,
			COALESCE(SUM(views), 0)::bigint AS views,
			COALESCE(SUM(events), 0)::bigint AS events,
			COALESCE(SUM(FLOOR(EXTRACT(EPOCH FROM (max_time - min_time)))), 0)::bigint AS totaltime
		FROM (
			SELECT
				s.session_id AS id,
				s.distinct_id,
				we.visit_id,
				s.website_id,
				s.browser,
				s.os,
				s.device,
				s.screen,
				s.language,
				s.country,
				s.region,
				s.city,
				MIN(we.created_at) AS min_time,
				MAX(we.created_at) AS max_time,
				SUM(CASE WHEN we.event_type = 1 THEN 1 ELSE 0 END) AS views,
				SUM(CASE WHEN we.event_type = 2 THEN 1 ELSE 0 END) AS events
			FROM sessions s
			JOIN website_events we
			  ON we.session_id = s.session_id
			 AND we.website_id = s.website_id
			WHERE s.website_id = $1
			  AND s.session_id = $2
			  AND we.event_type != 5
			GROUP BY s.session_id, s.distinct_id, we.visit_id, s.website_id,
				s.browser, s.os, s.device, s.screen, s.language, s.country, s.region, s.city
		) t
		GROUP BY id, distinct_id, website_id, browser, os, device, screen, language, country, region, city
	`, websiteID, sessionID).Scan(
		&detail.ID, &detail.WebsiteID, &detail.DistinctID, &detail.Hostname,
		&detail.Browser, &detail.OS, &detail.Device, &detail.Screen, &detail.Language,
		&detail.Country, &detail.Region, &detail.City, &detail.ReferrerDomain,
		&detail.FirstAt, &detail.LastAt, &detail.Visits, &detail.Views, &detail.Events, &detail.TotalTime,
	)
	if err != nil {
		return domain.WebsiteSessionDetail{}, mapPGError(err)
	}

	linkedDistinctIDs, err := s.GetLinkedDistinctIDs(ctx, websiteID, sessionID)
	if err != nil {
		return domain.WebsiteSessionDetail{}, err
	}

	distinctIDs := linkedDistinctIDs
	if len(distinctIDs) == 0 && detail.DistinctID != "" {
		distinctIDs = []string{detail.DistinctID}
	}
	if distinctIDs == nil {
		distinctIDs = []string{}
	}
	detail.DistinctIDs = distinctIDs

	if len(distinctIDs) == 1 {
		detail.DistinctID = distinctIDs[0]
		linkedSessions, err := s.GetLinkedSessionIDs(ctx, websiteID, detail.DistinctID)
		if err != nil {
			return domain.WebsiteSessionDetail{}, err
		}
		seen := map[uuid.UUID]struct{}{sessionID: {}}
		for _, ls := range linkedSessions {
			seen[ls.SessionID] = struct{}{}
		}
		detail.StitchedSessionCount = len(seen)
	} else {
		detail.DistinctID = ""
		detail.StitchedSessionCount = 1
	}

	return detail, nil
}

// DeleteWebsiteSession deletes a single website session and its linked rows inside a transaction.
func (s *Store) DeleteWebsiteSession(ctx context.Context, websiteID, sessionID uuid.UUID) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		DELETE FROM session_links WHERE website_id = $1 AND session_id = $2
	`, websiteID, sessionID); err != nil {
		return mapPGError(err)
	}

	tag, err := tx.Exec(ctx, `
		DELETE FROM sessions WHERE website_id = $1 AND session_id = $2
	`, websiteID, sessionID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}

	return tx.Commit(ctx)
}

// GetLinkedDistinctIDs returns distinct_ids linked to sessionID in session_links.
func (s *Store) GetLinkedDistinctIDs(ctx context.Context, websiteID, sessionID uuid.UUID) ([]string, error) {
	// ORDER BY created_at DESC LIMIT 500 across stitched sessions matches Umami v3.5 behavior.
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT distinct_id
		FROM session_links
		WHERE website_id = $1
		  AND session_id = $2
		ORDER BY distinct_id ASC
		LIMIT 500
	`, websiteID, sessionID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// GetLinkedSessionIDs returns all session_ids linked to distinctID along with their earliest link timestamp.
func (s *Store) GetLinkedSessionIDs(ctx context.Context, websiteID uuid.UUID, distinctID string) ([]domain.LinkedSession, error) {
	// ORDER BY created_at DESC LIMIT 500 across stitched sessions matches Umami v3.5 behavior.
	rows, err := s.pool.Query(ctx, `
		SELECT session_id, MIN(created_at) AS created_at
		FROM session_links
		WHERE website_id = $1
		  AND distinct_id = $2
		GROUP BY session_id
		ORDER BY created_at ASC
		LIMIT 500
	`, websiteID, distinctID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.LinkedSession{}
	for rows.Next() {
		var ls domain.LinkedSession
		if err := rows.Scan(&ls.SessionID, &ls.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ls)
	}
	return out, rows.Err()
}

// GetSessionActivity returns up to 500 recent non-performance events across the given sessionIDs.
func (s *Store) GetSessionActivity(
	ctx context.Context,
	websiteID uuid.UUID,
	sessionIDs []uuid.UUID,
	startAt, endAt time.Time,
) ([]domain.SessionActivityRow, error) {
	if len(sessionIDs) == 0 {
		return []domain.SessionActivityRow{}, nil
	}

	// ORDER BY created_at DESC LIMIT 500 across stitched sessions matches Umami v3.5 behavior.
	rows, err := s.pool.Query(ctx, `
		SELECT
			we.created_at,
			we.url_path,
			we.url_query,
			we.referrer_domain,
			we.event_id,
			we.event_type,
			we.event_name,
			we.visit_id,
			we.hostname,
			EXISTS (
				SELECT 1
				FROM event_data ed
				WHERE ed.website_event_id = we.event_id
				  AND ed.website_id = $1
				  AND ed.created_at BETWEEN $3 AND $4
			) AS has_data
		FROM website_events we
		WHERE we.website_id = $1
		  AND we.session_id = ANY($2::uuid[])
		  AND we.event_type != 5
		  AND we.created_at BETWEEN $3 AND $4
		ORDER BY we.created_at DESC, we.event_id DESC
		LIMIT 500
	`, websiteID, sessionIDs, startAt, endAt)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.SessionActivityRow{}
	for rows.Next() {
		var r domain.SessionActivityRow
		if err := rows.Scan(
			&r.CreatedAt, &r.URLPath, &r.URLQuery, &r.ReferrerDomain,
			&r.EventID, &r.EventType, &r.EventName, &r.VisitID, &r.Hostname, &r.HasData,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetSessionProperties returns all persisted session_data properties for a single session.
func (s *Store) GetSessionProperties(ctx context.Context, websiteID, sessionID uuid.UUID) ([]domain.SessionDataPropertyRow, error) {
	// ORDER BY created_at DESC LIMIT 500 across stitched sessions matches Umami v3.5 behavior.
	rows, err := s.pool.Query(ctx, `
		SELECT
			website_id,
			session_id,
			data_key,
			data_type,
			CASE
				WHEN data_type = 2 AND string_value IS NOT NULL THEN REPLACE(string_value, '.0000', '')
				ELSE string_value
			END AS string_value,
			number_value::double precision,
			date_value,
			created_at
		FROM session_data
		WHERE website_id = $1
		  AND session_id = $2
		ORDER BY data_key ASC
	`, websiteID, sessionID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.SessionDataPropertyRow{}
	for rows.Next() {
		var r domain.SessionDataPropertyRow
		if err := rows.Scan(
			&r.WebsiteID, &r.SessionID, &r.DataKey, &r.DataType,
			&r.StringValue, &r.NumberValue, &r.DateValue, &r.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetSessionDataProperties returns up to 500 session property keys and distinct session counts.
func (s *Store) GetSessionDataProperties(
	ctx context.Context,
	f store.AnalyticsFilter,
	propertyName string,
) ([]domain.EventDataFieldRow, error) {
	resolved, err := s.resolveAnalyticsFilter(ctx, f)
	if err != nil {
		return nil, err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return nil, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	resolved.ExcludeBounce = false
	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	propClause := ""
	if propertyName != "" {
		propPh := ab.add(propertyName)
		propClause = fmt.Sprintf("WHERE sd.data_key = %s", propPh)
	}

	query := fmt.Sprintf(`
		WITH filtered_sessions AS (
			SELECT DISTINCT we.session_id, we.website_id
			FROM website_events we
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  %s
		),
		selected_property_sessions AS (
			SELECT DISTINCT sd.session_id, sd.website_id
			FROM session_data sd
			JOIN filtered_sessions fs
			  ON fs.session_id = sd.session_id
			 AND fs.website_id = sd.website_id
			%s
		)
		SELECT
			sd.data_key AS property_name,
			sd.data_type AS data_type,
			COUNT(DISTINCT sd.session_id)::bigint AS total
		FROM selected_property_sessions sps
		JOIN session_data sd
		  ON sd.session_id = sps.session_id
		 AND sd.website_id = sps.website_id
		GROUP BY 1, 2
		ORDER BY 3 DESC, 1 ASC
		LIMIT 500
	`, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses, propClause)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.EventDataFieldRow{}
	for rows.Next() {
		var r domain.EventDataFieldRow
		if err := rows.Scan(&r.PropertyName, &r.DataType, &r.Total); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetSessionDataValues returns up to 500 session property value counts across matching events.
func (s *Store) GetSessionDataValues(
	ctx context.Context,
	f store.AnalyticsFilter,
	propertyName string,
	dataType int16,
) ([]domain.SessionDataValueRow, error) {
	resolved, err := s.resolveAnalyticsFilter(ctx, f)
	if err != nil {
		return nil, err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return nil, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	resolved.ExcludeBounce = false
	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	propPh := ab.add(propertyName)

	var query string
	if dataType == store.DataTypeArray {
		query = fmt.Sprintf(`
			SELECT
				array_item.value AS value,
				COUNT(*)::bigint AS total
			FROM website_events we
			%s
			%s
			JOIN session_data sd
			  ON sd.session_id = we.session_id
			 AND sd.website_id = we.website_id
			CROSS JOIN LATERAL jsonb_array_elements_text(%s) AS array_item(value)
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  AND sd.data_key = %s
			  AND sd.data_type = 5
			  %s
			GROUP BY array_item.value
			ORDER BY 2 DESC, 1 ASC
			LIMIT 500
		`, built.cohortJoin, built.sessionJoin, safeJSONArrayExpr("sd.string_value"), wPh, sPh, ePh, propPh, built.whereClauses)
	} else {
		dtClause := ""
		if dataType > 0 {
			dtPh := ab.add(dataType)
			dtClause = fmt.Sprintf("AND sd.data_type = %s", dtPh)
		}
		query = fmt.Sprintf(`
			SELECT
				%s AS value,
				COUNT(*)::bigint AS total
			FROM website_events we
			%s
			%s
			JOIN session_data sd
			  ON sd.session_id = we.session_id
			 AND sd.website_id = we.website_id
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  AND sd.data_key = %s
			  %s
			  %s
			GROUP BY 1
			ORDER BY 2 DESC, 1 ASC
			LIMIT 500
		`, formatDataValueExpr("sd"), built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, propPh, dtClause, built.whereClauses)
	}

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.SessionDataValueRow{}
	for rows.Next() {
		var r domain.SessionDataValueRow
		if err := rows.Scan(&r.Value, &r.Total); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetSessionDataPivot returns paginated pivoted session rows with aligned propertyKeys and propertyValues.
func (s *Store) GetSessionDataPivot(
	ctx context.Context,
	f store.AnalyticsFilter,
	pq store.PivotQuery,
	page, pageSize int,
) ([]domain.DataPivotRow, int, error) {
	resolved, tz, err := s.preparePivotFilter(ctx, f, pq, "session")
	if err != nil {
		return nil, 0, err
	}
	limit, offset := normalizePagePagination(page, pageSize)

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, 0, err
	}

	pagedSessionsSQL := `SELECT lsp.session_id, MAX(lsp.created_at) AS sort_created_at FROM latest_session_properties lsp GROUP BY lsp.session_id`
	if pq.PropertyName != "" {
		propPh := ab.add(pq.PropertyName)
		pagedSessionsSQL = fmt.Sprintf(`SELECT lsp.session_id, lsp.created_at AS sort_created_at FROM latest_session_properties lsp WHERE lsp.data_key = %s`, propPh)
	}

	ctePrefix := fmt.Sprintf(`
		WITH filtered_sessions AS (
			SELECT DISTINCT we.session_id
			FROM website_events we
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  %s
		),
		latest_session_properties AS (
			SELECT
				ranked.session_id,
				ranked.distinct_id,
				ranked.created_at,
				ranked.data_key,
				ranked.data_type,
				ranked.string_value,
				ranked.number_value,
				ranked.date_value
			FROM (
				SELECT
					sd.session_id,
					sd.distinct_id,
					sd.created_at,
					sd.data_key,
					sd.data_type,
					sd.string_value,
					sd.number_value,
					sd.date_value,
					ROW_NUMBER() OVER (
						PARTITION BY sd.session_id, sd.data_key
						ORDER BY sd.created_at DESC, sd.session_data_id DESC
					) AS row_num
				FROM session_data sd
				JOIN filtered_sessions fs ON fs.session_id = sd.session_id
				WHERE sd.website_id = %s
			) ranked
			WHERE ranked.row_num = 1
		),
		paged_sessions AS (
			%s
		)
	`, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses, wPh, pagedSessionsSQL)

	var total int
	if err := s.pool.QueryRow(ctx, ctePrefix+`SELECT COUNT(*)::bigint FROM paged_sessions`, ab.args...).Scan(&total); err != nil {
		return nil, 0, mapPGError(err)
	}
	if total == 0 {
		return []domain.DataPivotRow{}, 0, nil
	}

	tzPh := ab.tzPlaceholder(tz)
	limPh := ab.add(limit)
	offPh := ab.add(offset)
	dataQuery := fmt.Sprintf(`
		%s
		SELECT
			lsp.session_id,
			COALESCE(MAX(lsp.distinct_id), '') AS distinct_id,
			MAX(lsp.created_at) AS created_at,
			array_agg(lsp.data_key ORDER BY lsp.data_key ASC) AS property_keys,
			array_agg(%s ORDER BY lsp.data_key ASC) AS property_values
		FROM latest_session_properties lsp
		JOIN (
			SELECT session_id, sort_created_at
			FROM paged_sessions
			ORDER BY sort_created_at DESC, session_id ASC
			LIMIT %s OFFSET %s
		) ps ON ps.session_id = lsp.session_id
		GROUP BY lsp.session_id, ps.sort_created_at
		ORDER BY ps.sort_created_at DESC, lsp.session_id ASC
	`, ctePrefix, formatPivotValueExpr("lsp", tzPh), limPh, offPh)

	rows, err := s.pool.Query(ctx, dataQuery, ab.args...)
	if err != nil {
		return nil, 0, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.DataPivotRow{}
	for rows.Next() {
		var r domain.DataPivotRow
		if err := rows.Scan(
			&r.SessionID, &r.DistinctID, &r.CreatedAt,
			&r.PropertyKeys, &r.PropertyValues,
		); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// GetSessionDataActivityStats returns activity, sessions, visits, views, and events grouped by string session property values.
func (s *Store) GetSessionDataActivityStats(
	ctx context.Context,
	f store.AnalyticsFilter,
	pq store.PivotQuery,
) ([]domain.SessionDataActivityStatsRow, error) {
	resolved, tz, err := s.preparePivotFilter(ctx, f, pq, "session")
	if err != nil {
		return nil, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	propPh := ab.add(pq.PropertyName)

	query := fmt.Sprintf(`
		WITH filtered_sessions AS (
			SELECT DISTINCT we.session_id, we.website_id
			FROM website_events we
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  %s
		),
		session_rollup AS (
			SELECT
				we.session_id,
				we.visit_id,
				COUNT(*) AS activity,
				SUM(CASE WHEN we.event_type = 1 THEN 1 ELSE 0 END) AS views,
				SUM(CASE WHEN we.event_type = 2 THEN 1 ELSE 0 END) AS events
			FROM website_events we
			JOIN filtered_sessions fs
			  ON fs.session_id = we.session_id
			 AND fs.website_id = we.website_id
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			GROUP BY we.session_id, we.visit_id
		),
		session_stats AS (
			SELECT
				session_id,
				COUNT(*) AS visits,
				SUM(activity) AS activity,
				SUM(views) AS views,
				SUM(events) AS events
			FROM session_rollup
			GROUP BY session_id
		),
		property_values AS (
			SELECT
				sd.session_id,
				sd.string_value AS value
			FROM session_data sd
			JOIN filtered_sessions fs
			  ON fs.session_id = sd.session_id
			 AND fs.website_id = sd.website_id
			WHERE sd.website_id = %s
			  AND sd.data_key = %s
			  AND sd.data_type = 1
			  AND COALESCE(sd.string_value, '') != ''
		)
		SELECT
			pv.value AS label,
			COALESCE(SUM(ss.activity), 0)::bigint AS activity,
			COUNT(DISTINCT pv.session_id)::bigint AS sessions,
			COALESCE(SUM(ss.visits), 0)::bigint AS visits,
			COALESCE(SUM(ss.views), 0)::bigint AS views,
			COALESCE(SUM(ss.events), 0)::bigint AS events
		FROM property_values pv
		JOIN session_stats ss ON ss.session_id = pv.session_id
		GROUP BY pv.value
		ORDER BY activity DESC, pv.value ASC
		LIMIT 100
	`, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses, wPh, sPh, ePh, wPh, propPh)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.SessionDataActivityStatsRow{}
	for rows.Next() {
		var r domain.SessionDataActivityStatsRow
		if err := rows.Scan(&r.Label, &r.Activity, &r.Sessions, &r.Visits, &r.Views, &r.Events); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetSessionDataArraySeries returns time-bucketed distinct session counts for each element of an array session property.
func (s *Store) GetSessionDataArraySeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	resolved, tz, err := s.preparePivotFilter(ctx, f, pq, "session")
	if err != nil {
		return nil, err
	}
	unit, dateFmt, err := resolveUnitFormat(resolved.Unit)
	if err != nil {
		return nil, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)
	tzPh := ab.tzPlaceholder(tz)

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}
	propPh := ab.add(pq.PropertyName)

	query := fmt.Sprintf(`
		SELECT
			array_item.value AS x,
			to_char(date_trunc('%s', sd.created_at AT TIME ZONE %s), '%s') AS t,
			COUNT(DISTINCT sd.session_id)::double precision AS y
		FROM website_events we
		%s
		%s
		JOIN session_data sd
		  ON sd.session_id = we.session_id
		 AND sd.website_id = we.website_id
		CROSS JOIN LATERAL jsonb_array_elements_text(%s) AS array_item(value)
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type != 5
		  AND sd.data_key = %s
		  AND sd.data_type = 5
		  %s
		GROUP BY 1, 2
		ORDER BY 2, 1
	`, unit, tzPh, dateFmt, built.cohortJoin, built.sessionJoin, safeJSONArrayExpr("sd.string_value"), wPh, sPh, ePh, propPh, built.whereClauses)

	return s.scanPivotSeries(ctx, query, ab.args, true)
}

// GetSessionDataDateSeries returns distinct session counts grouped by exact second-precision timestamp of a date session property.
func (s *Store) GetSessionDataDateSeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	resolved, tz, err := s.preparePivotFilter(ctx, f, pq, "session")
	if err != nil {
		return nil, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)
	tzPh := ab.tzPlaceholder(tz)

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}
	propPh := ab.add(pq.PropertyName)

	query := fmt.Sprintf(`
		SELECT
			to_char(sd.date_value AT TIME ZONE %s, 'YYYY-MM-DD"T"HH24:MI:SS"Z"') AS t,
			COUNT(DISTINCT sd.session_id)::double precision AS y
		FROM website_events we
		%s
		%s
		JOIN session_data sd
		  ON sd.session_id = we.session_id
		 AND sd.website_id = we.website_id
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type != 5
		  AND sd.data_key = %s
		  AND sd.data_type = 4
		  AND sd.date_value IS NOT NULL
		  %s
		GROUP BY 1
		ORDER BY 1
	`, tzPh, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, propPh, built.whereClauses)

	return s.scanPivotSeries(ctx, query, ab.args, false)
}

// GetSessionDataNumericSeries returns time-bucketed sum, avg, or distinct-session count over a numeric session property.
func (s *Store) GetSessionDataNumericSeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	resolved, tz, err := s.preparePivotFilter(ctx, f, pq, "session")
	if err != nil {
		return nil, err
	}
	unit, dateFmt, err := resolveUnitFormat(resolved.Unit)
	if err != nil {
		return nil, err
	}
	aggExpr, err := numericAggExpr(pq.Metric, "sd.number_value", true)
	if err != nil {
		return nil, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)
	tzPh := ab.tzPlaceholder(tz)

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}
	propPh := ab.add(pq.PropertyName)

	query := fmt.Sprintf(`
		WITH filtered_sessions AS (
			SELECT DISTINCT we.session_id, we.website_id
			FROM website_events we
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  %s
		)
		SELECT
			to_char(date_trunc('%s', sd.created_at AT TIME ZONE %s), '%s') AS t,
			%s AS y
		FROM session_data sd
		JOIN filtered_sessions fs
		  ON fs.session_id = sd.session_id
		 AND fs.website_id = sd.website_id
		WHERE sd.website_id = %s
		  AND sd.data_key = %s
		  AND sd.data_type = 2
		GROUP BY 1
		ORDER BY 1
	`, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses, unit, tzPh, dateFmt, aggExpr, wPh, propPh)

	return s.scanPivotSeries(ctx, query, ab.args, false)
}

// GetSessionDataNumericStats computes total, average, median (p50), max, and min for a numeric session property.
func (s *Store) GetSessionDataNumericStats(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) (domain.NumericStats, error) {
	resolved, tz, err := s.preparePivotFilter(ctx, f, pq, "session")
	if err != nil {
		return domain.NumericStats{}, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return domain.NumericStats{}, err
	}
	propPh := ab.add(pq.PropertyName)

	query := fmt.Sprintf(`
		WITH filtered_sessions AS (
			SELECT DISTINCT we.session_id, we.website_id
			FROM website_events we
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  %s
		)
		SELECT
			COALESCE(SUM(CAST(sd.number_value AS DOUBLE PRECISION)), 0)::double precision AS total,
			COALESCE(AVG(CAST(sd.number_value AS DOUBLE PRECISION)), 0)::double precision AS average,
			COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY sd.number_value), 0)::double precision AS median,
			COALESCE(MAX(sd.number_value), 0)::double precision AS max,
			COALESCE(MIN(sd.number_value), 0)::double precision AS min
		FROM session_data sd
		JOIN filtered_sessions fs
		  ON fs.session_id = sd.session_id
		 AND fs.website_id = sd.website_id
		WHERE sd.website_id = %s
		  AND sd.data_key = %s
		  AND sd.data_type = 2
	`, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses, wPh, propPh)

	return s.scanNumericStats(ctx, query, ab.args)
}

// GetSessionDataPropertySeries returns time-bucketed distinct session counts grouped by string/boolean session property value.
func (s *Store) GetSessionDataPropertySeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	resolved, tz, err := s.preparePivotFilter(ctx, f, pq, "session")
	if err != nil {
		return nil, err
	}
	unit, dateFmt, err := resolveUnitFormat(resolved.Unit)
	if err != nil {
		return nil, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)
	tzPh := ab.tzPlaceholder(tz)

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}
	propPh := ab.add(pq.PropertyName)

	query := fmt.Sprintf(`
		SELECT
			COALESCE(sd.string_value, '') AS x,
			to_char(date_trunc('%s', sd.created_at AT TIME ZONE %s), '%s') AS t,
			COUNT(DISTINCT sd.session_id)::double precision AS y
		FROM website_events we
		%s
		%s
		JOIN session_data sd
		  ON sd.session_id = we.session_id
		 AND sd.website_id = we.website_id
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type != 5
		  AND sd.data_key = %s
		  AND sd.data_type IN (1, 3)
		  %s
		GROUP BY 1, 2
		ORDER BY 2, 1
	`, unit, tzPh, dateFmt, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, propPh, built.whereClauses)

	return s.scanPivotSeries(ctx, query, ab.args, true)
}
