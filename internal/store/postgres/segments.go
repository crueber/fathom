package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

const defaultListLimit = 50
const maxListLimit = 1000

func normalizeListPagination(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = defaultListLimit
	} else if limit > maxListLimit {
		limit = maxListLimit
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

func normalizeSegmentParams(p domain.SegmentParameters) domain.SegmentParameters {
	if p.Filters == nil {
		p.Filters = []domain.FilterRule{}
	}
	return p
}

func normalizeCohortDef(d domain.CohortDefinition) domain.CohortDefinition {
	if d.Filters == nil {
		d.Filters = []domain.FilterRule{}
	}
	return d
}

// ListSegments returns paginated segments for websiteID and total matching count.
func (s *Store) ListSegments(ctx context.Context, websiteID uuid.UUID, search string, limit, offset int) ([]domain.Segment, int, error) {
	limit, offset = normalizeListPagination(limit, offset)

	var ab argBuilder
	wPh := ab.add(websiteID)
	where := "WHERE website_id = " + wPh
	if strings.TrimSpace(search) != "" {
		sPh := ab.add("%" + escapeLike(strings.TrimSpace(search)) + "%")
		where += fmt.Sprintf(` AND name ILIKE %s ESCAPE '\'`, sPh)
	}

	var total int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM segments `+where, ab.args...).Scan(&total); err != nil {
		return nil, 0, mapPGError(err)
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT segment_id, website_id, name, filters, created_at, updated_at
		FROM segments
		%s
		ORDER BY created_at DESC, name ASC
		LIMIT %s OFFSET %s
	`, where, limPh, offPh), ab.args...)
	if err != nil {
		return nil, 0, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.Segment{}
	for rows.Next() {
		var seg domain.Segment
		var rawParams []byte
		if err := rows.Scan(&seg.ID, &seg.WebsiteID, &seg.Name, &rawParams, &seg.CreatedAt, &seg.UpdatedAt); err != nil {
			return nil, 0, err
		}
		seg.Type = "segment"
		if len(rawParams) > 0 {
			if err := json.Unmarshal(rawParams, &seg.Parameters); err != nil {
				return nil, 0, fmt.Errorf("unmarshal segment parameters: %w", err)
			}
		}
		seg.Parameters = normalizeSegmentParams(seg.Parameters)
		out = append(out, seg)
	}
	return out, total, rows.Err()
}

// GetSegment retrieves a single segment scoped to websiteID.
func (s *Store) GetSegment(ctx context.Context, websiteID, segmentID uuid.UUID) (domain.Segment, error) {
	var seg domain.Segment
	var rawParams []byte
	err := s.pool.QueryRow(ctx, `
		SELECT segment_id, website_id, name, filters, created_at, updated_at
		FROM segments
		WHERE segment_id = $1 AND website_id = $2
	`, segmentID, websiteID).Scan(&seg.ID, &seg.WebsiteID, &seg.Name, &rawParams, &seg.CreatedAt, &seg.UpdatedAt)
	if err != nil {
		return domain.Segment{}, mapPGError(err)
	}
	seg.Type = "segment"
	if len(rawParams) > 0 {
		if err := json.Unmarshal(rawParams, &seg.Parameters); err != nil {
			return domain.Segment{}, fmt.Errorf("unmarshal segment parameters: %w", err)
		}
	}
	seg.Parameters = normalizeSegmentParams(seg.Parameters)
	return seg, nil
}

