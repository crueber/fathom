package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultStatementTimeoutMS       = 15000
	defaultLockTimeoutMS            = "5000"
	defaultIdleInTxSessionTimeoutMS = "15000"
)

var _ store.MetadataStore = (*Store)(nil)

// Store implements store.MetadataStore backed by PostgreSQL via pgxpool.
type Store struct {
	pool *pgxpool.Pool
}

// New opens a pgx connection pool with default timeouts, verifies connectivity, and runs embedded migrations.
func New(ctx context.Context, databaseURL string) (*Store, error) {
	return NewWithTimeout(ctx, databaseURL, defaultStatementTimeoutMS)
}

// NewWithTimeout opens a pgx connection pool with explicit statement_timeout (ms), lock_timeout,
// and idle_in_transaction_session_timeout runtime parameters, verifies connectivity, and runs embedded migrations.
func NewWithTimeout(ctx context.Context, databaseURL string, statementTimeoutMS int) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = make(map[string]string)
	}
	if statementTimeoutMS < 0 {
		statementTimeoutMS = defaultStatementTimeoutMS
	}
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = strconv.Itoa(statementTimeoutMS)
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = defaultLockTimeoutMS
	cfg.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"] = defaultIdleInTxSessionTimeoutMS

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect database: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	if err := Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Close closes the underlying connection pool.
func (s *Store) Close() {
	s.pool.Close()
}

// Ping verifies database reachability.
func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

// GetAppSetting retrieves a global application setting by key.
func (s *Store) GetAppSetting(ctx context.Context, key string) (string, bool, error) {
	var val string
	err := s.pool.QueryRow(ctx, `SELECT value FROM app_setting WHERE key = $1`, key).Scan(&val)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

// SetAppSetting upserts a global application setting.
func (s *Store) SetAppSetting(ctx context.Context, key, value string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO app_setting (key, value, updated_at)
		VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
	`, key, value)
	return err
}

// SetAppSettings atomically upserts multiple global application settings inside a single transaction.
func (s *Store) SetAppSettings(ctx context.Context, settings map[string]string) error {
	if len(settings) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	keys := make([]string, 0, len(settings))
	for k := range settings {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	for _, k := range keys {
		if _, err := tx.Exec(ctx, `
			INSERT INTO app_setting (key, value, updated_at)
			VALUES ($1, $2, NOW())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
		`, k, settings[k]); err != nil {
			return mapPGError(err)
		}
	}
	return tx.Commit(ctx)
}

// GetAppSettingsByPrefix returns all app_setting rows matching a key prefix.
func (s *Store) GetAppSettingsByPrefix(ctx context.Context, prefix string) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT key, value FROM app_setting WHERE key LIKE $1`, prefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func mapPGError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return domain.ErrConflict
		case "23503", "23514", "22001", "22003", "2201B", "2201T", "2201W", "2201X", "23502":
			return domain.ErrValidation
		}
	}
	return err
}
