package postgres

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestMapPGErrorValidationCodes(t *testing.T) {
	for _, code := range []string{"22001", "23502"} {
		err := mapPGError(&pgconn.PgError{Code: code})
		if !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("mapPGError(code=%s) = %v, want domain.ErrValidation", code, err)
		}
	}
}

func TestPostgresPhase6Integration(t *testing.T) {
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

	// Verify idempotent migration including 0007.
	if err := Migrate(ctx, st.pool); err != nil {
		t.Fatalf("second Migrate failed: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	owner := domain.User{
		ID: uuid.New(), OIDCIssuer: "https://idp.example.com", OIDCSubject: "p6-owner-" + uuid.NewString()[:8],
		Username: "p6owner-" + uuid.NewString()[:8], Email: "owner@example.com", DisplayName: "Owner",
		Role: domain.RoleUser, OIDCGroups: []string{}, Locale: "en-US", Theme: "dark",
		IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	member := domain.User{
		ID: uuid.New(), OIDCIssuer: "https://idp.example.com", OIDCSubject: "p6-member-" + uuid.NewString()[:8],
		Username: "p6member-" + uuid.NewString()[:8], Email: "member@example.com", DisplayName: "Member",
		Role: domain.RoleUser, OIDCGroups: []string{}, Locale: "en-US", Theme: "dark",
		IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	viewer := domain.User{
		ID: uuid.New(), OIDCIssuer: "https://idp.example.com", OIDCSubject: "p6-viewer-" + uuid.NewString()[:8],
		Username: "p6viewer-" + uuid.NewString()[:8], Email: "viewer@example.com", DisplayName: "Viewer",
		Role: domain.RoleUser, OIDCGroups: []string{}, Locale: "en-US", Theme: "dark",
		IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	for _, u := range []domain.User{owner, member, viewer} {
		if err := st.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser(%s) failed: %v", u.Username, err)
		}
		defer func(id uuid.UUID) { _ = st.DeleteUser(ctx, id) }(u.ID)
	}

	team := domain.Team{
		ID: uuid.New(), Name: "Phase6 Team", AccessCode: "P6-" + uuid.NewString()[:8],
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateTeam(ctx, team, owner.ID, uuid.New(), "local", now); err != nil {
		t.Fatalf("CreateTeam failed: %v", err)
	}
	defer func() { _ = st.DeleteTeam(ctx, team.ID) }()

	for _, tm := range []domain.TeamMember{
		{ID: uuid.New(), TeamID: team.ID, UserID: member.ID, Role: domain.TeamRoleMember, Source: "local", CreatedAt: now, UpdatedAt: now},
		{ID: uuid.New(), TeamID: team.ID, UserID: viewer.ID, Role: domain.TeamRoleViewOnly, Source: "local", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.UpsertTeamMember(ctx, tm); err != nil {
			t.Fatalf("UpsertTeamMember failed: %v", err)
		}
	}

	website := domain.Website{
		ID: uuid.New(), Name: "P6 Site", Domain: "p6.example.com",
		UserID: &owner.ID, CreatedBy: owner.ID, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateWebsite(ctx, website); err != nil {
		t.Fatalf("CreateWebsite failed: %v", err)
	}

	// --- 1. Links CRUD + access + duplicate slug conflict ---
	personalLink, err := st.CreateLink(ctx, domain.Link{
		Name:   "Docs Redirect",
		URL:    "https://docs.example.com/intro",
		Slug:   "docs-" + uuid.NewString()[:6],
		UserID: &owner.ID,
	})
	if err != nil {
		t.Fatalf("CreateLink personal failed: %v", err)
	}
	teamLink, err := st.CreateLink(ctx, domain.Link{
		Name:   "Campaign Link",
		URL:    "https://example.com/pricing",
		Slug:   "camp-" + uuid.NewString()[:6],
		TeamID: &team.ID,
	})
	if err != nil {
		t.Fatalf("CreateLink team failed: %v", err)
	}
	emptyLink, err := st.CreateLink(ctx, domain.Link{
		Name:   "Unused Link",
		URL:    "https://example.com/unused",
		Slug:   "unused-" + uuid.NewString()[:6],
		UserID: &owner.ID,
	})
	if err != nil {
		t.Fatalf("CreateLink empty failed: %v", err)
	}

	// Duplicate slug -> ErrConflict
	if _, err := st.CreateLink(ctx, domain.Link{
		Name: "Dup", URL: "https://example.com", Slug: personalLink.Slug, UserID: &owner.ID,
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate link slug, got %v", err)
	}

	// Dual owner -> ErrValidation
	if _, err := st.CreateLink(ctx, domain.Link{
		Name: "Invalid", URL: "https://example.com", Slug: "invalid-" + uuid.NewString()[:6],
		UserID: &owner.ID, TeamID: &team.ID,
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation on dual-owner link, got %v", err)
	}

	gotLink, err := st.GetLinkBySlug(ctx, personalLink.Slug)
	if err != nil || gotLink.ID != personalLink.ID {
		t.Fatalf("GetLinkBySlug failed: %+v err=%v", gotLink, err)
	}

	updatedLink, err := st.UpdateLink(ctx, domain.Link{
		ID: personalLink.ID, Name: "Docs v2", URL: "https://docs.example.com/v2", Slug: personalLink.Slug,
	})
	if err != nil || updatedLink.Name != "Docs v2" {
		t.Fatalf("UpdateLink failed: %+v err=%v", updatedLink, err)
	}

	ownerLinks, err := st.ListAccessibleLinks(ctx, owner.ID, false)
	if err != nil || len(ownerLinks) != 3 {
		t.Fatalf("expected 3 accessible links for owner, got %d err=%v", len(ownerLinks), err)
	}
	memberLinks, err := st.ListAccessibleLinks(ctx, member.ID, false)
	if err != nil || len(memberLinks) != 1 || !memberLinks[0].CanWrite || memberLinks[0].CanManage {
		t.Fatalf("expected 1 writable non-manageable team link for member, got %+v err=%v", memberLinks, err)
	}
	viewerLinks, err := st.ListAccessibleLinks(ctx, viewer.ID, false)
	if err != nil || len(viewerLinks) != 1 || viewerLinks[0].CanWrite || viewerLinks[0].CanManage {
		t.Fatalf("expected 1 read-only team link for viewer, got %+v err=%v", viewerLinks, err)
	}
	teamLinks, err := st.ListTeamLinks(ctx, team.ID)
	if err != nil || len(teamLinks) != 1 || teamLinks[0].ID != teamLink.ID {
		t.Fatalf("ListTeamLinks failed: %+v err=%v", teamLinks, err)
	}

	// --- 2. Pixels CRUD + duplicate slug conflict ---
	pixel, err := st.CreatePixel(ctx, domain.Pixel{
		Name:   "Newsletter Open",
		Slug:   "nl-" + uuid.NewString()[:6],
		UserID: &owner.ID,
	})
	if err != nil {
		t.Fatalf("CreatePixel failed: %v", err)
	}
	if _, err := st.CreatePixel(ctx, domain.Pixel{
		Name: "Dup Pixel", Slug: pixel.Slug, UserID: &owner.ID,
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate pixel slug, got %v", err)
	}
	gotPixel, err := st.GetPixelBySlug(ctx, pixel.Slug)
	if err != nil || gotPixel.ID != pixel.ID {
		t.Fatalf("GetPixelBySlug failed: %+v err=%v", gotPixel, err)
	}
	updatedPixel, err := st.UpdatePixel(ctx, domain.Pixel{
		ID: pixel.ID, Name: "Newsletter Open v2", Slug: pixel.Slug,
	})
	if err != nil || updatedPixel.Name != "Newsletter Open v2" {
		t.Fatalf("UpdatePixel failed: %+v err=%v", updatedPixel, err)
	}
	ownerPixels, err := st.ListAccessiblePixels(ctx, owner.ID, false)
	if err != nil || len(ownerPixels) != 1 || !ownerPixels[0].CanManage {
		t.Fatalf("ListAccessiblePixels failed: %+v err=%v", ownerPixels, err)
	}

	// --- 3. Event Recording & Analytics (link_events + pixel_events, clean-room isolated from website_events) ---
	baseDay := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	sess1 := uuid.New()
	visit1 := uuid.New()
	sess2 := uuid.New()
	visit2 := uuid.New()
	sess3 := uuid.New()
	visit3 := uuid.New()

	linkHits := []domain.EntityHitEnvelope{
		{
			EntityID: personalLink.ID, SessionID: sess1, VisitID: visit1,
			CreatedAt: baseDay.Add(2 * time.Hour),
			URLPath:   "/go/docs", URLQuery: "ref=nav",
			UTMSource: "google", UTMMedium: "ppc", UTMCampaign: "spring",
			ReferrerDomain: "google.co.uk", Hostname: "www.example.com",
			Browser: "Chrome", OS: "Linux", Device: "desktop", Screen: "1920x1080",
			Language: "en-US", Country: "US", Region: "CA", City: "San Francisco",
		},
		{
			EntityID: personalLink.ID, SessionID: sess1, VisitID: visit1,
			CreatedAt: baseDay.Add(2*time.Hour + 45*time.Second),
			URLPath:   "/go/docs/step2", URLQuery: "",
			ReferrerDomain: "example.com", Hostname: "www.example.com", // self-referral -> excluded from referrer/domain
			Browser: "Chrome", OS: "Linux", Device: "desktop", Screen: "1920x1080",
			Language: "en-US", Country: "US", Region: "CA", City: "San Francisco",
		},
		{
			EntityID: personalLink.ID, SessionID: sess2, VisitID: visit2,
			CreatedAt: baseDay.Add(14 * time.Hour), // second 12h bucket!
			URLPath:   "/go/docs", URLQuery: "",
			ReferrerDomain: "chatgpt.com", Hostname: "example.com",
			Browser: "Safari", OS: "macOS", Device: "laptop", Screen: "1440x900",
			Language: "fr-FR", Country: "FR", Region: "IDF", City: "Paris",
		},
		{
			EntityID: personalLink.ID, SessionID: sess3, VisitID: visit3,
			CreatedAt: baseDay.Add(26 * time.Hour), // third 12h bucket (next day 02:00)
			URLPath:   "/go/docs", URLQuery: "",
			ReferrerDomain: "", Hostname: "example.com",
			Browser: "Firefox", OS: "Windows", Device: "desktop", Screen: "1920x1080",
			Language: "en-GB", Country: "GB", Region: "LND", City: "London",
		},
	}
	for _, h := range linkHits {
		if err := st.RecordLinkEvent(ctx, h); err != nil {
			t.Fatalf("RecordLinkEvent failed: %v", err)
		}
	}

	if err := st.RecordPixelEvent(ctx, domain.EntityHitEnvelope{
		EntityID: pixel.ID, SessionID: sess1, VisitID: visit1,
		CreatedAt: baseDay.Add(3 * time.Hour),
		URLPath:   "/p/nl", ReferrerDomain: "gmail.com", Hostname: "track.example.com",
		Browser: "Chrome", OS: "iOS", Device: "mobile", Language: "en-US", Country: "US", City: "Austin", Region: "TX",
	}); err != nil {
		t.Fatalf("RecordPixelEvent failed: %v", err)
	}

	// Verify clean-room separation: website_events must remain empty.
	var weCount int64
	if err := st.pool.QueryRow(ctx, `SELECT COUNT(*) FROM website_events`).Scan(&weCount); err != nil {
		t.Fatalf("count website_events failed: %v", err)
	}
	if weCount != 0 {
		t.Fatalf("expected 0 website_events rows from link/pixel hits, got %d", weCount)
	}

	windowStart := baseDay
	windowEnd := baseDay.Add(36*time.Hour - time.Second) // spans 3 x 12h buckets: Apr1 00:00, Apr1 12:00, Apr2 00:00

	stats, err := st.GetEntityStats(ctx, store.EntityEventLink, personalLink.ID, windowStart, windowEnd)
	if err != nil {
		t.Fatalf("GetEntityStats failed: %v", err)
	}
	if stats.Pageviews != 4 || stats.Visitors != 3 || stats.Visits != 3 || stats.Bounces != 2 || stats.TotalTime != 45 {
		t.Fatalf("unexpected link stats: %+v", stats)
	}

	series, err := st.GetEntityPageviewsSeries(ctx, store.EntityEventLink, personalLink.ID, windowStart, windowEnd, "UTC", "day")
	if err != nil {
		t.Fatalf("GetEntityPageviewsSeries failed: %v", err)
	}
	if len(series.Pageviews) != 2 || series.Pageviews[0].Y != 3 || series.Pageviews[1].Y != 1 {
		t.Fatalf("unexpected link day series: %+v", series.Pageviews)
	}
	if len(series.Sessions) != 2 || series.Sessions[0].Y != 2 || series.Sessions[1].Y != 1 {
		t.Fatalf("unexpected link session series: %+v", series.Sessions)
	}

	// 12h-bucket sparklines for personalLink + emptyLink
	charts, err := st.GetEntityListCharts(ctx, store.EntityEventLink, []uuid.UUID{personalLink.ID, emptyLink.ID}, windowStart, windowEnd, "UTC")
	if err != nil {
		t.Fatalf("GetEntityListCharts failed: %v", err)
	}
	lc := charts[personalLink.ID]
	if lc.Total != 4 || len(lc.Values) != 3 || lc.Values[0] != 2 || lc.Values[1] != 1 || lc.Values[2] != 1 {
		t.Fatalf("unexpected 12h sparkline for personalLink: %+v", lc)
	}
	ec := charts[emptyLink.ID]
	if ec.Total != 0 || len(ec.Values) != 3 || ec.Values[0] != 0 || ec.Values[1] != 0 || ec.Values[2] != 0 {
		t.Fatalf("unexpected 12h sparkline for emptyLink: %+v", ec)
	}

	// Entity metrics: channel, domain (grouped + self-referral excluded), language (2-char), country (BTRIM), city (with country)
	channels, err := st.GetEntityMetrics(ctx, store.EntityEventLink, personalLink.ID, "channel", windowStart, windowEnd, 50, 0)
	if err != nil {
		t.Fatalf("GetEntityMetrics(channel) failed: %v", err)
	}
	chanMap := map[string]int64{}
	for _, r := range channels {
		chanMap[r.X] = r.Y
	}
	if chanMap["paidSearch"] != 1 || chanMap["llm"] != 1 || chanMap["direct"] != 1 {
		t.Fatalf("unexpected channel metrics: %+v", channels)
	}

	domains, err := st.GetEntityMetrics(ctx, store.EntityEventLink, personalLink.ID, "domain", windowStart, windowEnd, 50, 0)
	if err != nil {
		t.Fatalf("GetEntityMetrics(domain) failed: %v", err)
	}
	domMap := map[string]int64{}
	for _, r := range domains {
		domMap[r.X] = r.Y
	}
	if domMap["google.com"] != 1 || domMap["chatgpt.com"] != 1 || domMap["example.com"] != 0 {
		t.Fatalf("unexpected grouped domain metrics (expected self-referral excluded & google.co.uk->google.com): %+v", domains)
	}

	langs, err := st.GetEntityMetrics(ctx, store.EntityEventLink, personalLink.ID, "language", windowStart, windowEnd, 50, 0)
	if err != nil {
		t.Fatalf("GetEntityMetrics(language) failed: %v", err)
	}
	langMap := map[string]int64{}
	for _, r := range langs {
		langMap[r.X] = r.Y
	}
	if langMap["en"] != 2 || langMap["fr"] != 1 {
		t.Fatalf("unexpected language metrics: %+v", langs)
	}

	cities, err := st.GetEntityMetrics(ctx, store.EntityEventLink, personalLink.ID, "city", windowStart, windowEnd, 50, 0)
	if err != nil {
		t.Fatalf("GetEntityMetrics(city) failed: %v", err)
	}
	if len(cities) != 3 || cities[0].Country == "" {
		t.Fatalf("unexpected city metrics with country: %+v", cities)
	}

	fullPaths, err := st.GetEntityMetrics(ctx, store.EntityEventLink, personalLink.ID, "fullPath", windowStart, windowEnd, 50, 0)
	if err != nil || len(fullPaths) != 3 {
		t.Fatalf("unexpected fullPath metrics: %+v err=%v", fullPaths, err)
	}
	exits, err := st.GetEntityMetrics(ctx, store.EntityEventLink, personalLink.ID, "exit", windowStart, windowEnd, 50, 0)
	if err != nil || len(exits) != 2 {
		t.Fatalf("unexpected exit metrics: %+v err=%v", exits, err)
	}
	countries, err := st.GetEntityMetrics(ctx, store.EntityEventLink, personalLink.ID, "country", windowStart, windowEnd, 50, 0)
	if err != nil || len(countries) != 3 {
		t.Fatalf("unexpected country metrics: %+v err=%v", countries, err)
	}
	utmSources, err := st.GetEntityMetrics(ctx, store.EntityEventLink, personalLink.ID, "utmSource", windowStart, windowEnd, 50, 0)
	if err != nil || len(utmSources) != 1 || utmSources[0].X != "google" {
		t.Fatalf("unexpected utmSource metrics: %+v err=%v", utmSources, err)
	}

	dr, err := st.GetEntityDateRange(ctx, store.EntityEventLink, personalLink.ID)
	if err != nil || dr.StartDate == nil || dr.EndDate == nil {
		t.Fatalf("GetEntityDateRange failed: %+v err=%v", dr, err)
	}

	// Pixel stats + metrics
	pxStats, err := st.GetEntityStats(ctx, store.EntityEventPixel, pixel.ID, windowStart, windowEnd)
	if err != nil || pxStats.Pageviews != 1 || pxStats.Visitors != 1 {
		t.Fatalf("GetEntityStats(pixel) failed: %+v err=%v", pxStats, err)
	}
	pxChan, err := st.GetEntityMetrics(ctx, store.EntityEventPixel, pixel.ID, "channel", windowStart, windowEnd, 50, 0)
	if err != nil || len(pxChan) != 1 || pxChan[0].X != "email" {
		t.Fatalf("GetEntityMetrics(pixel, channel) failed: %+v err=%v", pxChan, err)
	}

	// --- 4. Boards & Home Dashboard (board_type = 'dashboard') ---
	board, err := st.CreateBoard(ctx, domain.Board{
		Type:        domain.BoardTypeMixed,
		Name:        "Executive Overview",
		Description: "Website + link + pixel board",
		UserID:      &owner.ID,
		Parameters: domain.BoardParameters{
			WebsiteID: &website.ID,
			LinkID:    &personalLink.ID,
			PixelID:   &pixel.ID,
			Rows: []domain.BoardRow{
				{
					ID: "row-1",
					Columns: []domain.BoardColumn{
						{
							ID:   "col-1",
							Size: 6,
							Component: &domain.BoardComponent{
								Type:       "website_stats",
								EntityType: "website",
								EntityID:   &website.ID,
								WebsiteID:  &website.ID,
								Title:      "Main Site",
								Props:      map[string]any{"period": "7d"},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateBoard failed: %v", err)
	}
	gotBoard, err := st.GetBoardByID(ctx, board.ID)
	if err != nil || len(gotBoard.Parameters.Rows) != 1 || gotBoard.Parameters.Rows[0].Columns[0].Component.Title != "Main Site" {
		t.Fatalf("GetBoardByID failed: %+v err=%v", gotBoard, err)
	}
	if _, err := st.UpdateBoard(ctx, domain.Board{
		ID:          board.ID,
		Name:        "Executive Overview v2",
		Description: "Updated",
		Parameters:  gotBoard.Parameters,
	}); err != nil {
		t.Fatalf("UpdateBoard failed: %v", err)
	}

	// Home Dashboard upsert idempotency
	dash1, err := st.UpsertDashboard(ctx, owner.ID, domain.Board{
		Name: "Home",
		Parameters: domain.BoardParameters{
			Rows: []domain.BoardRow{{ID: "r1", Columns: []domain.BoardColumn{}}},
		},
	})
	if err != nil || dash1.Type != domain.BoardTypeDashboard {
		t.Fatalf("UpsertDashboard #1 failed: %+v err=%v", dash1, err)
	}
	dash2, err := st.UpsertDashboard(ctx, owner.ID, domain.Board{
		Name:        "Home Updated",
		Description: "Pinned KPIs",
		Parameters: domain.BoardParameters{
			WebsiteID: &website.ID,
			Rows:      []domain.BoardRow{},
		},
	})
	if err != nil || dash2.ID != dash1.ID || dash2.Name != "Home Updated" {
		t.Fatalf("UpsertDashboard #2 failed to update same dashboard: %+v err=%v", dash2, err)
	}
	gotDash, err := st.GetDashboardByUserID(ctx, owner.ID)
	if err != nil || gotDash.ID != dash1.ID {
		t.Fatalf("GetDashboardByUserID failed: %+v err=%v", gotDash, err)
	}

	boards, err := st.ListAccessibleBoards(ctx, owner.ID, false)
	if err != nil || len(boards) != 2 {
		t.Fatalf("expected 2 accessible boards (mixed + dashboard), got %d err=%v", len(boards), err)
	}

	// --- 5. Typed-FK Shares & CHECK exclusivity ---
	allowF := false
	wShare, err := st.CreateShare(ctx, domain.Share{
		Slug:       "w-" + uuid.NewString()[:6],
		Name:       "Public Website",
		EntityType: domain.ShareEntityWebsite,
		EntityID:   website.ID,
		Parameters: domain.ShareParameters{
			AllowFilter: &allowF,
			Theme:       "dark",
			Sections:    map[string]bool{"overview": true, "realtime": false},
		},
	})
	if err != nil {
		t.Fatalf("CreateShare(website) failed: %v", err)
	}
	if wShare.WebsiteID == nil || *wShare.WebsiteID != website.ID || wShare.LinkID != nil || wShare.PixelID != nil || wShare.BoardID != nil {
		t.Fatalf("expected exclusive website_id FK, got %+v", wShare)
	}
	if !wShare.Parameters.IsSectionAllowed("overview") || wShare.Parameters.IsSectionAllowed("realtime") || wShare.Parameters.IsFilterAllowed() {
		t.Fatalf("unexpected ShareParameters helper evaluation: %+v", wShare.Parameters)
	}

	lShare, err := st.CreateShare(ctx, domain.Share{
		Slug:   "l-" + uuid.NewString()[:6],
		Name:   "Public Link",
		LinkID: &personalLink.ID,
	})
	if err != nil || lShare.EntityType != domain.ShareEntityLink || lShare.EntityID != personalLink.ID {
		t.Fatalf("CreateShare(link) failed: %+v err=%v", lShare, err)
	}
	pShare, err := st.CreateShare(ctx, domain.Share{
		Slug:    "p-" + uuid.NewString()[:6],
		Name:    "Public Pixel",
		PixelID: &pixel.ID,
	})
	if err != nil || pShare.EntityType != domain.ShareEntityPixel || pShare.EntityID != pixel.ID {
		t.Fatalf("CreateShare(pixel) failed: %+v err=%v", pShare, err)
	}
	bShare, err := st.CreateShare(ctx, domain.Share{
		Slug:    "b-" + uuid.NewString()[:6],
		Name:    "Public Board",
		BoardID: &board.ID,
	})
	if err != nil || bShare.EntityType != domain.ShareEntityBoard || bShare.EntityID != board.ID {
		t.Fatalf("CreateShare(board) failed: %+v err=%v", bShare, err)
	}

	// Duplicate share slug -> ErrConflict
	if _, err := st.CreateShare(ctx, domain.Share{
		Slug: wShare.Slug, Name: "Dup", WebsiteID: &website.ID,
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate share slug, got %v", err)
	}

	// Multiple FKs -> ErrValidation
	if _, err := st.CreateShare(ctx, domain.Share{
		Slug: "bad-" + uuid.NewString()[:6], Name: "Bad", WebsiteID: &website.ID, LinkID: &personalLink.ID,
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation on dual-FK share, got %v", err)
	}

	// Raw DB CHECK constraint enforcement on shares
	_, dbErr := st.pool.Exec(ctx, `
		INSERT INTO shares (share_id, slug, name, website_id, link_id, created_at, updated_at)
		VALUES ($1, $2, 'raw-bad', $3, $4, $5, $5)
	`, uuid.New(), "raw-bad-"+uuid.NewString()[:6], website.ID, personalLink.ID, now)
	if !errors.Is(mapPGError(dbErr), domain.ErrValidation) {
		t.Fatalf("expected DB CHECK constraint violation mapped to ErrValidation, got %v", dbErr)
	}

	gotShare, err := st.GetShareBySlug(ctx, wShare.Slug)
	if err != nil || gotShare.ID != wShare.ID {
		t.Fatalf("GetShareBySlug failed: %+v err=%v", gotShare, err)
	}
	if _, err := st.UpdateShare(ctx, domain.Share{
		ID:         wShare.ID,
		Slug:       wShare.Slug,
		Name:       "Public Website Renamed",
		Parameters: domain.ShareParameters{Theme: "light"},
	}); err != nil {
		t.Fatalf("UpdateShare failed: %v", err)
	}
	listedShares, err := st.ListSharesByEntity(ctx, domain.ShareEntityWebsite, website.ID)
	if err != nil || len(listedShares) != 1 || listedShares[0].Name != "Public Website Renamed" {
		t.Fatalf("ListSharesByEntity failed: %+v err=%v", listedShares, err)
	}

	// Cascade delete: deleting link deletes link_events and lShare
	if err := st.DeleteLink(ctx, personalLink.ID); err != nil {
		t.Fatalf("DeleteLink failed: %v", err)
	}
	if _, err := st.GetShareByID(ctx, lShare.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected link share cascade delete -> ErrNotFound, got %v", err)
	}

	// --- 6. Security & Hardening Verification (M2, M3, M4, S1, S8, S9) ---

	// M2 / S1: Empty non-nil Sections map round-trips in JSONB and denies overview; invalid section key returns ErrValidation.
	emptySecShare, err := st.CreateShare(ctx, domain.Share{
		Slug:      "empty-sec-" + uuid.NewString()[:6],
		Name:      "Empty Sections Share",
		WebsiteID: &website.ID,
		Parameters: domain.ShareParameters{
			Theme:    "dark",
			Sections: map[string]bool{},
		},
	})
	if err != nil {
		t.Fatalf("CreateShare(empty sections) failed: %v", err)
	}
	defer func() { _ = st.DeleteShare(ctx, emptySecShare.ID) }()

	gotEmptySec, err := st.GetShareBySlug(ctx, emptySecShare.Slug)
	if err != nil {
		t.Fatalf("GetShareBySlug(empty sections) failed: %v", err)
	}
	if gotEmptySec.Parameters.Sections == nil || len(gotEmptySec.Parameters.Sections) != 0 {
		t.Fatalf("expected non-nil empty Sections map after JSONB round-trip, got %#v", gotEmptySec.Parameters.Sections)
	}
	if gotEmptySec.Parameters.IsSectionAllowed("overview") || gotEmptySec.Parameters.IsSectionAllowed("events") || gotEmptySec.Parameters.IsSectionAllowed("realtime") {
		t.Fatalf("expected empty Sections map to deny all sections, got %+v", gotEmptySec.Parameters)
	}
	if _, err := st.CreateShare(ctx, domain.Share{
		Slug:      "bad-sec-" + uuid.NewString()[:6],
		Name:      "Bad Section Share",
		WebsiteID: &website.ID,
		Parameters: domain.ShareParameters{
			Sections: map[string]bool{"not-a-section": true},
		},
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid share section key, got %v", err)
	}

	// M3: GetLinkBySlugPublic and GetPixelBySlugPublic return ErrNotFound when personal owner is deactivated.
	deactOwner := domain.User{
		ID: uuid.New(), OIDCIssuer: "https://idp.example.com", OIDCSubject: "p6-deact-" + uuid.NewString()[:8],
		Username: "p6deact-" + uuid.NewString()[:8], Email: "deact@example.com", DisplayName: "Deact Owner",
		Role: domain.RoleUser, OIDCGroups: []string{}, Locale: "en-US", Theme: "dark",
		IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateUser(ctx, deactOwner); err != nil {
		t.Fatalf("CreateUser(deactOwner) failed: %v", err)
	}
	defer func() { _ = st.DeleteUser(ctx, deactOwner.ID) }()

	pubTestLink, err := st.CreateLink(ctx, domain.Link{
		Name: "Public Active Link", URL: "https://example.com/active", Slug: "pub-act-" + uuid.NewString()[:6], UserID: &deactOwner.ID,
	})
	if err != nil {
		t.Fatalf("CreateLink(pubTestLink) failed: %v", err)
	}
	defer func() { _ = st.DeleteLink(ctx, pubTestLink.ID) }()

	pubTestPixel, err := st.CreatePixel(ctx, domain.Pixel{
		Name: "Public Active Pixel", Slug: "pub-px-" + uuid.NewString()[:6], UserID: &deactOwner.ID,
	})
	if err != nil {
		t.Fatalf("CreatePixel(pubTestPixel) failed: %v", err)
	}
	defer func() { _ = st.DeletePixel(ctx, pubTestPixel.ID) }()

	if gotL, err := st.GetLinkBySlugPublic(ctx, pubTestLink.Slug); err != nil || gotL.ID != pubTestLink.ID {
		t.Fatalf("GetLinkBySlugPublic(active) = (%+v, %v)", gotL, err)
	}
	if gotP, err := st.GetPixelBySlugPublic(ctx, pubTestPixel.Slug); err != nil || gotP.ID != pubTestPixel.ID {
		t.Fatalf("GetPixelBySlugPublic(active) = (%+v, %v)", gotP, err)
	}

	if err := st.UpdateUserActive(ctx, deactOwner.ID, false, now.Add(time.Minute)); err != nil {
		t.Fatalf("UpdateUserActive(false) failed: %v", err)
	}
	if _, err := st.GetLinkBySlugPublic(ctx, pubTestLink.Slug); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetLinkBySlugPublic(deactivated) = %v, want ErrNotFound", err)
	}
	if _, err := st.GetPixelBySlugPublic(ctx, pubTestPixel.Slug); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetPixelBySlugPublic(deactivated) = %v, want ErrNotFound", err)
	}

	if err := st.UpdateUserActive(ctx, deactOwner.ID, true, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("UpdateUserActive(true) failed: %v", err)
	}
	if gotL, err := st.GetLinkBySlugPublic(ctx, pubTestLink.Slug); err != nil || gotL.ID != pubTestLink.ID {
		t.Fatalf("GetLinkBySlugPublic(reactivated) = (%+v, %v)", gotL, err)
	}
	if gotP, err := st.GetPixelBySlugPublic(ctx, pubTestPixel.Slug); err != nil || gotP.ID != pubTestPixel.ID {
		t.Fatalf("GetPixelBySlugPublic(reactivated) = (%+v, %v)", gotP, err)
	}

	// M4: SyncUserOIDCTeams clamps RoleViewOnly to TeamRoleViewOnly and keeps RoleUser at TeamRoleMember.
	oidcViewer := domain.User{
		ID: uuid.New(), OIDCIssuer: "https://idp.example.com", OIDCSubject: "p6-ov-" + uuid.NewString()[:8],
		Username: "p6ov-" + uuid.NewString()[:8], Email: "ov@example.com", DisplayName: "OIDC Viewer",
		Role: domain.RoleViewOnly, OIDCGroups: []string{}, Locale: "en-US", Theme: "dark",
		IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	oidcUser := domain.User{
		ID: uuid.New(), OIDCIssuer: "https://idp.example.com", OIDCSubject: "p6-ou-" + uuid.NewString()[:8],
		Username: "p6ou-" + uuid.NewString()[:8], Email: "ou@example.com", DisplayName: "OIDC User",
		Role: domain.RoleUser, OIDCGroups: []string{}, Locale: "en-US", Theme: "dark",
		IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
	for _, u := range []domain.User{oidcViewer, oidcUser} {
		if err := st.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser(%s) failed: %v", u.Username, err)
		}
		defer func(id uuid.UUID) { _ = st.DeleteUser(ctx, id) }(u.ID)
	}
	if err := st.SyncUserOIDCTeams(ctx, oidcViewer.ID, []uuid.UUID{team.ID}, now); err != nil {
		t.Fatalf("SyncUserOIDCTeams(viewer) failed: %v", err)
	}
	if err := st.SyncUserOIDCTeams(ctx, oidcUser.ID, []uuid.UUID{team.ID}, now); err != nil {
		t.Fatalf("SyncUserOIDCTeams(user) failed: %v", err)
	}
	ovTeams, err := st.ListTeamsByUser(ctx, oidcViewer.ID)
	if err != nil || len(ovTeams) != 1 || ovTeams[0].Role != domain.TeamRoleViewOnly || ovTeams[0].Source != "oidc" {
		t.Fatalf("expected OIDC RoleViewOnly clamped to TeamRoleViewOnly, got %+v err=%v", ovTeams, err)
	}
	ouTeams, err := st.ListTeamsByUser(ctx, oidcUser.ID)
	if err != nil || len(ouTeams) != 1 || ouTeams[0].Role != domain.TeamRoleMember || ouTeams[0].Source != "oidc" {
		t.Fatalf("expected OIDC RoleUser at TeamRoleMember, got %+v err=%v", ouTeams, err)
	}

	// S8: Deterministic tie-breaking on GetEntityMetrics (ORDER BY 2 DESC, 1 ASC and city with , 3 ASC) + pagination.
	tieLink, err := st.CreateLink(ctx, domain.Link{
		Name: "Tie Break Link", URL: "https://example.com/tie", Slug: "tie-" + uuid.NewString()[:6], UserID: &owner.ID,
	})
	if err != nil {
		t.Fatalf("CreateLink(tieLink) failed: %v", err)
	}
	defer func() { _ = st.DeleteLink(ctx, tieLink.ID) }()

	tieDay := time.Date(2026, 4, 2, 12, 0, 0, 0, time.UTC)
	for _, ev := range []domain.EntityHitEnvelope{
		{EntityID: tieLink.ID, SessionID: uuid.New(), CreatedAt: tieDay, Browser: "Safari", Country: "US", City: "Springfield"},
		{EntityID: tieLink.ID, SessionID: uuid.New(), CreatedAt: tieDay, Browser: "Chrome", Country: "CA", City: "Springfield"},
		{EntityID: tieLink.ID, SessionID: uuid.New(), CreatedAt: tieDay, Browser: "Firefox", Country: "GB", City: "London"},
	} {
		if err := st.RecordLinkEvent(ctx, ev); err != nil {
			t.Fatalf("RecordLinkEvent(tie) failed: %v", err)
		}
	}
	tieStart := tieDay.Add(-time.Hour)
	tieEnd := tieDay.Add(time.Hour)

	tieBrowsers, err := st.GetEntityMetrics(ctx, store.EntityEventLink, tieLink.ID, "browser", tieStart, tieEnd, 50, 0)
	if err != nil || len(tieBrowsers) != 3 ||
		tieBrowsers[0].X != "Chrome" || tieBrowsers[1].X != "Firefox" || tieBrowsers[2].X != "Safari" {
		t.Fatalf("unexpected deterministic browser order: %+v err=%v", tieBrowsers, err)
	}
	page0, err := st.GetEntityMetrics(ctx, store.EntityEventLink, tieLink.ID, "browser", tieStart, tieEnd, 1, 0)
	if err != nil || len(page0) != 1 || page0[0].X != "Chrome" {
		t.Fatalf("unexpected browser page0: %+v err=%v", page0, err)
	}
	page1, err := st.GetEntityMetrics(ctx, store.EntityEventLink, tieLink.ID, "browser", tieStart, tieEnd, 1, 1)
	if err != nil || len(page1) != 1 || page1[0].X != "Firefox" {
		t.Fatalf("unexpected browser page1: %+v err=%v", page1, err)
	}

	tieCities, err := st.GetEntityMetrics(ctx, store.EntityEventLink, tieLink.ID, "city", tieStart, tieEnd, 50, 0)
	if err != nil || len(tieCities) != 3 ||
		tieCities[0].X != "London" || tieCities[0].Country != "GB" ||
		tieCities[1].X != "Springfield" || tieCities[1].Country != "CA" ||
		tieCities[2].X != "Springfield" || tieCities[2].Country != "US" {
		t.Fatalf("unexpected deterministic city+country order: %+v err=%v", tieCities, err)
	}
	cityPage1, err := st.GetEntityMetrics(ctx, store.EntityEventLink, tieLink.ID, "city", tieStart, tieEnd, 1, 1)
	if err != nil || len(cityPage1) != 1 || cityPage1[0].X != "Springfield" || cityPage1[0].Country != "CA" {
		t.Fatalf("unexpected city page1: %+v err=%v", cityPage1, err)
	}
	cityPage2, err := st.GetEntityMetrics(ctx, store.EntityEventLink, tieLink.ID, "city", tieStart, tieEnd, 1, 2)
	if err != nil || len(cityPage2) != 1 || cityPage2[0].X != "Springfield" || cityPage2[0].Country != "US" {
		t.Fatalf("unexpected city page2: %+v err=%v", cityPage2, err)
	}

	// S9: Real Postgres 22001/23502 -> ErrValidation via mapPGError, and NormalizeEntityHit truncates oversized labels cleanly on RecordLinkEvent.
	_, truncErr := st.pool.Exec(ctx, `
		INSERT INTO link_events (event_id, link_id, session_id, visit_id, created_at, browser)
		VALUES ($1, $2, $3, $3, $4, $5)
	`, uuid.New(), tieLink.ID, uuid.New(), tieDay, strings.Repeat("B", 30))
	if !errors.Is(mapPGError(truncErr), domain.ErrValidation) {
		t.Fatalf("expected PG 22001 mapped to ErrValidation, got %v", truncErr)
	}
	_, notNullErr := st.pool.Exec(ctx, `
		INSERT INTO link_events (event_id, link_id, session_id, visit_id, created_at)
		VALUES ($1, $2, NULL, $3, $4)
	`, uuid.New(), tieLink.ID, uuid.New(), tieDay)
	if !errors.Is(mapPGError(notNullErr), domain.ErrValidation) {
		t.Fatalf("expected PG 23502 mapped to ErrValidation, got %v", notNullErr)
	}

	oversizedEvID := uuid.New()
	if err := st.RecordLinkEvent(ctx, domain.EntityHitEnvelope{
		EventID:   oversizedEvID,
		EntityID:  tieLink.ID,
		SessionID: uuid.New(),
		VisitID:   uuid.New(),
		CreatedAt: tieDay,
		URLPath:   strings.Repeat("/p", 300),
		Browser:   strings.Repeat("B", 35),
		City:      strings.Repeat("京", 65),
		Country:   " USX ",
	}); err != nil {
		t.Fatalf("RecordLinkEvent(oversized) failed: %v", err)
	}
	var gotPath, gotBrowser, gotCity, gotCountry string
	if err := st.pool.QueryRow(ctx, `
		SELECT url_path, browser, city, country FROM link_events WHERE event_id = $1
	`, oversizedEvID).Scan(&gotPath, &gotBrowser, &gotCity, &gotCountry); err != nil {
		t.Fatalf("query truncated link_event failed: %v", err)
	}
	if utf8.RuneCountInString(gotPath) != 500 || utf8.RuneCountInString(gotBrowser) != 20 || utf8.RuneCountInString(gotCity) != 50 || gotCountry != "US" {
		t.Fatalf("unexpected truncated link_event values: pathLen=%d browserLen=%d cityLen=%d country=%q",
			utf8.RuneCountInString(gotPath), utf8.RuneCountInString(gotBrowser), utf8.RuneCountInString(gotCity), gotCountry)
	}

	// Verify CreatedBy + DeleteTeamSharesByCreator + DeleteSharesByEntity on real PostgreSQL
	cbShare1, err := st.CreateShare(ctx, domain.Share{
		Slug: "cb-1-" + uuid.NewString()[:6], Name: "CB1", EntityType: domain.ShareEntityLink, EntityID: teamLink.ID, CreatedBy: &owner.ID,
	})
	if err != nil || cbShare1.CreatedBy == nil || *cbShare1.CreatedBy != owner.ID {
		t.Fatalf("CreateShare(CreatedBy) failed: %+v err=%v", cbShare1, err)
	}
	cbShare2, err := st.CreateShare(ctx, domain.Share{
		Slug: "cb-2-" + uuid.NewString()[:6], Name: "CB2", EntityType: domain.ShareEntityLink, EntityID: teamLink.ID, CreatedBy: &member.ID,
	})
	if err != nil {
		t.Fatalf("CreateShare(cbShare2) failed: %v", err)
	}
	if err := st.DeleteTeamSharesByCreator(ctx, team.ID, owner.ID); err != nil {
		t.Fatalf("DeleteTeamSharesByCreator failed: %v", err)
	}
	if _, err := st.GetShareByID(ctx, cbShare1.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected cbShare1 deleted by DeleteTeamSharesByCreator, got %v", err)
	}
	if _, err := st.GetShareByID(ctx, cbShare2.ID); err != nil {
		t.Fatalf("expected cbShare2 (different creator) intact, got %v", err)
	}
	if err := st.DeleteSharesByEntity(ctx, domain.ShareEntityLink, teamLink.ID); err != nil {
		t.Fatalf("DeleteSharesByEntity failed: %v", err)
	}
	if _, err := st.GetShareByID(ctx, cbShare2.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected cbShare2 deleted by DeleteSharesByEntity, got %v", err)
	}

	// Explicit deletes
	if err := st.DeleteShare(ctx, wShare.ID); err != nil {
		t.Fatalf("DeleteShare failed: %v", err)
	}
	if err := st.DeletePixel(ctx, pixel.ID); err != nil {
		t.Fatalf("DeletePixel failed: %v", err)
	}
	if err := st.DeleteBoard(ctx, board.ID); err != nil {
		t.Fatalf("DeleteBoard failed: %v", err)
	}
}
