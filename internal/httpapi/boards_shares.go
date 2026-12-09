package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/ratelimit"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type boardRequest struct {
	Type        *string         `json:"type"`
	Name        *string         `json:"name"`
	Description *string         `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	TeamID      *uuid.UUID      `json:"teamId"`
}

type shareRequest struct {
	Slug       *string         `json:"slug"`
	Name       *string         `json:"name"`
	EntityType *string         `json:"entityType"`
	EntityID   *uuid.UUID      `json:"entityId"`
	WebsiteID  *uuid.UUID      `json:"websiteId"`
	LinkID     *uuid.UUID      `json:"linkId"`
	PixelID    *uuid.UUID      `json:"pixelId"`
	BoardID    *uuid.UUID      `json:"boardId"`
	Parameters json.RawMessage `json:"parameters"`
}

func registerBoardShareRoutes(mux *http.ServeMux, noStoreAuth func(authedHandler) http.HandlerFunc, svc *service.Service, cfg config.Config) {
	limiter := ratelimit.NewIPLimiter(2, 120)
	extractIP := newClientIPExtractor(cfg)

	// Boards CRUD & clone
	mux.HandleFunc("GET /api/boards", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		boards, err := svc.ListAccessibleBoards(r.Context(), p)
		if err != nil {
			WriteError(w, err)
			return
		}
		if boards == nil {
			boards = []domain.AccessibleBoard{}
		}
		WriteJSON(w, http.StatusOK, boards)
	}))

	mux.HandleFunc("POST /api/boards", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		var req boardRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		boardType := strings.TrimSpace(pickOptString(req.Type, domain.BoardTypeMixed))
		if boardType == "" {
			boardType = domain.BoardTypeMixed
		}
		var params domain.BoardParameters
		if isJSONPresent(req.Parameters) {
			if err := decodeRawJSON(req.Parameters, &params); err != nil {
				WriteError(w, err)
				return
			}
		}
		created, err := svc.CreateBoard(
			r.Context(),
			p,
			boardType,
			pickOptString(req.Name, ""),
			pickOptString(req.Description, ""),
			params,
			req.TeamID,
		)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, created)
	}))

	mux.HandleFunc("GET /api/boards/{boardId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		boardID, err := parsePathUUID(r, "boardId")
		if err != nil {
			WriteError(w, err)
			return
		}
		board, err := svc.GetBoard(r.Context(), p, boardID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, board)
	}))

	updateBoard := noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		boardID, err := parsePathUUID(r, "boardId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req boardRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		if req.TeamID != nil {
			WriteError(w, fmt.Errorf("%w: teamId cannot be changed on update", domain.ErrValidation))
			return
		}
		cur, err := svc.GetBoard(r.Context(), p, boardID)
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
		updated, err := svc.UpdateBoard(
			r.Context(),
			p,
			boardID,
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
	mux.HandleFunc("POST /api/boards/{boardId}", updateBoard)
	mux.HandleFunc("PATCH /api/boards/{boardId}", updateBoard)

	mux.HandleFunc("DELETE /api/boards/{boardId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		boardID, err := parsePathUUID(r, "boardId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteBoard(r.Context(), p, boardID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("POST /api/boards/{boardId}/clone", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		boardID, err := parsePathUUID(r, "boardId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req struct {
			Name        *string         `json:"name"`
			Description *string         `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
			TeamID      *uuid.UUID      `json:"teamId"`
		}
		if err := decodeOptionalJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		var paramsPtr *domain.BoardParameters
		if isJSONPresent(req.Parameters) {
			var params domain.BoardParameters
			if err := decodeRawJSON(req.Parameters, &params); err != nil {
				WriteError(w, err)
				return
			}
			paramsPtr = &params
		}
		cloned, err := svc.CloneBoard(
			r.Context(),
			p,
			boardID,
			pickOptString(req.Name, ""),
			pickOptString(req.Description, ""),
			paramsPtr,
			req.TeamID,
		)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, cloned)
	}))

	mux.HandleFunc("GET /api/teams/{teamId}/boards", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		teamID, err := parsePathUUID(r, "teamId")
		if err != nil {
			WriteError(w, err)
			return
		}
		boards, err := svc.ListTeamBoards(r.Context(), p, teamID)
		if err != nil {
			WriteError(w, err)
			return
		}
		if boards == nil {
			boards = []domain.Board{}
		}
		WriteJSON(w, http.StatusOK, boards)
	}))

	// Home Dashboard
	mux.HandleFunc("GET /api/dashboard", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		startAt, endAt, err := parseDashboardDateRange(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		board, summary, err := svc.GetDashboard(r.Context(), p, startAt, endAt)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, struct {
			Board   *domain.Board           `json:"board,omitempty"`
			Summary domain.DashboardSummary `json:"summary"`
		}{
			Board:   board,
			Summary: summary,
		})
	}))

	mux.HandleFunc("POST /api/dashboard", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		var req boardRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		var params domain.BoardParameters
		if isJSONPresent(req.Parameters) {
			if err := decodeRawJSON(req.Parameters, &params); err != nil {
				WriteError(w, err)
				return
			}
		}
		board, err := svc.SaveDashboard(
			r.Context(),
			p,
			pickOptString(req.Name, "Dashboard"),
			pickOptString(req.Description, ""),
			params,
		)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, board)
	}))

	// Authenticated Shares CRUD (rejects unauthenticated requests and share tokens).
	mux.HandleFunc("POST /api/share", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		var req shareRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		entityType, entityID, err := resolveShareTargetFromRequest(req)
		if err != nil {
			WriteError(w, err)
			return
		}
		var params domain.ShareParameters
		if isJSONPresent(req.Parameters) {
			if err := decodeRawJSON(req.Parameters, &params); err != nil {
				WriteError(w, err)
				return
			}
		}
		created, err := svc.CreateShare(
			r.Context(),
			p,
			entityType,
			entityID,
			pickOptString(req.Name, ""),
			pickOptString(req.Slug, ""),
			params,
		)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, created)
	}))

	getShareByID := noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		shareID, err := uuid.Parse(strings.TrimSpace(r.PathValue("seg2")))
		if err != nil {
			WriteError(w, fmt.Errorf("%w: invalid shareId", domain.ErrValidation))
			return
		}
		share, err := svc.GetShare(r.Context(), p, shareID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, share)
	})

	updateShare := noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		shareID, err := parsePathUUID(r, "shareId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req shareRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		cur, err := svc.GetShare(r.Context(), p, shareID)
		if err != nil {
			WriteError(w, err)
			return
		}
		params := cur.Parameters
		if isJSONPresent(req.Parameters) {
			var patch struct {
				AllowFilter *bool           `json:"allowFilter"`
				Theme       *string         `json:"theme"`
				Sections    json.RawMessage `json:"sections"`
			}
			dec := json.NewDecoder(bytes.NewReader(req.Parameters))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&patch); err != nil {
				WriteError(w, fmt.Errorf("%w: invalid JSON payload", domain.ErrValidation))
				return
			}
			var trailing any
			if err := dec.Decode(&trailing); err != io.EOF {
				WriteError(w, fmt.Errorf("%w: invalid JSON payload", domain.ErrValidation))
				return
			}
			if patch.AllowFilter != nil {
				params.AllowFilter = patch.AllowFilter
			}
			if patch.Theme != nil {
				params.Theme = *patch.Theme
			}
			if len(patch.Sections) > 0 {
				trimmed := bytes.TrimSpace(patch.Sections)
				if bytes.Equal(trimmed, []byte("null")) {
					params.Sections = nil
				} else {
					sections := map[string]bool{}
					if err := json.Unmarshal(trimmed, &sections); err != nil {
						WriteError(w, fmt.Errorf("%w: invalid share sections", domain.ErrValidation))
						return
					}
					params.Sections = sections
				}
			}
		}
		updated, err := svc.UpdateShare(
			r.Context(),
			p,
			shareID,
			pickOptString(req.Name, cur.Name),
			pickOptString(req.Slug, cur.Slug),
			params,
		)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, updated)
	})
	mux.HandleFunc("POST /api/share/id/{shareId}", updateShare)
	mux.HandleFunc("PATCH /api/share/id/{shareId}", updateShare)

	mux.HandleFunc("DELETE /api/share/id/{shareId}", noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		shareID, err := parsePathUUID(r, "shareId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteShare(r.Context(), p, shareID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	registerEntityShareRoutes(mux, noStoreAuth, svc, "websites", "websiteId", domain.ShareEntityWebsite)
	registerEntityShareRoutes(mux, noStoreAuth, svc, "links", "linkId", domain.ShareEntityLink)
	registerEntityShareRoutes(mux, noStoreAuth, svc, "pixels", "pixelId", domain.ShareEntityPixel)
	registerEntityShareRoutes(mux, noStoreAuth, svc, "boards", "boardId", domain.ShareEntityBoard)

	// Unauthenticated public share API routes (Cache-Control: no-store, never set cookies).
	mux.HandleFunc("GET /api/share/{slug}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		w.Header().Set("Cache-Control", "no-store")
		if allowed, retryAfter := limiter.Allow(extractIP(r)); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			WriteError(w, domain.ErrRateLimited)
			return
		}
		slug := strings.TrimSpace(r.PathValue("slug"))
		if slug == "" {
			WriteError(w, domain.ErrNotFound)
			return
		}
		share, _, token, err := svc.ResolvePublicShare(r.Context(), slug)
		if err != nil {
			WriteError(w, err)
			return
		}
		targetName, targetMeta, err := svc.GetSharedEntityName(r.Context(), share.EntityType, share.EntityID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, struct {
			Share      domain.Share `json:"share"`
			Token      string       `json:"token"`
			TargetName string       `json:"targetName"`
			TargetMeta string       `json:"targetMeta"`
		}{
			Share:      share,
			Token:      token,
			TargetName: targetName,
			TargetMeta: targetMeta,
		})
	})

	// Dispatch GET /api/share/{seg1}/{seg2} to avoid Go 1.22 ServeMux conflict
	// between /api/share/id/{shareId} and /api/share/{slug}/{stats,pageviews,metrics,daterange,board}.
	mux.HandleFunc("GET /api/share/{seg1}/{seg2}", func(w http.ResponseWriter, r *http.Request) {
		seg1 := strings.TrimSpace(r.PathValue("seg1"))
		seg2 := strings.TrimSpace(r.PathValue("seg2"))
		if seg1 == "id" {
			getShareByID(w, r)
			return
		}

		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		w.Header().Set("Cache-Control", "no-store")
		if allowed, retryAfter := limiter.Allow(extractIP(r)); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			WriteError(w, domain.ErrRateLimited)
			return
		}
		switch seg2 {
		case "board":
			tok, _, err := parsePublicShareVerifiedTarget(r, svc, seg1)
			if err != nil {
				WriteError(w, err)
				return
			}
			if tok.EntityType != domain.ShareEntityBoard {
				WriteError(w, domain.ErrNotFound)
				return
			}
			board, err := svc.GetSharedBoard(r.Context(), tok)
			if err != nil {
				WriteError(w, err)
				return
			}
			WriteJSON(w, http.StatusOK, board)
		case "stats":
			tok, targetID, f, err := parsePublicShareAnalyticsRequest(r, svc, seg1, true)
			if err != nil {
				WriteError(w, err)
				return
			}
			stats, err := svc.GetSharedStats(r.Context(), tok, targetID, f)
			if err != nil {
				WriteError(w, err)
				return
			}
			WriteJSON(w, http.StatusOK, stats)
		case "pageviews":
			tok, targetID, f, err := parsePublicShareAnalyticsRequest(r, svc, seg1, true)
			if err != nil {
				WriteError(w, err)
				return
			}
			series, err := svc.GetSharedPageviews(r.Context(), tok, targetID, f)
			if err != nil {
				WriteError(w, err)
				return
			}
			WriteJSON(w, http.StatusOK, series)
		case "metrics":
			metricType := strings.TrimSpace(r.URL.Query().Get("type"))
			if metricType == "" || (metricType != "sessions" && !store.IsValidMetricType(metricType)) {
				WriteError(w, fmt.Errorf("%w: invalid metric type %q", domain.ErrValidation, metricType))
				return
			}
			tok, targetID, f, err := parsePublicShareAnalyticsRequest(r, svc, seg1, true)
			if err != nil {
				WriteError(w, err)
				return
			}
			rows, err := svc.GetSharedMetrics(r.Context(), tok, targetID, metricType, f)
			if err != nil {
				WriteError(w, err)
				return
			}
			if rows == nil {
				rows = []domain.MetricRow{}
			}
			WriteJSON(w, http.StatusOK, rows)
		case "daterange":
			tok, targetID, err := parsePublicShareVerifiedTarget(r, svc, seg1)
			if err != nil {
				WriteError(w, err)
				return
			}
			dr, err := svc.GetSharedDateRange(r.Context(), tok, targetID)
			if err != nil {
				WriteError(w, err)
				return
			}
			WriteJSON(w, http.StatusOK, dr)
		default:
			WriteError(w, domain.ErrNotFound)
		}
	})
}

