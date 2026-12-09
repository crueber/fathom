package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type reportDefinitionRequest struct {
	Name        *string         `json:"name"`
	Description *string         `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

func registerFunnelGoalRoutes(mux *http.ServeMux, noStoreAuth func(authedHandler) http.HandlerFunc, svc *service.Service) {
	// Funnels CRUD
	mux.HandleFunc("GET /api/websites/{websiteId}/funnels", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		page, pageSize, err := parsePagination(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		q := r.URL.Query()
		search := strings.TrimSpace(q.Get("search"))
		orderBy := strings.TrimSpace(q.Get("orderBy"))

		items, total, err := svc.ListFunnels(r.Context(), p, websiteID, search, page, pageSize)
		if err != nil {
			WriteError(w, err)
			return
		}
		if items == nil {
			items = []domain.Funnel{}
		}
		WriteJSON(w, http.StatusOK, pagedListResponse[domain.Funnel]{
			Data:     items,
			Count:    total,
			Page:     page,
			PageSize: pageSize,
			OrderBy:  orderBy,
			Search:   search,
		})
	}))

	mux.HandleFunc("POST /api/websites/{websiteId}/funnels", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req reportDefinitionRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		var params domain.FunnelParameters
		if isJSONPresent(req.Parameters) {
			if err := decodeRawJSON(req.Parameters, &params); err != nil {
				WriteError(w, err)
				return
			}
		}
		created, err := svc.CreateFunnel(
			r.Context(),
			p,
			websiteID,
			pickOptString(req.Name, ""),
			pickOptString(req.Description, ""),
			params,
		)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, created)
	}))

	// Ad-hoc funnel evaluation (literal /stats takes precedence over /{funnelId})
	mux.HandleFunc("GET /api/websites/{websiteId}/funnels/stats", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		params, err := parseAdHocFunnelParams(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, err := svc.GetFunnelStats(r.Context(), p, params, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.FunnelStepResult{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/funnels/{funnelId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		funnelID, err := parsePathUUID(r, "funnelId")
		if err != nil {
			WriteError(w, err)
			return
		}
		funnel, err := svc.GetFunnel(r.Context(), p, websiteID, funnelID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, funnel)
	}))

	updateFunnel := noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		funnelID, err := parsePathUUID(r, "funnelId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req reportDefinitionRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		cur, err := svc.GetFunnel(r.Context(), p, websiteID, funnelID)
		if err != nil {
			WriteError(w, err)
			return
		}
		params := cur.Parameters
		if isJSONPresent(req.Parameters) {
			if err := decodeRawJSON(req.Parameters, &params); err != nil {
				WriteError(w, err)
				return
			}
		}
		updated, err := svc.UpdateFunnel(
			r.Context(),
			p,
			websiteID,
			funnelID,
			pickOptString(req.Name, cur.Name),
			pickOptString(req.Description, cur.Description),
			params,
		)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, updated)
	})
	mux.HandleFunc("POST /api/websites/{websiteId}/funnels/{funnelId}", updateFunnel)
	mux.HandleFunc("PATCH /api/websites/{websiteId}/funnels/{funnelId}", updateFunnel)

	mux.HandleFunc("DELETE /api/websites/{websiteId}/funnels/{funnelId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		funnelID, err := parsePathUUID(r, "funnelId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteFunnel(r.Context(), p, websiteID, funnelID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	// Saved funnel analytics
	mux.HandleFunc("GET /api/websites/{websiteId}/funnels/{funnelId}/stats", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		funnel, f, err := parseSavedFunnelRequest(r, p, svc)
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, err := svc.GetFunnelStats(r.Context(), p, funnel.Parameters, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.FunnelStepResult{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/funnels/{funnelId}/chart", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		funnel, f, err := parseSavedFunnelRequest(r, p, svc)
		if err != nil {
			WriteError(w, err)
			return
		}
		pts, err := svc.GetFunnelChart(r.Context(), p, funnel.Parameters, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if pts == nil {
			pts = []domain.FunnelChartPoint{}
		}
		WriteJSON(w, http.StatusOK, pts)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/funnels/{funnelId}/breakdown", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		funnel, f, err := parseSavedFunnelRequest(r, p, svc)
		if err != nil {
			WriteError(w, err)
			return
		}
		field, err := parseReportBreakdownField(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, err := svc.GetFunnelBreakdown(r.Context(), p, funnel.Parameters, field, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.FunnelBreakdownRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/funnels/{funnelId}/times", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		funnel, f, err := parseSavedFunnelRequest(r, p, svc)
		if err != nil {
			WriteError(w, err)
			return
		}
		res, err := svc.GetFunnelTimes(r.Context(), p, funnel.Parameters, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, res)
	}))

	// Goals CRUD
	mux.HandleFunc("GET /api/websites/{websiteId}/goals", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		page, pageSize, err := parsePagination(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		q := r.URL.Query()
		search := strings.TrimSpace(q.Get("search"))
		orderBy := strings.TrimSpace(q.Get("orderBy"))

		items, total, err := svc.ListGoals(r.Context(), p, websiteID, search, page, pageSize)
		if err != nil {
			WriteError(w, err)
			return
		}
		if items == nil {
			items = []domain.Goal{}
		}
		WriteJSON(w, http.StatusOK, pagedListResponse[domain.Goal]{
			Data:     items,
			Count:    total,
			Page:     page,
			PageSize: pageSize,
			OrderBy:  orderBy,
			Search:   search,
		})
	}))

	mux.HandleFunc("POST /api/websites/{websiteId}/goals", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req reportDefinitionRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		var params domain.GoalParameters
		if isJSONPresent(req.Parameters) {
			if err := decodeRawJSON(req.Parameters, &params); err != nil {
				WriteError(w, err)
				return
			}
		}
		created, err := svc.CreateGoal(
			r.Context(),
			p,
			websiteID,
			pickOptString(req.Name, ""),
			pickOptString(req.Description, ""),
			params,
		)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, created)
	}))

	// Ad-hoc goal evaluation
	mux.HandleFunc("GET /api/websites/{websiteId}/goals/stats", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		params := parseAdHocGoalParams(r)
		stats, err := svc.GetGoalStats(r.Context(), p, params, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, stats)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/goals/{goalId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		goalID, err := parsePathUUID(r, "goalId")
		if err != nil {
			WriteError(w, err)
			return
		}
		goal, err := svc.GetGoal(r.Context(), p, websiteID, goalID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, goal)
	}))

	updateGoal := noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		goalID, err := parsePathUUID(r, "goalId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req reportDefinitionRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		cur, err := svc.GetGoal(r.Context(), p, websiteID, goalID)
		if err != nil {
			WriteError(w, err)
			return
		}
		params := cur.Parameters
		if isJSONPresent(req.Parameters) {
			if err := decodeRawJSON(req.Parameters, &params); err != nil {
				WriteError(w, err)
				return
			}
		}
		updated, err := svc.UpdateGoal(
			r.Context(),
			p,
			websiteID,
			goalID,
			pickOptString(req.Name, cur.Name),
			pickOptString(req.Description, cur.Description),
			params,
		)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, updated)
	})
	mux.HandleFunc("POST /api/websites/{websiteId}/goals/{goalId}", updateGoal)
	mux.HandleFunc("PATCH /api/websites/{websiteId}/goals/{goalId}", updateGoal)

	mux.HandleFunc("DELETE /api/websites/{websiteId}/goals/{goalId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		goalID, err := parsePathUUID(r, "goalId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteGoal(r.Context(), p, websiteID, goalID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	// Saved goal analytics
	mux.HandleFunc("GET /api/websites/{websiteId}/goals/{goalId}/stats", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		goal, f, err := parseSavedGoalRequest(r, p, svc)
		if err != nil {
			WriteError(w, err)
			return
		}
		stats, err := svc.GetGoalStats(r.Context(), p, goal.Parameters, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, stats)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/goals/{goalId}/summary", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		goal, f, err := parseSavedGoalRequest(r, p, svc)
		if err != nil {
			WriteError(w, err)
			return
		}
		summary, err := svc.GetGoalSummary(r.Context(), p, goal.Parameters, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, summary)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/goals/{goalId}/chart", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		goal, f, err := parseSavedGoalRequest(r, p, svc)
		if err != nil {
			WriteError(w, err)
			return
		}
		pts, err := svc.GetGoalChart(r.Context(), p, goal.Parameters, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if pts == nil {
			pts = []domain.GoalChartPoint{}
		}
		WriteJSON(w, http.StatusOK, pts)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/goals/{goalId}/breakdown", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		goal, f, err := parseSavedGoalRequest(r, p, svc)
		if err != nil {
			WriteError(w, err)
			return
		}
		field, err := parseReportBreakdownField(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		rows, err := svc.GetGoalBreakdown(r.Context(), p, goal.Parameters, field, f)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.GoalBreakdownRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))
}

func parseSavedReportFilter(r *http.Request, idParam string) (websiteID, reportID uuid.UUID, f store.AnalyticsFilter, err error) {
	websiteID, err = parsePathUUID(r, "websiteId")
	if err != nil {
		return uuid.Nil, uuid.Nil, store.AnalyticsFilter{}, err
	}
	reportID, err = parsePathUUID(r, idParam)
	if err != nil {
		return uuid.Nil, uuid.Nil, store.AnalyticsFilter{}, err
	}
	f, err = parseAnalyticsFilter(r, websiteID, true)
	if err != nil {
		return uuid.Nil, uuid.Nil, store.AnalyticsFilter{}, err
	}
	return websiteID, reportID, f, nil
}

func parseSavedFunnelRequest(r *http.Request, p domain.Principal, svc *service.Service) (domain.Funnel, store.AnalyticsFilter, error) {
	websiteID, funnelID, f, err := parseSavedReportFilter(r, "funnelId")
	if err != nil {
		return domain.Funnel{}, store.AnalyticsFilter{}, err
	}
	funnel, err := svc.GetFunnel(r.Context(), p, websiteID, funnelID)
	if err != nil {
		return domain.Funnel{}, store.AnalyticsFilter{}, err
	}
	return funnel, f, nil
}

func parseSavedGoalRequest(r *http.Request, p domain.Principal, svc *service.Service) (domain.Goal, store.AnalyticsFilter, error) {
	websiteID, goalID, f, err := parseSavedReportFilter(r, "goalId")
	if err != nil {
		return domain.Goal{}, store.AnalyticsFilter{}, err
	}
	goal, err := svc.GetGoal(r.Context(), p, websiteID, goalID)
	if err != nil {
		return domain.Goal{}, store.AnalyticsFilter{}, err
	}
	return goal, f, nil
}

func parseAdHocFunnelParams(r *http.Request) (domain.FunnelParameters, error) {
	q := r.URL.Query()

	var window int
	if winRaw := strings.TrimSpace(q.Get("window")); winRaw != "" {
		parsedWin, err := strconv.Atoi(winRaw)
		if err != nil {
			if errors.Is(err, strconv.ErrRange) {
				if parsedWin > domain.MaxFunnelWindowMinutes {
					window = domain.MaxFunnelWindowMinutes + 1
				} else {
					window = -1
				}
			} else {
				return domain.FunnelParameters{}, fmt.Errorf("%w: window must be an integer", domain.ErrValidation)
			}
		} else {
			window = parsedWin
		}
	}

	strict := false
	if strictRaw := strings.TrimSpace(q.Get("strict")); strictRaw != "" {
		switch strings.ToLower(strictRaw) {
		case "1", "true", "yes", "on":
			strict = true
		case "0", "false", "no", "off":
			strict = false
		default:
			return domain.FunnelParameters{}, fmt.Errorf("%w: invalid strict flag %q", domain.ErrValidation, strictRaw)
		}
	}

	var steps []domain.FunnelStep
	if stepsRaw := strings.TrimSpace(q.Get("steps")); stepsRaw != "" {
		if err := json.Unmarshal([]byte(stepsRaw), &steps); err != nil {
			return domain.FunnelParameters{}, fmt.Errorf("%w: invalid steps JSON", domain.ErrValidation)
		}
	}

	return domain.FunnelParameters{
		Window: window,
		Strict: strict,
		Steps:  steps,
	}, nil
}

func parseAdHocGoalParams(r *http.Request) domain.GoalParameters {
	q := r.URL.Query()
	return domain.GoalParameters{
		Type:  strings.TrimSpace(q.Get("type")),
		Value: strings.TrimSpace(q.Get("value")),
	}
}

func parseReportBreakdownField(r *http.Request) (string, error) {
	field := strings.TrimSpace(r.URL.Query().Get("field"))
	if !store.IsValidFunnelBreakdownField(field) {
		return "", fmt.Errorf("%w: invalid breakdown field %q", domain.ErrValidation, field)
	}
	return field, nil
}
