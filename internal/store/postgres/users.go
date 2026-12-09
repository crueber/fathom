package postgres

import (
	"context"
	"encoding/json"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (s *Store) CountUsers(ctx context.Context) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(ctx context.Context, user domain.User) error {
	groupsJSON, err := json.Marshal(user.OIDCGroups)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO users (
			user_id, oidc_issuer, oidc_subject, username, email, display_name,
			role, oidc_groups, locale, theme, is_active, last_login_at, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
	`,
		user.ID, user.OIDCIssuer, user.OIDCSubject, user.Username, user.Email, user.DisplayName,
		string(user.Role), groupsJSON, user.Locale, user.Theme, user.IsActive, user.LastLoginAt,
		user.CreatedAt, user.UpdatedAt,
	)
	return mapPGError(err)
}

func scanUser(row pgx.Row) (domain.User, error) {
	var u domain.User
	var role string
	var groupsJSON []byte
	err := row.Scan(
		&u.ID, &u.OIDCIssuer, &u.OIDCSubject, &u.Username, &u.Email, &u.DisplayName,
		&role, &groupsJSON, &u.Locale, &u.Theme, &u.IsActive, &u.LastLoginAt,
		&u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return u, mapPGError(err)
	}
	u.Role = domain.GlobalRole(role)
	if len(groupsJSON) > 0 {
		_ = json.Unmarshal(groupsJSON, &u.OIDCGroups)
	}
	return u, nil
}

const userSelectCols = `
	user_id, oidc_issuer, oidc_subject, username, email, display_name,
	role, oidc_groups, locale, theme, is_active, last_login_at, created_at, updated_at
`

func (s *Store) GetUserByID(ctx context.Context, id uuid.UUID) (domain.User, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+userSelectCols+` FROM users WHERE user_id = $1`, id)
	return scanUser(row)
}

func (s *Store) GetUserByOIDC(ctx context.Context, issuer, subject string) (domain.User, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+userSelectCols+` FROM users WHERE oidc_issuer = $1 AND oidc_subject = $2`, issuer, subject)
	return scanUser(row)
}

func (s *Store) GetUserByUsername(ctx context.Context, username string) (domain.User, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+userSelectCols+` FROM users WHERE username = $1`, username)
	return scanUser(row)
}

func (s *Store) ListUsers(ctx context.Context) ([]domain.User, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+userSelectCols+` FROM users ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) UpdateUserLogin(ctx context.Context, user domain.User) error {
	groupsJSON, err := json.Marshal(user.OIDCGroups)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE users
		SET username = $2, email = $3, display_name = $4, role = $5,
		    oidc_groups = $6, last_login_at = $7, updated_at = $8
		WHERE user_id = $1
	`, user.ID, user.Username, user.Email, user.DisplayName, string(user.Role), groupsJSON, user.LastLoginAt, user.UpdatedAt)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) UpdateUserProfile(ctx context.Context, id uuid.UUID, displayName, locale, theme string, updatedAt time.Time) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE users SET display_name = $2, locale = $3, theme = $4, updated_at = $5
		WHERE user_id = $1
	`, id, displayName, locale, theme, updatedAt)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) UpdateUserActive(ctx context.Context, id uuid.UUID, active bool, updatedAt time.Time) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE users SET is_active = $2, updated_at = $3
		WHERE user_id = $1
	`, id, active, updatedAt)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) DeleteUser(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM users WHERE user_id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}
