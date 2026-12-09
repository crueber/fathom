package web_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/google/uuid"
)

func assertPhase6HTMLSafety(t *testing.T, route, html string) {
	t.Helper()
	assertNoInlineScriptsOrHandlers(t, html)
	if strings.Contains(html, "ZgotmplZ") {
		t.Fatalf("%s rendered ZgotmplZ", route)
	}
}

func TestPhase6NavigationAndDashboardLayout(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p6-dash", "dashowner", "dash@example.com", "Dash Owner", []string{"fathom-users"})
	viewer := h.loginUser(t, "sub-p6-dash-v", "dashviewer", "dashv@example.com", "Dash Viewer", []string{"fathom-viewers"})

	ownerP, err := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}

	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Portfolio Site", "dash.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seedWebAnalytics(t, st, site.ID)

	link, err := h.svc.CreateLink(context.Background(), ownerP, "Launch Link", "https://dash.example.com/launch", "launch-p6", nil)
	if err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	pixel, err := h.svc.CreatePixel(context.Background(), ownerP, "Email Pixel", "pixel-p6", nil)
	if err != nil {
		t.Fatalf("CreatePixel: %v", err)
	}
	board, err := h.svc.CreateBoard(context.Background(), ownerP, domain.BoardTypeMixed, "Exec Board", "Mixed board", domain.BoardParameters{
		Rows: []domain.BoardRow{{
			ID: "r1",
			Columns: []domain.BoardColumn{{
				ID:   "c1",
				Size: 6,
				Component: &domain.BoardComponent{
					Type:       "stats",
					EntityType: "website",
					EntityID:   &site.ID,
					WebsiteID:  &site.ID,
					Title:      "Portfolio Widget",
				},
			}},
		}},
	}, nil)
	if err != nil {
		t.Fatalf("CreateBoard: %v", err)
	}
	_ = link
	_ = pixel
	_ = board

	// Unauthenticated /dashboard redirects to /login.
	unauth := doReq(t, h.mux, http.MethodGet, "/dashboard", "", nil)
	if unauth.Code != http.StatusSeeOther || unauth.Header().Get("Location") != "/login" {
		t.Fatalf("GET /dashboard unauth = (%d, %q), want (303, /login)", unauth.Code, unauth.Header().Get("Location"))
	}

	// Authenticated /dashboard shows nav links, KPIs, and 1-click website portfolio card.
	rr := doReq(t, h.mux, http.MethodGet, "/dashboard", owner.RawSessionToken, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /dashboard status = %d, want 200", rr.Code)
	}
	html := rr.Body.String()
	assertPhase6HTMLSafety(t, "/dashboard", html)
	for _, want := range []string{
		`href="/dashboard"`,
		`href="/websites"`,
		`href="/links"`,
		`href="/pixels"`,
		`href="/boards"`,
		`href="/teams"`,
		`<bdi dir="ltr">dash.example.com</bdi>`,
		`href="/websites/` + site.ID.String() + `"`,
		`action="/dashboard"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("GET /dashboard missing %q", want)
		}
	}

	// Website shares tab is surfaced on website sub-tabs.
	siteRR := doReq(t, h.mux, http.MethodGet, "/websites/"+site.ID.String(), owner.RawSessionToken, nil)
	if siteRR.Code != http.StatusOK || !strings.Contains(siteRR.Body.String(), "/websites/"+site.ID.String()+"/shares") {
		t.Fatalf("website detail missing /shares sub-tab")
	}

	// POST /dashboard enforces CSRF.
	noCSRF := doReq(t, h.mux, http.MethodPost, "/dashboard", owner.RawSessionToken, url.Values{
		"name":   {"My Home"},
		"layout": {`{"rows":[]}`},
	})
	if noCSRF.Code != http.StatusForbidden {
		t.Fatalf("POST /dashboard without CSRF = %d, want 403", noCSRF.Code)
	}

	// POST /dashboard invalid JSON returns 400.
	badJSON := doReq(t, h.mux, http.MethodPost, "/dashboard", owner.RawSessionToken, url.Values{
		"_csrf":  {owner.Session.CSRFToken},
		"name":   {"My Home"},
		"layout": {`{bad-json`},
	})
	if badJSON.Code != http.StatusBadRequest {
		t.Fatalf("POST /dashboard invalid JSON = %d, want 400", badJSON.Code)
	}

	// View-only user cannot save personal home dashboard (403).
	viewerPost := doReq(t, h.mux, http.MethodPost, "/dashboard", viewer.RawSessionToken, url.Values{
		"_csrf":  {viewer.Session.CSRFToken},
		"name":   {"Viewer Home"},
		"layout": {`{"rows":[]}`},
	})
	if viewerPost.Code != http.StatusForbidden {
		t.Fatalf("POST /dashboard as view-only = %d, want 403", viewerPost.Code)
	}

	// Valid POST /dashboard saves layout and renders on GET.
	saveRR := doReq(t, h.mux, http.MethodPost, "/dashboard", owner.RawSessionToken, url.Values{
		"_csrf":       {owner.Session.CSRFToken},
		"name":        {"Observatory Home"},
		"description": {"Saved layout"},
		"layout":      {`{"rows":[{"id":"row1","columns":[{"id":"col1","size":6,"component":{"type":"stats","entityType":"website","entityId":"` + site.ID.String() + `","websiteId":"` + site.ID.String() + `","title":"Main"}}]}]}`},
	})
	if saveRR.Code != http.StatusSeeOther || saveRR.Header().Get("Location") != "/dashboard?notice=saved" {
		t.Fatalf("POST /dashboard = (%d, %q)", saveRR.Code, saveRR.Header().Get("Location"))
	}

	afterSave := doReq(t, h.mux, http.MethodGet, "/dashboard?notice=saved", owner.RawSessionToken, nil)
	if afterSave.Code != http.StatusOK {
		t.Fatalf("GET /dashboard after save = %d", afterSave.Code)
	}
	if !strings.Contains(afterSave.Body.String(), "Observatory Home") || !strings.Contains(afterSave.Body.String(), "Saved layout") {
		t.Fatalf("GET /dashboard missing saved title/description")
	}
}

func TestPhase6LinksAndPixelsCRUDAnalyticsAndRBAC(t *testing.T) {
	h, _ := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p6-lp-o", "lpowner", "lpo@example.com", "LP Owner", []string{"fathom-users"})
	member := h.loginUser(t, "sub-p6-lp-m", "lpmember", "lpm@example.com", "LP Member", []string{"fathom-users"})
	outsider := h.loginUser(t, "sub-p6-lp-x", "lpoutsider", "lpx@example.com", "LP Outsider", []string{"fathom-users"})

	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	team, err := h.svc.CreateTeam(context.Background(), ownerP, "Growth Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := h.svc.AddTeamMember(context.Background(), ownerP, team.ID, member.User.ID, domain.TeamRoleMember); err != nil {
		t.Fatalf("AddTeamMember: %v", err)
	}

	// CSRF check on POST /links and POST /pixels.
	if rr := doReq(t, h.mux, http.MethodPost, "/links", owner.RawSessionToken, url.Values{
		"name": {"No CSRF"},
		"url":  {"https://example.com"},
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("POST /links without CSRF = %d, want 403", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, "/pixels", owner.RawSessionToken, url.Values{
		"name": {"No CSRF"},
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("POST /pixels without CSRF = %d, want 403", rr.Code)
	}

	// Invalid destination URL on POST /links returns 400.
	badLink := doReq(t, h.mux, http.MethodPost, "/links", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
		"name":  {"Bad URL"},
		"url":   {"javascript:alert(1)"},
	})
	if badLink.Code != http.StatusBadRequest {
		t.Fatalf("POST /links invalid URL = %d, want 400", badLink.Code)
	}

	// Create team link via UI POST.
	linkCreate := doReq(t, h.mux, http.MethodPost, "/links", owner.RawSessionToken, url.Values{
		"_csrf":  {owner.Session.CSRFToken},
		"name":   {"Spring Launch"},
		"url":    {"https://example.com/spring"},
		"slug":   {"spring-go"},
		"teamId": {team.ID.String()},
	})
	if linkCreate.Code != http.StatusSeeOther {
		t.Fatalf("POST /links status = %d, want 303", linkCreate.Code)
	}
	linkLoc := strings.Split(linkCreate.Header().Get("Location"), "?")[0]
	linkID, err := uuid.Parse(strings.TrimPrefix(linkLoc, "/links/"))
	if err != nil {
		t.Fatalf("parse link ID from %q: %v", linkLoc, err)
	}

	// Create team pixel via UI POST.
	pixelCreate := doReq(t, h.mux, http.MethodPost, "/pixels", owner.RawSessionToken, url.Values{
		"_csrf":  {owner.Session.CSRFToken},
		"name":   {"Digest Open"},
		"slug":   {"digest-px"},
		"teamId": {team.ID.String()},
	})
	if pixelCreate.Code != http.StatusSeeOther {
		t.Fatalf("POST /pixels status = %d, want 303", pixelCreate.Code)
	}
	pixelLoc := strings.Split(pixelCreate.Header().Get("Location"), "?")[0]
	pixelID, err := uuid.Parse(strings.TrimPrefix(pixelLoc, "/pixels/"))
	if err != nil {
		t.Fatalf("parse pixel ID from %q: %v", pixelLoc, err)
	}

	// Seed hits on both link and pixel.
	now := time.Now().UTC()
	ctx := context.Background()
	if err := h.svc.RecordLinkEvent(ctx, domain.EntityHitEnvelope{
		EventID:        uuid.New(),
		EntityID:       linkID,
		SessionID:      uuid.New(),
		VisitID:        uuid.New(),
		CreatedAt:      now.Add(-2 * time.Hour),
		ReferrerDomain: "news.ycombinator.com",
		Country:        "US",
		Browser:        "Firefox",
	}); err != nil {
		t.Fatalf("RecordLinkEvent: %v", err)
	}
	if err := h.svc.RecordPixelEvent(ctx, domain.EntityHitEnvelope{
		EventID:        uuid.New(),
		EntityID:       pixelID,
		SessionID:      uuid.New(),
		VisitID:        uuid.New(),
		CreatedAt:      now.Add(-2 * time.Hour),
		ReferrerDomain: "mail.example.com",
		Country:        "JP",
		Browser:        "Safari",
	}); err != nil {
		t.Fatalf("RecordPixelEvent: %v", err)
	}

	// List views render copy snippets and hit metrics.
	linksRR := doReq(t, h.mux, http.MethodGet, "/links", owner.RawSessionToken, nil)
	if linksRR.Code != http.StatusOK {
		t.Fatalf("GET /links = %d", linksRR.Code)
	}
	linksHTML := linksRR.Body.String()
	assertPhase6HTMLSafety(t, "/links", linksHTML)
	if !strings.Contains(linksHTML, "/q/spring-go") || !strings.Contains(linksHTML, "Spring Launch") {
		t.Fatalf("GET /links missing short link snippet or name")
	}

	pixelsRR := doReq(t, h.mux, http.MethodGet, "/pixels", owner.RawSessionToken, nil)
	if pixelsRR.Code != http.StatusOK {
		t.Fatalf("GET /pixels = %d", pixelsRR.Code)
	}
	pixelsHTML := pixelsRR.Body.String()
	assertPhase6HTMLSafety(t, "/pixels", pixelsHTML)
	if !strings.Contains(pixelsHTML, `&lt;img src="http://localhost:8080/p/digest-px" alt=""&gt;`) {
		t.Fatalf("GET /pixels missing escaped <img> embed snippet")
	}

	// Detail views render SVG trajectory, breakdown rows, and share management.
	linkDetail := doReq(t, h.mux, http.MethodGet, linkLoc+"?range=7d", owner.RawSessionToken, nil)
	if linkDetail.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", linkLoc, linkDetail.Code)
	}
	ldHTML := linkDetail.Body.String()
	assertPhase6HTMLSafety(t, linkLoc, ldHTML)
	for _, want := range []string{`id="trajectoryStage"`, "news.ycombinator.com", "Firefox", "/links/" + linkID.String() + "/shares"} {
		if !strings.Contains(ldHTML, want) {
			t.Fatalf("link detail missing %q", want)
		}
	}

	pixelDetail := doReq(t, h.mux, http.MethodGet, pixelLoc+"?range=7d", owner.RawSessionToken, nil)
	if pixelDetail.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", pixelLoc, pixelDetail.Code)
	}
	pdHTML := pixelDetail.Body.String()
	assertPhase6HTMLSafety(t, pixelLoc, pdHTML)
	for _, want := range []string{`id="trajectoryStage"`, "mail.example.com", "Safari", "/pixels/" + pixelID.String() + "/shares"} {
		if !strings.Contains(pdHTML, want) {
			t.Fatalf("pixel detail missing %q", want)
		}
	}

	// RBAC: outsider gets 404 on link/pixel detail and update/delete; team-member gets 403 on delete.
	if rr := doReq(t, h.mux, http.MethodGet, linkLoc, outsider.RawSessionToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("outsider GET %s = %d, want 404", linkLoc, rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodGet, pixelLoc, outsider.RawSessionToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("outsider GET %s = %d, want 404", pixelLoc, rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, linkLoc+"/delete", member.RawSessionToken, url.Values{"_csrf": {member.Session.CSRFToken}}); rr.Code != http.StatusForbidden {
		t.Fatalf("team-member POST %s/delete = %d, want 403", linkLoc, rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, pixelLoc+"/delete", member.RawSessionToken, url.Values{"_csrf": {member.Session.CSRFToken}}); rr.Code != http.StatusForbidden {
		t.Fatalf("team-member POST %s/delete = %d, want 403", pixelLoc, rr.Code)
	}

	// Update link and pixel.
	if rr := doReq(t, h.mux, http.MethodPost, linkLoc+"/update", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
		"name":  {"Spring Launch v2"},
		"url":   {"https://example.com/spring-v2"},
		"slug":  {"spring-go"},
	}); rr.Code != http.StatusSeeOther {
		t.Fatalf("POST %s/update = %d", linkLoc, rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, pixelLoc+"/update", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
		"name":  {"Digest Open v2"},
		"slug":  {"digest-px"},
	}); rr.Code != http.StatusSeeOther {
		t.Fatalf("POST %s/update = %d", pixelLoc, rr.Code)
	}

	// Owner can delete link and pixel.
	if rr := doReq(t, h.mux, http.MethodPost, linkLoc+"/delete", owner.RawSessionToken, url.Values{"_csrf": {owner.Session.CSRFToken}}); rr.Code != http.StatusSeeOther {
		t.Fatalf("owner POST %s/delete = %d", linkLoc, rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodGet, linkLoc, owner.RawSessionToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("GET deleted link = %d, want 404", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, pixelLoc+"/delete", owner.RawSessionToken, url.Values{"_csrf": {owner.Session.CSRFToken}}); rr.Code != http.StatusSeeOther {
		t.Fatalf("owner POST %s/delete = %d", pixelLoc, rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodGet, pixelLoc, owner.RawSessionToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("GET deleted pixel = %d, want 404", rr.Code)
	}
}

func TestPhase6BoardsWebsiteSharesAndPublicShareIsolation(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p6-bs-o", "bsowner", "bso@example.com", "BS Owner", []string{"fathom-users"})
	member := h.loginUser(t, "sub-p6-bs-m", "bsmember", "bsm@example.com", "BS Member", []string{"fathom-users"})
	outsider := h.loginUser(t, "sub-p6-bs-x", "bsoutsider", "bsx@example.com", "BS Outsider", []string{"fathom-users"})

	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	team, err := h.svc.CreateTeam(context.Background(), ownerP, "Board Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := h.svc.AddTeamMember(context.Background(), ownerP, team.ID, member.User.ID, domain.TeamRoleMember); err != nil {
		t.Fatalf("AddTeamMember: %v", err)
	}

	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Public Site", "share.example.com", &team.ID)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seedWebAnalytics(t, st, site.ID)

	// Pin the website so we can verify PinnedWebsites NEVER leaks into public share HTML!
	if err := h.svc.SetWebsitePinned(context.Background(), ownerP, site.ID, true); err != nil {
		t.Fatalf("SetWebsitePinned: %v", err)
	}

	link, err := h.svc.CreateLink(context.Background(), ownerP, "Shared Link", "https://share.example.com/go", "go-share", &team.ID)
	if err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	if err := h.svc.RecordLinkEvent(context.Background(), domain.EntityHitEnvelope{
		EventID:        uuid.New(),
		EntityID:       link.ID,
		SessionID:      uuid.New(),
		VisitID:        uuid.New(),
		CreatedAt:      time.Now().UTC().Add(-1 * time.Hour),
		ReferrerDomain: "lobste.rs",
		Country:        "DE",
		Browser:        "Chrome",
	}); err != nil {
		t.Fatalf("RecordLinkEvent: %v", err)
	}

	// 1. Boards CRUD + Clone + Delete + RBAC.
	if rr := doReq(t, h.mux, http.MethodPost, "/boards", owner.RawSessionToken, url.Values{
		"name": {"No CSRF"},
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("POST /boards without CSRF = %d, want 403", rr.Code)
	}

	boardCreate := doReq(t, h.mux, http.MethodPost, "/boards", owner.RawSessionToken, url.Values{
		"_csrf":        {owner.Session.CSRFToken},
		"name":         {"Mixed Telemetry Board"},
		"type":         {"mixed"},
		"description":  {"Site + Link KPIs"},
		"teamId":       {team.ID.String()},
		"entityTarget": {"website:" + site.ID.String()},
	})
	if boardCreate.Code != http.StatusSeeOther {
		t.Fatalf("POST /boards = %d, want 303", boardCreate.Code)
	}
	boardLoc := strings.Split(boardCreate.Header().Get("Location"), "?")[0]
	boardID, err := uuid.Parse(strings.TrimPrefix(boardLoc, "/boards/"))
	if err != nil {
		t.Fatalf("parse board ID: %v", err)
	}

	boardsList := doReq(t, h.mux, http.MethodGet, "/boards", owner.RawSessionToken, nil)
	if boardsList.Code != http.StatusOK || !strings.Contains(boardsList.Body.String(), "Mixed Telemetry Board") {
		t.Fatalf("GET /boards failed: %d", boardsList.Code)
	}
	assertPhase6HTMLSafety(t, "/boards", boardsList.Body.String())

	boardDetail := doReq(t, h.mux, http.MethodGet, boardLoc, owner.RawSessionToken, nil)
	if boardDetail.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", boardLoc, boardDetail.Code)
	}
	bdHTML := boardDetail.Body.String()
	assertPhase6HTMLSafety(t, boardLoc, bdHTML)
	if !strings.Contains(bdHTML, "share.example.com") || !strings.Contains(bdHTML, "/boards/"+boardID.String()+"/shares") {
		t.Fatalf("board detail missing entity metric card or shares section")
	}

	// Clone board.
	cloneRR := doReq(t, h.mux, http.MethodPost, boardLoc+"/clone", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
	})
	if cloneRR.Code != http.StatusSeeOther {
		t.Fatalf("POST %s/clone = %d", boardLoc, cloneRR.Code)
	}
	clonedLoc := strings.Split(cloneRR.Header().Get("Location"), "?")[0]
	if clonedLoc == boardLoc || !strings.HasPrefix(clonedLoc, "/boards/") {
		t.Fatalf("cloned location = %q", clonedLoc)
	}
	clonedGet := doReq(t, h.mux, http.MethodGet, clonedLoc, owner.RawSessionToken, nil)
	if clonedGet.Code != http.StatusOK || !strings.Contains(clonedGet.Body.String(), "Mixed Telemetry Board (Copy)") {
		t.Fatalf("cloned board missing copy name")
	}

	// RBAC: outsider gets 404, team-member gets 403 on delete.
	if rr := doReq(t, h.mux, http.MethodGet, boardLoc, outsider.RawSessionToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("outsider GET %s = %d, want 404", boardLoc, rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, boardLoc+"/delete", member.RawSessionToken, url.Values{"_csrf": {member.Session.CSRFToken}}); rr.Code != http.StatusForbidden {
		t.Fatalf("member POST %s/delete = %d, want 403", boardLoc, rr.Code)
	}

	// 2. Website Shares UI (/websites/{id}/shares) + Create/List/Delete.
	sharesPath := "/websites/" + site.ID.String() + "/shares"
	sharesGet := doReq(t, h.mux, http.MethodGet, sharesPath, owner.RawSessionToken, nil)
	if sharesGet.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", sharesPath, sharesGet.Code)
	}
	assertPhase6HTMLSafety(t, sharesPath, sharesGet.Body.String())

	// Create website share with theme=light, allowFilter=false, overview=true, events=true, realtime=false.
	createShareForm := url.Values{
		"_csrf":       {owner.Session.CSRFToken},
		"name":        {"Public Investors View"},
		"slug":        {"investors-public"},
		"theme":       {"light"},
		"allowFilter": {"false"},
	}
	createShareForm.Add("sections", "overview")
	createShareForm.Add("sections", "events")
	shareCreate := doReq(t, h.mux, http.MethodPost, sharesPath, owner.RawSessionToken, createShareForm)
	if shareCreate.Code != http.StatusSeeOther {
		t.Fatalf("POST %s = %d, want 303", sharesPath, shareCreate.Code)
	}

	sharesAfter := doReq(t, h.mux, http.MethodGet, sharesPath, owner.RawSessionToken, nil)
	if !strings.Contains(sharesAfter.Body.String(), "/share/investors-public") {
		t.Fatalf("GET %s missing /share/investors-public", sharesPath)
	}

	// Create link share and board share as well.
	if rr := doReq(t, h.mux, http.MethodPost, "/links/"+link.ID.String()+"/shares", owner.RawSessionToken, url.Values{
		"_csrf":       {owner.Session.CSRFToken},
		"name":        {"Public Link Metrics"},
		"slug":        {"link-pub"},
		"theme":       {"dark"},
		"allowFilter": {"true"},
	}); rr.Code != http.StatusSeeOther {
		t.Fatalf("POST link share = %d", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, boardLoc+"/shares", owner.RawSessionToken, url.Values{
		"_csrf":       {owner.Session.CSRFToken},
		"name":        {"Public Board Metrics"},
		"slug":        {"board-pub"},
		"theme":       {""},
		"allowFilter": {"true"},
	}); rr.Code != http.StatusSeeOther {
		t.Fatalf("POST board share = %d", rr.Code)
	}

	// 3. Unauthenticated GET /share/{slug}: ZERO cookies, ZERO user/CSRF/rail leakage!
	pubSite := doReq(t, h.mux, http.MethodGet, "/share/investors-public", "", nil)
	if pubSite.Code != http.StatusOK {
		t.Fatalf("GET /share/investors-public unauth = %d, want 200", pubSite.Code)
	}
	pubHTML := pubSite.Body.String()
	assertPhase6HTMLSafety(t, "/share/investors-public", pubHTML)

	// Theme override = light and filter disabled (no range-group rendered), overview + events shown, realtime hidden.
	if !strings.Contains(pubHTML, `data-theme="light"`) {
		t.Fatalf("public share did not respect share.Parameters.Theme=light")
	}
	if strings.Contains(pubHTML, `class="range-group"`) {
		t.Fatalf("public share rendered range-group even though allowFilter=false")
	}
	if !strings.Contains(pubHTML, "Public Investors View") || !strings.Contains(pubHTML, "signup_started") {
		t.Fatalf("public website share missing overview/events data")
	}
	if strings.Contains(pubHTML, "Active visitors now") || strings.Contains(pubHTML, "Active now") {
		t.Fatalf("public website share leaked realtime section when realtime=false")
	}

	// Verify ZERO leakage of CSRFToken, User, PinnedWebsites, nav-rail, siteSwitcher, logout.
	for _, forbidden := range []string{
		owner.Session.CSRFToken,
		owner.User.Username,
		owner.User.DisplayName,
		owner.User.Email,
		`name="_csrf"`,
		`id="navRail"`,
		`id="siteSwitcher"`,
		`pinned-rail-section`,
		`/logout`,
		`/settings/profile`,
		`/admin/`,
	} {
		if forbidden != "" && strings.Contains(pubHTML, forbidden) {
			t.Fatalf("public share /share/investors-public leaked sensitive UI token/fragment %q", forbidden)
		}
	}

	// Public share supports en-US / ja-JP / he-IL (RTL) cleanly without cookies.
	for _, locCheck := range []struct {
		lang string
		dir  string
	}{
		{"en-US", "ltr"},
		{"ja-JP", "ltr"},
		{"he-IL", "rtl"},
	} {
		locRR := doReq(t, h.mux, http.MethodGet, "/share/investors-public?lang="+locCheck.lang, "", nil)
		if locRR.Code != http.StatusOK {
			t.Fatalf("GET /share/investors-public?lang=%s = %d", locCheck.lang, locRR.Code)
		}
		wantTag := `<html lang="` + locCheck.lang + `" dir="` + locCheck.dir + `"`
		if !strings.Contains(locRR.Body.String(), wantTag) {
			t.Fatalf("public share ?lang=%s missing %q", locCheck.lang, wantTag)
		}
	}

	// Public link share and board share render unauthenticated with range switcher (allowFilter=true) and theme=dark.
	pubLink := doReq(t, h.mux, http.MethodGet, "/share/link-pub?range=7d", "", nil)
	if pubLink.Code != http.StatusOK || !strings.Contains(pubLink.Body.String(), "lobste.rs") || !strings.Contains(pubLink.Body.String(), `class="range-group"`) || !strings.Contains(pubLink.Body.String(), `data-theme="dark"`) {
		t.Fatalf("GET /share/link-pub failed or missing link metrics/filter/dark theme: %d", pubLink.Code)
	}
	assertPhase6HTMLSafety(t, "/share/link-pub", pubLink.Body.String())

	pubBoard := doReq(t, h.mux, http.MethodGet, "/share/board-pub?range=7d", "", nil)
	if pubBoard.Code != http.StatusOK || !strings.Contains(pubBoard.Body.String(), "share.example.com") {
		t.Fatalf("GET /share/board-pub failed: %d", pubBoard.Code)
	}
	pbHTML := pubBoard.Body.String()
	assertPhase6HTMLSafety(t, "/share/board-pub", pbHTML)
	if strings.Contains(pbHTML, "Distinct ID") || strings.Contains(pbHTML, `name="_csrf"`) {
		t.Fatalf("public board share exposed session rows or CSRF token")
	}

	// Cross-entity share delete IDOR check: deleting link's share via website route returns 404.
	linkShares, err := h.svc.ListShares(context.Background(), ownerP, domain.ShareEntityLink, link.ID)
	if err != nil || len(linkShares) != 1 {
		t.Fatalf("ListShares(link) = (%d, %v)", len(linkShares), err)
	}
	crossDel := doReq(t, h.mux, http.MethodPost, sharesPath+"/"+linkShares[0].ID.String()+"/delete", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
	})
	if crossDel.Code != http.StatusNotFound {
		t.Fatalf("cross-entity share delete = %d, want 404", crossDel.Code)
	}

	// Delete website share -> GET /share/investors-public returns 404.
	siteShares, err := h.svc.ListShares(context.Background(), ownerP, domain.ShareEntityWebsite, site.ID)
	if err != nil || len(siteShares) != 1 {
		t.Fatalf("ListShares = (%d, %v)", len(siteShares), err)
	}
	delShare := doReq(t, h.mux, http.MethodPost, sharesPath+"/"+siteShares[0].ID.String()+"/delete", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
	})
	if delShare.Code != http.StatusSeeOther {
		t.Fatalf("POST delete share = %d", delShare.Code)
	}
	goneShare := doReq(t, h.mux, http.MethodGet, "/share/investors-public", "", nil)
	if goneShare.Code != http.StatusNotFound {
		t.Fatalf("GET deleted share = %d, want 404", goneShare.Code)
	}

	// Public website share with realtime=true and overview=false renders active visitors without overview KPIs.
	rtOnlyForm := url.Values{
		"_csrf":       {owner.Session.CSRFToken},
		"name":        {"Realtime Only View"},
		"slug":        {"rt-only-pub"},
		"theme":       {"light"},
		"allowFilter": {"false"},
		"sections":    {"realtime"},
	}
	if rr := doReq(t, h.mux, http.MethodPost, sharesPath, owner.RawSessionToken, rtOnlyForm); rr.Code != http.StatusSeeOther {
		t.Fatalf("POST realtime-only share = %d, want 303", rr.Code)
	}
	rtOnlyPub := doReq(t, h.mux, http.MethodGet, "/share/rt-only-pub", "", nil)
	if rtOnlyPub.Code != http.StatusOK {
		t.Fatalf("GET /share/rt-only-pub = %d, want 200", rtOnlyPub.Code)
	}
	rtOnlyHTML := rtOnlyPub.Body.String()
	assertPhase6HTMLSafety(t, "/share/rt-only-pub", rtOnlyHTML)
	if !strings.Contains(rtOnlyHTML, `<span class="pulse-indicator">`) || !strings.Contains(rtOnlyHTML, `<bdi dir="ltr">2</bdi>`) {
		t.Fatalf("realtime-only share missing active visitors count=2: %s", rtOnlyHTML)
	}
	if strings.Contains(rtOnlyHTML, `class="kpi-grid"`) {
		t.Fatalf("realtime-only share leaked overview kpi-grid when overview=false")
	}

	// Authenticated routes render cleanly across en-US / ja-JP / he-IL (dir="rtl").
	for _, path := range []string{"/dashboard", "/links", "/pixels", "/boards", sharesPath} {
		for _, locCheck := range []struct {
			lang string
			dir  string
		}{
			{"en-US", "ltr"},
			{"ja-JP", "ltr"},
			{"he-IL", "rtl"},
		} {
			rr := doReq(t, h.mux, http.MethodGet, path+"?lang="+locCheck.lang, owner.RawSessionToken, nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("GET %s?lang=%s = %d", path, locCheck.lang, rr.Code)
			}
			body := rr.Body.String()
			assertPhase6HTMLSafety(t, path, body)
			wantTag := `<html lang="` + locCheck.lang + `" dir="` + locCheck.dir + `"`
			if !strings.Contains(body, wantTag) {
				t.Fatalf("GET %s?lang=%s missing %q", path, locCheck.lang, wantTag)
			}
		}
	}

	// Delete board as owner works.
	if rr := doReq(t, h.mux, http.MethodPost, boardLoc+"/delete", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
	}); rr.Code != http.StatusSeeOther {
		t.Fatalf("owner delete board = %d", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodGet, boardLoc, owner.RawSessionToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("GET deleted board = %d, want 404", rr.Code)
	}
	// Board's share cascaded / gone -> 404.
	if rr := doReq(t, h.mux, http.MethodGet, "/share/board-pub", "", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("GET cascaded board share = %d, want 404", rr.Code)
	}
}

func TestPhase6TemplatesTrailingNewlineAndNoExternalCDN(t *testing.T) {
	entries, err := os.ReadDir("templates")
	if err != nil {
		t.Fatalf("ReadDir(templates): %v", err)
	}
	extScriptRe := regexp.MustCompile(`(?i)<script[^>]+src=["']https?://`)
	extLinkRe := regexp.MustCompile(`(?i)<link[^>]+href=["']https?://`)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".html") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("templates", entry.Name()))
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", entry.Name(), err)
		}
		if len(raw) == 0 || raw[len(raw)-1] != '\n' {
			t.Fatalf("template %s missing trailing EOF newline", entry.Name())
		}
		src := string(raw)
		if extScriptRe.MatchString(src) || extLinkRe.MatchString(src) {
			t.Fatalf("template %s contains external CDN script or stylesheet", entry.Name())
		}
		assertNoInlineScriptsOrHandlers(t, src)
	}
}

