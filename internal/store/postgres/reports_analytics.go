package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
)

const (
	minJourneySteps = 2
	maxJourneySteps = 7
	journeyLimit    = 100
	breakdownLimit  = 500
	utmLimit        = 50
	attributionTopN = 20
	perfMetricLimit = 500
)

type breakdownFieldSpec struct {
	isSession bool
	expr      string
}

var breakdownColumnAllowlist = map[string]breakdownFieldSpec{
	"path":        {expr: "we.url_path"},
	"referrer":    {expr: "we.referrer_domain"},
	"title":       {expr: "we.page_title"},
	"query":       {expr: "we.url_query"},
	"tag":         {expr: "we.tag"},
	"hostname":    {expr: "we.hostname"},
	"event":       {expr: "we.event_name"},
	"utmSource":   {expr: "we.utm_source"},
	"utmMedium":   {expr: "we.utm_medium"},
	"utmCampaign": {expr: "we.utm_campaign"},
	"utmContent":  {expr: "we.utm_content"},
	"utmTerm":     {expr: "we.utm_term"},
	"os":          {isSession: true, expr: "s.os"},
	"browser":     {isSession: true, expr: "s.browser"},
	"device":      {isSession: true, expr: "s.device"},
	"country":     {isSession: true, expr: "BTRIM(s.country)"},
	"region":      {isSession: true, expr: "s.region"},
	"city":        {isSession: true, expr: "s.city"},
	"distinctId":  {isSession: true, expr: "s.distinct_id"},
	"language":    {isSession: true, expr: "LOWER(LEFT(s.language, 2))"},
}

var utmColumnAllowlist = map[string]string{
	"utm_source":   "utm_source",
	"utm_medium":   "utm_medium",
	"utm_campaign": "utm_campaign",
	"utm_term":     "utm_term",
	"utm_content":  "utm_content",
}

var perfMetricColumnAllowlist = map[string]string{
	"lcp":  "lcp",
	"inp":  "inp",
	"cls":  "cls",
	"fcp":  "fcp",
	"ttfb": "ttfb",
}

type perfMetricTypeSpec struct {
	isSession bool
	expr      string
	limit     int
}

var perfMetricTypeAllowlist = map[string]perfMetricTypeSpec{
	"path":    {expr: "we.url_path", limit: perfMetricLimit},
	"title":   {expr: "we.page_title", limit: perfMetricLimit},
	"device":  {isSession: true, expr: "s.device", limit: 0},
	"browser": {isSession: true, expr: "s.browser", limit: perfMetricLimit},
}

var attributionFilterFields = map[string]bool{
	"referrer":    true,
	"domain":      true,
	"query":       true,
	"utmSource":   true,
	"utmMedium":   true,
	"utmCampaign": true,
	"utmContent":  true,
	"utmTerm":     true,
}

func combineSequentialDuplicates(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if len(out) == 0 || out[len(out)-1] != item {
			out = append(out, item)
		}
	}
	return out
}

func normalizeCurrency(currency string) (string, error) {
	c := strings.ToUpper(strings.TrimSpace(currency))
	if c == "" {
		return "USD", nil
	}
	if len(c) > 10 {
		return "", fmt.Errorf("%w: currency code too long", domain.ErrValidation)
	}
	return c, nil
}

