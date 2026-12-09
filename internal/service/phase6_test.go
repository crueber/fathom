package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func seedTestUser(t *testing.T, st *MemStore, username string, role domain.GlobalRole) domain.Principal {
	t.Helper()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	u := domain.User{
		ID:          uuid.New(),
		OIDCIssuer:  "https://id.example.com",
		OIDCSubject: "sub-" + username + "-" + uuid.NewString()[:6],
		Username:    username,
		Email:       username + "@example.com",
		DisplayName: username,
		Role:        role,
		OIDCGroups:  []string{},
		Locale:      "en-US",
		Theme:       "dark",
		IsActive:    true,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := st.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("CreateUser(%s) failed: %v", username, err)
	}
	return domain.Principal{User: u, AuthMethod: domain.AuthSession}
}

func TestValidateLinkURLAndSlugRules(t *testing.T) {
	validURLs := []string{
		"https://example.com",
		"http://example.com/path?a=1&b=2#frag",
		"  https://sub.domain.co.uk:8443/go  ",
	}
	for _, raw := range validURLs {
		got, err := ValidateLinkURL(raw)
		if err != nil {
			t.Fatalf("ValidateLinkURL(%q) unexpected error: %v", raw, err)
		}
		if got != strings.TrimSpace(raw) {
			t.Fatalf("ValidateLinkURL(%q) = %q, want %q", raw, got, strings.TrimSpace(raw))
		}
	}

	invalidURLs := []string{
		"",
		"   ",
		"javascript:alert(1)",
		"ftp://example.com/file",
		"data:text/html,<script>alert(1)</script>",
		"https://user:pass@example.com/secret",
		"https://user@example.com/secret",
		"https:///missing-host",
		"https://:8080/no-host",
		"https://example.com/" + strings.Repeat("a", 500),
		"https://example.com/with space",
	}
	for _, raw := range invalidURLs {
		if _, err := ValidateLinkURL(raw); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("ValidateLinkURL(%q) expected ErrValidation, got %v", raw, err)
		}
	}

	alnum12 := regexp.MustCompile(`^[a-zA-Z0-9]{12}$`)
	generated, err := validateOrGenerateSlug("")
	if err != nil {
		t.Fatalf("validateOrGenerateSlug empty failed: %v", err)
	}
	if !alnum12.MatchString(generated) {
		t.Fatalf("expected 12-char alphanumeric generated slug, got %q", generated)
	}

	for _, badSlug := range []string{"ab", "bad slug", "bad/slug", "bad.slug", strings.Repeat("a", 101)} {
		if _, err := validateSlug(badSlug); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("validateSlug(%q) expected ErrValidation, got %v", badSlug, err)
		}
	}
	if got, err := validateSlug("good_slug-123"); err != nil || got != "good_slug-123" {
		t.Fatalf("validateSlug valid failed: %q err=%v", got, err)
	}
}

func TestLinksAndPixelsCRUDRBACAndAnalytics(t *testing.T) {
	ctx := context.Background()
	svc, st, now := newTestService(t, baseConfig())

	admin := seedTestUser(t, st, "admin1", domain.RoleAdmin)
	owner := seedTestUser(t, st, "owner1", domain.RoleUser)
	member := seedTestUser(t, st, "member1", domain.RoleUser)
	viewer := seedTestUser(t, st, "viewer1", domain.RoleUser)
	outsider := seedTestUser(t, st, "outsider1", domain.RoleUser)
	globalViewer := seedTestUser(t, st, "gviewer1", domain.RoleViewOnly)

	team, err := svc.CreateTeam(ctx, owner, "Marketing")
	if err != nil {
		t.Fatalf("CreateTeam failed: %v", err)
	}
	if err := st.UpsertTeamMember(ctx, domain.TeamMember{
		ID: uuid.New(), TeamID: team.ID, UserID: member.User.ID, Role: domain.TeamRoleMember, Source: "local", CreatedAt: *now, UpdatedAt: *now,
	}); err != nil {
		t.Fatalf("UpsertTeamMember(member) failed: %v", err)
	}
	if err := st.UpsertTeamMember(ctx, domain.TeamMember{
		ID: uuid.New(), TeamID: team.ID, UserID: viewer.User.ID, Role: domain.TeamRoleViewOnly, Source: "local", CreatedAt: *now, UpdatedAt: *now,
	}); err != nil {
		t.Fatalf("UpsertTeamMember(viewer) failed: %v", err)
	}

	// Global view-only cannot create personal links/pixels.
	if _, err := svc.CreateLink(ctx, globalViewer, "Blocked", "https://example.com", "", nil); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for global view-only CreateLink, got %v", err)
	}
	if _, err := svc.CreatePixel(ctx, globalViewer, "Blocked", "", nil); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for global view-only CreatePixel, got %v", err)
	}

	// Auto-generated slug on CreateLink & CreatePixel.
	pLink, err := svc.CreateLink(ctx, owner, "Docs", "https://docs.example.com/start", "", nil)
	if err != nil {
		t.Fatalf("CreateLink personal failed: %v", err)
	}
	if len(pLink.Slug) != 12 {
		t.Fatalf("expected 12-char auto-generated slug, got %q", pLink.Slug)
	}
	tLink, err := svc.CreateLink(ctx, member, "Campaign", "https://example.com/offer", "camp-2026", &team.ID)
	if err != nil {
		t.Fatalf("CreateLink team failed: %v", err)
	}

	// Duplicate slug -> ErrConflict.
	if _, err := svc.CreateLink(ctx, owner, "Dup", "https://example.com", "camp-2026", nil); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate link slug, got %v", err)
	}

	// Default-deny for outsider.
	if _, err := svc.GetLink(ctx, outsider, pLink.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetLink, got %v", err)
	}
	if _, err := svc.ListTeamLinks(ctx, outsider, team.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider ListTeamLinks, got %v", err)
	}

	// Team viewer cannot update; team member can update but not delete; owner can delete.
	if _, err := svc.UpdateLink(ctx, viewer, tLink.ID, "Nope", "https://example.com", tLink.Slug); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer UpdateLink, got %v", err)
	}
	if _, err := svc.UpdateLink(ctx, member, tLink.ID, "Campaign v2", "https://example.com/v2", "camp-v2"); err != nil {
		t.Fatalf("member UpdateLink failed: %v", err)
	}
	if err := svc.DeleteLink(ctx, member, tLink.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for member DeleteLink, got %v", err)
	}

	// Admin visibility.
	adminLinks, err := svc.ListAccessibleLinks(ctx, admin)
	if err != nil || len(adminLinks) != 2 {
		t.Fatalf("expected 2 admin accessible links, got %d err=%v", len(adminLinks), err)
	}

	// Public slug lookup + event ingestion + analytics.
	pubLink, err := svc.GetLinkBySlugPublic(ctx, pLink.Slug)
	if err != nil || pubLink.ID != pLink.ID {
		t.Fatalf("GetLinkBySlugPublic failed: %+v err=%v", pubLink, err)
	}

	pPixel, err := svc.CreatePixel(ctx, owner, "Newsletter", "", nil)
	if err != nil {
		t.Fatalf("CreatePixel failed: %v", err)
	}
	tPixel, err := svc.CreatePixel(ctx, member, "Team Pixel", "team-px", &team.ID)
	if err != nil {
		t.Fatalf("CreatePixel team failed: %v", err)
	}
	if _, err := svc.GetPixelBySlugPublic(ctx, tPixel.Slug); err != nil {
		t.Fatalf("GetPixelBySlugPublic failed: %v", err)
	}

	baseDay := time.Date(2026, 4, 30, 0, 0, 0, 0, time.UTC)
	s1, v1 := uuid.New(), uuid.New()
	s2, v2 := uuid.New(), uuid.New()

	for _, hit := range []domain.EntityHitEnvelope{
		{
			EntityID: pLink.ID, SessionID: s1, VisitID: v1, CreatedAt: baseDay.Add(2 * time.Hour),
			URLPath: "/go/docs", URLQuery: "src=mail", UTMSource: "google", UTMMedium: "ppc",
			ReferrerDomain: "google.co.uk", Hostname: "www.example.com",
			Browser: "Chrome", OS: "Linux", Device: "desktop", Language: "en-US", Country: "US", Region: "CA", City: "San Francisco",
		},
		{
			EntityID: pLink.ID, SessionID: s1, VisitID: v1, CreatedAt: baseDay.Add(2*time.Hour + 30*time.Second),
			URLPath: "/go/docs/step2", ReferrerDomain: "example.com", Hostname: "www.example.com",
			Browser: "Chrome", OS: "Linux", Device: "desktop", Language: "en-US", Country: "US", Region: "CA", City: "San Francisco",
		},
		{
			EntityID: pLink.ID, SessionID: s2, VisitID: v2, CreatedAt: baseDay.Add(14 * time.Hour),
			URLPath: "/go/docs", ReferrerDomain: "chatgpt.com", Hostname: "example.com",
			Browser: "Safari", OS: "macOS", Device: "laptop", Language: "fr-FR", Country: "FR", Region: "IDF", City: "Paris",
		},
	} {
		if err := svc.RecordLinkEvent(ctx, hit); err != nil {
			t.Fatalf("RecordLinkEvent failed: %v", err)
		}
	}
	if err := svc.RecordPixelEvent(ctx, domain.EntityHitEnvelope{
		EntityID: pPixel.ID, SessionID: s1, VisitID: v1, CreatedAt: baseDay.Add(3 * time.Hour),
		URLPath: "/p/nl", ReferrerDomain: "gmail.com", Hostname: "track.example.com",
		Browser: "Chrome", OS: "iOS", Device: "mobile", Language: "en-US", Country: "US", Region: "TX", City: "Austin",
	}); err != nil {
		t.Fatalf("RecordPixelEvent failed: %v", err)
	}

	// Charts RBAC: outsider rejected when requesting owner's linkID.
	if _, err := svc.GetLinkCharts(ctx, outsider, []uuid.UUID{pLink.ID}, baseDay, baseDay.Add(24*time.Hour), "UTC"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for outsider GetLinkCharts, got %v", err)
	}
	charts, err := svc.GetLinkCharts(ctx, owner, []uuid.UUID{pLink.ID, tLink.ID}, baseDay, baseDay.Add(24*time.Hour-time.Second), "UTC")
	if err != nil {
		t.Fatalf("GetLinkCharts failed: %v", err)
	}
	if charts[pLink.ID].Total != 3 || len(charts[pLink.ID].Values) != 2 || charts[pLink.ID].Values[0] != 2 || charts[pLink.ID].Values[1] != 1 {
		t.Fatalf("unexpected link sparkline: %+v", charts[pLink.ID])
	}

	stats, err := svc.GetLinkStats(ctx, owner, pLink.ID, baseDay, baseDay.Add(24*time.Hour), "prev")
	if err != nil {
		t.Fatalf("GetLinkStats failed: %v", err)
	}
	if stats.Pageviews != 3 || stats.Visitors != 2 || stats.Visits != 2 || stats.Bounces != 1 || stats.TotalTime != 30 {
		t.Fatalf("unexpected link stats: %+v", stats)
	}

	series, err := svc.GetLinkPageviews(ctx, owner, pLink.ID, baseDay, baseDay.Add(24*time.Hour-time.Second), "UTC", "day", "prev")
	if err != nil {
		t.Fatalf("GetLinkPageviews failed: %v", err)
	}
	if len(series.Pageviews) != 1 || series.Pageviews[0].Y != 3 || series.Compare == nil {
		t.Fatalf("unexpected link pageviews series: %+v", series)
	}

	domains, err := svc.GetLinkMetrics(ctx, owner, pLink.ID, "domain", baseDay, baseDay.Add(24*time.Hour), 50, 0)
	if err != nil {
		t.Fatalf("GetLinkMetrics(domain) failed: %v", err)
	}
	if len(domains) != 2 || (domains[0].X != "chatgpt.com" && domains[1].X != "chatgpt.com") {
		t.Fatalf("unexpected grouped domain metrics: %+v", domains)
	}
	if _, err := svc.GetLinkMetrics(ctx, owner, pLink.ID, "distinctId", baseDay, baseDay.Add(24*time.Hour), 50, 0); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for unsupported link metric distinctId, got %v", err)
	}

	dr, err := svc.GetLinkDateRange(ctx, owner, pLink.ID)
	if err != nil || dr.StartDate == nil || dr.EndDate == nil {
		t.Fatalf("GetLinkDateRange failed: %+v err=%v", dr, err)
	}

	pxStats, err := svc.GetPixelStats(ctx, owner, pPixel.ID, baseDay, baseDay.Add(24*time.Hour), "")
	if err != nil || pxStats.Pageviews != 1 {
		t.Fatalf("GetPixelStats failed: %+v err=%v", pxStats, err)
	}
	pxChan, err := svc.GetPixelMetrics(ctx, owner, pPixel.ID, "channel", baseDay, baseDay.Add(24*time.Hour), 50, 0)
	if err != nil || len(pxChan) != 1 || pxChan[0].X != "email" {
		t.Fatalf("GetPixelMetrics(channel) failed: %+v err=%v", pxChan, err)
	}
	pxCharts, err := svc.GetPixelCharts(ctx, owner, []uuid.UUID{pPixel.ID}, baseDay, baseDay.Add(24*time.Hour), "UTC")
	if err != nil || pxCharts[pPixel.ID].Total != 1 {
		t.Fatalf("GetPixelCharts failed: %+v err=%v", pxCharts, err)
	}
	if _, err := svc.GetPixelPageviews(ctx, owner, pPixel.ID, baseDay, baseDay.Add(24*time.Hour), "UTC", "hour", ""); err != nil {
		t.Fatalf("GetPixelPageviews failed: %v", err)
	}
	if pxDR, err := svc.GetPixelDateRange(ctx, owner, pPixel.ID); err != nil || pxDR.StartDate == nil {
		t.Fatalf("GetPixelDateRange failed: %+v err=%v", pxDR, err)
	}

	// Cascade cleanup on DeleteLink and DeletePixel (events + shares removed).
	lShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityLink, pLink.ID, "Share L", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("CreateShare(link) failed: %v", err)
	}
	pShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityPixel, pPixel.ID, "Share P", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("CreateShare(pixel) failed: %v", err)
	}

	if err := svc.DeleteLink(ctx, owner, pLink.ID); err != nil {
		t.Fatalf("DeleteLink failed: %v", err)
	}
	if len(st.linkEvents) != 0 {
		t.Fatalf("expected linkEvents cleaned up after DeleteLink, got %d", len(st.linkEvents))
	}
	if _, err := st.GetShareByID(ctx, lShare.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected link share cascade deleted, got %v", err)
	}

	if err := svc.DeletePixel(ctx, owner, pPixel.ID); err != nil {
		t.Fatalf("DeletePixel failed: %v", err)
	}
	if len(st.pixelEvents) != 0 {
		t.Fatalf("expected pixelEvents cleaned up after DeletePixel, got %d", len(st.pixelEvents))
	}
	if _, err := st.GetShareByID(ctx, pShare.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected pixel share cascade deleted, got %v", err)
	}
}

