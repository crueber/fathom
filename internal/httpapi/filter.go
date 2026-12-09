package httpapi

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

const (
	defaultFilterLimit = 500
	maxFilterLimit     = 5000
	maxFilterOffset    = 10000000
	maxRegexLength     = 256
	defaultPage        = 1
	maxPage            = 100000
	defaultPageSize    = 20
	maxPageSize        = 100
)

var allowedColumnOperators = map[store.FilterOperator]bool{
	store.OpEq:          true,
	store.OpNeq:         true,
	store.OpContains:    true,
	store.OpNotContains: true,
	store.OpStartsWith:  true,
	store.OpEndsWith:    true,
	store.OpRegex:       true,
	store.OpNotRegex:    true,
	store.OpSet:         true,
	store.OpNotSet:      true,
}

var allowedUnits = map[string]bool{
	store.UnitMinute: true,
	store.UnitHour:   true,
	store.UnitDay:    true,
	store.UnitMonth:  true,
	store.UnitYear:   true,
}

// parseAnalyticsFilter parses analytics query parameters into a store.AnalyticsFilter.
func parseAnalyticsFilter(r *http.Request, websiteID uuid.UUID, requireDateRange bool) (store.AnalyticsFilter, error) {
	q := r.URL.Query()

	tzRaw := strings.TrimSpace(q.Get("timezone"))
	if len(tzRaw) > 64 {
		return store.AnalyticsFilter{}, fmt.Errorf("%w: timezone too long", domain.ErrValidation)
	}
	tzName, loc, err := store.ParseTimezone(tzRaw)
	if err != nil {
		return store.AnalyticsFilter{}, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}

	startAt, endAt, err := parseDateRangeParams(q, loc, requireDateRange)
	if err != nil {
		return store.AnalyticsFilter{}, err
	}

	unit := strings.TrimSpace(q.Get("unit"))
	if unit != "" && !allowedUnits[unit] {
		return store.AnalyticsFilter{}, fmt.Errorf("%w: invalid unit %q", domain.ErrValidation, unit)
	}

	compare := strings.TrimSpace(q.Get("compare"))
	if compare != "" && compare != "prev" && compare != "yoy" {
		return store.AnalyticsFilter{}, fmt.Errorf("%w: invalid compare %q", domain.ErrValidation, compare)
	}

	match := strings.TrimSpace(q.Get("match"))
	if match != "" && match != "all" && match != "any" {
		return store.AnalyticsFilter{}, fmt.Errorf("%w: invalid match %q", domain.ErrValidation, match)
	}

	excludeBounce := isTruthy(q.Get("excludeBounce"))

	var segmentID *uuid.UUID
	if raw := strings.TrimSpace(q.Get("segment")); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			return store.AnalyticsFilter{}, fmt.Errorf("%w: invalid segment id", domain.ErrValidation)
		}
		segmentID = &id
	}

	var cohortID *uuid.UUID
	if raw := strings.TrimSpace(q.Get("cohort")); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			return store.AnalyticsFilter{}, fmt.Errorf("%w: invalid cohort id", domain.ErrValidation)
		}
		cohortID = &id
	}

	search := strings.TrimSpace(q.Get("search"))

	limit := defaultFilterLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return store.AnalyticsFilter{}, fmt.Errorf("%w: invalid limit %q", domain.ErrValidation, raw)
		}
		if n > maxFilterLimit {
			n = maxFilterLimit
		}
		limit = n
	}

	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return store.AnalyticsFilter{}, fmt.Errorf("%w: invalid offset %q", domain.ErrValidation, raw)
		}
		if n > maxFilterOffset {
			return store.AnalyticsFilter{}, fmt.Errorf("%w: offset must be <= %d", domain.ErrValidation, maxFilterOffset)
		}
		offset = n
	}

	predicates, propFilters, err := parseFilterPredicates(r.URL.RawQuery, q)
	if err != nil {
		return store.AnalyticsFilter{}, err
	}

	return store.AnalyticsFilter{
		WebsiteID:       websiteID,
		StartAt:         startAt,
		EndAt:           endAt,
		Timezone:        tzName,
		Unit:            unit,
		Compare:         compare,
		ExcludeBounce:   excludeBounce,
		Match:           match,
		Predicates:      predicates,
		PropertyFilters: propFilters,
		SegmentID:       segmentID,
		CohortID:        cohortID,
		Search:          search,
		Limit:           limit,
		Offset:          offset,
	}, nil
}

