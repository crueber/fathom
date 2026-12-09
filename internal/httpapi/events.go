package httpapi

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
)

type cappedPagedResponse[T any] struct {
	Data     []T    `json:"data"`
	Count    int    `json:"count"`
	Page     int    `json:"page"`
	PageSize int    `json:"pageSize"`
	OrderBy  string `json:"orderBy"`
	IsCapped bool   `json:"isCapped"`
}

type pagedDataResponse[T any] struct {
	Data     []T `json:"data"`
	Count    int `json:"count"`
	Page     int `json:"page"`
	PageSize int `json:"pageSize"`
}

func registerEventSessionRoutes(mux *http.ServeMux, auth func(authedHandler) http.HandlerFunc, svc *service.Service) {
	noStoreAuth := func(fn authedHandler) http.HandlerFunc {
		h := auth(fn)
		return withReadTimeout(config.Config{}, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			h(w, r)
		})
	}

	registerEventRoutes(mux, noStoreAuth, svc)
	registerSessionRoutes(mux, noStoreAuth, svc)
}

func registerEventRoutes(mux *http.ServeMux, auth func(authedHandler) http.HandlerFunc, svc *service.Service) {
	mux.HandleFunc("GET /api/websites/{websiteId}/events", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		page, pageSize, err := parsePagination(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		maxResults, err := parseOptionalMaxResults(r)
		if err != nil {
			WriteError(w, err)
			return
		}

		rows, total, isCapped, err := svc.ListWebsiteEvents(r.Context(), p, f, page, pageSize, maxResults)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.WebsiteEventRow{}
		}
		WriteJSON(w, http.StatusOK, cappedPagedResponse[domain.WebsiteEventRow]{
			Data:     rows,
			Count:    total,
			Page:     page,
			PageSize: pageSize,
			OrderBy:  strings.TrimSpace(r.URL.Query().Get("orderBy")),
			IsCapped: isCapped,
		})
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/events/series", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		series, err := svc.GetEventsSeries(r.Context(), p, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if series == nil {
			series = []domain.EventSeriesPoint{}
		}
		WriteJSON(w, http.StatusOK, series)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/events/stats", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		stats, err := svc.GetWebsiteEventStats(r.Context(), p, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]any{"data": stats})
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/event-data", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		page, pageSize, err := parsePagination(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		groups, total, err := svc.ListEventData(r.Context(), p, f, page, pageSize)
		if err != nil {
			WriteError(w, err)
			return
		}
		if groups == nil {
			groups = []domain.EventDataGroup{}
		}
		WriteJSON(w, http.StatusOK, pagedDataResponse[domain.EventDataGroup]{
			Data:     groups,
			Count:    total,
			Page:     page,
			PageSize: pageSize,
		})
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/event-data/events", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		eventName := strings.TrimSpace(r.URL.Query().Get("eventName"))
		if eventName == "" {
			for _, pred := range f.Predicates {
				if pred.Field == "event" && pred.Operator == store.OpEq && !strings.Contains(pred.Value, ",") {
					eventName = pred.Value
					break
				}
			}
		}
		rows, err := svc.GetEventDataEvents(r.Context(), p, f, eventName)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.EventDataEventRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/event-data/fields", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		eventName := strings.TrimSpace(r.URL.Query().Get("eventName"))
		rows, err := svc.GetEventDataFields(r.Context(), p, f, eventName)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.EventDataFieldRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/event-data/properties", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, err := svc.GetEventDataProperties(r.Context(), p, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.EventDataEventRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/event-data/stats", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		stats, err := svc.GetEventDataStats(r.Context(), p, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, stats)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/event-data/values", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		propertyName := strings.TrimSpace(r.URL.Query().Get("propertyName"))
		if propertyName == "" {
			WriteError(w, fmt.Errorf("%w: propertyName is required", domain.ErrValidation))
			return
		}
		dataType, err := parseOptionalDataType(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		eventName := strings.TrimSpace(r.URL.Query().Get("eventName"))
		rows, err := svc.GetEventDataValues(r.Context(), p, f, eventName, propertyName, dataType)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.EventDataValueRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/event-data/{eventId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		eventID, err := parsePathUUID(r, "eventId")
		if err != nil {
			WriteError(w, err)
			return
		}
		items, err := svc.GetEventDataByID(r.Context(), p, websiteID, eventID)
		if err != nil {
			WriteError(w, err)
			return
		}
		if items == nil {
			items = []domain.EventDataItem{}
		}
		WriteJSON(w, http.StatusOK, items)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/event-data-pivot", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		f, pq, err := parsePivotFilterRequest(r, "event", true, false, false)
		if err != nil {
			WriteError(w, err)
			return
		}
		page, pageSize, err := parsePagination(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, total, err := svc.GetEventDataPivot(r.Context(), p, f, pq, page, pageSize)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.DataPivotRow{}
		}
		WriteJSON(w, http.StatusOK, cappedPagedResponse[domain.DataPivotRow]{
			Data:     rows,
			Count:    total,
			Page:     page,
			PageSize: pageSize,
			OrderBy:  strings.TrimSpace(r.URL.Query().Get("orderBy")),
			IsCapped: false,
		})
	}))

	registerPivotSeriesRoute(mux, auth, "GET /api/websites/{websiteId}/event-data-pivot/array-series", "event", true, false,
		func(r *http.Request, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (any, error) {
			return nonNilPivotPoints(svc.GetEventDataArraySeries(r.Context(), p, f, pq))
		})
	registerPivotSeriesRoute(mux, auth, "GET /api/websites/{websiteId}/event-data-pivot/date-series", "event", true, false,
		func(r *http.Request, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (any, error) {
			return nonNilPivotPoints(svc.GetEventDataDateSeries(r.Context(), p, f, pq))
		})
	registerPivotSeriesRoute(mux, auth, "GET /api/websites/{websiteId}/event-data-pivot/numeric-series", "event", true, true,
		func(r *http.Request, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (any, error) {
			return nonNilPivotPoints(svc.GetEventDataNumericSeries(r.Context(), p, f, pq))
		})
	registerPivotSeriesRoute(mux, auth, "GET /api/websites/{websiteId}/event-data-pivot/numeric-stats", "event", true, false,
		func(r *http.Request, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (any, error) {
			return svc.GetEventDataNumericStats(r.Context(), p, f, pq)
		})
	registerPivotSeriesRoute(mux, auth, "GET /api/websites/{websiteId}/event-data-pivot/property-series", "event", true, false,
		func(r *http.Request, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (any, error) {
			return nonNilPivotPoints(svc.GetEventDataPropertySeries(r.Context(), p, f, pq))
		})
}

func registerPivotSeriesRoute(
	mux *http.ServeMux,
	auth func(authedHandler) http.HandlerFunc,
	pattern string,
	scope string,
	requireEventName bool,
	parseMetric bool,
	fn func(r *http.Request, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (any, error),
) {
	mux.HandleFunc(pattern, auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		f, pq, err := parsePivotFilterRequest(r, scope, requireEventName, true, parseMetric)
		if err != nil {
			WriteError(w, err)
			return
		}
		res, err := fn(r, p, f, pq)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, res)
	}))
}

func nonNilPivotPoints(pts []domain.PivotSeriesPoint, err error) ([]domain.PivotSeriesPoint, error) {
	if err != nil {
		return nil, err
	}
	if pts == nil {
		return []domain.PivotSeriesPoint{}, nil
	}
	return pts, nil
}

func parsePivotFilterRequest(
	r *http.Request,
	scope string,
	requireEventName bool,
	requirePropertyName bool,
	parseMetric bool,
) (store.AnalyticsFilter, store.PivotQuery, error) {
	websiteID, err := parsePathUUID(r, "websiteId")
	if err != nil {
		return store.AnalyticsFilter{}, store.PivotQuery{}, err
	}
	f, err := parseAnalyticsFilter(r, websiteID, true)
	if err != nil {
		return store.AnalyticsFilter{}, store.PivotQuery{}, err
	}
	pq, err := parsePivotQuery(r, scope, requireEventName, requirePropertyName, parseMetric)
	if err != nil {
		return store.AnalyticsFilter{}, store.PivotQuery{}, err
	}
	return f, pq, nil
}

func parsePivotQuery(
	r *http.Request,
	scope string,
	requireEventName bool,
	requirePropertyName bool,
	parseMetric bool,
) (store.PivotQuery, error) {
	q := r.URL.Query()
	eventName := strings.TrimSpace(q.Get("eventName"))
	if requireEventName && eventName == "" {
		return store.PivotQuery{}, fmt.Errorf("%w: eventName is required", domain.ErrValidation)
	}
	propertyName := strings.TrimSpace(q.Get("propertyName"))
	if requirePropertyName && propertyName == "" {
		return store.PivotQuery{}, fmt.Errorf("%w: propertyName is required", domain.ErrValidation)
	}

	var metric string
	if parseMetric {
		var err error
		metric, err = parseNumericMetric(r)
		if err != nil {
			return store.PivotQuery{}, err
		}
	}

	propFilters, err := parsePFQueryParams(r, scope)
	if err != nil {
		return store.PivotQuery{}, err
	}

	return store.PivotQuery{
		EventName:       eventName,
		PropertyName:    propertyName,
		Metric:          metric,
		PropertyFilters: propFilters,
	}, nil
}

const maxAllowedMaxResults = 10_000

func parseOptionalMaxResults(r *http.Request) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("maxResults"))
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%w: maxResults must be >= 1", domain.ErrValidation)
	}
	if n > maxAllowedMaxResults {
		return maxAllowedMaxResults, nil
	}
	return n, nil
}

