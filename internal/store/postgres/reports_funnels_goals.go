package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

var _ store.ReportStore = (*Store)(nil)

const (
	funnelBreakdownTopN = 10
	goalBreakdownTopN   = 10
)

var funnelBreakdownColumnAllowlist = map[string]string{
	"device":  "COALESCE(s.device, '')",
	"browser": "COALESCE(s.browser, '')",
	"os":      "COALESCE(s.os, '')",
	"country": "COALESCE(BTRIM(s.country), '')",
}

func normalizeFunnelParams(p domain.FunnelParameters) domain.FunnelParameters {
	if p.Steps == nil {
		p.Steps = []domain.FunnelStep{}
	}
	return p
}

func buildWildcardMatchSQL(ab *argBuilder, colExpr, value string) string {
	if strings.Contains(value, "*") {
		pattern := strings.ReplaceAll(escapeLike(value), "*", "%")
		ph := ab.add(pattern)
		return fmt.Sprintf(`%s ILIKE %s ESCAPE '\'`, colExpr, ph)
	}
	ph := ab.add(value)
	return fmt.Sprintf("%s = %s", colExpr, ph)
}

func buildStepMatchSQL(ab *argBuilder, alias, stepType, stepValue string) (int, string) {
	if stepType == "path" {
		return 1, buildWildcardMatchSQL(ab, alias+".url_path", stepValue)
	}
	return 2, buildWildcardMatchSQL(ab, alias+".event_name", stepValue)
}

func buildFunnelStepExistsFilters(
	ab *argBuilder,
	eventAlias, wPh, sPh, ePh string,
	step domain.FunnelStep,
) (string, error) {
	if step.Type != "event" || len(step.Filters) == 0 {
		return "", nil
	}

	valExpr := formatDataValueExpr("ed")
	var parts []string
	for _, f := range step.Filters {
		keyPh := ab.add(f.Property)
		var cond string
		switch f.Operator {
		case "", "eq":
			valPh := ab.add(f.Value)
			cond = fmt.Sprintf("%s = %s", valExpr, valPh)
		case "neq":
			valPh := ab.add(f.Value)
			cond = fmt.Sprintf("%s != %s", valExpr, valPh)
		case "c":
			valPh := ab.add("%" + escapeLike(f.Value) + "%")
			cond = fmt.Sprintf(`%s ILIKE %s ESCAPE '\'`, valExpr, valPh)
		case "dnc":
			valPh := ab.add("%" + escapeLike(f.Value) + "%")
			cond = fmt.Sprintf(`%s NOT ILIKE %s ESCAPE '\'`, valExpr, valPh)
		default:
			return "", fmt.Errorf("%w: unsupported funnel step filter operator %q", domain.ErrValidation, f.Operator)
		}
		parts = append(parts, fmt.Sprintf(`AND EXISTS (
			SELECT 1 FROM event_data ed
			WHERE ed.website_event_id = %s.event_id
			  AND ed.website_id = %s
			  AND ed.created_at BETWEEN %s AND %s
			  AND ed.data_key = %s
			  AND %s
		)`, eventAlias, wPh, sPh, ePh, keyPh, cond))
	}
	return strings.Join(parts, "\n"), nil
}

