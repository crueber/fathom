package postgres

import (
	"context"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

func (s *Store) CreateAPIKey(ctx context.Context, key domain.APIKey) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO api_keys (api_key_id, user_id, name, key_prefix, key_hash, last_used_at, expires_at, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
	`, key.ID, key.UserID, key.Name, key.KeyPrefix, key.KeyHash, key.LastUsedAt, key.ExpiresAt, key.CreatedAt)
	return mapPGError(err)
}

func (s *Store) GetAPIKeyByHash(ctx context.Context, keyHash string) (domain.APIKey, error) {
	var k domain.APIKey
	err := s.pool.QueryRow(ctx, `
		SELECT api_key_id, user_id, name, key_prefix, key_hash, last_used_at, expires_at, created_at
		FROM api_keys
		WHERE key_hash = $1
	`, keyHash).Scan(&k.ID, &k.UserID, &k.Name, &k.KeyPrefix, &k.KeyHash, &k.LastUsedAt, &k.ExpiresAt, &k.CreatedAt)
	return k, mapPGError(err)
}

func (s *Store) ListAPIKeysByUser(ctx context.Context, userID uuid.UUID) ([]domain.APIKey, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT api_key_id, user_id, name, key_prefix, key_hash, last_used_at, expires_at, created_at
		FROM api_keys
		WHERE user_id = $1
		ORDER BY created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.APIKey
	for rows.Next() {
		var k domain.APIKey
		if err := rows.Scan(&k.ID, &k.UserID, &k.Name, &k.KeyPrefix, &k.KeyHash, &k.LastUsedAt, &k.ExpiresAt, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) TouchAPIKey(ctx context.Context, id uuid.UUID, usedAt time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE api_keys SET last_used_at = $2 WHERE api_key_id = $1`, id, usedAt)
	return err
}

func (s *Store) DeleteAPIKey(ctx context.Context, id, userID uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM api_keys WHERE api_key_id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}