func parseOptionalDataType(r *http.Request) (int16, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("dataType"))
	if raw == "" {
		return 0, nil
	}
	dt, err := strconv.ParseInt(raw, 10, 16)
	if err != nil || (dt != 0 && (dt < int64(store.DataTypeString) || dt > int64(store.DataTypeArray))) {
		return 0, fmt.Errorf("%w: invalid dataType %q", domain.ErrValidation, raw)
	}
	return int16(dt), nil
}

func parseNumericMetric(r *http.Request) (string, error) {
	metric := strings.TrimSpace(r.URL.Query().Get("metric"))
	if metric == "" {
		return "sum", nil
	}
	switch metric {
	case "sum", "avg", "count":
		return metric, nil
	default:
		return "", fmt.Errorf("%w: invalid metric %q", domain.ErrValidation, metric)
	}
}

// parsePFQueryParams parses Umami v3.5 pivot filter parameters of the form
// pf_<propertyName>[.<idx>|<idx>]=[<dataType>.]<op>.<value>.
func parsePFQueryParams(r *http.Request, scope string) ([]store.PropertyFilterPredicate, error) {
	type rawPair struct {
		key    string
		rawVal string
	}

	var pairs []rawPair
	for _, segment := range strings.Split(r.URL.RawQuery, "&") {
		if segment == "" {
			continue
		}
		rk, rv, _ := strings.Cut(segment, "=")
		key, err := url.QueryUnescape(rk)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid query parameter key", domain.ErrValidation)
		}
		if !strings.HasPrefix(key, "pf_") {
			continue
		}
		val, err := url.QueryUnescape(rv)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid filter value for %s", domain.ErrValidation, key)
		}
		pairs = append(pairs, rawPair{key: key, rawVal: val})
	}

	if len(pairs) == 0 {
		return nil, nil
	}

	out := make([]store.PropertyFilterPredicate, 0, len(pairs))
	for _, pair := range pairs {
		propName, ok := parsePFKey(pair.key[3:])
		if !ok {
			return nil, fmt.Errorf("%w: empty property name in %q", domain.ErrValidation, pair.key)
		}
		dataType, op, val, err := parsePFValue(pair.key, pair.rawVal)
		if err != nil {
			return nil, err
		}
		out = append(out, store.PropertyFilterPredicate{
			Scope:    scope,
			Key:      propName,
			DataType: dataType,
			Operator: op,
			Value:    val,
		})
	}
	return out, nil
}