func TestBoardsDashboardValidationAndClone(t *testing.T) {
	ctx := context.Background()
	svc, st, now := newTestService(t, baseConfig())

	owner := seedTestUser(t, st, "bowner", domain.RoleUser)
	other := seedTestUser(t, st, "bother", domain.RoleUser)
	viewer := seedTestUser(t, st, "bviewer", domain.RoleViewOnly)

	ownerSite, err := svc.CreateWebsite(ctx, owner, "Owner Site", "owner.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite(owner) failed: %v", err)
	}
	otherSite, err := svc.CreateWebsite(ctx, other, "Other Site", "other.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite(other) failed: %v", err)
	}
	ownerLink, err := svc.CreateLink(ctx, owner, "Owner Link", "https://owner.example.com/go", "", nil)
	if err != nil {
		t.Fatalf("CreateLink(owner) failed: %v", err)
	}
	otherPixel, err := svc.CreatePixel(ctx, other, "Other Pixel", "", nil)
	if err != nil {
		t.Fatalf("CreatePixel(other) failed: %v", err)
	}

	// Board validation rejects inaccessible top-level and component entity references.
	if _, err := svc.CreateBoard(ctx, owner, domain.BoardTypeWebsite, "Sneaky Top", "", domain.BoardParameters{
		WebsiteID: &otherSite.ID,
	}, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for inaccessible top-level websiteId, got %v", err)
	}
	if _, err := svc.CreateBoard(ctx, owner, domain.BoardTypeMixed, "Sneaky Pixel", "", domain.BoardParameters{
		PixelID: &otherPixel.ID,
	}, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for inaccessible top-level pixelId, got %v", err)
	}
	if _, err := svc.CreateBoard(ctx, owner, domain.BoardTypeMixed, "Sneaky Comp", "", domain.BoardParameters{
		Rows: []domain.BoardRow{{
			Columns: []domain.BoardColumn{{
				Component: &domain.BoardComponent{
					Type: "website_stats", EntityType: "website", EntityID: &otherSite.ID,
				},
			}},
		}},
	}, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for inaccessible component entityId, got %v", err)
	}

	board, err := svc.CreateBoard(ctx, owner, domain.BoardTypeMixed, "Valid Board", "Overview", domain.BoardParameters{
		WebsiteID: &ownerSite.ID,
		LinkID:    &ownerLink.ID,
		Rows: []domain.BoardRow{{
			ID: "r1",
			Columns: []domain.BoardColumn{{
				ID:   "c1",
				Size: 6,
				Component: &domain.BoardComponent{
					Type: "website_stats", EntityType: "website", WebsiteID: &ownerSite.ID, EntityID: &ownerSite.ID,
				},
			}},
		}},
	}, nil)
	if err != nil {
		t.Fatalf("CreateBoard failed: %v", err)
	}

	// Clone board works for regular boards.
	cloned, err := svc.CloneBoard(ctx, owner, board.ID, "Cloned Board", "", nil, nil)
	if err != nil {
		t.Fatalf("CloneBoard failed: %v", err)
	}
	if cloned.ID == board.ID || cloned.Name != "Cloned Board" || cloned.Type != domain.BoardTypeMixed {
		t.Fatalf("unexpected cloned board: %+v", cloned)
	}

	// SaveDashboard + GetDashboard + reject CloneBoard on dashboard.
	if _, err := svc.SaveDashboard(ctx, viewer, "Nope", "", domain.BoardParameters{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for view-only SaveDashboard, got %v", err)
	}

	dash, err := svc.SaveDashboard(ctx, owner, "My Home", "KPIs", domain.BoardParameters{
		WebsiteID: &ownerSite.ID,
	})
	if err != nil {
		t.Fatalf("SaveDashboard failed: %v", err)
	}
	if dash.Type != domain.BoardTypeDashboard {
		t.Fatalf("expected board type dashboard, got %q", dash.Type)
	}
	if _, err := svc.CloneBoard(ctx, owner, dash.ID, "Clone Dash", "", nil, nil); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation when cloning dashboard, got %v", err)
	}

	// Ingest website event for GetDashboard summary.
	sessID := uuid.New()
	if err := st.IngestEvents(ctx, []store.EventEnvelope{{
		EventID:   uuid.New(),
		WebsiteID: ownerSite.ID,
		SessionID: sessID,
		VisitID:   uuid.New(),
		EventType: 1,
		URLPath:   "/",
		CreatedAt: now.Add(-2 * time.Minute),
	}}); err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	gotDash, summary, err := svc.GetDashboard(ctx, owner, now.Add(-24*time.Hour), *now)
	if err != nil {
		t.Fatalf("GetDashboard failed: %v", err)
	}
	if gotDash == nil || gotDash.ID != dash.ID {
		t.Fatalf("expected dashboard %v, got %+v", dash.ID, gotDash)
	}
	if summary.WebsitesCount != 1 || summary.LinksCount != 1 || summary.BoardsCount != 2 ||
		summary.TotalPageviews != 1 || summary.TotalVisitors != 1 || summary.ActiveNow != 1 || len(summary.Portfolio) != 1 {
		t.Fatalf("unexpected dashboard summary: %+v", summary)
	}
}

