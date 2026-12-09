package service

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func normalizePagination(page, pageSize int) (limit, offset int) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 50
	} else if pageSize > 1000 {
		pageSize = 1000
	}
	return pageSize, (page - 1) * pageSize
}

func validateFilterRules(rules []domain.FilterRule, match string) error {
	if match != "" && match != "all" && match != "any" {
		return fmt.Errorf("%w: invalid match mode %q", domain.ErrValidation, match)
	}
	for _, r := range rules {
		if !isValidFilterField(r.Name) {
			return fmt.Errorf("%w: unsupported filter field %q", domain.ErrValidation, r.Name)
		}
		op := store.FilterOperator(r.Operator)
		if !store.IsValidFilterOperator(op) {
			return fmt.Errorf("%w: unsupported filter operator %q", domain.ErrValidation, r.Operator)
		}
		if r.Name == "eventType" {
			if op != store.OpEq && op != store.OpNeq {
				return fmt.Errorf("%w: unsupported operator %q for eventType", domain.ErrValidation, r.Operator)
			}
			for _, item := range memSplitCommaValues(r.Value) {
				if _, err := strconv.ParseInt(strings.TrimSpace(item), 10, 16); err != nil {
					return fmt.Errorf("%w: invalid eventType value %q", domain.ErrValidation, item)
				}
			}
			continue
		}
		switch op {
		case store.OpEq, store.OpNeq, store.OpContains, store.OpNotContains,
			store.OpStartsWith, store.OpEndsWith, store.OpSet, store.OpNotSet:
		case store.OpRegex, store.OpNotRegex:
			if r.Value == "" || len(r.Value) > memMaxRegexLength {
				return fmt.Errorf("%w: invalid regex pattern length", domain.ErrValidation)
			}
			if _, err := regexp.Compile(r.Value); err != nil {
				return fmt.Errorf("%w: invalid regex pattern: %v", domain.ErrValidation, err)
			}
		default:
			return fmt.Errorf("%w: unsupported filter operator %q for field %q", domain.ErrValidation, r.Operator, r.Name)
		}
	}
	return nil
}

func validateSessionPropertyFilters(filters []domain.PropertyFilterRule) error {
	preds := make([]store.PropertyFilterPredicate, 0, len(filters))
	for _, pf := range filters {
		if strings.TrimSpace(pf.PropertyName) == "" {
			return fmt.Errorf("%w: propertyName is required", domain.ErrValidation)
		}
		preds = append(preds, store.PropertyFilterPredicate{
			Scope:    "session",
			Key:      pf.PropertyName,
			DataType: pf.DataType,
			Operator: store.FilterOperator(pf.Operator),
			Value:    pf.Value,
		})
	}
	_, err := compilePropertyFilters(preds)
	return err
}

func validateSegmentInput(name string, params domain.SegmentParameters) (string, domain.SegmentParameters, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 {
		return "", domain.SegmentParameters{}, fmt.Errorf("%w: segment name must be 1..200 characters", domain.ErrValidation)
	}
	if len(params.Filters) == 0 && len(params.SessionPropertyFilters) == 0 {
		return "", domain.SegmentParameters{}, fmt.Errorf("%w: segment must include at least one filter rule", domain.ErrValidation)
	}
	if err := validateFilterRules(params.Filters, params.Match); err != nil {
		return "", domain.SegmentParameters{}, err
	}
	if err := validateSessionPropertyFilters(params.SessionPropertyFilters); err != nil {
		return "", domain.SegmentParameters{}, err
	}
	if params.Filters == nil {
		params.Filters = []domain.FilterRule{}
	}
	return name, params, nil
}

func (s *Service) validateCohortInput(name string, def domain.CohortDefinition) (string, domain.CohortDefinition, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 {
		return "", domain.CohortDefinition{}, fmt.Errorf("%w: cohort name must be 1..200 characters", domain.ErrValidation)
	}
	if def.Action.Type != "path" && def.Action.Type != "event" {
		return "", domain.CohortDefinition{}, fmt.Errorf("%w: cohort action type must be path or event", domain.ErrValidation)
	}
	def.Action.Value = strings.TrimSpace(def.Action.Value)
	if def.Action.Value == "" {
		return "", domain.CohortDefinition{}, fmt.Errorf("%w: cohort action value is required", domain.ErrValidation)
	}
	if _, _, ok := store.ParsePeriod(def.DateRange, s.now(), time.UTC); !ok {
		return "", domain.CohortDefinition{}, fmt.Errorf("%w: invalid cohort dateRange %q", domain.ErrValidation, def.DateRange)
	}
	if err := validateFilterRules(def.Filters, def.Match); err != nil {
		return "", domain.CohortDefinition{}, err
	}
	if def.Filters == nil {
		def.Filters = []domain.FilterRule{}
	}
	return name, def, nil
}

