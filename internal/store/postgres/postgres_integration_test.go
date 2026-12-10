package postgres

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

func TestPostgresStoreIntegration(t *testing.T) {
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

	// Idempotent second migration pass
	if err := Migrate(ctx, st.pool); err != nil {
		t.Fatalf("second Migrate failed: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	u1 := domain.User{
		ID: uuid.New(), OIDCIssuer: "https://idp.example.com", OIDCSubject: "sub-" + uuid.NewString()[:8],
		Username: "pgtest-" + uuid.NewString()[:8], Email: "alice@example.com", DisplayName: "Alice",
		Role: domain.RoleAdmin, OIDCGroups: []string{"fathom-admins"}, Locale: "en-US", Theme: "dark",
		IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateUser(ctx, u1); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	defer func() { _ = st.DeleteUser(ctx, u1.ID) }()

	// Duplicate (oidc_issuer, oidc_subject) should return ErrConflict
	if err := st.CreateUser(ctx, domain.User{
		ID: uuid.New(), OIDCIssuer: u1.OIDCIssuer, OIDCSubject: u1.OIDCSubject,
		Username: "other-" + uuid.NewString()[:8], Role: domain.RoleUser,
		Locale: "en-US", Theme: "dark", IsActive: true, CreatedAt: now, UpdatedAt: now,
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate OIDC identity, got %v", err)
	}

	// OIDC-synced team + local team + Website ownership CHECK + Cascade Delete
	oidcTeam, err := st.EnsureOIDCTeam(ctx, domain.Team{
		ID: uuid.New(), Name: "ops", AccessCode: "OIDC-" + uuid.NewString()[:8],
		OIDCGroup: "fathom-team-ops", CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("EnsureOIDCTeam failed: %v", err)
	}
	if err := st.SyncUserOIDCTeams(ctx, u1.ID, []uuid.UUID{oidcTeam.ID}, now); err != nil {
		t.Fatalf("SyncUserOIDCTeams add failed: %v", err)
	}

	personalSite := domain.Website{
		ID: uuid.New(), Name: "Personal", Domain: "personal.example",
		UserID: &u1.ID, CreatedBy: u1.ID, CreatedAt: now, UpdatedAt: now,
	}
	teamSite := domain.Website{
		ID: uuid.New(), Name: "Team Site", Domain: "team.example",
		TeamID: &oidcTeam.ID, CreatedBy: u1.ID, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateWebsite(ctx, personalSite); err != nil {
		t.Fatalf("CreateWebsite personal failed: %v", err)
	}
	if err := st.CreateWebsite(ctx, teamSite); err != nil {
		t.Fatalf("CreateWebsite team failed: %v", err)
	}

	// Both user_id and team_id set violates CHECK constraint -> ErrValidation
	if err := st.CreateWebsite(ctx, domain.Website{
		ID: uuid.New(), Name: "Invalid", Domain: "bad.example",
		UserID: &u1.ID, TeamID: &oidcTeam.ID, CreatedBy: u1.ID, CreatedAt: now, UpdatedAt: now,
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation on dual-owner website, got %v", err)
	}

	if err := st.SetWebsitePinned(ctx, u1.ID, teamSite.ID, true, now); err != nil {
		t.Fatalf("SetWebsitePinned failed: %v", err)
	}

	sites, err := st.ListAccessibleWebsites(ctx, u1.ID, false)
	if err != nil {
		t.Fatalf("ListAccessibleWebsites failed: %v", err)
	}
	if len(sites) != 2 || !sites[0].Pinned || sites[0].Website.ID != teamSite.ID {
		t.Fatalf("expected pinned OIDC team site first across 2 accessible sites, got %+v", sites)
	}

	// Revoking OIDC team removes OIDC membership
	if err := st.SyncUserOIDCTeams(ctx, u1.ID, nil, now); err != nil {
		t.Fatalf("SyncUserOIDCTeams revoke failed: %v", err)
	}
	sitesAfterRevoke, err := st.ListAccessibleWebsites(ctx, u1.ID, false)
	if err != nil || len(sitesAfterRevoke) != 1 || sitesAfterRevoke[0].Website.ID != personalSite.ID {
		t.Fatalf("expected only personal site after OIDC team revocation, got %+v err=%v", sitesAfterRevoke, err)
	}

	// Real FK cascade: deleting team cascades to teamSite & team_users
	if err := st.DeleteTeam(ctx, oidcTeam.ID); err != nil {
		t.Fatalf("DeleteTeam failed: %v", err)
	}
	if _, err := st.GetWebsiteByID(ctx, teamSite.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected teamSite cascade delete -> ErrNotFound, got %v", err)
	}

	// Verify DB timeouts, transactional SetAppSettings, CreateTeamMember, and FOR UPDATE last-owner guard.
	stTimeout, err := NewWithTimeout(ctx, dsn, 12345)
	if err != nil {
		t.Fatalf("NewWithTimeout failed: %v", err)
	}
	defer stTimeout.Close()
	var stmtTO, lockTO, idleTO string
	if err := stTimeout.pool.QueryRow(ctx, `SELECT current_setting('statement_timeout'), current_setting('lock_timeout'), current_setting('idle_in_transaction_session_timeout')`).
		Scan(&stmtTO, &lockTO, &idleTO); err != nil {
		t.Fatalf("query timeout settings failed: %v", err)
	}
	if stmtTO == "" || stmtTO == "0" || lockTO == "" || lockTO == "0" || idleTO == "" || idleTO == "0" {
		t.Fatalf("expected non-zero timeout settings, got statement=%q lock=%q idle=%q", stmtTO, lockTO, idleTO)
	}

	if err := st.SetAppSettings(ctx, map[string]string{
		"sso.test_k1": "v1",
		"sso.test_k2": "v2",
	}); err != nil {
		t.Fatalf("SetAppSettings failed: %v", err)
	}
	defer func() {
		_, _ = st.pool.Exec(ctx, `DELETE FROM app_setting WHERE key IN ('sso.test_k1', 'sso.test_k2')`)
	}()
	if v1, ok, err := st.GetAppSetting(ctx, "sso.test_k1"); err != nil || !ok || v1 != "v1" {
		t.Fatalf("unexpected GetAppSetting(sso.test_k1): ok=%v v=%q err=%v", ok, v1, err)
	}

	// Concurrent last-owner demotion guard via SELECT ... FOR UPDATE.
	u2 := domain.User{
		ID: uuid.New(), OIDCIssuer: "https://idp.example.com", OIDCSubject: "sub2-" + uuid.NewString()[:8],
		Username: "pgtest2-" + uuid.NewString()[:8], Role: domain.RoleUser,
		Locale: "en-US", Theme: "dark", IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateUser(ctx, u2); err != nil {
		t.Fatalf("CreateUser(u2) failed: %v", err)
	}
	defer func() { _ = st.DeleteUser(ctx, u2.ID) }()

	raceTeam := domain.Team{
		ID: uuid.New(), Name: "Race Team", AccessCode: "RACE-" + uuid.NewString()[:8], CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateTeam(ctx, raceTeam, u1.ID, uuid.New(), "local", now); err != nil {
		t.Fatalf("CreateTeam(raceTeam) failed: %v", err)
	}
	defer func() { _ = st.DeleteTeam(ctx, raceTeam.ID) }()

	// CreateTeamMember rejects duplicate member with ErrConflict.
	if err := st.CreateTeamMember(ctx, domain.TeamMember{
		ID: uuid.New(), TeamID: raceTeam.ID, UserID: u1.ID, Role: domain.TeamRoleMember, Source: "local", CreatedAt: now, UpdatedAt: now,
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict from CreateTeamMember on existing owner, got %v", err)
	}

	if err := st.CreateTeamMember(ctx, domain.TeamMember{
		ID: uuid.New(), TeamID: raceTeam.ID, UserID: u2.ID, Role: domain.TeamRoleOwner, Source: "local", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateTeamMember(u2 owner) failed: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, targetID := range []uuid.UUID{u1.ID, u2.ID} {
		wg.Add(1)
		go func(uid uuid.UUID) {
			defer wg.Done()
			errs <- st.UpdateTeamMemberRole(ctx, raceTeam.ID, uid, domain.TeamRoleMember, now)
		}(targetID)
	}
	wg.Wait()
	close(errs)

	var okCount, conflictCount int
	for e := range errs {
		if e == nil {
			okCount++
		} else if errors.Is(e, domain.ErrConflict) {
			conflictCount++
		} else {
			t.Fatalf("unexpected concurrent UpdateTeamMemberRole error: %v", e)
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("expected exactly 1 success and 1 ErrConflict on concurrent last-owner demotion, got ok=%d conflict=%d", okCount, conflictCount)
	}

	// SearchUsersForTeam matches active non-members by display_name/username/email, escapes LIKE wildcards, and respects limit.
	uSearch := domain.User{
		ID: uuid.New(), OIDCIssuer: "https://id.example.com", OIDCSubject: "pg-search-" + uuid.NewString()[:8],
		Username: "search_target", Email: "100%_real@example.com", DisplayName: "Target Searcher",
		Role: domain.RoleUser, Locale: "en-US", Theme: "dark", IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateUser(ctx, uSearch); err != nil {
		t.Fatalf("CreateUser(uSearch) failed: %v", err)
	}
	defer func() { _ = st.DeleteUser(ctx, uSearch.ID) }()

	uInactive := domain.User{
		ID: uuid.New(), OIDCIssuer: "https://id.example.com", OIDCSubject: "pg-inact-" + uuid.NewString()[:8],
		Username: "search_inactive", Email: "search_inactive@example.com", DisplayName: "Inactive Searcher",
		Role: domain.RoleUser, Locale: "en-US", Theme: "dark", IsActive: false, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateUser(ctx, uInactive); err != nil {
		t.Fatalf("CreateUser(uInactive) failed: %v", err)
	}
	defer func() { _ = st.DeleteUser(ctx, uInactive.ID) }()

	found, err := st.SearchUsersForTeam(ctx, raceTeam.ID, "100%_", 10)
	if err != nil {
		t.Fatalf("SearchUsersForTeam(100%%_) failed: %v", err)
	}
	if len(found) != 1 || found[0].ID != uSearch.ID {
		t.Fatalf("SearchUsersForTeam(100%%_) = %+v, want [%s]", found, uSearch.ID)
	}
	foundByName, err := st.SearchUsersForTeam(ctx, raceTeam.ID, "searcher", 10)
	if err != nil {
		t.Fatalf("SearchUsersForTeam(searcher) failed: %v", err)
	}
	if len(foundByName) != 1 || foundByName[0].ID != uSearch.ID {
		t.Fatalf("SearchUsersForTeam(searcher) = %+v, want [%s] (excluding inactive & existing members)", foundByName, uSearch.ID)
	}
}

func TestPostgresPoolTimeoutRuntimeParams(t *testing.T) {
	dsn := os.Getenv("FATHOM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("FATHOM_TEST_DATABASE_URL not set; skipping real PostgreSQL integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	stTimeout, err := NewWithTimeout(ctx, dsn, 12345)
	if err != nil {
		t.Fatalf("NewWithTimeout(12345) failed: %v", err)
	}
	defer stTimeout.Close()

	var stmtTO, lockTO, idleTO string
	if err := stTimeout.pool.QueryRow(ctx, `SELECT current_setting('statement_timeout'), current_setting('lock_timeout'), current_setting('idle_in_transaction_session_timeout')`).
		Scan(&stmtTO, &lockTO, &idleTO); err != nil {
		t.Fatalf("query timeout settings failed: %v", err)
	}
	if stmtTO != "12345ms" || lockTO != "5s" || idleTO != "15s" {
		t.Fatalf("unexpected timeout settings: got statement=%q lock=%q idle=%q, want 12345ms / 5s / 15s", stmtTO, lockTO, idleTO)
	}

	stFast, err := NewWithTimeout(ctx, dsn, 150)
	if err != nil {
		t.Fatalf("NewWithTimeout(150) failed: %v", err)
	}
	defer stFast.Close()

	if err := Migrate(ctx, stFast.pool); err != nil {
		t.Fatalf("Migrate under 150ms pool timeout failed: %v", err)
	}

	_, sleepErr := stFast.pool.Exec(ctx, `SELECT pg_sleep(1)`)
	if sleepErr == nil {
		t.Fatal("expected pg_sleep(1) to be canceled under 150ms statement_timeout")
	}
	if mapped := mapPGError(sleepErr); !errors.Is(mapped, domain.ErrTimeout) {
		t.Fatalf("expected mapPGError(pg_sleep) -> domain.ErrTimeout, got %v (raw=%v)", mapped, sleepErr)
	}
}
