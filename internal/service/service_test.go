package service

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/google/uuid"
)

func baseConfig() config.Config {
	return config.Config{
		Addr:          ":8080",
		BaseURL:       "https://analytics.example.com",
		AppSecret:     "super-secret-test-key-material-32bytes",
		SessionHours:  24,
		DefaultLocale: "en-US",
		OIDC: config.OIDCConfig{
			Issuer:        "https://id.example.com",
			ClientID:      "fathom-client",
			Scopes:        "openid profile email groups",
			EmailClaim:    "email",
			NameClaim:     "name",
			UsernameClaim: "preferred_username",
			GroupsClaim:   "groups",
			AdminGroup:    "fathom-admins",
			UserGroup:     "fathom-users",
			ViewerGroup:   "fathom-viewers",
			TeamPrefix:    "fathom-team-",
			RequireGroup:  false,
			AutoProvision: true,
			FromEnv: map[string]bool{
				"issuer":   true,
				"clientId": true,
			},
		},
	}
}

func newTestService(t *testing.T, cfg config.Config) (*Service, *MemStore, *time.Time) {
	t.Helper()
	st := NewMemStore()
	svc := New(st, cfg)
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	return svc, st, &now
}

func TestCompleteOIDCLoginRoleMappingAndBootstrap(t *testing.T) {
	ctx := context.Background()

	t.Run("first ungrouped user gets RoleUser unless OIDCBootstrapEmail matches", func(t *testing.T) {
		svc, _, _ := newTestService(t, baseConfig())

		res, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:      "https://id.example.com",
			Subject:     "sub-1",
			Username:    "alice",
			Email:       "alice@example.com",
			DisplayName: "Alice",
		}, "127.0.0.1", "test-agent")
		if err != nil {
			t.Fatalf("first login failed: %v", err)
		}
		if res.User.Role != domain.RoleUser {
			t.Fatalf("expected ungrouped first user role %q, got %q", domain.RoleUser, res.User.Role)
		}
		if res.RawSessionToken == "" || res.Session.CSRFToken == "" {
			t.Fatalf("expected non-empty session token and CSRF token")
		}

		// With OIDCBootstrapEmail configured, matching email gets RoleAdmin while others get RoleUser.
		bootCfg := baseConfig()
		bootCfg.OIDCBootstrapEmail = "Admin@Example.com"
		bootSvc, _, _ := newTestService(t, bootCfg)

		bootRes, err := bootSvc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:      "https://id.example.com",
			Subject:     "sub-boot",
			Username:    "bootadmin",
			Email:       "admin@example.com",
			DisplayName: "Boot Admin",
		}, "127.0.0.1", "test-agent")
		if err != nil {
			t.Fatalf("bootstrap email login failed: %v", err)
		}
		if bootRes.User.Role != domain.RoleAdmin {
			t.Fatalf("expected bootstrap email user role %q, got %q", domain.RoleAdmin, bootRes.User.Role)
		}

		res2, err := bootSvc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:      "https://id.example.com",
			Subject:     "sub-2",
			Username:    "bob",
			Email:       "bob@example.com",
			DisplayName: "Bob",
		}, "127.0.0.1", "test-agent")
		if err != nil {
			t.Fatalf("second login failed: %v", err)
		}
		if res2.User.Role != domain.RoleUser {
			t.Fatalf("expected second user role %q, got %q", domain.RoleUser, res2.User.Role)
		}
	})

	t.Run("sole active admin is protected against demotion when role claims omitted", func(t *testing.T) {
		svc, _, _ := newTestService(t, baseConfig())

		// Sole admin logs in via admin group.
		admin1, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  "sole-admin",
			Username: "soleadmin",
			Groups:   []string{"fathom-admins"},
		}, "", "")
		if err != nil || admin1.User.Role != domain.RoleAdmin {
			t.Fatalf("sole admin initial login failed: %+v err=%v", admin1.User, err)
		}

		// Transient/empty groups claim omission must NOT demote the sole active admin.
		relogin, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  "sole-admin",
			Username: "soleadmin",
			Groups:   nil,
		}, "", "")
		if err != nil {
			t.Fatalf("sole admin relogin failed: %v", err)
		}
		if relogin.User.Role != domain.RoleAdmin {
			t.Fatalf("expected sole active admin to keep %q on omitted groups, got %q", domain.RoleAdmin, relogin.User.Role)
		}

		// Add a second active admin; now first admin CAN be demoted when groups are omitted.
		if _, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  "second-admin",
			Username: "secondadmin",
			Groups:   []string{"fathom-admins"},
		}, "", ""); err != nil {
			t.Fatalf("second admin login failed: %v", err)
		}
		demoted, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  "sole-admin",
			Username: "soleadmin",
			Groups:   nil,
		}, "", "")
		if err != nil {
			t.Fatalf("first admin demotion relogin failed: %v", err)
		}
		if demoted.User.Role != domain.RoleUser {
			t.Fatalf("expected non-sole admin to demote to %q when groups omitted, got %q", domain.RoleUser, demoted.User.Role)
		}
	})

	t.Run("group mapping and highest privilege wins", func(t *testing.T) {
		svc, _, _ := newTestService(t, baseConfig())

		// Seed first user so bootstrap doesn't affect subsequent assertions.
		if _, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:  "https://id.example.com",
			Subject: "seed",
		}, "", ""); err != nil {
			t.Fatalf("seed login: %v", err)
		}

		cases := []struct {
			sub    string
			groups []string
			want   domain.GlobalRole
		}{
			{"u-admin", []string{"fathom-admins"}, domain.RoleAdmin},
			{"u-user", []string{"fathom-users"}, domain.RoleUser},
			{"u-viewer", []string{"fathom-viewers"}, domain.RoleViewOnly},
			{"u-multi-admin", []string{"fathom-viewers", "fathom-users", "fathom-admins"}, domain.RoleAdmin},
			{"u-multi-user", []string{"fathom-viewers", "fathom-users"}, domain.RoleUser},
		}
		for _, tc := range cases {
			res, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
				Issuer:   "https://id.example.com",
				Subject:  tc.sub,
				Username: tc.sub,
				Groups:   tc.groups,
			}, "", "")
			if err != nil {
				t.Fatalf("login %s failed: %v", tc.sub, err)
			}
			if res.User.Role != tc.want {
				t.Fatalf("%s: expected role %q, got %q", tc.sub, tc.want, res.User.Role)
			}
		}
	})
}

