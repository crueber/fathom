package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (s *Store) CreateTeam(ctx context.Context, team domain.Team, ownerID, memberID uuid.UUID, memberSource string, now time.Time) error {
	if memberSource == "" {
		memberSource = "local"
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO teams (team_id, name, access_code, oidc_group, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6)
	`, team.ID, team.Name, team.AccessCode, nullIfEmpty(team.OIDCGroup), team.CreatedAt, team.UpdatedAt); err != nil {
		return mapPGError(err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO team_users (team_user_id, team_id, user_id, role, source, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
	`, memberID, team.ID, ownerID, string(domain.TeamRoleOwner), memberSource, now, now); err != nil {
		return mapPGError(err)
	}

	return tx.Commit(ctx)
}

func (s *Store) EnsureOIDCTeam(ctx context.Context, team domain.Team) (domain.Team, error) {
	if strings.TrimSpace(team.OIDCGroup) == "" {
		return domain.Team{}, fmt.Errorf("%w: oidc_group is required", domain.ErrValidation)
	}
	var out domain.Team
	var og *string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO teams (team_id, name, access_code, oidc_group, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT (oidc_group) DO UPDATE
		SET name = EXCLUDED.name, updated_at = EXCLUDED.updated_at
		RETURNING team_id, name, access_code, oidc_group, created_at, updated_at
	`, team.ID, team.Name, team.AccessCode, nullIfEmpty(team.OIDCGroup), team.CreatedAt, team.UpdatedAt).
		Scan(&out.ID, &out.Name, &out.AccessCode, &og, &out.CreatedAt, &out.UpdatedAt)
	if og != nil {
		out.OIDCGroup = *og
	}
	return out, mapPGError(err)
}

func scanTeam(row pgx.Row) (domain.Team, error) {
	var t domain.Team
	var og *string
	err := row.Scan(&t.ID, &t.Name, &t.AccessCode, &og, &t.CreatedAt, &t.UpdatedAt)
	if og != nil {
		t.OIDCGroup = *og
	}
	return t, mapPGError(err)
}

func (s *Store) GetTeamByID(ctx context.Context, id uuid.UUID) (domain.Team, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT team_id, name, access_code, oidc_group, created_at, updated_at
		FROM teams WHERE team_id = $1
	`, id)
	return scanTeam(row)
}

func (s *Store) GetTeamByAccessCode(ctx context.Context, accessCode string) (domain.Team, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT team_id, name, access_code, oidc_group, created_at, updated_at
		FROM teams WHERE access_code = $1
	`, accessCode)
	return scanTeam(row)
}

func (s *Store) GetTeamByOIDCGroup(ctx context.Context, oidcGroup string) (domain.Team, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT team_id, name, access_code, oidc_group, created_at, updated_at
		FROM teams WHERE oidc_group = $1
	`, oidcGroup)
	return scanTeam(row)
}

