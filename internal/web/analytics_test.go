package web_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/crueber/fathom/internal/web"
	"github.com/google/uuid"
)

func newAnalyticsHarness(t *testing.T) (*testHarness, *service.MemStore) {
	t.Helper()
	st := service.NewMemStore()
	cfg := config.Config{
		Addr:          ":8080",
		BaseURL:       "http://localhost:8080",
		AppSecret:     "0123456789abcdef0123456789abcdef",
		SessionHours:  24,
		DefaultLocale: "en-US",
		OIDC: config.OIDCConfig{
			Issuer:        "https://idp.example.com",
			ClientID:      "fathom-web",
			ClientSecret:  "secret",
			Scopes:        "openid profile email groups",
			GroupsClaim:   "groups",
			EmailClaim:    "email",
			NameClaim:     "name",
			UsernameClaim: "preferred_username",
			AdminGroup:    "fathom-admins",
			UserGroup:     "fathom-users",
			ViewerGroup:   "fathom-viewers",
			TeamPrefix:    "fathom-team-",
			AutoProvision: true,
			FromEnv:       map[string]bool{"issuer": true},
		},
	}
	svc := service.New(st, cfg)
	mux := http.NewServeMux()
	web.Register(mux, web.Deps{
		Service:   svc,
		Config:    cfg,
		OIDCReady: func(context.Context) bool { return true },
		Auth: func(r *http.Request) (domain.Principal, bool) {
			c, err := r.Cookie("fathom_session")
			if err != nil || c.Value == "" {
				return domain.Principal{}, false
			}
			p, err := svc.AuthenticateSession(r.Context(), c.Value)
			if err != nil {
				return domain.Principal{}, false
			}
			return p, true
		},
		CheckCSRF: func(r *http.Request, p domain.Principal) bool {
			_ = r.ParseForm()
			tok := r.FormValue("_csrf")
			return p.CSRFToken != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(p.CSRFToken)) == 1
		},
	})
	mux.HandleFunc("/", web.NotFoundHandler)
	return &testHarness{svc: svc, cfg: cfg, mux: mux}, st
}

func seedWebAnalytics(t *testing.T, st *service.MemStore, siteID uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()

	sUS := uuid.New()
	sJP := uuid.New()
	vUS := uuid.New()
	vJP := uuid.New()

	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID:        uuid.New(),
			WebsiteID:      siteID,
			SessionID:      sUS,
			VisitID:        vUS,
			EventType:      1,
			URLPath:        "/pricing",
			Hostname:       "obs.example.com",
			ReferrerDomain: "google.com",
			Browser:        "Chrome",
			OS:             "macOS",
			Device:         "desktop",
			Country:        "US",
			Language:       "en-US",
			Screen:         "1920x1080",
			CreatedAt:      now.Add(-20 * time.Minute),
		},
		{
			EventID:        uuid.New(),
			WebsiteID:      siteID,
			SessionID:      sUS,
			VisitID:        vUS,
			EventType:      2,
			EventName:      "signup_started",
			URLPath:        "/signup",
			Hostname:       "obs.example.com",
			ReferrerDomain: "google.com",
			Browser:        "Chrome",
			OS:             "macOS",
			Device:         "desktop",
			Country:        "US",
			Language:       "en-US",
			Screen:         "1920x1080",
			CreatedAt:      now.Add(-15 * time.Minute),
		},
		{
			EventID:   uuid.New(),
			WebsiteID: siteID,
			SessionID: sJP,
			VisitID:   vJP,
			EventType: 1,
			URLPath:   "/",
			Hostname:  "obs.example.com",
			Browser:   "Safari",
			OS:        "iOS",
			Device:    "mobile",
			Country:   "JP",
			Language:  "ja-JP",
			Screen:    "390x844",
			CreatedAt: now.Add(-2 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}
}

