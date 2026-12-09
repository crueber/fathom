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

func normalizeBoardParameters(p domain.BoardParameters) domain.BoardParameters {
	if p.Rows == nil {
		p.Rows = []domain.BoardRow{}
	}
	for i := range p.Rows {
		if p.Rows[i].Columns == nil {
			p.Rows[i].Columns = []domain.BoardColumn{}
		}
	}
	return p
}

func scanBoard(scanner interface{ Scan(...any) error }) (domain.Board, error) {
	var b domain.Board
	var rawLayout []byte
	if err := scanner.Scan(
		&b.ID, &b.Type, &b.Name, &b.Description,
		&b.UserID, &b.TeamID, &rawLayout, &b.CreatedAt, &b.UpdatedAt,
	); err != nil {
		return domain.Board{}, err
	}
	if len(rawLayout) > 0 {
		if err := json.Unmarshal(rawLayout, &b.Parameters); err != nil {
			return domain.Board{}, fmt.Errorf("unmarshal board layout: %w", err)
		}
	}
	b.Parameters = normalizeBoardParameters(b.Parameters)
	return b, nil
}

// --- Boards CRUD ---

// ListAccessibleBoards returns all boards visible to userID (or all boards if isAdmin).
func (s *Store) ListAccessibleBoards(ctx context.Context, userID uuid.UUID, isAdmin bool) ([]domain.AccessibleBoard, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT b.board_id, b.board_type, b.name, b.description, b.user_id, b.team_id, b.layout, b.created_at, b.updated_at,
		       COALESCE(t.name, ''),
		       COALESCE(tu.role, '')
		FROM boards b
		LEFT JOIN teams t ON t.team_id = b.team_id
		LEFT JOIN team_users tu ON tu.team_id = b.team_id AND tu.user_id = $1
		WHERE ($2::boolean = TRUE OR b.user_id = $1 OR tu.user_id IS NOT NULL)
		ORDER BY (b.team_id IS NOT NULL) ASC, b.name ASC
	`, userID, isAdmin)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.AccessibleBoard{}
	for rows.Next() {
		var item domain.AccessibleBoard
		var rawLayout []byte
		var teamName, teamRole string
		if err := rows.Scan(
			&item.ID, &item.Type, &item.Name, &item.Description,
			&item.UserID, &item.TeamID, &rawLayout, &item.CreatedAt, &item.UpdatedAt,
			&teamName, &teamRole,
		); err != nil {
			return nil, err
		}
		if len(rawLayout) > 0 {
			if err := json.Unmarshal(rawLayout, &item.Parameters); err != nil {
				return nil, fmt.Errorf("unmarshal board layout: %w", err)
			}
		}
		item.Parameters = normalizeBoardParameters(item.Parameters)
		item.WorkspaceType, item.TeamName, item.EffectiveRole, item.CanWrite, item.CanManage =
			resolveWorkspaceAccess(userID, isAdmin, item.UserID, item.TeamID, teamName, teamRole)
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListTeamBoards returns all boards owned by teamID.
func (s *Store) ListTeamBoards(ctx context.Context, teamID uuid.UUID) ([]domain.Board, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT board_id, board_type, name, description, user_id, team_id, layout, created_at, updated_at
		FROM boards
		WHERE team_id = $1
		ORDER BY name ASC
	`, teamID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.Board{}
	for rows.Next() {
		b, err := scanBoard(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// GetBoardByID retrieves a board by its primary key.
func (s *Store) GetBoardByID(ctx context.Context, id uuid.UUID) (domain.Board, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT board_id, board_type, name, description, user_id, team_id, layout, created_at, updated_at
		FROM boards
		WHERE board_id = $1
	`, id)
	b, err := scanBoard(row)
	if err != nil {
		return domain.Board{}, mapPGError(err)
	}
	return b, nil
}

// GetDashboardByUserID retrieves the user's personal home dashboard board (board_type = 'dashboard').
func (s *Store) GetDashboardByUserID(ctx context.Context, userID uuid.UUID) (domain.Board, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT board_id, board_type, name, description, user_id, team_id, layout, created_at, updated_at
		FROM boards
		WHERE user_id = $1
		  AND board_type = 'dashboard'
		ORDER BY updated_at DESC
		LIMIT 1
	`, userID)
	b, err := scanBoard(row)
	if err != nil {
		return domain.Board{}, mapPGError(err)
	}
	return b, nil
}

// CreateBoard inserts a new board and returns the persisted record.
func (s *Store) CreateBoard(ctx context.Context, board domain.Board) (domain.Board, error) {
	board.Name = strings.TrimSpace(board.Name)
	if board.Name == "" {
		return domain.Board{}, fmt.Errorf("%w: board name is required", domain.ErrValidation)
	}
	if board.Type == "" {
		board.Type = domain.BoardTypeMixed
	}
	if !domain.IsValidBoardType(board.Type) {
		return domain.Board{}, fmt.Errorf("%w: invalid board type %q", domain.ErrValidation, board.Type)
	}
	if err := validateExclusiveOwnership(board.UserID, board.TeamID); err != nil {
		return domain.Board{}, err
	}
	if board.ID == uuid.Nil {
		board.ID = uuid.New()
	}
	now := time.Now().UTC()
	if board.CreatedAt.IsZero() {
		board.CreatedAt = now
	}
	if board.UpdatedAt.IsZero() {
		board.UpdatedAt = board.CreatedAt
	}

	params := normalizeBoardParameters(board.Parameters)
	rawLayout, err := json.Marshal(params)
	if err != nil {
		return domain.Board{}, fmt.Errorf("marshal board layout: %w", err)
	}

	row := s.pool.QueryRow(ctx, `
		INSERT INTO boards (board_id, board_type, name, description, user_id, team_id, layout, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING board_id, board_type, name, description, user_id, team_id, layout, created_at, updated_at
	`, board.ID, board.Type, board.Name, board.Description, board.UserID, board.TeamID, rawLayout, board.CreatedAt, board.UpdatedAt)
	out, err := scanBoard(row)
	if err != nil {
		return domain.Board{}, mapPGError(err)
	}
	return out, nil
}

// UpsertDashboard creates or updates a user's personal home dashboard board (board_type = 'dashboard').
func (s *Store) UpsertDashboard(ctx context.Context, userID uuid.UUID, board domain.Board) (domain.Board, error) {
	if userID == uuid.Nil {
		return domain.Board{}, fmt.Errorf("%w: userId is required", domain.ErrValidation)
	}
	board.Name = strings.TrimSpace(board.Name)
	if board.Name == "" {
		board.Name = "Dashboard"
	}
	if board.ID == uuid.Nil {
		board.ID = uuid.New()
	}
	now := time.Now().UTC()
	if board.CreatedAt.IsZero() {
		board.CreatedAt = now
	}
	if board.UpdatedAt.IsZero() {
		board.UpdatedAt = now
	}

	params := normalizeBoardParameters(board.Parameters)
	rawLayout, err := json.Marshal(params)
	if err != nil {
		return domain.Board{}, fmt.Errorf("marshal dashboard layout: %w", err)
	}

	row := s.pool.QueryRow(ctx, `
		INSERT INTO boards (board_id, board_type, name, description, user_id, team_id, layout, created_at, updated_at)
		VALUES ($1, 'dashboard', $2, $3, $4, NULL, $5, $6, $7)
		ON CONFLICT (user_id) WHERE board_type = 'dashboard' AND user_id IS NOT NULL
		DO UPDATE SET
			name        = EXCLUDED.name,
			description = EXCLUDED.description,
			layout      = EXCLUDED.layout,
			updated_at  = EXCLUDED.updated_at
		RETURNING board_id, board_type, name, description, user_id, team_id, layout, created_at, updated_at
	`, board.ID, board.Name, board.Description, userID, rawLayout, board.CreatedAt, board.UpdatedAt)
	out, err := scanBoard(row)
	if err != nil {
		return domain.Board{}, mapPGError(err)
	}
	return out, nil
}

// UpdateBoard updates an existing board's name, description, type, and layout.
func (s *Store) UpdateBoard(ctx context.Context, board domain.Board) (domain.Board, error) {
	board.Name = strings.TrimSpace(board.Name)
	if board.Name == "" {
		return domain.Board{}, fmt.Errorf("%w: board name is required", domain.ErrValidation)
	}
	if board.Type != "" && !domain.IsValidBoardType(board.Type) {
		return domain.Board{}, fmt.Errorf("%w: invalid board type %q", domain.ErrValidation, board.Type)
	}
	if board.UpdatedAt.IsZero() {
		board.UpdatedAt = time.Now().UTC()
	}

	params := normalizeBoardParameters(board.Parameters)
	rawLayout, err := json.Marshal(params)
	if err != nil {
		return domain.Board{}, fmt.Errorf("marshal board layout: %w", err)
	}

	row := s.pool.QueryRow(ctx, `
		UPDATE boards
		SET board_type  = COALESCE(NULLIF($2, ''), board_type),
		    name        = $3,
		    description = $4,
		    layout      = $5,
		    updated_at  = $6
		WHERE board_id = $1
		RETURNING board_id, board_type, name, description, user_id, team_id, layout, created_at, updated_at
	`, board.ID, board.Type, board.Name, board.Description, rawLayout, board.UpdatedAt)
	out, err := scanBoard(row)
	if err != nil {
		return domain.Board{}, mapPGError(err)
	}
	return out, nil
}

// DeleteBoard removes a board and cascades to any shares referencing it.
func (s *Store) DeleteBoard(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM boards WHERE board_id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// --- Shares CRUD ---

func validateShareParameters(p domain.ShareParameters) error {
	if p.Theme != "" && p.Theme != "light" && p.Theme != "dark" {
		return fmt.Errorf("%w: invalid share theme %q", domain.ErrValidation, p.Theme)
	}
	if len(p.Sections) > domain.MaxShareSectionsKeys {
		return fmt.Errorf("%w: share sections exceed maximum of %d keys", domain.ErrValidation, domain.MaxShareSectionsKeys)
	}
	for k := range p.Sections {
		if !domain.IsValidWebsiteShareSection(k) {
			return fmt.Errorf("%w: invalid share section %q", domain.ErrValidation, k)
		}
	}
	return nil
}

func resolveShareTargets(share *domain.Share) error {
	var setType domain.ShareEntityType
	var setID uuid.UUID
	count := 0

	check := func(t domain.ShareEntityType, ptr *uuid.UUID) {
		if ptr != nil {
			count++
			setType = t
			setID = *ptr
		}
	}
	check(domain.ShareEntityWebsite, share.WebsiteID)
	check(domain.ShareEntityLink, share.LinkID)
	check(domain.ShareEntityPixel, share.PixelID)
	check(domain.ShareEntityBoard, share.BoardID)

	if count > 1 {
		return fmt.Errorf("%w: share must reference exactly one entity", domain.ErrValidation)
	}
	if count == 1 {
		if setID == uuid.Nil {
			return fmt.Errorf("%w: share entity id must not be nil", domain.ErrValidation)
		}
		if share.EntityType != "" && share.EntityType != setType {
			return fmt.Errorf("%w: share entityType %q conflicts with typed FK %q", domain.ErrValidation, share.EntityType, setType)
		}
		if share.EntityID != uuid.Nil && share.EntityID != setID {
			return fmt.Errorf("%w: share entityId conflicts with typed FK", domain.ErrValidation)
		}
		share.EntityType = setType
		share.EntityID = setID
		return nil
	}

	if !share.EntityType.IsValid() || share.EntityID == uuid.Nil {
		return fmt.Errorf("%w: share requires a valid entityType and entityId", domain.ErrValidation)
	}
	idCopy := share.EntityID
	switch share.EntityType {
	case domain.ShareEntityWebsite:
		share.WebsiteID = &idCopy
	case domain.ShareEntityLink:
		share.LinkID = &idCopy
	case domain.ShareEntityPixel:
		share.PixelID = &idCopy
	case domain.ShareEntityBoard:
		share.BoardID = &idCopy
	}
	return nil
}

func shareEntityColumn(entityType domain.ShareEntityType) (string, error) {
	switch entityType {
	case domain.ShareEntityWebsite:
		return "website_id", nil
	case domain.ShareEntityLink:
		return "link_id", nil
	case domain.ShareEntityPixel:
		return "pixel_id", nil
	case domain.ShareEntityBoard:
		return "board_id", nil
	default:
		return "", fmt.Errorf("%w: invalid share entityType %q", domain.ErrValidation, entityType)
	}
}

func scanShare(scanner interface{ Scan(...any) error }) (domain.Share, error) {
	var sh domain.Share
	var rawParams []byte
	if err := scanner.Scan(
		&sh.ID, &sh.Slug, &sh.Name,
		&sh.WebsiteID, &sh.LinkID, &sh.PixelID, &sh.BoardID, &sh.CreatedBy,
		&rawParams, &sh.CreatedAt, &sh.UpdatedAt,
	); err != nil {
		return domain.Share{}, err
	}
	if len(rawParams) > 0 {
		if err := json.Unmarshal(rawParams, &sh.Parameters); err != nil {
			return domain.Share{}, fmt.Errorf("unmarshal share parameters: %w", err)
		}
	}
	switch {
	case sh.WebsiteID != nil:
		sh.EntityType = domain.ShareEntityWebsite
		sh.EntityID = *sh.WebsiteID
	case sh.LinkID != nil:
		sh.EntityType = domain.ShareEntityLink
		sh.EntityID = *sh.LinkID
	case sh.PixelID != nil:
		sh.EntityType = domain.ShareEntityPixel
		sh.EntityID = *sh.PixelID
	case sh.BoardID != nil:
		sh.EntityType = domain.ShareEntityBoard
		sh.EntityID = *sh.BoardID
	}
	return sh, nil
}

// ListSharesByEntity returns all shares targeting a given website, link, pixel, or board.
func (s *Store) ListSharesByEntity(ctx context.Context, entityType domain.ShareEntityType, entityID uuid.UUID) ([]domain.Share, error) {
	col, err := shareEntityColumn(entityType)
	if err != nil {
		return nil, err
	}
	query := fmt.Sprintf(`
		SELECT share_id, slug, name, website_id, link_id, pixel_id, board_id, created_by, parameters, created_at, updated_at
		FROM shares
		WHERE %s = $1
		ORDER BY created_at DESC, name ASC
	`, col)
	rows, err := s.pool.Query(ctx, query, entityID)
	if err != nil {
		return nil, mapPGError(err)
	}
	defer rows.Close()

	out := []domain.Share{}
	for rows.Next() {
		sh, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

// GetShareByID retrieves a share by its primary key.
func (s *Store) GetShareByID(ctx context.Context, id uuid.UUID) (domain.Share, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT share_id, slug, name, website_id, link_id, pixel_id, board_id, created_by, parameters, created_at, updated_at
		FROM shares
		WHERE share_id = $1
	`, id)
	sh, err := scanShare(row)
	if err != nil {
		return domain.Share{}, mapPGError(err)
	}
	return sh, nil
}

// GetShareBySlug retrieves a share by its public slug.
func (s *Store) GetShareBySlug(ctx context.Context, slug string) (domain.Share, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT share_id, slug, name, website_id, link_id, pixel_id, board_id, created_by, parameters, created_at, updated_at
		FROM shares
		WHERE slug = $1
	`, strings.TrimSpace(slug))
	sh, err := scanShare(row)
	if err != nil {
		return domain.Share{}, mapPGError(err)
	}
	return sh, nil
}

// CreateShare inserts a new typed-FK share and returns the persisted record.
func (s *Store) CreateShare(ctx context.Context, share domain.Share) (domain.Share, error) {
	share.Slug = strings.TrimSpace(share.Slug)
	share.Name = strings.TrimSpace(share.Name)
	if share.Slug == "" || share.Name == "" {
		return domain.Share{}, fmt.Errorf("%w: share slug and name are required", domain.ErrValidation)
	}
	if err := validateShareParameters(share.Parameters); err != nil {
		return domain.Share{}, err
	}
	if err := resolveShareTargets(&share); err != nil {
		return domain.Share{}, err
	}
	if share.ID == uuid.Nil {
		share.ID = uuid.New()
	}
	now := time.Now().UTC()
	if share.CreatedAt.IsZero() {
		share.CreatedAt = now
	}
	if share.UpdatedAt.IsZero() {
		share.UpdatedAt = share.CreatedAt
	}

	rawParams, err := json.Marshal(share.Parameters)
	if err != nil {
		return domain.Share{}, fmt.Errorf("marshal share parameters: %w", err)
	}

	row := s.pool.QueryRow(ctx, `
		INSERT INTO shares (share_id, slug, name, website_id, link_id, pixel_id, board_id, created_by, parameters, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING share_id, slug, name, website_id, link_id, pixel_id, board_id, created_by, parameters, created_at, updated_at
	`, share.ID, share.Slug, share.Name, share.WebsiteID, share.LinkID, share.PixelID, share.BoardID, share.CreatedBy, rawParams, share.CreatedAt, share.UpdatedAt)
	out, err := scanShare(row)
	if err != nil {
		return domain.Share{}, mapPGError(err)
	}
	return out, nil
}

// UpdateShare updates an existing share's slug, name, and parameters.
func (s *Store) UpdateShare(ctx context.Context, share domain.Share) (domain.Share, error) {
	share.Slug = strings.TrimSpace(share.Slug)
	share.Name = strings.TrimSpace(share.Name)
	if share.Slug == "" || share.Name == "" {
		return domain.Share{}, fmt.Errorf("%w: share slug and name are required", domain.ErrValidation)
	}
	if err := validateShareParameters(share.Parameters); err != nil {
		return domain.Share{}, err
	}
	if share.UpdatedAt.IsZero() {
		share.UpdatedAt = time.Now().UTC()
	}

	rawParams, err := json.Marshal(share.Parameters)
	if err != nil {
		return domain.Share{}, fmt.Errorf("marshal share parameters: %w", err)
	}

	row := s.pool.QueryRow(ctx, `
		UPDATE shares
		SET slug = $2, name = $3, parameters = $4, updated_at = $5
		WHERE share_id = $1
		RETURNING share_id, slug, name, website_id, link_id, pixel_id, board_id, created_by, parameters, created_at, updated_at
	`, share.ID, share.Slug, share.Name, rawParams, share.UpdatedAt)
	out, err := scanShare(row)
	if err != nil {
		return domain.Share{}, mapPGError(err)
	}
	return out, nil
}

// DeleteShare removes a share by its primary key.
func (s *Store) DeleteShare(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM shares WHERE share_id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// DeleteSharesByEntity removes all shares targeting a given website, link, pixel, or board.
func (s *Store) DeleteSharesByEntity(ctx context.Context, entityType domain.ShareEntityType, entityID uuid.UUID) error {
	col, err := shareEntityColumn(entityType)
	if err != nil {
		return err
	}
	query := fmt.Sprintf(`DELETE FROM shares WHERE %s = $1`, col)
	_, err = s.pool.Exec(ctx, query, entityID)
	return mapPGError(err)
}

// DeleteTeamSharesByCreator removes all shares on team-owned entities created by userID.
func (s *Store) DeleteTeamSharesByCreator(ctx context.Context, teamID, userID uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM shares sh
		WHERE sh.created_by = $2
		  AND (
		      (sh.website_id IS NOT NULL AND EXISTS (SELECT 1 FROM websites w WHERE w.website_id = sh.website_id AND w.team_id = $1))
		      OR (sh.link_id IS NOT NULL AND EXISTS (SELECT 1 FROM links l WHERE l.link_id = sh.link_id AND l.team_id = $1))
		      OR (sh.pixel_id IS NOT NULL AND EXISTS (SELECT 1 FROM pixels p WHERE p.pixel_id = sh.pixel_id AND p.team_id = $1))
		      OR (sh.board_id IS NOT NULL AND EXISTS (SELECT 1 FROM boards b WHERE b.board_id = sh.board_id AND b.team_id = $1))
		  )
	`, teamID, userID)
	return mapPGError(err)
}