func TestSharesVerificationAndBoardIsolation(t *testing.T) {
	ctx := context.Background()
	// Also test fallback CSPRNG secret when AppSecret is empty.
	cfg := baseConfig()
	cfg.AppSecret = ""
	svc, st, now := newTestService(t, cfg)

	owner := seedTestUser(t, st, "sowner", domain.RoleUser)
	manager := seedTestUser(t, st, "smanager", domain.RoleUser)
	member := seedTestUser(t, st, "smember", domain.RoleUser)
	viewer := seedTestUser(t, st, "sviewer", domain.RoleUser)

	team, err := svc.CreateTeam(ctx, owner, "Analytics Team")
	if err != nil {
		t.Fatalf("CreateTeam failed: %v", err)
	}
	if err := st.UpsertTeamMember(ctx, domain.TeamMember{
		ID: uuid.New(), TeamID: team.ID, UserID: manager.User.ID, Role: domain.TeamRoleManager, Source: "local", CreatedAt: *now, UpdatedAt: *now,
	}); err != nil {
		t.Fatalf("UpsertTeamMember(manager) failed: %v", err)
	}
	if err := st.UpsertTeamMember(ctx, domain.TeamMember{
		ID: uuid.New(), TeamID: team.ID, UserID: member.User.ID, Role: domain.TeamRoleMember, Source: "local", CreatedAt: *now, UpdatedAt: *now,
	}); err != nil {
		t.Fatalf("UpsertTeamMember(member) failed: %v", err)
	}
	if err := st.UpsertTeamMember(ctx, domain.TeamMember{
		ID: uuid.New(), TeamID: team.ID, UserID: viewer.User.ID, Role: domain.TeamRoleViewOnly, Source: "local", CreatedAt: *now, UpdatedAt: *now,
	}); err != nil {
		t.Fatalf("UpsertTeamMember(viewer) failed: %v", err)
	}

	teamSite, err := svc.CreateWebsite(ctx, owner, "Team Site", "team.example.com", &team.ID)
	if err != nil {
		t.Fatalf("CreateWebsite(team) failed: %v", err)
	}
	personalSite, err := svc.CreateWebsite(ctx, owner, "Personal Site", "personal.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite(personal) failed: %v", err)
	}
	teamLink, err := svc.CreateLink(ctx, owner, "Team Link", "https://team.example.com/go", "team-lnk", &team.ID)
	if err != nil {
		t.Fatalf("CreateLink(team) failed: %v", err)
	}
	teamPixel, err := svc.CreatePixel(ctx, owner, "Team Pixel", "team-pix", &team.ID)
	if err != nil {
		t.Fatalf("CreatePixel(team) failed: %v", err)
	}

	// Seed analytics events for teamSite and teamLink.
	sessID := uuid.New()
	if err := st.IngestEvents(ctx, []store.EventEnvelope{{
		EventID:    uuid.New(),
		WebsiteID:  teamSite.ID,
		SessionID:  sessID,
		VisitID:    uuid.New(),
		EventType:  1,
		URLPath:    "/home",
		DistinctID: "user-42",
		Country:    "US",
		CreatedAt:  now.Add(-1 * time.Hour),
	}}); err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}
	if err := svc.RecordLinkEvent(ctx, domain.EntityHitEnvelope{
		EntityID: teamLink.ID, SessionID: sessID, VisitID: uuid.New(),
		CreatedAt: now.Add(-30 * time.Minute), URLPath: "/go", Country: "US",
	}); err != nil {
		t.Fatalf("RecordLinkEvent failed: %v", err)
	}

	// Share RBAC: viewer and member cannot create/update/delete; manager and owner succeed.
	allowFilterFalse := false
	if _, err := svc.CreateShare(ctx, viewer, domain.ShareEntityWebsite, teamSite.ID, "Viewer Nope", "", domain.ShareParameters{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for team viewer CreateShare, got %v", err)
	}
	if _, err := svc.CreateShare(ctx, member, domain.ShareEntityWebsite, teamSite.ID, "Member Nope", "", domain.ShareParameters{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for team member CreateShare, got %v", err)
	}
	wShare, err := svc.CreateShare(ctx, manager, domain.ShareEntityWebsite, teamSite.ID, "Team Site Share", "", domain.ShareParameters{
		AllowFilter: &allowFilterFalse,
		Theme:       "dark",
		Sections:    map[string]bool{"overview": true, "realtime": false},
	})
	if err != nil {
		t.Fatalf("manager CreateShare failed: %v", err)
	}
	if _, err := svc.UpdateShare(ctx, member, wShare.ID, "Member Update Nope", wShare.Slug, domain.ShareParameters{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for member UpdateShare, got %v", err)
	}
	if err := svc.DeleteShare(ctx, member, wShare.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for member DeleteShare, got %v", err)
	}

	// Resolve + verify token + tamper rejection + live section update + live deletion 404.
	_, tokPayload, tokenStr, err := svc.ResolvePublicShare(ctx, wShare.Slug)
	if err != nil || tokPayload.EntityID != teamSite.ID {
		t.Fatalf("ResolvePublicShare failed: %+v err=%v", tokPayload, err)
	}
	if _, _, err := svc.VerifyPublicShareToken(ctx, wShare.Slug, tokenStr+"tamper"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for tampered token, got %v", err)
	}
	if _, _, err := svc.VerifyPublicShareToken(ctx, "other-slug", tokenStr); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for slug mismatch, got %v", err)
	}
	_, verifiedPayload, err := svc.VerifyPublicShareToken(ctx, wShare.Slug, tokenStr)
	if err != nil {
		t.Fatalf("VerifyPublicShareToken failed: %v", err)
	}
	if verifiedPayload.Parameters.IsSectionAllowed("realtime") || !verifiedPayload.Parameters.IsSectionAllowed("overview") {
		t.Fatalf("unexpected share sections: %+v", verifiedPayload.Parameters.Sections)
	}

	// AllowFilter: false blocks interactive predicates.
	if _, err := svc.GetSharedStats(ctx, verifiedPayload, uuid.Nil, store.AnalyticsFilter{
		StartAt: now.Add(-2 * time.Hour), EndAt: *now,
		Predicates: []store.FilterPredicate{{Field: "country", Operator: store.OpEq, Value: "US"}},
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden when filtering disabled, got %v", err)
	}
	sharedStats, err := svc.GetSharedStats(ctx, verifiedPayload, uuid.Nil, store.AnalyticsFilter{
		StartAt: now.Add(-2 * time.Hour), EndAt: *now,
	})
	if err != nil || sharedStats.Pageviews != 1 {
		t.Fatalf("GetSharedStats(website) failed: %+v err=%v", sharedStats, err)
	}

	// UpdateShare section toggles take immediate effect on VerifyPublicShareToken without re-minting token.
	if _, err := svc.UpdateShare(ctx, manager, wShare.ID, "Updated", wShare.Slug, domain.ShareParameters{
		Sections: map[string]bool{"overview": false},
	}); err != nil {
		t.Fatalf("UpdateShare failed: %v", err)
	}
	_, updatedPayload, err := svc.VerifyPublicShareToken(ctx, wShare.Slug, tokenStr)
	if err != nil {
		t.Fatalf("VerifyPublicShareToken after update failed: %v", err)
	}
	if updatedPayload.Parameters.IsSectionAllowed("overview") {
		t.Fatalf("expected live updated overview=false to take effect immediately")
	}
	if _, err := svc.GetSharedStats(ctx, updatedPayload, uuid.Nil, store.AnalyticsFilter{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden when overview section disabled, got %v", err)
	}

	// DeleteShare causes VerifyPublicShareToken to immediately return ErrNotFound (404).
	if err := svc.DeleteShare(ctx, owner, wShare.ID); err != nil {
		t.Fatalf("DeleteShare failed: %v", err)
	}
	if _, _, err := svc.VerifyPublicShareToken(ctx, wShare.Slug, tokenStr); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after DeleteShare, got %v", err)
	}

	// Board share isolation: team board must exclude personalSite even if referenced in stored board layout!
	teamBoard, err := st.CreateBoard(ctx, domain.Board{
		Type:   domain.BoardTypeMixed,
		Name:   "Team Board",
		TeamID: &team.ID,
		Parameters: domain.BoardParameters{
			WebsiteID: &personalSite.ID, // injected personal site outside team!
			LinkID:    &teamLink.ID,
			PixelID:   &teamPixel.ID,
			Rows: []domain.BoardRow{{
				ID: "r1",
				Columns: []domain.BoardColumn{
					{ID: "c1", Component: &domain.BoardComponent{Type: "website", EntityType: "website", WebsiteID: &teamSite.ID, EntityID: &teamSite.ID}},
					{ID: "c2", Component: &domain.BoardComponent{Type: "website", EntityType: "website", WebsiteID: &personalSite.ID, EntityID: &personalSite.ID}},
				},
			}},
		},
	})
	if err != nil {
		t.Fatalf("st.CreateBoard failed: %v", err)
	}
	bShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityBoard, teamBoard.ID, "Team Board Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("CreateShare(board) failed: %v", err)
	}

	_, boardTokPayload, boardTokenStr, err := svc.ResolvePublicShare(ctx, bShare.Slug)
	if err != nil {
		t.Fatalf("ResolvePublicShare(board) failed: %v", err)
	}
	if len(boardTokPayload.WebsiteIDs) != 1 || boardTokPayload.WebsiteIDs[0] != teamSite.ID {
		t.Fatalf("expected team board share scoped strictly to teamSite, got %+v", boardTokPayload.WebsiteIDs)
	}
	if len(boardTokPayload.LinkIDs) != 1 || boardTokPayload.LinkIDs[0] != teamLink.ID {
		t.Fatalf("expected team board share linkIDs=[teamLink], got %+v", boardTokPayload.LinkIDs)
	}
	if len(boardTokPayload.PixelIDs) != 1 || boardTokPayload.PixelIDs[0] != teamPixel.ID {
		t.Fatalf("expected team board share pixelIDs=[teamPixel], got %+v", boardTokPayload.PixelIDs)
	}
	if IsSharedSectionAllowed(boardTokPayload, "sessions") {
		t.Fatalf("expected row-level sessions section always denied on board shares")
	}

	// VerifyPublicShareToken preserves strict isolation and rejects querying personalSite or distinctId.
	_, verifiedBoardPayload, err := svc.VerifyPublicShareToken(ctx, bShare.Slug, boardTokenStr)
	if err != nil {
		t.Fatalf("VerifyPublicShareToken(board) failed: %v", err)
	}
	if _, err := svc.GetSharedStats(ctx, verifiedBoardPayload, personalSite.ID, store.AnalyticsFilter{}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound querying out-of-team website on board share, got %v", err)
	}
	if _, err := svc.GetSharedMetrics(ctx, verifiedBoardPayload, teamSite.ID, "distinctId", store.AnalyticsFilter{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for distinctId on board share, got %v", err)
	}

	// Valid queries on board share for teamSite and teamLink succeed.
	if stBoardSite, err := svc.GetSharedStats(ctx, verifiedBoardPayload, teamSite.ID, store.AnalyticsFilter{
		StartAt: now.Add(-2 * time.Hour), EndAt: *now,
	}); err != nil || stBoardSite.Pageviews != 1 {
		t.Fatalf("GetSharedStats(board->website) failed: %+v err=%v", stBoardSite, err)
	}
	if stBoardLink, err := svc.GetSharedStats(ctx, verifiedBoardPayload, teamLink.ID, store.AnalyticsFilter{
		StartAt: now.Add(-2 * time.Hour), EndAt: *now,
	}); err != nil || stBoardLink.Pageviews != 1 {
		t.Fatalf("GetSharedStats(board->link) failed: %+v err=%v", stBoardLink, err)
	}
	if pvBoardLink, err := svc.GetSharedPageviews(ctx, verifiedBoardPayload, teamLink.ID, store.AnalyticsFilter{
		StartAt: now.Add(-2 * time.Hour), EndAt: *now,
	}); err != nil || len(pvBoardLink.Pageviews) == 0 {
		t.Fatalf("GetSharedPageviews(board->link) failed: %+v err=%v", pvBoardLink, err)
	}
	if mBoard, err := svc.GetSharedMetrics(ctx, verifiedBoardPayload, teamSite.ID, "country", store.AnalyticsFilter{
		StartAt: now.Add(-2 * time.Hour), EndAt: *now,
	}); err != nil || len(mBoard) != 1 || mBoard[0].X != "US" {
		t.Fatalf("GetSharedMetrics(board->website, country) failed: %+v err=%v", mBoard, err)
	}
	if drBoard, err := svc.GetSharedDateRange(ctx, verifiedBoardPayload, teamLink.ID); err != nil || drBoard.StartDate == nil {
		t.Fatalf("GetSharedDateRange(board->link) failed: %+v err=%v", drBoard, err)
	}

	gotSharedBoard, err := svc.GetSharedBoard(ctx, verifiedBoardPayload)
	if err != nil {
		t.Fatalf("GetSharedBoard failed: %v", err)
	}
	if gotSharedBoard.Parameters.WebsiteID != nil {
		t.Fatalf("expected out-of-scope personal WebsiteID stripped from GetSharedBoard, got %v", gotSharedBoard.Parameters.WebsiteID)
	}

	name, meta, err := svc.GetSharedEntityName(ctx, domain.ShareEntityWebsite, teamSite.ID)
	if err != nil || name != "Team Site" || meta != "team.example.com" {
		t.Fatalf("GetSharedEntityName(website) = %q, %q, %v", name, meta, err)
	}
	name, meta, err = svc.GetSharedEntityName(ctx, domain.ShareEntityLink, teamLink.ID)
	if err != nil || name != "Team Link" || meta != "team-lnk" {
		t.Fatalf("GetSharedEntityName(link) = %q, %q, %v", name, meta, err)
	}

	// Verify Cross-Service secret isolation: another Service with configured AppSecret rejects token signed by fallback secret.
	otherSvc, _, _ := newTestService(t, baseConfig())
	if _, _, err := otherSvc.VerifyPublicShareToken(ctx, bShare.Slug, boardTokenStr); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized across mismatched signing secrets, got %v", err)
	}
}

func TestPhase6AuditFixes(t *testing.T) {
	ctx := context.Background()
	svc, st, now := newTestService(t, baseConfig())

	owner := seedTestUser(t, st, "auditowner", domain.RoleUser)
	site, err := svc.CreateWebsite(ctx, owner, "Audit Site", "audit.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite failed: %v", err)
	}
	if err := st.IngestEvents(ctx, []store.EventEnvelope{{
		EventID:   uuid.New(),
		WebsiteID: site.ID,
		SessionID: uuid.New(),
		VisitID:   uuid.New(),
		EventType: 1,
		URLPath:   "/",
		CreatedAt: now.Add(-5 * time.Minute),
	}}); err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	// 1. Personal board share scopes to empty entities once owner becomes inactive.
	pBoard, err := svc.CreateBoard(ctx, owner, domain.BoardTypeWebsite, "Owner Board", "", domain.BoardParameters{
		WebsiteID: &site.ID,
	}, nil)
	if err != nil {
		t.Fatalf("CreateBoard failed: %v", err)
	}
	pBoardShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityBoard, pBoard.ID, "Owner Board Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("CreateShare(board) failed: %v", err)
	}
	_, pBoardTok, pBoardTokStr, err := svc.ResolvePublicShare(ctx, pBoardShare.Slug)
	if err != nil {
		t.Fatalf("ResolvePublicShare(board) failed: %v", err)
	}
	if len(pBoardTok.WebsiteIDs) != 1 || pBoardTok.WebsiteIDs[0] != site.ID {
		t.Fatalf("expected active owner board share to include site, got %+v", pBoardTok.WebsiteIDs)
	}

	// 2. Board share service calls reject distinctId predicates and sessions/distinctId metrics.
	distinctPred := []store.FilterPredicate{{Field: "distinctId", Operator: store.OpEq, Value: "user-123"}}
	if _, err := svc.GetSharedStats(ctx, pBoardTok, site.ID, store.AnalyticsFilter{
		StartAt: now.Add(-1 * time.Hour), EndAt: *now, Predicates: distinctPred,
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for distinctId predicate on GetSharedStats, got %v", err)
	}
	if _, err := svc.GetSharedPageviews(ctx, pBoardTok, site.ID, store.AnalyticsFilter{
		StartAt: now.Add(-1 * time.Hour), EndAt: *now, Predicates: distinctPred,
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for distinctId predicate on GetSharedPageviews, got %v", err)
	}
	if _, err := svc.GetSharedMetrics(ctx, pBoardTok, site.ID, "path", store.AnalyticsFilter{
		StartAt: now.Add(-1 * time.Hour), EndAt: *now, Predicates: distinctPred,
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for distinctId predicate on GetSharedMetrics, got %v", err)
	}
	for _, blockedMetric := range []string{"sessions", "distinctId"} {
		if _, err := svc.GetSharedMetrics(ctx, pBoardTok, site.ID, blockedMetric, store.AnalyticsFilter{
			StartAt: now.Add(-1 * time.Hour), EndAt: *now,
		}); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for metric %q on board share, got %v", blockedMetric, err)
		}
	}

	// Deactivate owner -> VerifyPublicShareToken returns ErrNotFound.
	if err := st.UpdateUserActive(ctx, owner.User.ID, false, *now); err != nil {
		t.Fatalf("UpdateUserActive(false) failed: %v", err)
	}
	svc.InvalidateShareScopeCache()
	if _, _, err := svc.VerifyPublicShareToken(ctx, pBoardShare.Slug, pBoardTokStr); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on VerifyPublicShareToken after owner deactivation, got %v", err)
	}

	// Re-activate owner for remaining checks.
	if err := st.UpdateUserActive(ctx, owner.User.ID, true, *now); err != nil {
		t.Fatalf("UpdateUserActive(true) failed: %v", err)
	}
	svc.InvalidateShareScopeCache()

	// 3. Realtime-only website share allows GetSharedRealtime without overview, and AllowFilter=false gates ExcludeBounce & Match.
	allowFilterFalse := false
	rtShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityWebsite, site.ID, "Realtime Only", "", domain.ShareParameters{
		AllowFilter: &allowFilterFalse,
		Sections:    map[string]bool{"overview": false, "realtime": true},
	})
	if err != nil {
		t.Fatalf("CreateShare(realtime-only) failed: %v", err)
	}
	_, rtTok, _, err := svc.ResolvePublicShare(ctx, rtShare.Slug)
	if err != nil {
		t.Fatalf("ResolvePublicShare(realtime-only) failed: %v", err)
	}
	if _, err := svc.GetSharedStats(ctx, rtTok, uuid.Nil, store.AnalyticsFilter{StartAt: now.Add(-1 * time.Hour), EndAt: *now}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for GetSharedStats when overview=false, got %v", err)
	}
	active, err := svc.GetSharedRealtime(ctx, rtTok, uuid.Nil)
	if err != nil || active != 1 {
		t.Fatalf("GetSharedRealtime(realtime-only) = (%d, %v), want (1, nil)", active, err)
	}

	noRTShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityWebsite, site.ID, "Overview Only", "", domain.ShareParameters{
		AllowFilter: &allowFilterFalse,
		Sections:    map[string]bool{"overview": true, "realtime": false},
	})
	if err != nil {
		t.Fatalf("CreateShare(overview-only) failed: %v", err)
	}
	_, noRTTok, _, err := svc.ResolvePublicShare(ctx, noRTShare.Slug)
	if err != nil {
		t.Fatalf("ResolvePublicShare(overview-only) failed: %v", err)
	}
	if _, err := svc.GetSharedRealtime(ctx, noRTTok, uuid.Nil); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for GetSharedRealtime when realtime=false, got %v", err)
	}
	if _, err := svc.GetSharedStats(ctx, noRTTok, uuid.Nil, store.AnalyticsFilter{
		StartAt: now.Add(-1 * time.Hour), EndAt: *now, ExcludeBounce: true,
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for ExcludeBounce when allowFilter=false, got %v", err)
	}
	if _, err := svc.GetSharedStats(ctx, noRTTok, uuid.Nil, store.AnalyticsFilter{
		StartAt: now.Add(-1 * time.Hour), EndAt: *now, Match: "any",
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for Match when allowFilter=false, got %v", err)
	}
}

func TestPhase6M1ShareSectionAndMetricGating(t *testing.T) {
	ctx := context.Background()
	svc, st, now := newTestService(t, baseConfig())

	owner := seedTestUser(t, st, "m1owner", domain.RoleUser)
	site, err := svc.CreateWebsite(ctx, owner, "M1 Site", "m1.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite failed: %v", err)
	}
	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID:    uuid.New(),
			WebsiteID:  site.ID,
			SessionID:  uuid.New(),
			VisitID:    uuid.New(),
			EventType:  1,
			URLPath:    "/landing",
			UTMSource:  "newsletter",
			DistinctID: "user-42",
			CreatedAt:  now.Add(-10 * time.Minute),
		},
		{
			EventID:    uuid.New(),
			WebsiteID:  site.ID,
			SessionID:  uuid.New(),
			VisitID:    uuid.New(),
			EventType:  2,
			EventName:  "signup",
			URLPath:    "/signup",
			DistinctID: "user-42",
			CreatedAt:  now.Add(-5 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	restrictedShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityWebsite, site.ID, "Restricted Share", "", domain.ShareParameters{
		Sections: map[string]bool{
			"overview": true,
			"sessions": false,
			"utm":      false,
			"events":   false,
			"compare":  false,
		},
	})
	if err != nil {
		t.Fatalf("CreateShare(restricted) failed: %v", err)
	}
	_, restrictedTok, _, err := svc.ResolvePublicShare(ctx, restrictedShare.Slug)
	if err != nil {
		t.Fatalf("ResolvePublicShare(restricted) failed: %v", err)
	}

	windowFilter := store.AnalyticsFilter{StartAt: now.Add(-1 * time.Hour), EndAt: *now}

	for _, metric := range []string{"distinctId", "sessions", "utmSource", "event"} {
		if _, err := svc.GetSharedMetrics(ctx, restrictedTok, uuid.Nil, metric, windowFilter); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for GetSharedMetrics(%q), got %v", metric, err)
		}
	}

	for _, pred := range []store.FilterPredicate{
		{Field: "distinctId", Operator: store.OpEq, Value: "user-42"},
		{Field: "utmSource", Operator: store.OpEq, Value: "newsletter"},
		{Field: "eventName", Operator: store.OpEq, Value: "signup"},
	} {
		f := windowFilter
		f.Predicates = []store.FilterPredicate{pred}
		if _, err := svc.GetSharedStats(ctx, restrictedTok, uuid.Nil, f); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for predicate %q on GetSharedStats, got %v", pred.Field, err)
		}
		if _, err := svc.GetSharedPageviews(ctx, restrictedTok, uuid.Nil, f); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for predicate %q on GetSharedPageviews, got %v", pred.Field, err)
		}
		if _, err := svc.GetSharedMetrics(ctx, restrictedTok, uuid.Nil, "path", f); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for predicate %q on GetSharedMetrics, got %v", pred.Field, err)
		}
	}

	cmpFilter := windowFilter
	cmpFilter.Compare = "prev"
	if _, err := svc.GetSharedStats(ctx, restrictedTok, uuid.Nil, cmpFilter); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for Compare=prev on GetSharedStats, got %v", err)
	}
	if _, err := svc.GetSharedPageviews(ctx, restrictedTok, uuid.Nil, cmpFilter); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for Compare=prev on GetSharedPageviews, got %v", err)
	}
	if _, err := svc.GetSharedMetrics(ctx, restrictedTok, uuid.Nil, "path", cmpFilter); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for Compare=prev on GetSharedMetrics, got %v", err)
	}

	// Website share with sessions=true allows distinctId metric, sessions alias, and distinctId predicate.
	sessionsShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityWebsite, site.ID, "Sessions Enabled", "", domain.ShareParameters{
		Sections: map[string]bool{
			"overview": true,
			"sessions": true,
		},
	})
	if err != nil {
		t.Fatalf("CreateShare(sessions) failed: %v", err)
	}
	_, sessionsTok, _, err := svc.ResolvePublicShare(ctx, sessionsShare.Slug)
	if err != nil {
		t.Fatalf("ResolvePublicShare(sessions) failed: %v", err)
	}
	rows, err := svc.GetSharedMetrics(ctx, sessionsTok, uuid.Nil, "distinctId", windowFilter)
	if err != nil || len(rows) != 1 || rows[0].X != "user-42" {
		t.Fatalf("expected distinctId row user-42 when sessions=true, got %+v err=%v", rows, err)
	}
	if _, err := svc.GetSharedMetrics(ctx, sessionsTok, uuid.Nil, "sessions", windowFilter); err != nil {
		t.Fatalf("expected sessions metric allowed on website share when sessions=true, got %v", err)
	}
	distinctFilter := windowFilter
	distinctFilter.Predicates = []store.FilterPredicate{{Field: "distinctId", Operator: store.OpEq, Value: "user-42"}}
	if _, err := svc.GetSharedStats(ctx, sessionsTok, uuid.Nil, distinctFilter); err != nil {
		t.Fatalf("expected distinctId predicate allowed on website share when sessions=true, got %v", err)
	}

	// Board share always forbids distinctId and sessions even if sessions=true is configured.
	board, err := svc.CreateBoard(ctx, owner, domain.BoardTypeWebsite, "M1 Board", "", domain.BoardParameters{
		WebsiteID: &site.ID,
	}, nil)
	if err != nil {
		t.Fatalf("CreateBoard failed: %v", err)
	}
	boardShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityBoard, board.ID, "Board Sessions Blocked", "", domain.ShareParameters{
		Sections: map[string]bool{
			"overview": true,
			"sessions": true,
		},
	})
	if err != nil {
		t.Fatalf("CreateShare(board) failed: %v", err)
	}
	_, boardTok, _, err := svc.ResolvePublicShare(ctx, boardShare.Slug)
	if err != nil {
		t.Fatalf("ResolvePublicShare(board) failed: %v", err)
	}
	if IsSharedSectionAllowed(boardTok, "sessions") {
		t.Fatalf("expected board share to force sessions=false")
	}
	for _, metric := range []string{"distinctId", "sessions"} {
		if _, err := svc.GetSharedMetrics(ctx, boardTok, site.ID, metric, windowFilter); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for %q on board share, got %v", metric, err)
		}
	}
}