func assertNoInlineScriptsOrHandlers(t *testing.T, html string) {
	t.Helper()
	// Allow <script src="/static/app.js" defer></script> and <script type="application/json" ...>
	scriptRe := regexp.MustCompile(`(?is)<script([^>]*)>`)
	for _, m := range scriptRe.FindAllStringSubmatch(html, -1) {
		attrs := m[1]
		if strings.Contains(attrs, `src="/static/`) || strings.Contains(attrs, `type="application/json"`) {
			continue
		}
		t.Fatalf("unexpected inline or external <script%s> in HTML", attrs)
	}
	if regexp.MustCompile(`(?i)\son(?:click|mouseover|mouseenter|load|change|submit)=`).MatchString(html) {
		t.Fatalf("HTML must not contain inline on* event handler attributes")
	}
}

func TestPhase3OverviewMapBreakdownAndExport(t *testing.T) {
	h, st := newAnalyticsHarness(t)

	owner := h.loginUser(t, "sub-p3-owner", "p3owner", "p3owner@example.com", "P3 Owner", []string{"fathom-users"})
	outsider := h.loginUser(t, "sub-p3-out", "p3out", "p3out@example.com", "Outsider", []string{"fathom-users"})

	ownerP, err := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Observatory", "obs.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seedWebAnalytics(t, st, site.ID)

	// Overview renders KPIs, trajectory SVG, world map SVG, and breakdown table.
	ovRR := doReq(t, h.mux, http.MethodGet, "/websites/"+site.ID.String()+"?range=7d&compare=yoy&tab=pages", owner.RawSessionToken, nil)
	if ovRR.Code != http.StatusOK {
		t.Fatalf("GET overview status = %d, want 200", ovRR.Code)
	}
	ovHTML := ovRR.Body.String()
	assertNoInlineScriptsOrHandlers(t, ovHTML)
	for _, want := range []string{
		`id="trajectoryStage"`,
		`id="astralGoldArea"`,
		`id="trajectoryData"`,
		`id="worldMapStage"`,
		`data-country="US"`,
		`data-country="JP"`,
		`/pricing`,
		`Export ZIP`,
		`/websites/` + site.ID.String() + `/realtime`,
		`/websites/` + site.ID.String() + `/segments`,
		`/websites/` + site.ID.String() + `/annotations`,
		`/websites/` + site.ID.String() + `/settings`,
	} {
		if !strings.Contains(ovHTML, want) {
			t.Fatalf("overview HTML missing %q", want)
		}
	}

	// Channels and countries breakdown tabs render localized labels.
	chRR := doReq(t, h.mux, http.MethodGet, "/websites/"+site.ID.String()+"?tab=channels", owner.RawSessionToken, nil)
	if chRR.Code != http.StatusOK || !strings.Contains(chRR.Body.String(), "Organic Search") {
		t.Fatalf("channels tab failed: code=%d", chRR.Code)
	}
	ctryRR := doReq(t, h.mux, http.MethodGet, "/websites/"+site.ID.String()+"?tab=countries&filter=country:eq:US", owner.RawSessionToken, nil)
	if ctryRR.Code != http.StatusOK || !strings.Contains(ctryRR.Body.String(), "United States") {
		t.Fatalf("countries tab with filter failed: code=%d", ctryRR.Code)
	}

	// RTL he-IL renders dir="rtl" with <bdi dir="ltr"> isolation.
	heRR := doReq(t, h.mux, http.MethodGet, "/websites/"+site.ID.String()+"?lang=he-IL", owner.RawSessionToken, nil)
	if heRR.Code != http.StatusOK || !strings.Contains(heRR.Body.String(), `<html lang="he-IL" dir="rtl"`) {
		t.Fatalf("he-IL overview did not render RTL")
	}
	if !strings.Contains(heRR.Body.String(), `<bdi dir="ltr">obs.example.com</bdi>`) {
		t.Fatalf("he-IL overview missing <bdi dir=\"ltr\"> domain isolation")
	}

	// Export ZIP returns valid ZIP containing summary.csv and pages.csv.
	expRR := doReq(t, h.mux, http.MethodGet, "/websites/"+site.ID.String()+"/export?range=30d", owner.RawSessionToken, nil)
	if expRR.Code != http.StatusOK {
		t.Fatalf("GET export status = %d, want 200", expRR.Code)
	}
	if ct := expRR.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("export Content-Type = %q, want application/zip", ct)
	}
	zr, err := zip.NewReader(bytes.NewReader(expRR.Body.Bytes()), int64(expRR.Body.Len()))
	if err != nil {
		t.Fatalf("open export zip: %v", err)
	}
	files := make(map[string]bool)
	for _, f := range zr.File {
		files[f.Name] = true
	}
	for _, wantFile := range []string{"summary.csv", "timeseries.csv", "pages.csv", "countries.csv"} {
		if !files[wantFile] {
			t.Fatalf("export zip missing %s (got %v)", wantFile, files)
		}
	}

	// Outsider cannot view overview or export.
	outRR := doReq(t, h.mux, http.MethodGet, "/websites/"+site.ID.String(), outsider.RawSessionToken, nil)
	if outRR.Code != http.StatusNotFound {
		t.Fatalf("outsider GET overview = %d, want 404", outRR.Code)
	}
}