// ListFunnels returns paginated saved funnels for websiteID and total matching count.
func (s *Store) ListFunnels(ctx context.Context, websiteID uuid.UUID, search string, limit, offset int) ([]domain.Funnel, int, error) {
	limit, offset = normalizeListPagination(limit, offset)

	var ab argBuilder
	wPh := ab.add(websiteID)
	where := "WHERE website_id = " + wPh
	if strings.TrimSpace(search) != "" {
		sPh := ab.add("%" + escapeLike(strings.TrimSpace(search)) + "%")
		where += fmt.Sprintf(` AND name ILIKE %s ESCAPE '\'`, sPh)
	}

	var total int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM funnels `+where, ab.args...).Scan(&total); err != nil {
		return nil, 0, mapPGError(err)
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT funnel_id, website_id, user_id, name, description, strict, window_sec, steps, created_at, updated_at
		FROM funnels
		%s
		ORDER BY created_at DESC, name ASC
		LIMIT %s OFFSET %s
	`, where, limPh, offPh), ab.args...)
	if err != nil {
		return nil, 0, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.Funnel{}
	for rows.Next() {
		f, err := scanFunnelRow(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, f)
	}
	return out, total, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanFunnelRow(row rowScanner) (domain.Funnel, error) {
	var f domain.Funnel
	var windowSec int
	var rawSteps []byte
	if err := row.Scan(
		&f.ID, &f.WebsiteID, &f.UserID, &f.Name, &f.Description,
		&f.Parameters.Strict, &windowSec, &rawSteps, &f.CreatedAt, &f.UpdatedAt,
	); err != nil {
		return domain.Funnel{}, err
	}
	if windowSec > 0 {
		f.Parameters.Window = windowSec / 60
		if f.Parameters.Window == 0 {
			f.Parameters.Window = 1
		}
	}
	if len(rawSteps) > 0 {
		if err := json.Unmarshal(rawSteps, &f.Parameters.Steps); err != nil {
			return domain.Funnel{}, fmt.Errorf("unmarshal funnel steps: %w", err)
		}
	}
	f.Parameters = normalizeFunnelParams(f.Parameters)
	return f, nil
}

// GetFunnel retrieves a single funnel scoped to websiteID.
func (s *Store) GetFunnel(ctx context.Context, websiteID, funnelID uuid.UUID) (domain.Funnel, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT funnel_id, website_id, user_id, name, description, strict, window_sec, steps, created_at, updated_at
		FROM funnels
		WHERE funnel_id = $1 AND website_id = $2
	`, funnelID, websiteID)
	f, err := scanFunnelRow(row)
	if err != nil {
		return domain.Funnel{}, mapPGError(err)
	}
	return f, nil
}

// CreateFunnel inserts a new funnel and returns the persisted record.
func (s *Store) CreateFunnel(ctx context.Context, funnel domain.Funnel) (domain.Funnel, error) {
	if strings.TrimSpace(funnel.Name) == "" {
		return domain.Funnel{}, fmt.Errorf("%w: funnel name is required", domain.ErrValidation)
	}
	cleanParams, err := domain.ValidateFunnelParameters(funnel.Parameters)
	if err != nil {
		return domain.Funnel{}, err
	}

	if funnel.ID == uuid.Nil {
		funnel.ID = uuid.New()
	}
	now := time.Now().UTC()
	if funnel.CreatedAt.IsZero() {
		funnel.CreatedAt = now
	}
	if funnel.UpdatedAt.IsZero() {
		funnel.UpdatedAt = funnel.CreatedAt
	}
	funnel.Parameters = normalizeFunnelParams(cleanParams)

	rawSteps, err := json.Marshal(funnel.Parameters.Steps)
	if err != nil {
		return domain.Funnel{}, fmt.Errorf("marshal funnel steps: %w", err)
	}
	windowSec := funnel.Parameters.Window * 60

	_, err = s.pool.Exec(ctx, `
		INSERT INTO funnels (
			funnel_id, website_id, user_id, name, description, strict, window_sec, steps, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`, funnel.ID, funnel.WebsiteID, funnel.UserID, funnel.Name, funnel.Description,
		funnel.Parameters.Strict, windowSec, rawSteps, funnel.CreatedAt, funnel.UpdatedAt,
	)
	if err != nil {
		return domain.Funnel{}, mapPGError(err)
	}
	return funnel, nil
}

// UpdateFunnel updates an existing funnel scoped to funnel.WebsiteID.
func (s *Store) UpdateFunnel(ctx context.Context, funnel domain.Funnel) (domain.Funnel, error) {
	if strings.TrimSpace(funnel.Name) == "" {
		return domain.Funnel{}, fmt.Errorf("%w: funnel name is required", domain.ErrValidation)
	}
	cleanParams, err := domain.ValidateFunnelParameters(funnel.Parameters)
	if err != nil {
		return domain.Funnel{}, err
	}
	if funnel.UpdatedAt.IsZero() {
		funnel.UpdatedAt = time.Now().UTC()
	}
	funnel.Parameters = normalizeFunnelParams(cleanParams)

	rawSteps, err := json.Marshal(funnel.Parameters.Steps)
	if err != nil {
		return domain.Funnel{}, fmt.Errorf("marshal funnel steps: %w", err)
	}
	windowSec := funnel.Parameters.Window * 60

	err = s.pool.QueryRow(ctx, `
		UPDATE funnels
		SET name = $3, description = $4, strict = $5, window_sec = $6, steps = $7, updated_at = $8
		WHERE funnel_id = $1 AND website_id = $2
		RETURNING user_id, created_at
	`, funnel.ID, funnel.WebsiteID, funnel.Name, funnel.Description,
		funnel.Parameters.Strict, windowSec, rawSteps, funnel.UpdatedAt,
	).Scan(&funnel.UserID, &funnel.CreatedAt)
	if err != nil {
		return domain.Funnel{}, mapPGError(err)
	}
	return funnel, nil
}

// DeleteFunnel removes a funnel scoped to websiteID.
func (s *Store) DeleteFunnel(ctx context.Context, websiteID, funnelID uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM funnels WHERE funnel_id = $1 AND website_id = $2
	`, funnelID, websiteID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

type funnelQueryBase struct {
	ctesSQL string
	wPh     string
	sPh     string
	ePh     string
	steps   int
}

func (s *Store) buildFunnelCTEs(
	ctx context.Context,
	ab *argBuilder,
	params domain.FunnelParameters,
	filter store.AnalyticsFilter,
) (funnelQueryBase, string, error) {
	cleanParams, err := domain.ValidateFunnelParameters(params)
	if err != nil {
		return funnelQueryBase{}, "", err
	}
	params = cleanParams
	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
	if err != nil {
		return funnelQueryBase{}, "", err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return funnelQueryBase{}, "", err
	}

	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	built, err := buildAnalyticsFilter(ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return funnelQueryBase{}, "", err
	}

	step0 := params.Steps[0]
	step0Type, step0Match := buildStepMatchSQL(ab, "we", step0.Type, step0.Value)
	step0Exists, err := buildFunnelStepExistsFilters(ab, "we", wPh, sPh, ePh, step0)
	if err != nil {
		return funnelQueryBase{}, "", err
	}

	var ctes []string
	ctes = append(ctes, fmt.Sprintf(`level1 AS (
		SELECT DISTINCT we.session_id, we.created_at, we.event_id, we.created_at AS start_at
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type = %d
		  AND %s
		  %s
		  %s
	)`, built.cohortJoin, built.excludeBounceJoin, built.sessionJoin, wPh, sPh, ePh, step0Type, step0Match, built.whereClauses, step0Exists))

	if params.Strict {
		ctes = append(ctes, fmt.Sprintf(`ordered_events AS (
			SELECT website_id, event_id, session_id, created_at, event_type, url_path, event_name,
				ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY created_at, event_type DESC, event_id) AS seq
			FROM website_events
			WHERE website_id = %s
			  AND created_at BETWEEN %s AND %s
			  AND event_type IN (1, 2)
			  AND session_id IN (SELECT session_id FROM level1)
		)`, wPh, sPh, ePh))
	}

	winPh := ab.add(params.Window)
	for i := 1; i < len(params.Steps); i++ {
		step := params.Steps[i]
		stepType, stepMatch := buildStepMatchSQL(ab, "we", step.Type, step.Value)
		stepExists, err := buildFunnelStepExistsFilters(ab, "we", wPh, sPh, ePh, step)
		if err != nil {
			return funnelQueryBase{}, "", err
		}

		joinClause := "JOIN website_events we ON l.session_id = we.session_id AND we.event_id <> l.event_id"
		if params.Strict {
			joinClause = `JOIN ordered_events p ON p.event_id = l.event_id
			JOIN ordered_events we ON we.session_id = p.session_id AND we.seq = p.seq + 1`
		}

		ctes = append(ctes, fmt.Sprintf(`level%d AS (
			SELECT we.session_id, we.created_at, we.event_id,
				MAX(l.created_at) AS prev_at, MAX(l.start_at) AS start_at
			FROM level%d l
			%s
			WHERE we.website_id = %s
			  AND we.created_at BETWEEN l.created_at AND l.created_at + (%s::int * interval '1 minute')
			  AND we.event_type = %d
			  AND %s
			  AND we.created_at >= %s
			  AND we.created_at <= %s
			  %s
			GROUP BY we.session_id, we.created_at, we.event_id
		)`, i+1, i, joinClause, wPh, winPh, stepType, stepMatch, sPh, ePh, stepExists))
	}

	return funnelQueryBase{
		ctesSQL: "WITH " + strings.Join(ctes, ",\n"),
		wPh:     wPh,
		sPh:     sPh,
		ePh:     ePh,
		steps:   len(params.Steps),
	}, tz, nil
}

// GetFunnelStats computes per-step unique visitor counts, dropoff rates, and remaining ratios.
func (s *Store) GetFunnelStats(
	ctx context.Context,
	params domain.FunnelParameters,
	filter store.AnalyticsFilter,
) ([]domain.FunnelStepResult, error) {
	var ab argBuilder
	base, _, err := s.buildFunnelCTEs(ctx, &ab, params, filter)
	if err != nil {
		return nil, err
	}

	unions := make([]string, 0, base.steps)
	for i := 1; i <= base.steps; i++ {
		unions = append(unions, fmt.Sprintf(`SELECT %d AS level, COUNT(DISTINCT session_id)::bigint AS count FROM level%d`, i, i))
	}

	query := fmt.Sprintf(`
		%s
		%s
		ORDER BY level
	`, base.ctesSQL, strings.Join(unions, "\nUNION ALL "))

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	counts := make([]int64, base.steps)
	for rows.Next() {
		var level int
		var count int64
		if err := rows.Scan(&level, &count); err != nil {
			return nil, err
		}
		if level >= 1 && level <= base.steps {
			counts[level-1] = count
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]domain.FunnelStepResult, len(params.Steps))
	firstVisitors := counts[0]
	for i, step := range params.Steps {
		visitors := counts[i]
		var prev int64
		if i > 0 {
			prev = counts[i-1]
		}
		var dropped int64
		var dropoff *float64
		if prev > 0 {
			dropped = prev - visitors
			d := 1.0 - float64(visitors)/float64(prev)
			dropoff = &d
		}
		var remaining float64
		if firstVisitors > 0 {
			remaining = float64(visitors) / float64(firstVisitors)
		}
		out[i] = domain.FunnelStepResult{
			Type:      step.Type,
			Value:     step.Value,
			Filters:   step.Filters,
			Visitors:  visitors,
			Previous:  prev,
			Dropped:   dropped,
			Dropoff:   dropoff,
			Remaining: remaining,
		}
	}
	return out, nil
}

// GetFunnelChart returns time-bucketed entered vs converted visitor counts for a funnel.
func (s *Store) GetFunnelChart(
	ctx context.Context,
	params domain.FunnelParameters,
	filter store.AnalyticsFilter,
) ([]domain.FunnelChartPoint, error) {
	unit, dateFmt, err := resolveUnitFormat(filter.Unit)
	if err != nil {
		return nil, err
	}

	var ab argBuilder
	base, tz, err := s.buildFunnelCTEs(ctx, &ab, params, filter)
	if err != nil {
		return nil, err
	}
	tzPh := ab.tzPlaceholder(tz)

	query := fmt.Sprintf(`
		%s,
		starts AS (
			SELECT session_id, MIN(created_at) AS first_at
			FROM level1
			GROUP BY session_id
		)
		SELECT
			to_char(date_trunc('%s', first_at AT TIME ZONE %s), '%s') AS t,
			COUNT(*)::bigint AS entered,
			SUM(CASE WHEN session_id IN (SELECT session_id FROM level%d) THEN 1 ELSE 0 END)::bigint AS converted
		FROM starts
		GROUP BY t
		ORDER BY t
	`, base.ctesSQL, unit, tzPh, dateFmt, base.steps)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.FunnelChartPoint{}
	for rows.Next() {
		var pt domain.FunnelChartPoint
		if err := rows.Scan(&pt.T, &pt.Entered, &pt.Converted); err != nil {
			return nil, err
		}
		out = append(out, pt)
	}
	return out, rows.Err()
}

// GetFunnelTimes computes median completion seconds across each transition and the overall funnel.
func (s *Store) GetFunnelTimes(
	ctx context.Context,
	params domain.FunnelParameters,
	filter store.AnalyticsFilter,
) (domain.FunnelTimesResult, error) {
	var ab argBuilder
	base, _, err := s.buildFunnelCTEs(ctx, &ab, params, filter)
	if err != nil {
		return domain.FunnelTimesResult{}, err
	}

	type timePair struct {
		level int
		from  string
		to    int
	}
	pairs := make([]timePair, 0, base.steps)
	for n := 2; n <= base.steps; n++ {
		pairs = append(pairs, timePair{level: n, from: "prev_at", to: n})
	}
	pairs = append(pairs, timePair{level: 0, from: "start_at", to: base.steps})

	selects := make([]string, 0, len(pairs))
	for _, p := range pairs {
		selects = append(selects, fmt.Sprintf(`
			SELECT %d AS level,
				COUNT(*)::bigint AS sessions,
				percentile_disc(0.5) WITHIN GROUP (ORDER BY seconds) AS median
			FROM (
				SELECT session_id, MIN(FLOOR(EXTRACT(EPOCH FROM (created_at - %s)))::bigint) AS seconds
				FROM level%d
				GROUP BY session_id
			) t_%d
		`, p.level, p.from, p.to, p.level))
	}

	query := fmt.Sprintf(`
		%s
		%s
	`, base.ctesSQL, strings.Join(selects, "\nUNION ALL "))

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return domain.FunnelTimesResult{}, mapPGError(err)
	}
	defer rows.Close()

	medians := make(map[int]*int64, len(pairs))
	for rows.Next() {
		var level int
		var sessions int64
		var median *int64
		if err := rows.Scan(&level, &sessions, &median); err != nil {
			return domain.FunnelTimesResult{}, err
		}
		if sessions > 0 && median != nil {
			v := *median
			medians[level] = &v
		}
	}
	if err := rows.Err(); err != nil {
		return domain.FunnelTimesResult{}, err
	}

	steps := make([]*int64, base.steps)
	for n := 2; n <= base.steps; n++ {
		steps[n-1] = medians[n]
	}
	return domain.FunnelTimesResult{
		Total: medians[0],
		Steps: steps,
	}, nil
}

// GetFunnelBreakdown breaks down funnel progression across top 10 values of a session dimension.
func (s *Store) GetFunnelBreakdown(
	ctx context.Context,
	params domain.FunnelParameters,
	field string,
	filter store.AnalyticsFilter,
) ([]domain.FunnelBreakdownRow, error) {
	colExpr, ok := funnelBreakdownColumnAllowlist[field]
	if !ok {
		return nil, fmt.Errorf("%w: unsupported funnel breakdown field %q", domain.ErrValidation, field)
	}

	var ab argBuilder
	base, _, err := s.buildFunnelCTEs(ctx, &ab, params, filter)
	if err != nil {
		return nil, err
	}

	unions := make([]string, 0, base.steps)
	for i := 1; i <= base.steps; i++ {
		unions = append(unions, fmt.Sprintf(`SELECT %d AS level, session_id FROM level%d`, i, i))
	}

	query := fmt.Sprintf(`
		%s,
		dims AS (
			SELECT starts.session_id, %s AS name
			FROM (SELECT DISTINCT session_id FROM level1) starts
			JOIN sessions s ON s.session_id = starts.session_id
			  AND s.website_id = %s
		),
		top_dims AS (
			SELECT name
			FROM dims
			GROUP BY name
			ORDER BY COUNT(*) DESC, name ASC
			LIMIT %d
		)
		SELECT l.level, d.name, COUNT(DISTINCT l.session_id)::bigint AS count
		FROM (
			%s
		) l
		JOIN dims d ON d.session_id = l.session_id
		WHERE d.name IN (SELECT name FROM top_dims)
		GROUP BY l.level, d.name
	`, base.ctesSQL, colExpr, base.wPh, funnelBreakdownTopN, strings.Join(unions, "\nUNION ALL "))

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	byName := make(map[string][]int64)
	for rows.Next() {
		var level int
		var name string
		var count int64
		if err := rows.Scan(&level, &name, &count); err != nil {
			return nil, err
		}
		if level < 1 || level > base.steps {
			continue
		}
		counts, exists := byName[name]
		if !exists {
			counts = make([]int64, base.steps)
			byName[name] = counts
		}
		counts[level-1] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]domain.FunnelBreakdownRow, 0, len(byName))
	for name, counts := range byName {
		out = append(out, domain.FunnelBreakdownRow{
			Name:     name,
			Visitors: counts,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Visitors[0] != out[j].Visitors[0] {
			return out[i].Visitors[0] > out[j].Visitors[0]
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// ListGoals returns paginated saved goals for websiteID and total matching count.
func (s *Store) ListGoals(ctx context.Context, websiteID uuid.UUID, search string, limit, offset int) ([]domain.Goal, int, error) {
	limit, offset = normalizeListPagination(limit, offset)

	var ab argBuilder
	wPh := ab.add(websiteID)
	where := "WHERE website_id = " + wPh
	if strings.TrimSpace(search) != "" {
		sPh := ab.add("%" + escapeLike(strings.TrimSpace(search)) + "%")
		where += fmt.Sprintf(` AND name ILIKE %s ESCAPE '\'`, sPh)
	}

	var total int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM goals `+where, ab.args...).Scan(&total); err != nil {
		return nil, 0, mapPGError(err)
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT goal_id, website_id, user_id, name, description, goal_type, goal_value, created_at, updated_at
		FROM goals
		%s
		ORDER BY created_at DESC, name ASC
		LIMIT %s OFFSET %s
	`, where, limPh, offPh), ab.args...)
	if err != nil {
		return nil, 0, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.Goal{}
	for rows.Next() {
		var g domain.Goal
		if err := rows.Scan(
			&g.ID, &g.WebsiteID, &g.UserID, &g.Name, &g.Description,
			&g.Parameters.Type, &g.Parameters.Value, &g.CreatedAt, &g.UpdatedAt,
		); err != nil {
			return nil, 0, err
		}
		out = append(out, g)
	}
	return out, total, rows.Err()
}

// GetGoal retrieves a single goal scoped to websiteID.
func (s *Store) GetGoal(ctx context.Context, websiteID, goalID uuid.UUID) (domain.Goal, error) {
	var g domain.Goal
	err := s.pool.QueryRow(ctx, `
		SELECT goal_id, website_id, user_id, name, description, goal_type, goal_value, created_at, updated_at
		FROM goals
		WHERE goal_id = $1 AND website_id = $2
	`, goalID, websiteID).Scan(
		&g.ID, &g.WebsiteID, &g.UserID, &g.Name, &g.Description,
		&g.Parameters.Type, &g.Parameters.Value, &g.CreatedAt, &g.UpdatedAt,
	)
	if err != nil {
		return domain.Goal{}, mapPGError(err)
	}
	return g, nil
}

// CreateGoal inserts a new goal and returns the persisted record.
func (s *Store) CreateGoal(ctx context.Context, goal domain.Goal) (domain.Goal, error) {
	if strings.TrimSpace(goal.Name) == "" {
		return domain.Goal{}, fmt.Errorf("%w: goal name is required", domain.ErrValidation)
	}
	cleanParams, err := domain.ValidateGoalParameters(goal.Parameters)
	if err != nil {
		return domain.Goal{}, err
	}
	goal.Parameters = cleanParams

	if goal.ID == uuid.Nil {
		goal.ID = uuid.New()
	}
	now := time.Now().UTC()
	if goal.CreatedAt.IsZero() {
		goal.CreatedAt = now
	}
	if goal.UpdatedAt.IsZero() {
		goal.UpdatedAt = goal.CreatedAt
	}

	_, err = s.pool.Exec(ctx, `
		INSERT INTO goals (
			goal_id, website_id, user_id, name, description, goal_type, goal_value, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, goal.ID, goal.WebsiteID, goal.UserID, goal.Name, goal.Description,
		goal.Parameters.Type, goal.Parameters.Value, goal.CreatedAt, goal.UpdatedAt,
	)
	if err != nil {
		return domain.Goal{}, mapPGError(err)
	}
	return goal, nil
}

// UpdateGoal updates an existing goal scoped to goal.WebsiteID.
func (s *Store) UpdateGoal(ctx context.Context, goal domain.Goal) (domain.Goal, error) {
	if strings.TrimSpace(goal.Name) == "" {
		return domain.Goal{}, fmt.Errorf("%w: goal name is required", domain.ErrValidation)
	}
	cleanParams, err := domain.ValidateGoalParameters(goal.Parameters)
	if err != nil {
		return domain.Goal{}, err
	}
	goal.Parameters = cleanParams
	if goal.UpdatedAt.IsZero() {
		goal.UpdatedAt = time.Now().UTC()
	}

	err = s.pool.QueryRow(ctx, `
		UPDATE goals
		SET name = $3, description = $4, goal_type = $5, goal_value = $6, updated_at = $7
		WHERE goal_id = $1 AND website_id = $2
		RETURNING user_id, created_at
	`, goal.ID, goal.WebsiteID, goal.Name, goal.Description,
		goal.Parameters.Type, goal.Parameters.Value, goal.UpdatedAt,
	).Scan(&goal.UserID, &goal.CreatedAt)
	if err != nil {
		return domain.Goal{}, mapPGError(err)
	}
	return goal, nil
}

// DeleteGoal removes a goal scoped to websiteID.
func (s *Store) DeleteGoal(ctx context.Context, websiteID, goalID uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM goals WHERE goal_id = $1 AND website_id = $2
	`, goalID, websiteID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func withoutEventTypePredicates(preds []store.FilterPredicate) []store.FilterPredicate {
	if len(preds) == 0 {
		return nil
	}
	out := make([]store.FilterPredicate, 0, len(preds))
	for _, p := range preds {
		if p.Field == "eventType" {
			continue
		}
		out = append(out, p)
	}
	return out
}

type goalQueryBase struct {
	ctesSQL string
	wPh     string
}

func (s *Store) buildGoalCTEs(
	ctx context.Context,
	ab *argBuilder,
	params domain.GoalParameters,
	filter store.AnalyticsFilter,
) (goalQueryBase, string, error) {
	cleanParams, err := domain.ValidateGoalParameters(params)
	if err != nil {
		return goalQueryBase{}, "", err
	}
	params = cleanParams
	resolved, err := s.resolveAnalyticsFilter(ctx, filter)
	if err != nil {
		return goalQueryBase{}, "", err
	}
	tz, err := validateTimezone(resolved.Timezone)
	if err != nil {
		return goalQueryBase{}, "", err
	}

	wPh := ab.add(resolved.WebsiteID)
	sPh := ab.add(resolved.StartAt)
	ePh := ab.add(resolved.EndAt)

	visitsFilter := resolved
	visitsFilter.Predicates = withoutEventTypePredicates(resolved.Predicates)
	visitsBuilt, err := buildAnalyticsFilter(ab, visitsFilter, wPh, sPh, ePh, tz, false)
	if err != nil {
		return goalQueryBase{}, "", err
	}

	goalBuilt, err := buildAnalyticsFilter(ab, resolved, wPh, sPh, ePh, tz, false)
	if err != nil {
		return goalQueryBase{}, "", err
	}

	goalEventType, goalMatchSQL := buildStepMatchSQL(ab, "we", params.Type, params.Value)

	ctesSQL := fmt.Sprintf(`WITH visits AS (
		SELECT we.session_id, we.created_at
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type != 5
		  %s
	),
	goal_events AS (
		SELECT we.session_id, we.created_at
		FROM website_events we
		%s
		%s
		%s
		WHERE we.website_id = %s
		  AND we.created_at BETWEEN %s AND %s
		  AND we.event_type = %d
		  AND %s
		  %s
	)`,
		visitsBuilt.cohortJoin, visitsBuilt.excludeBounceJoin, visitsBuilt.sessionJoin, wPh, sPh, ePh, visitsBuilt.whereClauses,
		goalBuilt.cohortJoin, goalBuilt.excludeBounceJoin, goalBuilt.sessionJoin, wPh, sPh, ePh, goalEventType, goalMatchSQL, goalBuilt.whereClauses,
	)

	return goalQueryBase{ctesSQL: ctesSQL, wPh: wPh}, tz, nil
}

// GetGoalStats computes converted unique visitors vs total unique visitors for a goal.
func (s *Store) GetGoalStats(
	ctx context.Context,
	params domain.GoalParameters,
	filter store.AnalyticsFilter,
) (domain.GoalStats, error) {
	var ab argBuilder
	base, _, err := s.buildGoalCTEs(ctx, &ab, params, filter)
	if err != nil {
		return domain.GoalStats{}, err
	}

	query := fmt.Sprintf(`
		%s
		SELECT
			(SELECT COUNT(DISTINCT session_id)::bigint FROM goal_events) AS num,
			(SELECT COUNT(DISTINCT session_id)::bigint FROM visits) AS total
	`, base.ctesSQL)

	var out domain.GoalStats
	if err := s.pool.QueryRow(ctx, query, ab.args...).Scan(&out.Num, &out.Total); err != nil {
		return domain.GoalStats{}, mapPGError(err)
	}
	return out, nil
}

// GetGoalSummary computes total completions and median seconds from first visit event to first goal hit.
func (s *Store) GetGoalSummary(
	ctx context.Context,
	params domain.GoalParameters,
	filter store.AnalyticsFilter,
) (domain.GoalSummary, error) {
	var ab argBuilder
	base, _, err := s.buildGoalCTEs(ctx, &ab, params, filter)
	if err != nil {
		return domain.GoalSummary{}, err
	}

	query := fmt.Sprintf(`
		%s,
		starts AS (
			SELECT session_id, MIN(created_at) AS first_at
			FROM visits
			GROUP BY session_id
		),
		reached AS (
			SELECT session_id, MIN(created_at) AS first_at
			FROM goal_events
			GROUP BY session_id
		)
		SELECT
			(SELECT COUNT(*)::bigint FROM goal_events) AS completions,
			(SELECT percentile_disc(0.5) WITHIN GROUP (ORDER BY FLOOR(EXTRACT(EPOCH FROM (b.first_at - a.first_at)))::bigint)
			 FROM reached b
			 JOIN starts a ON a.session_id = b.session_id) AS median,
			(SELECT COUNT(*)::bigint FROM reached) AS sessions
	`, base.ctesSQL)

	var out domain.GoalSummary
	var median *int64
	var sessions int64
	if err := s.pool.QueryRow(ctx, query, ab.args...).Scan(&out.Completions, &median, &sessions); err != nil {
		return domain.GoalSummary{}, mapPGError(err)
	}
	if sessions > 0 && median != nil {
		v := *median
		out.Median = &v
	}
	return out, nil
}

// GetGoalChart returns time-bucketed entered vs converted visitor counts for a goal.
func (s *Store) GetGoalChart(
	ctx context.Context,
	params domain.GoalParameters,
	filter store.AnalyticsFilter,
) ([]domain.GoalChartPoint, error) {
	unit, dateFmt, err := resolveUnitFormat(filter.Unit)
	if err != nil {
		return nil, err
	}

	var ab argBuilder
	base, tz, err := s.buildGoalCTEs(ctx, &ab, params, filter)
	if err != nil {
		return nil, err
	}
	tzPh := ab.tzPlaceholder(tz)

	query := fmt.Sprintf(`
		%s,
		starts AS (
			SELECT session_id, MIN(created_at) AS first_at
			FROM visits
			GROUP BY session_id
		)
		SELECT
			to_char(date_trunc('%s', first_at AT TIME ZONE %s), '%s') AS t,
			COUNT(*)::bigint AS entered,
			SUM(CASE WHEN session_id IN (SELECT session_id FROM goal_events) THEN 1 ELSE 0 END)::bigint AS converted
		FROM starts
		GROUP BY t
		ORDER BY t
	`, base.ctesSQL, unit, tzPh, dateFmt)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.GoalChartPoint{}
	for rows.Next() {
		var pt domain.GoalChartPoint
		if err := rows.Scan(&pt.T, &pt.Entered, &pt.Converted); err != nil {
			return nil, err
		}
		out = append(out, pt)
	}
	return out, rows.Err()
}

// GetGoalBreakdown breaks down goal visitors and conversions across top 10 values of a session dimension.
func (s *Store) GetGoalBreakdown(
	ctx context.Context,
	params domain.GoalParameters,
	field string,
	filter store.AnalyticsFilter,
) ([]domain.GoalBreakdownRow, error) {
	colExpr, ok := funnelBreakdownColumnAllowlist[field]
	if !ok {
		return nil, fmt.Errorf("%w: unsupported goal breakdown field %q", domain.ErrValidation, field)
	}

	var ab argBuilder
	base, _, err := s.buildGoalCTEs(ctx, &ab, params, filter)
	if err != nil {
		return nil, err
	}

	query := fmt.Sprintf(`
		%s,
		dims AS (
			SELECT starts.session_id, %s AS name
			FROM (SELECT DISTINCT session_id FROM visits) starts
			JOIN sessions s ON s.session_id = starts.session_id
			  AND s.website_id = %s
		),
		top_dims AS (
			SELECT name
			FROM dims
			GROUP BY name
			ORDER BY COUNT(*) DESC, name ASC
			LIMIT %d
		)
		SELECT
			name,
			COUNT(*)::bigint AS visitors,
			SUM(CASE WHEN session_id IN (SELECT session_id FROM goal_events) THEN 1 ELSE 0 END)::bigint AS converted
		FROM dims
		WHERE name IN (SELECT name FROM top_dims)
		GROUP BY name
	`, base.ctesSQL, colExpr, base.wPh, goalBreakdownTopN)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.GoalBreakdownRow{}
	for rows.Next() {
		var r domain.GoalBreakdownRow
		if err := rows.Scan(&r.Name, &r.Visitors, &r.Converted); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Visitors != out[j].Visitors {
			return out[i].Visitors > out[j].Visitors
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}
