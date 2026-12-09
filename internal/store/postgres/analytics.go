package postgres

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

var _ store.AnalyticsStore = (*Store)(nil)

var dateTruncFormats = map[string]string{
	"minute": `YYYY-MM-DD"T"HH24:MI:00"Z"`,
	"hour":   `YYYY-MM-DD"T"HH24:00:00"Z"`,
	"day":    `YYYY-MM-DD"T"HH24:00:00"Z"`,
	"month":  `YYYY-MM-01"T"HH24:00:00"Z"`,
	"year":   `YYYY-01-01"T"HH24:00:00"Z"`,
}

var eventMetricColumnAllowlist = map[string]string{
	"path":        "we.url_path",
	"entry":       "we.url_path",
	"exit":        "we.url_path",
	"referrer":    "we.referrer_domain",
	"domain":      "we.referrer_domain",
	"title":       "we.page_title",
	"query":       "we.url_query",
	"event":       "we.event_name",
	"tag":         "we.tag",
	"hostname":    "we.hostname",
	"utmSource":   "we.utm_source",
	"utmMedium":   "we.utm_medium",
	"utmCampaign": "we.utm_campaign",
	"utmContent":  "we.utm_content",
	"utmTerm":     "we.utm_term",
}

var sessionMetricColumnAllowlist = map[string]string{
	"browser":    "s.browser",
	"os":         "s.os",
	"device":     "s.device",
	"screen":     "s.screen",
	"language":   "LOWER(LEFT(s.language, 2))",
	"country":    "BTRIM(s.country)",
	"city":       "s.city",
	"region":     "s.region",
	"distinctId": "s.distinct_id",
}

const fullPathSQLExpr = "CASE WHEN we.url_query != '' THEN we.url_path || '?' || we.url_query ELSE we.url_path END"

func (s *Store) resolveAnalyticsFilter(ctx context.Context, filter store.AnalyticsFilter) (store.AnalyticsFilter, error) {
	if filter.SegmentID != nil {
		seg, err := s.GetSegment(ctx, filter.WebsiteID, *filter.SegmentID)
		if err != nil {
			return store.AnalyticsFilter{}, err
		}
		for _, r := range seg.Parameters.Filters {
			filter.Predicates = append(filter.Predicates, store.FilterPredicate{
				Field:    r.Name,
				Operator: store.FilterOperator(r.Operator),
				Value:    r.Value,
			})
		}
		for _, pf := range seg.Parameters.SessionPropertyFilters {
			filter.PropertyFilters = append(filter.PropertyFilters, store.PropertyFilterPredicate{
				Scope:    "session",
				Key:      pf.PropertyName,
				DataType: pf.DataType,
				Operator: store.FilterOperator(pf.Operator),
				Value:    pf.Value,
			})
		}
		if seg.Parameters.Match != "" && filter.Match == "" {
			filter.Match = seg.Parameters.Match
		}
	}

	if filter.CohortID != nil && filter.CohortFilter == nil {
		coh, err := s.GetCohort(ctx, filter.WebsiteID, *filter.CohortID)
		if err != nil {
			return store.AnalyticsFilter{}, err
		}
		cStart, cEnd, err := parseCohortDateRange(coh.Definition.DateRange, time.Now().UTC())
		if err != nil {
			return store.AnalyticsFilter{}, err
		}
		preds := make([]store.FilterPredicate, 0, len(coh.Definition.Filters))
		for _, r := range coh.Definition.Filters {
			preds = append(preds, store.FilterPredicate{
				Field:    r.Name,
				Operator: store.FilterOperator(r.Operator),
				Value:    r.Value,
			})
		}
		filter.CohortFilter = &store.ResolvedCohortFilter{
			StartAt:     cStart,
			EndAt:       cEnd,
			Match:       coh.Definition.Match,
			Predicates:  preds,
			ActionType:  coh.Definition.Action.Type,
			ActionValue: coh.Definition.Action.Value,
		}
	}

	return filter, nil
}

func parseCohortDateRange(dateRange string, now time.Time) (time.Time, time.Time, error) {
	if strings.HasPrefix(dateRange, "range:") {
		parts := strings.Split(dateRange, ":")
		if len(parts) != 3 {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: invalid cohort date range", domain.ErrValidation)
		}
		startMS, err1 := strconv.ParseInt(parts[1], 10, 64)
		endMS, err2 := strconv.ParseInt(parts[2], 10, 64)
		if err1 != nil || err2 != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: invalid cohort range timestamps", domain.ErrValidation)
		}
		return time.UnixMilli(startMS).UTC(), time.UnixMilli(endMS).UTC(), nil
	}

	if start, end, ok := store.ParsePeriod(dateRange, now, time.UTC); ok {
		return start, end, nil
	}

	if strings.HasSuffix(dateRange, "hour") {
		n, err := strconv.Atoi(strings.TrimSuffix(dateRange, "hour"))
		if err == nil && n >= 0 {
			return now.Add(-time.Duration(n) * time.Hour), now, nil
		}
	}
	if strings.HasSuffix(dateRange, "day") {
		n, err := strconv.Atoi(strings.TrimSuffix(dateRange, "day"))
		if err == nil && n >= 0 {
			return now.AddDate(0, 0, -n), now, nil
		}
	}
	if strings.HasSuffix(dateRange, "month") {
		n, err := strconv.Atoi(strings.TrimSuffix(dateRange, "month"))
		if err == nil && n >= 0 {
			return now.AddDate(0, -n, 0), now, nil
		}
	}
	if strings.HasSuffix(dateRange, "year") {
		n, err := strconv.Atoi(strings.TrimSuffix(dateRange, "year"))
		if err == nil && n >= 0 {
			return now.AddDate(-n, 0, 0), now, nil
		}
	}
	return time.Time{}, time.Time{}, fmt.Errorf("%w: unsupported cohort dateRange %q", domain.ErrValidation, dateRange)
}