func TestCompleteOIDCLoginRoleChangesOnSubsequentLogin(t *testing.T) {
	ctx := context.Background()
	svc, _, now := newTestService(t, baseConfig())

	// Seed user 0
	if _, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:  "https://id.example.com",
		Subject: "seed",
		Groups:  []string{"fathom-admins"},
	}, "", ""); err != nil {
		t.Fatal(err)
	}

	// Start as viewer
	res, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:      "https://id.example.com",
		Subject:     "sub-carol",
		Username:    "carol",
		DisplayName: "Carol",
		Groups:      []string{"fathom-viewers"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.User.Role != domain.RoleViewOnly {
		t.Fatalf("expected view-only, got %q", res.User.Role)
	}

	// Promoted to admin in IdP
	*now = now.Add(time.Hour)
	res, err = svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:      "https://id.example.com",
		Subject:     "sub-carol",
		Username:    "carol",
		DisplayName: "Carol Admin",
		Groups:      []string{"fathom-admins"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.User.Role != domain.RoleAdmin {
		t.Fatalf("expected promoted role admin, got %q", res.User.Role)
	}
	if res.User.DisplayName != "Carol Admin" {
		t.Fatalf("expected refreshed display name, got %q", res.User.DisplayName)
	}

	// Demoted from admin to user (and then removed from all groups -> falls back to RoleUser)
	*now = now.Add(time.Hour)
	res, err = svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-carol",
		Username: "carol",
		Groups:   []string{"fathom-users"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.User.Role != domain.RoleUser {
		t.Fatalf("expected demoted role user, got %q", res.User.Role)
	}

	*now = now.Add(time.Hour)
	res, err = svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-carol",
		Username: "carol",
		Groups:   []string{},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.User.Role != domain.RoleUser {
		t.Fatalf("expected fallback role user when no groups and !RequireGroup, got %q", res.User.Role)
	}
}

func TestCompleteOIDCLoginPoliciesAndUsernameCollision(t *testing.T) {
	ctx := context.Background()

	t.Run("RequireGroup denies user without matching role group", func(t *testing.T) {
		cfg := baseConfig()
		cfg.OIDC.RequireGroup = true
		svc, _, _ := newTestService(t, cfg)

		_, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  "sub-nogroup",
			Username: "nogroup",
			Groups:   []string{"unrelated-group"},
		}, "", "")
		if !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected ErrForbidden, got %v", err)
		}
	})

	t.Run("AutoProvision=false denies unknown user while allowing existing user", func(t *testing.T) {
		cfg := baseConfig()
		svc, st, _ := newTestService(t, cfg)

		// Provision an existing user first.
		existing, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  "existing-sub",
			Username: "existing",
			Groups:   []string{"fathom-admins"},
		}, "", "")
		if err != nil {
			t.Fatal(err)
		}

		// Disable auto-provision via DB setting.
		adminP := domain.Principal{User: existing.User, AuthMethod: domain.AuthSession}
		if _, err := svc.UpdateOIDCSettings(ctx, adminP, domain.OIDCSettingsUpdate{
			Scopes:        cfg.OIDC.Scopes,
			EmailClaim:    cfg.OIDC.EmailClaim,
			NameClaim:     cfg.OIDC.NameClaim,
			UsernameClaim: cfg.OIDC.UsernameClaim,
			GroupsClaim:   cfg.OIDC.GroupsClaim,
			AdminGroup:    cfg.OIDC.AdminGroup,
			UserGroup:     cfg.OIDC.UserGroup,
			ViewerGroup:   cfg.OIDC.ViewerGroup,
			TeamPrefix:    cfg.OIDC.TeamPrefix,
			AutoProvision: false,
		}); err != nil {
			t.Fatal(err)
		}

		_, err = svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  "new-sub",
			Username: "newcomer",
		}, "", "")
		if !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected ErrForbidden when AutoProvision=false, got %v", err)
		}

		// Existing user can still log in.
		if _, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  "existing-sub",
			Username: "existing",
			Groups:   []string{"fathom-admins"},
		}, "", ""); err != nil {
			t.Fatalf("expected existing user login to succeed: %v", err)
		}

		// Deactivated user is rejected.
		if err := st.UpdateUserActive(ctx, existing.User.ID, false, time.Now()); err != nil {
			t.Fatal(err)
		}
		_, err = svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  "existing-sub",
			Username: "existing",
			Groups:   []string{"fathom-admins"},
		}, "", "")
		if !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for inactive user, got %v", err)
		}
	})

	t.Run("username collision disambiguation", func(t *testing.T) {
		svc, _, _ := newTestService(t, baseConfig())
		r1, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  "sub-1",
			Username: "sam",
		}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		r2, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:   "https://id.example.com",
			Subject:  "sub-2",
			Username: "sam",
		}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if r1.User.Username == r2.User.Username {
			t.Fatalf("expected distinct usernames on collision, both got %q", r1.User.Username)
		}
	})
}

