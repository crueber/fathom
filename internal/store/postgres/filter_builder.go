package postgres

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
)

const maxRegexLength = 256

type argBuilder struct {
	args []any
	tzPh string
}

func (a *argBuilder) add(v any) string {
	a.args = append(a.args, v)
	return fmt.Sprintf("$%d", len(a.args))
}

func (a *argBuilder) tzPlaceholder(tz string) string {
	if a.tzPh == "" {
		if tz == "" {
			tz = "UTC"
		}
		a.tzPh = a.add(tz)
	}
	return a.tzPh
}

func escapeLike(v string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(v)
}

func splitCommaValues(v string) []string {
	if v == "" {
		return []string{""}
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func validateRegex(pattern string) error {
	if pattern == "" || len(pattern) > maxRegexLength {
		return fmt.Errorf("%w: invalid regex pattern length", domain.ErrValidation)
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return fmt.Errorf("%w: invalid regex pattern: %v", domain.ErrValidation, err)
	}
	return nil
}

func validateTimezone(tz string) (string, error) {
	if tz == "" || strings.EqualFold(tz, "utc") {
		return "UTC", nil
	}
	if len(tz) > 64 {
		return "", fmt.Errorf("%w: timezone too long", domain.ErrValidation)
	}
	canonical, _, err := store.ParseTimezone(tz)
	if err != nil {
		return "", fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	return canonical, nil
}

type filterColumnSpec struct {
	isSession bool
	isInt     bool
	expr      func(weAlias, sAlias string) string
}

var filterColumnAllowlist = map[string]filterColumnSpec{
	"path":        {expr: func(we, _ string) string { return we + ".url_path" }},
	"entry":       {expr: func(we, _ string) string { return we + ".url_path" }},
	"exit":        {expr: func(we, _ string) string { return we + ".url_path" }},
	"referrer":    {expr: func(we, _ string) string { return we + ".referrer_domain" }},
	"domain":      {expr: func(we, _ string) string { return we + ".referrer_domain" }},
	"hostname":    {expr: func(we, _ string) string { return we + ".hostname" }},
	"title":       {expr: func(we, _ string) string { return we + ".page_title" }},
	"query":       {expr: func(we, _ string) string { return we + ".url_query" }},
	"event":       {expr: func(we, _ string) string { return we + ".event_name" }},
	"tag":         {expr: func(we, _ string) string { return we + ".tag" }},
	"utmSource":   {expr: func(we, _ string) string { return we + ".utm_source" }},
	"utmMedium":   {expr: func(we, _ string) string { return we + ".utm_medium" }},
	"utmCampaign": {expr: func(we, _ string) string { return we + ".utm_campaign" }},
	"utmContent":  {expr: func(we, _ string) string { return we + ".utm_content" }},
	"utmTerm":     {expr: func(we, _ string) string { return we + ".utm_term" }},
	"eventType":   {isInt: true, expr: func(we, _ string) string { return we + ".event_type" }},
	"browser":     {isSession: true, expr: func(_, s string) string { return s + ".browser" }},
	"os":          {isSession: true, expr: func(_, s string) string { return s + ".os" }},
	"device":      {isSession: true, expr: func(_, s string) string { return s + ".device" }},
	"screen":      {isSession: true, expr: func(_, s string) string { return s + ".screen" }},
	"language":    {isSession: true, expr: func(_, s string) string { return "LOWER(LEFT(" + s + ".language, 2))" }},
	"country":     {isSession: true, expr: func(_, s string) string { return "BTRIM(" + s + ".country)" }},
	"region":      {isSession: true, expr: func(_, s string) string { return s + ".region" }},
	"city":        {isSession: true, expr: func(_, s string) string { return s + ".city" }},
	"distinctId":  {isSession: true, expr: func(_, s string) string { return s + ".distinct_id" }},
}

type builtFilter struct {
	needSessionJoin   bool
	cohortJoin        string
	excludeBounceJoin string
	sessionJoin       string
	whereClauses      string
}

func buildPredicateSQL(ab *argBuilder, spec filterColumnSpec, colExpr string, p store.FilterPredicate) (string, error) {
	if spec.isInt {
		switch p.Operator {
		case store.OpEq, store.OpNeq:
			raw := splitCommaValues(p.Value)
			vals := make([]int16, 0, len(raw))
			for _, item := range raw {
				n, err := strconv.ParseInt(strings.TrimSpace(item), 10, 16)
				if err != nil {
					return "", fmt.Errorf("%w: invalid integer filter value %q", domain.ErrValidation, item)
				}
				vals = append(vals, int16(n))
			}
			ph := ab.add(vals)
			if p.Operator == store.OpEq {
				return fmt.Sprintf("%s = ANY(%s::smallint[])", colExpr, ph), nil
			}
			return fmt.Sprintf("COALESCE(%s, 0) != ALL(%s::smallint[])", colExpr, ph), nil
		default:
			return "", fmt.Errorf("%w: unsupported operator %q for integer field %q", domain.ErrValidation, p.Operator, p.Field)
		}
	}

	switch p.Operator {
	case store.OpEq:
		ph := ab.add(splitCommaValues(p.Value))
		return fmt.Sprintf("%s = ANY(%s::text[])", colExpr, ph), nil
	case store.OpNeq:
		ph := ab.add(splitCommaValues(p.Value))
		return fmt.Sprintf("COALESCE(%s, '') != ALL(%s::text[])", colExpr, ph), nil
	case store.OpContains:
		ph := ab.add("%" + escapeLike(p.Value) + "%")
		return fmt.Sprintf(`%s ILIKE %s ESCAPE '\'`, colExpr, ph), nil
	case store.OpNotContains:
		ph := ab.add("%" + escapeLike(p.Value) + "%")
		return fmt.Sprintf(`COALESCE(%s, '') NOT ILIKE %s ESCAPE '\'`, colExpr, ph), nil
	case store.OpStartsWith:
		ph := ab.add(escapeLike(p.Value) + "%")
		return fmt.Sprintf(`%s ILIKE %s ESCAPE '\'`, colExpr, ph), nil
	case store.OpEndsWith:
		ph := ab.add("%" + escapeLike(p.Value))
		return fmt.Sprintf(`%s ILIKE %s ESCAPE '\'`, colExpr, ph), nil
	case store.OpRegex:
		if err := validateRegex(p.Value); err != nil {
			return "", err
		}
		ph := ab.add(p.Value)
		return fmt.Sprintf("%s ~* %s", colExpr, ph), nil
	case store.OpNotRegex:
		if err := validateRegex(p.Value); err != nil {
			return "", err
		}
		ph := ab.add(p.Value)
		return fmt.Sprintf("COALESCE(%s, '') !~* %s", colExpr, ph), nil
	case store.OpSet:
		return fmt.Sprintf("COALESCE(%s, '') != ''", colExpr), nil
	case store.OpNotSet:
		return fmt.Sprintf("COALESCE(%s, '') = ''", colExpr), nil
	default:
		return "", fmt.Errorf("%w: unsupported filter operator %q", domain.ErrValidation, p.Operator)
	}
}

func buildPredicatesClause(
	ab *argBuilder,
	predicates []store.FilterPredicate,
	match string,
	weAlias, sAlias string,
	alwaysAndFields map[string]bool,
) (clause string, needSession bool, err error) {
	if match != "" && match != "all" && match != "any" {
		return "", false, fmt.Errorf("%w: invalid match mode %q", domain.ErrValidation, match)
	}
	isOr := match == "any"

	var orClauses []string
	var andClauses []string

	for _, p := range predicates {
		spec, ok := filterColumnAllowlist[p.Field]
		if !ok {
			return "", false, fmt.Errorf("%w: unsupported filter field %q", domain.ErrValidation, p.Field)
		}
		if spec.isSession {
			needSession = true
		}

		sqlClause, err := buildPredicateSQL(ab, spec, spec.expr(weAlias, sAlias), p)
		if err != nil {
			return "", false, err
		}

		if p.Field == "eventType" || (alwaysAndFields != nil && alwaysAndFields[p.Field]) {
			andClauses = append(andClauses, "AND "+sqlClause)
		} else if isOr {
			orClauses = append(orClauses, sqlClause)
		} else {
			andClauses = append(andClauses, "AND "+sqlClause)
		}

		if p.Field == "referrer" || p.Field == "domain" {
			andClauses = append(andClauses, fmt.Sprintf(
				"AND (%s.referrer_domain != regexp_replace(%s.hostname, '^www\\.', '') OR %s.referrer_domain = '')",
				weAlias, weAlias, weAlias,
			))
		}
	}

	var parts []string
	if len(orClauses) > 0 {
		parts = append(parts, "AND (\n  "+strings.Join(orClauses, "\n  OR ")+"\n)")
	}
	parts = append(parts, andClauses...)
	return strings.Join(parts, "\n"), needSession, nil
}

func parsePropertyDateValue(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty date property value", domain.ErrValidation)
	}
	for _, layout := range []string{"2006-01-02", time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Format("2006-01-02"), nil
		}
	}
	return "", fmt.Errorf("%w: invalid date property value %q", domain.ErrValidation, raw)
}

func buildPropertyCondition(ab *argBuilder, pf store.PropertyFilterPredicate, tz string) (string, error) {
	switch pf.DataType {
	case store.DataTypeNumber:
		const col = "CAST(number_value AS DECIMAL)"
		num, err := strconv.ParseFloat(pf.Value, 64)
		if err != nil {
			return "", fmt.Errorf("%w: invalid numeric property value %q", domain.ErrValidation, pf.Value)
		}
		ph := ab.add(num)
		switch pf.Operator {
		case store.OpEq:
			return fmt.Sprintf("%s = %s", col, ph), nil
		case store.OpNeq:
			return fmt.Sprintf("%s != %s", col, ph), nil
		case store.OpGT:
			return fmt.Sprintf("%s > %s", col, ph), nil
		case store.OpLT:
			return fmt.Sprintf("%s < %s", col, ph), nil
		case store.OpGTE:
			return fmt.Sprintf("%s >= %s", col, ph), nil
		case store.OpLTE:
			return fmt.Sprintf("%s <= %s", col, ph), nil
		default:
			return "", fmt.Errorf("%w: unsupported numeric operator %q", domain.ErrValidation, pf.Operator)
		}

	case store.DataTypeDate:
		parsed, err := parsePropertyDateValue(pf.Value)
		if err != nil {
			return "", err
		}
		tzPh := ab.tzPlaceholder(tz)
		ph := ab.add(parsed)
		dateCol := fmt.Sprintf("(date_value AT TIME ZONE %s)::date", tzPh)
		switch pf.Operator {
		case store.OpBefore:
			return fmt.Sprintf("%s < %s::date", dateCol, ph), nil
		case store.OpAfter:
			return fmt.Sprintf("%s > %s::date", dateCol, ph), nil
		case store.OpEq:
			return fmt.Sprintf("%s = %s::date", dateCol, ph), nil
		case store.OpNeq:
			return fmt.Sprintf("%s != %s::date", dateCol, ph), nil
		default:
			return "", fmt.Errorf("%w: unsupported date operator %q", domain.ErrValidation, pf.Operator)
		}

	case store.DataTypeArray:
		if pf.Value == "" {
			return "", fmt.Errorf("%w: empty array property value", domain.ErrValidation)
		}
		ph := ab.add(pf.Value)
		arrExpr := safeJSONArrayExpr("string_value")
		switch pf.Operator {
		case store.OpContains, store.OpEq:
			return fmt.Sprintf(`EXISTS (
				SELECT 1
				FROM jsonb_array_elements_text(%s) AS array_item(value)
				WHERE array_item.value = %s
			)`, arrExpr, ph), nil
		case store.OpNotContains, store.OpNeq:
			return fmt.Sprintf(`NOT EXISTS (
				SELECT 1
				FROM jsonb_array_elements_text(%s) AS array_item(value)
				WHERE array_item.value = %s
			)`, arrExpr, ph), nil
		default:
			return "", fmt.Errorf("%w: unsupported array operator %q", domain.ErrValidation, pf.Operator)
		}

	case store.DataTypeBoolean:
		switch pf.Operator {
		case store.OpTrue:
			return "string_value = 'true'", nil
		case store.OpFalse:
			return "string_value = 'false'", nil
		case store.OpEq:
			ph := ab.add(splitCommaValues(pf.Value))
			return fmt.Sprintf("string_value = ANY(%s::text[])", ph), nil
		case store.OpNeq:
			ph := ab.add(splitCommaValues(pf.Value))
			return fmt.Sprintf("COALESCE(string_value, '') != ALL(%s::text[])", ph), nil
		default:
			return "", fmt.Errorf("%w: unsupported boolean operator %q", domain.ErrValidation, pf.Operator)
		}

	case store.DataTypeString:
		const col = "string_value"
		switch pf.Operator {
		case store.OpEq:
			ph := ab.add(splitCommaValues(pf.Value))
			return fmt.Sprintf("%s = ANY(%s::text[])", col, ph), nil
		case store.OpNeq:
			ph := ab.add(splitCommaValues(pf.Value))
			return fmt.Sprintf("COALESCE(%s, '') != ALL(%s::text[])", col, ph), nil
		case store.OpContains:
			ph := ab.add("%" + escapeLike(pf.Value) + "%")
			return fmt.Sprintf(`%s ILIKE %s ESCAPE '\'`, col, ph), nil
		case store.OpNotContains:
			ph := ab.add("%" + escapeLike(pf.Value) + "%")
			return fmt.Sprintf(`COALESCE(%s, '') NOT ILIKE %s ESCAPE '\'`, col, ph), nil
		case store.OpStartsWith:
			ph := ab.add(escapeLike(pf.Value) + "%")
			return fmt.Sprintf(`%s ILIKE %s ESCAPE '\'`, col, ph), nil
		case store.OpEndsWith:
			ph := ab.add("%" + escapeLike(pf.Value))
			return fmt.Sprintf(`%s ILIKE %s ESCAPE '\'`, col, ph), nil
		case store.OpRegex:
			if err := validateRegex(pf.Value); err != nil {
				return "", err
			}
			ph := ab.add(pf.Value)
			return fmt.Sprintf("%s ~* %s", col, ph), nil
		case store.OpNotRegex:
			if err := validateRegex(pf.Value); err != nil {
				return "", err
			}
			ph := ab.add(pf.Value)
			return fmt.Sprintf("COALESCE(%s, '') !~* %s", col, ph), nil
		case store.OpSet:
			return fmt.Sprintf("COALESCE(%s, '') != ''", col), nil
		case store.OpNotSet:
			return fmt.Sprintf("COALESCE(%s, '') = ''", col), nil
		default:
			return "", fmt.Errorf("%w: unsupported string operator %q", domain.ErrValidation, pf.Operator)
		}

	default:
		return "", fmt.Errorf("%w: invalid property data type %d", domain.ErrValidation, pf.DataType)
	}
}

func buildPropertyFilterClauses(
	ab *argBuilder,
	filters []store.PropertyFilterPredicate,
	websiteArg, startArg, endArg, tz string,
) (string, error) {
	if len(filters) == 0 {
		return "", nil
	}

	var eventProps []store.PropertyFilterPredicate
	var sessionProps []store.PropertyFilterPredicate
	for _, pf := range filters {
		switch pf.Scope {
		case "event":
			eventProps = append(eventProps, pf)
		case "session":
			sessionProps = append(sessionProps, pf)
		default:
			return "", fmt.Errorf("%w: invalid property filter scope %q", domain.ErrValidation, pf.Scope)
		}
	}

	var parts []string

	if len(eventProps) > 0 {
		var keyPlaceholders []string
		var havingClauses []string
		for _, pf := range eventProps {
			keyPh := ab.add(pf.Key)
			dtPh := ab.add(pf.DataType)
			cond, err := buildPropertyCondition(ab, pf, tz)
			if err != nil {
				return "", err
			}
			keyPlaceholders = append(keyPlaceholders, keyPh)
			havingClauses = append(havingClauses, fmt.Sprintf(
				"bool_or(data_key = %s AND data_type = %s AND %s)",
				keyPh, dtPh, cond,
			))
		}
		parts = append(parts, fmt.Sprintf(`AND we.event_id IN (
			SELECT website_event_id
			FROM event_data
			WHERE website_id = %s
			  AND created_at BETWEEN %s AND %s
			  AND data_key IN (%s)
			GROUP BY website_event_id
			HAVING %s
		)`, websiteArg, startArg, endArg, strings.Join(keyPlaceholders, ", "), strings.Join(havingClauses, "\n\t\t\t  AND ")))
	}

	if len(sessionProps) > 0 {
		var keyPlaceholders []string
		var havingClauses []string
		for _, pf := range sessionProps {
			keyPh := ab.add(pf.Key)
			dtPh := ab.add(pf.DataType)
			cond, err := buildPropertyCondition(ab, pf, tz)
			if err != nil {
				return "", err
			}
			keyPlaceholders = append(keyPlaceholders, keyPh)
			havingClauses = append(havingClauses, fmt.Sprintf(
				"bool_or(data_key = %s AND data_type = %s AND %s)",
				keyPh, dtPh, cond,
			))
		}
		parts = append(parts, fmt.Sprintf(`AND EXISTS (
			SELECT 1
			FROM session_data
			WHERE website_id = we.website_id
			  AND session_id = we.session_id
			  AND data_key IN (%s)
			GROUP BY website_id, session_id
			HAVING %s
		)`, strings.Join(keyPlaceholders, ", "), strings.Join(havingClauses, "\n\t\t\t  AND ")))
	}

	return strings.Join(parts, "\n"), nil
}

func buildCohortJoin(ab *argBuilder, cf *store.ResolvedCohortFilter, websiteArg string) (string, error) {
	if cf == nil {
		return "", nil
	}

	cStart := ab.add(cf.StartAt)
	cEnd := ab.add(cf.EndAt)

	extraActionClause := ""
	switch cf.ActionType {
	case "":
	case "path":
		if cf.ActionValue != "" {
			actionPh := ab.add(cf.ActionValue)
			extraActionClause = fmt.Sprintf("\n\t\t  AND we_c.url_path = %s", actionPh)
		}
	case "event":
		if cf.ActionValue != "" {
			actionPh := ab.add(cf.ActionValue)
			extraActionClause = fmt.Sprintf("\n\t\t  AND we_c.event_type = 2 AND we_c.event_name = %s", actionPh)
		}
	default:
		return "", fmt.Errorf("%w: invalid cohort action type %q", domain.ErrValidation, cf.ActionType)
	}

	cohortWhere, _, err := buildPredicatesClause(ab, cf.Predicates, cf.Match, "we_c", "s_c", nil)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf(`JOIN (
		SELECT DISTINCT we_c.session_id
		FROM website_events we_c
		INNER JOIN sessions s_c
		  ON s_c.session_id = we_c.session_id
		 AND s_c.website_id = we_c.website_id
		WHERE we_c.website_id = %s
		  AND we_c.created_at BETWEEN %s AND %s
		  AND we_c.event_type != 5%s
		  %s
	) cohort ON cohort.session_id = we.session_id`, websiteArg, cStart, cEnd, extraActionClause, cohortWhere), nil
}

func buildExcludeBounceJoin(filter store.AnalyticsFilter, websiteArg, startArg, endArg string) string {
	if !filter.ExcludeBounce {
		return ""
	}
	return fmt.Sprintf(`JOIN (
		SELECT session_id, visit_id
		FROM website_events
		WHERE website_id = %s
		  AND created_at BETWEEN %s AND %s
		  AND event_type != 5
		GROUP BY session_id, visit_id
		HAVING SUM(CASE WHEN event_type NOT IN (2, 5) THEN 1 ELSE 0 END) > 1
		    OR (
		      SUM(CASE WHEN event_type NOT IN (2, 5) THEN 1 ELSE 0 END) = 1
		      AND SUM(CASE WHEN event_type = 2 THEN 1 ELSE 0 END) > 0
		    )
	) exclude_bounce
	  ON exclude_bounce.session_id = we.session_id
	 AND exclude_bounce.visit_id = we.visit_id`, websiteArg, startArg, endArg)
}

func buildAnalyticsFilter(
	ab *argBuilder,
	filter store.AnalyticsFilter,
	websiteArg, startArg, endArg, tz string,
	forceSessionJoin bool,
) (builtFilter, error) {
	cohortJoin, err := buildCohortJoin(ab, filter.CohortFilter, websiteArg)
	if err != nil {
		return builtFilter{}, err
	}

	excludeBounceJoin := buildExcludeBounceJoin(filter, websiteArg, startArg, endArg)

	predWhere, needSess, err := buildPredicatesClause(ab, filter.Predicates, filter.Match, "we", "s", nil)
	if err != nil {
		return builtFilter{}, err
	}

	propWhere, err := buildPropertyFilterClauses(ab, filter.PropertyFilters, websiteArg, startArg, endArg, tz)
	if err != nil {
		return builtFilter{}, err
	}

	needSessionJoin := forceSessionJoin || needSess
	var sessionJoin string
	if needSessionJoin {
		sessionJoin = "INNER JOIN sessions s ON s.session_id = we.session_id AND s.website_id = we.website_id"
	}

	var whereParts []string
	if predWhere != "" {
		whereParts = append(whereParts, predWhere)
	}
	if propWhere != "" {
		whereParts = append(whereParts, propWhere)
	}

	return builtFilter{
		needSessionJoin:   needSessionJoin,
		cohortJoin:        cohortJoin,
		excludeBounceJoin: excludeBounceJoin,
		sessionJoin:       sessionJoin,
		whereClauses:      strings.Join(whereParts, "\n"),
	}, nil
}
