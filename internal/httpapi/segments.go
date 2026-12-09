package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
	"github.com/google/uuid"
)

type pagedListResponse[T any] struct {
	Data     []T    `json:"data"`
	Count    int    `json:"count"`
	Page     int    `json:"page"`
	PageSize int    `json:"pageSize"`
	OrderBy  string `json:"orderBy"`
	Search   string `json:"search"`
}

type segmentOrCohortRequest struct {
	Type       string          `json:"type"`
	Name       *string         `json:"name"`
	Parameters json.RawMessage `json:"parameters"`
	Definition json.RawMessage `json:"definition"`
}

type annotationRequest struct {
	Title       *string         `json:"title"`
	Note        *string         `json:"note"`
	Description *string         `json:"description"`
	Date        json.RawMessage `json:"date"`
	AllDay      *bool           `json:"allDay"`
}

type annotationDTO struct {
	ID          uuid.UUID  `json:"id"`
	WebsiteID   uuid.UUID  `json:"websiteId"`
	UserID      *uuid.UUID `json:"userId,omitempty"`
	Date        time.Time  `json:"date"`
	AllDay      bool       `json:"allDay"`
	Note        string     `json:"note"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

func toAnnotationDTO(a domain.Annotation) annotationDTO {
	return annotationDTO{
		ID:          a.ID,
		WebsiteID:   a.WebsiteID,
		UserID:      a.UserID,
		Date:        a.EventDate,
		AllDay:      a.AllDay,
		Note:        a.Title,
		Title:       a.Title,
		Description: a.Description,
		CreatedAt:   a.CreatedAt,
		UpdatedAt:   a.UpdatedAt,
	}
}

func registerSegmentRoutes(mux *http.ServeMux, auth func(authedHandler) http.HandlerFunc, svc *service.Service) {
	// Unified Umami v3.5 segments & cohorts endpoints
	mux.HandleFunc("GET /api/websites/{websiteId}/segments", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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
		itemType := strings.TrimSpace(q.Get("type"))

		switch itemType {
		case "cohort":
			cohorts, total, err := svc.ListCohorts(r.Context(), p, websiteID, search, page, pageSize)
			if err != nil {
				WriteError(w, err)
				return
			}
			if cohorts == nil {
				cohorts = []domain.Cohort{}
			}
			WriteJSON(w, http.StatusOK, pagedListResponse[domain.Cohort]{
				Data:     cohorts,
				Count:    total,
				Page:     page,
				PageSize: pageSize,
				OrderBy:  orderBy,
				Search:   search,
			})
		case "", "segment":
			segments, total, err := svc.ListSegments(r.Context(), p, websiteID, search, page, pageSize)
			if err != nil {
				WriteError(w, err)
				return
			}
			if segments == nil {
				segments = []domain.Segment{}
			}
			WriteJSON(w, http.StatusOK, pagedListResponse[domain.Segment]{
				Data:     segments,
				Count:    total,
				Page:     page,
				PageSize: pageSize,
				OrderBy:  orderBy,
				Search:   search,
			})
		default:
			WriteError(w, fmt.Errorf("%w: invalid segment type %q", domain.ErrValidation, itemType))
		}
	}))

	mux.HandleFunc("POST /api/websites/{websiteId}/segments", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req segmentOrCohortRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		itemType := strings.TrimSpace(req.Type)
		if itemType == "" {
			itemType = "segment"
		}
		name := pickOptString(req.Name, "")

		switch itemType {
		case "segment":
			var params domain.SegmentParameters
			if isJSONPresent(req.Parameters) {
				if err := decodeRawJSON(req.Parameters, &params); err != nil {
					WriteError(w, err)
					return
				}
			}
			created, err := svc.CreateSegment(r.Context(), p, websiteID, name, params)
			if err != nil {
				WriteError(w, err)
				return
			}
			WriteJSON(w, http.StatusCreated, created)
		case "cohort":
			def, err := decodeCohortDefinitionPayload(req.Definition, req.Parameters)
			if err != nil {
				WriteError(w, err)
				return
			}
			created, err := svc.CreateCohort(r.Context(), p, websiteID, name, def)
			if err != nil {
				WriteError(w, err)
				return
			}
			WriteJSON(w, http.StatusCreated, created)
		default:
			WriteError(w, fmt.Errorf("%w: invalid segment type %q", domain.ErrValidation, itemType))
		}
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/segments/{segmentId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		segmentID, err := parsePathUUID(r, "segmentId")
		if err != nil {
			WriteError(w, err)
			return
		}
		seg, err := svc.GetSegment(r.Context(), p, websiteID, segmentID)
		if err == nil {
			WriteJSON(w, http.StatusOK, seg)
			return
		}
		if !errors.Is(err, domain.ErrNotFound) {
			WriteError(w, err)
			return
		}
		coh, err := svc.GetCohort(r.Context(), p, websiteID, segmentID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, coh)
	}))

	updateUnifiedSegment := auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		segmentID, err := parsePathUUID(r, "segmentId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req segmentOrCohortRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		itemType := strings.TrimSpace(req.Type)
		switch itemType {
		case "segment":
			updateSegmentHandler(w, r, svc, p, websiteID, segmentID, req)
		case "cohort":
			updateCohortHandler(w, r, svc, p, websiteID, segmentID, req)
		case "":
			curSeg, err := svc.GetSegment(r.Context(), p, websiteID, segmentID)
			if err == nil {
				applySegmentUpdate(w, r, svc, p, websiteID, segmentID, curSeg, req)
				return
			}
			if !errors.Is(err, domain.ErrNotFound) {
				WriteError(w, err)
				return
			}
			curCoh, err := svc.GetCohort(r.Context(), p, websiteID, segmentID)
			if err != nil {
				WriteError(w, err)
				return
			}
			applyCohortUpdate(w, r, svc, p, websiteID, segmentID, curCoh, req)
		default:
			WriteError(w, fmt.Errorf("%w: invalid segment type %q", domain.ErrValidation, itemType))
		}
	})
	mux.HandleFunc("POST /api/websites/{websiteId}/segments/{segmentId}", updateUnifiedSegment)
	mux.HandleFunc("PATCH /api/websites/{websiteId}/segments/{segmentId}", updateUnifiedSegment)

	mux.HandleFunc("DELETE /api/websites/{websiteId}/segments/{segmentId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		segmentID, err := parsePathUUID(r, "segmentId")
		if err != nil {
			WriteError(w, err)
			return
		}
		err = svc.DeleteSegment(r.Context(), p, websiteID, segmentID)
		if errors.Is(err, domain.ErrNotFound) {
			err = svc.DeleteCohort(r.Context(), p, websiteID, segmentID)
		}
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	// Dedicated REST cohort routes
	mux.HandleFunc("GET /api/websites/{websiteId}/cohorts", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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

		cohorts, total, err := svc.ListCohorts(r.Context(), p, websiteID, search, page, pageSize)
		if err != nil {
			WriteError(w, err)
			return
		}
		if cohorts == nil {
			cohorts = []domain.Cohort{}
		}
		WriteJSON(w, http.StatusOK, pagedListResponse[domain.Cohort]{
			Data:     cohorts,
			Count:    total,
			Page:     page,
			PageSize: pageSize,
			OrderBy:  orderBy,
			Search:   search,
		})
	}))

	mux.HandleFunc("POST /api/websites/{websiteId}/cohorts", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req segmentOrCohortRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		def, err := decodeCohortDefinitionPayload(req.Definition, req.Parameters)
		if err != nil {
			WriteError(w, err)
			return
		}
		created, err := svc.CreateCohort(r.Context(), p, websiteID, pickOptString(req.Name, ""), def)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, created)
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/cohorts/{cohortId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		cohortID, err := parsePathUUID(r, "cohortId")
		if err != nil {
			WriteError(w, err)
			return
		}
		coh, err := svc.GetCohort(r.Context(), p, websiteID, cohortID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, coh)
	}))

	updateCohort := auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		cohortID, err := parsePathUUID(r, "cohortId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req segmentOrCohortRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		updateCohortHandler(w, r, svc, p, websiteID, cohortID, req)
	})
	mux.HandleFunc("POST /api/websites/{websiteId}/cohorts/{cohortId}", updateCohort)
	mux.HandleFunc("PATCH /api/websites/{websiteId}/cohorts/{cohortId}", updateCohort)

	mux.HandleFunc("DELETE /api/websites/{websiteId}/cohorts/{cohortId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		cohortID, err := parsePathUUID(r, "cohortId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteCohort(r.Context(), p, websiteID, cohortID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	// Annotations routes
	mux.HandleFunc("GET /api/websites/{websiteId}/annotations", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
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

		startAt, endAt, err := parseOptionalAnnotationBounds(q.Get("startAt"), q.Get("endAt"))
		if err != nil {
			WriteError(w, err)
			return
		}

		items, total, err := svc.ListAnnotations(r.Context(), p, websiteID, startAt, endAt, search, page, pageSize)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, pagedListResponse[annotationDTO]{
			Data:     mapSlice(items, toAnnotationDTO),
			Count:    total,
			Page:     page,
			PageSize: pageSize,
			OrderBy:  orderBy,
			Search:   search,
		})
	}))

	mux.HandleFunc("POST /api/websites/{websiteId}/annotations", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req annotationRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		eventDate, err := parseFlexAnnotationDate(req.Date)
		if err != nil {
			WriteError(w, err)
			return
		}
		title := resolveAnnotationTitle(req.Title, req.Note, "")
		allDay := pickOptBool(req.AllDay, true)
		description := pickOptString(req.Description, "")

		created, err := svc.CreateAnnotation(r.Context(), p, websiteID, eventDate, allDay, title, description)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusCreated, toAnnotationDTO(created))
	}))

	mux.HandleFunc("GET /api/websites/{websiteId}/annotations/{annotationId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		annotationID, err := parsePathUUID(r, "annotationId")
		if err != nil {
			WriteError(w, err)
			return
		}
		ann, err := svc.GetAnnotation(r.Context(), p, websiteID, annotationID)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toAnnotationDTO(ann))
	}))

	updateAnnotation := auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		annotationID, err := parsePathUUID(r, "annotationId")
		if err != nil {
			WriteError(w, err)
			return
		}
		var req annotationRequest
		if err := decodeJSON(r, &req); err != nil {
			WriteError(w, err)
			return
		}
		cur, err := svc.GetAnnotation(r.Context(), p, websiteID, annotationID)
		if err != nil {
			WriteError(w, err)
			return
		}

		eventDate := cur.EventDate
		if isJSONPresent(req.Date) {
			parsed, err := parseFlexAnnotationDate(req.Date)
			if err != nil {
				WriteError(w, err)
				return
			}
			eventDate = parsed
		}
		title := resolveAnnotationTitle(req.Title, req.Note, cur.Title)
		allDay := pickOptBool(req.AllDay, cur.AllDay)
		description := pickOptString(req.Description, cur.Description)

		updated, err := svc.UpdateAnnotation(r.Context(), p, websiteID, annotationID, eventDate, allDay, title, description)
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, toAnnotationDTO(updated))
	})
	mux.HandleFunc("POST /api/websites/{websiteId}/annotations/{annotationId}", updateAnnotation)
	mux.HandleFunc("PATCH /api/websites/{websiteId}/annotations/{annotationId}", updateAnnotation)

	mux.HandleFunc("DELETE /api/websites/{websiteId}/annotations/{annotationId}", auth(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		websiteID, err := parsePathUUID(r, "websiteId")
		if err != nil {
			WriteError(w, err)
			return
		}
		annotationID, err := parsePathUUID(r, "annotationId")
		if err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.DeleteAnnotation(r.Context(), p, websiteID, annotationID); err != nil {
			WriteError(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))
}

func updateSegmentHandler(
	w http.ResponseWriter,
	r *http.Request,
	svc *service.Service,
	p domain.Principal,
	websiteID, segmentID uuid.UUID,
	req segmentOrCohortRequest,
) {
	cur, err := svc.GetSegment(r.Context(), p, websiteID, segmentID)
	if err != nil {
		WriteError(w, err)
		return
	}
	applySegmentUpdate(w, r, svc, p, websiteID, segmentID, cur, req)
}

func applySegmentUpdate(
	w http.ResponseWriter,
	r *http.Request,
	svc *service.Service,
	p domain.Principal,
	websiteID, segmentID uuid.UUID,
	cur domain.Segment,
	req segmentOrCohortRequest,
) {
	name := pickOptString(req.Name, cur.Name)
	params := cur.Parameters
	if isJSONPresent(req.Parameters) {
		if err := decodeRawJSON(req.Parameters, &params); err != nil {
			WriteError(w, err)
			return
		}
	}
	updated, err := svc.UpdateSegment(r.Context(), p, websiteID, segmentID, name, params)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, updated)
}

func updateCohortHandler(
	w http.ResponseWriter,
	r *http.Request,
	svc *service.Service,
	p domain.Principal,
	websiteID, cohortID uuid.UUID,
	req segmentOrCohortRequest,
) {
	cur, err := svc.GetCohort(r.Context(), p, websiteID, cohortID)
	if err != nil {
		WriteError(w, err)
		return
	}
	applyCohortUpdate(w, r, svc, p, websiteID, cohortID, cur, req)
}

func applyCohortUpdate(
	w http.ResponseWriter,
	r *http.Request,
	svc *service.Service,
	p domain.Principal,
	websiteID, cohortID uuid.UUID,
	cur domain.Cohort,
	req segmentOrCohortRequest,
) {
	name := pickOptString(req.Name, cur.Name)
	def := cur.Definition
	if isJSONPresent(req.Definition) || isJSONPresent(req.Parameters) {
		decoded, err := decodeCohortDefinitionPayload(req.Definition, req.Parameters)
		if err != nil {
			WriteError(w, err)
			return
		}
		def = decoded
	}
	updated, err := svc.UpdateCohort(r.Context(), p, websiteID, cohortID, name, def)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, updated)
}

func decodeCohortDefinitionPayload(definition, parameters json.RawMessage) (domain.CohortDefinition, error) {
	var def domain.CohortDefinition
	switch {
	case isJSONPresent(definition):
		if err := decodeRawJSON(definition, &def); err != nil {
			return domain.CohortDefinition{}, err
		}
	case isJSONPresent(parameters):
		if err := decodeRawJSON(parameters, &def); err != nil {
			return domain.CohortDefinition{}, err
		}
	}
	return def, nil
}

func isJSONPresent(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func decodeRawJSON(raw json.RawMessage, dst any) error {
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("%w: invalid JSON payload", domain.ErrValidation)
	}
	return nil
}

func resolveAnnotationTitle(title, note *string, fallback string) string {
	if title != nil {
		if trimmed := strings.TrimSpace(*title); trimmed != "" {
			return *title
		}
		if note == nil {
			return *title
		}
	}
	if note != nil {
		return *note
	}
	return fallback
}

func parseFlexAnnotationDate(raw json.RawMessage) (time.Time, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return time.Time{}, fmt.Errorf("%w: date is required", domain.ErrValidation)
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return time.Time{}, fmt.Errorf("%w: invalid date string", domain.ErrValidation)
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return time.Time{}, fmt.Errorf("%w: date is required", domain.ErrValidation)
		}
		if t, err := parseTimestampOrEpochMS(s); err == nil {
			return t, nil
		}
		if t, err := time.Parse("2006-01-02", s); err == nil {
			return t.UTC(), nil
		}
		return time.Time{}, fmt.Errorf("%w: invalid date %q", domain.ErrValidation, s)
	}

	var ms int64
	if err := json.Unmarshal(trimmed, &ms); err != nil {
		return time.Time{}, fmt.Errorf("%w: invalid epoch ms date", domain.ErrValidation)
	}
	return time.UnixMilli(ms).UTC(), nil
}

func parseOptionalAnnotationBounds(startRaw, endRaw string) (*time.Time, *time.Time, error) {
	var startPtr, endPtr *time.Time
	if raw := strings.TrimSpace(startRaw); raw != "" {
		t, err := parseTimestampOrEpochMS(raw)
		if err != nil {
			return nil, nil, err
		}
		startPtr = &t
	}
	if raw := strings.TrimSpace(endRaw); raw != "" {
		t, err := parseTimestampOrEpochMS(raw)
		if err != nil {
			return nil, nil, err
		}
		endPtr = &t
	}
	if startPtr != nil && endPtr != nil && endPtr.Before(*startPtr) {
		return nil, nil, fmt.Errorf("%w: endAt must not be before startAt", domain.ErrValidation)
	}
	return startPtr, endPtr, nil
}