// parsePagination parses page (1..100000, default 1) and pageSize (1..100, default 20) query parameters.
func parsePagination(r *http.Request) (page, pageSize int, err error) {
	q := r.URL.Query()
	page = defaultPage
	pageSize = defaultPageSize

	if raw := strings.TrimSpace(q.Get("page")); raw != "" {
		p, convErr := strconv.Atoi(raw)
		if convErr != nil || p < 1 || p > maxPage {
			return 0, 0, fmt.Errorf("%w: page must be between 1 and %d", domain.ErrValidation, maxPage)
		}
		page = p
	}
	if raw := strings.TrimSpace(q.Get("pageSize")); raw != "" {
		ps, convErr := strconv.Atoi(raw)
		if convErr != nil || ps < 1 || ps > maxPageSize {
			return 0, 0, fmt.Errorf("%w: pageSize must be between 1 and %d", domain.ErrValidation, maxPageSize)
		}
		pageSize = ps
	}
	return page, pageSize, nil
}

func parseDateRangeParams(q url.Values, loc *time.Location, requireDateRange bool) (time.Time, time.Time, error) {
	startAtRaw := strings.TrimSpace(q.Get("startAt"))
	endAtRaw := strings.TrimSpace(q.Get("endAt"))
	startDateRaw := strings.TrimSpace(q.Get("startDate"))
	endDateRaw := strings.TrimSpace(q.Get("endDate"))
	periodRaw := strings.TrimSpace(q.Get("period"))

	hasAt := startAtRaw != "" || endAtRaw != ""
	hasDate := startDateRaw != "" || endDateRaw != ""
	hasPeriod := periodRaw != ""

	if hasPeriod && (hasAt || hasDate) {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: cannot combine period with explicit dates", domain.ErrValidation)
	}
	if hasAt && hasDate {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: cannot combine startAt/endAt with startDate/endDate", domain.ErrValidation)
	}

	now := time.Now().UTC()
	var startAt, endAt time.Time
	var err error

	switch {
	case hasAt:
		if startAtRaw == "" || endAtRaw == "" {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: both startAt and endAt are required", domain.ErrValidation)
		}
		startAt, err = parseTimestampOrEpochMS(startAtRaw)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		endAt, err = parseTimestampOrEpochMS(endAtRaw)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
	case hasDate:
		if startDateRaw == "" || endDateRaw == "" {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: both startDate and endDate are required", domain.ErrValidation)
		}
		startAt, err = parseISODateOrTime(startDateRaw, loc, false)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		endAt, err = parseISODateOrTime(endDateRaw, loc, true)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
	case hasPeriod:
		var ok bool
		startAt, endAt, ok = store.ParsePeriod(periodRaw, now, loc)
		if !ok {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: invalid period %q", domain.ErrValidation, periodRaw)
		}
	default:
		if requireDateRange {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: date range is required", domain.ErrValidation)
		}
		endAt = now
		startAt = now.Add(-24 * time.Hour)
	}

	if endAt.Before(startAt) {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: end date must not be before start date", domain.ErrValidation)
	}
	return startAt, endAt, nil
}

func parseTimestampOrEpochMS(raw string) (time.Time, error) {
	if ms, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return time.UnixMilli(ms).UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("%w: invalid timestamp %q", domain.ErrValidation, raw)
}

func parseISODateOrTime(raw string, loc *time.Location, isEnd bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04:05", raw, loc); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.ParseInLocation("2006-01-02", raw, loc); err == nil {
		if isEnd {
			return time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 999*int(time.Millisecond), loc).UTC(), nil
		}
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("%w: invalid date %q", domain.ErrValidation, raw)
}