func validateAnnotationInput(date time.Time, title, description string) (time.Time, string, string, error) {
	title = strings.TrimSpace(title)
	if title == "" || len(title) > 500 {
		return time.Time{}, "", "", fmt.Errorf("%w: annotation title must be 1..500 characters", domain.ErrValidation)
	}
	if date.IsZero() {
		return time.Time{}, "", "", fmt.Errorf("%w: annotation date is required", domain.ErrValidation)
	}
	return date.UTC(), title, strings.TrimSpace(description), nil
}

// --- Segments ---

// ListSegments returns paginated segments for websiteID.
func (s *Service) ListSegments(ctx context.Context, p domain.Principal, websiteID uuid.UUID, search string, page, pageSize int) ([]domain.Segment, int, error) {
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return nil, 0, err
	}
	limit, offset := normalizePagination(page, pageSize)
	return s.store.ListSegments(ctx, websiteID, search, limit, offset)
}

// GetSegment retrieves a single segment scoped to websiteID.
func (s *Service) GetSegment(ctx context.Context, p domain.Principal, websiteID, segmentID uuid.UUID) (domain.Segment, error) {
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return domain.Segment{}, err
	}
	return s.store.GetSegment(ctx, websiteID, segmentID)
}

// CreateSegment validates and creates a saved segment on websiteID.
func (s *Service) CreateSegment(ctx context.Context, p domain.Principal, websiteID uuid.UUID, name string, params domain.SegmentParameters) (domain.Segment, error) {
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Segment{}, err
	}
	if !access.canWrite {
		return domain.Segment{}, domain.ErrForbidden
	}
	cleanName, cleanParams, err := validateSegmentInput(name, params)
	if err != nil {
		return domain.Segment{}, err
	}
	now := s.now()
	return s.store.CreateSegment(ctx, domain.Segment{
		ID:         uuid.New(),
		WebsiteID:  websiteID,
		Type:       "segment",
		Name:       cleanName,
		Parameters: cleanParams,
		CreatedAt:  now,
		UpdatedAt:  now,
	})
}

// UpdateSegment validates and updates an existing segment on websiteID.
func (s *Service) UpdateSegment(ctx context.Context, p domain.Principal, websiteID, segmentID uuid.UUID, name string, params domain.SegmentParameters) (domain.Segment, error) {
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Segment{}, err
	}
	if !access.canWrite {
		return domain.Segment{}, domain.ErrForbidden
	}
	cleanName, cleanParams, err := validateSegmentInput(name, params)
	if err != nil {
		return domain.Segment{}, err
	}
	return s.store.UpdateSegment(ctx, domain.Segment{
		ID:         segmentID,
		WebsiteID:  websiteID,
		Type:       "segment",
		Name:       cleanName,
		Parameters: cleanParams,
		UpdatedAt:  s.now(),
	})
}

// DeleteSegment deletes a segment on websiteID.
func (s *Service) DeleteSegment(ctx context.Context, p domain.Principal, websiteID, segmentID uuid.UUID) error {
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return err
	}
	if !access.canWrite {
		return domain.ErrForbidden
	}
	return s.store.DeleteSegment(ctx, websiteID, segmentID)
}

// --- Cohorts ---

// ListCohorts returns paginated cohorts for websiteID.
func (s *Service) ListCohorts(ctx context.Context, p domain.Principal, websiteID uuid.UUID, search string, page, pageSize int) ([]domain.Cohort, int, error) {
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return nil, 0, err
	}
	limit, offset := normalizePagination(page, pageSize)
	return s.store.ListCohorts(ctx, websiteID, search, limit, offset)
}

// GetCohort retrieves a single cohort scoped to websiteID.
func (s *Service) GetCohort(ctx context.Context, p domain.Principal, websiteID, cohortID uuid.UUID) (domain.Cohort, error) {
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return domain.Cohort{}, err
	}
	return s.store.GetCohort(ctx, websiteID, cohortID)
}

// CreateCohort validates and creates a saved cohort on websiteID.
func (s *Service) CreateCohort(ctx context.Context, p domain.Principal, websiteID uuid.UUID, name string, def domain.CohortDefinition) (domain.Cohort, error) {
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Cohort{}, err
	}
	if !access.canWrite {
		return domain.Cohort{}, domain.ErrForbidden
	}
	cleanName, cleanDef, err := s.validateCohortInput(name, def)
	if err != nil {
		return domain.Cohort{}, err
	}
	now := s.now()
	return s.store.CreateCohort(ctx, domain.Cohort{
		ID:         uuid.New(),
		WebsiteID:  websiteID,
		Type:       "cohort",
		Name:       cleanName,
		Definition: cleanDef,
		CreatedAt:  now,
		UpdatedAt:  now,
	})
}