// CreateSegment inserts a new segment and returns the persisted record.
func (s *Store) CreateSegment(ctx context.Context, seg domain.Segment) (domain.Segment, error) {
	if seg.ID == uuid.Nil {
		seg.ID = uuid.New()
	}
	now := time.Now().UTC()
	if seg.CreatedAt.IsZero() {
		seg.CreatedAt = now
	}
	if seg.UpdatedAt.IsZero() {
		seg.UpdatedAt = seg.CreatedAt
	}
	seg.Type = "segment"
	seg.Parameters = normalizeSegmentParams(seg.Parameters)

	rawParams, err := json.Marshal(seg.Parameters)
	if err != nil {
		return domain.Segment{}, fmt.Errorf("marshal segment parameters: %w", err)
	}

	_, err = s.pool.Exec(ctx, `
		INSERT INTO segments (segment_id, website_id, name, filters, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, seg.ID, seg.WebsiteID, seg.Name, rawParams, seg.CreatedAt, seg.UpdatedAt)
	if err != nil {
		return domain.Segment{}, mapPGError(err)
	}
	return seg, nil
}

// UpdateSegment updates an existing segment scoped to seg.WebsiteID.
func (s *Store) UpdateSegment(ctx context.Context, seg domain.Segment) (domain.Segment, error) {
	if seg.UpdatedAt.IsZero() {
		seg.UpdatedAt = time.Now().UTC()
	}
	seg.Type = "segment"
	seg.Parameters = normalizeSegmentParams(seg.Parameters)

	rawParams, err := json.Marshal(seg.Parameters)
	if err != nil {
		return domain.Segment{}, fmt.Errorf("marshal segment parameters: %w", err)
	}

	err = s.pool.QueryRow(ctx, `
		UPDATE segments
		SET name = $3, filters = $4, updated_at = $5
		WHERE segment_id = $1 AND website_id = $2
		RETURNING created_at
	`, seg.ID, seg.WebsiteID, seg.Name, rawParams, seg.UpdatedAt).Scan(&seg.CreatedAt)
	if err != nil {
		return domain.Segment{}, mapPGError(err)
	}
	return seg, nil
}

// DeleteSegment removes a segment scoped to websiteID.
func (s *Store) DeleteSegment(ctx context.Context, websiteID, segmentID uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM segments WHERE segment_id = $1 AND website_id = $2
	`, segmentID, websiteID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// ListCohorts returns paginated cohorts for websiteID and total matching count.
func (s *Store) ListCohorts(ctx context.Context, websiteID uuid.UUID, search string, limit, offset int) ([]domain.Cohort, int, error) {
	limit, offset = normalizeListPagination(limit, offset)

	var ab argBuilder
	wPh := ab.add(websiteID)
	where := "WHERE website_id = " + wPh
	if strings.TrimSpace(search) != "" {
		sPh := ab.add("%" + escapeLike(strings.TrimSpace(search)) + "%")
		where += fmt.Sprintf(` AND name ILIKE %s ESCAPE '\'`, sPh)
	}

	var total int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM cohorts `+where, ab.args...).Scan(&total); err != nil {
		return nil, 0, mapPGError(err)
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT cohort_id, website_id, name, definition, created_at, updated_at
		FROM cohorts
		%s
		ORDER BY created_at DESC, name ASC
		LIMIT %s OFFSET %s
	`, where, limPh, offPh), ab.args...)
	if err != nil {
		return nil, 0, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.Cohort{}
	for rows.Next() {
		var coh domain.Cohort
		var rawDef []byte
		if err := rows.Scan(&coh.ID, &coh.WebsiteID, &coh.Name, &rawDef, &coh.CreatedAt, &coh.UpdatedAt); err != nil {
			return nil, 0, err
		}
		coh.Type = "cohort"
		if len(rawDef) > 0 {
			if err := json.Unmarshal(rawDef, &coh.Definition); err != nil {
				return nil, 0, fmt.Errorf("unmarshal cohort definition: %w", err)
			}
		}
		coh.Definition = normalizeCohortDef(coh.Definition)
		out = append(out, coh)
	}
	return out, total, rows.Err()
}

// GetCohort retrieves a single cohort scoped to websiteID.
func (s *Store) GetCohort(ctx context.Context, websiteID, cohortID uuid.UUID) (domain.Cohort, error) {
	var coh domain.Cohort
	var rawDef []byte
	err := s.pool.QueryRow(ctx, `
		SELECT cohort_id, website_id, name, definition, created_at, updated_at
		FROM cohorts
		WHERE cohort_id = $1 AND website_id = $2
	`, cohortID, websiteID).Scan(&coh.ID, &coh.WebsiteID, &coh.Name, &rawDef, &coh.CreatedAt, &coh.UpdatedAt)
	if err != nil {
		return domain.Cohort{}, mapPGError(err)
	}
	coh.Type = "cohort"
	if len(rawDef) > 0 {
		if err := json.Unmarshal(rawDef, &coh.Definition); err != nil {
			return domain.Cohort{}, fmt.Errorf("unmarshal cohort definition: %w", err)
		}
	}
	coh.Definition = normalizeCohortDef(coh.Definition)
	return coh, nil
}

// CreateCohort inserts a new cohort and returns the persisted record.
func (s *Store) CreateCohort(ctx context.Context, coh domain.Cohort) (domain.Cohort, error) {
	if coh.ID == uuid.Nil {
		coh.ID = uuid.New()
	}
	now := time.Now().UTC()
	if coh.CreatedAt.IsZero() {
		coh.CreatedAt = now
	}
	if coh.UpdatedAt.IsZero() {
		coh.UpdatedAt = coh.CreatedAt
	}
	coh.Type = "cohort"
	coh.Definition = normalizeCohortDef(coh.Definition)

	rawDef, err := json.Marshal(coh.Definition)
	if err != nil {
		return domain.Cohort{}, fmt.Errorf("marshal cohort definition: %w", err)
	}

	_, err = s.pool.Exec(ctx, `
		INSERT INTO cohorts (cohort_id, website_id, name, definition, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, coh.ID, coh.WebsiteID, coh.Name, rawDef, coh.CreatedAt, coh.UpdatedAt)
	if err != nil {
		return domain.Cohort{}, mapPGError(err)
	}
	return coh, nil
}

// UpdateCohort updates an existing cohort scoped to coh.WebsiteID.
func (s *Store) UpdateCohort(ctx context.Context, coh domain.Cohort) (domain.Cohort, error) {
	if coh.UpdatedAt.IsZero() {
		coh.UpdatedAt = time.Now().UTC()
	}
	coh.Type = "cohort"
	coh.Definition = normalizeCohortDef(coh.Definition)

	rawDef, err := json.Marshal(coh.Definition)
	if err != nil {
		return domain.Cohort{}, fmt.Errorf("marshal cohort definition: %w", err)
	}

	err = s.pool.QueryRow(ctx, `
		UPDATE cohorts
		SET name = $3, definition = $4, updated_at = $5
		WHERE cohort_id = $1 AND website_id = $2
		RETURNING created_at
	`, coh.ID, coh.WebsiteID, coh.Name, rawDef, coh.UpdatedAt).Scan(&coh.CreatedAt)
	if err != nil {
		return domain.Cohort{}, mapPGError(err)
	}
	return coh, nil
}

// DeleteCohort removes a cohort scoped to websiteID.
func (s *Store) DeleteCohort(ctx context.Context, websiteID, cohortID uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM cohorts WHERE cohort_id = $1 AND website_id = $2
	`, cohortID, websiteID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// ListAnnotations returns paginated annotations for websiteID within optional date bounds and search.
func (s *Store) ListAnnotations(
	ctx context.Context,
	websiteID uuid.UUID,
	startAt, endAt *time.Time,
	search string,
	limit, offset int,
) ([]domain.Annotation, int, error) {
	limit, offset = normalizeListPagination(limit, offset)

	var ab argBuilder
	wPh := ab.add(websiteID)
	where := "WHERE website_id = " + wPh
	if startAt != nil {
		sPh := ab.add(*startAt)
		where += " AND event_date >= " + sPh
	}
	if endAt != nil {
		ePh := ab.add(*endAt)
		where += " AND event_date <= " + ePh
	}
	if strings.TrimSpace(search) != "" {
		qPh := ab.add("%" + escapeLike(strings.TrimSpace(search)) + "%")
		where += fmt.Sprintf(` AND (title ILIKE %s ESCAPE '\' OR description ILIKE %s ESCAPE '\')`, qPh, qPh)
	}

	var total int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM annotations `+where, ab.args...).Scan(&total); err != nil {
		return nil, 0, mapPGError(err)
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT annotation_id, website_id, user_id, title, description, event_date, all_day, created_at, updated_at
		FROM annotations
		%s
		ORDER BY event_date DESC, created_at DESC
		LIMIT %s OFFSET %s
	`, where, limPh, offPh), ab.args...)
	if err != nil {
		return nil, 0, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.Annotation{}
	for rows.Next() {
		var ann domain.Annotation
		if err := rows.Scan(
			&ann.ID, &ann.WebsiteID, &ann.UserID, &ann.Title, &ann.Description,
			&ann.EventDate, &ann.AllDay, &ann.CreatedAt, &ann.UpdatedAt,
		); err != nil {
			return nil, 0, err
		}
		out = append(out, ann)
	}
	return out, total, rows.Err()
}

// GetAnnotation retrieves a single annotation scoped to websiteID.
func (s *Store) GetAnnotation(ctx context.Context, websiteID, annotationID uuid.UUID) (domain.Annotation, error) {
	var ann domain.Annotation
	err := s.pool.QueryRow(ctx, `
		SELECT annotation_id, website_id, user_id, title, description, event_date, all_day, created_at, updated_at
		FROM annotations
		WHERE annotation_id = $1 AND website_id = $2
	`, annotationID, websiteID).Scan(
		&ann.ID, &ann.WebsiteID, &ann.UserID, &ann.Title, &ann.Description,
		&ann.EventDate, &ann.AllDay, &ann.CreatedAt, &ann.UpdatedAt,
	)
	if err != nil {
		return domain.Annotation{}, mapPGError(err)
	}
	return ann, nil
}

// CreateAnnotation inserts a new annotation and returns the persisted record.
func (s *Store) CreateAnnotation(ctx context.Context, ann domain.Annotation) (domain.Annotation, error) {
	if ann.ID == uuid.Nil {
		ann.ID = uuid.New()
	}
	now := time.Now().UTC()
	if ann.CreatedAt.IsZero() {
		ann.CreatedAt = now
	}
	if ann.UpdatedAt.IsZero() {
		ann.UpdatedAt = ann.CreatedAt
	}

	_, err := s.pool.Exec(ctx, `
		INSERT INTO annotations (
			annotation_id, website_id, user_id, title, description, event_date, all_day, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, ann.ID, ann.WebsiteID, ann.UserID, ann.Title, ann.Description, ann.EventDate, ann.AllDay, ann.CreatedAt, ann.UpdatedAt)
	if err != nil {
		return domain.Annotation{}, mapPGError(err)
	}
	return ann, nil
}

// UpdateAnnotation updates an existing annotation scoped to ann.WebsiteID.
func (s *Store) UpdateAnnotation(ctx context.Context, ann domain.Annotation) (domain.Annotation, error) {
	if ann.UpdatedAt.IsZero() {
		ann.UpdatedAt = time.Now().UTC()
	}

	err := s.pool.QueryRow(ctx, `
		UPDATE annotations
		SET title = $3, description = $4, event_date = $5, all_day = $6, updated_at = $7
		WHERE annotation_id = $1 AND website_id = $2
		RETURNING user_id, created_at
	`, ann.ID, ann.WebsiteID, ann.Title, ann.Description, ann.EventDate, ann.AllDay, ann.UpdatedAt).Scan(&ann.UserID, &ann.CreatedAt)
	if err != nil {
		return domain.Annotation{}, mapPGError(err)
	}
	return ann, nil
}

// DeleteAnnotation removes an annotation scoped to websiteID.
func (s *Store) DeleteAnnotation(ctx context.Context, websiteID, annotationID uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM annotations WHERE annotation_id = $1 AND website_id = $2
	`, annotationID, websiteID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}