func TestPhase6M2S1EmptyAndInvalidShareSections(t *testing.T) {
	ctx := context.Background()
	svc, st, now := newTestService(t, baseConfig())

	owner := seedTestUser(t, st, "m2owner", domain.RoleUser)
	site, err := svc.CreateWebsite(ctx, owner, "M2 Site", "m2.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite failed: %v", err)
	}
	board, err := svc.CreateBoard(ctx, owner, domain.BoardTypeWebsite, "M2 Board", "", domain.BoardParameters{
		WebsiteID: &site.ID,
	}, nil)
	if err != nil {
		t.Fatalf("CreateBoard failed: %v", err)
	}

	emptySections := map[string]bool{}
	params := domain.ShareParameters{Sections: emptySections}
	for _, sec := range []string{"overview", "realtime", "events", "breakdown", "sessions", "utm", "compare"} {
		if params.IsSectionAllowed(sec) {
			t.Fatalf("expected IsSectionAllowed(%q) == false for empty non-nil Sections map", sec)
		}
	}

	wShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityWebsite, site.ID, "Empty Sections Site", "", params)
	if err != nil {
		t.Fatalf("CreateShare(website, empty sections) failed: %v", err)
	}
	_, wTok, _, err := svc.ResolvePublicShare(ctx, wShare.Slug)
	if err != nil {
		t.Fatalf("ResolvePublicShare(website) failed: %v", err)
	}

	bShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityBoard, board.ID, "Empty Sections Board", "", params)
	if err != nil {
		t.Fatalf("CreateShare(board, empty sections) failed: %v", err)
	}
	_, bTok, _, err := svc.ResolvePublicShare(ctx, bShare.Slug)
	if err != nil {
		t.Fatalf("ResolvePublicShare(board) failed: %v", err)
	}

	windowFilter := store.AnalyticsFilter{StartAt: now.Add(-1 * time.Hour), EndAt: *now}
	if _, err := svc.GetSharedStats(ctx, wTok, uuid.Nil, windowFilter); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for GetSharedStats with empty sections, got %v", err)
	}
	if _, err := svc.GetSharedPageviews(ctx, wTok, uuid.Nil, windowFilter); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for GetSharedPageviews with empty sections, got %v", err)
	}
	if _, err := svc.GetSharedRealtime(ctx, wTok, uuid.Nil); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for GetSharedRealtime with empty sections, got %v", err)
	}
	for _, metric := range []string{"path", "event", "utmSource", "distinctId", "sessions"} {
		if _, err := svc.GetSharedMetrics(ctx, wTok, uuid.Nil, metric, windowFilter); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for GetSharedMetrics(%q) with empty sections, got %v", metric, err)
		}
	}
	if _, err := svc.GetSharedBoard(ctx, bTok); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for GetSharedBoard with empty sections, got %v", err)
	}

	// Reject unknown section key ("bogus") and > 32 keys on CreateShare and UpdateShare.
	bogusParams := domain.ShareParameters{Sections: map[string]bool{"bogus": true}}
	if _, err := svc.CreateShare(ctx, owner, domain.ShareEntityWebsite, site.ID, "Bogus", "", bogusParams); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for bogus section on CreateShare, got %v", err)
	}
	if _, err := svc.UpdateShare(ctx, owner, wShare.ID, wShare.Name, wShare.Slug, bogusParams); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for bogus section on UpdateShare, got %v", err)
	}

	tooManySections := make(map[string]bool, domain.MaxShareSectionsKeys+1)
	for i := 0; i < domain.MaxShareSectionsKeys+1; i++ {
		tooManySections[fmt.Sprintf("k%d", i)] = true
	}
	tooManyParams := domain.ShareParameters{Sections: tooManySections}
	if _, err := svc.CreateShare(ctx, owner, domain.ShareEntityWebsite, site.ID, "TooMany", "", tooManyParams); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for >32 section keys on CreateShare, got %v", err)
	}
	if _, err := svc.UpdateShare(ctx, owner, wShare.ID, wShare.Name, wShare.Slug, tooManyParams); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for >32 section keys on UpdateShare, got %v", err)
	}
}

