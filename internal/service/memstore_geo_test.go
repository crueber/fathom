package service

import (
	"context"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func TestMemStoreSessionGeoBackfill(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	t.Run("IngestEvents", func(t *testing.T) {
		m := NewMemStore()
		siteID := uuid.New()
		sessionID := uuid.New()

		// Initial event creates session with empty geo and distinct ID.
		if err := m.IngestEvents(ctx, []store.EventEnvelope{
			{
				WebsiteID: siteID,
				SessionID: sessionID,
				VisitID:   uuid.New(),
				URLPath:   "/",
				CreatedAt: now,
			},
		}); err != nil {
			t.Fatalf("initial IngestEvents: %v", err)
		}

		got := m.analyticsSessions[sessionID]
		if got.Country != "" || got.Region != "" || got.City != "" {
			t.Fatalf("expected empty initial geo, got %+v", got)
		}

		// Subsequent event backfills empty Country/Region/City (and DistinctID).
		if err := m.IngestEvents(ctx, []store.EventEnvelope{
			{
				WebsiteID:  siteID,
				SessionID:  sessionID,
				VisitID:    uuid.New(),
				URLPath:    "/pricing",
				Country:    "US",
				Region:     "US-CA",
				City:       "San Jose",
				DistinctID: "user-1",
				CreatedAt:  now.Add(time.Minute),
			},
		}); err != nil {
			t.Fatalf("backfill IngestEvents: %v", err)
		}

		got = m.analyticsSessions[sessionID]
		if got.Country != "US" || got.Region != "US-CA" || got.City != "San Jose" || got.DistinctID != "user-1" {
			t.Fatalf("expected US/US-CA/San Jose and user-1 after backfill, got %+v", got)
		}

		// Subsequent event with different geo does NOT overwrite already-populated US session.
		if err := m.IngestEvents(ctx, []store.EventEnvelope{
			{
				WebsiteID:  siteID,
				SessionID:  sessionID,
				VisitID:    uuid.New(),
				URLPath:    "/docs",
				Country:    "DE",
				Region:     "DE-BE",
				City:       "Berlin",
				DistinctID: "user-2",
				CreatedAt:  now.Add(2 * time.Minute),
			},
		}); err != nil {
			t.Fatalf("second IngestEvents: %v", err)
		}

		got = m.analyticsSessions[sessionID]
		if got.Country != "US" || got.Region != "US-CA" || got.City != "San Jose" || got.DistinctID != "user-1" {
			t.Fatalf("expected US session not to be overwritten, got %+v", got)
		}
	})

	t.Run("IngestIdentify", func(t *testing.T) {
		m := NewMemStore()
		siteID := uuid.New()
		sessionID := uuid.New()

		// Initial identify creates session with empty geo.
		if err := m.IngestIdentify(ctx, []store.IdentifyEnvelope{
			{
				WebsiteID: siteID,
				SessionID: sessionID,
				CreatedAt: now,
			},
		}); err != nil {
			t.Fatalf("initial IngestIdentify: %v", err)
		}

		got := m.analyticsSessions[sessionID]
		if got.Country != "" || got.Region != "" || got.City != "" {
			t.Fatalf("expected empty initial geo, got %+v", got)
		}

		// Subsequent identify backfills empty Country/Region/City (and DistinctID).
		if err := m.IngestIdentify(ctx, []store.IdentifyEnvelope{
			{
				WebsiteID:  siteID,
				SessionID:  sessionID,
				DistinctID: "user-1",
				Country:    "US",
				Region:     "US-CA",
				City:       "San Jose",
				CreatedAt:  now.Add(time.Minute),
			},
		}); err != nil {
			t.Fatalf("backfill IngestIdentify: %v", err)
		}

		got = m.analyticsSessions[sessionID]
		if got.Country != "US" || got.Region != "US-CA" || got.City != "San Jose" || got.DistinctID != "user-1" {
			t.Fatalf("expected US/US-CA/San Jose and user-1 after backfill, got %+v", got)
		}

		// Subsequent identify with different geo does NOT overwrite already-populated US session.
		if err := m.IngestIdentify(ctx, []store.IdentifyEnvelope{
			{
				WebsiteID:  siteID,
				SessionID:  sessionID,
				DistinctID: "user-2",
				Country:    "DE",
				Region:     "DE-BE",
				City:       "Berlin",
				CreatedAt:  now.Add(2 * time.Minute),
			},
		}); err != nil {
			t.Fatalf("second IngestIdentify: %v", err)
		}

		got = m.analyticsSessions[sessionID]
		if got.Country != "US" || got.Region != "US-CA" || got.City != "San Jose" || got.DistinctID != "user-1" {
			t.Fatalf("expected US session not to be overwritten, got %+v", got)
		}
	})
}