func parseFilterPredicates(rawQuery string, q url.Values) ([]store.FilterPredicate, []store.PropertyFilterPredicate, error) {
	type rawPair struct {
		key    string
		rawVal string
	}

	var pairs []rawPair
	if rawQuery != "" {
		for _, segment := range strings.Split(rawQuery, "&") {
			if segment == "" {
				continue
			}
			rk, rv, _ := strings.Cut(segment, "=")
			key, err := url.QueryUnescape(rk)
			if err != nil {
				return nil, nil, fmt.Errorf("%w: invalid query parameter key", domain.ErrValidation)
			}
			pairs = append(pairs, rawPair{key: key, rawVal: rv})
		}
	} else {
		for key, vals := range q {
			for _, v := range vals {
				pairs = append(pairs, rawPair{key: key, rawVal: url.QueryEscape(v)})
			}
		}
	}

	var predicates []store.FilterPredicate
	var propFilters []store.PropertyFilterPredicate

	for _, pair := range pairs {
		if scope, ok := parsePropertyParamScope(pair.key); ok {
			pf, err := parsePropertyFilterValue(scope, pair.key, pair.rawVal)
			if err != nil {
				return nil, nil, err
			}
			propFilters = append(propFilters, pf)
			continue
		}

		field := stripTrailingDigits(pair.key)
		if !store.IsValidFilterField(field) {
			continue
		}
		val, err := url.QueryUnescape(pair.rawVal)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: invalid filter value for %s", domain.ErrValidation, pair.key)
		}
		pred, err := parseColumnPredicate(field, val)
		if err != nil {
			return nil, nil, err
		}
		predicates = append(predicates, pred)
	}

	return predicates, propFilters, nil
}

func parseColumnPredicate(field, rawVal string) (store.FilterPredicate, error) {
	op := store.OpEq
	val := rawVal
	if opRaw, rest, hasDot := strings.Cut(rawVal, "."); hasDot {
		if opRaw == "nc" {
			opRaw = string(store.OpNotContains)
		}
		op = store.FilterOperator(opRaw)
		if !allowedColumnOperators[op] {
			return store.FilterPredicate{}, fmt.Errorf("%w: unsupported filter operator %q for %s", domain.ErrValidation, opRaw, field)
		}
		val = rest
	}

	if field == "eventType" {
		if err := validateEventTypePredicate(op, val); err != nil {
			return store.FilterPredicate{}, err
		}
	} else if op == store.OpRegex || op == store.OpNotRegex {
		if err := validateRegexPattern(val); err != nil {
			return store.FilterPredicate{}, err
		}
	}

	return store.FilterPredicate{
		Field:    field,
		Operator: op,
		Value:    val,
	}, nil
}

func validateEventTypePredicate(op store.FilterOperator, val string) error {
	if op != store.OpEq && op != store.OpNeq {
		return fmt.Errorf("%w: unsupported operator %q for eventType", domain.ErrValidation, op)
	}
	if val == "" {
		return fmt.Errorf("%w: invalid eventType value %q", domain.ErrValidation, val)
	}
	for _, item := range strings.Split(val, ",") {
		n, err := strconv.ParseInt(strings.TrimSpace(item), 10, 16)
		if err != nil || n <= 0 {
			return fmt.Errorf("%w: invalid eventType value %q", domain.ErrValidation, item)
		}
	}
	return nil
}

func validateRegexPattern(pattern string) error {
	if pattern == "" || len(pattern) > maxRegexLength {
		return fmt.Errorf("%w: invalid regex pattern length", domain.ErrValidation)
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return fmt.Errorf("%w: invalid regex pattern: %v", domain.ErrValidation, err)
	}
	return nil
}