func (s *Store) ListAllTeams(ctx context.Context) ([]domain.TeamWithRole, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT t.team_id, t.name, t.access_code, t.oidc_group, t.created_at, t.updated_at,
		       (SELECT COUNT(*) FROM team_users tu WHERE tu.team_id = t.team_id),
		       (SELECT COUNT(*) FROM websites w WHERE w.team_id = t.team_id)
		FROM teams t
		ORDER BY t.created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.TeamWithRole
	for rows.Next() {
		var item domain.TeamWithRole
		var og *string
		if err := rows.Scan(
			&item.Team.ID, &item.Team.Name, &item.Team.AccessCode, &og,
			&item.Team.CreatedAt, &item.Team.UpdatedAt, &item.MemberCount, &item.WebsiteCount,
		); err != nil {
			return nil, err
		}
		if og != nil {
			item.Team.OIDCGroup = *og
			item.Source = "oidc"
		} else {
			item.Source = "local"
		}
		item.Role = domain.TeamRoleOwner
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) ListTeamsByUser(ctx context.Context, userID uuid.UUID) ([]domain.TeamWithRole, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT t.team_id, t.name, t.access_code, t.oidc_group, t.created_at, t.updated_at,
		       tu.role, tu.source,
		       (SELECT COUNT(*) FROM team_users m WHERE m.team_id = t.team_id),
		       (SELECT COUNT(*) FROM websites w WHERE w.team_id = t.team_id)
		FROM teams t
		JOIN team_users tu ON tu.team_id = t.team_id
		WHERE tu.user_id = $1
		ORDER BY t.name ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.TeamWithRole
	for rows.Next() {
		var item domain.TeamWithRole
		var role string
		var og *string
		if err := rows.Scan(
			&item.Team.ID, &item.Team.Name, &item.Team.AccessCode, &og,
			&item.Team.CreatedAt, &item.Team.UpdatedAt, &role, &item.Source, &item.MemberCount, &item.WebsiteCount,
		); err != nil {
			return nil, err
		}
		if og != nil {
			item.Team.OIDCGroup = *og
		}
		item.Role = domain.TeamRole(role)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) UpdateTeam(ctx context.Context, id uuid.UUID, name, accessCode string, updatedAt time.Time) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE teams SET name = $2, access_code = $3, updated_at = $4
		WHERE team_id = $1
	`, id, name, accessCode, updatedAt)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) DeleteTeam(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM teams WHERE team_id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) GetTeamMember(ctx context.Context, teamID, userID uuid.UUID) (domain.TeamMember, error) {
	var m domain.TeamMember
	var role string
	err := s.pool.QueryRow(ctx, `
		SELECT tu.team_user_id, tu.team_id, tu.user_id, u.username, u.email, u.display_name, tu.role, tu.source, tu.created_at, tu.updated_at
		FROM team_users tu
		JOIN users u ON u.user_id = tu.user_id
		WHERE tu.team_id = $1 AND tu.user_id = $2
	`, teamID, userID).Scan(&m.ID, &m.TeamID, &m.UserID, &m.Username, &m.Email, &m.DisplayName, &role, &m.Source, &m.CreatedAt, &m.UpdatedAt)
	m.Role = domain.TeamRole(role)
	return m, mapPGError(err)
}

func (s *Store) ListTeamMembers(ctx context.Context, teamID uuid.UUID) ([]domain.TeamMember, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT tu.team_user_id, tu.team_id, tu.user_id, u.username, u.email, u.display_name, tu.role, tu.source, tu.created_at, tu.updated_at
		FROM team_users tu
		JOIN users u ON u.user_id = tu.user_id
		WHERE tu.team_id = $1
		ORDER BY tu.created_at ASC
	`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.TeamMember
	for rows.Next() {
		var m domain.TeamMember
		var role string
		if err := rows.Scan(&m.ID, &m.TeamID, &m.UserID, &m.Username, &m.Email, &m.DisplayName, &role, &m.Source, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		m.Role = domain.TeamRole(role)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) CreateTeamMember(ctx context.Context, member domain.TeamMember) error {
	src := member.Source
	if src == "" {
		src = "local"
	}
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO team_users (team_user_id, team_id, user_id, role, source, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (team_id, user_id) DO NOTHING
	`, member.ID, member.TeamID, member.UserID, string(member.Role), src, member.CreatedAt, member.UpdatedAt)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrConflict
	}
	return nil
}

func (s *Store) UpsertTeamMember(ctx context.Context, member domain.TeamMember) error {
	src := member.Source
	if src == "" {
		src = "local"
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO team_users (team_user_id, team_id, user_id, role, source, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (team_id, user_id) DO UPDATE
		SET role = EXCLUDED.role, source = EXCLUDED.source, updated_at = EXCLUDED.updated_at
	`, member.ID, member.TeamID, member.UserID, string(member.Role), src, member.CreatedAt, member.UpdatedAt)
	return mapPGError(err)
}

func (s *Store) UpdateTeamMemberRole(ctx context.Context, teamID, userID uuid.UUID, role domain.TeamRole, updatedAt time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var lockedTeamID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT team_id FROM teams WHERE team_id = $1 FOR UPDATE`, teamID).Scan(&lockedTeamID); err != nil {
		return mapPGError(err)
	}

	var currentRole string
	if err := tx.QueryRow(ctx, `
		SELECT role FROM team_users WHERE team_id = $1 AND user_id = $2 FOR UPDATE
	`, teamID, userID).Scan(&currentRole); err != nil {
		return mapPGError(err)
	}

	if currentRole == string(domain.TeamRoleOwner) && role != domain.TeamRoleOwner {
		var otherActiveOwners int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*)
			FROM team_users tu
			JOIN users u ON u.user_id = tu.user_id
			WHERE tu.team_id = $1
			  AND tu.user_id <> $2
			  AND tu.role = 'team-owner'
			  AND u.is_active = TRUE
		`, teamID, userID).Scan(&otherActiveOwners); err != nil {
			return mapPGError(err)
		}
		if otherActiveOwners == 0 {
			return fmt.Errorf("%w: cannot remove or demote the last team owner", domain.ErrConflict)
		}
	}

	tag, err := tx.Exec(ctx, `
		UPDATE team_users SET role = $3, updated_at = $4
		WHERE team_id = $1 AND user_id = $2
	`, teamID, userID, string(role), updatedAt)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return tx.Commit(ctx)
}

func (s *Store) DeleteTeamMember(ctx context.Context, teamID, userID uuid.UUID) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var lockedTeamID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT team_id FROM teams WHERE team_id = $1 FOR UPDATE`, teamID).Scan(&lockedTeamID); err != nil {
		return mapPGError(err)
	}

	var currentRole string
	if err := tx.QueryRow(ctx, `
		SELECT role FROM team_users WHERE team_id = $1 AND user_id = $2 FOR UPDATE
	`, teamID, userID).Scan(&currentRole); err != nil {
		return mapPGError(err)
	}

	if currentRole == string(domain.TeamRoleOwner) {
		var otherActiveOwners int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*)
			FROM team_users tu
			JOIN users u ON u.user_id = tu.user_id
			WHERE tu.team_id = $1
			  AND tu.user_id <> $2
			  AND tu.role = 'team-owner'
			  AND u.is_active = TRUE
		`, teamID, userID).Scan(&otherActiveOwners); err != nil {
			return mapPGError(err)
		}
		if otherActiveOwners == 0 {
			return fmt.Errorf("%w: cannot remove or demote the last team owner", domain.ErrConflict)
		}
	}

	tag, err := tx.Exec(ctx, `DELETE FROM team_users WHERE team_id = $1 AND user_id = $2`, teamID, userID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return tx.Commit(ctx)
}

