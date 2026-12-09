package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

const (
	defaultPageSize = 20
	maxPage         = 100000
	maxPageSize     = 10000
)

func normalizePagePagination(page, pageSize int) (limit, offset int) {
	if page <= 0 {
		page = 1
	} else if page > maxPage {
		page = maxPage
	}
	if pageSize <= 0 {
		pageSize = defaultPageSize
	} else if pageSize > maxPageSize {
		pageSize = maxPageSize
	}
	return pageSize, (page - 1) * pageSize
}

func resolveUnitFormat(unit string) (resolvedUnit, dateFmt string, err error) {
	if unit == "" {
		unit = store.UnitDay
	}
	fmtStr, ok := dateTruncFormats[unit]
	if !ok {
		return "", "", fmt.Errorf("%w: unsupported time unit %q", domain.ErrValidation, unit)
	}
	return unit, fmtStr, nil
}

func mergePivotPropertyFilters(
	base []store.PropertyFilterPredicate,
	extra []store.PropertyFilterPredicate,
	defaultScope string,
) []store.PropertyFilterPredicate {
	if len(base) == 0 && len(extra) == 0 {
		return nil
	}
	out := make([]store.PropertyFilterPredicate, 0, len(base)+len(extra))
	out = append(out, base...)
	for _, pf := range extra {
		if pf.Scope == "" {
			pf.Scope = defaultScope
		}
		out = append(out, pf)
	}
	return out
}

func safeJSONArrayExpr(col string) string {
	return fmt.Sprintf(
		"CASE WHEN %s IS NOT NULL AND LEFT(BTRIM(%s), 1) = '[' AND RIGHT(BTRIM(%s), 1) = ']' THEN BTRIM(%s)::jsonb ELSE '[]'::jsonb END",
		col, col, col, col,
	)
}

func trimmedNumberTextExpr(col string) string {
	return fmt.Sprintf(
		"CASE WHEN POSITION('.' IN %s::text) > 0 THEN RTRIM(RTRIM(%s::text, '0'), '.') ELSE %s::text END",
		col, col, col,
	)
}

func formatDataValueExpr(alias string) string {
	numExpr := trimmedNumberTextExpr(alias + ".number_value")
	return fmt.Sprintf(`COALESCE(
		CASE
			WHEN %s.data_type = 2 THEN
				CASE
					WHEN %s.string_value IS NOT NULL AND %s.string_value != '' THEN REPLACE(%s.string_value, '.0000', '')
					WHEN %s.number_value IS NOT NULL THEN %s
					ELSE ''
				END
			WHEN %s.data_type = 4 THEN to_char(date_trunc('hour', %s.date_value AT TIME ZONE 'UTC'), 'YYYY-MM-DD"T"HH24:00:00"Z"')
			ELSE %s.string_value
		END,
		''
	)`, alias, alias, alias, alias, alias, numExpr, alias, alias, alias)
}

func formatPivotValueExpr(alias, tzPh string) string {
	numExpr := trimmedNumberTextExpr(alias + ".number_value")
	return fmt.Sprintf(`COALESCE(
		CASE WHEN %s.data_type = 1 THEN %s.string_value END,
		CASE WHEN %s.data_type = 2 THEN
			COALESCE(
				CASE WHEN %s.number_value IS NOT NULL THEN %s END,
				REPLACE(%s.string_value, '.0000', '')
			)
		END,
		CASE WHEN %s.data_type = 3 THEN %s.string_value END,
		CASE WHEN %s.data_type = 4 THEN to_char(%s.date_value AT TIME ZONE %s, 'YYYY-MM-DD"T"HH24:MI:SS"Z"') END,
		CASE WHEN %s.data_type = 5 THEN %s.string_value END,
		''
	)`, alias, alias, alias, alias, numExpr, alias, alias, alias, alias, alias, tzPh, alias, alias)
}

func numericAggExpr(metric, colExpr string, distinctSessionCount bool) (string, error) {
	switch metric {
	case "", "sum":
		return fmt.Sprintf("COALESCE(SUM(CAST(%s AS DOUBLE PRECISION)), 0)::double precision", colExpr), nil
	case "avg":
		return fmt.Sprintf("COALESCE(AVG(CAST(%s AS DOUBLE PRECISION)), 0)::double precision", colExpr), nil
	case "count":
		if distinctSessionCount {
			return "COUNT(DISTINCT sd.session_id)::double precision", nil
		}
		return "COUNT(*)::double precision", nil
	default:
		return "", fmt.Errorf("%w: unsupported numeric metric %q", domain.ErrValidation, metric)
	}
}