// GetJourney returns top 100 visitor path/event sequences of length steps (2..7).
func (s *Store) GetJourney(
	ctx context.Context,
	steps int,
	startStep, endStep string,
	filter store.AnalyticsFilter,
) ([]domain.JourneyStepSequence, error) {
	if steps < minJourneySteps || steps > maxJourneySteps {
		return nil, fmt.Errorf("%w: journey steps must be between %d and %d", domain.ErrValidation, minJourneySteps, maxJourneySteps)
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

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	colSelects := make([]string, 0, steps)
	colMaxes := make([]string, 0, steps)
	colNames := make([]string, 0, steps)
	orderCols := make([]string, 0, steps+1)
	orderCols = append(orderCols, "count DESC")
	for i := 1; i <= steps; i++ {
		col := fmt.Sprintf("e%d", i)
		colNames = append(colNames, "s."+col)
		colSelects = append(colSelects, col)
		colMaxes = append(colMaxes, fmt.Sprintf("MAX(CASE WHEN event_number = %d THEN event ELSE NULL END) AS %s", i, col))
		orderCols = append(orderCols, col+" ASC NULLS FIRST")
	}

	var filterClauses []string
	if startStep != "" {
		ph := ab.add(startStep)
		filterClauses = append(filterClauses, fmt.Sprintf("AND e1 = %s", ph))
	}
	if endStep != "" {
		endPh := ab.add(endStep)
		orParts := make([]string, 0, steps)
		for i := 1; i < steps; i++ {
			orParts = append(orParts, fmt.Sprintf("(e%d = %s AND e%d IS NULL)", i, endPh, i+1))
		}
		orParts = append(orParts, fmt.Sprintf("(e%d = %s)", steps, endPh))
		filterClauses = append(filterClauses, "AND ("+strings.Join(orParts, " OR ")+")")
	}

	query := fmt.Sprintf(`
		WITH events AS (
			SELECT
				we.visit_id,
				COALESCE(NULLIF(we.event_name, ''), we.url_path) AS event,
				ROW_NUMBER() OVER (PARTITION BY we.visit_id ORDER BY we.created_at, we.event_id) AS event_number
			FROM website_events we
			%s
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  %s
		),
		sequences AS (
			SELECT
				%s,
				COUNT(*)::bigint AS count
			FROM (
				SELECT
					visit_id,
					%s
				FROM events
				GROUP BY visit_id
			) s
			GROUP BY %s
		)
		SELECT %s, count
		FROM sequences
		WHERE 1 = 1
		%s
		ORDER BY %s
		LIMIT %d
	`, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses,
		strings.Join(colNames, ", "), strings.Join(colMaxes, ",\n\t\t\t\t\t"), strings.Join(colNames, ", "),
		strings.Join(colSelects, ", "), strings.Join(filterClauses, "\n\t\t"), strings.Join(orderCols, ", "), journeyLimit)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.JourneyStepSequence{}
	for rows.Next() {
		rawItems := make([]*string, steps)
		scanDest := make([]any, steps+1)
		for i := 0; i < steps; i++ {
			scanDest[i] = &rawItems[i]
		}
		var count int64
		scanDest[steps] = &count

		if err := rows.Scan(scanDest...); err != nil {
			return nil, err
		}

		items := make([]string, 0, steps)
		for _, ptr := range rawItems {
			if ptr != nil {
				items = append(items, *ptr)
			}
		}
		out = append(out, domain.JourneyStepSequence{
			Items: combineSequentialDuplicates(items),
			Count: count,
		})
	}
	return out, rows.Err()
}

// GetRetention computes daily cohort retention across days 0..31 in the requested timezone.
func (s *Store) GetRetention(ctx context.Context, filter store.AnalyticsFilter) ([]domain.RetentionRow, error) {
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
	tzPh := ab.tzPlaceholder(tz)

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	query := fmt.Sprintf(`
		WITH cohort_items AS (
			SELECT
				MIN(date_trunc('day', we.created_at AT TIME ZONE %s)::date) AS cohort_day,
				we.session_id
			FROM website_events we
			%s
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  %s
			GROUP BY we.session_id
		),
		user_activities AS (
			SELECT DISTINCT
				we.session_id,
				(date_trunc('day', we.created_at AT TIME ZONE %s)::date - c.cohort_day)::int AS day_number
			FROM website_events we
			JOIN cohort_items c ON we.session_id = c.session_id
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
		),
		cohort_size AS (
			SELECT cohort_day, COUNT(*)::bigint AS visitors
			FROM cohort_items
			GROUP BY 1
		),
		cohort_date AS (
			SELECT
				c.cohort_day,
				a.day_number,
				COUNT(*)::bigint AS visitors
			FROM user_activities a
			JOIN cohort_items c ON a.session_id = c.session_id
			GROUP BY 1, 2
		)
		SELECT
			to_char(c.cohort_day::timestamp, 'YYYY-MM-DD"T"HH24:00:00"Z"') AS date,
			c.day_number AS day,
			s.visitors,
			c.visitors AS return_visitors,
			(c.visitors::double precision * 100.0 / s.visitors) AS percentage
		FROM cohort_date c
		JOIN cohort_size s ON c.cohort_day = s.cohort_day
		WHERE c.day_number >= 0 AND c.day_number <= 31
		ORDER BY c.cohort_day ASC, c.day_number ASC
	`, tzPh, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses,
		tzPh, wPh, sPh, ePh)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.RetentionRow{}
	for rows.Next() {
		var r domain.RetentionRow
		if err := rows.Scan(&r.Date, &r.Day, &r.Visitors, &r.ReturnVisitors, &r.Percentage); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetBreakdown computes multi-dimensional engagement rollups across up to 20 allowlisted dimensions.
func (s *Store) GetBreakdown(ctx context.Context, fields []string, filter store.AnalyticsFilter) ([]domain.BreakdownRow, error) {
	if len(fields) == 0 {
		return nil, fmt.Errorf("%w: at least one breakdown field is required", domain.ErrValidation)
	}

	dedupFields := make([]string, 0, len(fields))
	seen := make(map[string]bool, len(fields))
	needSession := false
	for _, f := range fields {
		if !store.IsValidBreakdownField(f) {
			return nil, fmt.Errorf("%w: unsupported breakdown field %q", domain.ErrValidation, f)
		}
		if seen[f] {
			continue
		}
		seen[f] = true
		dedupFields = append(dedupFields, f)
		if breakdownColumnAllowlist[f].isSession {
			needSession = true
		}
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

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, needSession)
	if err != nil {
		return nil, err
	}

	innerSelects := make([]string, 0, len(dedupFields))
	outerAliases := make([]string, 0, len(dedupFields))
	for i, f := range dedupFields {
		alias := fmt.Sprintf("f%d", i)
		spec := breakdownColumnAllowlist[f]
		innerSelects = append(innerSelects, fmt.Sprintf(`COALESCE(%s, '') AS %s`, spec.expr, alias))
		outerAliases = append(outerAliases, alias)
	}

	bounceExpr := "COALESCE(SUM(CASE WHEN t.c = 1 AND t.has_custom_event = 0 THEN 1 ELSE 0 END), 0)"
	if resolved.ExcludeBounce {
		bounceExpr = "0"
	}

	outerFieldsSQL := strings.Join(outerAliases, ", ")
	query := fmt.Sprintf(`
		SELECT
			COALESCE(SUM(t.c), 0)::bigint AS views,
			COUNT(DISTINCT t.session_id)::bigint AS visitors,
			COUNT(DISTINCT t.visit_id)::bigint AS visits,
			(%s)::bigint AS bounces,
			COALESCE(SUM(FLOOR(EXTRACT(EPOCH FROM (t.max_time - t.min_time)))), 0)::bigint AS totaltime,
			%s
		FROM (
			SELECT
				%s,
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
			GROUP BY %s, we.session_id, we.visit_id
			HAVING SUM(CASE WHEN we.event_type NOT IN (2, 5) THEN 1 ELSE 0 END) > 0
		) AS t
		GROUP BY %s
		ORDER BY 2 DESC, 1 DESC, %s
		LIMIT %d
	`, bounceExpr, outerFieldsSQL, strings.Join(innerSelects, ",\n\t\t\t\t"),
		built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses,
		outerFieldsSQL, outerFieldsSQL, outerFieldsSQL, breakdownLimit)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.BreakdownRow{}
	for rows.Next() {
		var r domain.BreakdownRow
		dimVals := make([]string, len(dedupFields))
		scanDest := make([]any, 5+len(dedupFields))
		scanDest[0] = &r.Views
		scanDest[1] = &r.Visitors
		scanDest[2] = &r.Visits
		scanDest[3] = &r.Bounces
		scanDest[4] = &r.TotalTime
		for i := range dedupFields {
			scanDest[5+i] = &dimVals[i]
		}
		if err := rows.Scan(scanDest...); err != nil {
			return nil, err
		}
		r.Fields = make(map[string]string, len(dedupFields))
		for i, f := range dedupFields {
			r.Fields[f] = dimVals[i]
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetAttribution computes first-click or last-click attribution for a target path or custom event.
func (s *Store) GetAttribution(
	ctx context.Context,
	model, stepType, stepValue string,
	filter store.AnalyticsFilter,
) (domain.AttributionResult, error) {
	if model == "" {
		model = "first-click"
	}
	if model != "first-click" && model != "last-click" {
		return domain.AttributionResult{}, fmt.Errorf("%w: unsupported attribution model %q", domain.ErrValidation, model)
	}
	if stepType != "path" && stepType != "event" {
		return domain.AttributionResult{}, fmt.Errorf("%w: unsupported attribution step type %q", domain.ErrValidation, stepType)
	}
	if stepValue == "" {
		return domain.AttributionResult{}, fmt.Errorf("%w: attribution step value is required", domain.ErrValidation)
	}

	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
	if err != nil {
		return domain.AttributionResult{}, err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return domain.AttributionResult{}, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return domain.AttributionResult{}, err
	}

	eventType := 1
	stepCol := "we.url_path"
	if stepType == "event" {
		eventType = 2
		stepCol = "we.event_name"
	}
	stepPh := ab.add(stepValue)

	modelSelect := "MIN(we.created_at) AS created_at"
	modelExtraWhere := ""
	if model == "last-click" {
		modelSelect = "MAX(we.created_at) AS created_at"
		modelExtraWhere = "AND we.created_at < e.max_dt"
	}

	query := fmt.Sprintf(`
		WITH events AS (
			SELECT
				we.session_id,
				MAX(we.created_at) AS max_dt
			FROM website_events we
			%s
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type = %d
			  AND %s = %s
			  %s
			GROUP BY 1
		),
		model AS (
			SELECT e.session_id, %s
			FROM events e
			JOIN website_events we ON we.session_id = e.session_id
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type != 5
			  %s
			GROUP BY e.session_id
		),
		referrer AS (
			SELECT
				COALESCE(we.referrer_domain, '') AS name,
				COUNT(DISTINCT we.session_id)::bigint AS value
			FROM model m
			JOIN website_events we
			  ON we.created_at = m.created_at
			 AND we.session_id = m.session_id
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.referrer_domain != regexp_replace(we.hostname, '^www\.', '')
			  AND we.referrer_domain != ''
			GROUP BY 1
			ORDER BY 2 DESC, 1 ASC
			LIMIT %d
		),
		paidAds AS (
			SELECT name, COUNT(DISTINCT session_id)::bigint AS value
			FROM (
				SELECT
					CASE
						WHEN COALESCE(we.gclid, '') != '' THEN 'Google Ads'
						WHEN COALESCE(we.fbclid, '') != '' THEN 'Facebook / Meta'
						WHEN COALESCE(we.msclkid, '') != '' THEN 'Microsoft Ads'
						WHEN COALESCE(we.ttclid, '') != '' THEN 'TikTok Ads'
						WHEN COALESCE(we.li_fat_id, '') != '' THEN 'LinkedIn Ads'
						WHEN COALESCE(we.twclid, '') != '' THEN 'Twitter Ads (X)'
						ELSE ''
					END AS name,
					we.session_id
				FROM model m
				JOIN website_events we
				  ON we.created_at = m.created_at
				 AND we.session_id = m.session_id
				WHERE we.website_id = %s
				  AND we.created_at BETWEEN %s AND %s
			) paid_results
			WHERE name != ''
			GROUP BY 1
			ORDER BY 2 DESC, 1 ASC
			LIMIT %d
		),
		utm_source AS (
			SELECT COALESCE(we.utm_source, '') AS name, COUNT(DISTINCT we.session_id)::bigint AS value
			FROM model m
			JOIN website_events we ON we.created_at = m.created_at AND we.session_id = m.session_id
			WHERE we.website_id = %s AND we.created_at BETWEEN %s AND %s AND we.utm_source != ''
			GROUP BY 1 ORDER BY 2 DESC, 1 ASC LIMIT %d
		),
		utm_medium AS (
			SELECT COALESCE(we.utm_medium, '') AS name, COUNT(DISTINCT we.session_id)::bigint AS value
			FROM model m
			JOIN website_events we ON we.created_at = m.created_at AND we.session_id = m.session_id
			WHERE we.website_id = %s AND we.created_at BETWEEN %s AND %s AND we.utm_medium != ''
			GROUP BY 1 ORDER BY 2 DESC, 1 ASC LIMIT %d
		),
		utm_campaign AS (
			SELECT COALESCE(we.utm_campaign, '') AS name, COUNT(DISTINCT we.session_id)::bigint AS value
			FROM model m
			JOIN website_events we ON we.created_at = m.created_at AND we.session_id = m.session_id
			WHERE we.website_id = %s AND we.created_at BETWEEN %s AND %s AND we.utm_campaign != ''
			GROUP BY 1 ORDER BY 2 DESC, 1 ASC LIMIT %d
		),
		utm_content AS (
			SELECT COALESCE(we.utm_content, '') AS name, COUNT(DISTINCT we.session_id)::bigint AS value
			FROM model m
			JOIN website_events we ON we.created_at = m.created_at AND we.session_id = m.session_id
			WHERE we.website_id = %s AND we.created_at BETWEEN %s AND %s AND we.utm_content != ''
			GROUP BY 1 ORDER BY 2 DESC, 1 ASC LIMIT %d
		),
		utm_term AS (
			SELECT COALESCE(we.utm_term, '') AS name, COUNT(DISTINCT we.session_id)::bigint AS value
			FROM model m
			JOIN website_events we ON we.created_at = m.created_at AND we.session_id = m.session_id
			WHERE we.website_id = %s AND we.created_at BETWEEN %s AND %s AND we.utm_term != ''
			GROUP BY 1 ORDER BY 2 DESC, 1 ASC LIMIT %d
		),
		total AS (
			SELECT
				COUNT(*)::bigint AS pageviews,
				COUNT(DISTINCT we.session_id)::bigint AS visitors,
				COUNT(DISTINCT we.visit_id)::bigint AS visits
			FROM website_events we
			%s
			%s
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN %s AND %s
			  AND we.event_type = %d
			  AND %s = %s
			  %s
		)
		SELECT json_build_object(
			'referrer', COALESCE((SELECT json_agg(r ORDER BY r.value DESC, r.name ASC) FROM referrer r), '[]'::json),
			'paidAds', COALESCE((SELECT json_agg(r ORDER BY r.value DESC, r.name ASC) FROM paidAds r), '[]'::json),
			'utm_source', COALESCE((SELECT json_agg(r ORDER BY r.value DESC, r.name ASC) FROM utm_source r), '[]'::json),
			'utm_medium', COALESCE((SELECT json_agg(r ORDER BY r.value DESC, r.name ASC) FROM utm_medium r), '[]'::json),
			'utm_campaign', COALESCE((SELECT json_agg(r ORDER BY r.value DESC, r.name ASC) FROM utm_campaign r), '[]'::json),
			'utm_content', COALESCE((SELECT json_agg(r ORDER BY r.value DESC, r.name ASC) FROM utm_content r), '[]'::json),
			'utm_term', COALESCE((SELECT json_agg(r ORDER BY r.value DESC, r.name ASC) FROM utm_term r), '[]'::json),
			'total', (SELECT row_to_json(t) FROM total t)
		)
	`,
		built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, eventType, stepCol, stepPh, built.whereClauses,
		modelSelect, wPh, sPh, ePh, modelExtraWhere,
		wPh, sPh, ePh, attributionTopN,
		wPh, sPh, ePh, attributionTopN,
		wPh, sPh, ePh, attributionTopN,
		wPh, sPh, ePh, attributionTopN,
		wPh, sPh, ePh, attributionTopN,
		wPh, sPh, ePh, attributionTopN,
		wPh, sPh, ePh, attributionTopN,
		built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, eventType, stepCol, stepPh, built.whereClauses,
	)

	var raw []byte
	if err := s.pool.QueryRow(ctx, query, ab.args...).Scan(&raw); err != nil {
		return domain.AttributionResult{}, mapPGError(err)
	}

	var out domain.AttributionResult
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			return domain.AttributionResult{}, fmt.Errorf("unmarshal attribution result: %w", err)
		}
	}
	if out.Referrer == nil {
		out.Referrer = []domain.AttributionMetric{}
	}
	if out.PaidAds == nil {
		out.PaidAds = []domain.AttributionMetric{}
	}
	if out.UTMSource == nil {
		out.UTMSource = []domain.AttributionMetric{}
	}
	if out.UTMMedium == nil {
		out.UTMMedium = []domain.AttributionMetric{}
	}
	if out.UTMCampaign == nil {
		out.UTMCampaign = []domain.AttributionMetric{}
	}
	if out.UTMContent == nil {
		out.UTMContent = []domain.AttributionMetric{}
	}
	if out.UTMTerm == nil {
		out.UTMTerm = []domain.AttributionMetric{}
	}
	return out, nil
}

// GetUTMMetrics returns top 50 pageview counts grouped by a single allowlisted UTM parameter column.
func (s *Store) GetUTMMetrics(
	ctx context.Context,
	utmType string,
	filter store.AnalyticsFilter,
) ([]domain.UTMMetric, error) {
	col, ok := utmColumnAllowlist[utmType]
	if !ok {
		return nil, fmt.Errorf("%w: unsupported UTM type %q", domain.ErrValidation, utmType)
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

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	query := fmt.Sprintf(`
		SELECT we.%s AS utm, COUNT(*)::bigint AS views
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type = 1
		  AND COALESCE(we.%s, '') != ''
		  %s
		GROUP BY 1
		ORDER BY 2 DESC, 1 ASC
		LIMIT %d
	`, col, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, col, built.whereClauses, utmLimit)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.UTMMetric{}
	for rows.Next() {
		var r domain.UTMMetric
		if err := rows.Scan(&r.UTM, &r.Views); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) buildRevenueBaseCTEs(
	ctx context.Context,
	ab *argBuilder,
	currency string,
	filter store.AnalyticsFilter,
) (normCur string, wPh, sPh, ePh, curPh, tz, filteredSessionsCTE string, err error) {
	normCur, err = normalizeCurrency(currency)
	if err != nil {
		return "", "", "", "", "", "", "", err
	}
	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
	if err != nil {
		return "", "", "", "", "", "", "", err
	}
	tz, err = validateTimezone(resolved.Timezone)
	if err != nil {
		return "", "", "", "", "", "", "", err
	}

	wPh = ab.add(resolved.WebsiteID)
	sPh = ab.add(resolved.StartAt)
	ePh = ab.add(resolved.EndAt)
	curPh = ab.add(normCur)

	built, err := buildAnalyticsFilter(ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return "", "", "", "", "", "", "", err
	}

	filteredSessionsCTE = fmt.Sprintf(`filtered_sessions AS (
		SELECT DISTINCT we.website_id, we.session_id
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.event_type != 5
		  AND we.created_at BETWEEN %s AND %s
		  %s
	)`, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

	return normCur, wPh, sPh, ePh, curPh, tz, filteredSessionsCTE, nil
}

// GetRevenueStats aggregates total revenue, average order value, ARPU, order count, and unique buyers.
func (s *Store) GetRevenueStats(
	ctx context.Context,
	currency string,
	filter store.AnalyticsFilter,
) (domain.RevenueStats, error) {
	var ab argBuilder
	_, wPh, sPh, ePh, curPh, _, filteredSessionsCTE, err := s.buildRevenueBaseCTEs(ctx, &ab, currency, filter)
	if err != nil {
		return domain.RevenueStats{}, err
	}

	query := fmt.Sprintf(`
		WITH %s,
		filtered_revenue AS (
			SELECT r.website_id, r.session_id, r.event_id, r.revenue
			FROM revenues r
			JOIN filtered_sessions fs
			  ON fs.website_id = r.website_id
			 AND fs.session_id = r.session_id
			WHERE r.website_id = %s
			  AND r.created_at BETWEEN %s AND %s
			  AND UPPER(r.currency) = %s
		)
		SELECT
			COALESCE(SUM(fr.revenue), 0)::double precision AS sum,
			COUNT(CASE WHEN fr.revenue > 0 THEN 1 END)::bigint AS count,
			COUNT(DISTINCT fr.session_id)::bigint AS unique_count,
			(SELECT COUNT(*)::bigint FROM filtered_sessions) AS total_sessions
		FROM filtered_revenue fr
	`, filteredSessionsCTE, wPh, sPh, ePh, curPh)

	var out domain.RevenueStats
	var totalSessions int64
	if err := s.pool.QueryRow(ctx, query, ab.args...).Scan(
		&out.Sum, &out.Count, &out.UniqueCount, &totalSessions,
	); err != nil {
		return domain.RevenueStats{}, mapPGError(err)
	}
	// Umami v3.5 revenue semantics: Sum includes refunds; Count counts positive orders (revenue > 0);
	// Average (AOV) divides net Sum by positive order Count; ARPU divides Sum by all filtered sessions.
	if out.Count > 0 {
		out.Average = out.Sum / float64(out.Count)
	}
	if totalSessions > 0 {
		out.ARPU = out.Sum / float64(totalSessions)
	}
	return out, nil
}

// GetRevenueChart returns time-bucketed revenue totals and order counts grouped by event_name.
func (s *Store) GetRevenueChart(
	ctx context.Context,
	currency string,
	filter store.AnalyticsFilter,
) ([]domain.RevenueChartPoint, error) {
	unit, dateFmt, err := resolveUnitFormat(filter.Unit)
	if err != nil {
		return nil, err
	}

	var ab argBuilder
	_, wPh, sPh, ePh, curPh, tz, filteredSessionsCTE, err := s.buildRevenueBaseCTEs(ctx, &ab, currency, filter)
	if err != nil {
		return nil, err
	}
	tzPh := ab.tzPlaceholder(tz)

	query := fmt.Sprintf(`
		WITH %s,
		filtered_revenue AS (
			SELECT r.event_id, r.event_name, r.created_at, r.revenue
			FROM revenues r
			JOIN filtered_sessions fs
			  ON fs.website_id = r.website_id
			 AND fs.session_id = r.session_id
			WHERE r.website_id = %s
			  AND r.created_at BETWEEN %s AND %s
			  AND UPPER(r.currency) = %s
		)
		SELECT
			fr.event_name AS x,
			to_char(date_trunc('%s', fr.created_at AT TIME ZONE %s), '%s') AS t,
			COALESCE(SUM(fr.revenue), 0)::double precision AS y,
			COUNT(CASE WHEN fr.revenue > 0 THEN 1 END)::bigint AS count
		FROM filtered_revenue fr
		GROUP BY x, t
		ORDER BY t ASC, x ASC
	`, filteredSessionsCTE, wPh, sPh, ePh, curPh, unit, tzPh, dateFmt)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.RevenueChartPoint{}
	for rows.Next() {
		var pt domain.RevenueChartPoint
		if err := rows.Scan(&pt.X, &pt.T, &pt.Y, &pt.Count); err != nil {
			return nil, err
		}
		out = append(out, pt)
	}
	return out, rows.Err()
}

// GetRevenueMetrics breaks down revenue totals by country, region, referrer, or acquisition channel.
func (s *Store) GetRevenueMetrics(
	ctx context.Context,
	currency, metricType string,
	filter store.AnalyticsFilter,
) ([]domain.RevenueMetricRow, error) {
	if !store.IsValidRevenueMetricType(metricType) {
		return nil, fmt.Errorf("%w: unsupported revenue metric type %q", domain.ErrValidation, metricType)
	}

	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
	if err != nil {
		return nil, err
	}

	var ab argBuilder
	_, wPh, sPh, ePh, curPh, _, filteredSessionsCTE, err := s.buildRevenueBaseCTEs(ctx, &ab, currency, resolved)
	if err != nil {
		return nil, err
	}

	var query string
	includeCountry := false

	switch metricType {
	case "country", "region":
		selectCols := "COALESCE(BTRIM(s.country), '') AS name"
		groupByCols := "BTRIM(s.country)"
		orderByClause := "ORDER BY value DESC, name ASC"
		if metricType == "region" {
			includeCountry = true
			selectCols = "COALESCE(BTRIM(s.country), '') AS country, COALESCE(s.region, '') AS name"
			groupByCols = "BTRIM(s.country), s.region"
			orderByClause = "ORDER BY value DESC, country ASC, name ASC"
		}
		query = fmt.Sprintf(`
			WITH %s,
			filtered_revenue AS (
				SELECT r.website_id, r.session_id, r.revenue
				FROM revenues r
				JOIN filtered_sessions fs
				  ON fs.website_id = r.website_id
				 AND fs.session_id = r.session_id
				WHERE r.website_id = %s
				  AND r.created_at BETWEEN %s AND %s
				  AND UPPER(r.currency) = %s
			)
			SELECT
				%s,
				COALESCE(SUM(fr.revenue), 0)::double precision AS value
			FROM filtered_revenue fr
			JOIN sessions s
			  ON s.website_id = fr.website_id
			 AND s.session_id = fr.session_id
			GROUP BY %s
			%s
		`, filteredSessionsCTE, wPh, sPh, ePh, curPh, selectCols, groupByCols, orderByClause)

	case "referrer", "channel":
		var attrPreds []store.FilterPredicate
		for _, p := range resolved.Predicates {
			if attributionFilterFields[p.Field] {
				attrPreds = append(attrPreds, p)
			}
		}
		orderExpr := "we.session_id, we.created_at, we.event_id"
		if len(attrPreds) > 0 {
			attrWhere, _, err := buildPredicatesClause(&ab, attrPreds, resolved.Match, "we", "s", nil)
			if err != nil {
				return nil, err
			}
			if attrWhere != "" {
				orderExpr = fmt.Sprintf("we.session_id, CASE WHEN (1 = 1 %s) THEN 0 ELSE 1 END, we.created_at, we.event_id", attrWhere)
			}
		}

		attributedCTEs := fmt.Sprintf(`
			session_revenue AS (
				SELECT r.session_id, SUM(r.revenue) AS value
				FROM revenues r
				JOIN filtered_sessions fs
				  ON fs.website_id = r.website_id
				 AND fs.session_id = r.session_id
				WHERE r.website_id = %s
				  AND r.created_at BETWEEN %s AND %s
				  AND UPPER(r.currency) = %s
				GROUP BY r.session_id
			),
			first_event AS (
				SELECT DISTINCT ON (we.session_id)
					we.session_id, we.referrer_domain, we.url_query, we.utm_medium, we.utm_source, we.hostname
				FROM website_events we
				WHERE we.website_id = %s
				  AND we.created_at BETWEEN %s AND %s
				  AND we.event_type != 5
				  AND we.session_id IN (SELECT session_id FROM session_revenue)
				ORDER BY %s
			),
			attributed AS (
				SELECT
					sr.value,
					fe.referrer_domain,
					fe.url_query,
					fe.utm_medium,
					fe.utm_source,
					fe.hostname
				FROM session_revenue sr
				JOIN first_event fe ON fe.session_id = sr.session_id
			)
		`, wPh, sPh, ePh, curPh, wPh, sPh, ePh, orderExpr)

		if metricType == "referrer" {
			query = fmt.Sprintf(`
				WITH %s,
				%s
				SELECT
					COALESCE(referrer_domain, '') AS name,
					COALESCE(SUM(value), 0)::double precision AS value
				FROM attributed
				GROUP BY referrer_domain
				ORDER BY value DESC, name ASC
			`, filteredSessionsCTE, attributedCTEs)
		} else {
			channelCase := buildChannelCaseExpr(&ab)
			query = fmt.Sprintf(`
				WITH %s,
				%s,
				revenue_prefix AS (
					SELECT
						CASE WHEN utm_medium ILIKE 'p%%'
							OR utm_medium ILIKE '%%ppc%%'
							OR utm_medium ILIKE '%%retargeting%%'
							OR utm_medium ILIKE '%%paid%%'
						THEN 'paid' ELSE 'organic' END AS prefix,
						COALESCE(referrer_domain, '') AS referrer_domain,
						COALESCE(url_query, '') AS url_query,
						utm_medium,
						utm_source,
						hostname,
						value
					FROM attributed
				),
				channels AS (
					SELECT
						COALESCE(NULLIF(%s, ''), 'direct') AS name,
						value
					FROM revenue_prefix
				)
				SELECT name, COALESCE(SUM(value), 0)::double precision AS value
				FROM channels
				GROUP BY name
				ORDER BY value DESC, name ASC
			`, filteredSessionsCTE, attributedCTEs, channelCase)
		}
	}

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.RevenueMetricRow{}
	for rows.Next() {
		var r domain.RevenueMetricRow
		if includeCountry {
			if err := rows.Scan(&r.Country, &r.Name, &r.Value); err != nil {
				return nil, err
			}
		} else {
			if err := rows.Scan(&r.Name, &r.Value); err != nil {
				return nil, err
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListRevenueSessions returns paginated session summaries for visitors who recorded revenue in currency.
func (s *Store) ListRevenueSessions(
	ctx context.Context,
	currency string,
	filter store.AnalyticsFilter,
	page, pageSize, maxResults int,
) ([]domain.WebsiteSessionRow, int, bool, error) {
	normCur, err := normalizeCurrency(currency)
	if err != nil {
		return nil, 0, false, err
	}
	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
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
	curPh := ab.add(normCur)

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
			MAX(we.hostname) AS hostname,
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
		JOIN (
			SELECT DISTINCT session_id
			FROM revenues
			WHERE website_id = %s
			  AND created_at BETWEEN %s AND %s
			  AND UPPER(currency) = %s
		) rev ON rev.session_id = we.session_id
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type != 5
		  %s
		  %s
		GROUP BY s.session_id, s.website_id, s.browser, s.os, s.device, s.screen, s.language, BTRIM(s.country), s.region, s.city
	`, built.cohortJoin, built.sessionJoin, wPh, sPh, ePh, curPh, wPh, sPh, ePh, built.whereClauses, searchClause)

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
	pagedQuery := fmt.Sprintf(`%s ORDER BY MAX(we.created_at) DESC, s.session_id ASC LIMIT %s OFFSET %s`, baseQuery, limPh, offPh)

	rows, err := s.pool.Query(ctx, pagedQuery, ab.args...)
	if err != nil {
		return nil, 0, false, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.WebsiteSessionRow{}
	for rows.Next() {
		var r domain.WebsiteSessionRow
		if err := rows.Scan(
			&r.ID, &r.WebsiteID, &r.Hostname,
			&r.Browser, &r.OS, &r.Device, &r.Screen, &r.Language,
			&r.Country, &r.Region, &r.City,
			&r.FirstAt, &r.LastAt, &r.Visits, &r.Views, &r.Events, &r.CreatedAt,
		); err != nil {
			return nil, 0, false, err
		}
		out = append(out, r)
	}
	return out, total, isCapped, rows.Err()
}

func resolvePerformanceMetric(metric string) (string, error) {
	if metric == "" {
		metric = "lcp"
	}
	col, ok := perfMetricColumnAllowlist[metric]
	if !ok {
		return "", fmt.Errorf("%w: unsupported performance metric %q", domain.ErrValidation, metric)
	}
	return col, nil
}

// GetPerformanceStats computes p50/p75/p95 percentiles for all five Core Web Vitals and sample count for metric.
func (s *Store) GetPerformanceStats(
	ctx context.Context,
	metric string,
	filter store.AnalyticsFilter,
) (domain.PerformanceStats, error) {
	col, err := resolvePerformanceMetric(metric)
	if err != nil {
		return domain.PerformanceStats{}, err
	}

	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
	if err != nil {
		return domain.PerformanceStats{}, err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return domain.PerformanceStats{}, err
	}

	var ab argBuilder
	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return domain.PerformanceStats{}, err
	}

	query := fmt.Sprintf(`
		SELECT
			COALESCE(percentile_cont(0.5)  WITHIN GROUP (ORDER BY we.lcp), 0)::double precision,
			COALESCE(percentile_cont(0.75) WITHIN GROUP (ORDER BY we.lcp), 0)::double precision,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY we.lcp), 0)::double precision,
			COALESCE(percentile_cont(0.5)  WITHIN GROUP (ORDER BY we.inp), 0)::double precision,
			COALESCE(percentile_cont(0.75) WITHIN GROUP (ORDER BY we.inp), 0)::double precision,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY we.inp), 0)::double precision,
			COALESCE(percentile_cont(0.5)  WITHIN GROUP (ORDER BY we.cls), 0)::double precision,
			COALESCE(percentile_cont(0.75) WITHIN GROUP (ORDER BY we.cls), 0)::double precision,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY we.cls), 0)::double precision,
			COALESCE(percentile_cont(0.5)  WITHIN GROUP (ORDER BY we.fcp), 0)::double precision,
			COALESCE(percentile_cont(0.75) WITHIN GROUP (ORDER BY we.fcp), 0)::double precision,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY we.fcp), 0)::double precision,
			COALESCE(percentile_cont(0.5)  WITHIN GROUP (ORDER BY we.ttfb), 0)::double precision,
			COALESCE(percentile_cont(0.75) WITHIN GROUP (ORDER BY we.ttfb), 0)::double precision,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY we.ttfb), 0)::double precision,
			COUNT(we.%s)::bigint
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.event_type = 5
		  AND we.created_at BETWEEN %s AND %s
		  %s
	`, col, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

	var out domain.PerformanceStats
	if err := s.pool.QueryRow(ctx, query, ab.args...).Scan(
		&out.LCP.P50, &out.LCP.P75, &out.LCP.P95,
		&out.INP.P50, &out.INP.P75, &out.INP.P95,
		&out.CLS.P50, &out.CLS.P75, &out.CLS.P95,
		&out.FCP.P50, &out.FCP.P75, &out.FCP.P95,
		&out.TTFB.P50, &out.TTFB.P75, &out.TTFB.P95,
		&out.Count,
	); err != nil {
		return domain.PerformanceStats{}, mapPGError(err)
	}
	return out, nil
}

// GetPerformanceChart returns time-bucketed p50/p75/p95 percentiles for a Core Web Vital metric.
func (s *Store) GetPerformanceChart(
	ctx context.Context,
	metric string,
	filter store.AnalyticsFilter,
) ([]domain.PerformanceChartPoint, error) {
	col, err := resolvePerformanceMetric(metric)
	if err != nil {
		return nil, err
	}
	unit, dateFmt, err := resolveUnitFormat(filter.Unit)
	if err != nil {
		return nil, err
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
	tzPh := ab.tzPlaceholder(tz)

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return nil, err
	}

	query := fmt.Sprintf(`
		SELECT
			to_char(date_trunc('%s', we.created_at AT TIME ZONE %s), '%s') AS t,
			COALESCE(percentile_cont(0.5)  WITHIN GROUP (ORDER BY we.%s), 0)::double precision AS p50,
			COALESCE(percentile_cont(0.75) WITHIN GROUP (ORDER BY we.%s), 0)::double precision AS p75,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY we.%s), 0)::double precision AS p95
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.event_type = 5
		  AND we.created_at BETWEEN %s AND %s
		  %s
		GROUP BY t
		ORDER BY t ASC
	`, unit, tzPh, dateFmt, col, col, col, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.PerformanceChartPoint{}
	for rows.Next() {
		var pt domain.PerformanceChartPoint
		if err := rows.Scan(&pt.T, &pt.P50, &pt.P75, &pt.P95); err != nil {
			return nil, err
		}
		out = append(out, pt)
	}
	return out, rows.Err()
}

// GetPerformanceMetrics breaks down p50/p75/p95 percentiles and sample counts by path, title, device, or browser.
func (s *Store) GetPerformanceMetrics(
	ctx context.Context,
	metric, metricType string,
	filter store.AnalyticsFilter,
) ([]domain.PerformanceMetricRow, error) {
	col, err := resolvePerformanceMetric(metric)
	if err != nil {
		return nil, err
	}
	spec, ok := perfMetricTypeAllowlist[metricType]
	if !ok {
		return nil, fmt.Errorf("%w: unsupported performance metric type %q", domain.ErrValidation, metricType)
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

	built, err := buildAnalyticsFilter(&ab, resolved, wPh, sPh, ePh, tz, spec.isSession)
	if err != nil {
		return nil, err
	}

	limit := spec.limit
	if resolved.Limit > 0 {
		limit = resolved.Limit
		if limit > 10000 {
			limit = 10000
		}
	}
	limitClause := ""
	if limit > 0 {
		limPh := ab.add(limit)
		limitClause = fmt.Sprintf("LIMIT %s", limPh)
	}

	query := fmt.Sprintf(`
		SELECT
			COALESCE(%s, '') AS name,
			COALESCE(percentile_cont(0.5)  WITHIN GROUP (ORDER BY we.%s), 0)::double precision AS p50,
			COALESCE(percentile_cont(0.75) WITHIN GROUP (ORDER BY we.%s), 0)::double precision AS p75,
			COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY we.%s), 0)::double precision AS p95,
			COUNT(we.%s)::bigint AS count
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.event_type = 5
		  AND we.created_at BETWEEN %s AND %s
		  %s
		GROUP BY 1
		ORDER BY p75 DESC, name ASC
		%s
	`, spec.expr, col, col, col, col, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, built.whereClauses, limitClause)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.PerformanceMetricRow{}
	for rows.Next() {
		var r domain.PerformanceMetricRow
		if err := rows.Scan(&r.Name, &r.P50, &r.P75, &r.P95, &r.Count); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