func TestPhase6M3InactiveOwnerAndDeletedTeamRevocation(t *testing.T) {
	ctx := context.Background()
	svc, st, _ := newTestService(t, baseConfig())

	admin := seedTestUser(t, st, "m3admin", domain.RoleAdmin)
	owner := seedTestUser(t, st, "m3owner", domain.RoleUser)

	site, err := svc.CreateWebsite(ctx, owner, "M3 Site", "m3.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite failed: %v", err)
	}
	link, err := svc.CreateLink(ctx, owner, "M3 Link", "https://m3.example.com/go", "m3-link", nil)
	if err != nil {
		t.Fatalf("CreateLink failed: %v", err)
	}
	pixel, err := svc.CreatePixel(ctx, owner, "M3 Pixel", "m3-pixel", nil)
	if err != nil {
		t.Fatalf("CreatePixel failed: %v", err)
	}
	board, err := svc.CreateBoard(ctx, owner, domain.BoardTypeMixed, "M3 Board", "", domain.BoardParameters{
		WebsiteID: &site.ID,
		LinkID:    &link.ID,
		PixelID:   &pixel.ID,
	}, nil)
	if err != nil {
		t.Fatalf("CreateBoard failed: %v", err)
	}

	wShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityWebsite, site.ID, "W Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("CreateShare(website) failed: %v", err)
	}
	lShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityLink, link.ID, "L Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("CreateShare(link) failed: %v", err)
	}
	pShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityPixel, pixel.ID, "P Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("CreateShare(pixel) failed: %v", err)
	}
	bShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityBoard, board.ID, "B Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("CreateShare(board) failed: %v", err)
	}

	shares := []domain.Share{wShare, lShare, pShare, bShare}
	tokens := make([]string, len(shares))
	for i, sh := range shares {
		_, _, tok, err := svc.ResolvePublicShare(ctx, sh.Slug)
		if err != nil {
			t.Fatalf("ResolvePublicShare(%s) failed: %v", sh.EntityType, err)
		}
		if _, _, err := svc.VerifyPublicShareToken(ctx, sh.Slug, tok); err != nil {
			t.Fatalf("VerifyPublicShareToken(%s) failed: %v", sh.EntityType, err)
		}
		tokens[i] = tok
	}
	if _, err := svc.GetLinkBySlugPublic(ctx, link.Slug); err != nil {
		t.Fatalf("GetLinkBySlugPublic active failed: %v", err)
	}
	if _, err := svc.GetPixelBySlugPublic(ctx, pixel.Slug); err != nil {
		t.Fatalf("GetPixelBySlugPublic active failed: %v", err)
	}

	// Deactivate owner: all 4 share types and public link/pixel lookups must return ErrNotFound.
	if _, err := svc.SetUserActive(ctx, admin, owner.User.ID, false); err != nil {
		t.Fatalf("SetUserActive(false) failed: %v", err)
	}
	for i, sh := range shares {
		if _, _, _, err := svc.ResolvePublicShare(ctx, sh.Slug); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("ResolvePublicShare(%s) after owner deactivation expected ErrNotFound, got %v", sh.EntityType, err)
		}
		if _, _, err := svc.VerifyPublicShareToken(ctx, sh.Slug, tokens[i]); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("VerifyPublicShareToken(%s) after owner deactivation expected ErrNotFound, got %v", sh.EntityType, err)
		}
	}
	if _, err := svc.GetLinkBySlugPublic(ctx, link.Slug); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetLinkBySlugPublic after owner deactivation expected ErrNotFound, got %v", err)
	}
	if _, err := svc.GetPixelBySlugPublic(ctx, pixel.Slug); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetPixelBySlugPublic after owner deactivation expected ErrNotFound, got %v", err)
	}

	// Team deletion revokes team shares and public link/pixel lookups.
	teamOwner := seedTestUser(t, st, "m3teamowner", domain.RoleUser)
	team, err := svc.CreateTeam(ctx, teamOwner, "M3 Team")
	if err != nil {
		t.Fatalf("CreateTeam failed: %v", err)
	}
	teamSite, err := svc.CreateWebsite(ctx, teamOwner, "Team Site", "m3team.example.com", &team.ID)
	if err != nil {
		t.Fatalf("CreateWebsite(team) failed: %v", err)
	}
	teamLink, err := svc.CreateLink(ctx, teamOwner, "Team Link", "https://m3team.example.com/go", "m3-team-link", &team.ID)
	if err != nil {
		t.Fatalf("CreateLink(team) failed: %v", err)
	}
	teamPixel, err := svc.CreatePixel(ctx, teamOwner, "Team Pixel", "m3-team-pixel", &team.ID)
	if err != nil {
		t.Fatalf("CreatePixel(team) failed: %v", err)
	}
	teamBoard, err := svc.CreateBoard(ctx, teamOwner, domain.BoardTypeMixed, "Team Board", "", domain.BoardParameters{
		WebsiteID: &teamSite.ID,
	}, &team.ID)
	if err != nil {
		t.Fatalf("CreateBoard(team) failed: %v", err)
	}

	twShare, err := svc.CreateShare(ctx, teamOwner, domain.ShareEntityWebsite, teamSite.ID, "TW", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("CreateShare(team website) failed: %v", err)
	}
	tlShare, err := svc.CreateShare(ctx, teamOwner, domain.ShareEntityLink, teamLink.ID, "TL", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("CreateShare(team link) failed: %v", err)
	}
	tpShare, err := svc.CreateShare(ctx, teamOwner, domain.ShareEntityPixel, teamPixel.ID, "TP", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("CreateShare(team pixel) failed: %v", err)
	}
	tbShare, err := svc.CreateShare(ctx, teamOwner, domain.ShareEntityBoard, teamBoard.ID, "TB", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("CreateShare(team board) failed: %v", err)
	}

	teamShares := []domain.Share{twShare, tlShare, tpShare, tbShare}
	teamTokens := make([]string, len(teamShares))
	for i, sh := range teamShares {
		_, _, tok, err := svc.ResolvePublicShare(ctx, sh.Slug)
		if err != nil {
			t.Fatalf("ResolvePublicShare(team %s) failed: %v", sh.EntityType, err)
		}
		if _, _, err := svc.VerifyPublicShareToken(ctx, sh.Slug, tok); err != nil {
			t.Fatalf("VerifyPublicShareToken(team %s) failed: %v", sh.EntityType, err)
		}
		teamTokens[i] = tok
	}

	if err := svc.DeleteTeam(ctx, teamOwner, team.ID); err != nil {
		t.Fatalf("DeleteTeam failed: %v", err)
	}
	for i, sh := range teamShares {
		if _, _, _, err := svc.ResolvePublicShare(ctx, sh.Slug); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("ResolvePublicShare(team %s) after DeleteTeam expected ErrNotFound, got %v", sh.EntityType, err)
		}
		if _, _, err := svc.VerifyPublicShareToken(ctx, sh.Slug, teamTokens[i]); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("VerifyPublicShareToken(team %s) after DeleteTeam expected ErrNotFound, got %v", sh.EntityType, err)
		}
	}
	if _, err := svc.GetLinkBySlugPublic(ctx, teamLink.Slug); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetLinkBySlugPublic(team) after DeleteTeam expected ErrNotFound, got %v", err)
	}
	if _, err := svc.GetPixelBySlugPublic(ctx, teamPixel.Slug); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetPixelBySlugPublic(team) after DeleteTeam expected ErrNotFound, got %v", err)
	}
}