func TestPhase3RealtimeSegmentsAnnotationsAndSettings(t *testing.T) {
	h, st := newAnalyticsHarness(t)

	// Bootstrap admin first so subsequent users keep standard/viewer roles.
	_ = h.loginUser(t, "sub-boot-admin", "bootadmin", "boot@example.com", "Boot", []string{"fathom-admins"})
	owner := h.loginUser(t, "sub-rt-owner", "rtowner", "rtowner@example.com", "Owner", []string{"fathom-users"})
	viewer := h.loginUser(t, "sub-rt-viewer", "rtviewer", "rtviewer@example.com", "Viewer", []string{"fathom-viewers"})

	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	team, err := h.svc.CreateTeam(context.Background(), ownerP, "Realtime Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	viewerP, _ := h.svc.AuthenticateSession(context.Background(), viewer.RawSessionToken)
	if _, err := h.svc.JoinTeamByAccessCode(context.Background(), viewerP, team.AccessCode); err != nil {
		t.Fatalf("viewer JoinTeamByAccessCode: %v", err)
	}
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "RT Site", "rt.example.com", &team.ID)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seedWebAnalytics(t, st, site.ID)
	basePath := "/websites/" + site.ID.String()

	// 1. Realtime HTML + JSON polling
	rtRR := doReq(t, h.mux, http.MethodGet, basePath+"/realtime", owner.RawSessionToken, nil)
	if rtRR.Code != http.StatusOK {
		t.Fatalf("GET realtime status = %d, want 200", rtRR.Code)
	}
	rtHTML := rtRR.Body.String()
	assertNoInlineScriptsOrHandlers(t, rtHTML)
	if !strings.Contains(rtHTML, `id="realtimeRoot"`) || !strings.Contains(rtHTML, `id="sparklineStage"`) || !strings.Contains(rtHTML, `/pricing`) {
		t.Fatalf("realtime HTML missing expected elements")
	}

	rtJSONRR := doReq(t, h.mux, http.MethodGet, basePath+"/realtime?format=json", owner.RawSessionToken, nil)
	if rtJSONRR.Code != http.StatusOK {
		t.Fatalf("GET realtime JSON status = %d, want 200", rtJSONRR.Code)
	}
	var rtPayload struct {
		Active   int64 `json:"active"`
		TopPages []struct {
			Label string `json:"label"`
			Count int64  `json:"count"`
		} `json:"topPages"`
		Feed []struct {
			Path string `json:"path"`
		} `json:"feed"`
	}
	if err := json.Unmarshal(rtJSONRR.Body.Bytes(), &rtPayload); err != nil {
		t.Fatalf("decode realtime JSON: %v", err)
	}
	if rtPayload.Active < 1 || len(rtPayload.TopPages) == 0 || len(rtPayload.Feed) == 0 {
		t.Fatalf("unexpected empty realtime JSON payload: %+v", rtPayload)
	}

	// 2. Segments & Cohorts CRUD + CSRF + view-only denial
	noCSRFRR := doReq(t, h.mux, http.MethodPost, basePath+"/segments", owner.RawSessionToken, url.Values{
		"kind":     {"segment"},
		"name":     {"US Visitors"},
		"field":    {"country"},
		"operator": {"eq"},
		"value":    {"US"},
	})
	if noCSRFRR.Code != http.StatusForbidden {
		t.Fatalf("POST segments without CSRF = %d, want 403", noCSRFRR.Code)
	}

	segCreate := doReq(t, h.mux, http.MethodPost, basePath+"/segments", owner.RawSessionToken, url.Values{
		"_csrf":    {owner.Session.CSRFToken},
		"kind":     {"segment"},
		"name":     {"US Desktop"},
		"match":    {"all"},
		"field":    {"country"},
		"operator": {"eq"},
		"value":    {"US"},
	})
	if segCreate.Code != http.StatusSeeOther || segCreate.Header().Get("Location") != basePath+"/segments?notice=created" {
		t.Fatalf("POST create segment = (%d, %q)", segCreate.Code, segCreate.Header().Get("Location"))
	}

	cohCreate := doReq(t, h.mux, http.MethodPost, basePath+"/segments", owner.RawSessionToken, url.Values{
		"_csrf":       {owner.Session.CSRFToken},
		"kind":        {"cohort"},
		"name":        {"Pricing Cohort"},
		"match":       {"all"},
		"field":       {"country"},
		"operator":    {"eq"},
		"value":       {"US"},
		"dateRange":   {"30d"},
		"actionType":  {"path"},
		"actionValue": {"/pricing"},
	})
	if cohCreate.Code != http.StatusSeeOther {
		t.Fatalf("POST create cohort = %d, want 303", cohCreate.Code)
	}

	segsPage := doReq(t, h.mux, http.MethodGet, basePath+"/segments", owner.RawSessionToken, nil)
	if segsPage.Code != http.StatusOK || !strings.Contains(segsPage.Body.String(), "US Desktop") || !strings.Contains(segsPage.Body.String(), "Pricing Cohort") {
		t.Fatalf("GET segments page missing created items")
	}
	assertNoInlineScriptsOrHandlers(t, segsPage.Body.String())

	segs, _, _ := h.svc.ListSegments(context.Background(), ownerP, site.ID, "", 1, 10)
	cohs, _, _ := h.svc.ListCohorts(context.Background(), ownerP, site.ID, "", 1, 10)
	if len(segs) != 1 || len(cohs) != 1 {
		t.Fatalf("expected 1 segment and 1 cohort, got %d, %d", len(segs), len(cohs))
	}

	// Applying segmentId on Overview renders segment chip
	ovSeg := doReq(t, h.mux, http.MethodGet, basePath+"?segmentId="+segs[0].ID.String(), owner.RawSessionToken, nil)
	if ovSeg.Code != http.StatusOK || !strings.Contains(ovSeg.Body.String(), "US Desktop") {
		t.Fatalf("overview with segmentId did not render segment chip")
	}

	// Viewer cannot create segments
	viewerSegPost := doReq(t, h.mux, http.MethodPost, basePath+"/segments", viewer.RawSessionToken, url.Values{
		"_csrf":    {viewer.Session.CSRFToken},
		"kind":     {"segment"},
		"name":     {"Blocked"},
		"field":    {"country"},
		"operator": {"eq"},
		"value":    {"US"},
	})
	if viewerSegPost.Code != http.StatusForbidden {
		t.Fatalf("viewer POST segments = %d, want 403", viewerSegPost.Code)
	}

	// Delete segment & cohort
	delSeg := doReq(t, h.mux, http.MethodPost, basePath+"/segments/"+segs[0].ID.String()+"/delete", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
	})
	if delSeg.Code != http.StatusSeeOther {
		t.Fatalf("POST delete segment = %d, want 303", delSeg.Code)
	}
	delCoh := doReq(t, h.mux, http.MethodPost, basePath+"/cohorts/"+cohs[0].ID.String()+"/delete", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
	})
	if delCoh.Code != http.StatusSeeOther {
		t.Fatalf("POST delete cohort = %d, want 303", delCoh.Code)
	}

	// 3. Annotations CRUD + Overview pin
	today := time.Now().UTC().Format("2006-01-02")
	annCreate := doReq(t, h.mux, http.MethodPost, basePath+"/annotations", owner.RawSessionToken, url.Values{
		"_csrf":       {owner.Session.CSRFToken},
		"date":        {today},
		"allDay":      {"true"},
		"title":       {"v3.5 Launch"},
		"description": {"Astral Observatory release"},
	})
	if annCreate.Code != http.StatusSeeOther || annCreate.Header().Get("Location") != basePath+"/annotations?notice=created" {
		t.Fatalf("POST create annotation = (%d, %q)", annCreate.Code, annCreate.Header().Get("Location"))
	}

	annPage := doReq(t, h.mux, http.MethodGet, basePath+"/annotations", owner.RawSessionToken, nil)
	if annPage.Code != http.StatusOK || !strings.Contains(annPage.Body.String(), "v3.5 Launch") {
		t.Fatalf("GET annotations page missing created annotation")
	}
	assertNoInlineScriptsOrHandlers(t, annPage.Body.String())

	// Overview SVG embeds annotation marker
	ovAnn := doReq(t, h.mux, http.MethodGet, basePath, owner.RawSessionToken, nil)
	if !strings.Contains(ovAnn.Body.String(), "v3.5 Launch") {
		t.Fatalf("overview trajectory missing annotation marker")
	}

	// Viewer cannot create annotations
	viewerAnn := doReq(t, h.mux, http.MethodPost, basePath+"/annotations", viewer.RawSessionToken, url.Values{
		"_csrf": {viewer.Session.CSRFToken},
		"date":  {today},
		"title": {"Blocked"},
	})
	if viewerAnn.Code != http.StatusForbidden {
		t.Fatalf("viewer POST annotation = %d, want 403", viewerAnn.Code)
	}

	anns, _, _ := h.svc.ListAnnotations(context.Background(), ownerP, site.ID, nil, nil, "", 1, 10)
	if len(anns) != 1 {
		t.Fatalf("expected 1 annotation, got %d", len(anns))
	}
	delAnn := doReq(t, h.mux, http.MethodPost, basePath+"/annotations/"+anns[0].ID.String()+"/delete", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
	})
	if delAnn.Code != http.StatusSeeOther {
		t.Fatalf("POST delete annotation = %d, want 303", delAnn.Code)
	}

	// 4. Settings page & redirect back to /settings
	setRR := doReq(t, h.mux, http.MethodGet, basePath+"/settings", owner.RawSessionToken, nil)
	if setRR.Code != http.StatusOK {
		t.Fatalf("GET settings status = %d, want 200", setRR.Code)
	}
	setHTML := setRR.Body.String()
	assertNoInlineScriptsOrHandlers(t, setHTML)
	if !strings.Contains(setHTML, `data-website-id="`+site.ID.String()+`"`) || !strings.Contains(setHTML, `action="`+basePath+`/update"`) {
		t.Fatalf("settings page missing snippet or update form")
	}

	updFromSettings := doReq(t, h.mux, http.MethodPost, basePath+"/update", owner.RawSessionToken, url.Values{
		"_csrf":    {owner.Session.CSRFToken},
		"redirect": {basePath + "/settings"},
		"name":     {"RT Site Updated"},
		"domain":   {"rt2.example.com"},
	})
	if updFromSettings.Code != http.StatusSeeOther || updFromSettings.Header().Get("Location") != basePath+"/settings?notice=updated" {
		t.Fatalf("POST update from settings = (%d, %q), want (303, %q)", updFromSettings.Code, updFromSettings.Header().Get("Location"), basePath+"/settings?notice=updated")
	}
}