func TestPhase6SecurityHardeningRBACAndValidation(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	admin := h.loginUser(t, "sub-p6-sec-a", "secadmin", "seca@example.com", "Sec Admin", []string{"fathom-admins"})
	owner := h.loginUser(t, "sub-p6-sec-o", "secowner", "seco@example.com", "Sec Owner", []string{"fathom-users"})
	viewer := h.loginUser(t, "sub-p6-sec-v", "secviewer", "secv@example.com", "Sec Viewer", []string{"fathom-viewers", "fathom-team-sec-team"})

	adminP, err := h.svc.AuthenticateSession(context.Background(), admin.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession(admin): %v", err)
	}
	ownerP, err := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession(owner): %v", err)
	}

	// Create a personal website (for M3 deactivated owner share check) and a team website (for M4 view-only check).
	personalSite, err := h.svc.CreateWebsite(context.Background(), ownerP, "Personal Site", "personal-sec.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite(personal): %v", err)
	}
	seedWebAnalytics(t, st, personalSite.ID)

	viewerTeams, err := h.svc.ListMyTeams(context.Background(), func() domain.Principal {
		p, _ := h.svc.AuthenticateSession(context.Background(), viewer.RawSessionToken)
		return p
	}())
	if err != nil || len(viewerTeams) != 1 {
		t.Fatalf("ListMyTeams(viewer) = (%d, %v), want 1 OIDC team", len(viewerTeams), err)
	}
	teamID := viewerTeams[0].Team.ID
	teamSite, err := h.svc.CreateWebsite(context.Background(), adminP, "Team Site", "team-sec.example.com", &teamID)
	if err != nil {
		t.Fatalf("CreateWebsite(team): %v", err)
	}

	// M2: Submitting POST /websites/{id}/shares with ZERO sections hides KPI grid, range selector, events summary, and realtime pulse.
	sharesPath := "/websites/" + personalSite.ID.String() + "/shares"
	zeroSecShare := doReq(t, h.mux, http.MethodPost, sharesPath, owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
		"name":  {"Zero Sections Share"},
		"slug":  {"zero-sec-pub"},
	})
	if zeroSecShare.Code != http.StatusSeeOther {
		t.Fatalf("POST %s zero sections = %d, want 303", sharesPath, zeroSecShare.Code)
	}

	zeroPub := doReq(t, h.mux, http.MethodGet, "/share/zero-sec-pub", "", nil)
	if zeroPub.Code != http.StatusOK {
		t.Fatalf("GET /share/zero-sec-pub = %d, want 200", zeroPub.Code)
	}
	zeroHTML := zeroPub.Body.String()
	assertPhase6HTMLSafety(t, "/share/zero-sec-pub", zeroHTML)
	for _, hidden := range []string{
		`class="kpi-grid"`,
		`class="range-group"`,
		`id="publicEventsHeading"`,
		`signup_started`,
		`class="pulse-indicator"`,
	} {
		if strings.Contains(zeroHTML, hidden) {
			t.Fatalf("zero-section public share unexpectedly rendered %q", hidden)
		}
	}

	// M5 / S5 / S21: Public share headers, meta robots, zero Set-Cookie, and burst > 120 rate limiting on dedicated IP.
	if got := zeroPub.Header().Get("X-Robots-Tag"); got != "noindex, nofollow" {
		t.Fatalf("X-Robots-Tag = %q, want %q", got, "noindex, nofollow")
	}
	if !strings.Contains(zeroHTML, `<meta name="robots" content="noindex, nofollow">`) {
		t.Fatalf("public share missing <meta name=\"robots\" content=\"noindex, nofollow\">")
	}
	if cookies := zeroPub.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("public share set %d cookies, want 0", len(cookies))
	}
	if rawCookies := zeroPub.Header().Values("Set-Cookie"); len(rawCookies) != 0 {
		t.Fatalf("public share emitted Set-Cookie headers: %v", rawCookies)
	}

	const rateTestIP = "198.51.100.88:1234"
	for i := 0; i < 120; i++ {
		req := httptest.NewRequest(http.MethodGet, "/share/zero-sec-pub", nil)
		req.RemoteAddr = rateTestIP
		rr := httptest.NewRecorder()
		h.mux.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("burst request #%d from %s = %d, want 200", i+1, rateTestIP, rr.Code)
		}
	}
	limitedReq := httptest.NewRequest(http.MethodGet, "/share/zero-sec-pub", nil)
	limitedReq.RemoteAddr = rateTestIP
	limitedRR := httptest.NewRecorder()
	h.mux.ServeHTTP(limitedRR, limitedReq)
	if limitedRR.Code != http.StatusTooManyRequests {
		t.Fatalf("burst request #121 from %s = %d, want 429", rateTestIP, limitedRR.Code)
	}
	if ra := limitedRR.Header().Get("Retry-After"); ra != "60" {
		t.Fatalf("429 Retry-After = %q, want %q", ra, "60")
	}
	if xrt := limitedRR.Header().Get("X-Robots-Tag"); xrt != "noindex, nofollow" {
		t.Fatalf("429 X-Robots-Tag = %q, want %q", xrt, "noindex, nofollow")
	}

	// M3: Deactivated personal owner -> GET /share/{slug} returns 404.
	deactOwner := h.loginUser(t, "sub-p6-sec-do", "secdeact", "secdo@example.com", "Sec Deact", []string{"fathom-users"})
	deactOwnerP, err := h.svc.AuthenticateSession(context.Background(), deactOwner.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession(deactOwner): %v", err)
	}
	deactSite, err := h.svc.CreateWebsite(context.Background(), deactOwnerP, "Deact Site", "deact-sec.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite(deact): %v", err)
	}
	if _, err := h.svc.CreateShare(context.Background(), deactOwnerP, domain.ShareEntityWebsite, deactSite.ID, "Deact Share", "deact-sec-pub", domain.ShareParameters{}); err != nil {
		t.Fatalf("CreateShare(deact): %v", err)
	}
	if _, err := h.svc.SetUserActive(context.Background(), adminP, deactOwner.User.ID, false); err != nil {
		t.Fatalf("SetUserActive(false): %v", err)
	}
	deactRR := doReq(t, h.mux, http.MethodGet, "/share/deact-sec-pub", "", nil)
	if deactRR.Code != http.StatusNotFound {
		t.Fatalf("GET /share/deact-sec-pub for deactivated owner = %d, want 404", deactRR.Code)
	}
	if _, err := h.svc.SetUserActive(context.Background(), adminP, deactOwner.User.ID, true); err != nil {
		t.Fatalf("SetUserActive(true): %v", err)
	}
	reactRR := doReq(t, h.mux, http.MethodGet, "/share/deact-sec-pub", "", nil)
	if reactRR.Code != http.StatusOK {
		t.Fatalf("GET /share/deact-sec-pub after reactivating owner = %d, want 200", reactRR.Code)
	}

	// M4 / S2: view-only user gets 403 on /dashboard, /links, /pixels, /boards, and /websites/{id}/shares POST.
	for _, tc := range []struct {
		path string
		form url.Values
	}{
		{
			path: "/dashboard",
			form: url.Values{
				"_csrf":  {viewer.Session.CSRFToken},
				"name":   {"Viewer Home"},
				"layout": {`{"rows":[]}`},
			},
		},
		{
			path: "/links",
			form: url.Values{
				"_csrf": {viewer.Session.CSRFToken},
				"name":  {"Viewer Link"},
				"url":   {"https://example.com"},
			},
		},
		{
			path: "/pixels",
			form: url.Values{
				"_csrf": {viewer.Session.CSRFToken},
				"name":  {"Viewer Pixel"},
			},
		},
		{
			path: "/boards",
			form: url.Values{
				"_csrf": {viewer.Session.CSRFToken},
				"name":  {"Viewer Board"},
				"type":  {"mixed"},
			},
		},
		{
			path: "/websites/" + teamSite.ID.String() + "/shares",
			form: url.Values{
				"_csrf": {viewer.Session.CSRFToken},
				"name":  {"Viewer Share"},
			},
		},
	} {
		rr := doReq(t, h.mux, http.MethodPost, tc.path, viewer.RawSessionToken, tc.form)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("view-only POST %s = %d, want 403", tc.path, rr.Code)
		}
	}

	// M6: Invalid submissions on /links, /pixels, /boards, /websites/{id}/shares render accessible field errors.
	for _, tc := range []struct {
		path          string
		form          url.Values
		wantDescribed string
	}{
		{
			path: "/links",
			form: url.Values{
				"_csrf": {owner.Session.CSRFToken},
				"name":  {"Invalid URL Link"},
				"url":   {"javascript:alert(1)"},
			},
			wantDescribed: `aria-describedby="link-url-error"`,
		},
		{
			path: "/pixels",
			form: url.Values{
				"_csrf": {owner.Session.CSRFToken},
				"name":  {""},
			},
			wantDescribed: `aria-describedby="pixel-name-error"`,
		},
		{
			path: "/boards",
			form: url.Values{
				"_csrf": {owner.Session.CSRFToken},
				"name":  {"Bad Board"},
				"type":  {"bogus-type"},
			},
			wantDescribed: `aria-describedby="board-type-error"`,
		},
		{
			path: sharesPath,
			form: url.Values{
				"_csrf": {owner.Session.CSRFToken},
				"name":  {"Bad Share"},
				"theme": {"neon"},
			},
			wantDescribed: `aria-describedby="website-share-theme-error"`,
		},
	} {
		rr := doReq(t, h.mux, http.MethodPost, tc.path, owner.RawSessionToken, tc.form)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("invalid POST %s = %d, want 400", tc.path, rr.Code)
		}
		body := rr.Body.String()
		assertPhase6HTMLSafety(t, tc.path, body)
		for _, want := range []string{
			`aria-invalid="true"`,
			tc.wantDescribed,
			`class="field-error" role="alert"`,
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("invalid POST %s missing %q", tc.path, want)
			}
		}
	}

	// S6: Web POST body > 64 KiB returns 413; /dashboard POST with layout > 64 KiB returns 400.
	oversizedBody := doReq(t, h.mux, http.MethodPost, "/links", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
		"name":  {strings.Repeat("x", (64<<10)+256)},
		"url":   {"https://example.com"},
	})
	if oversizedBody.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized POST /links = %d, want 413", oversizedBody.Code)
	}

	oversizedLayoutURL := "/dashboard?layout=" + url.QueryEscape(strings.Repeat("a", (64<<10)+1))
	oversizedLayoutRR := doReq(t, h.mux, http.MethodPost, oversizedLayoutURL, owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
		"name":  {"Oversized Layout"},
	})
	if oversizedLayoutRR.Code != http.StatusBadRequest {
		t.Fatalf("POST /dashboard with layout > 64 KiB = %d, want 400", oversizedLayoutRR.Code)
	}
	if !strings.Contains(oversizedLayoutRR.Body.String(), `aria-describedby="dashboard-layout-error"`) {
		t.Fatalf("POST /dashboard oversized layout missing layout field error")
	}
}