func TestPhase6M4S2ViewOnlyClampingAndShareRBAC(t *testing.T) {
	ctx := context.Background()
	svc, st, now := newTestService(t, baseConfig())

	owner := seedTestUser(t, st, "m4owner", domain.RoleUser)
	manager := seedTestUser(t, st, "m4manager", domain.RoleUser)
	member := seedTestUser(t, st, "m4member", domain.RoleUser)
	viewer := seedTestUser(t, st, "m4viewer", domain.RoleViewOnly)

	// 1. SyncUserOIDCTeams clamps RoleViewOnly to TeamRoleViewOnly.
	oidcTeam, err := st.EnsureOIDCTeam(ctx, domain.Team{
		ID: uuid.New(), Name: "OIDC Clamp", AccessCode: "OIDCCLAMP", OIDCGroup: "fathom-team-clamp", CreatedAt: *now, UpdatedAt: *now,
	})
	if err != nil {
		t.Fatalf("EnsureOIDCTeam failed: %v", err)
	}
	if err := st.SyncUserOIDCTeams(ctx, viewer.User.ID, []uuid.UUID{oidcTeam.ID}, *now); err != nil {
		t.Fatalf("SyncUserOIDCTeams failed: %v", err)
	}
	syncedMem, err := st.GetTeamMember(ctx, oidcTeam.ID, viewer.User.ID)
	if err != nil {
		t.Fatalf("GetTeamMember(oidc) failed: %v", err)
	}
	if syncedMem.Role != domain.TeamRoleViewOnly {
		t.Fatalf("expected SyncUserOIDCTeams to clamp RoleViewOnly to %q, got %q", domain.TeamRoleViewOnly, syncedMem.Role)
	}

	// 2. resolveTeamAccess clamps RoleViewOnly even if DB record has TeamRoleManager or TeamRoleMember.
	teamMgr, err := svc.CreateTeam(ctx, owner, "M4 Team Mgr")
	if err != nil {
		t.Fatalf("CreateTeam(mgr) failed: %v", err)
	}
	teamMem, err := svc.CreateTeam(ctx, owner, "M4 Team Mem")
	if err != nil {
		t.Fatalf("CreateTeam(mem) failed: %v", err)
	}
	for _, m := range []domain.TeamMember{
		{ID: uuid.New(), TeamID: teamMgr.ID, UserID: manager.User.ID, Role: domain.TeamRoleManager, Source: "local", CreatedAt: *now, UpdatedAt: *now},
		{ID: uuid.New(), TeamID: teamMgr.ID, UserID: member.User.ID, Role: domain.TeamRoleMember, Source: "local", CreatedAt: *now, UpdatedAt: *now},
		{ID: uuid.New(), TeamID: teamMgr.ID, UserID: viewer.User.ID, Role: domain.TeamRoleManager, Source: "local", CreatedAt: *now, UpdatedAt: *now},
		{ID: uuid.New(), TeamID: teamMem.ID, UserID: viewer.User.ID, Role: domain.TeamRoleMember, Source: "local", CreatedAt: *now, UpdatedAt: *now},
	} {
		if err := st.UpsertTeamMember(ctx, m); err != nil {
			t.Fatalf("UpsertTeamMember failed: %v", err)
		}
	}
	for _, tid := range []uuid.UUID{teamMgr.ID, teamMem.ID} {
		ta, err := svc.resolveTeamAccess(ctx, viewer, tid)
		if err != nil {
			t.Fatalf("resolveTeamAccess(%s) failed: %v", tid, err)
		}
		if ta.role != domain.TeamRoleViewOnly || ta.canWrite || ta.canManage {
			t.Fatalf("expected clamped TeamRoleViewOnly with canWrite=false, canManage=false, got %+v", ta)
		}
	}

	// 3. ListAccessibleLinks/Pixels/Boards/Websites clamp CanWrite/CanManage for RoleViewOnly.
	site, err := svc.CreateWebsite(ctx, owner, "M4 Site", "m4.example.com", &teamMgr.ID)
	if err != nil {
		t.Fatalf("CreateWebsite failed: %v", err)
	}
	link, err := svc.CreateLink(ctx, owner, "M4 Link", "https://m4.example.com/go", "", &teamMgr.ID)
	if err != nil {
		t.Fatalf("CreateLink failed: %v", err)
	}
	pixel, err := svc.CreatePixel(ctx, owner, "M4 Pixel", "", &teamMgr.ID)
	if err != nil {
		t.Fatalf("CreatePixel failed: %v", err)
	}
	board, err := svc.CreateBoard(ctx, owner, domain.BoardTypeWebsite, "M4 Board", "", domain.BoardParameters{
		WebsiteID: &site.ID,
	}, &teamMgr.ID)
	if err != nil {
		t.Fatalf("CreateBoard failed: %v", err)
	}

	wsList, err := svc.ListAccessibleWebsites(ctx, viewer)
	if err != nil || len(wsList) != 1 || wsList[0].CanManage || wsList[0].EffectiveRole != string(domain.TeamRoleViewOnly) {
		t.Fatalf("ListAccessibleWebsites clamped mismatch: %+v err=%v", wsList, err)
	}
	lList, err := svc.ListAccessibleLinks(ctx, viewer)
	if err != nil || len(lList) != 1 || lList[0].CanWrite || lList[0].CanManage || lList[0].EffectiveRole != string(domain.TeamRoleViewOnly) {
		t.Fatalf("ListAccessibleLinks clamped mismatch: %+v err=%v", lList, err)
	}
	pList, err := svc.ListAccessiblePixels(ctx, viewer)
	if err != nil || len(pList) != 1 || pList[0].CanWrite || pList[0].CanManage || pList[0].EffectiveRole != string(domain.TeamRoleViewOnly) {
		t.Fatalf("ListAccessiblePixels clamped mismatch: %+v err=%v", pList, err)
	}
	bList, err := svc.ListAccessibleBoards(ctx, viewer)
	if err != nil || len(bList) != 1 || bList[0].CanWrite || bList[0].CanManage || bList[0].EffectiveRole != string(domain.TeamRoleViewOnly) {
		t.Fatalf("ListAccessibleBoards clamped mismatch: %+v err=%v", bList, err)
	}

	// 4. team-member cannot CreateShare/UpdateShare/DeleteShare; team-manager and team-owner succeed.
	if _, err := svc.CreateShare(ctx, member, domain.ShareEntityWebsite, site.ID, "Member Nope", "", domain.ShareParameters{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for team-member CreateShare, got %v", err)
	}
	mgrShare, err := svc.CreateShare(ctx, manager, domain.ShareEntityLink, link.ID, "Mgr Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("team-manager CreateShare failed: %v", err)
	}
	if _, err := svc.UpdateShare(ctx, member, mgrShare.ID, "Member Edit", mgrShare.Slug, domain.ShareParameters{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for team-member UpdateShare, got %v", err)
	}
	if err := svc.DeleteShare(ctx, member, mgrShare.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for team-member DeleteShare, got %v", err)
	}
	if _, err := svc.UpdateShare(ctx, manager, mgrShare.ID, "Mgr Updated", mgrShare.Slug, domain.ShareParameters{}); err != nil {
		t.Fatalf("team-manager UpdateShare failed: %v", err)
	}
	if err := svc.DeleteShare(ctx, manager, mgrShare.ID); err != nil {
		t.Fatalf("team-manager DeleteShare failed: %v", err)
	}

	ownerShare, err := svc.CreateShare(ctx, owner, domain.ShareEntityBoard, board.ID, "Owner Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("team-owner CreateShare failed: %v", err)
	}
	if _, err := svc.UpdateShare(ctx, owner, ownerShare.ID, "Owner Updated", ownerShare.Slug, domain.ShareParameters{}); err != nil {
		t.Fatalf("team-owner UpdateShare failed: %v", err)
	}
	if err := svc.DeleteShare(ctx, owner, ownerShare.ID); err != nil {
		t.Fatalf("team-owner DeleteShare failed: %v", err)
	}
	_ = pixel

	// 5. Sharing BoardTypeDashboard returns ErrValidation.
	dash, err := svc.SaveDashboard(ctx, owner, "Owner Home", "", domain.BoardParameters{})
	if err != nil {
		t.Fatalf("SaveDashboard failed: %v", err)
	}
	if _, err := svc.CreateShare(ctx, owner, domain.ShareEntityBoard, dash.ID, "Dash Share", "", domain.ShareParameters{}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation when sharing BoardTypeDashboard, got %v", err)
	}
}

func TestPhase6M5BoardShapeCapsAndScopeCache(t *testing.T) {
	ctx := context.Background()
	svc, st, now := newTestService(t, baseConfig())

	owner := seedTestUser(t, st, "m5owner", domain.RoleUser)
	site, err := svc.CreateWebsite(ctx, owner, "M5 Site", "m5.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite failed: %v", err)
	}
	validBoard, err := svc.CreateBoard(ctx, owner, domain.BoardTypeWebsite, "Base Board", "", domain.BoardParameters{
		WebsiteID: &site.ID,
	}, nil)
	if err != nil {
		t.Fatalf("CreateBoard(base) failed: %v", err)
	}

	tooManyRows := domain.BoardParameters{
		Rows: make([]domain.BoardRow, domain.MaxBoardRows+1),
	}
	tooManyCols := domain.BoardParameters{
		Rows: []domain.BoardRow{{
			Columns: make([]domain.BoardColumn, domain.MaxBoardColumnsPerRow+1),
		}},
	}
	// 11 rows: 10 rows x 10 components + 1 row x 1 component = 101 components (> MaxBoardComponents=100)
	compRows := make([]domain.BoardRow, 11)
	for r := 0; r < 10; r++ {
		cols := make([]domain.BoardColumn, 10)
		for c := 0; c < 10; c++ {
			cols[c] = domain.BoardColumn{Component: &domain.BoardComponent{Type: "website_stats"}}
		}
		compRows[r] = domain.BoardRow{Columns: cols}
	}
	compRows[10] = domain.BoardRow{Columns: []domain.BoardColumn{{Component: &domain.BoardComponent{Type: "website_stats"}}}}
	tooManyComps := domain.BoardParameters{Rows: compRows}

	tooManyProps := make(map[string]any, domain.MaxBoardPropsKeys+1)
	for i := 0; i < domain.MaxBoardPropsKeys+1; i++ {
		tooManyProps[fmt.Sprintf("p%d", i)] = i
	}
	tooManyPropParams := domain.BoardParameters{
		Rows: []domain.BoardRow{{
			Columns: []domain.BoardColumn{{
				Component: &domain.BoardComponent{Type: "website_stats", Props: tooManyProps},
			}},
		}},
	}

	invalidShapes := []struct {
		name   string
		params domain.BoardParameters
	}{
		{"too many rows", tooManyRows},
		{"too many cols", tooManyCols},
		{"too many components", tooManyComps},
		{"too many props keys", tooManyPropParams},
	}

	for _, tc := range invalidShapes {
		if _, err := svc.CreateBoard(ctx, owner, domain.BoardTypeWebsite, "Bad", "", tc.params, nil); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("CreateBoard(%s) expected ErrValidation, got %v", tc.name, err)
		}
		if _, err := svc.UpdateBoard(ctx, owner, validBoard.ID, "Bad", "", tc.params); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("UpdateBoard(%s) expected ErrValidation, got %v", tc.name, err)
		}
		p := tc.params
		if _, err := svc.CloneBoard(ctx, owner, validBoard.ID, "Bad Clone", "", &p, nil); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("CloneBoard(%s) expected ErrValidation, got %v", tc.name, err)
		}
		if _, err := svc.SaveDashboard(ctx, owner, "Bad Dash", "", tc.params); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("SaveDashboard(%s) expected ErrValidation, got %v", tc.name, err)
		}
	}

	// Scope cache hit, TTL expiry, and explicit invalidation on VerifyPublicShareToken.
	sh, err := svc.CreateShare(ctx, owner, domain.ShareEntityWebsite, site.ID, "Cache Share", "", domain.ShareParameters{
		Sections: map[string]bool{"overview": true},
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}
	_, _, tokStr, err := svc.ResolvePublicShare(ctx, sh.Slug)
	if err != nil {
		t.Fatalf("ResolvePublicShare failed: %v", err)
	}

	// First VerifyPublicShareToken populates cache at *now (TTL 15s).
	_, verified, err := svc.VerifyPublicShareToken(ctx, sh.Slug, tokStr)
	if err != nil || !verified.Parameters.IsSectionAllowed("overview") {
		t.Fatalf("initial VerifyPublicShareToken failed: %+v err=%v", verified, err)
	}

	// Mutate store directly without going through svc.UpdateShare so cache stays populated.
	mutated := sh
	mutated.Parameters = domain.ShareParameters{Sections: map[string]bool{"overview": false}}
	if _, err := st.UpdateShare(ctx, mutated); err != nil {
		t.Fatalf("st.UpdateShare failed: %v", err)
	}

	// Within TTL (+10s < 15s): cache hit returns cached overview=true.
	*now = now.Add(10 * time.Second)
	_, cachedVerified, err := svc.VerifyPublicShareToken(ctx, sh.Slug, tokStr)
	if err != nil || !cachedVerified.Parameters.IsSectionAllowed("overview") {
		t.Fatalf("expected cache hit returning overview=true within TTL, got %+v err=%v", cachedVerified.Parameters.Sections, err)
	}

	// Past TTL (+6s => +16s >= 15s): cache miss refreshes from store and sees overview=false.
	*now = now.Add(6 * time.Second)
	_, expiredVerified, err := svc.VerifyPublicShareToken(ctx, sh.Slug, tokStr)
	if err != nil || expiredVerified.Parameters.IsSectionAllowed("overview") {
		t.Fatalf("expected expired cache miss returning overview=false, got %+v err=%v", expiredVerified.Parameters.Sections, err)
	}

	// Re-mutate directly in store to overview=true, verify hit, then InvalidateShareScopeCache forces immediate refresh.
	mutated.Parameters = domain.ShareParameters{Sections: map[string]bool{"overview": true}}
	if _, err := st.UpdateShare(ctx, mutated); err != nil {
		t.Fatalf("st.UpdateShare(true) failed: %v", err)
	}
	_, stillCached, err := svc.VerifyPublicShareToken(ctx, sh.Slug, tokStr)
	if err != nil || stillCached.Parameters.IsSectionAllowed("overview") {
		t.Fatalf("expected cached overview=false before invalidation, got %+v err=%v", stillCached.Parameters.Sections, err)
	}

	svc.InvalidateShareScopeCache(sh.ID)
	_, invalidatedVerified, err := svc.VerifyPublicShareToken(ctx, sh.Slug, tokStr)
	if err != nil || !invalidatedVerified.Parameters.IsSectionAllowed("overview") {
		t.Fatalf("expected overview=true after InvalidateShareScopeCache, got %+v err=%v", invalidatedVerified.Parameters.Sections, err)
	}
}