func registerEntityShareRoutes(
	mux *http.ServeMux,
	noStoreAuth func(authedHandler) http.HandlerFunc,
	svc *service.Service,
	segment string,
	paramName string,
	entityType domain.ShareEntityType,
) {
	path := fmt.Sprintf("/api/%s/{%s}/shares", segment, paramName)

	mux.HandleFunc("GET "+path, noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		entityID, err := parsePathUUID(r, paramName)
		if err != nil {
			WriteError(w, err)
			return
		}
		shares, err := svc.ListShares(r.Context(), p, entityType, entityID)
		if err != nil {
			WriteError(w, err)
			return
		}
		if shares == nil {
			shares = []domain.Share{}
		}
		WriteJSON(w, http.StatusOK, shares)
	}))

	mux.HandleFunc("POST "+path, noStoreAuth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		entityID, err := parsePathUUID(r, paramName)
		if err != nil {
			WriteError(w, err)
			return
		}
		var req shareRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		var params domain.ShareParameters
		if isJSONPresent(req.Parameters) {
			if err := decodeRawJSON(req.Parameters, &params); err != nil {
				WriteError(w, err)
				return
			}
		}
		created, err := svc.CreateShare(
			r.Context(),
			p,
			entityType,
			entityID,
			pickOptString(req.Name, ""),
			pickOptString(req.Slug, ""),
			params,
		)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, created)
	}))
}

