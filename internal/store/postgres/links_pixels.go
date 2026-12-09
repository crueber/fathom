package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

var _ store.LinkPixelBoardShareStore = (*Store)(nil)

var entityMetricColumnAllowlist = map[string]string{
	"path":        "url_path",
	"query":       "url_query",
	"hostname":    "hostname",
	"utmSource":   "utm_source",
	"utmMedium":   "utm_medium",
	"utmCampaign": "utm_campaign",
	"utmContent":  "utm_content",
	"utmTerm":     "utm_term",
	"browser":     "browser",
	"os":          "os",
	"device":      "device",
	"screen":      "screen",
	"language":    "LOWER(LEFT(language, 2))",
	"country":     "BTRIM(country)",
	"region":      "region",
	"city":        "city",
}

func validateExclusiveOwnership(userID, teamID *uuid.UUID) error {
	if (userID != nil) == (teamID != nil) {
		return fmt.Errorf("%w: exactly one of userId or teamId must be set", domain.ErrValidation)
	}
	return nil
}

func resolveWorkspaceAccess(
	callerID uuid.UUID,
	isAdmin bool,
	ownerUserID, ownerTeamID *uuid.UUID,
	teamName, teamRole string,
) (workspaceType, resolvedTeamName, effectiveRole string, canWrite, canManage bool) {
	if ownerTeamID != nil {
		workspaceType = "team"
		resolvedTeamName = teamName
		if teamRole != "" {
			effectiveRole = teamRole
			canManage = isAdmin || teamRole == string(domain.TeamRoleOwner) || teamRole == string(domain.TeamRoleManager)
			canWrite = canManage || teamRole == string(domain.TeamRoleMember)
			return
		}
		if isAdmin {
			effectiveRole = string(domain.RoleAdmin)
			canManage = true
			canWrite = true
		}
		return
	}
	workspaceType = "personal"
	if ownerUserID != nil && *ownerUserID == callerID {
		effectiveRole = "owner"
		canManage = true
		canWrite = true
		return
	}
	if isAdmin {
		effectiveRole = string(domain.RoleAdmin)
		canManage = true
		canWrite = true
	}
	return
}

func entityEventTable(kind store.EntityEventKind) (tableName, idColumn string, err error) {
	switch kind {
	case store.EntityEventLink:
		return "link_events", "link_id", nil
	case store.EntityEventPixel:
		return "pixel_events", "pixel_id", nil
	default:
		return "", "", fmt.Errorf("%w: unsupported entity event kind %q", domain.ErrValidation, kind)
	}
}

// --- Links CRUD ---