func TestOIDCTeamSyncPreservesLocalMemberships(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestService(t, baseConfig())

	// First login with two OIDC teams.
	res, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-dev",
		Username: "dev",
		Groups:   []string{"fathom-admins", "fathom-team-platform", "fathom-team-marketing"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	p := domain.Principal{User: res.User, AuthMethod: domain.AuthSession, SessionID: res.Session.ID}

	// Also create a local team.
	localTeam, err := svc.CreateTeam(ctx, p, "Local Ops")
	if err != nil {
		t.Fatal(err)
	}

	teams, err := svc.ListMyTeams(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(teams) != 3 {
		t.Fatalf("expected 3 teams (2 oidc + 1 local), got %d", len(teams))
	}

	// Next login: removed from fathom-team-marketing, added to fathom-team-growth.
	_, err = svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-dev",
		Username: "dev",
		Groups:   []string{"fathom-admins", "fathom-team-platform", "fathom-team-growth"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}

	teams, err = svc.ListMyTeams(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(teams))
	var hasLocal bool
	for _, tm := range teams {
		names = append(names, tm.Team.Name)
		if tm.Team.ID == localTeam.ID && tm.Source == "local" {
			hasLocal = true
		}
	}
	slices.Sort(names)
	want := []string{"Local Ops", "growth", "platform"}
	if !slices.Equal(names, want) {
		t.Fatalf("expected teams %v, got %v", want, names)
	}
	if !hasLocal {
		t.Fatalf("expected local team membership to be preserved")
	}
}

func TestDefaultDenyRBACAndTeamsAndWebsites(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestService(t, baseConfig())

	// Admin user (user 1)
	adminRes, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "admin",
		Username: "admin",
		Groups:   []string{"fathom-admins"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	adminP := domain.Principal{User: adminRes.User, AuthMethod: domain.AuthSession, SessionID: adminRes.Session.ID}

	// Standard user A
	userARes, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "alice",
		Username: "alice",
		Groups:   []string{"fathom-users"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	aliceP := domain.Principal{User: userARes.User, AuthMethod: domain.AuthSession, SessionID: userARes.Session.ID}

	// Standard user B
	userBRes, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "bob",
		Username: "bob",
		Groups:   []string{"fathom-users"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	bobP := domain.Principal{User: userBRes.User, AuthMethod: domain.AuthSession, SessionID: userBRes.Session.ID}

	// View-only user C
	viewerRes, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "viewer",
		Username: "viewer",
		Groups:   []string{"fathom-viewers"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	viewerP := domain.Principal{User: viewerRes.User, AuthMethod: domain.AuthSession, SessionID: viewerRes.Session.ID}

	// View-only cannot create personal website or team.
	if _, err := svc.CreateWebsite(ctx, viewerP, "Nope", "nope.example.com", nil); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for view-only personal website, got %v", err)
	}
	if _, err := svc.CreateTeam(ctx, viewerP, "Nope Team"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for view-only create team, got %v", err)
	}

	// Alice creates a personal website; Bob gets ErrNotFound (default-deny).
	aliceSite, err := svc.CreateWebsite(ctx, aliceP, "Alice Blog", "https://Alice.Example.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if aliceSite.Domain != "alice.example.com" {
		t.Fatalf("expected normalized domain alice.example.com, got %q", aliceSite.Domain)
	}

	if _, err := svc.GetWebsite(ctx, bobP, aliceSite.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unauthorized GetWebsite, got %v", err)
	}
	if _, err := svc.UpdateWebsite(ctx, bobP, aliceSite.ID, "Hack", "hack.com"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unauthorized UpdateWebsite, got %v", err)
	}
	if err := svc.DeleteWebsite(ctx, bobP, aliceSite.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unauthorized DeleteWebsite, got %v", err)
	}
	if err := svc.SetWebsitePinned(ctx, bobP, aliceSite.ID, true); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unauthorized SetWebsitePinned, got %v", err)
	}

	// Alice pins her website and updates it.
	if err := svc.SetWebsitePinned(ctx, aliceP, aliceSite.ID, true); err != nil {
		t.Fatal(err)
	}
	gotSite, err := svc.GetWebsite(ctx, aliceP, aliceSite.ID)
	if err != nil || !gotSite.Pinned || !gotSite.CanManage || gotSite.EffectiveRole != "owner" {
		t.Fatalf("unexpected GetWebsite result: %+v, err=%v", gotSite, err)
	}

	// Alice creates a team; Bob gets ErrNotFound before joining.
	team, err := svc.CreateTeam(ctx, aliceP, "Core")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetTeam(ctx, bobP, team.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for non-member GetTeam, got %v", err)
	}
	if _, err := svc.ListTeamMembers(ctx, bobP, team.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for non-member ListTeamMembers, got %v", err)
	}

	// Bob joins via access code -> team-member.
	if _, err := svc.JoinTeamByAccessCode(ctx, bobP, team.AccessCode); err != nil {
		t.Fatal(err)
	}
	// Bob can now view the team and create a team website, but cannot update/delete the team.
	teamSite, err := svc.CreateWebsite(ctx, bobP, "Team Docs", "docs.example.com", &team.ID)
	if err != nil {
		t.Fatalf("team-member should create team website: %v", err)
	}
	if _, err := svc.UpdateTeam(ctx, bobP, team.ID, "Renamed", false); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for team-member UpdateTeam, got %v", err)
	}
	if _, err := svc.UpdateWebsite(ctx, bobP, teamSite.ID, "Renamed Docs", "docs.example.com"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for team-member UpdateWebsite, got %v", err)
	}

	// Last-owner protection: Alice cannot demote or remove herself as the sole owner.
	if _, err := svc.UpdateTeamMemberRole(ctx, aliceP, team.ID, aliceP.User.ID, domain.TeamRoleManager); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict when demoting last owner, got %v", err)
	}
	if err := svc.RemoveTeamMember(ctx, aliceP, team.ID, aliceP.User.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict when removing last owner, got %v", err)
	}

	// Promote Bob to owner, now Alice can leave!
	if _, err := svc.UpdateTeamMemberRole(ctx, aliceP, team.ID, bobP.User.ID, domain.TeamRoleOwner); err != nil {
		t.Fatal(err)
	}
	if err := svc.RemoveTeamMember(ctx, aliceP, team.ID, aliceP.User.ID); err != nil {
		t.Fatalf("expected Alice to leave after Bob became owner: %v", err)
	}

	// Global admin can see all teams and websites.
	allTeams, err := svc.ListAllTeamsAdmin(ctx, adminP)
	if err != nil || len(allTeams) != 1 {
		t.Fatalf("expected 1 team for admin, got %d (err=%v)", len(allTeams), err)
	}
	allWebsites, err := svc.ListAllWebsitesAdmin(ctx, adminP)
	if err != nil || len(allWebsites) != 2 {
		t.Fatalf("expected 2 websites for admin, got %d (err=%v)", len(allWebsites), err)
	}
}

func TestSessionsAPIKeysAndAdminRouteRestrictions(t *testing.T) {
	ctx := context.Background()
	svc, _, now := newTestService(t, baseConfig())

	login, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "admin-sub",
		Username: "admin",
		Groups:   []string{"fathom-admins"},
	}, "10.0.0.1", "ua")
	if err != nil {
		t.Fatal(err)
	}

	// AuthenticateSession succeeds.
	sessPrincipal, err := svc.AuthenticateSession(ctx, login.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession failed: %v", err)
	}
	if sessPrincipal.AuthMethod != domain.AuthSession || sessPrincipal.User.ID != login.User.ID {
		t.Fatalf("unexpected principal: %+v", sessPrincipal)
	}

	// Create API key via browser session.
	exp := now.Add(48 * time.Hour)
	created, err := svc.CreateAPIKey(ctx, sessPrincipal, "CI Key", &exp)
	if err != nil {
		t.Fatalf("CreateAPIKey failed: %v", err)
	}
	if created.RawKey == "" || created.APIKey.KeyPrefix == "" {
		t.Fatalf("expected non-empty raw key and prefix")
	}

	// AuthenticateAPIKey succeeds.
	apiPrincipal, err := svc.AuthenticateAPIKey(ctx, created.RawKey)
	if err != nil {
		t.Fatalf("AuthenticateAPIKey failed: %v", err)
	}
	if apiPrincipal.AuthMethod != domain.AuthAPIKey || apiPrincipal.APIKeyID != created.APIKey.ID {
		t.Fatalf("unexpected API key principal: %+v", apiPrincipal)
	}

	// Missing fathom_ prefix rejected immediately.
	if _, err := svc.AuthenticateAPIKey(ctx, "badprefix_123"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for bad prefix, got %v", err)
	}

	// API key principal is forbidden from managing API keys or hitting admin routes.
	if _, err := svc.CreateAPIKey(ctx, apiPrincipal, "Nested", nil); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for API key CreateAPIKey, got %v", err)
	}
	if _, err := svc.ListAPIKeys(ctx, apiPrincipal); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for API key ListAPIKeys, got %v", err)
	}
	if err := svc.DeleteAPIKey(ctx, apiPrincipal, created.APIKey.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for API key DeleteAPIKey, got %v", err)
	}
	if _, err := svc.ListUsers(ctx, apiPrincipal); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for API key ListUsers, got %v", err)
	}
	if _, err := svc.GetOIDCSettings(ctx, apiPrincipal); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for API key GetOIDCSettings, got %v", err)
	}

	// API key expiration check.
	*now = exp.Add(time.Minute)
	if _, err := svc.AuthenticateAPIKey(ctx, created.RawKey); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for expired API key, got %v", err)
	}

	// Session expiration check.
	if _, err := svc.AuthenticateSession(ctx, login.RawSessionToken); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for expired session, got %v", err)
	}

	// Fresh login + Logout revokes session.
	login2, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "admin-sub",
		Username: "admin",
		Groups:   []string{"fathom-admins"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Logout(ctx, login2.Session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateSession(ctx, login2.RawSessionToken); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized after logout, got %v", err)
	}
}