func TestPhase6S9MemStoreNormalizationExistenceAndDedup(t *testing.T) {
	ctx := context.Background()
	svc, st, now := newTestService(t, baseConfig())

	owner := seedTestUser(t, st, "s9owner", domain.RoleUser)
	link, err := svc.CreateLink(ctx, owner, "S9 Link", "https://s9.example.com/go", "", nil)
	if err != nil {
		t.Fatalf("CreateLink failed: %v", err)
	}
	pixel, err := svc.CreatePixel(ctx, owner, "S9 Pixel", "", nil)
	if err != nil {
		t.Fatalf("CreatePixel failed: %v", err)
	}

	// Truncation parity via RecordLinkEvent / NormalizeEntityHit (multi-byte runes + whitespace country).
	evID := uuid.New()
	longBrowser := strings.Repeat("é", 25)
	longPath := "/" + strings.Repeat("p", 550)
	if err := svc.RecordLinkEvent(ctx, domain.EntityHitEnvelope{
		EventID:   evID,
		EntityID:  link.ID,
		SessionID: uuid.New(),
		VisitID:   uuid.New(),
		CreatedAt: *now,
		Browser:   longBrowser,
		URLPath:   longPath,
		Country:   " USA ",
	}); err != nil {
		t.Fatalf("RecordLinkEvent failed: %v", err)
	}

	// EventID deduplication: re-submitting same EventID is a no-op.
	if err := svc.RecordLinkEvent(ctx, domain.EntityHitEnvelope{
		EventID:   evID,
		EntityID:  link.ID,
		SessionID: uuid.New(),
		VisitID:   uuid.New(),
		CreatedAt: *now,
		Browser:   "Ignored",
		URLPath:   "/ignored",
		Country:   "CA",
	}); err != nil {
		t.Fatalf("duplicate RecordLinkEvent failed: %v", err)
	}
	if len(st.linkEvents) != 1 {
		t.Fatalf("expected 1 linkEvent after EventID dedup, got %d", len(st.linkEvents))
	}
	stored := st.linkEvents[0]
	if utf8.RuneCountInString(stored.Browser) != 20 {
		t.Fatalf("expected Browser truncated to 20 runes, got %d (%q)", utf8.RuneCountInString(stored.Browser), stored.Browser)
	}
	if utf8.RuneCountInString(stored.URLPath) != 500 {
		t.Fatalf("expected URLPath truncated to 500 runes, got %d", utf8.RuneCountInString(stored.URLPath))
	}
	if stored.Country != "US" {
		t.Fatalf("expected Country trimmed and truncated to %q, got %q", "US", stored.Country)
	}

	// Pixel EventID deduplication as well.
	pxEvID := uuid.New()
	for i := 0; i < 2; i++ {
		if err := svc.RecordPixelEvent(ctx, domain.EntityHitEnvelope{
			EventID:   pxEvID,
			EntityID:  pixel.ID,
			SessionID: uuid.New(),
			VisitID:   uuid.New(),
			CreatedAt: *now,
		}); err != nil {
			t.Fatalf("RecordPixelEvent attempt %d failed: %v", i, err)
		}
	}
	if len(st.pixelEvents) != 1 {
		t.Fatalf("expected 1 pixelEvent after EventID dedup, got %d", len(st.pixelEvents))
	}

	// Existence errors in MemStore return ErrValidation.
	if err := svc.RecordLinkEvent(ctx, domain.EntityHitEnvelope{
		EntityID: uuid.New(),
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for unknown link on RecordLinkEvent, got %v", err)
	}
	if err := svc.RecordPixelEvent(ctx, domain.EntityHitEnvelope{
		EntityID: uuid.New(),
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for unknown pixel on RecordPixelEvent, got %v", err)
	}
	for _, entityType := range []domain.ShareEntityType{
		domain.ShareEntityWebsite,
		domain.ShareEntityLink,
		domain.ShareEntityPixel,
		domain.ShareEntityBoard,
	} {
		if _, err := st.CreateShare(ctx, domain.Share{
			Slug:       "missing-" + string(entityType),
			Name:       "Missing",
			EntityType: entityType,
			EntityID:   uuid.New(),
		}); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("expected ErrValidation for unknown %s target on st.CreateShare, got %v", entityType, err)
		}
	}
}

func TestPhase6S21OpenRedirectDSTAndCrossTenantIDOR(t *testing.T) {
	ctx := context.Background()
	svc, st, _ := newTestService(t, baseConfig())

	// 1. Open-redirect payload table for ValidateLinkURL.
	badPayloads := []string{
		"//evil.com",
		`\\evil.com`,
		"JaVaScRiPt:alert(1)",
		"https://good.com/a\rb",
		"https://good.com/a\nb",
		"https://good.com@evil.com",
		"data:text/html,<script>alert(1)</script>",
		"https:///no-host",
		"https://:8080/no-host",
	}
	for _, raw := range badPayloads {
		if _, err := ValidateLinkURL(raw); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("ValidateLinkURL(%q) expected ErrValidation, got %v", raw, err)
		}
	}

	// 2. DST America/New_York bucket test on GetLinkPageviews and GetPixelPageviews.
	// 2026-03-08 02:00 EST -> 03:00 EDT (spring forward at 07:00 UTC).
	owner := seedTestUser(t, st, "s21owner", domain.RoleUser)
	outsider := seedTestUser(t, st, "s21outsider", domain.RoleUser)

	link, err := svc.CreateLink(ctx, owner, "DST Link", "https://dst.example.com/go", "", nil)
	if err != nil {
		t.Fatalf("CreateLink failed: %v", err)
	}
	pixel, err := svc.CreatePixel(ctx, owner, "DST Pixel", "", nil)
	if err != nil {
		t.Fatalf("CreatePixel failed: %v", err)
	}

	beforeDST := time.Date(2026, 3, 8, 6, 30, 0, 0, time.UTC) // 01:30 EST
	afterDST := time.Date(2026, 3, 8, 7, 30, 0, 0, time.UTC)  // 03:30 EDT (02:00 skipped)
	winStart := time.Date(2026, 3, 8, 6, 0, 0, 0, time.UTC)   // 01:00 EST
	winEnd := time.Date(2026, 3, 8, 8, 59, 59, 0, time.UTC)   // 04:59 EDT

	for _, ts := range []time.Time{beforeDST, afterDST} {
		if err := svc.RecordLinkEvent(ctx, domain.EntityHitEnvelope{
			EntityID: link.ID, SessionID: uuid.New(), VisitID: uuid.New(), CreatedAt: ts,
		}); err != nil {
			t.Fatalf("RecordLinkEvent(%s) failed: %v", ts, err)
		}
		if err := svc.RecordPixelEvent(ctx, domain.EntityHitEnvelope{
			EntityID: pixel.ID, SessionID: uuid.New(), VisitID: uuid.New(), CreatedAt: ts,
		}); err != nil {
			t.Fatalf("RecordPixelEvent(%s) failed: %v", ts, err)
		}
	}

	linkSeries, err := svc.GetLinkPageviews(ctx, owner, link.ID, winStart, winEnd, "America/New_York", "hour", "")
	if err != nil {
		t.Fatalf("GetLinkPageviews(DST) failed: %v", err)
	}
	pixelSeries, err := svc.GetPixelPageviews(ctx, owner, pixel.ID, winStart, winEnd, "America/New_York", "hour", "")
	if err != nil {
		t.Fatalf("GetPixelPageviews(DST) failed: %v", err)
	}

	for name, series := range map[string]domain.PageviewsSeries{"link": linkSeries, "pixel": pixelSeries} {
		// Expect 3 hour buckets: 01:00 EST, 03:00 EDT, 04:00 EDT (no 02:00).
		if len(series.Pageviews) != 3 {
			t.Fatalf("%s DST series expected 3 buckets, got %d: %+v", name, len(series.Pageviews), series.Pageviews)
		}
		if series.Pageviews[0].X != "2026-03-08T01:00:00Z" || series.Pageviews[0].Y != 1 {
			t.Fatalf("%s DST bucket[0] = %+v, want 2026-03-08T01:00:00Z y=1", name, series.Pageviews[0])
		}
		if series.Pageviews[1].X != "2026-03-08T03:00:00Z" || series.Pageviews[1].Y != 1 {
			t.Fatalf("%s DST bucket[1] = %+v, want 2026-03-08T03:00:00Z y=1", name, series.Pageviews[1])
		}
		if series.Pageviews[2].X != "2026-03-08T04:00:00Z" || series.Pageviews[2].Y != 0 {
			t.Fatalf("%s DST bucket[2] = %+v, want 2026-03-08T04:00:00Z y=0", name, series.Pageviews[2])
		}
	}

	// 3. Cross-tenant IDOR for CreateShare and CloneBoard returns ErrNotFound.
	ownerSite, err := svc.CreateWebsite(ctx, owner, "Owner Site", "s21owner.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite failed: %v", err)
	}
	ownerBoard, err := svc.CreateBoard(ctx, owner, domain.BoardTypeWebsite, "Owner Board", "", domain.BoardParameters{
		WebsiteID: &ownerSite.ID,
	}, nil)
	if err != nil {
		t.Fatalf("CreateBoard failed: %v", err)
	}
	ownerTeam, err := svc.CreateTeam(ctx, owner, "Owner Private Team")
	if err != nil {
		t.Fatalf("CreateTeam failed: %v", err)
	}
	outsiderBoard, err := svc.CreateBoard(ctx, outsider, domain.BoardTypeMixed, "Outsider Board", "", domain.BoardParameters{}, nil)
	if err != nil {
		t.Fatalf("CreateBoard(outsider) failed: %v", err)
	}

	for _, tc := range []struct {
		entityType domain.ShareEntityType
		entityID   uuid.UUID
	}{
		{domain.ShareEntityWebsite, ownerSite.ID},
		{domain.ShareEntityLink, link.ID},
		{domain.ShareEntityPixel, pixel.ID},
		{domain.ShareEntityBoard, ownerBoard.ID},
	} {
		if _, err := svc.CreateShare(ctx, outsider, tc.entityType, tc.entityID, "IDOR", "", domain.ShareParameters{}); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-tenant CreateShare(%s) expected ErrNotFound, got %v", tc.entityType, err)
		}
	}

	if _, err := svc.CloneBoard(ctx, outsider, ownerBoard.ID, "Stolen Clone", "", nil, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-tenant CloneBoard(foreign board) expected ErrNotFound, got %v", err)
	}
	if _, err := svc.CloneBoard(ctx, outsider, outsiderBoard.ID, "Clone Into Foreign Team", "", nil, &ownerTeam.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-tenant CloneBoard(foreign target team) expected ErrNotFound, got %v", err)
	}
	if _, err := svc.CloneBoard(ctx, outsider, outsiderBoard.ID, "Clone With Foreign Entity", "", &domain.BoardParameters{
		WebsiteID: &ownerSite.ID,
	}, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-tenant CloneBoard(foreign params) expected ErrNotFound, got %v", err)
	}
}

