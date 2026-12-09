package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
)

const defaultJourneySteps = 5

func registerReportRoutes(mux *http.ServeMux, auth func(authedHandler) http.HandlerFunc, svc *service.Service) {
	noStoreAuth := func(fn authedHandler) http.HandlerFunc {
		h := auth(fn)
		return withReadTimeout(config.Config{}, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			h(w, r)
		})
	}

	registerFunnelGoalRoutes(mux, noStoreAuth, svc)
	registerProductReportRoutes(mux, noStoreAuth, svc)
}

func registerProductReportRoutes(mux *http.ServeMux, noStoreAuth func(authedHandler) http.HandlerFunc, svc *service.Service) {
	mux.HandleFunc("GET /api/websites/{websiteId}/journeys", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		q := r.URL.Query()
		steps, err := parseJourneySteps(q.Get("steps"))
		if err != nil {
			WriteError(w, err)
			return
		}
		startStep := strings.TrimSpace(q.Get("startStep"))
		endStep := strings.TrimSpace(q.Get("endStep"))

		rows, err := svc.GetWebsiteJourney(r.Context(), p, steps, startStep, endStep, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.JourneyStepSequence{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/retention", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		rows, err := svc.GetWebsiteRetention(r.Context(), p, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.RetentionRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/breakdown", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		fields, err := parseBreakdownFields(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, err := svc.GetWebsiteBreakdown(r.Context(), p, fields, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.BreakdownRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/attribution", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		model, stepType, stepValue := parseAttributionParams(r)
		res, err := svc.GetWebsiteAttribution(r.Context(), p, model, stepType, stepValue, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/utm/metrics", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		utmType := strings.TrimSpace(r.URL.Query().Get("type"))
		rows, err := svc.GetWebsiteUTMMetrics(r.Context(), p, utmType, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.UTMMetric{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	// Revenue endpoints
	mux.HandleFunc("GET /api/websites/{websiteId}/revenue/stats", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		currency := r.URL.Query().Get("currency")
		stats, err := svc.GetRevenueStats(r.Context(), p, currency, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, stats)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/revenue/chart", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		currency := r.URL.Query().Get("currency")
		pts, err := svc.GetRevenueChart(r.Context(), p, currency, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if pts == nil {
			pts = []domain.RevenueChartPoint{}
		}
		WriteJSON(w, http.StatusOK, map[string]any{"chart": pts})
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/revenue/metrics", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		q := r.URL.Query()
		currency := q.Get("currency")
		metricType := strings.TrimSpace(q.Get("type"))
		rows, err := svc.GetRevenueMetrics(r.Context(), p, currency, metricType, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.RevenueMetricRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/revenue/sessions", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		currency := r.URL.Query().Get("currency")
		rows, total, isCapped, err := svc.ListRevenueSessions(r.Context(), p, currency, f, page, pageSize, maxResults)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.WebsiteSessionRow{}
		}
		WriteJSON(w, http.StatusOK, cappedPagedResponse[domain.WebsiteSessionRow]{
			Data:     rows,
			Count:    total,
			Page:     page,
			PageSize: pageSize,
			OrderBy:  strings.TrimSpace(r.URL.Query().Get("orderBy")),
			IsCapped: isCapped,
		})
	}))

	// Web Performance endpoints
	mux.HandleFunc("GET /api/websites/{websiteId}/performance/stats", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		metric := strings.TrimSpace(r.URL.Query().Get("metric"))
		stats, err := svc.GetPerformanceStats(r.Context(), p, metric, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, stats)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/performance/chart", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		metric := strings.TrimSpace(r.URL.Query().Get("metric"))
		pts, err := svc.GetPerformanceChart(r.Context(), p, metric, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if pts == nil {
			pts = []domain.PerformanceChartPoint{}
		}
		WriteJSON(w, http.StatusOK, map[string]any{"chart": pts})
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/performance/metrics", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		q := r.URL.Query()
		metric := strings.TrimSpace(q.Get("metric"))
		metricType := strings.TrimSpace(q.Get("type"))
		rows, err := svc.GetPerformanceMetrics(r.Context(), p, metric, metricType, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.PerformanceMetricRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))
}

func parseJourneySteps(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultJourneySteps, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, fmt.Errorf("%w: steps must be an integer", domain.ErrValidation)
	}
	return n, nil
}

func parseBreakdownFields(r *http.Request) ([]string, error) {
	vals := r.URL.Query()["fields"]
	if len(vals) == 0 {
		return nil, nil
	}

	var fields []string
	if len(vals) == 1 && strings.HasPrefix(strings.TrimSpace(vals[0]), "[") {
		if err := json.Unmarshal([]byte(strings.TrimSpace(vals[0])), &fields); err != nil {
			return nil, fmt.Errorf("%w: invalid fields JSON array", domain.ErrValidation)
		}
	} else {
		for _, v := range vals {
			for _, part := range strings.Split(v, ",") {
				trimmed := strings.TrimSpace(part)
				if trimmed == "" {
					return nil, fmt.Errorf("%w: empty field in fields", domain.ErrValidation)
				}
				fields = append(fields, trimmed)
			}
		}
	}
	return fields, nil
}

func parseAttributionParams(r *http.Request) (model, stepType, stepValue string) {
	q := r.URL.Query()
	model = strings.TrimSpace(q.Get("model"))
	if model == "" {
		model = "first-click"
	}
	stepType = strings.TrimSpace(q.Get("type"))
	stepValue = strings.TrimSpace(q.Get("step"))
	return model, stepType, stepValue
}