func TestPhase6AccessibilityAndI18nInvariants(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p6-a11y-o", "a11yowner", "a11y@example.com", "A11y Owner", []string{"fathom-users"})
	member := h.loginUser(t, "sub-p6-a11y-m", "a11ymember", "a11ym@example.com", "A11y Member", []string{"fathom-users"})

	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	team, err := h.svc.CreateTeam(context.Background(), ownerP, "A11y Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := h.svc.AddTeamMember(context.Background(), ownerP, team.ID, member.User.ID, domain.TeamRoleMember); err != nil {
		t.Fatalf("AddTeamMember: %v", err)
	}

	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "A11y Site", "a11y.example.com", &team.ID)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seedWebAnalytics(t, st, site.ID)

	link, err := h.svc.CreateLink(context.Background(), ownerP, "A11y Link", "https://a11y.example.com/go", "a11y-go", &team.ID)
	if err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	pixel, err := h.svc.CreatePixel(context.Background(), ownerP, "A11y Pixel", "a11y-px", &team.ID)
	if err != nil {
		t.Fatalf("CreatePixel: %v", err)
	}
	board, err := h.svc.CreateBoard(context.Background(), ownerP, domain.BoardTypeMixed, "A11y Board", "Board desc", domain.BoardParameters{
		Rows: []domain.BoardRow{{
			ID: "r1",
			Columns: []domain.BoardColumn{{
				ID:   "c1",
				Size: 6,
				Component: &domain.BoardComponent{
					Type:       "stats",
					EntityType: "website",
					EntityID:   &site.ID,
					WebsiteID:  &site.ID,
					Title:      "Site Widget",
				},
			}},
		}},
	}, &team.ID)
	if err != nil {
		t.Fatalf("CreateBoard: %v", err)
	}

	now := time.Now().UTC()
	if err := h.svc.RecordLinkEvent(context.Background(), domain.EntityHitEnvelope{
		EventID:        uuid.New(),
		EntityID:       link.ID,
		SessionID:      uuid.New(),
		VisitID:        uuid.New(),
		CreatedAt:      now.Add(-time.Hour),
		ReferrerDomain: "lobste.rs",
		Country:        "US",
		Browser:        "Firefox",
	}); err != nil {
		t.Fatalf("RecordLinkEvent: %v", err)
	}
	if err := h.svc.RecordPixelEvent(context.Background(), domain.EntityHitEnvelope{
		EventID:        uuid.New(),
		EntityID:       pixel.ID,
		SessionID:      uuid.New(),
		VisitID:        uuid.New(),
		CreatedAt:      now.Add(-time.Hour),
		ReferrerDomain: "mail.example.com",
		Country:        "JP",
		Browser:        "Safari",
	}); err != nil {
		t.Fatalf("RecordPixelEvent: %v", err)
	}

	allowT := true
	if _, err := h.svc.CreateShare(context.Background(), ownerP, domain.ShareEntityWebsite, site.ID, "Public A11y Site", "a11y-site-pub", domain.ShareParameters{
		AllowFilter: &allowT,
		Sections:    map[string]bool{"overview": true, "events": true, "realtime": true},
	}); err != nil {
		t.Fatalf("CreateShare(website): %v", err)
	}
	if _, err := h.svc.CreateShare(context.Background(), ownerP, domain.ShareEntityLink, link.ID, "Public A11y Link", "a11y-link-pub", domain.ShareParameters{AllowFilter: &allowT}); err != nil {
		t.Fatalf("CreateShare(link): %v", err)
	}
	if _, err := h.svc.CreateShare(context.Background(), ownerP, domain.ShareEntityPixel, pixel.ID, "Public A11y Pixel", "a11y-pixel-pub", domain.ShareParameters{AllowFilter: &allowT}); err != nil {
		t.Fatalf("CreateShare(pixel): %v", err)
	}
	if _, err := h.svc.CreateShare(context.Background(), ownerP, domain.ShareEntityBoard, board.ID, "Public A11y Board", "a11y-board-pub", domain.ShareParameters{AllowFilter: &allowT}); err != nil {
		t.Fatalf("CreateShare(board): %v", err)
	}

	// S12: Skip link href="#main" and id="main" in authenticated and public share shells.
	for _, tc := range []struct {
		path  string
		token string
	}{
		{"/dashboard", owner.RawSessionToken},
		{"/share/a11y-site-pub", ""},
	} {
		rr := doReq(t, h.mux, http.MethodGet, tc.path, tc.token, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", tc.path, rr.Code)
		}
		body := rr.Body.String()
		if !strings.Contains(body, `class="skip-link" href="#main"`) || !strings.Contains(body, `<main id="main"`) {
			t.Fatalf("GET %s missing skip link or #main landmark", tc.path)
		}
	}

	// S13: BuildTrajectorySVG / detail page trajectory SVG uses role="img" and NOT role="button" on .chart-hit.
	for _, path := range []string{"/links/" + link.ID.String() + "?range=7d", "/pixels/" + pixel.ID.String() + "?range=7d", "/share/a11y-site-pub?range=7d"} {
		tok := owner.RawSessionToken
		if strings.HasPrefix(path, "/share/") {
			tok = ""
		}
		rr := doReq(t, h.mux, http.MethodGet, path, tok, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, rr.Code)
		}
		body := rr.Body.String()
		if !strings.Contains(body, `class="chart-svg"`) || !strings.Contains(body, `role="img"`) {
			t.Fatalf("GET %s missing chart-svg with role=\"img\"", path)
		}
		if strings.Contains(body, `role="button"`) {
			t.Fatalf("GET %s unexpectedly rendered role=\"button\" on chart elements", path)
		}
	}

	// S14: Public share locale links have lang="..." and hreflang="...".
	pubSite := doReq(t, h.mux, http.MethodGet, "/share/a11y-site-pub?range=7d", "", nil)
	if pubSite.Code != http.StatusOK {
		t.Fatalf("GET /share/a11y-site-pub = %d", pubSite.Code)
	}
	pubHTML := pubSite.Body.String()
	for _, code := range []string{"en-US", "ja-JP", "he-IL"} {
		wantAttrs := `lang="` + code + `" hreflang="` + code + `"`
		if !strings.Contains(pubHTML, wantAttrs) {
			t.Fatalf("public share missing locale attributes %q", wantAttrs)
		}
	}

	// S15: Role labels are localized in ja-JP / he-IL (not hardcoded "Owner"/"Member"/"Team Owner").
	personalSite, err := h.svc.CreateWebsite(context.Background(), ownerP, "Personal A11y Site", "personal-a11y.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite(personal): %v", err)
	}
	for _, locCheck := range []struct {
		lang     string
		token    string
		siteID   uuid.UUID
		wantRole string
	}{
		{"ja-JP", member.RawSessionToken, site.ID, "メンバー"},
		{"he-IL", member.RawSessionToken, site.ID, "חבר"},
		{"ja-JP", owner.RawSessionToken, site.ID, "チーム所有者"},
		{"he-IL", owner.RawSessionToken, site.ID, "בעלי הצוות"},
		{"ja-JP", owner.RawSessionToken, personalSite.ID, "所有者"},
		{"he-IL", owner.RawSessionToken, personalSite.ID, "בעלים"},
	} {
		rr := doReq(t, h.mux, http.MethodGet, "/websites/"+locCheck.siteID.String()+"/shares?lang="+locCheck.lang, locCheck.token, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET website shares ?lang=%s = %d", locCheck.lang, rr.Code)
		}
		body := rr.Body.String()
		if !strings.Contains(body, locCheck.wantRole) {
			t.Fatalf("GET website shares ?lang=%s missing localized role %q", locCheck.lang, locCheck.wantRole)
		}
		for _, englishRole := range []string{">Owner<", ">Member<", ">Team Owner<", ": Owner<", ": Member<", ": Team Owner<"} {
			if strings.Contains(body, englishRole) {
				t.Fatalf("GET website shares ?lang=%s leaked English role label %q", locCheck.lang, englishRole)
			}
		}
	}

	// S16: No hardcoded English placeholders in rendered forms for non-English locales.
	englishPlaceholders := []string{
		`placeholder="Product Launch"`,
		`placeholder="Newsletter Opens"`,
		`placeholder="Executive Overview"`,
		`placeholder="Cross-channel performance"`,
		`placeholder="Public Traffic Overview"`,
		`placeholder="Public Campaign Report"`,
		`placeholder="Newsletter Metrics"`,
		`placeholder="Shared Executive Board"`,
	}
	for _, path := range []string{
		"/links",
		"/pixels",
		"/boards",
		"/websites/" + site.ID.String() + "/shares",
		"/links/" + link.ID.String(),
		"/pixels/" + pixel.ID.String(),
		"/boards/" + board.ID.String(),
	} {
		for _, lang := range []string{"ja-JP", "he-IL"} {
			rr := doReq(t, h.mux, http.MethodGet, path+"?lang="+lang, owner.RawSessionToken, nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("GET %s?lang=%s = %d", path, lang, rr.Code)
			}
			body := rr.Body.String()
			for _, bad := range englishPlaceholders {
				if strings.Contains(body, bad) {
					t.Fatalf("GET %s?lang=%s contained hardcoded English placeholder %s", path, lang, bad)
				}
			}
		}
	}

	// S17: /dashboard?notice=saved shows dashboard.layoutSaved ("Dashboard layout saved.") instead of "Save Layout".
	dashSaved := doReq(t, h.mux, http.MethodGet, "/dashboard?notice=saved", owner.RawSessionToken, nil)
	if dashSaved.Code != http.StatusOK {
		t.Fatalf("GET /dashboard?notice=saved = %d", dashSaved.Code)
	}
	dashSavedHTML := dashSaved.Body.String()
	if !strings.Contains(dashSavedHTML, `<div class="alert alert-success" role="status">Dashboard layout saved.</div>`) {
		t.Fatalf("GET /dashboard?notice=saved missing \"Dashboard layout saved.\" flash banner")
	}
	if strings.Contains(dashSavedHTML, `role="status">Save Layout<`) {
		t.Fatalf("GET /dashboard?notice=saved leaked \"Save Layout\" into flash banner")
	}

	// S18: Share tables have aria-labelledby and <th scope="col">.
	for _, tc := range []struct {
		path      string
		token     string
		wantLabel string
	}{
		{"/websites/" + site.ID.String() + "/shares", owner.RawSessionToken, `aria-labelledby="websiteSharesListHeading"`},
		{"/links/" + link.ID.String(), owner.RawSessionToken, `aria-labelledby="linkSharesHeading"`},
		{"/pixels/" + pixel.ID.String(), owner.RawSessionToken, `aria-labelledby="pixelSharesHeading"`},
		{"/boards/" + board.ID.String(), owner.RawSessionToken, `aria-labelledby="boardSharesHeading"`},
		{"/share/a11y-site-pub", "", `aria-labelledby="publicSiteMetricHeading-0"`},
		{"/share/a11y-site-pub", "", `aria-labelledby="publicEventsHeading"`},
		{"/share/a11y-link-pub", "", `aria-labelledby="publicEntityMetricHeading-0"`},
	} {
		rr := doReq(t, h.mux, http.MethodGet, tc.path, tc.token, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", tc.path, rr.Code)
		}
		body := rr.Body.String()
		if !strings.Contains(body, tc.wantLabel) || !strings.Contains(body, `<th scope="col"`) {
			t.Fatalf("GET %s missing %q or <th scope=\"col\"", tc.path, tc.wantLabel)
		}
	}

	// S19 & S20: Range links on detail/share pages use aria-current="page" (no aria-pressed), and website_shares nav tabs do NOT have role="tablist".
	for _, tc := range []struct {
		path  string
		token string
	}{
		{"/links/" + link.ID.String() + "?range=7d", owner.RawSessionToken},
		{"/pixels/" + pixel.ID.String() + "?range=7d", owner.RawSessionToken},
		{"/boards/" + board.ID.String() + "?range=7d", owner.RawSessionToken},
		{"/share/a11y-site-pub?range=7d", ""},
	} {
		rr := doReq(t, h.mux, http.MethodGet, tc.path, tc.token, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", tc.path, rr.Code)
		}
		body := rr.Body.String()
		if !strings.Contains(body, `class="range-btn" aria-current="page"`) {
			t.Fatalf("GET %s range-btn missing aria-current=\"page\"", tc.path)
		}
		if strings.Contains(body, `aria-pressed`) {
			t.Fatalf("GET %s range-btn unexpectedly used aria-pressed", tc.path)
		}
	}

	wsSharesRR := doReq(t, h.mux, http.MethodGet, "/websites/"+site.ID.String()+"/shares", owner.RawSessionToken, nil)
	if wsSharesRR.Code != http.StatusOK {
		t.Fatalf("GET website shares = %d", wsSharesRR.Code)
	}
	if strings.Contains(wsSharesRR.Body.String(), `role="tablist"`) {
		t.Fatalf("website_shares nav tabs unexpectedly rendered role=\"tablist\"")
	}
}