// UpdateCohort validates and updates an existing cohort on websiteID.
func (s *Service) UpdateCohort(ctx context.Context, p domain.Principal, websiteID, cohortID uuid.UUID, name string, def domain.CohortDefinition) (domain.Cohort, error) {
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Cohort{}, err
	}
	if !access.canWrite {
		return domain.Cohort{}, domain.ErrForbidden
	}
	cleanName, cleanDef, err := s.validateCohortInput(name, def)
	if err != nil {
		return domain.Cohort{}, err
	}
	return s.store.UpdateCohort(ctx, domain.Cohort{
		ID:         cohortID,
		WebsiteID:  websiteID,
		Type:       "cohort",
		Name:       cleanName,
		Definition: cleanDef,
		UpdatedAt:  s.now(),
	})
}

// DeleteCohort deletes a cohort on websiteID.
func (s *Service) DeleteCohort(ctx context.Context, p domain.Principal, websiteID, cohortID uuid.UUID) error {
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return err
	}
	if !access.canWrite {
		return domain.ErrForbidden
	}
	return s.store.DeleteCohort(ctx, websiteID, cohortID)
}

// --- Annotations ---

// ListAnnotations returns paginated annotations for websiteID within optional date bounds.
func (s *Service) ListAnnotations(ctx context.Context, p domain.Principal, websiteID uuid.UUID, startAt, endAt *time.Time, search string, page, pageSize int) ([]domain.Annotation, int, error) {
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return nil, 0, err
	}
	limit, offset := normalizePagination(page, pageSize)
	return s.store.ListAnnotations(ctx, websiteID, startAt, endAt, search, limit, offset)
}

// GetAnnotation retrieves a single annotation scoped to websiteID.
func (s *Service) GetAnnotation(ctx context.Context, p domain.Principal, websiteID, annotationID uuid.UUID) (domain.Annotation, error) {
	if _, err := s.resolveWebsiteAccess(ctx, p, websiteID); err != nil {
		return domain.Annotation{}, err
	}
	return s.store.GetAnnotation(ctx, websiteID, annotationID)
}

// CreateAnnotation validates and creates an annotation on websiteID.
func (s *Service) CreateAnnotation(ctx context.Context, p domain.Principal, websiteID uuid.UUID, date time.Time, allDay bool, title, description string) (domain.Annotation, error) {
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Annotation{}, err
	}
	if !access.canWrite {
		return domain.Annotation{}, domain.ErrForbidden
	}
	cleanDate, cleanTitle, cleanDesc, err := validateAnnotationInput(date, title, description)
	if err != nil {
		return domain.Annotation{}, err
	}
	now := s.now()
	uid := p.User.ID
	return s.store.CreateAnnotation(ctx, domain.Annotation{
		ID:          uuid.New(),
		WebsiteID:   websiteID,
		UserID:      &uid,
		Title:       cleanTitle,
		Description: cleanDesc,
		EventDate:   cleanDate,
		AllDay:      allDay,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
}

// UpdateAnnotation validates and updates an existing annotation on websiteID.
func (s *Service) UpdateAnnotation(ctx context.Context, p domain.Principal, websiteID, annotationID uuid.UUID, date time.Time, allDay bool, title, description string) (domain.Annotation, error) {
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return domain.Annotation{}, err
	}
	if !access.canWrite {
		return domain.Annotation{}, domain.ErrForbidden
	}
	cleanDate, cleanTitle, cleanDesc, err := validateAnnotationInput(date, title, description)
	if err != nil {
		return domain.Annotation{}, err
	}
	return s.store.UpdateAnnotation(ctx, domain.Annotation{
		ID:          annotationID,
		WebsiteID:   websiteID,
		Title:       cleanTitle,
		Description: cleanDesc,
		EventDate:   cleanDate,
		AllDay:      allDay,
		UpdatedAt:   s.now(),
	})
}

// DeleteAnnotation deletes an annotation on websiteID.
func (s *Service) DeleteAnnotation(ctx context.Context, p domain.Principal, websiteID, annotationID uuid.UUID) error {
	access, err := s.resolveWebsiteAccess(ctx, p, websiteID)
	if err != nil {
		return err
	}
	if !access.canWrite {
		return domain.ErrForbidden
	}
	return s.store.DeleteAnnotation(ctx, websiteID, annotationID)
}
