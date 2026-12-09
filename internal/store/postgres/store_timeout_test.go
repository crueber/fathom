package postgres

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestMapPGErrorTimeout(t *testing.T) {
	t.Run("nil error returns nil", func(t *testing.T) {
		if err := mapPGError(nil); err != nil {
			t.Fatalf("expected nil, got %v", err)
		}
	})

	t.Run("context deadline exceeded maps to ErrTimeout", func(t *testing.T) {
		err := mapPGError(context.DeadlineExceeded)
		if !errors.Is(err, domain.ErrTimeout) {
			t.Fatalf("expected domain.ErrTimeout, got %v", err)
		}

		wrapped := mapPGError(fmt.Errorf("query failed: %w", context.DeadlineExceeded))
		if !errors.Is(wrapped, domain.ErrTimeout) {
			t.Fatalf("expected wrapped domain.ErrTimeout, got %v", wrapped)
		}
	})

	t.Run("57014 statement timeout maps to ErrTimeout", func(t *testing.T) {
		pgErr := &pgconn.PgError{
			Code:    "57014",
			Message: "canceling statement due to statement timeout",
		}
		err := mapPGError(pgErr)
		if !errors.Is(err, domain.ErrTimeout) {
			t.Fatalf("expected domain.ErrTimeout for 57014, got %v", err)
		}
	})

	t.Run("55P03 lock timeout maps to ErrTimeout", func(t *testing.T) {
		pgErr := &pgconn.PgError{
			Code:    "55P03",
			Message: "canceling statement due to lock timeout",
		}
		err := mapPGError(pgErr)
		if !errors.Is(err, domain.ErrTimeout) {
			t.Fatalf("expected domain.ErrTimeout for 55P03, got %v", err)
		}
	})

	t.Run("other sentinel mappings remain intact", func(t *testing.T) {
		if err := mapPGError(pgx.ErrNoRows); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected domain.ErrNotFound, got %v", err)
		}
		if err := mapPGError(&pgconn.PgError{Code: "23505"}); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("expected domain.ErrConflict, got %v", err)
		}
	})
}

func TestQueryTimeoutTracer(t *testing.T) {
	t.Run("propagates timeout deadline and cancels on TraceQueryEnd", func(t *testing.T) {
		tracer := &queryTimeoutTracer{timeout: 2 * time.Second}
		qCtx := tracer.TraceQueryStart(context.Background(), nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})

		deadline, ok := qCtx.Deadline()
		if !ok {
			t.Fatal("expected derived query context to have a deadline")
		}
		rem := time.Until(deadline)
		if rem <= 0 || rem > 2*time.Second+100*time.Millisecond {
			t.Fatalf("unexpected remaining deadline: %v", rem)
		}
		if qCtx.Err() != nil {
			t.Fatalf("expected active context before TraceQueryEnd, got %v", qCtx.Err())
		}

		tracer.TraceQueryEnd(qCtx, nil, pgx.TraceQueryEndData{})
		if !errors.Is(qCtx.Err(), context.Canceled) {
			t.Fatalf("expected context.Canceled after TraceQueryEnd, got %v", qCtx.Err())
		}
	})

	t.Run("propagates timeout deadline and cancels on TraceBatchEnd", func(t *testing.T) {
		tracer := &queryTimeoutTracer{timeout: 2 * time.Second}
		bCtx := tracer.TraceBatchStart(context.Background(), nil, pgx.TraceBatchStartData{})

		deadline, ok := bCtx.Deadline()
		if !ok {
			t.Fatal("expected derived batch context to have a deadline")
		}
		if rem := time.Until(deadline); rem <= 0 || rem > 2*time.Second+100*time.Millisecond {
			t.Fatalf("unexpected remaining batch deadline: %v", rem)
		}

		tracer.TraceBatchQuery(bCtx, nil, pgx.TraceBatchQueryData{})
		if bCtx.Err() != nil {
			t.Fatalf("expected active batch context before TraceBatchEnd, got %v", bCtx.Err())
		}

		tracer.TraceBatchEnd(bCtx, nil, pgx.TraceBatchEndData{})
		if !errors.Is(bCtx.Err(), context.Canceled) {
			t.Fatalf("expected context.Canceled after TraceBatchEnd, got %v", bCtx.Err())
		}
	})

	t.Run("preserves earlier caller deadline", func(t *testing.T) {
		tracer := &queryTimeoutTracer{timeout: 5 * time.Second}
		parent, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()

		parentDeadline, _ := parent.Deadline()

		qCtx := tracer.TraceQueryStart(parent, nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
		qDeadline, ok := qCtx.Deadline()
		if !ok {
			t.Fatal("expected deadline on query context")
		}
		if !qDeadline.Equal(parentDeadline) {
			t.Fatalf("expected earlier parent deadline %v to be preserved, got %v", parentDeadline, qDeadline)
		}
		tracer.TraceQueryEnd(qCtx, nil, pgx.TraceQueryEndData{})
		if parent.Err() != nil {
			t.Fatalf("expected TraceQueryEnd not to cancel parent context, got %v", parent.Err())
		}

		bCtx := tracer.TraceBatchStart(parent, nil, pgx.TraceBatchStartData{})
		bDeadline, ok := bCtx.Deadline()
		if !ok {
			t.Fatal("expected deadline on batch context")
		}
		if !bDeadline.Equal(parentDeadline) {
			t.Fatalf("expected earlier parent deadline %v to be preserved for batch, got %v", parentDeadline, bDeadline)
		}
		tracer.TraceBatchEnd(bCtx, nil, pgx.TraceBatchEndData{})
		if parent.Err() != nil {
			t.Fatalf("expected TraceBatchEnd not to cancel parent context, got %v", parent.Err())
		}
	})

	t.Run("tightens later caller deadline without cancelling parent", func(t *testing.T) {
		tracer := &queryTimeoutTracer{timeout: 150 * time.Millisecond}
		parent, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		qCtx := tracer.TraceQueryStart(parent, nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
		qDeadline, _ := qCtx.Deadline()
		if time.Until(qDeadline) > 500*time.Millisecond {
			t.Fatalf("expected tightened deadline <= 500ms, got %v", time.Until(qDeadline))
		}

		tracer.TraceQueryEnd(qCtx, nil, pgx.TraceQueryEndData{})
		if !errors.Is(qCtx.Err(), context.Canceled) {
			t.Fatalf("expected derived query context canceled, got %v", qCtx.Err())
		}
		if parent.Err() != nil {
			t.Fatalf("expected parent context to remain active, got %v", parent.Err())
		}
	})

	t.Run("migration bypass and zero timeout leave context unchanged", func(t *testing.T) {
		tracer := &queryTimeoutTracer{timeout: 2 * time.Second}
		bypassCtx := withBypassQueryTimeout(context.Background())
		if got := tracer.TraceQueryStart(bypassCtx, nil, pgx.TraceQueryStartData{}); got != bypassCtx {
			t.Fatal("expected bypass context to remain unchanged")
		}

		zeroTracer := &queryTimeoutTracer{timeout: 0}
		bg := context.Background()
		if got := zeroTracer.TraceQueryStart(bg, nil, pgx.TraceQueryStartData{}); got != bg {
			t.Fatal("expected zero-timeout tracer to return context unchanged")
		}
	})
}