func TestBuildTrajectorySVGZeroFillAndShorterCompare(t *testing.T) {
	// Empty series returns empty SVG + empty points payload.
	if svg, raw := web.BuildTrajectorySVG("en-US", domain.PageviewsSeries{}, nil, "visitors"); svg != "" || raw != `{"points":[]}` {
		t.Fatalf("empty series = (%q, %q), want empty", svg, raw)
	}

	// All-zero curr & prev preserves the empty-state card.
	zeroSeries := domain.PageviewsSeries{
		Sessions: []domain.SeriesPoint{
			{X: "2026-01-01", Y: 0},
			{X: "2026-01-02", Y: 0},
		},
		Compare: &domain.PageviewsSeries{
			Sessions: []domain.SeriesPoint{
				{X: "2025-12-30", Y: 0},
				{X: "2025-12-31", Y: 0},
			},
		},
	}
	if svg, raw := web.BuildTrajectorySVG("en-US", zeroSeries, nil, "visitors"); svg != "" || raw != `{"points":[]}` {
		t.Fatalf("all-zero series = (%q, %q), want empty", svg, raw)
	}

	// Multi-day zero-filled current series (5 buckets) with shorter compare series (3 buckets)
	// and a tiny negative delta (-0.01%) that must clamp to "0.0%" instead of "-0.0%".
	series := domain.PageviewsSeries{
		StartDate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		EndDate:   time.Date(2026, 1, 5, 23, 59, 59, 0, time.UTC),
		Sessions: []domain.SeriesPoint{
			{X: "2026-01-01", Y: 9999},
			{X: "2026-01-02", Y: 0},
			{X: "2026-01-03", Y: 200},
			{X: "2026-01-04", Y: 50},
			{X: "2026-01-05", Y: 10},
		},
		Compare: &domain.PageviewsSeries{
			Sessions: []domain.SeriesPoint{
				{X: "2025-12-27", Y: 10000},
				{X: "2025-12-28", Y: 0},
				{X: "2025-12-29", Y: 100},
			},
		},
	}

	svgHTML, rawJSON := web.BuildTrajectorySVG("en-US", series, nil, "visitors")
	svg := string(svgHTML)
	if svg == "" {
		t.Fatalf("expected non-empty trajectory SVG")
	}
	if strings.Contains(rawJSON, "-0.0%") {
		t.Fatalf("trajectory payload must not contain -0.0%%: %s", rawJSON)
	}

	var payload struct {
		Points []struct {
			Label   string `json:"label"`
			Curr    int64  `json:"curr"`
			Prev    int64  `json:"prev"`
			HasPrev bool   `json:"hasPrev"`
			Delta   string `json:"delta"`
			DeltaUp bool   `json:"deltaUp"`
		} `json:"points"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &payload); err != nil {
		t.Fatalf("unmarshal trajectory payload: %v", err)
	}
	if len(payload.Points) != 5 {
		t.Fatalf("len(Points) = %d, want 5", len(payload.Points))
	}

	if !payload.Points[0].HasPrev || payload.Points[0].Delta != "0.0%" || !payload.Points[0].DeltaUp {
		t.Fatalf("point 0 = %+v, want HasPrev=true Delta=0.0%% DeltaUp=true", payload.Points[0])
	}
	if !payload.Points[1].HasPrev || payload.Points[1].Curr != 0 || payload.Points[1].Prev != 0 || payload.Points[1].Delta != "0.0%" {
		t.Fatalf("point 1 = %+v, want zero-filled gap with HasPrev=true", payload.Points[1])
	}
	if !payload.Points[2].HasPrev || payload.Points[2].Delta != "+100.0%" {
		t.Fatalf("point 2 = %+v, want Delta=+100.0%%", payload.Points[2])
	}
	for _, idx := range []int{3, 4} {
		if payload.Points[idx].HasPrev || payload.Points[idx].Prev != 0 {
			t.Fatalf("point %d = %+v, want HasPrev=false Prev=0 beyond len(prev)", idx, payload.Points[idx])
		}
	}

	// Verify hit target x-positions and data-px/data-py zeroing beyond len(prev).
	wantCX := []string{"48.0", "187.0", "326.0", "465.0", "604.0"}
	for idx, cx := range wantCX {
		wantHit := `data-idx="` + string(rune('0'+idx)) + `" data-cx="` + cx + `"`
		if !strings.Contains(svg, wantHit) {
			t.Fatalf("SVG missing hit target %q", wantHit)
		}
		if idx >= 3 {
			zeroPrev := `data-idx="` + string(rune('0'+idx)) + `" data-cx="` + cx + `"`
			pos := strings.Index(svg, zeroPrev)
			snippet := svg[pos : pos+100]
			if !strings.Contains(snippet, `data-px="0.0" data-py="0.0"`) {
				t.Fatalf("hit target %d should have data-px=0.0 data-py=0.0, got %q", idx, snippet)
			}
		}
	}

	// Verify dashed comparison path stops at index 2 (x=326.0) and does not draw to x=465.0 or x=604.0.
	prevPathRe := regexp.MustCompile(`<path d="([^"]+)" fill="none" stroke="var\(--teal\)"`)
	m := prevPathRe.FindStringSubmatch(svg)
	if len(m) != 2 {
		t.Fatalf("expected dashed comparison path in SVG")
	}
	if strings.Contains(m[1], "465.0") || strings.Contains(m[1], "604.0") {
		t.Fatalf("comparison path must stop at len(prev)-1 (x=326.0), got d=%q", m[1])
	}
	if !strings.Contains(m[1], "326.0") {
		t.Fatalf("comparison path missing last valid bucket x=326.0: d=%q", m[1])
	}

	// Single-point comparison with multi-point current renders a circle instead of a zero-length path.
	singlePrev := domain.PageviewsSeries{
		Sessions: []domain.SeriesPoint{
			{X: "2026-01-01", Y: 10},
			{X: "2026-01-02", Y: 20},
		},
		Compare: &domain.PageviewsSeries{
			Sessions: []domain.SeriesPoint{
				{X: "2025-12-30", Y: 15},
			},
		},
	}
	singleSVG, _ := web.BuildTrajectorySVG("en-US", singlePrev, nil, "visitors")
	if !strings.Contains(string(singleSVG), `fill="var(--teal)" opacity="0.9"`) {
		t.Fatalf("expected single-point comparison circle when len(prev)==1 and len(curr)>1")
	}
}

