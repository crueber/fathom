package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func TestSessionGeoBackfillIntegration(t *testing.T) {
	dsn := os.Getenv("FATHOM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("FATHOM_TEST_DATABASE_URL not set; skipping real PostgreSQL integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	st, err := New(ctx, dsn)
	if err != nil {
		t.Fatalf("postgres.New failed: %v", err)
	}
	defer st.Close()

	now := time.Now().UTC().Truncate(time.Microsecond)
	owner := domain.User{
		ID:          uuid.New(),
		OIDCIssuer:  "https://idp.example.com",
		OIDCSubject: "geobackfill-" + uuid.NewString()[:8],
		Username:    "geotest-" + uuid.NewString()[:8],
		Email:       "geobackfill@example.com",
		DisplayName: "Geo Backfill Tester",
		Role:        domain.RoleAdmin,
		Locale:      "en-US",
		Theme:       "dark",
		IsActive:    true,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := st.CreateUser(ctx, owner); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	defer func() { _ = st.DeleteUser(ctx, owner.ID) }()

	site := domain.Website{
		ID:        uuid.New(),
		Name:      "Geo Backfill Site",
		Domain:    "geobackfill.example",
		UserID:    &owner.ID,
		CreatedBy: owner.ID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := st.CreateWebsite(ctx, site); err != nil {
		t.Fatalf("CreateWebsite failed: %v", err)
	}
	defer func() { _ = st.DeleteWebsite(ctx, site.ID) }()

	sessID := uuid.New()
	visitID := uuid.New()

	// 1. Insert initial event with empty Country/Region/City.
	if err := st.IngestEvents(ctx, []store.EventEnvelope{{
		EventID:   uuid.New(),
		WebsiteID: site.ID,
		SessionID: sessID,
		VisitID:   visitID,
		EventType: 1,
		URLPath:   "/step-1",
		Hostname:  "geobackfill.example",
		Browser:   "firefox",
		OS:        "linux",
		Device:    "desktop",
		CreatedAt: now,
	}}); err != nil {
		t.Fatalf("initial IngestEvents failed: %v", err)
	}

	var country, region, city string
	if err := st.pool.QueryRow(ctx, `SELECT BTRIM(country), region, city FROM sessions WHERE session_id = $1`, sessID).
		Scan(&country, &region, &city); err != nil {
		t.Fatalf("query initial session failed: %v", err)
	}
	if country != "" || region != "" || city != "" {
		t.Fatalf("expected empty initial geo fields, got country=%q region=%q city=%q", country, region, city)
	}

	// 2. Subsequent event with populated geo backfills the session row.
	if err := st.IngestEvents(ctx, []store.EventEnvelope{{
		EventID:   uuid.New(),
		WebsiteID: site.ID,
		SessionID: sessID,
		VisitID:   visitID,
		EventType: 1,
		URLPath:   "/step-2",
		Hostname:  "geobackfill.example",
		Browser:   "firefox",
		OS:        "linux",
		Device:    "desktop",
		Country:   "US",
		Region:    "US-CA",
		City:      "San Jose",
		CreatedAt: now.Add(time.Second),
	}}); err != nil {
		t.Fatalf("backfill IngestEvents failed: %v", err)
	}

	if err := st.pool.QueryRow(ctx, `SELECT BTRIM(country), region, city FROM sessions WHERE session_id = $1`, sessID).
		Scan(&country, &region, &city); err != nil {
		t.Fatalf("query backfilled session failed: %v", err)
	}
	if country != "US" || region != "US-CA" || city != "San Jose" {
		t.Fatalf("expected backfilled US/US-CA/San Jose, got country=%q region=%q city=%q", country, region, city)
	}

	// 3. Later event with different geo does NOT overwrite already-populated US row.
	if err := st.IngestEvents(ctx, []store.EventEnvelope{{
		EventID:   uuid.New(),
		WebsiteID: site.ID,
		SessionID: sessID,
		VisitID:   visitID,
		EventType: 1,
		URLPath:   "/step-3",
		Hostname:  "geobackfill.example",
		Browser:   "firefox",
		OS:        "linux",
		Device:    "desktop",
		Country:   "DE",
		Region:    "DE-BE",
		City:      "Berlin",
		CreatedAt: now.Add(2 * time.Second),
	}}); err != nil {
		t.Fatalf("later IngestEvents failed: %v", err)
	}

	if err := st.pool.QueryRow(ctx, `SELECT BTRIM(country), region, city FROM sessions WHERE session_id = $1`, sessID).
		Scan(&country, &region, &city); err != nil {
		t.Fatalf("query final session failed: %v", err)
	}
	if country != "US" || region != "US-CA" || city != "San Jose" {
		t.Fatalf("expected geo fields to remain US/US-CA/San Jose, got country=%q region=%q city=%q", country, region, city)
	}
}