func TestAdminSSOSettingsAndEnvPrecedence(t *testing.T) {
	ctx := context.Background()
	cfg := baseConfig()
	cfg.OIDC.FromEnv = map[string]bool{
		"issuer":   true,
		"clientId": true,
	}
	svc, st, _ := newTestService(t, cfg)

	adminP := domain.Principal{
		User:       domain.User{ID: uuid.New(), Role: domain.RoleAdmin, IsActive: true},
		AuthMethod: domain.AuthSession,
	}
	userP := domain.Principal{
		User:       domain.User{ID: uuid.New(), Role: domain.RoleUser, IsActive: true},
		AuthMethod: domain.AuthSession,
	}

	// Non-admin cannot view or update SSO settings.
	if _, err := svc.GetOIDCSettings(ctx, userP); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-admin GetOIDCSettings, got %v", err)
	}
	if _, err := svc.UpdateOIDCSettings(ctx, userP, domain.OIDCSettingsUpdate{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-admin UpdateOIDCSettings, got %v", err)
	}

	// Admin updates settings, including attempting to override env-locked issuer/clientId.
	updated, err := svc.UpdateOIDCSettings(ctx, adminP, domain.OIDCSettingsUpdate{
		Issuer:        "https://evil-override.example.com",
		ClientID:      "evil-client",
		ClientSecret:  "top-secret-oidc-val",
		Scopes:        "openid profile email groups custom",
		EmailClaim:    "mail",
		NameClaim:     "displayName",
		UsernameClaim: "uid",
		GroupsClaim:   "roles",
		AdminGroup:    "ops-admins",
		UserGroup:     "ops-users",
		ViewerGroup:   "ops-viewers",
		TeamPrefix:    "ops-team-",
		RequireGroup:  true,
		AutoProvision: false,
	})
	if err != nil {
		t.Fatalf("UpdateOIDCSettings failed: %v", err)
	}

	// Env-locked fields remain from cfg.
	if updated.Issuer != "https://id.example.com" {
		t.Fatalf("expected env issuer to win, got %q", updated.Issuer)
	}
	if updated.ClientID != "fathom-client" {
		t.Fatalf("expected env clientId to win, got %q", updated.ClientID)
	}
	if !updated.HasSecret {
		t.Fatalf("expected HasSecret=true")
	}
	if updated.RedirectURL != "https://analytics.example.com/auth/oidc/callback" {
		t.Fatalf("unexpected RedirectURL %q", updated.RedirectURL)
	}
	if updated.AdminGroup != "ops-admins" || !updated.RequireGroup || updated.AutoProvision {
		t.Fatalf("expected DB overrides applied, got %+v", updated)
	}

	// Secret is encrypted at rest in app_setting.
	rawEnc, ok, err := st.GetAppSetting(ctx, ssoKeyClientSecretEnc)
	if err != nil || !ok || rawEnc == "" || rawEnc == "top-secret-oidc-val" {
		t.Fatalf("expected encrypted secret in store, got ok=%v raw=%q err=%v", ok, rawEnc, err)
	}

	// Blank ClientSecret preserves existing encrypted secret.
	updated2, err := svc.UpdateOIDCSettings(ctx, adminP, domain.OIDCSettingsUpdate{
		Scopes:        "openid email",
		EmailClaim:    "email",
		NameClaim:     "name",
		UsernameClaim: "preferred_username",
		GroupsClaim:   "groups",
		AdminGroup:    "fathom-admins",
		UserGroup:     "fathom-users",
		ViewerGroup:   "fathom-viewers",
		TeamPrefix:    "fathom-team-",
		RequireGroup:  false,
		AutoProvision: true,
	})
	if err != nil || !updated2.HasSecret {
		t.Fatalf("expected existing secret preserved, updated2=%+v err=%v", updated2, err)
	}

	// ResolveOIDCClientConfig returns decrypted secret and parsed scopes.
	clientCfg, err := svc.ResolveOIDCClientConfig(ctx)
	if err != nil {
		t.Fatalf("ResolveOIDCClientConfig failed: %v", err)
	}
	if clientCfg.ClientSecret != "top-secret-oidc-val" {
		t.Fatalf("expected decrypted client secret, got %q", clientCfg.ClientSecret)
	}
	if !slices.Equal(clientCfg.Scopes, []string{"openid", "email"}) {
		t.Fatalf("expected parsed scopes [openid email], got %v", clientCfg.Scopes)
	}

	// Storing a secret without AppSecret fails with ErrValidation.
	noSecretCfg := baseConfig()
	noSecretCfg.AppSecret = ""
	svcNoSec, _, _ := newTestService(t, noSecretCfg)
	if _, err := svcNoSec.UpdateOIDCSettings(ctx, adminP, domain.OIDCSettingsUpdate{
		ClientSecret: "secret-without-app-secret",
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation when AppSecret empty, got %v", err)
	}

	// SSRF validation runs BEFORE any write (transactional / atomic check).
	strictCfg := baseConfig()
	strictCfg.OIDC.FromEnv = map[string]bool{}
	strictCfg.OIDCBlockPrivateIPs = true
	strictSvc, strictSt, _ := newTestService(t, strictCfg)
	if _, err := strictSvc.UpdateOIDCSettings(ctx, adminP, domain.OIDCSettingsUpdate{
		Issuer:     "https://valid.example.com",
		ClientID:   "initial-cid",
		AdminGroup: "initial-admins",
	}); err != nil {
		t.Fatalf("initial valid UpdateOIDCSettings failed: %v", err)
	}
	if _, err := strictSvc.UpdateOIDCSettings(ctx, adminP, domain.OIDCSettingsUpdate{
		Issuer:     "http://169.254.169.254/latest",
		ClientID:   "mutated-cid",
		AdminGroup: "mutated-admins",
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for metadata issuer URL, got %v", err)
	}
	if gotCID, _, _ := strictSt.GetAppSetting(ctx, ssoKeyClientID); gotCID != "initial-cid" {
		t.Fatalf("expected atomic validation failure to leave clientId unchanged (%q), got %q", "initial-cid", gotCID)
	}
}

func TestTeamHardeningAndShareRevocation(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestService(t, baseConfig())

	adminRes, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer: "https://id.example.com", Subject: "th-admin", Username: "thadmin",
		Groups: []string{"fathom-admins"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	adminP := domain.Principal{User: adminRes.User, AuthMethod: domain.AuthSession, SessionID: adminRes.Session.ID}

	ownerRes, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer: "https://id.example.com", Subject: "th-owner", Username: "thowner",
		Groups: []string{"fathom-users"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	ownerP := domain.Principal{User: ownerRes.User, AuthMethod: domain.AuthSession, SessionID: ownerRes.Session.ID}

	mgrRes, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer: "https://id.example.com", Subject: "th-mgr", Username: "thmgr",
		Groups: []string{"fathom-users"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	mgrP := domain.Principal{User: mgrRes.User, AuthMethod: domain.AuthSession, SessionID: mgrRes.Session.ID}

	// 1. Pre-existing local team named "ops" is NOT adopted by OIDC group "fathom-team-ops".
	localOps, err := svc.CreateTeam(ctx, ownerP, "ops")
	if err != nil {
		t.Fatal(err)
	}
	oidcUserRes, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer: "https://id.example.com", Subject: "th-oidc", Username: "thoidc",
		Groups: []string{"fathom-users", "fathom-team-ops"},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	oidcUserP := domain.Principal{User: oidcUserRes.User, AuthMethod: domain.AuthSession, SessionID: oidcUserRes.Session.ID}

	oidcTeams, err := svc.ListMyTeams(ctx, oidcUserP)
	if err != nil || len(oidcTeams) != 1 {
		t.Fatalf("expected 1 OIDC team, got %+v err=%v", oidcTeams, err)
	}
	oidcOpsTeam := oidcTeams[0].Team
	if oidcOpsTeam.ID == localOps.ID || oidcOpsTeam.OIDCGroup != "fathom-team-ops" {
		t.Fatalf("OIDC sync adopted local team! local=%+v oidc=%+v", localOps, oidcOpsTeam)
	}

	// 2. Non-admin cannot JoinTeamByAccessCode on an OIDC-managed team; admin can.
	if _, err := svc.JoinTeamByAccessCode(ctx, mgrP, oidcOpsTeam.AccessCode); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden joining OIDC team by access code, got %v", err)
	}
	if _, err := svc.JoinTeamByAccessCode(ctx, adminP, oidcOpsTeam.AccessCode); err != nil {
		t.Fatalf("expected admin JoinTeamByAccessCode on OIDC team to succeed: %v", err)
	}

	// 3. AddTeamMember cannot overwrite existing team-owner's role (returns ErrConflict 409).
	if _, err := svc.AddTeamMember(ctx, ownerP, localOps.ID, mgrP.User.ID, domain.TeamRoleManager); err != nil {
		t.Fatalf("AddTeamMember(manager) failed: %v", err)
	}
	if _, err := svc.AddTeamMember(ctx, mgrP, localOps.ID, ownerP.User.ID, domain.TeamRoleMember); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict when manager calls AddTeamMember on existing owner, got %v", err)
	}
	ownerMem, err := svc.store.GetTeamMember(ctx, localOps.ID, ownerP.User.ID)
	if err != nil || ownerMem.Role != domain.TeamRoleOwner {
		t.Fatalf("owner role was overwritten: %+v err=%v", ownerMem, err)
	}

	// 4. Team-manager cannot demote/remove team-owner via UpdateTeamMemberRole / RemoveTeamMember.
	if _, err := svc.UpdateTeamMemberRole(ctx, mgrP, localOps.ID, ownerP.User.ID, domain.TeamRoleMember); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden when manager demotes owner, got %v", err)
	}
	if err := svc.RemoveTeamMember(ctx, mgrP, localOps.ID, ownerP.User.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden when manager removes owner, got %v", err)
	}

	// 5. RemoveTeamMember rotates AccessCode and revokes team-entity shares created by removed user.
	teamSite, err := svc.CreateWebsite(ctx, ownerP, "Team Site", "team-rev.example.com", &localOps.ID)
	if err != nil {
		t.Fatal(err)
	}
	teamLink, err := svc.CreateLink(ctx, ownerP, "Team Link", "https://team-rev.example.com/go", "", &localOps.ID)
	if err != nil {
		t.Fatal(err)
	}
	teamPixel, err := svc.CreatePixel(ctx, ownerP, "Team Pixel", "", &localOps.ID)
	if err != nil {
		t.Fatal(err)
	}
	teamBoard, err := svc.CreateBoard(ctx, ownerP, domain.BoardTypeWebsite, "Team Board", "", domain.BoardParameters{WebsiteID: &teamSite.ID}, &localOps.ID)
	if err != nil {
		t.Fatal(err)
	}

	mgrSiteShare, err := svc.CreateShare(ctx, mgrP, domain.ShareEntityWebsite, teamSite.ID, "Mgr Site Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatal(err)
	}
	mgrLinkShare, err := svc.CreateShare(ctx, mgrP, domain.ShareEntityLink, teamLink.ID, "Mgr Link Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatal(err)
	}
	mgrPixelShare, err := svc.CreateShare(ctx, mgrP, domain.ShareEntityPixel, teamPixel.ID, "Mgr Pixel Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatal(err)
	}
	mgrBoardShare, err := svc.CreateShare(ctx, mgrP, domain.ShareEntityBoard, teamBoard.ID, "Mgr Board Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatal(err)
	}
	ownerSiteShare, err := svc.CreateShare(ctx, ownerP, domain.ShareEntityWebsite, teamSite.ID, "Owner Site Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatal(err)
	}

	// Populate share scope cache for mgrSiteShare.
	_, _, mgrTok, err := svc.ResolvePublicShare(ctx, mgrSiteShare.Slug)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifyPublicShareToken(ctx, mgrSiteShare.Slug, mgrTok); err != nil {
		t.Fatal(err)
	}

	oldCode := localOps.AccessCode
	if err := svc.RemoveTeamMember(ctx, ownerP, localOps.ID, mgrP.User.ID); err != nil {
		t.Fatalf("RemoveTeamMember(manager) failed: %v", err)
	}

	// Old access code no longer works!
	if _, err := svc.JoinTeamByAccessCode(ctx, mgrP, oldCode); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound reusing old access code after removal, got %v", err)
	}

	// All 4 team-entity shares created by mgrP are revoked; ownerSiteShare remains intact.
	for _, sh := range []domain.Share{mgrSiteShare, mgrLinkShare, mgrPixelShare, mgrBoardShare} {
		if _, err := svc.lpbs.GetShareByID(ctx, sh.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected share %s (%s) created by removed member to be revoked, got %v", sh.Name, sh.EntityType, err)
		}
	}
	if _, _, err := svc.VerifyPublicShareToken(ctx, mgrSiteShare.Slug, mgrTok); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected cached VerifyPublicShareToken to return ErrNotFound after removal revocation, got %v", err)
	}
	if _, err := svc.lpbs.GetShareByID(ctx, ownerSiteShare.ID); err != nil {
		t.Fatalf("expected ownerSiteShare to remain intact, got %v", err)
	}
}