func (s *Store) preparePivotFilter(
	ctx context.Context,
	filter store.AnalyticsFilter,
	pq store.PivotQuery,
	defaultScope string,
) (store.AnalyticsFilter, string, error) {
	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
	if err != nil {
		return store.AnalyticsFilter{}, "", err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return store.AnalyticsFilter{}, "", err
	}
	resolved.ExcludeBounce = false
	resolved.PropertyFilters = mergePivotPropertyFilters(resolved.PropertyFilters, pq.PropertyFilters, defaultScope)
	return resolved, tz, nil
}

func (s *Store) scanPivotSeries(ctx context.Context, query string, args []any, grouped bool) ([]domain.PivotSeriesPoint, error) {
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.PivotSeriesPoint{}
	for rows.Next() {
		var pt domain.PivotSeriesPoint
		if grouped {
			if err := rows.Scan(&pt.X, &pt.T, &pt.Y); err != nil {
				return nil, err
			}
		} else {
			if err := rows.Scan(&pt.T, &pt.Y); err != nil {
				return nil, err
			}
		}
		out = append(out, pt)
	}
	return out, rows.Err()
}

func (s *Store) scanNumericStats(ctx context.Context, query string, args []any) (domain.NumericStats, error) {
	var out domain.NumericStats
	err := s.pool.QueryRow(ctx, query, args...).Scan(
		&out.Total, &out.Average, &out.Median, &out.Max, &out.Min,
	)
	if err != nil {
		return domain.NumericStats{}, mapPGError(err)
	}
	return out, nil
}

// ListWebsiteEvents returns paginated raw events (excluding performance events) with optional search and maxResults cap.
func (s *Store) ListWebsiteEvents(
	ctx context.Context,
	f store.AnalyticsFilter,
	page, pageSize, maxResults int,
) ([]domain.WebsiteEventRow, int, bool, error) {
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

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, 0, false, err
	}

	searchClause := ""
	if strings.TrimSpace(resolved.Search) != "" {
		schPh := ab.add("%" + escapeLike(strings.TrimSpace(resolved.Search)) + "%")
		searchClause = fmt.Sprintf(
			`AND ((we.event_name ILIKE %s ESCAPE '\' AND we.event_type = 2) OR (we.url_path ILIKE %s ESCAPE '\' AND we.event_type = 1))`,
			schPh, schPh,
		)
	}

	eventQuery := fmt.Sprintf(`
		SELECT we.event_id, we.created_at
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type != 5
		  %s
		  %s
	`, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses, searchClause)

	var countQuery string
	countArgs := ab.args
	if maxResults > 0 {
		capPh := fmt.Sprintf("$%d", len(ab.args)+1)
		countArgs = append(append([]any(nil), ab.args...), maxResults+1)
		countQuery = fmt.Sprintf(`SELECT COUNT(*)::bigint FROM (SELECT 1 FROM (%s) t LIMIT %s) t2`, eventQuery, capPh)
	} else {
		countQuery = fmt.Sprintf(`SELECT COUNT(*)::bigint FROM (%s) t`, eventQuery)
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
		return []domain.WebsiteEventRow{}, 0, isCapped, nil
	}
	if offset >= total {
		return []domain.WebsiteEventRow{}, total, isCapped, nil
	}

	effectiveLimit := limit
	if maxResults > 0 && offset+effectiveLimit > total {
		effectiveLimit = total - offset
	}
	limPh := ab.add(effectiveLimit)
	offPh := ab.add(offset)
	dataQuery := fmt.Sprintf(`
		WITH paged_events AS (
			%s
			ORDER BY we.created_at DESC, we.event_id DESC
			LIMIT %s OFFSET %s
		),
		paged_event_data AS (
			SELECT DISTINCT ed.website_event_id AS event_id
			FROM event_data ed
			JOIN paged_events pe ON pe.event_id = ed.website_event_id
			WHERE ed.website_id = %s
			  AND ed.created_at BETWEEN %s AND %s
		)
		SELECT
			we.event_id,
			we.website_id,
			we.session_id,
			we.visit_id,
			we.created_at,
			we.hostname,
			we.url_path,
			we.url_query,
			we.referrer_path,
			we.referrer_query,
			we.referrer_domain,
			COALESCE(BTRIM(s.country), ''),
			COALESCE(s.city, ''),
			COALESCE(s.device, ''),
			COALESCE(s.os, ''),
			COALESCE(s.browser, ''),
			we.page_title,
			we.event_type,
			we.event_name,
			(ped.event_id IS NOT NULL) AS has_data
		FROM paged_events pe
		JOIN website_events we ON we.event_id = pe.event_id
		LEFT JOIN sessions s
		  ON s.session_id = we.session_id
		 AND s.website_id = we.website_id
		LEFT JOIN paged_event_data ped ON ped.event_id = we.event_id
		ORDER BY pe.created_at DESC, we.event_id DESC
	`, eventQuery, limPh, offPh, wPh, sPh, ePh)

	rows, err := s.pool.Query(ctx, dataQuery, ab.args...)
	if err != nil {
		return nil, 0, false, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.WebsiteEventRow{}
	for rows.Next() {
		var r domain.WebsiteEventRow
		if err := rows.Scan(
			&r.ID, &r.WebsiteID, &r.SessionID, &r.VisitID, &r.CreatedAt,
			&r.Hostname, &r.URLPath, &r.URLQuery, &r.ReferrerPath, &r.ReferrerQuery,
			&r.ReferrerDomain, &r.Country, &r.City, &r.Device, &r.OS, &r.Browser,
			&r.PageTitle, &r.EventType, &r.EventName, &r.HasData,
		); err != nil {
			return nil, 0, false, err
		}
		out = append(out, r)
	}
	return out, total, isCapped, rows.Err()
}