func resolveShareTargetFromRequest(req shareRequest) (domain.ShareEntityType, uuid.UUID, error) {
	var foundType domain.ShareEntityType
	var foundID uuid.UUID
	fkCount := 0

	checkFK := func(t domain.ShareEntityType, ptr *uuid.UUID) {
		if ptr != nil {
			fkCount++
			foundType = t
			foundID = *ptr
		}
	}
	checkFK(domain.ShareEntityWebsite, req.WebsiteID)
	checkFK(domain.ShareEntityLink, req.LinkID)
	checkFK(domain.ShareEntityPixel, req.PixelID)
	checkFK(domain.ShareEntityBoard, req.BoardID)

	if fkCount > 1 {
		return "", uuid.Nil, fmt.Errorf("%w: share must target exactly one entity", domain.ErrValidation)
	}
	if fkCount == 1 {
		if foundID == uuid.Nil {
			return "", uuid.Nil, fmt.Errorf("%w: target entity id must not be nil", domain.ErrValidation)
		}
		if req.EntityType != nil && strings.TrimSpace(*req.EntityType) != "" && domain.ShareEntityType(strings.TrimSpace(*req.EntityType)) != foundType {
			return "", uuid.Nil, fmt.Errorf("%w: entityType conflicts with typed entity id", domain.ErrValidation)
		}
		if req.EntityID != nil && *req.EntityID != uuid.Nil && *req.EntityID != foundID {
			return "", uuid.Nil, fmt.Errorf("%w: entityId conflicts with typed entity id", domain.ErrValidation)
		}
		return foundType, foundID, nil
	}

	if req.EntityType == nil || req.EntityID == nil || *req.EntityID == uuid.Nil {
		return "", uuid.Nil, fmt.Errorf("%w: entityType and entityId (or typed entity id) are required", domain.ErrValidation)
	}
	et := domain.ShareEntityType(strings.TrimSpace(*req.EntityType))
	if !et.IsValid() {
		return "", uuid.Nil, fmt.Errorf("%w: invalid entityType %q", domain.ErrValidation, *req.EntityType)
	}
	return et, *req.EntityID, nil
}