func TestTeamMemberSearchAndAddByIdentifier(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestService(t, baseConfig())

	login := func(sub, username, email, displayName string, groups []string) domain.Principal {
		res, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
			Issuer:      "https://id.example.com",
			Subject:     sub,
			Username:    username,
			Email:       email,
			DisplayName: displayName,
			Groups:      groups,
		}, "127.0.0.1", "test-agent")
		if err != nil {
			t.Fatalf("CompleteOIDCLogin(%s): %v", username, err)
		}
		return domain.Principal{User: res.User, AuthMethod: domain.AuthSession, SessionID: res.Session.ID}
	}

	adminP := login("sub-adm", "admin", "admin@example.com", "Admin User", []string{"fathom-admins"})
	ownerP := login("sub-own", "owner", "owner@example.com", "Team Owner", []string{"fathom-users"})
	mgrP := login("sub-mgr", "mgr", "mgr@example.com", "Team Manager", []string{"fathom-users"})
	memP := login("sub-mem", "member", "member@example.com", "Existing Member", []string{"fathom-users"})
	viewerP := login("sub-vw", "viewer", "viewer@example.com", "Team Viewer", []string{"fathom-users"})
	outsiderP := login("sub-out", "outsider", "outsider@example.com", "Outside User", []string{"fathom-users"})

	candEmailP := login("sub-c1", "jdoe", "jane.doe@example.com", "Jane Doe", []string{"fathom-users"})
	candUserP := login("sub-c2", "alex_k", "alex@example.com", "Alex K", []string{"fathom-users"})
	candNameP := login("sub-c3", "sammy", "sam@example.com", "Samir Patel", []string{"fathom-users"})
	_ = login("sub-c4", "dup1", "dup1@example.com", "Duplicate Name", []string{"fathom-users"})
	_ = login("sub-c5", "dup2", "dup2@example.com", "Duplicate Name", []string{"fathom-users"})
	inactiveP := login("sub-inact", "inactive_jane", "inactive.jane@example.com", "Inactive Jane", []string{"fathom-users"})
	if _, err := svc.SetUserActive(ctx, adminP, inactiveP.User.ID, false); err != nil {
		t.Fatalf("SetUserActive(false): %v", err)
	}

	team, err := svc.CreateTeam(ctx, ownerP, "Core Analytics")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := svc.AddTeamMember(ctx, ownerP, team.ID, mgrP.User.ID, domain.TeamRoleManager); err != nil {
		t.Fatalf("AddTeamMember(mgr): %v", err)
	}
	if _, err := svc.AddTeamMember(ctx, ownerP, team.ID, memP.User.ID, domain.TeamRoleMember); err != nil {
		t.Fatalf("AddTeamMember(mem): %v", err)
	}
	if _, err := svc.AddTeamMember(ctx, ownerP, team.ID, viewerP.User.ID, domain.TeamRoleViewOnly); err != nil {
		t.Fatalf("AddTeamMember(viewer): %v", err)
	}

	// RBAC on SearchTeamMemberCandidates.
	if _, err := svc.SearchTeamMemberCandidates(ctx, outsiderP, team.ID, "jane", 10); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider SearchTeamMemberCandidates = %v, want ErrNotFound", err)
	}
	for _, lowP := range []domain.Principal{memP, viewerP} {
		if _, err := svc.SearchTeamMemberCandidates(ctx, lowP, team.ID, "jane", 10); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("%s SearchTeamMemberCandidates = %v, want ErrForbidden", lowP.User.Username, err)
		}
	}

	// Search by display name/email excludes existing members and inactive users, works for owner, manager, and admin.
	for _, actor := range []domain.Principal{ownerP, mgrP, adminP} {
		got, err := svc.SearchTeamMemberCandidates(ctx, actor, team.ID, "JANE", 10)
		if err != nil {
			t.Fatalf("%s SearchTeamMemberCandidates(JANE): %v", actor.User.Username, err)
		}
		if len(got) != 1 || got[0].ID != candEmailP.User.ID {
			t.Fatalf("%s SearchTeamMemberCandidates(JANE) = %+v, want [%s]", actor.User.Username, got, candEmailP.User.ID)
		}
	}

	// Search by username.
	gotUser, err := svc.SearchTeamMemberCandidates(ctx, mgrP, team.ID, "ALEX_K", 10)
	if err != nil || len(gotUser) != 1 || gotUser[0].ID != candUserP.User.ID {
		t.Fatalf("SearchTeamMemberCandidates(ALEX_K) = (%+v, %v), want [%s]", gotUser, err, candUserP.User.ID)
	}

	// Limit clamping works.
	gotLimited, err := svc.SearchTeamMemberCandidates(ctx, ownerP, team.ID, "", 2)
	if err != nil || len(gotLimited) != 2 {
		t.Fatalf("SearchTeamMemberCandidates(limit=2) = (%d, %v), want 2", len(gotLimited), err)
	}

	// AddTeamMemberByIdentifier RBAC checks occur before lookup.
	if _, err := svc.AddTeamMemberByIdentifier(ctx, outsiderP, team.ID, "", "jane.doe@example.com", domain.TeamRoleMember); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider AddTeamMemberByIdentifier = %v, want ErrNotFound", err)
	}
	if _, err := svc.AddTeamMemberByIdentifier(ctx, memP, team.ID, "", "jane.doe@example.com", domain.TeamRoleMember); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("member AddTeamMemberByIdentifier = %v, want ErrForbidden", err)
	}
	if _, err := svc.AddTeamMemberByIdentifier(ctx, mgrP, team.ID, "", "jane.doe@example.com", domain.TeamRoleOwner); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("manager adding owner = %v, want ErrForbidden", err)
	}

	// Add by email, username, and unique display name.
	m1, err := svc.AddTeamMemberByIdentifier(ctx, mgrP, team.ID, "", "JANE.DOE@example.com", domain.TeamRoleMember)
	if err != nil || m1.UserID != candEmailP.User.ID {
		t.Fatalf("add by email = (%+v, %v), want %s", m1, err, candEmailP.User.ID)
	}
	m2, err := svc.AddTeamMemberByIdentifier(ctx, ownerP, team.ID, "", "alex_k", domain.TeamRoleViewOnly)
	if err != nil || m2.UserID != candUserP.User.ID {
		t.Fatalf("add by username = (%+v, %v), want %s", m2, err, candUserP.User.ID)
	}
	m3, err := svc.AddTeamMemberByIdentifier(ctx, ownerP, team.ID, "", "samir patel", domain.TeamRoleMember)
	if err != nil || m3.UserID != candNameP.User.ID {
		t.Fatalf("add by displayName = (%+v, %v), want %s", m3, err, candNameP.User.ID)
	}

	// Duplicate existing member by email returns ErrConflict.
	if _, err := svc.AddTeamMemberByIdentifier(ctx, ownerP, team.ID, "", "jane.doe@example.com", domain.TeamRoleMember); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate member by email = %v, want ErrConflict", err)
	}

	// Ambiguous display name & partial input return ErrValidation.
	if _, err := svc.AddTeamMemberByIdentifier(ctx, ownerP, team.ID, "", "Duplicate Name", domain.TeamRoleMember); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("ambiguous displayName = %v, want ErrValidation", err)
	}
	if _, err := svc.AddTeamMemberByIdentifier(ctx, ownerP, team.ID, "", "dup", domain.TeamRoleMember); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("partial identifier = %v, want ErrValidation", err)
	}

	// Nonexistent identifier returns ErrNotFound.
	if _, err := svc.AddTeamMemberByIdentifier(ctx, ownerP, team.ID, "", "nobody@example.com", domain.TeamRoleMember); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("nonexistent identifier = %v, want ErrNotFound", err)
	}
}