func parsePropertyFilterValue(scope, paramName, rawVal string) (store.PropertyFilterPredicate, error) {
	parts := strings.SplitN(rawVal, ".", 4)
	if len(parts) != 4 {
		return store.PropertyFilterPredicate{}, fmt.Errorf("%w: invalid property filter %q", domain.ErrValidation, paramName)
	}

	dtStr, err := url.QueryUnescape(parts[0])
	if err != nil {
		return store.PropertyFilterPredicate{}, fmt.Errorf("%w: invalid property filter %q", domain.ErrValidation, paramName)
	}
	opStr, err := url.QueryUnescape(parts[1])
	if err != nil {
		return store.PropertyFilterPredicate{}, fmt.Errorf("%w: invalid property filter %q", domain.ErrValidation, paramName)
	}
	keyStr, err := url.QueryUnescape(parts[2])
	if err != nil {
		return store.PropertyFilterPredicate{}, fmt.Errorf("%w: invalid property filter %q", domain.ErrValidation, paramName)
	}
	valStr, err := url.QueryUnescape(parts[3])
	if err != nil {
		return store.PropertyFilterPredicate{}, fmt.Errorf("%w: invalid property filter %q", domain.ErrValidation, paramName)
	}

	// Support both single-encoded (%2E before unescape) and double-encoded (%252E -> %2E) keys.
	keyStr = strings.NewReplacer("%2E", ".", "%2e", ".").Replace(keyStr)
	if keyStr == "" {
		return store.PropertyFilterPredicate{}, fmt.Errorf("%w: empty property key in %q", domain.ErrValidation, paramName)
	}

	dt64, err := strconv.ParseInt(dtStr, 10, 16)
	if err != nil || dt64 < int64(store.DataTypeString) || dt64 > int64(store.DataTypeArray) {
		return store.PropertyFilterPredicate{}, fmt.Errorf("%w: invalid property data type %q", domain.ErrValidation, dtStr)
	}
	dataType := int16(dt64)

	if opStr == "nc" {
		opStr = string(store.OpNotContains)
	}
	op := store.FilterOperator(opStr)
	if !isValidPropertyOperator(dataType, op) {
		return store.PropertyFilterPredicate{}, fmt.Errorf("%w: unsupported operator %q for property type %d", domain.ErrValidation, opStr, dataType)
	}

	if err := validatePropertyFilterValue(dataType, op, valStr); err != nil {
		return store.PropertyFilterPredicate{}, err
	}

	return store.PropertyFilterPredicate{
		Scope:    scope,
		Key:      keyStr,
		DataType: dataType,
		Operator: op,
		Value:    valStr,
	}, nil
}

func validatePropertyFilterValue(dataType int16, op store.FilterOperator, val string) error {
	switch dataType {
	case store.DataTypeString:
		if op == store.OpRegex || op == store.OpNotRegex {
			return validateRegexPattern(val)
		}
	case store.DataTypeNumber:
		num, err := strconv.ParseFloat(val, 64)
		if err != nil || math.IsNaN(num) || math.IsInf(num, 0) {
			return fmt.Errorf("%w: invalid numeric property value %q", domain.ErrValidation, val)
		}
	case store.DataTypeDate:
		if val == "" {
			return fmt.Errorf("%w: empty date property value", domain.ErrValidation)
		}
		parsed := false
		for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02"} {
			if _, err := time.Parse(layout, val); err == nil {
				parsed = true
				break
			}
		}
		if !parsed {
			return fmt.Errorf("%w: invalid date property value %q", domain.ErrValidation, val)
		}
	case store.DataTypeArray:
		if val == "" {
			return fmt.Errorf("%w: empty array property value", domain.ErrValidation)
		}
	}
	return nil
}

func isValidPropertyOperator(dataType int16, op store.FilterOperator) bool {
	switch dataType {
	case store.DataTypeString:
		return allowedColumnOperators[op]
	case store.DataTypeNumber:
		switch op {
		case store.OpEq, store.OpNeq, store.OpGT, store.OpLT, store.OpGTE, store.OpLTE:
			return true
		}
	case store.DataTypeBoolean:
		switch op {
		case store.OpTrue, store.OpFalse, store.OpEq, store.OpNeq:
			return true
		}
	case store.DataTypeDate:
		switch op {
		case store.OpBefore, store.OpAfter, store.OpEq, store.OpNeq:
			return true
		}
	case store.DataTypeArray:
		switch op {
		case store.OpContains, store.OpNotContains, store.OpEq, store.OpNeq:
			return true
		}
	}
	return false
}

func parsePropertyParamScope(key string) (string, bool) {
	var scope, rest string
	switch {
	case strings.HasPrefix(key, "epf"):
		scope, rest = "event", key[3:]
	case strings.HasPrefix(key, "spf"):
		scope, rest = "session", key[3:]
	default:
		return "", false
	}
	if rest == "" {
		return "", false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return "", false
		}
	}
	return scope, true
}

func stripTrailingDigits(s string) string {
	i := len(s)
	for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
		i--
	}
	return s[:i]
}

func isTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