func parsePublicShareVerifiedTarget(r *http.Request, svc *service.Service, slug string) (domain.ShareTokenPayload, uuid.UUID, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return domain.ShareTokenPayload{}, uuid.Nil, domain.ErrNotFound
	}
	token := extractShareToken(r)
	if token == "" {
		return domain.ShareTokenPayload{}, uuid.Nil, domain.ErrUnauthorized
	}
	var targetID uuid.UUID
	if rawTarget := strings.TrimSpace(r.URL.Query().Get("targetId")); rawTarget != "" {
		id, parseErr := uuid.Parse(rawTarget)
		if parseErr != nil {
			return domain.ShareTokenPayload{}, uuid.Nil, fmt.Errorf("%w: invalid targetId", domain.ErrValidation)
		}
		targetID = id
	}
	_, tok, err := svc.VerifyPublicShareToken(r.Context(), slug, token)
	if err != nil {
		return domain.ShareTokenPayload{}, uuid.Nil, err
	}
	return tok, targetID, nil
}

func parsePublicShareAnalyticsRequest(r *http.Request, svc *service.Service, slug string, requireDateRange bool) (domain.ShareTokenPayload, uuid.UUID, store.AnalyticsFilter, error) {
	tok, targetID, err := parsePublicShareVerifiedTarget(r, svc, slug)
	if err != nil {
		return domain.ShareTokenPayload{}, uuid.Nil, store.AnalyticsFilter{}, err
	}
	f, err := parseAnalyticsFilter(r, targetID, requireDateRange)
	if err != nil {
		return domain.ShareTokenPayload{}, uuid.Nil, store.AnalyticsFilter{}, err
	}

	if f.Offset > 10000 {
		return domain.ShareTokenPayload{}, uuid.Nil, store.AnalyticsFilter{}, fmt.Errorf("%w: offset must be <= 10000", domain.ErrValidation)
	}
	if len(f.Predicates)+len(f.PropertyFilters) > 20 {
		return domain.ShareTokenPayload{}, uuid.Nil, store.AnalyticsFilter{}, fmt.Errorf("%w: too many filter predicates", domain.ErrValidation)
	}
	for _, pred := range f.Predicates {
		if len(pred.Value) > 500 {
			return domain.ShareTokenPayload{}, uuid.Nil, store.AnalyticsFilter{}, fmt.Errorf("%w: filter value too long", domain.ErrValidation)
		}
	}
	for _, pf := range f.PropertyFilters {
		if len(pf.Value) > 500 {
			return domain.ShareTokenPayload{}, uuid.Nil, store.AnalyticsFilter{}, fmt.Errorf("%w: property filter value too long", domain.ErrValidation)
		}
	}
	if f.Limit > 500 {
		f.Limit = 500
	}
	if !f.StartAt.IsZero() && !f.EndAt.IsZero() && f.EndAt.Sub(f.StartAt) > 366*24*time.Hour {
		f.StartAt = f.EndAt.Add(-366 * 24 * time.Hour)
	}

	for _, pred := range f.Predicates {
		switch pred.Field {
		case "distinctId":
			if tok.EntityType == domain.ShareEntityBoard || !service.IsSharedSectionAllowed(tok, "sessions") {
				return domain.ShareTokenPayload{}, uuid.Nil, store.AnalyticsFilter{}, domain.ErrForbidden
			}
		case "utmSource", "utmMedium", "utmCampaign", "utmContent", "utmTerm":
			if !service.IsSharedSectionAllowed(tok, "utm") {
				return domain.ShareTokenPayload{}, uuid.Nil, store.AnalyticsFilter{}, domain.ErrForbidden
			}
		case "event", "eventName":
			if !service.IsSharedSectionAllowed(tok, "events") {
				return domain.ShareTokenPayload{}, uuid.Nil, store.AnalyticsFilter{}, domain.ErrForbidden
			}
		}
	}
	if f.Compare != "" && !service.IsSharedSectionAllowed(tok, "compare") {
		return domain.ShareTokenPayload{}, uuid.Nil, store.AnalyticsFilter{}, domain.ErrForbidden
	}
	return tok, targetID, f, nil
}

func extractShareToken(r *http.Request) string {
	if tok := strings.TrimSpace(r.Header.Get("x-fathom-share-token")); tok != "" {
		return tok
	}
	return strings.TrimSpace(r.URL.Query().Get("token"))
}

func parseDashboardDateRange(r *http.Request) (time.Time, time.Time, error) {
	q := r.URL.Query()
	tzRaw := strings.TrimSpace(q.Get("timezone"))
	if len(tzRaw) > 64 {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: timezone too long", domain.ErrValidation)
	}
	_, loc, err := store.ParseTimezone(tzRaw)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	return parseDateRangeParams(q, loc, false)
}

func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("%w: invalid JSON body", domain.ErrValidation)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%w: unexpected trailing JSON data", domain.ErrValidation)
	}
	return nil
}