// SyncUserOIDCTeams adds missing OIDC-sourced memberships and removes revoked OIDC memberships
// without modifying any locally managed ('local') memberships.
func (s *Store) SyncUserOIDCTeams(ctx context.Context, userID uuid.UUID, desiredTeamIDs []uuid.UUID, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if len(desiredTeamIDs) == 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM team_users WHERE user_id = $1 AND source = 'oidc'`, userID); err != nil {
			return mapPGError(err)
		}
	} else {
		if _, err := tx.Exec(ctx, `
			DELETE FROM team_users
			WHERE user_id = $1 AND source = 'oidc' AND NOT (team_id = ANY($2::uuid[]))
		`, userID, desiredTeamIDs); err != nil {
			return mapPGError(err)
		}

		var userRole string
		if err := tx.QueryRow(ctx, `SELECT role FROM users WHERE user_id = $1`, userID).Scan(&userRole); err != nil {
			return mapPGError(err)
		}
		teamRole := domain.TeamRoleMember
		if domain.GlobalRole(userRole) == domain.RoleViewOnly {
			teamRole = domain.TeamRoleViewOnly
		}

		for _, tid := range desiredTeamIDs {
			if _, err := tx.Exec(ctx, `
				INSERT INTO team_users (team_user_id, team_id, user_id, role, source, created_at, updated_at)
				VALUES ($1, $2, $3, $4, 'oidc', $5, $6)
				ON CONFLICT (team_id, user_id) DO UPDATE
				SET role = EXCLUDED.role, updated_at = EXCLUDED.updated_at
				WHERE team_users.source = 'oidc'
			`, uuid.New(), tid, userID, string(teamRole), now, now); err != nil {
				return mapPGError(err)
			}
		}
	}

	return tx.Commit(ctx)
}