// GetWebsiteStats computes summary pageviews, visitors, visits, bounces, and totaltime.
func (s *Store) GetWebsiteStats(ctx context.Context, filter store.AnalyticsFilter) (domain.StatsSummary, error) {
	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
	if err != nil {
		return domain.StatsSummary{}, err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return domain.StatsSummary{}, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return domain.StatsSummary{}, err
	}

	bounceExpr := "COALESCE(SUM(CASE WHEN t.c = 1 AND t.has_custom_event = 0 THEN 1 ELSE 0 END), 0)"
	if resolved.ExcludeBounce {
		bounceExpr = "0"
	}

	query := fmt.Sprintf(`
		SELECT
			COALESCE(SUM(t.c), 0)::bigint AS pageviews,
			COUNT(DISTINCT t.session_id)::bigint AS visitors,
			COUNT(DISTINCT t.visit_id)::bigint AS visits,
			(%s)::bigint AS bounces,
			COALESCE(SUM(FLOOR(EXTRACT(EPOCH FROM (t.max_time - t.min_time)))), 0)::bigint AS totaltime
		FROM (
			SELECT
				we.session_id,
				we.visit_id,
				SUM(CASE WHEN we.event_type NOT IN (2, 5) THEN 1 ELSE 0 END) AS c,
				MIN(we.created_at) AS min_time,
				MAX(we.created_at) AS max_time,
				MAX(CASE WHEN we.event_type = 2 THEN 1 ELSE 0 END) AS has_custom_event
			FROM website_events we
			%s
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  %s
			GROUP BY 1, 2
			HAVING SUM(CASE WHEN we.event_type NOT IN (2, 5) THEN 1 ELSE 0 END) > 0
		) AS t
	`, bounceExpr, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

	var out domain.StatsSummary
	err = s.pool.QueryRow(ctx, query, ab.args...).Scan(
		&out.Pageviews, &out.Visitors, &out.Visits, &out.Bounces, &out.TotalTime,
	)
	if err != nil {
		return domain.StatsSummary{}, mapPGError(err)
	}
	return out, nil
}

// GetPageviewsSeries returns time-bucketed pageviews and visitors series with optional comparison.
func (s *Store) GetPageviewsSeries(ctx context.Context, filter store.AnalyticsFilter) (domain.PageviewsSeries, error) {
	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
	if err != nil {
		return domain.PageviewsSeries{}, err
	}

	unit := resolved.Unit
	if unit == "" {
		unit = "day"
	}
	dateFmt, ok := dateTruncFormats[unit]
	if !ok {
		return domain.PageviewsSeries{}, fmt.Errorf("%w: unsupported time unit %q", domain.ErrValidation, unit)
	}

	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return domain.PageviewsSeries{}, err
	}

	pvs, err := s.querySeries(ctx, resolved, unit, dateFmt, tz, "COUNT(*)::bigint")
	if err != nil {
		return domain.PageviewsSeries{}, err
	}
	sess, err := s.querySeries(ctx, resolved, unit, dateFmt, tz, "COUNT(DISTINCT we.session_id)::bigint")
	if err != nil {
		return domain.PageviewsSeries{}, err
	}

	out := domain.PageviewsSeries{
		Pageviews: pvs,
		Sessions:  sess,
		StartDate: resolved.StartAt,
		EndDate:   resolved.EndAt,
	}

	if resolved.Compare != "" {
		cmpStart, cmpEnd, err := computeCompareWindow(resolved.Compare, resolved.StartAt, resolved.EndAt)
		if err != nil {
			return domain.PageviewsSeries{}, err
		}
		cmpPVs := []domain.SeriesPoint{}
		cmpSess := []domain.SeriesPoint{}
		if !cmpEnd.Before(cmpStart) {
			cmpFilter := resolved
			cmpFilter.StartAt = cmpStart
			cmpFilter.EndAt = cmpEnd
			cmpFilter.Compare = ""

			cmpPVs, err = s.querySeries(ctx, cmpFilter, unit, dateFmt, tz, "COUNT(*)::bigint")
			if err != nil {
				return domain.PageviewsSeries{}, err
			}
			cmpSess, err = s.querySeries(ctx, cmpFilter, unit, dateFmt, tz, "COUNT(DISTINCT we.session_id)::bigint")
			if err != nil {
				return domain.PageviewsSeries{}, err
			}
		}
		out.Compare = &domain.PageviewsSeries{
			Pageviews: cmpPVs,
			Sessions:  cmpSess,
			StartDate: cmpStart,
			EndDate:   cmpEnd,
		}
	}

	return out, nil
}

func computeCompareWindow(compare string, startAt, endAt time.Time) (time.Time, time.Time, error) {
	cmpStart, cmpEnd, ok := store.ComputeCompareRange(compare, startAt, endAt, nil)
	if !ok {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: unsupported compare mode %q", domain.ErrValidation, compare)
	}
	return cmpStart, cmpEnd, nil
}