// GetEventsSeries returns time-bucketed custom-event counts grouped by event_name.
func (s *Store) GetEventsSeries(ctx context.Context, f store.AnalyticsFilter) ([]domain.EventSeriesPoint, error) {
	resolved, err := s.resolveAnalyticsFilter(ctx, f)
	if err != nil {
		return nil, err
	}
	unit, dateFmt, err := resolveUnitFormat(resolved.Unit)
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
	tzPh := ab.tzPlaceholder(tz)

	fNoBounce := resolved
	fNoBounce.ExcludeBounce = false
	built, err := buildAnalyticsFilter(&ab, fNoBounce, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	limitClause := ""
	if resolved.Limit > 0 {
		limPh := ab.add(resolved.Limit)
		limitClause = fmt.Sprintf(`AND we.event_name IN (
			SELECT event_name
			FROM website_events
			WHERE website_id = %s
			  AND created_at BETWEEN %s AND %s
			  AND event_type = 2
			GROUP BY event_name
			ORDER BY COUNT(*) DESC
			LIMIT %s
		)`, wPh, sPh, ePh, limPh)
	}

	query := fmt.Sprintf(`
		SELECT
			we.event_name AS x,
			to_char(date_trunc('%s', we.created_at AT TIME ZONE %s), '%s') AS t,
			COUNT(*)::bigint AS y
		FROM website_events we
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type = 2
		  %s
		  %s
		GROUP BY 1, 2
		ORDER BY 2, 1
	`, unit, tzPh, dateFmt, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses, limitClause)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.EventSeriesPoint{}
	for rows.Next() {
		var pt domain.EventSeriesPoint
		if err := rows.Scan(&pt.X, &pt.T, &pt.Y); err != nil {
			return nil, err
		}
		out = append(out, pt)
	}
	return out, rows.Err()
}

// GetWebsiteEventStats aggregates total custom events, visitors, visits, and unique event names.
func (s *Store) GetWebsiteEventStats(ctx context.Context, f store.AnalyticsFilter) (domain.EventStatsSummary, error) {
	resolved, err := s.resolveAnalyticsFilter(ctx, f)
	if err != nil {
		return domain.EventStatsSummary{}, err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return domain.EventStatsSummary{}, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	fNoBounce := resolved
	fNoBounce.ExcludeBounce = false
	built, err := buildAnalyticsFilter(&ab, fNoBounce, wPh, sPh, ePh, tz, false)
	if err != nil {
		return domain.EventStatsSummary{}, err
	}

	query := fmt.Sprintf(`
		SELECT
			COUNT(*)::bigint AS events,
			COUNT(DISTINCT we.session_id)::bigint AS visitors,
			COUNT(DISTINCT we.visit_id)::bigint AS visits,
			COUNT(DISTINCT we.event_name)::bigint AS unique_events
		FROM website_events we
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type = 2
		  %s
	`, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

	var out domain.EventStatsSummary
	err = s.pool.QueryRow(ctx, query, ab.args...).Scan(
		&out.Events, &out.Visitors, &out.Visits, &out.UniqueEvents,
	)
	if err != nil {
		return domain.EventStatsSummary{}, mapPGError(err)
	}
	return out, nil
}

// ListEventData returns paginated event_data items grouped by event_id.
func (s *Store) ListEventData(
	ctx context.Context,
	f store.AnalyticsFilter,
	page, pageSize int,
) ([]domain.EventDataGroup, int, error) {
	resolved, err := s.resolveAnalyticsFilter(ctx, f)
	if err != nil {
		return nil, 0, err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return nil, 0, err
	}
	limit, offset := normalizePagePagination(page, pageSize)

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	resolved.ExcludeBounce = false
	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, 0, err
	}

	eventQuery := fmt.Sprintf(`
		SELECT we.event_id, MAX(we.created_at) AS sort_created_at
		FROM website_events we
		JOIN event_data ed
		  ON ed.website_event_id = we.event_id
		 AND ed.website_id = %s
		 AND ed.created_at BETWEEN %s AND %s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  %s
		GROUP BY we.event_id
	`, wPh, sPh, ePh, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

	var total int
	if err := s.pool.QueryRow(ctx, fmt.Sprintf(`SELECT COUNT(*)::bigint FROM (%s) t`, eventQuery), ab.args...).Scan(&total); err != nil {
		return nil, 0, mapPGError(err)
	}
	if total == 0 {
		return []domain.EventDataGroup{}, 0, nil
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)
	dataQuery := fmt.Sprintf(`
		WITH paged_events AS (
			%s
			ORDER BY sort_created_at DESC, event_id DESC
			LIMIT %s OFFSET %s
		)
		SELECT
			ed.website_id,
			ed.website_event_id,
			we.event_name,
			ed.data_key,
			ed.string_value,
			ed.number_value::double precision,
			ed.date_value,
			ed.data_type,
			ed.created_at
		FROM event_data ed
		JOIN website_events we
		  ON we.event_id = ed.website_event_id
		 AND we.website_id = %s
		 AND we.created_at BETWEEN %s AND %s
		JOIN paged_events pe ON pe.event_id = ed.website_event_id
		WHERE ed.website_id = %s
		  AND ed.created_at BETWEEN %s AND %s
		ORDER BY pe.sort_created_at DESC, ed.created_at DESC, ed.data_key ASC
	`, eventQuery, limPh, offPh, wPh, sPh, ePh, wPh, sPh, ePh)

	rows, err := s.pool.Query(ctx, dataQuery, ab.args...)
	if err != nil {
		return nil, 0, mapPGError(err)
	}
	defer rows.Close()

	groups := []domain.EventDataGroup{}
	indexByEventID := make(map[uuid.UUID]int)
	for rows.Next() {
		var item domain.EventDataItem
		if err := rows.Scan(
			&item.WebsiteID, &item.EventID, &item.EventName,
			&item.DataKey, &item.StringValue, &item.NumberValue,
			&item.DateValue, &item.DataType, &item.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		idx, ok := indexByEventID[item.EventID]
		if !ok {
			idx = len(groups)
			indexByEventID[item.EventID] = idx
			groups = append(groups, domain.EventDataGroup{
				WebsiteID:       item.WebsiteID,
				EventID:         item.EventID,
				EventName:       item.EventName,
				EventProperties: []domain.EventDataItem{},
			})
		}
		groups[idx].EventProperties = append(groups[idx].EventProperties, item)
	}
	return groups, total, rows.Err()
}

// GetEventDataEvents returns event property summaries, optionally detailed by property value for a single eventName.
func (s *Store) GetEventDataEvents(ctx context.Context, f store.AnalyticsFilter, eventName string) ([]domain.EventDataEventRow, error) {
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

	var query string
	if eventName != "" {
		evPh := ab.add(eventName)
		query = fmt.Sprintf(`
			SELECT
				we.event_name,
				ed.data_key,
				ed.data_type,
				ed.string_value,
				COUNT(*)::bigint AS total
			FROM event_data ed
			INNER JOIN website_events we
			  ON we.event_id = ed.website_event_id
			 AND we.website_id = %s
			 AND we.created_at BETWEEN %s AND %s
			%s
			%s
			WHERE ed.website_id = %s
			  AND ed.created_at BETWEEN %s AND %s
			  AND we.event_name = %s
			  %s
			GROUP BY we.event_name, ed.data_key, ed.data_type, ed.string_value
			ORDER BY 1 ASC, 2 ASC, 3 ASC, 5 DESC
		`, wPh, sPh, ePh, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, evPh, built.whereClauses)
	} else {
		query = fmt.Sprintf(`
			SELECT
				we.event_name,
				ed.data_key,
				ed.data_type,
				NULL::text AS property_value,
				COUNT(*)::bigint AS total
			FROM event_data ed
			INNER JOIN website_events we
			  ON we.event_id = ed.website_event_id
			 AND we.website_id = %s
			 AND we.created_at BETWEEN %s AND %s
			%s
			%s
			WHERE ed.website_id = %s
			  AND ed.created_at BETWEEN %s AND %s
			  %s
			GROUP BY we.event_name, ed.data_key, ed.data_type
			ORDER BY 1 ASC, 2 ASC
			LIMIT 500
		`, wPh, sPh, ePh, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)
	}

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.EventDataEventRow{}
	for rows.Next() {
		var r domain.EventDataEventRow
		if err := rows.Scan(&r.EventName, &r.PropertyName, &r.DataType, &r.PropertyValue, &r.Total); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetEventDataFields returns property keys, types, and counts across event_data (optionally scoped to eventName).
func (s *Store) GetEventDataFields(ctx context.Context, f store.AnalyticsFilter, eventName string) ([]domain.EventDataFieldRow, error) {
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

	eventNameClause := ""
	if eventName != "" {
		evPh := ab.add(eventName)
		eventNameClause = fmt.Sprintf("AND we.event_name = %s", evPh)
	}

	query := fmt.Sprintf(`
		SELECT
			ed.data_key AS property_name,
			ed.data_type AS data_type,
			COUNT(*)::bigint AS total
		FROM event_data ed
		JOIN website_events we
		  ON we.event_id = ed.website_event_id
		 AND we.website_id = %s
		 AND we.created_at BETWEEN %s AND %s
		 %s
		%s
		%s
		WHERE ed.website_id = %s
		  AND ed.created_at BETWEEN %s AND %s
		  %s
		GROUP BY ed.data_key, ed.data_type
		ORDER BY 3 DESC, 1 ASC
	`, wPh, sPh, ePh, eventNameClause, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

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

// GetEventDataProperties returns top 500 (event_name, property_name, data_type) combinations ordered by total count.
func (s *Store) GetEventDataProperties(ctx context.Context, f store.AnalyticsFilter) ([]domain.EventDataEventRow, error) {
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

	query := fmt.Sprintf(`
		SELECT
			we.event_name,
			ed.data_key,
			ed.data_type,
			COUNT(*)::bigint AS total
		FROM event_data ed
		JOIN website_events we
		  ON we.event_id = ed.website_event_id
		 AND we.website_id = %s
		 AND we.created_at BETWEEN %s AND %s
		%s
		%s
		WHERE ed.website_id = %s
		  AND ed.created_at BETWEEN %s AND %s
		  %s
		GROUP BY we.event_name, ed.data_key, ed.data_type
		ORDER BY 4 DESC, 1 ASC, 2 ASC
		LIMIT 500
	`, wPh, sPh, ePh, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.EventDataEventRow{}
	for rows.Next() {
		var r domain.EventDataEventRow
		if err := rows.Scan(&r.EventName, &r.PropertyName, &r.DataType, &r.Total); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetEventDataStats summarizes distinct events with data, distinct property keys, and total records.
func (s *Store) GetEventDataStats(ctx context.Context, f store.AnalyticsFilter) (domain.EventDataStats, error) {
	resolved, err := s.resolveAnalyticsFilter(ctx, f)
	if err != nil {
		return domain.EventDataStats{}, err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return domain.EventDataStats{}, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	resolved.ExcludeBounce = false
	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return domain.EventDataStats{}, err
	}

	query := fmt.Sprintf(`
		SELECT
			COALESCE(COUNT(DISTINCT t.website_event_id), 0)::bigint AS events,
			COALESCE(COUNT(DISTINCT t.data_key), 0)::bigint AS properties,
			COALESCE(SUM(t.total), 0)::bigint AS records
		FROM (
			SELECT
				ed.website_event_id,
				ed.data_key,
				COUNT(*)::bigint AS total
			FROM event_data ed
			JOIN website_events we
			  ON we.event_id = ed.website_event_id
			 AND we.website_id = %s
			 AND we.created_at BETWEEN %s AND %s
			%s
			%s
			WHERE ed.website_id = %s
			  AND ed.created_at BETWEEN %s AND %s
			  %s
			GROUP BY ed.website_event_id, ed.data_key
		) t
	`, wPh, sPh, ePh, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

	var out domain.EventDataStats
	err = s.pool.QueryRow(ctx, query, ab.args...).Scan(&out.Events, &out.Properties, &out.Records)
	if err != nil {
		return domain.EventDataStats{}, mapPGError(err)
	}
	return out, nil
}

// GetEventDataValues returns the top 100 property values with counts and pre-limit grandTotal.
func (s *Store) GetEventDataValues(
	ctx context.Context,
	f store.AnalyticsFilter,
	eventName, propertyName string,
	dataType int16,
) ([]domain.EventDataValueRow, error) {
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

	eventNameClause := ""
	if eventName != "" {
		evPh := ab.add(eventName)
		eventNameClause = fmt.Sprintf("AND we.event_name = %s", evPh)
	}
	propPh := ab.add(propertyName)

	var query string
	if dataType == store.DataTypeArray {
		query = fmt.Sprintf(`
			SELECT
				array_item.value AS value,
				COUNT(*)::bigint AS total,
				(SUM(COUNT(*)) OVER ())::bigint AS grand_total
			FROM event_data ed
			JOIN website_events we
			  ON we.event_id = ed.website_event_id
			 AND we.website_id = %s
			 AND we.created_at BETWEEN %s AND %s
			 AND we.event_type = 2
			 %s
			CROSS JOIN LATERAL jsonb_array_elements_text(%s) AS array_item(value)
			%s
			%s
			WHERE ed.website_id = %s
			  AND ed.created_at BETWEEN %s AND %s
			  AND ed.data_key = %s
			  AND ed.data_type = 5
			  %s
			GROUP BY array_item.value
			ORDER BY 2 DESC, 1 ASC
			LIMIT 100
		`, wPh, sPh, ePh, eventNameClause, safeJSONArrayExpr("ed.string_value"), built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, propPh, built.whereClauses)
	} else {
		dtClause := ""
		if dataType > 0 {
			dtPh := ab.add(dataType)
			dtClause = fmt.Sprintf("AND ed.data_type = %s", dtPh)
		}
		query = fmt.Sprintf(`
			SELECT
				%s AS value,
				COUNT(*)::bigint AS total,
				(SUM(COUNT(*)) OVER ())::bigint AS grand_total
			FROM event_data ed
			JOIN website_events we
			  ON we.event_id = ed.website_event_id
			 AND we.website_id = %s
			 AND we.created_at BETWEEN %s AND %s
			 AND we.event_type = 2
			 %s
			%s
			%s
			WHERE ed.website_id = %s
			  AND ed.created_at BETWEEN %s AND %s
			  AND ed.data_key = %s
			  %s
			  %s
			GROUP BY 1
			ORDER BY 2 DESC, 1 ASC
			LIMIT 100
		`, formatDataValueExpr("ed"), wPh, sPh, ePh, eventNameClause, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, propPh, dtClause, built.whereClauses)
	}

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.EventDataValueRow{}
	for rows.Next() {
		var r domain.EventDataValueRow
		if err := rows.Scan(&r.Value, &r.Total, &r.GrandTotal); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetEventDataByID returns all typed event_data properties for a single event.
func (s *Store) GetEventDataByID(ctx context.Context, websiteID, eventID uuid.UUID) ([]domain.EventDataItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT
			ed.website_id,
			ed.website_event_id,
			we.event_name,
			ed.data_key,
			ed.string_value,
			ed.number_value::double precision,
			ed.date_value,
			ed.data_type,
			ed.created_at
		FROM event_data ed
		JOIN website_events we
		  ON we.event_id = ed.website_event_id
		 AND we.website_id = $1
		WHERE ed.website_id = $1
		  AND ed.website_event_id = $2
		ORDER BY ed.data_key ASC
	`, websiteID, eventID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.EventDataItem{}
	for rows.Next() {
		var item domain.EventDataItem
		if err := rows.Scan(
			&item.WebsiteID, &item.EventID, &item.EventName,
			&item.DataKey, &item.StringValue, &item.NumberValue,
			&item.DateValue, &item.DataType, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// GetEventDataPivot returns paginated pivoted event rows with aligned propertyKeys and propertyValues.
func (s *Store) GetEventDataPivot(
	ctx context.Context,
	f store.AnalyticsFilter,
	pq store.PivotQuery,
	page, pageSize int,
) ([]domain.DataPivotRow, int, error) {
	resolved, tz, err := s.preparePivotFilter(ctx, f, pq, "event")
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

	eventClause := ""
	if pq.EventName != "" {
		evPh := ab.add(pq.EventName)
		eventClause = fmt.Sprintf("AND we.event_name = %s", evPh)
	}

	eventQuery := fmt.Sprintf(`
		SELECT we.event_id, MAX(we.created_at) AS sort_created_at
		FROM website_events we
		JOIN event_data ed
		  ON ed.website_event_id = we.event_id
		 AND ed.website_id = %s
		 AND ed.created_at BETWEEN %s AND %s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  %s
		  %s
		GROUP BY we.event_id
	`, wPh, sPh, ePh, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, eventClause, built.whereClauses)

	var total int
	if err := s.pool.QueryRow(ctx, fmt.Sprintf(`SELECT COUNT(*)::bigint FROM (%s) t`, eventQuery), ab.args...).Scan(&total); err != nil {
		return nil, 0, mapPGError(err)
	}
	if total == 0 {
		return []domain.DataPivotRow{}, 0, nil
	}

	tzPh := ab.tzPlaceholder(tz)
	limPh := ab.add(limit)
	offPh := ab.add(offset)
	dataQuery := fmt.Sprintf(`
		WITH paged_events AS (
			%s
			ORDER BY sort_created_at DESC, event_id DESC
			LIMIT %s OFFSET %s
		)
		SELECT
			we.event_id,
			we.session_id,
			we.event_name,
			we.url_path,
			MAX(we.created_at) AS created_at,
			array_agg(ed.data_key ORDER BY ed.data_key ASC) AS property_keys,
			array_agg(%s ORDER BY ed.data_key ASC) AS property_values
		FROM event_data ed
		JOIN website_events we
		  ON we.event_id = ed.website_event_id
		 AND we.website_id = %s
		JOIN paged_events pe ON pe.event_id = ed.website_event_id
		WHERE ed.website_id = %s
		  AND ed.created_at BETWEEN %s AND %s
		GROUP BY we.event_id, we.session_id, we.event_name, we.url_path, pe.sort_created_at
		ORDER BY pe.sort_created_at DESC, we.event_id DESC
	`, eventQuery, limPh, offPh, formatPivotValueExpr("ed", tzPh), wPh, wPh, sPh, ePh)

	rows, err := s.pool.Query(ctx, dataQuery, ab.args...)
	if err != nil {
		return nil, 0, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.DataPivotRow{}
	for rows.Next() {
		var r domain.DataPivotRow
		if err := rows.Scan(
			&r.EventID, &r.SessionID, &r.EventName, &r.URLPath, &r.CreatedAt,
			&r.PropertyKeys, &r.PropertyValues,
		); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// GetEventDataArraySeries returns time-bucketed occurrence counts for each element of an array event property.
func (s *Store) GetEventDataArraySeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	resolved, tz, err := s.preparePivotFilter(ctx, f, pq, "event")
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

	eventClause := ""
	if pq.EventName != "" {
		evPh := ab.add(pq.EventName)
		eventClause = fmt.Sprintf("AND we.event_name = %s", evPh)
	}
	propPh := ab.add(pq.PropertyName)

	query := fmt.Sprintf(`
		SELECT
			array_item.value AS x,
			to_char(date_trunc('%s', ed.created_at AT TIME ZONE %s), '%s') AS t,
			COUNT(*)::double precision AS y
		FROM event_data ed
		JOIN website_events we
		  ON we.event_id = ed.website_event_id
		 AND we.website_id = %s
		 AND we.created_at BETWEEN %s AND %s
		 AND we.event_type = 2
		 %s
		CROSS JOIN LATERAL jsonb_array_elements_text(%s) AS array_item(value)
		%s
		%s
		WHERE ed.website_id = %s
		  AND ed.created_at BETWEEN %s AND %s
		  AND ed.data_key = %s
		  AND ed.data_type = 5
		  %s
		GROUP BY 1, 2
		ORDER BY 2, 1
	`, unit, tzPh, dateFmt, wPh, sPh, ePh, eventClause, safeJSONArrayExpr("ed.string_value"), built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, propPh, built.whereClauses)

	return s.scanPivotSeries(ctx, query, ab.args, true)
}

// GetEventDataDateSeries returns counts grouped by exact second-precision timestamp of a date event property.
func (s *Store) GetEventDataDateSeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	resolved, tz, err := s.preparePivotFilter(ctx, f, pq, "event")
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

	eventClause := ""
	if pq.EventName != "" {
		evPh := ab.add(pq.EventName)
		eventClause = fmt.Sprintf("AND we.event_name = %s", evPh)
	}
	propPh := ab.add(pq.PropertyName)

	query := fmt.Sprintf(`
		SELECT
			to_char(ed.date_value AT TIME ZONE %s, 'YYYY-MM-DD"T"HH24:MI:SS"Z"') AS t,
			COUNT(*)::double precision AS y
		FROM event_data ed
		JOIN website_events we
		  ON we.event_id = ed.website_event_id
		 AND we.website_id = %s
		 AND we.created_at BETWEEN %s AND %s
		 AND we.event_type = 2
		 %s
		%s
		%s
		WHERE ed.website_id = %s
		  AND ed.created_at BETWEEN %s AND %s
		  AND ed.data_key = %s
		  AND ed.data_type = 4
		  AND ed.date_value IS NOT NULL
		  %s
		GROUP BY 1
		ORDER BY 1
	`, tzPh, wPh, sPh, ePh, eventClause, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, propPh, built.whereClauses)

	return s.scanPivotSeries(ctx, query, ab.args, false)
}

// GetEventDataNumericSeries returns time-bucketed sum, avg, or count over a numeric event property.
func (s *Store) GetEventDataNumericSeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	resolved, tz, err := s.preparePivotFilter(ctx, f, pq, "event")
	if err != nil {
		return nil, err
	}
	unit, dateFmt, err := resolveUnitFormat(resolved.Unit)
	if err != nil {
		return nil, err
	}
	aggExpr, err := numericAggExpr(pq.Metric, "ed.number_value", false)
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

	eventClause := ""
	if pq.EventName != "" {
		evPh := ab.add(pq.EventName)
		eventClause = fmt.Sprintf("AND we.event_name = %s", evPh)
	}
	propPh := ab.add(pq.PropertyName)

	query := fmt.Sprintf(`
		SELECT
			to_char(date_trunc('%s', ed.created_at AT TIME ZONE %s), '%s') AS t,
			%s AS y
		FROM event_data ed
		JOIN website_events we
		  ON we.event_id = ed.website_event_id
		 AND we.website_id = %s
		 AND we.created_at BETWEEN %s AND %s
		 AND we.event_type = 2
		 %s
		%s
		%s
		WHERE ed.website_id = %s
		  AND ed.created_at BETWEEN %s AND %s
		  AND ed.data_key = %s
		  AND ed.data_type = 2
		  %s
		GROUP BY 1
		ORDER BY 1
	`, unit, tzPh, dateFmt, aggExpr, wPh, sPh, ePh, eventClause, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, propPh, built.whereClauses)

	return s.scanPivotSeries(ctx, query, ab.args, false)
}

// GetEventDataNumericStats computes total, average, median (p50), max, and min for a numeric event property.
func (s *Store) GetEventDataNumericStats(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) (domain.NumericStats, error) {
	resolved, tz, err := s.preparePivotFilter(ctx, f, pq, "event")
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

	eventClause := ""
	if pq.EventName != "" {
		evPh := ab.add(pq.EventName)
		eventClause = fmt.Sprintf("AND we.event_name = %s", evPh)
	}
	propPh := ab.add(pq.PropertyName)

	query := fmt.Sprintf(`
		SELECT
			COALESCE(SUM(CAST(ed.number_value AS DOUBLE PRECISION)), 0)::double precision AS total,
			COALESCE(AVG(CAST(ed.number_value AS DOUBLE PRECISION)), 0)::double precision AS average,
			COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY ed.number_value), 0)::double precision AS median,
			COALESCE(MAX(ed.number_value), 0)::double precision AS max,
			COALESCE(MIN(ed.number_value), 0)::double precision AS min
		FROM event_data ed
		JOIN website_events we
		  ON we.event_id = ed.website_event_id
		 AND we.website_id = %s
		 AND we.created_at BETWEEN %s AND %s
		 AND we.event_type = 2
		 %s
		%s
		%s
		WHERE ed.website_id = %s
		  AND ed.created_at BETWEEN %s AND %s
		  AND ed.data_key = %s
		  AND ed.data_type = 2
		  %s
	`, wPh, sPh, ePh, eventClause, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, propPh, built.whereClauses)

	return s.scanNumericStats(ctx, query, ab.args)
}

// GetEventDataPropertySeries returns time-bucketed counts grouped by string/boolean event property value.
func (s *Store) GetEventDataPropertySeries(ctx context.Context, f store.AnalyticsFilter, pq store.PivotQuery) ([]domain.PivotSeriesPoint, error) {
	resolved, tz, err := s.preparePivotFilter(ctx, f, pq, "event")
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

	eventClause := ""
	if pq.EventName != "" {
		evPh := ab.add(pq.EventName)
		eventClause = fmt.Sprintf("AND we.event_name = %s", evPh)
	}
	propPh := ab.add(pq.PropertyName)

	query := fmt.Sprintf(`
		SELECT
			COALESCE(ed.string_value, '') AS x,
			to_char(date_trunc('%s', ed.created_at AT TIME ZONE %s), '%s') AS t,
			COUNT(*)::double precision AS y
		FROM event_data ed
		JOIN website_events we
		  ON we.event_id = ed.website_event_id
		 AND we.website_id = %s
		 AND we.created_at BETWEEN %s AND %s
		 AND we.event_type = 2
		 %s
		%s
		%s
		WHERE ed.website_id = %s
		  AND ed.created_at BETWEEN %s AND %s
		  AND ed.data_key = %s
		  AND ed.data_type IN (1, 3)
		  %s
		GROUP BY 1, 2
		ORDER BY 2, 1
	`, unit, tzPh, dateFmt, wPh, sPh, ePh, eventClause, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, propPh, built.whereClauses)

	return s.scanPivotSeries(ctx, query, ab.args, true)
}
