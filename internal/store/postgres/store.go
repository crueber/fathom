package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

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

var (
	_ store.MetadataStore = (*Store)(nil)
	_ pgx.QueryTracer     = (*queryTimeoutTracer)(nil)
	_ pgx.BatchTracer     = (*queryTimeoutTracer)(nil)
)

type queryCancelKey struct{}
type bypassQueryTimeoutKey struct{}

func withBypassQueryTimeout(ctx context.Context) context.Context {
	return context.WithValue(ctx, bypassQueryTimeoutKey{}, true)
}

// queryTimeoutTracer enforces a per-query Go context deadline slightly above PostgreSQL's
// statement_timeout so hung connections fail fast instead of blocking request handlers indefinitely.
type queryTimeoutTracer struct {
	timeout time.Duration
}

func (t *queryTimeoutTracer) applyTimeout(ctx context.Context) context.Context {
	if t == nil || t.timeout <= 0 {
		return ctx
	}
	if bypass, _ := ctx.Value(bypassQueryTimeoutKey{}).(bool); bypass {
		return ctx
	}
	targetDeadline := time.Now().Add(t.timeout)
	if existing, ok := ctx.Deadline(); ok && !existing.After(targetDeadline) {
		return ctx
	}
	qCtx, cancel := context.WithTimeout(ctx, t.timeout)
	return context.WithValue(qCtx, queryCancelKey{}, cancel)
}

func cancelQueryTimeout(ctx context.Context) {
	if cancel, ok := ctx.Value(queryCancelKey{}).(context.CancelFunc); ok && cancel != nil {
		cancel()
	}
}

func (t *queryTimeoutTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return t.applyTimeout(ctx)
}

func (t *queryTimeoutTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	cancelQueryTimeout(ctx)
}

func (t *queryTimeoutTracer) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return t.applyTimeout(ctx)
}

func (t *queryTimeoutTracer) TraceBatchQuery(_ context.Context, _ *pgx.Conn, _ pgx.TraceBatchQueryData) {
}

func (t *queryTimeoutTracer) TraceBatchEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchEndData) {
	cancelQueryTimeout(ctx)
}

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
	if statementTimeoutMS > 0 {
		cfg.ConnConfig.Tracer = &queryTimeoutTracer{
			timeout: time.Duration(statementTimeoutMS)*time.Millisecond + 2*time.Second,
		}
	}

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
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %v", domain.ErrTimeout, err)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "57014", "55P03":
			return fmt.Errorf("%w: %s", domain.ErrTimeout, pgErr.Message)
		case "23505":
			return domain.ErrConflict
		case "23503", "23514", "22001", "22003", "2201B", "2201T", "2201W", "2201X", "23502":
			return domain.ErrValidation
		}
	}
	return err
}