func parsePFKey(withoutPrefix string) (string, bool) {
	if withoutPrefix == "" {
		return "", false
	}
	propName := ""
	if dot := strings.LastIndexByte(withoutPrefix, '.'); dot >= 0 && dot+1 < len(withoutPrefix) && isAllDigits(withoutPrefix[dot+1:]) {
		propName = withoutPrefix[:dot]
	} else {
		propName = stripTrailingDigits(withoutPrefix)
	}
	if propName == "" {
		return "", false
	}
	return propName, true
}

func parsePFValue(paramName, rawVal string) (int16, store.FilterOperator, string, error) {
	first, rest, hasDot := strings.Cut(rawVal, ".")
	if !hasDot {
		return 0, "", "", fmt.Errorf("%w: invalid property filter %q", domain.ErrValidation, paramName)
	}

	dataType := store.DataTypeString
	opStr := first
	propVal := rest

	if isAllDigits(first) {
		dt64, err := strconv.ParseInt(first, 10, 16)
		if err != nil || dt64 < int64(store.DataTypeString) || dt64 > int64(store.DataTypeArray) {
			return 0, "", "", fmt.Errorf("%w: invalid property data type %q", domain.ErrValidation, first)
		}
		dataType = int16(dt64)
		var hasSecondDot bool
		opStr, propVal, hasSecondDot = strings.Cut(rest, ".")
		if !hasSecondDot {
			return 0, "", "", fmt.Errorf("%w: invalid property filter %q", domain.ErrValidation, paramName)
		}
	}

	if opStr == "nc" {
		opStr = string(store.OpNotContains)
	}
	op := store.FilterOperator(opStr)
	if !isValidPropertyOperator(dataType, op) {
		return 0, "", "", fmt.Errorf("%w: unsupported operator %q for property type %d", domain.ErrValidation, opStr, dataType)
	}
	if err := validatePropertyFilterValue(dataType, op, propVal); err != nil {
		return 0, "", "", err
	}
	return dataType, op, propVal, nil
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
