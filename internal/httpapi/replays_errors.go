package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type recorderConfigDTO struct {
	WebsiteID       uuid.UUID           `json:"websiteId"`
	RecorderEnabled bool                `json:"recorderEnabled"`
	Enabled         bool                `json:"enabled"`
	ReplayConfig    domain.ReplayConfig `json:"replayConfig"`
}

func toRecorderConfigDTO(w domain.Website) recorderConfigDTO {
	cfg := w.ReplayConfig
	if cfg == (domain.ReplayConfig{}) {
		cfg = domain.DefaultReplayConfig()
	} else {
		cfg = cfg.Normalize()
	}
	return recorderConfigDTO{
		WebsiteID:       w.ID,
		RecorderEnabled: w.RecorderEnabled,
		Enabled:         w.RecorderEnabled,
		ReplayConfig:    cfg,
	}
}

func registerPhase7Routes(mux *http.ServeMux, auth func(authedHandler) http.HandlerFunc, svc *service.Service) {
	noStoreAuth := func(fn authedHandler) http.HandlerFunc {
		h := auth(fn)
		return withReadTimeout(config.Config{}, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			h(w, r)
		})
	}

	// Unauthenticated public recorder configuration endpoint (cached 5 minutes, CORS *).
	setPublicRecorderCORS := func(w http.ResponseWriter) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept")
		w.Header().Set("Access-Control-Max-Age", "86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
	}

	mux.HandleFunc("OPTIONS /api/websites/{websiteId}/recorder", func(w http.ResponseWriter, r *http.Request) {
		setPublicRecorderCORS(w)
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /api/websites/{websiteId}/recorder", withReadTimeout(config.Config{}, func(w http.ResponseWriter, r *http.Request) {
		setPublicRecorderCORS(w)
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		pubCfg, err := svc.GetRecorderPublicConfig(r.Context(), websiteID)
		if err != nil {
			WriteError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=300")
		WriteJSON(w, http.StatusOK, pubCfg)
	}))

	// Authenticated recorder config read & update.
	mux.HandleFunc("GET /api/websites/{websiteId}/recorder/config", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		site, err := svc.GetWebsiteRecorderConfig(r.Context(), p, websiteID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toRecorderConfigDTO(site))
	}))

	mux.HandleFunc("PATCH /api/websites/{websiteId}/recorder", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		cur, err := svc.GetWebsiteRecorderConfig(r.Context(), p, websiteID)
		if err != nil {
			WriteError(w, err)
			return
		}

		var req struct {
			RecorderEnabled   *bool                `json:"recorderEnabled"`
			Enabled           *bool                `json:"enabled"`
			ReplayConfig      *domain.ReplayConfig `json:"replayConfig"`
			ReplayEnabled     *bool                `json:"replayEnabled"`
			HeatmapEnabled    *bool                `json:"heatmapEnabled"`
			SampleRate        *float64             `json:"sampleRate"`
			HeatmapSampleRate *float64             `json:"heatmapSampleRate"`
			MaskLevel         *string              `json:"maskLevel"`
			MaxDuration       *int                 `json:"maxDuration"`
			BlockSelector     *string              `json:"blockSelector"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}

		enabled := cur.RecorderEnabled
		if req.RecorderEnabled != nil {
			enabled = *req.RecorderEnabled
		} else if req.Enabled != nil {
			enabled = *req.Enabled
		}

		cfg := cur.ReplayConfig
		if cfg == (domain.ReplayConfig{}) {
			cfg = domain.DefaultReplayConfig()
		}
		if req.ReplayConfig != nil {
			cfg = *req.ReplayConfig
		}
		if req.ReplayEnabled != nil {
			cfg.ReplayEnabled = *req.ReplayEnabled
		}
		if req.HeatmapEnabled != nil {
			cfg.HeatmapEnabled = *req.HeatmapEnabled
		}
		if req.SampleRate != nil {
			cfg.SampleRate = *req.SampleRate
		}
		if req.HeatmapSampleRate != nil {
			cfg.HeatmapSampleRate = *req.HeatmapSampleRate
		}
		if req.MaskLevel != nil {
			cfg.MaskLevel = *req.MaskLevel
		}
		if req.MaxDuration != nil {
			cfg.MaxDuration = *req.MaxDuration
		}
		if req.BlockSelector != nil {
			cfg.BlockSelector = *req.BlockSelector
		}

		updated, err := svc.UpdateWebsiteRecorderConfig(r.Context(), p, websiteID, enabled, cfg)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toRecorderConfigDTO(updated))
	}))

	// Session Replays
	mux.HandleFunc("GET /api/websites/{websiteId}/replays", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		startPtr, endPtr, err := parseOptionalWindowPointers(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		q := r.URL.Query()
		savedOnly, err := parseOptionalBoolQuery(q.Get("savedOnly"))
		if err != nil {
			WriteError(w, err)
			return
		}

		res, err := svc.ListReplays(r.Context(), p, websiteID, domain.ReplayListQuery{
			WebsiteID: websiteID,
			StartAt:   startPtr,
			EndAt:     endPtr,
			Device:    strings.TrimSpace(q.Get("device")),
			SavedOnly: savedOnly,
			Search:    strings.TrimSpace(q.Get("search")),
			Page:      page,
			PageSize:  pageSize,
		})
		if err != nil {
			WriteError(w, err)
			return
		}
		if res.Data == nil {
			res.Data = []domain.ReplaySummary{}
		}
		WriteJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/replays/{replayId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		replayID, err := parsePathUUID(r, "replayId")
		if err != nil {
			WriteError(w, err)
			return
		}
		detail, err := svc.GetReplay(r.Context(), p, websiteID, replayID)
		if err != nil {
			WriteError(w, err)
			return
		}
		if detail.Events == nil {
			detail.Events = []json.RawMessage{}
		}
		WriteJSON(w, http.StatusOK, detail)
	}))

	mux.HandleFunc("DELETE /api/websites/{websiteId}/replays/{replayId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		replayID, err := parsePathUUID(r, "replayId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteReplay(r.Context(), p, websiteID, replayID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("POST /api/websites/{websiteId}/replays/{replayId}/save", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		replayID, err := parsePathUUID(r, "replayId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req struct {
			Name  string `json:"name"`
			Notes string `json:"notes"`
		}
		if err := decodeOptionalJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		saved, err := svc.SaveReplay(r.Context(), p, websiteID, replayID, req.Name, req.Notes)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, saved)
	}))

	mux.HandleFunc("DELETE /api/websites/{websiteId}/replays/{replayId}/save", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		replayID, err := parsePathUUID(r, "replayId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.UnsaveReplay(r.Context(), p, websiteID, replayID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	// Heatmaps
	mux.HandleFunc("GET /api/websites/{websiteId}/heatmaps/pages", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		startAt, endAt, err := parseOptionalWindowValues(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		q := r.URL.Query()
		device := strings.TrimSpace(q.Get("device"))
		limit := 50
		if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
			n, convErr := strconv.Atoi(rawLimit)
			if convErr != nil || n < 1 {
				WriteError(w, fmt.Errorf("%w: invalid limit %q", domain.ErrValidation, rawLimit))
				return
			}
			if n > 500 {
				n = 500
			}
			limit = n
		}

		rows, err := svc.ListHeatmapPages(r.Context(), p, websiteID, startAt, endAt, device, limit)
		if err != nil {
			WriteError(w, err)
			return
		}
		if rows == nil {
			rows = []domain.HeatmapPageRow{}
		}
		WriteJSON(w, http.StatusOK, rows)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/heatmaps", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		startAt, endAt, err := parseOptionalWindowValues(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		q := r.URL.Query()
		urlPath := strings.TrimSpace(q.Get("urlPath"))
		device := strings.TrimSpace(q.Get("device"))

		summary, err := svc.GetHeatmapSummary(r.Context(), p, websiteID, urlPath, startAt, endAt, device)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, summary)
	}))

	// Error Tracking
	mux.HandleFunc("GET /api/websites/{websiteId}/errors", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		startPtr, endPtr, err := parseOptionalWindowPointers(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		q := r.URL.Query()
		res, err := svc.ListErrorIssues(r.Context(), p, websiteID, domain.ErrorListQuery{
			WebsiteID: websiteID,
			Status:    strings.TrimSpace(q.Get("status")),
			StartAt:   startPtr,
			EndAt:     endPtr,
			Search:    strings.TrimSpace(q.Get("search")),
			Page:      page,
			PageSize:  pageSize,
		})
		if err != nil {
			WriteError(w, err)
			return
		}
		if res.Data == nil {
			res.Data = []domain.ErrorIssue{}
		}
		WriteJSON(w, http.StatusOK, res)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/errors/stats", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		startAt, endAt, err := parseOptionalWindowValues(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		stats, err := svc.GetErrorStats(r.Context(), p, websiteID, startAt, endAt)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, stats)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/errors/series", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		startAt, endAt, err := parseOptionalWindowValues(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		q := r.URL.Query()
		unit := strings.TrimSpace(q.Get("unit"))
		tz := strings.TrimSpace(q.Get("timezone"))
		var issueIDPtr *uuid.UUID
		if rawIssue := strings.TrimSpace(q.Get("issueId")); rawIssue != "" {
			id, parseErr := uuid.Parse(rawIssue)
			if parseErr != nil || id == uuid.Nil {
				WriteError(w, fmt.Errorf("%w: invalid issueId", domain.ErrValidation))
				return
			}
			issueIDPtr = &id
		}

		pts, err := svc.GetErrorSeries(r.Context(), p, websiteID, issueIDPtr, startAt, endAt, tz, unit)
		if err != nil {
			WriteError(w, err)
			return
		}
		if pts == nil {
			pts = []domain.ErrorTimePoint{}
		}
		WriteJSON(w, http.StatusOK, pts)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/errors/{issueId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		issueID, err := parsePathUUID(r, "issueId")
		if err != nil {
			WriteError(w, err)
			return
		}
		issue, err := svc.GetErrorIssue(r.Context(), p, websiteID, issueID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, issue)
	}))

	mux.HandleFunc("PATCH /api/websites/{websiteId}/errors/{issueId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		issueID, err := parsePathUUID(r, "issueId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req struct {
			Status string `json:"status"`
		}
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		issue, err := svc.UpdateErrorIssueStatus(r.Context(), p, websiteID, issueID, strings.TrimSpace(req.Status))
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, issue)
	}))

	mux.HandleFunc("DELETE /api/websites/{websiteId}/errors/{issueId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		issueID, err := parsePathUUID(r, "issueId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteErrorIssue(r.Context(), p, websiteID, issueID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/errors/{issueId}/events", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		issueID, err := parsePathUUID(r, "issueId")
		if err != nil {
			WriteError(w, err)
			return
		}
		page, pageSize, err := parsePagination(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		events, total, err := svc.ListErrorEvents(r.Context(), p, websiteID, issueID, page, pageSize)
		if err != nil {
			WriteError(w, err)
			return
		}
		if events == nil {
			events = []domain.ErrorEvent{}
		}
		WriteJSON(w, http.StatusOK, pagedDataResponse[domain.ErrorEvent]{
			Data:     events,
			Count:    total,
			Page:     page,
			PageSize: pageSize,
		})
	}))
}

func parseOptionalWindowPointers(r *http.Request) (*time.Time, *time.Time, error) {
	q := r.URL.Query()
	startAtRaw := strings.TrimSpace(q.Get("startAt"))
	endAtRaw := strings.TrimSpace(q.Get("endAt"))
	startDateRaw := strings.TrimSpace(q.Get("startDate"))
	endDateRaw := strings.TrimSpace(q.Get("endDate"))
	periodRaw := strings.TrimSpace(q.Get("period"))

	if startDateRaw != "" || endDateRaw != "" || periodRaw != "" {
		tzName, loc, err := store.ParseTimezone(strings.TrimSpace(q.Get("timezone")))
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
		}
		_ = tzName
		s, e, err := parseDateRangeParams(q, loc, true)
		if err != nil {
			return nil, nil, err
		}
		return &s, &e, nil
	}

	var startPtr, endPtr *time.Time
	if startAtRaw != "" {
		t, err := parseTimestampOrEpochMS(startAtRaw)
		if err != nil {
			return nil, nil, err
		}
		startPtr = &t
	}
	if endAtRaw != "" {
		t, err := parseTimestampOrEpochMS(endAtRaw)
		if err != nil {
			return nil, nil, err
		}
		endPtr = &t
	}
	if startPtr != nil && endPtr != nil && endPtr.Before(*startPtr) {
		return nil, nil, fmt.Errorf("%w: endAt must be >= startAt", domain.ErrValidation)
	}
	return startPtr, endPtr, nil
}

func parseOptionalWindowValues(r *http.Request) (time.Time, time.Time, error) {
	startPtr, endPtr, err := parseOptionalWindowPointers(r)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	var startAt, endAt time.Time
	if startPtr != nil {
		startAt = *startPtr
	}
	if endPtr != nil {
		endAt = *endPtr
	}
	return startAt, endAt, nil
}

func parseOptionalBoolQuery(raw string) (bool, error) {
	v := strings.TrimSpace(strings.ToLower(raw))
	if v == "" {
		return false, nil
	}
	switch v {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("%w: invalid boolean query value %q", domain.ErrValidation, raw)
	}
}