func TestWave2Track3SecurityHardening(t *testing.T) {
	ctx := context.Background()
	svc, st, now := newTestService(t, baseConfig())

	owner := seedTestUser(t, st, "w2owner", domain.RoleUser)
	member := seedTestUser(t, st, "w2member", domain.RoleUser)
	viewer := seedTestUser(t, st, "w2viewer", domain.RoleUser)
	targetUser := seedTestUser(t, st, "w2target", domain.RoleUser)

	team, err := svc.CreateTeam(ctx, owner, "W2 Team")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddTeamMember(ctx, owner, team.ID, member.User.ID, domain.TeamRoleMember); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddTeamMember(ctx, owner, team.ID, viewer.User.ID, domain.TeamRoleViewOnly); err != nil {
		t.Fatal(err)
	}

	teamSite, err := svc.CreateWebsite(ctx, owner, "Team Site", "w2team.example.com", &team.ID)
	if err != nil {
		t.Fatal(err)
	}
	teamLink, err := svc.CreateLink(ctx, owner, "Team Link", "https://w2team.example.com/go", "", &team.ID)
	if err != nil {
		t.Fatal(err)
	}
	teamPixel, err := svc.CreatePixel(ctx, owner, "Team Pixel", "", &team.ID)
	if err != nil {
		t.Fatal(err)
	}
	teamBoard, err := svc.CreateBoard(ctx, owner, domain.BoardTypeMixed, "Team Board", "", domain.BoardParameters{
		WebsiteID: &teamSite.ID,
		LinkID:    &teamLink.ID,
		PixelID:   &teamPixel.ID,
	}, &team.ID)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Personal board share team-exposure prevention:
	// 1a. Non-manager cannot CloneBoard from team into personal workspace.
	if _, err := svc.CloneBoard(ctx, member, teamBoard.ID, "Exfil", "", nil, nil); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for member CloneBoard(team -> personal), got %v", err)
	}
	if _, err := svc.CloneBoard(ctx, viewer, teamBoard.ID, "Exfil", "", nil, nil); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for viewer CloneBoard(team -> personal), got %v", err)
	}

	// 1b. Member creates personal board referencing team entities (allowed for viewing),
	//     but CreateShare must reject with ErrForbidden because member lacks canManage on team entities!
	memberPersonalBoard, err := svc.CreateBoard(ctx, member, domain.BoardTypeMixed, "Member Personal", "", domain.BoardParameters{
		WebsiteID: &teamSite.ID,
		Rows: []domain.BoardRow{{
			Columns: []domain.BoardColumn{
				{Component: &domain.BoardComponent{Type: "link", EntityType: "link", EntityID: &teamLink.ID}},
				{Component: &domain.BoardComponent{Type: "pixel", EntityType: "pixel", EntityID: &teamPixel.ID}},
			},
		}},
	}, nil)
	if err != nil {
		t.Fatalf("member CreateBoard referencing team entities failed: %v", err)
	}
	if _, err := svc.CreateShare(ctx, member, domain.ShareEntityBoard, memberPersonalBoard.ID, "Expose Team", "", domain.ShareParameters{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden on CreateShare for personal board referencing non-manageable team entities, got %v", err)
	}

	// 1c. Promote member -> team-manager: can create share now; UpdateShare rejects if board later includes non-manageable entity;
	//     and if demoted back to team-member, VerifyPublicShareToken strips team entities from live payload!
	if _, err := svc.UpdateTeamMemberRole(ctx, owner, team.ID, member.User.ID, domain.TeamRoleManager); err != nil {
		t.Fatal(err)
	}
	pBoardShare, err := svc.CreateShare(ctx, member, domain.ShareEntityBoard, memberPersonalBoard.ID, "Manager Personal Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatalf("manager CreateShare(personal board) failed: %v", err)
	}
	if pBoardShare.CreatedBy == nil || *pBoardShare.CreatedBy != member.User.ID {
		t.Fatalf("expected CreatedBy=%s on share, got %+v", member.User.ID, pBoardShare.CreatedBy)
	}
	_, tokPayload, tokStr, err := svc.ResolvePublicShare(ctx, pBoardShare.Slug)
	if err != nil || len(tokPayload.WebsiteIDs) != 1 || len(tokPayload.LinkIDs) != 1 || len(tokPayload.PixelIDs) != 1 {
		t.Fatalf("expected all 3 team entities scoped when manager, got %+v err=%v", tokPayload, err)
	}

	// Demote member back to team-member -> UpdateShare fails & VerifyPublicShareToken strips team entities!
	if _, err := svc.UpdateTeamMemberRole(ctx, owner, team.ID, member.User.ID, domain.TeamRoleMember); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateShare(ctx, member, pBoardShare.ID, "Still Exposing", pBoardShare.Slug, domain.ShareParameters{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden on UpdateShare after demotion to team-member, got %v", err)
	}
	_, demotedPayload, err := svc.VerifyPublicShareToken(ctx, pBoardShare.Slug, tokStr)
	if err != nil {
		t.Fatalf("VerifyPublicShareToken after demotion failed: %v", err)
	}
	if len(demotedPayload.WebsiteIDs) != 0 || len(demotedPayload.LinkIDs) != 0 || len(demotedPayload.PixelIDs) != 0 {
		t.Fatalf("expected team entities stripped from personal board share after demotion, got %+v", demotedPayload)
	}

	// 2. Global RoleViewOnly personal canManage/canWrite fix:
	//    targetUser creates personal resources while RoleUser, then is downgraded to RoleViewOnly.
	pSite, err := svc.CreateWebsite(ctx, targetUser, "Target Site", "target.example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	pLink, err := svc.CreateLink(ctx, targetUser, "Target Link", "https://target.example.com/go", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	pPixel, err := svc.CreatePixel(ctx, targetUser, "Target Pixel", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	pBoard, err := svc.CreateBoard(ctx, targetUser, domain.BoardTypeWebsite, "Target Board", "", domain.BoardParameters{WebsiteID: &pSite.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pSiteShare, err := svc.CreateShare(ctx, targetUser, domain.ShareEntityWebsite, pSite.ID, "Target Share", "", domain.ShareParameters{})
	if err != nil {
		t.Fatal(err)
	}

	// Downgrade targetUser to RoleViewOnly (simulates OIDC group change).
	downgraded := targetUser
	downgraded.User.Role = domain.RoleViewOnly
	if err := st.UpdateUserLogin(ctx, downgraded.User); err != nil {
		t.Fatal(err)
	}

	if gotW, err := svc.GetWebsite(ctx, downgraded, pSite.ID); err != nil || gotW.CanManage || gotW.EffectiveRole != string(domain.TeamRoleViewOnly) {
		t.Fatalf("expected personal GetWebsite clamped for RoleViewOnly, got %+v err=%v", gotW, err)
	}
	if gotL, err := svc.GetLink(ctx, downgraded, pLink.ID); err != nil || gotL.CanManage || gotL.CanWrite || gotL.EffectiveRole != string(domain.TeamRoleViewOnly) {
		t.Fatalf("expected personal GetLink clamped for RoleViewOnly, got %+v err=%v", gotL, err)
	}
	if gotP, err := svc.GetPixel(ctx, downgraded, pPixel.ID); err != nil || gotP.CanManage || gotP.CanWrite || gotP.EffectiveRole != string(domain.TeamRoleViewOnly) {
		t.Fatalf("expected personal GetPixel clamped for RoleViewOnly, got %+v err=%v", gotP, err)
	}
	if gotB, err := svc.GetBoard(ctx, downgraded, pBoard.ID); err != nil || gotB.CanManage || gotB.CanWrite || gotB.EffectiveRole != string(domain.TeamRoleViewOnly) {
		t.Fatalf("expected personal GetBoard clamped for RoleViewOnly, got %+v err=%v", gotB, err)
	}
	if _, err := svc.UpdateWebsite(ctx, downgraded, pSite.ID, "X", "x.com"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for RoleViewOnly UpdateWebsite, got %v", err)
	}
	if err := svc.ResetWebsite(ctx, downgraded, pSite.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for RoleViewOnly ResetWebsite, got %v", err)
	}
	if _, err := svc.TransferWebsite(ctx, downgraded, pSite.ID, nil, &team.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for RoleViewOnly TransferWebsite, got %v", err)
	}
	if err := svc.DeleteWebsite(ctx, downgraded, pSite.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for RoleViewOnly DeleteWebsite, got %v", err)
	}
	if _, err := svc.UpdateLink(ctx, downgraded, pLink.ID, "X", "https://x.com", pLink.Slug); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for RoleViewOnly UpdateLink, got %v", err)
	}
	if err := svc.DeleteLink(ctx, downgraded, pLink.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for RoleViewOnly DeleteLink, got %v", err)
	}
	if _, err := svc.UpdatePixel(ctx, downgraded, pPixel.ID, "X", pPixel.Slug); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for RoleViewOnly UpdatePixel, got %v", err)
	}
	if err := svc.DeletePixel(ctx, downgraded, pPixel.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for RoleViewOnly DeletePixel, got %v", err)
	}
	if _, err := svc.UpdateBoard(ctx, downgraded, pBoard.ID, "X", "", pBoard.Parameters); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for RoleViewOnly UpdateBoard, got %v", err)
	}
	if err := svc.DeleteBoard(ctx, downgraded, pBoard.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for RoleViewOnly DeleteBoard, got %v", err)
	}
	if _, err := svc.CreateShare(ctx, downgraded, domain.ShareEntityWebsite, pSite.ID, "Nope", "", domain.ShareParameters{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for RoleViewOnly CreateShare, got %v", err)
	}
	if _, err := svc.UpdateShare(ctx, downgraded, pSiteShare.ID, "Nope", pSiteShare.Slug, domain.ShareParameters{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for RoleViewOnly UpdateShare, got %v", err)
	}
	if err := svc.DeleteShare(ctx, downgraded, pSiteShare.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for RoleViewOnly DeleteShare, got %v", err)
	}

	// 3. TransferWebsite revokes existing website shares and clears share scope cache.
	//    Restore targetUser to RoleUser and transfer pSite to a team they own.
	targetUserTeam, err := svc.CreateTeam(ctx, targetUser, "Target Team")
	if err != nil {
		t.Fatal(err)
	}
	_, _, pSiteTok, err := svc.ResolvePublicShare(ctx, pSiteShare.Slug)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifyPublicShareToken(ctx, pSiteShare.Slug, pSiteTok); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TransferWebsite(ctx, targetUser, pSite.ID, nil, &targetUserTeam.ID); err != nil {
		t.Fatalf("TransferWebsite failed: %v", err)
	}
	if _, err := st.GetShareByID(ctx, pSiteShare.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected share deleted after TransferWebsite, got %v", err)
	}
	if _, _, err := svc.VerifyPublicShareToken(ctx, pSiteShare.Slug, pSiteTok); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected cached VerifyPublicShareToken to return ErrNotFound after TransferWebsite, got %v", err)
	}

	// 4. isCapped off-by-one boundary (total == maxResults -> isCapped=false) in MemStore.
	for i := 0; i < 2; i++ {
		sid := uuid.New()
		if err := st.IngestEvents(ctx, []store.EventEnvelope{{
			EventID:   uuid.New(),
			WebsiteID: teamSite.ID,
			SessionID: sid,
			VisitID:   uuid.New(),
			EventType: 1,
			URLPath:   "/cap",
			CreatedAt: now.Add(-time.Duration(i+1) * time.Minute),
			Revenue:   &store.RevenueRecord{EventName: "buy", Currency: "USD", Amount: 10},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	capF := store.AnalyticsFilter{WebsiteID: teamSite.ID, StartAt: now.Add(-time.Hour), EndAt: *now, Timezone: "UTC"}
	_, evTotalExact, evCappedExact, err := svc.ListWebsiteEvents(ctx, owner, capF, 1, 10, 2)
	if err != nil || evTotalExact != 2 || evCappedExact {
		t.Fatalf("ListWebsiteEvents exact cap: total=%d capped=%v err=%v", evTotalExact, evCappedExact, err)
	}
	_, sessTotalExact, sessCappedExact, err := svc.ListWebsiteSessions(ctx, owner, capF, 1, 10, 2)
	if err != nil || sessTotalExact != 2 || sessCappedExact {
		t.Fatalf("ListWebsiteSessions exact cap: total=%d capped=%v err=%v", sessTotalExact, sessCappedExact, err)
	}
	_, revTotalExact, revCappedExact, err := svc.ListRevenueSessions(ctx, owner, "USD", capF, 1, 10, 2)
	if err != nil || revTotalExact != 2 || revCappedExact {
		t.Fatalf("ListRevenueSessions exact cap: total=%d capped=%v err=%v", revTotalExact, revCappedExact, err)
	}

	// 5. MemStore PruneExpiredPhase7Data
	oldTime := now.Add(-100 * 24 * time.Hour)
	freshTime := now.Add(-1 * time.Hour)
	futureEndedTime := now.Add(365 * 24 * time.Hour)
	oldSess, freshSess := uuid.New(), uuid.New()
	oldVisit, spoofedEndedVisit, savedVisit, freshVisit := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, ch := range []domain.ReplayChunkInput{
		{WebsiteID: teamSite.ID, SessionID: oldSess, VisitID: oldVisit, ChunkIndex: 0, EventCount: 1, Events: []byte(`[{"type":2}]`), StartedAt: oldTime, EndedAt: oldTime, CreatedAt: oldTime},
		{WebsiteID: teamSite.ID, SessionID: oldSess, VisitID: spoofedEndedVisit, ChunkIndex: 0, EventCount: 1, Events: []byte(`[{"type":2}]`), StartedAt: oldTime, EndedAt: futureEndedTime, CreatedAt: oldTime},
		{WebsiteID: teamSite.ID, SessionID: oldSess, VisitID: savedVisit, ChunkIndex: 0, EventCount: 1, Events: []byte(`[{"type":2}]`), StartedAt: oldTime, EndedAt: oldTime, CreatedAt: oldTime},
		{WebsiteID: teamSite.ID, SessionID: freshSess, VisitID: freshVisit, ChunkIndex: 0, EventCount: 1, Events: []byte(`[{"type":2}]`), StartedAt: freshTime, EndedAt: freshTime, CreatedAt: freshTime},
	} {
		if err := st.RecordReplayChunk(ctx, ch); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.SaveReplay(ctx, domain.SavedReplay{WebsiteID: teamSite.ID, VisitID: savedVisit, SessionID: oldSess, Name: "Keep"}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{WebsiteID: teamSite.ID, SessionID: oldSess, VisitID: oldVisit, URLPath: "/old", EventType: 1, X: 1, Y: 1, CreatedAt: oldTime},
		{WebsiteID: teamSite.ID, SessionID: freshSess, VisitID: freshVisit, URLPath: "/new", EventType: 1, X: 1, Y: 1, CreatedAt: freshTime},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.RecordErrorEvent(ctx, domain.ErrorEventInput{
		WebsiteID: teamSite.ID, ErrorType: "OldErr", Message: "old", CreatedAt: oldTime,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.RecordErrorEvent(ctx, domain.ErrorEventInput{
		WebsiteID: teamSite.ID, ErrorType: "FreshErr", Message: "fresh", CreatedAt: freshTime,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AcquireErrorRateQuota(ctx, teamSite.ID, oldTime.Truncate(time.Minute), 10); err != nil {
		t.Fatal(err)
	}
	pruned, err := st.PruneExpiredPhase7Data(ctx, now.Add(-90*24*time.Hour))
	if err != nil || pruned < 5 {
		t.Fatalf("PruneExpiredPhase7Data = (%d, %v), want >= 5", pruned, err)
	}
	if _, err := st.GetReplayByVisit(ctx, teamSite.ID, oldVisit); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected old unsaved replay pruned, got %v", err)
	}
	if _, err := st.GetReplayByVisit(ctx, teamSite.ID, spoofedEndedVisit); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected expired CreatedAt replay with future EndedAt pruned, got %v", err)
	}
	if _, err := st.GetReplayByVisit(ctx, teamSite.ID, savedVisit); err != nil {
		t.Fatalf("expected saved replay preserved, got %v", err)
	}
	if _, err := st.GetReplayByVisit(ctx, teamSite.ID, freshVisit); err != nil {
		t.Fatalf("expected fresh replay preserved, got %v", err)
	}
}