func (s *Store) querySeries(
	ctx context.Context,
	filter store.AnalyticsFilter,
	unit, dateFmt, tz, countExpr string,
) ([]domain.SeriesPoint, error) {
	var ab argBuilder
	wPh := ab.add(filter.WebsiteID)
	sPh := ab.add(filter.StartAt)
	ePh := ab.add(filter.EndAt)
	tzPh := ab.add(tz)

	built, err := buildAnalyticsFilter(&ab, filter, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	query := fmt.Sprintf(`
		SELECT
			to_char(date_trunc('%s', we.created_at AT TIME ZONE %s), '%s') AS x,
			%s AS y
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type NOT IN (2, 5)
		  %s
		GROUP BY 1
		ORDER BY 1
	`, unit, tzPh, dateFmt, countExpr, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.SeriesPoint{}
	for rows.Next() {
		var pt domain.SeriesPoint
		if err := rows.Scan(&pt.X, &pt.Y); err != nil {
			return nil, err
		}
		out = append(out, pt)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return store.ZeroFillSeries(filter.StartAt, filter.EndAt, unit, tz, out), nil
}

func normalizeMetricLimitOffset(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = 500
	} else if limit > 10000 {
		limit = 10000
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

func buildLikeAnyClause(ab *argBuilder, col string, values []string) string {
	clauses := make([]string, 0, len(values))
	for _, v := range values {
		ph := ab.add("%" + escapeLike(v) + "%")
		clauses = append(clauses, fmt.Sprintf(`%s ILIKE %s ESCAPE '\'`, col, ph))
	}
	return strings.Join(clauses, " OR ")
}

func buildChannelCaseExpr(ab *argBuilder) string {
	paidAds := buildLikeAnyClause(ab, "url_query", store.PaidAdParams)
	refUTM := buildLikeAnyClause(ab, "utm_medium", []string{"referral", "app", "link"})
	affPh := ab.add("%affiliate%")
	smsPh := ab.add("%sms%")
	llm := buildLikeAnyClause(ab, "referrer_domain", store.LLMDomains)
	search := buildLikeAnyClause(ab, "referrer_domain", store.SearchDomains)
	orgPh := ab.add("%organic%")
	social := buildLikeAnyClause(ab, "referrer_domain", store.SocialDomains)
	email := buildLikeAnyClause(ab, "referrer_domain", store.EmailDomains)
	mailPh := ab.add("%mail%")
	shopping := buildLikeAnyClause(ab, "referrer_domain", store.ShoppingDomains)
	shopPh := ab.add("%shop%")
	video := buildLikeAnyClause(ab, "referrer_domain", store.VideoDomains)
	videoPh := ab.add("%video%")

	return fmt.Sprintf(`CASE
		WHEN referrer_domain = '' AND url_query = '' THEN 'direct'
		WHEN %s THEN 'paidAds'
		WHEN %s THEN 'referral'
		WHEN utm_medium ILIKE %s ESCAPE '\' THEN 'affiliate'
		WHEN utm_medium ILIKE %s ESCAPE '\' OR utm_source ILIKE %s ESCAPE '\' THEN 'sms'
		WHEN %s THEN 'llm'
		WHEN %s OR utm_medium ILIKE %s ESCAPE '\' THEN CONCAT(prefix, 'Search')
		WHEN %s THEN CONCAT(prefix, 'Social')
		WHEN %s OR utm_medium ILIKE %s ESCAPE '\' THEN 'email'
		WHEN %s OR utm_medium ILIKE %s ESCAPE '\' THEN CONCAT(prefix, 'Shopping')
		WHEN %s OR utm_medium ILIKE %s ESCAPE '\' THEN CONCAT(prefix, 'Video')
		WHEN referrer_domain != regexp_replace(hostname, '^www\.', '') AND referrer_domain != '' THEN 'referral'
		ELSE ''
	END`, paidAds, refUTM, affPh, smsPh, smsPh, llm, search, orgPh, social, email, mailPh, shopping, shopPh, video, videoPh)
}

func buildGroupedDomainExpr(ab *argBuilder, col string) string {
	var whens []string
	for _, g := range store.GroupedDomains {
		cond := buildLikeAnyClause(ab, col, g.Match)
		domPh := ab.add(g.Domain)
		whens = append(whens, fmt.Sprintf("WHEN %s THEN %s", cond, domPh))
	}
	return fmt.Sprintf("CASE\n  %s\n  ELSE LOWER(%s)\nEND", strings.Join(whens, "\n  "), col)
}

// GetMetrics returns breakdown metric counts for any of the 26 supported metric types.
func (s *Store) GetMetrics(ctx context.Context, metricType string, filter store.AnalyticsFilter) ([]domain.MetricRow, error) {
	if !store.IsValidMetricType(metricType) {
		return nil, fmt.Errorf("%w: unsupported metric type %q", domain.ErrValidation, metricType)
	}

	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
	if err != nil {
		return nil, err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return nil, err
	}
	limit, offset := normalizeMetricLimitOffset(resolved.Limit, resolved.Offset)

	if metricType == "channel" {
		return s.getChannelMetrics(ctx, resolved, tz, limit, offset)
	}
	if metricType == "event" {
		return s.getEventMetrics(ctx, resolved, tz, limit, offset)
	}
	if store.IsSessionMetric(metricType) {
		return s.getSessionMetrics(ctx, metricType, resolved, tz, limit, offset)
	}
	return s.getPageviewMetrics(ctx, metricType, resolved, tz, limit, offset)
}

func (s *Store) getChannelMetrics(ctx context.Context, filter store.AnalyticsFilter, tz string, limit, offset int) ([]domain.MetricRow, error) {
	var ab argBuilder
	wPh := ab.add(filter.WebsiteID)
	sPh := ab.add(filter.StartAt)
	ePh := ab.add(filter.EndAt)

	built, err := buildAnalyticsFilter(&ab, filter, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	channelCase := buildChannelCaseExpr(&ab)
	searchClause := ""
	if filter.Search != "" {
		schPh := ab.add("%" + escapeLike(filter.Search) + "%")
		searchClause = fmt.Sprintf(`WHERE x ILIKE %s ESCAPE '\'`, schPh)
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)

	query := fmt.Sprintf(`
		WITH prefix AS (
			SELECT
				CASE WHEN we.utm_medium ILIKE 'p%%'
					OR we.utm_medium ILIKE '%%ppc%%'
					OR we.utm_medium ILIKE '%%retargeting%%'
					OR we.utm_medium ILIKE '%%paid%%'
				THEN 'paid' ELSE 'organic' END AS prefix,
				we.referrer_domain,
				we.url_query,
				we.utm_medium,
				we.utm_source,
				we.session_id,
				we.visit_id,
				we.event_id,
				we.created_at,
				we.hostname
			FROM website_events we
			%s
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type NOT IN (2, 5)
			  %s
		),
		channels AS (
			SELECT
				%s AS x,
				session_id,
				visit_id,
				event_id,
				created_at
			FROM prefix
		),
		visit_channels AS (
			SELECT
				session_id,
				visit_id,
				COALESCE(NULLIF(x, ''), 'direct') AS x
			FROM (
				SELECT
					x,
					session_id,
					visit_id,
					ROW_NUMBER() OVER (
						PARTITION BY session_id, visit_id
						ORDER BY CASE WHEN x != '' THEN 0 ELSE 1 END, created_at, event_id
					) AS row_num
				FROM channels
			) AS ranked_channels
			WHERE row_num = 1
		)
		SELECT x, COUNT(DISTINCT session_id)::bigint AS y
		FROM visit_channels
		%s
		GROUP BY x
		ORDER BY y DESC
		LIMIT %s OFFSET %s
	`, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses, channelCase, searchClause, limPh, offPh)

	return s.scanMetricRows(ctx, query, ab.args, false)
}

func (s *Store) getEventMetrics(ctx context.Context, filter store.AnalyticsFilter, tz string, limit, offset int) ([]domain.MetricRow, error) {
	var ab argBuilder
	wPh := ab.add(filter.WebsiteID)
	sPh := ab.add(filter.StartAt)
	ePh := ab.add(filter.EndAt)

	// Match Umami getEventMetrics: custom events without excludeBounce join.
	fNoBounce := filter
	fNoBounce.ExcludeBounce = false
	built, err := buildAnalyticsFilter(&ab, fNoBounce, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	searchClause := ""
	if filter.Search != "" {
		schPh := ab.add("%" + escapeLike(filter.Search) + "%")
		searchClause = fmt.Sprintf(`AND we.event_name ILIKE %s ESCAPE '\'`, schPh)
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)

	query := fmt.Sprintf(`
		SELECT we.event_name AS x, COUNT(*)::bigint AS y
		FROM website_events we
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type = 2
		  AND we.event_name != ''
		  %s
		  %s
		GROUP BY 1
		ORDER BY 2 DESC
		LIMIT %s OFFSET %s
	`, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, searchClause, built.whereClauses, limPh, offPh)

	return s.scanMetricRows(ctx, query, ab.args, false)
}

func (s *Store) getSessionMetrics(ctx context.Context, metricType string, filter store.AnalyticsFilter, tz string, limit, offset int) ([]domain.MetricRow, error) {
	colExpr := sessionMetricColumnAllowlist[metricType]
	includeCountry := metricType == "city" || metricType == "region"

	var ab argBuilder
	wPh := ab.add(filter.WebsiteID)
	sPh := ab.add(filter.StartAt)
	ePh := ab.add(filter.EndAt)

	built, err := buildAnalyticsFilter(&ab, filter, wPh, sPh, ePh, tz, true)
	if err != nil {
		return nil, err
	}

	searchClause := ""
	if filter.Search != "" {
		schPh := ab.add("%" + escapeLike(filter.Search) + "%")
		searchClause = fmt.Sprintf(`AND %s ILIKE %s ESCAPE '\'`, colExpr, schPh)
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)

	countrySelect := ""
	countryGroup := ""
	if includeCountry {
		countrySelect = ", BTRIM(s.country) AS country"
		countryGroup = ", 3"
	}

	query := fmt.Sprintf(`
		SELECT
			%s AS x,
			COUNT(DISTINCT we.session_id)::bigint AS y
			%s
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type NOT IN (2, 5)
		  AND %s != ''
		  %s
		  %s
		GROUP BY 1 %s
		ORDER BY 2 DESC
		LIMIT %s OFFSET %s
	`, colExpr, countrySelect, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, colExpr, searchClause, built.whereClauses, countryGroup, limPh, offPh)

	return s.scanMetricRows(ctx, query, ab.args, includeCountry)
}

func (s *Store) getPageviewMetrics(ctx context.Context, metricType string, filter store.AnalyticsFilter, tz string, limit, offset int) ([]domain.MetricRow, error) {
	var ab argBuilder
	wPh := ab.add(filter.WebsiteID)
	sPh := ab.add(filter.StartAt)
	ePh := ab.add(filter.EndAt)

	built, err := buildAnalyticsFilter(&ab, filter, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	var selectCol string
	var filterCol string
	var entryExitJoin string
	var excludeDomain string

	switch metricType {
	case "entry", "exit":
		orderDir := "ASC"
		if metricType == "exit" {
			orderDir = "DESC"
		}
		entryExitJoin = fmt.Sprintf(`
			JOIN (
				SELECT DISTINCT ON (visit_id)
					visit_id,
					url_path,
					url_query
				FROM website_events
				WHERE website_id = %s
				  AND created_at BETWEEN %s AND %s
				  AND event_type NOT IN (2, 5)
				ORDER BY visit_id, created_at %s
			) x ON x.visit_id = we.visit_id
		`, wPh, sPh, ePh, orderDir)
		selectCol = "x.url_path"
		filterCol = "x.url_path"
	case "fullPath":
		selectCol = fullPathSQLExpr
		filterCol = "we.url_path"
	case "referrer":
		selectCol = "we.referrer_domain"
		filterCol = "we.referrer_domain"
		excludeDomain = "AND we.referrer_domain != regexp_replace(we.hostname, '^www\\.', '') AND we.referrer_domain != ''"
	case "domain":
		selectCol = buildGroupedDomainExpr(&ab, "we.referrer_domain")
		filterCol = "we.referrer_domain"
		excludeDomain = "AND we.referrer_domain != regexp_replace(we.hostname, '^www\\.', '') AND we.referrer_domain != ''"
	default:
		col := eventMetricColumnAllowlist[metricType]
		selectCol = col
		filterCol = col
	}

	searchClause := ""
	if filter.Search != "" {
		schPh := ab.add("%" + escapeLike(filter.Search) + "%")
		searchClause = fmt.Sprintf(`AND %s ILIKE %s ESCAPE '\'`, selectCol, schPh)
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)

	query := fmt.Sprintf(`
		SELECT %s AS x,
			COUNT(DISTINCT we.session_id)::bigint AS y
		FROM website_events we
		%s
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type NOT IN (2, 5)
		  AND %s != ''
		  %s
		  %s
		  %s
		GROUP BY 1
		ORDER BY 2 DESC
		LIMIT %s OFFSET %s
	`, selectCol, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, entryExitJoin, wPh, sPh, ePh, filterCol, excludeDomain, searchClause, built.whereClauses, limPh, offPh)

	return s.scanMetricRows(ctx, query, ab.args, false)
}

func (s *Store) scanMetricRows(ctx context.Context, query string, args []any, includeCountry bool) ([]domain.MetricRow, error) {
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.MetricRow{}
	for rows.Next() {
		var r domain.MetricRow
		if includeCountry {
			if err := rows.Scan(&r.X, &r.Y, &r.Country); err != nil {
				return nil, err
			}
		} else {
			if err := rows.Scan(&r.X, &r.Y); err != nil {
				return nil, err
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetExpandedMetrics returns full engagement rows (pageviews, visitors, visits, bounces, totaltime).
func (s *Store) GetExpandedMetrics(ctx context.Context, metricType string, filter store.AnalyticsFilter) ([]domain.ExpandedMetricRow, error) {
	if !store.IsValidMetricType(metricType) {
		return nil, fmt.Errorf("%w: unsupported metric type %q", domain.ErrValidation, metricType)
	}

	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
	if err != nil {
		return nil, err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return nil, err
	}
	limit, offset := normalizeMetricLimitOffset(resolved.Limit, resolved.Offset)

	if metricType == "channel" {
		return s.getChannelExpandedMetrics(ctx, resolved, tz, limit, offset)
	}
	if metricType == "event" {
		return s.getEventExpandedMetrics(ctx, resolved, tz, limit, offset)
	}
	if store.IsSessionMetric(metricType) {
		return s.getSessionExpandedMetrics(ctx, metricType, resolved, tz, limit, offset)
	}
	return s.getPageviewExpandedMetrics(ctx, metricType, resolved, tz, limit, offset)
}

func (s *Store) getChannelExpandedMetrics(ctx context.Context, filter store.AnalyticsFilter, tz string, limit, offset int) ([]domain.ExpandedMetricRow, error) {
	var ab argBuilder
	wPh := ab.add(filter.WebsiteID)
	sPh := ab.add(filter.StartAt)
	ePh := ab.add(filter.EndAt)

	built, err := buildAnalyticsFilter(&ab, filter, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	channelCase := buildChannelCaseExpr(&ab)
	searchClause := ""
	if filter.Search != "" {
		schPh := ab.add("%" + escapeLike(filter.Search) + "%")
		searchClause = fmt.Sprintf(`WHERE visit_channels.name ILIKE %s ESCAPE '\'`, schPh)
	}

	bounceExpr := "SUM(CASE WHEN visit_stats.c = 1 AND visit_stats.has_custom_event = 0 THEN 1 ELSE 0 END)"
	if filter.ExcludeBounce {
		bounceExpr = "0"
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)

	query := fmt.Sprintf(`
		WITH prefix AS (
			SELECT
				CASE WHEN we.utm_medium ILIKE 'p%%'
					OR we.utm_medium ILIKE '%%ppc%%'
					OR we.utm_medium ILIKE '%%retargeting%%'
					OR we.utm_medium ILIKE '%%paid%%'
				THEN 'paid' ELSE 'organic' END AS prefix,
				we.referrer_domain,
				we.url_query,
				we.utm_medium,
				we.utm_source,
				we.session_id,
				we.visit_id,
				we.hostname,
				we.event_id,
				we.event_type,
				we.created_at
			FROM website_events we
			%s
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  %s
		),
		channels AS (
			SELECT
				%s AS name,
				session_id,
				visit_id,
				event_id,
				event_type,
				created_at
			FROM prefix
		),
		visit_channels AS (
			SELECT
				session_id,
				visit_id,
				COALESCE(NULLIF(name, ''), 'direct') AS name
			FROM (
				SELECT
					name,
					session_id,
					visit_id,
					ROW_NUMBER() OVER (
						PARTITION BY session_id, visit_id
						ORDER BY CASE WHEN name != '' THEN 0 ELSE 1 END, created_at, event_id
					) AS row_num
				FROM channels
				WHERE event_type != 2
			) AS ranked_channels
			WHERE row_num = 1
		),
		visit_stats AS (
			SELECT
				session_id,
				visit_id,
				SUM(CASE WHEN event_type NOT IN (2, 5) THEN 1 ELSE 0 END) AS c,
				MIN(created_at) AS min_time,
				MAX(created_at) AS max_time,
				MAX(CASE WHEN event_type = 2 THEN 1 ELSE 0 END) AS has_custom_event
			FROM prefix
			GROUP BY session_id, visit_id
			HAVING SUM(CASE WHEN event_type NOT IN (2, 5) THEN 1 ELSE 0 END) > 0
		)
		SELECT
			visit_channels.name,
			COALESCE(SUM(visit_stats.c), 0)::bigint AS pageviews,
			COUNT(DISTINCT visit_stats.session_id)::bigint AS visitors,
			COUNT(DISTINCT visit_stats.visit_id)::bigint AS visits,
			(%s)::bigint AS bounces,
			COALESCE(SUM(FLOOR(EXTRACT(EPOCH FROM (visit_stats.max_time - visit_stats.min_time)))), 0)::bigint AS totaltime
		FROM visit_stats
		JOIN visit_channels
		  ON visit_channels.session_id = visit_stats.session_id
		 AND visit_channels.visit_id = visit_stats.visit_id
		%s
		GROUP BY visit_channels.name
		ORDER BY visitors DESC, visits DESC
		LIMIT %s OFFSET %s
	`, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses, channelCase, bounceExpr, searchClause, limPh, offPh)

	return s.scanExpandedMetricRows(ctx, query, ab.args, false)
}

func (s *Store) getEventExpandedMetrics(ctx context.Context, filter store.AnalyticsFilter, tz string, limit, offset int) ([]domain.ExpandedMetricRow, error) {
	var ab argBuilder
	wPh := ab.add(filter.WebsiteID)
	sPh := ab.add(filter.StartAt)
	ePh := ab.add(filter.EndAt)

	fNoBounce := filter
	fNoBounce.ExcludeBounce = false
	built, err := buildAnalyticsFilter(&ab, fNoBounce, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	searchClause := ""
	if filter.Search != "" {
		schPh := ab.add("%" + escapeLike(filter.Search) + "%")
		searchClause = fmt.Sprintf(`AND we.event_name ILIKE %s ESCAPE '\'`, schPh)
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)

	query := fmt.Sprintf(`
		SELECT
			name,
			COALESCE(SUM(t.c), 0)::bigint AS pageviews,
			COUNT(DISTINCT t.session_id)::bigint AS visitors,
			COUNT(DISTINCT t.visit_id)::bigint AS visits,
			COALESCE(SUM(CASE WHEN t.c = 1 THEN 1 ELSE 0 END), 0)::bigint AS bounces,
			COALESCE(SUM(FLOOR(EXTRACT(EPOCH FROM (t.max_time - t.min_time)))), 0)::bigint AS totaltime
		FROM (
			SELECT
				we.event_name AS name,
				we.session_id,
				we.visit_id,
				COUNT(*) AS c,
				MIN(we.created_at) AS min_time,
				MAX(we.created_at) AS max_time
			FROM website_events we
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type = 2
			  %s
			  %s
			GROUP BY we.event_name, we.session_id, we.visit_id
		) AS t
		WHERE name != ''
		GROUP BY name
		ORDER BY visitors DESC, visits DESC
		LIMIT %s OFFSET %s
	`, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, searchClause, built.whereClauses, limPh, offPh)

	return s.scanExpandedMetricRows(ctx, query, ab.args, false)
}

func (s *Store) getSessionExpandedMetrics(ctx context.Context, metricType string, filter store.AnalyticsFilter, tz string, limit, offset int) ([]domain.ExpandedMetricRow, error) {
	colExpr := sessionMetricColumnAllowlist[metricType]
	includeCountry := metricType == "city" || metricType == "region"

	var ab argBuilder
	wPh := ab.add(filter.WebsiteID)
	sPh := ab.add(filter.StartAt)
	ePh := ab.add(filter.EndAt)

	built, err := buildAnalyticsFilter(&ab, filter, wPh, sPh, ePh, tz, true)
	if err != nil {
		return nil, err
	}

	searchClause := ""
	if filter.Search != "" {
		schPh := ab.add("%" + escapeLike(filter.Search) + "%")
		searchClause = fmt.Sprintf(`AND %s ILIKE %s ESCAPE '\'`, colExpr, schPh)
	}

	bounceExpr := "SUM(CASE WHEN t.c = 1 AND t.has_custom_event = 0 THEN 1 ELSE 0 END)"
	if filter.ExcludeBounce {
		bounceExpr = "0"
	}

	countrySelect := ""
	countryInnerSelect := ""
	countryGroup := ""
	if includeCountry {
		countrySelect = "country,"
		countryInnerSelect = "BTRIM(s.country) AS country,"
		countryGroup = ", country"
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)

	query := fmt.Sprintf(`
		SELECT
			name,
			%s
			COALESCE(SUM(t.c), 0)::bigint AS pageviews,
			COUNT(DISTINCT t.session_id)::bigint AS visitors,
			COUNT(DISTINCT t.visit_id)::bigint AS visits,
			(%s)::bigint AS bounces,
			COALESCE(SUM(FLOOR(EXTRACT(EPOCH FROM (t.max_time - t.min_time)))), 0)::bigint AS totaltime
		FROM (
			SELECT
				%s AS name,
				%s
				we.session_id,
				we.visit_id,
				SUM(CASE WHEN we.event_type NOT IN (2, 5) THEN 1 ELSE 0 END) AS c,
				MIN(we.created_at) AS min_time,
				MAX(we.created_at) AS max_time,
				MAX(CASE WHEN we.event_type = 2 THEN 1 ELSE 0 END) AS has_custom_event
			FROM website_events we
			%s
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  %s
			  %s
			GROUP BY name, we.session_id, we.visit_id %s
			HAVING SUM(CASE WHEN we.event_type NOT IN (2, 5) THEN 1 ELSE 0 END) > 0
		) AS t
		WHERE name != ''
		GROUP BY name %s
		ORDER BY visitors DESC, visits DESC
		LIMIT %s OFFSET %s
	`, countrySelect, bounceExpr, colExpr, countryInnerSelect, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, searchClause, built.whereClauses, countryGroup, countryGroup, limPh, offPh)

	return s.scanExpandedMetricRows(ctx, query, ab.args, includeCountry)
}

func (s *Store) getPageviewExpandedMetrics(ctx context.Context, metricType string, filter store.AnalyticsFilter, tz string, limit, offset int) ([]domain.ExpandedMetricRow, error) {
	var ab argBuilder
	wPh := ab.add(filter.WebsiteID)
	sPh := ab.add(filter.StartAt)
	ePh := ab.add(filter.EndAt)

	built, err := buildAnalyticsFilter(&ab, filter, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	var nameExpr string
	var entryExitJoin string
	var excludeDomain string

	switch metricType {
	case "entry", "exit":
		agg := "MIN"
		if metricType == "exit" {
			agg = "MAX"
		}
		entryExitJoin = fmt.Sprintf(`
			JOIN (
				SELECT visit_id,
					%s(created_at) AS target_created_at
				FROM website_events
				WHERE website_id = %s
				  AND created_at BETWEEN %s AND %s
				  AND event_type NOT IN (2, 5)
				GROUP BY visit_id
			) x
			  ON x.visit_id = we.visit_id
			 AND x.target_created_at = we.created_at
		`, agg, wPh, sPh, ePh)
		nameExpr = "we.url_path"
	case "fullPath":
		nameExpr = fullPathSQLExpr
	case "referrer":
		excludeDomain = "AND we.referrer_domain != regexp_replace(we.hostname, '^www\\.', '') AND we.referrer_domain != ''"
		nameExpr = "we.referrer_domain"
	case "domain":
		excludeDomain = "AND we.referrer_domain != regexp_replace(we.hostname, '^www\\.', '') AND we.referrer_domain != ''"
		nameExpr = buildGroupedDomainExpr(&ab, "we.referrer_domain")
	default:
		nameExpr = eventMetricColumnAllowlist[metricType]
	}

	searchClause := ""
	if filter.Search != "" {
		schPh := ab.add("%" + escapeLike(filter.Search) + "%")
		searchClause = fmt.Sprintf(`AND %s ILIKE %s ESCAPE '\'`, nameExpr, schPh)
	}

	bounceExpr := "COALESCE(SUM(CASE WHEN v.c = 1 AND v.has_custom_event = 0 THEN 1 ELSE 0 END), 0)"
	if filter.ExcludeBounce {
		bounceExpr = "0"
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)

	// Evaluate visit_stats across all event_type != 5 events in matching visits so bounces
	// (including custom-event bounce suppression) and totaltime reflect the full visit,
	// while dim_visits slices pageview events by dimension and entry/exit/excludeDomain/search.
	query := fmt.Sprintf(`
		WITH filtered_events AS (
			SELECT
				we.session_id,
				we.visit_id,
				we.event_type,
				we.created_at,
				we.url_path,
				we.url_query,
				we.referrer_domain,
				we.hostname,
				we.page_title,
				we.tag,
				we.utm_source,
				we.utm_medium,
				we.utm_campaign,
				we.utm_content,
				we.utm_term
			FROM website_events we
			%s
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  %s
		),
		visit_stats AS (
			SELECT
				session_id,
				visit_id,
				SUM(CASE WHEN event_type NOT IN (2, 5) THEN 1 ELSE 0 END) AS c,
				MIN(created_at) AS min_time,
				MAX(created_at) AS max_time,
				MAX(CASE WHEN event_type = 2 THEN 1 ELSE 0 END) AS has_custom_event
			FROM filtered_events
			GROUP BY session_id, visit_id
			HAVING SUM(CASE WHEN event_type NOT IN (2, 5) THEN 1 ELSE 0 END) > 0
		),
		dim_visits AS (
			SELECT
				base.name,
				base.session_id,
				base.visit_id,
				COUNT(*) AS dim_c
			FROM (
				SELECT
					%s AS name,
					we.session_id,
					we.visit_id
				FROM filtered_events we
				%s
				WHERE we.event_type NOT IN (2, 5)
				  %s
				  %s
			) AS base
			WHERE base.name != ''
			GROUP BY base.name, base.session_id, base.visit_id
		)
		SELECT
			d.name,
			COALESCE(SUM(d.dim_c), 0)::bigint AS pageviews,
			COUNT(DISTINCT d.session_id)::bigint AS visitors,
			COUNT(DISTINCT d.visit_id)::bigint AS visits,
			(%s)::bigint AS bounces,
			COALESCE(SUM(FLOOR(EXTRACT(EPOCH FROM (v.max_time - v.min_time)))), 0)::bigint AS totaltime
		FROM dim_visits d
		JOIN visit_stats v
		  ON v.session_id = d.session_id
		 AND v.visit_id = d.visit_id
		GROUP BY d.name
		ORDER BY visitors DESC, visits DESC
		LIMIT %s OFFSET %s
	`, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses,
		nameExpr, entryExitJoin, excludeDomain, searchClause,
		bounceExpr, limPh, offPh)

	return s.scanExpandedMetricRows(ctx, query, ab.args, false)
}

func (s *Store) scanExpandedMetricRows(ctx context.Context, query string, args []any, includeCountry bool) ([]domain.ExpandedMetricRow, error) {
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.ExpandedMetricRow{}
	for rows.Next() {
		var r domain.ExpandedMetricRow
		if includeCountry {
			if err := rows.Scan(&r.Name, &r.Country, &r.Pageviews, &r.Visitors, &r.Visits, &r.Bounces, &r.TotalTime); err != nil {
				return nil, err
			}
		} else {
			if err := rows.Scan(&r.Name, &r.Pageviews, &r.Visitors, &r.Visits, &r.Bounces, &r.TotalTime); err != nil {
				return nil, err
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetValues returns up to 10 top autocomplete values for a filterable field.
func (s *Store) GetValues(ctx context.Context, field string, filter store.AnalyticsFilter) ([]domain.ValueRow, error) {
	if !store.IsValidValueField(field) {
		return nil, fmt.Errorf("%w: invalid value field %q", domain.ErrValidation, field)
	}

	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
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

	isSession := store.IsSessionMetric(field)
	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, isSession)
	if err != nil {
		return nil, err
	}

	var colExpr string
	var countExpr string
	var eventTypeClause string
	var excludeDomain string

	if isSession {
		colExpr = sessionMetricColumnAllowlist[field]
		countExpr = "COUNT(DISTINCT we.session_id)::bigint"
		eventTypeClause = "AND we.event_type != 5"
	} else {
		colExpr = eventMetricColumnAllowlist[field]
		countExpr = "COUNT(*)::bigint"
		if field == "event" {
			eventTypeClause = "AND we.event_type = 2"
		} else {
			eventTypeClause = "AND we.event_type != 5"
		}
		if field == "referrer" {
			excludeDomain = "AND we.referrer_domain != regexp_replace(we.hostname, '^www\\.', '') AND we.referrer_domain != ''"
		}
	}

	searchClause := ""
	if resolved.Search != "" {
		if strings.Contains(resolved.Search, ",") {
			parts := strings.Split(resolved.Search, ",")
			if len(parts) > 5 {
				parts = parts[:5]
			}
			var ors []string
			for _, p := range parts {
				ph := ab.add("%" + escapeLike(p) + "%")
				ors = append(ors, fmt.Sprintf(`%s ILIKE %s ESCAPE '\'`, colExpr, ph))
			}
			searchClause = "AND (" + strings.Join(ors, " OR ") + ")"
		} else {
			ph := ab.add("%" + escapeLike(resolved.Search) + "%")
			searchClause = fmt.Sprintf(`AND %s ILIKE %s ESCAPE '\'`, colExpr, ph)
		}
	}

	query := fmt.Sprintf(`
		SELECT %s AS value, %s AS count
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  %s
		  AND %s != ''
		  %s
		  %s
		  %s
		GROUP BY 1
		ORDER BY 2 DESC
		LIMIT 10
	`, colExpr, countExpr, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, eventTypeClause, colExpr, excludeDomain, searchClause, built.whereClauses)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.ValueRow{}
	for rows.Next() {
		var r domain.ValueRow
		if err := rows.Scan(&r.Value, &r.Count); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetActiveVisitors returns the distinct session count seen since the given timestamp.
func (s *Store) GetActiveVisitors(ctx context.Context, websiteID uuid.UUID, since time.Time) (int64, error) {
	if since.IsZero() {
		since = time.Now().UTC().Add(-5 * time.Minute)
	}
	var count int64
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(DISTINCT session_id)::bigint
		FROM website_events
		WHERE website_id = $1
		  AND created_at >= $2
		  AND event_type != 5
	`, websiteID, since).Scan(&count)
	if err != nil {
		return 0, mapPGError(err)
	}
	return count, nil
}

// GetDateRange returns the earliest and latest event timestamps for websiteID.
func (s *Store) GetDateRange(ctx context.Context, websiteID uuid.UUID) (domain.DateRange, error) {
	minBound := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	var dr domain.DateRange
	err := s.pool.QueryRow(ctx, `
		SELECT MIN(created_at), MAX(created_at)
		FROM website_events
		WHERE website_id = $1
		  AND created_at >= $2
	`, websiteID, minBound).Scan(&dr.StartDate, &dr.EndDate)
	if err != nil {
		return domain.DateRange{}, mapPGError(err)
	}
	return dr, nil
}

// GetRealtimeActivity returns the live activity feed, map counts, totals, and minute series.
func (s *Store) GetRealtimeActivity(ctx context.Context, filter store.AnalyticsFilter) (domain.RealtimeData, error) {
	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
	if err != nil {
		return domain.RealtimeData{}, err
	}

	if resolved.StartAt.IsZero() || resolved.EndAt.IsZero() {
		now := time.Now().UTC()
		resolved.EndAt = now
		resolved.StartAt = now.Add(-30 * time.Minute).Truncate(time.Minute)
	}
	if resolved.Unit == "" {
		resolved.Unit = "minute"
	}

	dateFmt, ok := dateTruncFormats[resolved.Unit]
	if !ok {
		return domain.RealtimeData{}, fmt.Errorf("%w: unsupported time unit %q", domain.ErrValidation, resolved.Unit)
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return domain.RealtimeData{}, err
	}

	activity, err := s.queryRealtimeEvents(ctx, resolved, tz)
	if err != nil {
		return domain.RealtimeData{}, err
	}
	viewsSeries, err := s.querySeries(ctx, resolved, resolved.Unit, dateFmt, tz, "COUNT(*)::bigint")
	if err != nil {
		return domain.RealtimeData{}, err
	}
	visitorsSeries, err := s.querySeries(ctx, resolved, resolved.Unit, dateFmt, tz, "COUNT(DISTINCT we.session_id)::bigint")
	if err != nil {
		return domain.RealtimeData{}, err
	}
	totals, err := s.queryRealtimeTotals(ctx, resolved, tz)
	if err != nil {
		return domain.RealtimeData{}, err
	}
	countries, err := s.queryRealtimeBreakdown(ctx, resolved, tz, "BTRIM(s.country)", "COUNT(DISTINCT we.session_id)::bigint", true)
	if err != nil {
		return domain.RealtimeData{}, err
	}
	urls, err := s.queryRealtimeBreakdown(ctx, resolved, tz, "we.url_path", "COUNT(*)::bigint", false)
	if err != nil {
		return domain.RealtimeData{}, err
	}
	referrers, err := s.queryRealtimeBreakdown(ctx, resolved, tz, "we.referrer_domain", "COUNT(*)::bigint", false)
	if err != nil {
		return domain.RealtimeData{}, err
	}

	events := make([]domain.RealtimeEvent, 0, len(activity)*2)
	seenSessions := make(map[uuid.UUID]struct{})

	// Walk oldest-to-newest so the first appearance of each session emits a "session" event.
	for i := len(activity) - 1; i >= 0; i-- {
		ev := activity[i]
		if _, seen := seenSessions[ev.SessionID]; !seen {
			seenSessions[ev.SessionID] = struct{}{}
			sessionEv := ev
			sessionEv.Type = "session"
			events = append(events, sessionEv)
		}
		evCopy := ev
		if evCopy.EventName != "" {
			evCopy.Type = "event"
		} else {
			evCopy.Type = "pageview"
		}
		events = append(events, evCopy)
	}

	// Reverse back to newest-first order and cap feed at 100 entries.
	for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
		events[i], events[j] = events[j], events[i]
	}
	if len(events) > 100 {
		events = events[:100]
	}

	totals.Countries = int64(len(countries))

	return domain.RealtimeData{
		Countries: countries,
		URLs:      urls,
		Referrers: referrers,
		Events:    events,
		Series: domain.RealtimeSeries{
			Views:    viewsSeries,
			Visitors: visitorsSeries,
		},
		Totals:    totals,
		Timestamp: time.Now().UnixMilli(),
	}, nil
}

func (s *Store) queryRealtimeTotals(ctx context.Context, filter store.AnalyticsFilter, tz string) (domain.RealtimeTotals, error) {
	var ab argBuilder
	wPh := ab.add(filter.WebsiteID)
	sPh := ab.add(filter.StartAt)
	ePh := ab.add(filter.EndAt)

	built, err := buildAnalyticsFilter(&ab, filter, wPh, sPh, ePh, tz, false)
	if err != nil {
		return domain.RealtimeTotals{}, err
	}

	query := fmt.Sprintf(`
		SELECT
			COALESCE(COUNT(*) FILTER (WHERE we.event_type NOT IN (2, 5)), 0)::bigint AS views,
			COUNT(DISTINCT we.session_id)::bigint AS visitors,
			COALESCE(COUNT(*) FILTER (WHERE we.event_type = 2 AND we.event_name != ''), 0)::bigint AS events
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type != 5
		  %s
	`, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

	var out domain.RealtimeTotals
	if err := s.pool.QueryRow(ctx, query, ab.args...).Scan(&out.Views, &out.Visitors, &out.Events); err != nil {
		return domain.RealtimeTotals{}, mapPGError(err)
	}
	return out, nil
}

func (s *Store) queryRealtimeBreakdown(
	ctx context.Context,
	filter store.AnalyticsFilter,
	tz, colExpr, countExpr string,
	forceSessionJoin bool,
) (map[string]int64, error) {
	var ab argBuilder
	wPh := ab.add(filter.WebsiteID)
	sPh := ab.add(filter.StartAt)
	ePh := ab.add(filter.EndAt)

	built, err := buildAnalyticsFilter(&ab, filter, wPh, sPh, ePh, tz, forceSessionJoin)
	if err != nil {
		return nil, err
	}

	query := fmt.Sprintf(`
		SELECT %s AS k, %s AS v
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type != 5
		  AND %s != ''
		  %s
		GROUP BY 1
	`, colExpr, countExpr, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, colExpr, built.whereClauses)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := make(map[string]int64)
	for rows.Next() {
		var k string
		var v int64
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) queryRealtimeEvents(ctx context.Context, filter store.AnalyticsFilter, tz string) ([]domain.RealtimeEvent, error) {
	var ab argBuilder
	wPh := ab.add(filter.WebsiteID)
	sPh := ab.add(filter.StartAt)
	ePh := ab.add(filter.EndAt)

	built, err := buildAnalyticsFilter(&ab, filter, wPh, sPh, ePh, tz, true)
	if err != nil {
		return nil, err
	}

	query := fmt.Sprintf(`
		SELECT
			we.session_id,
			we.event_name,
			we.created_at,
			s.browser,
			s.os,
			s.device,
			BTRIM(s.country) AS country,
			we.url_path,
			we.referrer_domain,
			we.hostname
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type != 5
		  %s
		ORDER BY we.created_at DESC
		LIMIT 100
	`, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.RealtimeEvent{}
	for rows.Next() {
		var ev domain.RealtimeEvent
		if err := rows.Scan(
			&ev.SessionID, &ev.EventName, &ev.CreatedAt,
			&ev.Browser, &ev.OS, &ev.Device, &ev.Country,
			&ev.URLPath, &ev.ReferrerDomain, &ev.Hostname,
		); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