func TestWorldMapTokensCountryFallbackAndDefaults(t *testing.T) {
	// Verify WorldMapSVG uses CSS token tiers instead of hardcoded rgba().
	mapSVG := string(web.BuildWorldMapSVG("en-US", map[string]int64{
		"US": 1000,
		"DE": 400,
		"NL": 100,
		"JP": 1,
	}, "US"))
	if strings.Contains(mapSVG, "rgba(") {
		t.Fatalf("WorldMapSVG must not contain hardcoded rgba() fills")
	}
	for _, tier := range []string{"var(--map-tier-1)", "var(--map-tier-2)", "var(--map-tier-3)", "var(--map-tier-4)"} {
		if !strings.Contains(mapSVG, tier) {
			t.Fatalf("WorldMapSVG missing token %s", tier)
		}
	}

	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-iso-owner", "isoowner", "iso@example.com", "ISO Owner", []string{"fathom-users"})
	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "ISO Site", "iso.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}

	// Seed an event with a country outside localizedCountryNames ("zz") plus localized "sg", title & utmMedium.
	now := time.Now().UTC()
	if err := st.IngestEvents(context.Background(), []store.EventEnvelope{
		{
			EventID:   uuid.New(),
			WebsiteID: site.ID,
			SessionID: uuid.New(),
			VisitID:   uuid.New(),
			EventType: 1,
			URLPath:   "/pricing",
			PageTitle: "Pricing",
			UTMMedium: "cpc",
			Country:   "sg",
			CreatedAt: now.Add(-5 * time.Minute),
		},
		{
			EventID:   uuid.New(),
			WebsiteID: site.ID,
			SessionID: uuid.New(),
			VisitID:   uuid.New(),
			EventType: 1,
			URLPath:   "/pricing",
			PageTitle: "Pricing",
			UTMMedium: "cpc",
			Country:   "zz",
			CreatedAt: now.Add(-4 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}

	basePath := "/websites/" + site.ID.String()

	// Countries tab localizes SG -> Singapore and falls back to uppercase ISO code ("ZZ").
	ctryRR := doReq(t, h.mux, http.MethodGet, basePath+"?tab=countries", owner.RawSessionToken, nil)
	if ctryRR.Code != http.StatusOK {
		t.Fatalf("GET countries tab = %d, want 200", ctryRR.Code)
	}
	if !strings.Contains(ctryRR.Body.String(), "Singapore") {
		t.Fatalf("countries breakdown missing localized SG -> Singapore")
	}
	if !strings.Contains(ctryRR.Body.String(), "ZZ") {
		t.Fatalf("countries breakdown missing uppercase ISO fallback ZZ")
	}
	if strings.Contains(ctryRR.Body.String(), `class="field-hint map-note"`) {
		t.Fatalf("overview world map card must not contain obsolete stylized silhouette map-note")
	}

	// Annotations GET defaults allDay checkbox to checked.
	annRR := doReq(t, h.mux, http.MethodGet, basePath+"/annotations", owner.RawSessionToken, nil)
	if annRR.Code != http.StatusOK {
		t.Fatalf("GET annotations = %d, want 200", annRR.Code)
	}
	if !strings.Contains(annRR.Body.String(), `<input type="checkbox" name="allDay" value="true" checked>`) {
		t.Fatalf("GET annotations allDay checkbox must be checked by default")
	}
}

func TestExpandedFilterFieldsAndOpsInOverviewAndSegments(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-flt-owner", "fltowner", "flt@example.com", "Filter Owner", []string{"fathom-users"})
	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Filter Site", "flt.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seedWebAnalytics(t, st, site.ID)
	basePath := "/websites/" + site.ID.String()

	ovRR := doReq(t, h.mux, http.MethodGet, basePath, owner.RawSessionToken, nil)
	if ovRR.Code != http.StatusOK {
		t.Fatalf("GET overview = %d, want 200", ovRR.Code)
	}
	ovHTML := ovRR.Body.String()

	// All 25 filterable dimensions and 10 operators are exposed in the filter popover.
	for _, field := range []string{
		"country", "region", "city", "path", "entry", "exit", "referrer",
		"domain", "hostname", "title", "query", "event", "eventType", "tag",
		"browser", "os", "device", "screen", "language",
		"utmSource", "utmMedium", "utmCampaign", "utmContent", "utmTerm", "distinctId",
	} {
		if !strings.Contains(ovHTML, `<option value="`+field+`"`) {
			t.Fatalf("overview filter fields missing %q", field)
		}
	}
	for _, op := range []string{"eq", "neq", "c", "dnc", "sw", "ew", "re", "nre", "s", "ns"} {
		if !strings.Contains(ovHTML, `<option value="`+op+`"`) {
			t.Fatalf("overview filter operators missing %q", op)
		}
	}

	// Overview accepts expanded fields and empty-value s/ns operators.
	fltRR := doReq(t, h.mux, http.MethodGet, basePath+"?filter=utmMedium:s:&filter=title:re:Pricing", owner.RawSessionToken, nil)
	if fltRR.Code != http.StatusOK {
		t.Fatalf("GET overview with expanded filter + OpSet = %d, want 200", fltRR.Code)
	}

	// Segments POST accepts expanded fields, regex ops, and empty value for OpSet/OpNotSet.
	segSet := doReq(t, h.mux, http.MethodPost, basePath+"/segments", owner.RawSessionToken, url.Values{
		"_csrf":    {owner.Session.CSRFToken},
		"kind":     {"segment"},
		"name":     {"Has UTM Medium"},
		"field":    {"utmMedium"},
		"operator": {"s"},
		"value":    {""},
	})
	if segSet.Code != http.StatusSeeOther {
		t.Fatalf("POST segment with utmMedium + s + empty val = %d, want 303", segSet.Code)
	}

	segRegex := doReq(t, h.mux, http.MethodPost, basePath+"/segments", owner.RawSessionToken, url.Values{
		"_csrf":    {owner.Session.CSRFToken},
		"kind":     {"segment"},
		"name":     {"Pricing Title Regex"},
		"field":    {"title"},
		"operator": {"re"},
		"value":    {"^Pricing"},
	})
	if segRegex.Code != http.StatusSeeOther {
		t.Fatalf("POST segment with title + re = %d, want 303", segRegex.Code)
	}

	// Empty value with OpEq must still fail validation.
	segInvalid := doReq(t, h.mux, http.MethodPost, basePath+"/segments", owner.RawSessionToken, url.Values{
		"_csrf":    {owner.Session.CSRFToken},
		"kind":     {"segment"},
		"name":     {"Invalid Empty Eq"},
		"field":    {"utmMedium"},
		"operator": {"eq"},
		"value":    {""},
	})
	if segInvalid.Code != http.StatusBadRequest {
		t.Fatalf("POST segment with eq + empty val = %d, want 400", segInvalid.Code)
	}
}