// ListAccessibleLinks returns all short links visible to userID (or all links if isAdmin).
func (s *Store) ListAccessibleLinks(ctx context.Context, userID uuid.UUID, isAdmin bool) ([]domain.AccessibleLink, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT l.link_id, l.name, l.url, l.slug, l.user_id, l.team_id, l.created_at, l.updated_at,
		       COALESCE(t.name, ''),
		       COALESCE(tu.role, '')
		FROM links l
		LEFT JOIN teams t ON t.team_id = l.team_id
		LEFT JOIN team_users tu ON tu.team_id = l.team_id AND tu.user_id = $1
		WHERE ($2::boolean = TRUE OR l.user_id = $1 OR tu.user_id IS NOT NULL)
		ORDER BY (l.team_id IS NOT NULL) ASC, l.name ASC
	`, userID, isAdmin)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.AccessibleLink{}
	for rows.Next() {
		var item domain.AccessibleLink
		var teamName, teamRole string
		if err := rows.Scan(
			&item.ID, &item.Name, &item.URL, &item.Slug,
			&item.UserID, &item.TeamID, &item.CreatedAt, &item.UpdatedAt,
			&teamName, &teamRole,
		); err != nil {
			return nil, err
		}
		item.WorkspaceType, item.TeamName, item.EffectiveRole, item.CanWrite, item.CanManage =
			resolveWorkspaceAccess(userID, isAdmin, item.UserID, item.TeamID, teamName, teamRole)
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListTeamLinks returns all short links owned by teamID.
func (s *Store) ListTeamLinks(ctx context.Context, teamID uuid.UUID) ([]domain.Link, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT link_id, name, url, slug, user_id, team_id, created_at, updated_at
		FROM links
		WHERE team_id = $1
		ORDER BY name ASC
	`, teamID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.Link{}
	for rows.Next() {
		var l domain.Link
		if err := rows.Scan(&l.ID, &l.Name, &l.URL, &l.Slug, &l.UserID, &l.TeamID, &l.CreatedAt, &l.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// GetLinkByID retrieves a short link by its primary key.
func (s *Store) GetLinkByID(ctx context.Context, id uuid.UUID) (domain.Link, error) {
	var l domain.Link
	err := s.pool.QueryRow(ctx, `
		SELECT link_id, name, url, slug, user_id, team_id, created_at, updated_at
		FROM links
		WHERE link_id = $1
	`, id).Scan(&l.ID, &l.Name, &l.URL, &l.Slug, &l.UserID, &l.TeamID, &l.CreatedAt, &l.UpdatedAt)
	return l, mapPGError(err)
}

// GetLinkBySlug retrieves a short link by its unique slug.
func (s *Store) GetLinkBySlug(ctx context.Context, slug string) (domain.Link, error) {
	var l domain.Link
	err := s.pool.QueryRow(ctx, `
		SELECT link_id, name, url, slug, user_id, team_id, created_at, updated_at
		FROM links
		WHERE slug = $1
	`, strings.TrimSpace(slug)).Scan(&l.ID, &l.Name, &l.URL, &l.Slug, &l.UserID, &l.TeamID, &l.CreatedAt, &l.UpdatedAt)
	return l, mapPGError(err)
}

// GetLinkBySlugPublic retrieves a short link by slug if its personal owner is active or its owning team exists.
func (s *Store) GetLinkBySlugPublic(ctx context.Context, slug string) (domain.Link, error) {
	var l domain.Link
	err := s.pool.QueryRow(ctx, `
		SELECT l.link_id, l.name, l.url, l.slug, l.user_id, l.team_id, l.created_at, l.updated_at
		FROM links l
		LEFT JOIN users u ON u.user_id = l.user_id
		LEFT JOIN teams t ON t.team_id = l.team_id
		WHERE l.slug = $1
		  AND ((l.user_id IS NOT NULL AND u.is_active = TRUE) OR (l.team_id IS NOT NULL AND t.team_id IS NOT NULL))
	`, strings.TrimSpace(slug)).Scan(&l.ID, &l.Name, &l.URL, &l.Slug, &l.UserID, &l.TeamID, &l.CreatedAt, &l.UpdatedAt)
	return l, mapPGError(err)
}

// CreateLink inserts a new short link and returns the persisted record.
func (s *Store) CreateLink(ctx context.Context, link domain.Link) (domain.Link, error) {
	link.Name = strings.TrimSpace(link.Name)
	link.URL = strings.TrimSpace(link.URL)
	link.Slug = strings.TrimSpace(link.Slug)
	if link.Name == "" || link.URL == "" || link.Slug == "" {
		return domain.Link{}, fmt.Errorf("%w: link name, url, and slug are required", domain.ErrValidation)
	}
	if err := validateExclusiveOwnership(link.UserID, link.TeamID); err != nil {
		return domain.Link{}, err
	}
	if link.ID == uuid.Nil {
		link.ID = uuid.New()
	}
	now := time.Now().UTC()
	if link.CreatedAt.IsZero() {
		link.CreatedAt = now
	}
	if link.UpdatedAt.IsZero() {
		link.UpdatedAt = link.CreatedAt
	}

	var out domain.Link
	err := s.pool.QueryRow(ctx, `
		INSERT INTO links (link_id, name, url, slug, user_id, team_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING link_id, name, url, slug, user_id, team_id, created_at, updated_at
	`, link.ID, link.Name, link.URL, link.Slug, link.UserID, link.TeamID, link.CreatedAt, link.UpdatedAt).
		Scan(&out.ID, &out.Name, &out.URL, &out.Slug, &out.UserID, &out.TeamID, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return domain.Link{}, mapPGError(err)
	}
	return out, nil
}

// UpdateLink updates an existing short link's name, target URL, and slug.
func (s *Store) UpdateLink(ctx context.Context, link domain.Link) (domain.Link, error) {
	link.Name = strings.TrimSpace(link.Name)
	link.URL = strings.TrimSpace(link.URL)
	link.Slug = strings.TrimSpace(link.Slug)
	if link.Name == "" || link.URL == "" || link.Slug == "" {
		return domain.Link{}, fmt.Errorf("%w: link name, url, and slug are required", domain.ErrValidation)
	}
	if link.UpdatedAt.IsZero() {
		link.UpdatedAt = time.Now().UTC()
	}

	var out domain.Link
	err := s.pool.QueryRow(ctx, `
		UPDATE links
		SET name = $2, url = $3, slug = $4, updated_at = $5
		WHERE link_id = $1
		RETURNING link_id, name, url, slug, user_id, team_id, created_at, updated_at
	`, link.ID, link.Name, link.URL, link.Slug, link.UpdatedAt).
		Scan(&out.ID, &out.Name, &out.URL, &out.Slug, &out.UserID, &out.TeamID, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return domain.Link{}, mapPGError(err)
	}
	return out, nil
}

// DeleteLink removes a short link and cascades to its events and shares.
func (s *Store) DeleteLink(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM links WHERE link_id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// --- Pixels CRUD ---

// ListAccessiblePixels returns all tracking pixels visible to userID (or all pixels if isAdmin).
func (s *Store) ListAccessiblePixels(ctx context.Context, userID uuid.UUID, isAdmin bool) ([]domain.AccessiblePixel, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.pixel_id, p.name, p.slug, p.user_id, p.team_id, p.created_at, p.updated_at,
		       COALESCE(t.name, ''),
		       COALESCE(tu.role, '')
		FROM pixels p
		LEFT JOIN teams t ON t.team_id = p.team_id
		LEFT JOIN team_users tu ON tu.team_id = p.team_id AND tu.user_id = $1
		WHERE ($2::boolean = TRUE OR p.user_id = $1 OR tu.user_id IS NOT NULL)
		ORDER BY (p.team_id IS NOT NULL) ASC, p.name ASC
	`, userID, isAdmin)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.AccessiblePixel{}
	for rows.Next() {
		var item domain.AccessiblePixel
		var teamName, teamRole string
		if err := rows.Scan(
			&item.ID, &item.Name, &item.Slug,
			&item.UserID, &item.TeamID, &item.CreatedAt, &item.UpdatedAt,
			&teamName, &teamRole,
		); err != nil {
			return nil, err
		}
		item.WorkspaceType, item.TeamName, item.EffectiveRole, item.CanWrite, item.CanManage =
			resolveWorkspaceAccess(userID, isAdmin, item.UserID, item.TeamID, teamName, teamRole)
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListTeamPixels returns all tracking pixels owned by teamID.
func (s *Store) ListTeamPixels(ctx context.Context, teamID uuid.UUID) ([]domain.Pixel, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT pixel_id, name, slug, user_id, team_id, created_at, updated_at
		FROM pixels
		WHERE team_id = $1
		ORDER BY name ASC
	`, teamID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.Pixel{}
	for rows.Next() {
		var p domain.Pixel
		if err := rows.Scan(&p.ID, &p.Name, &p.Slug, &p.UserID, &p.TeamID, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetPixelByID retrieves a tracking pixel by its primary key.
func (s *Store) GetPixelByID(ctx context.Context, id uuid.UUID) (domain.Pixel, error) {
	var p domain.Pixel
	err := s.pool.QueryRow(ctx, `
		SELECT pixel_id, name, slug, user_id, team_id, created_at, updated_at
		FROM pixels
		WHERE pixel_id = $1
	`, id).Scan(&p.ID, &p.Name, &p.Slug, &p.UserID, &p.TeamID, &p.CreatedAt, &p.UpdatedAt)
	return p, mapPGError(err)
}

// GetPixelBySlug retrieves a tracking pixel by its unique slug.
func (s *Store) GetPixelBySlug(ctx context.Context, slug string) (domain.Pixel, error) {
	var p domain.Pixel
	err := s.pool.QueryRow(ctx, `
		SELECT pixel_id, name, slug, user_id, team_id, created_at, updated_at
		FROM pixels
		WHERE slug = $1
	`, strings.TrimSpace(slug)).Scan(&p.ID, &p.Name, &p.Slug, &p.UserID, &p.TeamID, &p.CreatedAt, &p.UpdatedAt)
	return p, mapPGError(err)
}

// GetPixelBySlugPublic retrieves a tracking pixel by slug if its personal owner is active or its owning team exists.
func (s *Store) GetPixelBySlugPublic(ctx context.Context, slug string) (domain.Pixel, error) {
	var p domain.Pixel
	err := s.pool.QueryRow(ctx, `
		SELECT p.pixel_id, p.name, p.slug, p.user_id, p.team_id, p.created_at, p.updated_at
		FROM pixels p
		LEFT JOIN users u ON u.user_id = p.user_id
		LEFT JOIN teams t ON t.team_id = p.team_id
		WHERE p.slug = $1
		  AND ((p.user_id IS NOT NULL AND u.is_active = TRUE) OR (p.team_id IS NOT NULL AND t.team_id IS NOT NULL))
	`, strings.TrimSpace(slug)).Scan(&p.ID, &p.Name, &p.Slug, &p.UserID, &p.TeamID, &p.CreatedAt, &p.UpdatedAt)
	return p, mapPGError(err)
}

// CreatePixel inserts a new tracking pixel and returns the persisted record.
func (s *Store) CreatePixel(ctx context.Context, pixel domain.Pixel) (domain.Pixel, error) {
	pixel.Name = strings.TrimSpace(pixel.Name)
	pixel.Slug = strings.TrimSpace(pixel.Slug)
	if pixel.Name == "" || pixel.Slug == "" {
		return domain.Pixel{}, fmt.Errorf("%w: pixel name and slug are required", domain.ErrValidation)
	}
	if err := validateExclusiveOwnership(pixel.UserID, pixel.TeamID); err != nil {
		return domain.Pixel{}, err
	}
	if pixel.ID == uuid.Nil {
		pixel.ID = uuid.New()
	}
	now := time.Now().UTC()
	if pixel.CreatedAt.IsZero() {
		pixel.CreatedAt = now
	}
	if pixel.UpdatedAt.IsZero() {
		pixel.UpdatedAt = pixel.CreatedAt
	}

	var out domain.Pixel
	err := s.pool.QueryRow(ctx, `
		INSERT INTO pixels (pixel_id, name, slug, user_id, team_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING pixel_id, name, slug, user_id, team_id, created_at, updated_at
	`, pixel.ID, pixel.Name, pixel.Slug, pixel.UserID, pixel.TeamID, pixel.CreatedAt, pixel.UpdatedAt).
		Scan(&out.ID, &out.Name, &out.Slug, &out.UserID, &out.TeamID, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return domain.Pixel{}, mapPGError(err)
	}
	return out, nil
}

// UpdatePixel updates an existing tracking pixel's name and slug.
func (s *Store) UpdatePixel(ctx context.Context, pixel domain.Pixel) (domain.Pixel, error) {
	pixel.Name = strings.TrimSpace(pixel.Name)
	pixel.Slug = strings.TrimSpace(pixel.Slug)
	if pixel.Name == "" || pixel.Slug == "" {
		return domain.Pixel{}, fmt.Errorf("%w: pixel name and slug are required", domain.ErrValidation)
	}
	if pixel.UpdatedAt.IsZero() {
		pixel.UpdatedAt = time.Now().UTC()
	}

	var out domain.Pixel
	err := s.pool.QueryRow(ctx, `
		UPDATE pixels
		SET name = $2, slug = $3, updated_at = $4
		WHERE pixel_id = $1
		RETURNING pixel_id, name, slug, user_id, team_id, created_at, updated_at
	`, pixel.ID, pixel.Name, pixel.Slug, pixel.UpdatedAt).
		Scan(&out.ID, &out.Name, &out.Slug, &out.UserID, &out.TeamID, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		return domain.Pixel{}, mapPGError(err)
	}
	return out, nil
}

// DeletePixel removes a tracking pixel and cascades to its events and shares.
func (s *Store) DeletePixel(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM pixels WHERE pixel_id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// --- Link & Pixel Event Ingestion + Analytics ---

// RecordLinkEvent inserts a normalized short-link click row into link_events.
func (s *Store) RecordLinkEvent(ctx context.Context, hit domain.EntityHitEnvelope) error {
	return s.recordEntityEvent(ctx, store.EntityEventLink, hit)
}

// RecordPixelEvent inserts a normalized tracking-pixel hit row into pixel_events.
func (s *Store) RecordPixelEvent(ctx context.Context, hit domain.EntityHitEnvelope) error {
	return s.recordEntityEvent(ctx, store.EntityEventPixel, hit)
}

func (s *Store) recordEntityEvent(ctx context.Context, kind store.EntityEventKind, hit domain.EntityHitEnvelope) error {
	table, idCol, err := entityEventTable(kind)
	if err != nil {
		return err
	}
	if hit.EntityID == uuid.Nil {
		return fmt.Errorf("%w: entityId is required", domain.ErrValidation)
	}
	hit = domain.NormalizeEntityHit(hit, time.Now().UTC())

	query := fmt.Sprintf(`
		INSERT INTO %s (
			event_id, %s, session_id, visit_id, created_at,
			url_path, url_query,
			utm_source, utm_medium, utm_campaign, utm_content, utm_term,
			referrer_domain, hostname,
			browser, os, device, screen, language, country, region, city
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7,
			$8, $9, $10, $11, $12,
			$13, $14,
			$15, $16, $17, $18, $19, $20, $21, $22
		)
		ON CONFLICT (event_id) DO NOTHING
	`, table, idCol)

	_, err = s.pool.Exec(ctx, query,
		hit.EventID, hit.EntityID, hit.SessionID, hit.VisitID, hit.CreatedAt,
		hit.URLPath,
		hit.URLQuery,
		hit.UTMSource,
		hit.UTMMedium,
		hit.UTMCampaign,
		hit.UTMContent,
		hit.UTMTerm,
		hit.ReferrerDomain,
		hit.Hostname,
		hit.Browser,
		hit.OS,
		hit.Device,
		hit.Screen,
		hit.Language,
		hit.Country,
		hit.Region,
		hit.City,
	)
	return mapPGError(err)
}

func list12HourBuckets(start, end time.Time, tz string) []string {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return []string{}
	}
	_, loc := store.ValidateTimezone(tz)
	startZ := start.In(loc)
	endZ := end.In(loc)

	curDay := time.Date(startZ.Year(), startZ.Month(), startZ.Day(), 0, 0, 0, 0, loc)
	curHalf := 0
	if startZ.Hour() >= 12 {
		curHalf = 12
	}
	endDay := time.Date(endZ.Year(), endZ.Month(), endZ.Day(), 0, 0, 0, 0, loc)
	endHalf := 0
	if endZ.Hour() >= 12 {
		endHalf = 12
	}

	const maxBuckets = 50000
	buckets := make([]string, 0, 16)
	for i := 0; i < maxBuckets; i++ {
		if curDay.After(endDay) || (curDay.Equal(endDay) && curHalf > endHalf) {
			break
		}
		key := time.Date(curDay.Year(), curDay.Month(), curDay.Day(), curHalf, 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05Z")
		buckets = append(buckets, key)
		if curHalf == 0 {
			curHalf = 12
		} else {
			curHalf = 0
			curDay = curDay.AddDate(0, 0, 1)
		}
	}
	return buckets
}

// GetEntityListCharts computes zero-filled 12-hour bucket sparklines and totals for a batch of link or pixel IDs.
func (s *Store) GetEntityListCharts(
	ctx context.Context,
	kind store.EntityEventKind,
	ids []uuid.UUID,
	startAt, endAt time.Time,
	tz string,
) (map[uuid.UUID]domain.EntityListChart, error) {
	table, idCol, err := entityEventTable(kind)
	if err != nil {
		return nil, err
	}
	normTZ, err := validateTimezone(tz)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return map[uuid.UUID]domain.EntityListChart{}, nil
	}
	if endAt.IsZero() {
		endAt = time.Now().UTC()
	}
	if startAt.IsZero() {
		startAt = endAt.Add(-7 * 24 * time.Hour)
	}

	buckets := list12HourBuckets(startAt, endAt, normTZ)
	bucketIndex := make(map[string]int, len(buckets))
	for i, b := range buckets {
		bucketIndex[b] = i
	}

	out := make(map[uuid.UUID]domain.EntityListChart, len(ids))
	for _, id := range ids {
		out[id] = domain.EntityListChart{
			Values: make([]int64, len(buckets)),
		}
	}

	if endAt.Before(startAt) || len(buckets) == 0 {
		return out, nil
	}

	var ab argBuilder
	idsPh := ab.add(ids)
	startPh := ab.add(startAt)
	endPh := ab.add(endAt)
	tzPh := ab.tzPlaceholder(normTZ)

	query := fmt.Sprintf(`
		SELECT
			%s,
			to_char(
				date_trunc('day', created_at AT TIME ZONE %s) +
				CASE WHEN EXTRACT(HOUR FROM created_at AT TIME ZONE %s) >= 12
					THEN INTERVAL '12 hours'
					ELSE INTERVAL '0 hours'
				END,
				'YYYY-MM-DD"T"HH24:MI:00"Z"'
			) AS bucket,
			COUNT(*)::bigint AS hits
		FROM %s
		WHERE %s = ANY(%s::uuid[])
		  AND created_at BETWEEN %s AND %s
		GROUP BY 1, 2
		ORDER BY 1, 2
	`, idCol, tzPh, tzPh, table, idCol, idsPh, startPh, endPh)

	rows, err := s.pool.Query(ctx, query, ab.args...)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	for rows.Next() {
		var entityID uuid.UUID
		var bucket string
		var hits int64
		if err := rows.Scan(&entityID, &bucket, &hits); err != nil {
			return nil, err
		}
		chart := out[entityID]
		if idx, ok := bucketIndex[bucket]; ok {
			chart.Values[idx] += hits
		}
		chart.Total += hits
		out[entityID] = chart
	}
	return out, rows.Err()
}

// GetEntityStats computes summary hits, visitors, visits, bounces, and totaltime for a link or pixel.
func (s *Store) GetEntityStats(
	ctx context.Context,
	kind store.EntityEventKind,
	entityID uuid.UUID,
	startAt, endAt time.Time,
) (domain.StatsSummary, error) {
	table, idCol, err := entityEventTable(kind)
	if err != nil {
		return domain.StatsSummary{}, err
	}

	query := fmt.Sprintf(`
		SELECT
			COALESCE(SUM(t.c), 0)::bigint AS pageviews,
			COUNT(DISTINCT t.session_id)::bigint AS visitors,
			COUNT(DISTINCT t.visit_id)::bigint AS visits,
			COALESCE(SUM(CASE WHEN t.c = 1 THEN 1 ELSE 0 END), 0)::bigint AS bounces,
			COALESCE(SUM(FLOOR(EXTRACT(EPOCH FROM (t.max_time - t.min_time)))), 0)::bigint AS totaltime
		FROM (
			SELECT
				session_id,
				visit_id,
				COUNT(*) AS c,
				MIN(created_at) AS min_time,
				MAX(created_at) AS max_time
			FROM %s
			WHERE %s = $1
			  AND created_at BETWEEN $2 AND $3
			GROUP BY 1, 2
		) AS t
	`, table, idCol)

	var out domain.StatsSummary
	err = s.pool.QueryRow(ctx, query, entityID, startAt, endAt).Scan(
		&out.Pageviews, &out.Visitors, &out.Visits, &out.Bounces, &out.TotalTime,
	)
	if err != nil {
		return domain.StatsSummary{}, mapPGError(err)
	}
	return out, nil
}

// GetEntityPageviewsSeries returns zero-filled time-bucketed hit and visitor series for a link or pixel.
func (s *Store) GetEntityPageviewsSeries(
	ctx context.Context,
	kind store.EntityEventKind,
	entityID uuid.UUID,
	startAt, endAt time.Time,
	tz, unit string,
) (domain.PageviewsSeries, error) {
	table, idCol, err := entityEventTable(kind)
	if err != nil {
		return domain.PageviewsSeries{}, err
	}
	if unit == "" {
		unit = "day"
	}
	dateFmt, ok := dateTruncFormats[unit]
	if !ok {
		return domain.PageviewsSeries{}, fmt.Errorf("%w: unsupported time unit %q", domain.ErrValidation, unit)
	}
	normTZ, err := validateTimezone(tz)
	if err != nil {
		return domain.PageviewsSeries{}, err
	}

	query := fmt.Sprintf(`
		SELECT
			to_char(date_trunc('%s', created_at AT TIME ZONE $4), '%s') AS x,
			COUNT(*)::bigint AS pv,
			COUNT(DISTINCT session_id)::bigint AS sess
		FROM %s
		WHERE %s = $1
		  AND created_at BETWEEN $2 AND $3
		GROUP BY 1
		ORDER BY 1
	`, unit, dateFmt, table, idCol)

	rows, err := s.pool.Query(ctx, query, entityID, startAt, endAt, normTZ)
	if err != nil {
		return domain.PageviewsSeries{}, mapPGError(err)
	}
	defer rows.Close()

	pvPts := []domain.SeriesPoint{}
	sessPts := []domain.SeriesPoint{}
	for rows.Next() {
		var x string
		var pv, sess int64
		if err := rows.Scan(&x, &pv, &sess); err != nil {
			return domain.PageviewsSeries{}, err
		}
		pvPts = append(pvPts, domain.SeriesPoint{X: x, Y: pv})
		sessPts = append(sessPts, domain.SeriesPoint{X: x, Y: sess})
	}
	if err := rows.Err(); err != nil {
		return domain.PageviewsSeries{}, err
	}

	return domain.PageviewsSeries{
		Pageviews: store.ZeroFillSeries(startAt, endAt, unit, normTZ, pvPts),
		Sessions:  store.ZeroFillSeries(startAt, endAt, unit, normTZ, sessPts),
		StartDate: startAt,
		EndDate:   endAt,
	}, nil
}

// GetEntityMetrics returns breakdown metric counts for link_events or pixel_events.
func (s *Store) GetEntityMetrics(
	ctx context.Context,
	kind store.EntityEventKind,
	entityID uuid.UUID,
	metricType string,
	startAt, endAt time.Time,
	limit, offset int,
) ([]domain.MetricRow, error) {
	table, idCol, err := entityEventTable(kind)
	if err != nil {
		return nil, err
	}
	limit, offset = normalizeMetricLimitOffset(limit, offset)

	if metricType == "channel" {
		return s.getEntityChannelMetrics(ctx, table, idCol, entityID, startAt, endAt, limit, offset)
	}

	var ab argBuilder
	idPh := ab.add(entityID)
	sPh := ab.add(startAt)
	ePh := ab.add(endAt)

	var selectCol string
	var filterCol string
	var entryExitJoin string
	var excludeDomain string
	includeCountry := metricType == "city" || metricType == "region"

	switch metricType {
	case "entry", "exit":
		orderDir := "ASC"
		if metricType == "exit" {
			orderDir = "DESC"
		}
		entryExitJoin = fmt.Sprintf(`
			JOIN (
				SELECT DISTINCT ON (visit_id)
					visit_id,
					url_path
				FROM %s
				WHERE %s = %s
				  AND created_at BETWEEN %s AND %s
				ORDER BY visit_id, created_at %s, event_id %s
			) x ON x.visit_id = e.visit_id
		`, table, idCol, idPh, sPh, ePh, orderDir, orderDir)
		selectCol = "x.url_path"
		filterCol = "x.url_path"
	case "fullPath":
		selectCol = "CASE WHEN e.url_query != '' THEN e.url_path || '?' || e.url_query ELSE e.url_path END"
		filterCol = "e.url_path"
	case "referrer":
		selectCol = "e.referrer_domain"
		filterCol = "e.referrer_domain"
		excludeDomain = "AND e.referrer_domain != regexp_replace(e.hostname, '^www\\.', '') AND e.referrer_domain != ''"
	case "domain":
		selectCol = buildGroupedDomainExpr(&ab, "e.referrer_domain")
		filterCol = "e.referrer_domain"
		excludeDomain = "AND e.referrer_domain != regexp_replace(e.hostname, '^www\\.', '') AND e.referrer_domain != ''"
	default:
		col, ok := entityMetricColumnAllowlist[metricType]
		if !ok {
			return nil, fmt.Errorf("%w: unsupported entity metric type %q", domain.ErrValidation, metricType)
		}
		// Prefix unqualified column references inside expressions such as LOWER(LEFT(language, 2)) or BTRIM(country).
		switch metricType {
		case "language":
			selectCol = "LOWER(LEFT(e.language, 2))"
		case "country":
			selectCol = "BTRIM(e.country)"
		default:
			selectCol = "e." + col
		}
		filterCol = selectCol
	}

	countrySelect := ""
	countryGroup := ""
	if includeCountry {
		countrySelect = ", BTRIM(e.country) AS country"
		countryGroup = ", 3"
	}

	orderBy := "ORDER BY 2 DESC, 1 ASC"
	if includeCountry {
		orderBy = "ORDER BY 2 DESC, 1 ASC, 3 ASC"
	}

	limPh := ab.add(limit)
	offPh := ab.add(offset)

	query := fmt.Sprintf(`
		SELECT %s AS x,
			COUNT(DISTINCT e.session_id)::bigint AS y
			%s
		FROM %s e
		%s
		WHERE e.%s = %s
		  AND e.created_at BETWEEN %s AND %s
		  AND %s != ''
		  %s
		GROUP BY 1 %s
		%s
		LIMIT %s OFFSET %s
	`, selectCol, countrySelect, table, entryExitJoin, idCol, idPh, sPh, ePh, filterCol, excludeDomain, countryGroup, orderBy, limPh, offPh)

	return s.scanMetricRows(ctx, query, ab.args, includeCountry)
}

func (s *Store) getEntityChannelMetrics(
	ctx context.Context,
	table, idCol string,
	entityID uuid.UUID,
	startAt, endAt time.Time,
	limit, offset int,
) ([]domain.MetricRow, error) {
	var ab argBuilder
	idPh := ab.add(entityID)
	sPh := ab.add(startAt)
	ePh := ab.add(endAt)

	channelCase := buildChannelCaseExpr(&ab)
	limPh := ab.add(limit)
	offPh := ab.add(offset)

	query := fmt.Sprintf(`
		WITH prefix AS (
			SELECT
				CASE WHEN e.utm_medium ILIKE 'p%%'
					OR e.utm_medium ILIKE '%%ppc%%'
					OR e.utm_medium ILIKE '%%retargeting%%'
					OR e.utm_medium ILIKE '%%paid%%'
				THEN 'paid' ELSE 'organic' END AS prefix,
				e.referrer_domain,
				e.url_query,
				e.utm_medium,
				e.utm_source,
				e.session_id,
				e.visit_id,
				e.event_id,
				e.created_at,
				e.hostname
			FROM %s e
			WHERE e.%s = %s
			  AND e.created_at BETWEEN %s AND %s
		),
		channels AS (
			SELECT
				%s AS x,
				session_id,
				visit_id,
				event_id,
				created_at
			FROM prefix
		),
		visit_channels AS (
			SELECT
				session_id,
				visit_id,
				COALESCE(NULLIF(x, ''), 'direct') AS x
			FROM (
				SELECT
					x,
					session_id,
					visit_id,
					ROW_NUMBER() OVER (
						PARTITION BY session_id, visit_id
						ORDER BY CASE WHEN x != '' THEN 0 ELSE 1 END, created_at, event_id
					) AS row_num
				FROM channels
			) AS ranked_channels
			WHERE row_num = 1
		)
		SELECT x, COUNT(DISTINCT session_id)::bigint AS y
		FROM visit_channels
		GROUP BY x
		ORDER BY y DESC, x ASC
		LIMIT %s OFFSET %s
	`, table, idCol, idPh, sPh, ePh, channelCase, limPh, offPh)

	return s.scanMetricRows(ctx, query, ab.args, false)
}

// GetEntityDateRange returns the earliest and latest event timestamps for a link or pixel.
func (s *Store) GetEntityDateRange(ctx context.Context, kind store.EntityEventKind, entityID uuid.UUID) (domain.DateRange, error) {
	table, idCol, err := entityEventTable(kind)
	if err != nil {
		return domain.DateRange{}, err
	}

	minBound := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	var dr domain.DateRange
	query := fmt.Sprintf(`
		SELECT MIN(created_at), MAX(created_at)
		FROM %s
		WHERE %s = $1
		  AND created_at >= $2
	`, table, idCol)
	if err := s.pool.QueryRow(ctx, query, entityID, minBound).Scan(&dr.StartDate, &dr.EndDate); err != nil {
		return domain.DateRange{}, mapPGError(err)
	}
	return dr, nil
}
