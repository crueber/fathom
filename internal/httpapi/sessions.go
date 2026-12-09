package httpapi

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
)

type statValueDTO struct {
	Value int64 `json:"value"`
}

type sessionStatsDTO struct {
	Pageviews statValueDTO `json:"pageviews"`
	Visitors  statValueDTO `json:"visitors"`
	Visits    statValueDTO `json:"visits"`
	Countries statValueDTO `json:"countries"`
	Events    statValueDTO `json:"events"`
}

func registerSessionRoutes(mux *http.ServeMux, auth func(authedHandler) http.HandlerFunc, svc *service.Service) {
	mux.HandleFunc("GET /api/websites/{websiteId}/sessions", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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

		rows, total, isCapped, err := svc.ListWebsiteSessions(r.Context(), p, f, page, pageSize, maxResults)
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

	mux.HandleFunc("GET /api/websites/{websiteId}/sessions/stats", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		stats, err := svc.GetWebsiteSessionStats(r.Context(), p, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, sessionStatsDTO{
			Pageviews: statValueDTO{Value: stats.Pageviews},
			Visitors:  statValueDTO{Value: stats.Visitors},
			Visits:    statValueDTO{Value: stats.Visits},
			Countries: statValueDTO{Value: stats.Countries},
			Events:    statValueDTO{Value: stats.Events},
		})
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/sessions/weekly", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		matrix, err := svc.GetWebsiteWeeklyTraffic(r.Context(), p, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, matrix)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/sessions/{sessionId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		sessionID, err := parsePathUUID(r, "sessionId")
		if err != nil {
			WriteError(w, err)
			return
		}
		detail, err := svc.GetWebsiteSession(r.Context(), p, websiteID, sessionID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, detail)
	}))

	mux.HandleFunc("DELETE /api/websites/{websiteId}/sessions/{sessionId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		sessionID, err := parsePathUUID(r, "sessionId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteWebsiteSession(r.Context(), p, websiteID, sessionID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/sessions/{sessionId}/activity", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		sessionID, err := parsePathUUID(r, "sessionId")
		if err != nil {
			WriteError(w, err)
			return
		}
		f, err := parseAnalyticsFilter(r, websiteID, true)
		if err != nil {
			WriteError(w, err)
			return
		}
		distinctID := strings.TrimSpace(r.URL.Query().Get("distinctId"))
		if len(distinctID) > 50 {
			WriteError(w, fmt.Errorf("%w: distinctId must be at most 50 characters", domain.ErrValidation))
			return
		}
		rows, err := svc.GetSessionActivity(r.Context(), p, websiteID, sessionID, f.StartAt, f.EndAt, f.Timezone, distinctID)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.SessionActivityRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/sessions/{sessionId}/properties", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		sessionID, err := parsePathUUID(r, "sessionId")
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, err := svc.GetSessionProperties(r.Context(), p, websiteID, sessionID)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.SessionDataPropertyRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/session-data/properties", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		pfFilters, err := parsePFQueryParams(r, "session")
		if err != nil {
			WriteError(w, err)
			return
		}
		if len(pfFilters) > 0 {
			f.PropertyFilters = append(f.PropertyFilters, pfFilters...)
		}
		propertyName := strings.TrimSpace(r.URL.Query().Get("propertyName"))
		rows, err := svc.GetSessionDataProperties(r.Context(), p, f, propertyName)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.EventDataFieldRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/session-data/values", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		dataType, err := parseOptionalDataType(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, err := svc.GetSessionDataValues(r.Context(), p, f, propertyName, dataType)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.SessionDataValueRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/session-data-pivot", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		f, pq, err := parsePivotFilterRequest(r, "session", false, true, false)
		if err != nil {
			WriteError(w, err)
			return
		}
		page, pageSize, err := parsePagination(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, total, err := svc.GetSessionDataPivot(r.Context(), p, f, pq, page, pageSize)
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

	registerPivotSeriesRoute(mux, auth, "GET /api/websites/{websiteId}/session-data/stats", "session", false, false,
		func(r *http.Request, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (any, error) {
			rows, err := svc.GetSessionDataActivityStats(r.Context(), p, f, pq)
			if err != nil {
				return nil, err
			}
			if rows == nil {
				return []domain.SessionDataActivityStatsRow{}, nil
			}
			return rows, nil
		})
	registerPivotSeriesRoute(mux, auth, "GET /api/websites/{websiteId}/session-data/array-series", "session", false, false,
		func(r *http.Request, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (any, error) {
			return nonNilPivotPoints(svc.GetSessionDataArraySeries(r.Context(), p, f, pq))
		})
	registerPivotSeriesRoute(mux, auth, "GET /api/websites/{websiteId}/session-data/date-series", "session", false, false,
		func(r *http.Request, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (any, error) {
			return nonNilPivotPoints(svc.GetSessionDataDateSeries(r.Context(), p, f, pq))
		})
	registerPivotSeriesRoute(mux, auth, "GET /api/websites/{websiteId}/session-data/numeric-series", "session", false, true,
		func(r *http.Request, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (any, error) {
			return nonNilPivotPoints(svc.GetSessionDataNumericSeries(r.Context(), p, f, pq))
		})
	registerPivotSeriesRoute(mux, auth, "GET /api/websites/{websiteId}/session-data/numeric-stats", "session", false, false,
		func(r *http.Request, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (any, error) {
			return svc.GetSessionDataNumericStats(r.Context(), p, f, pq)
		})
	registerPivotSeriesRoute(mux, auth, "GET /api/websites/{websiteId}/session-data/property-series", "session", false, false,
		func(r *http.Request, p domain.Principal, f store.AnalyticsFilter, pq store.PivotQuery) (any, error) {
			return nonNilPivotPoints(svc.GetSessionDataPropertySeries(r.Context(), p, f, pq))
		})
}
