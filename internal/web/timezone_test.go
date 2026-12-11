package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/crueber/fathom/internal/web"
	"github.com/google/uuid"
)

func TestTimezoneChartsAnnotationsAndSemanticTimeElements(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-tz-owner", "tzowner", "tzowner@example.com", "TZ Owner", []string{"fathom-users"})
	ownerP, err := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}

	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "TZ Site", "tz.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}

	// Seed analytics using existing package helper.
	ctx := context.Background()
	seedWebAnalytics(t, st, site.ID)

	// 1. Overview page with ?tz=America/Chicago preserves tz in forms, reset href, and chart ticks.
	ovURL := "/websites/" + site.ID.String() + "?range=24h&tz=" + url.QueryEscape("America/Chicago")
	ovRR := doReq(t, h.mux, http.MethodGet, ovURL, owner.RawSessionToken, nil)
	if ovRR.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", ovURL, ovRR.Code)
	}
	ovHTML := ovRR.Body.String()
	for _, want := range []string{
		`<input type="hidden" name="tz" value="America/Chicago">`,
		`tz=America%2FChicago`,
	} {
		if !strings.Contains(ovHTML, want) {
			t.Fatalf("overview HTML missing %q", want)
		}
	}

	// Verify 12:11 UTC bucket renders as 06:00 (not 12:00) in America/Chicago.
	chiLoc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatalf("LoadLocation(America/Chicago): %v", err)
	}
	tUTC := time.Date(2026, 12, 11, 12, 11, 0, 0, time.UTC)
	chiSeries := domain.PageviewsSeries{
		StartDate: tUTC.Add(-2 * time.Hour),
		EndDate:   tUTC,
		Pageviews: []domain.SeriesPoint{
			{X: store.FormatSeriesBucket(tUTC.Add(-time.Hour), store.UnitHour, chiLoc), Y: 2},
			{X: store.FormatSeriesBucket(tUTC, store.UnitHour, chiLoc), Y: 5},
		},
		Sessions: []domain.SeriesPoint{
			{X: store.FormatSeriesBucket(tUTC.Add(-time.Hour), store.UnitHour, chiLoc), Y: 1},
			{X: store.FormatSeriesBucket(tUTC, store.UnitHour, chiLoc), Y: 3},
		},
	}
	chiAnns := []domain.Annotation{{
		ID:        uuid.New(),
		WebsiteID: site.ID,
		EventDate: tUTC, // 12:11 UTC == 06:11 CST
		Title:     "Central Deploy",
	}}
	_, trajJSON := web.BuildTrajectorySVGInZone("en-US", chiSeries, chiAnns, "pageviews", chiLoc)
	if !strings.Contains(trajJSON, "12-11 06:00") || strings.Contains(trajJSON, "12-11 12:00") {
		t.Fatalf("Trajectory JSON in America/Chicago did not shift 12:11 UTC -> 06:00 CST: %s", trajJSON)
	}
	if !strings.Contains(trajJSON, "Central Deploy") {
		t.Fatalf("Trajectory JSON missing aligned annotation: %s", trajJSON)
	}

	// 2. Events page renders semantic <time datetime="..." data-tz-fmt="datetime-sec"> elements.
	evRR := doReq(t, h.mux, http.MethodGet, "/websites/"+site.ID.String()+"/events?tz=America%2FChicago", owner.RawSessionToken, nil)
	if evRR.Code != http.StatusOK {
		t.Fatalf("GET events = %d, want 200", evRR.Code)
	}
	if !strings.Contains(evRR.Body.String(), `data-tz-fmt="datetime-sec"`) {
		t.Fatalf("events HTML missing semantic <time data-tz-fmt=\"datetime-sec\">")
	}

	// 3. Annotations POST with local date + tz=America/Chicago stores UTC and redirects with tz; GET renders <time>.
	annPost := doReq(t, h.mux, http.MethodPost, "/websites/"+site.ID.String()+"/annotations", owner.RawSessionToken, url.Values{
		"_csrf":  {owner.Session.CSRFToken},
		"tz":     {"America/Chicago"},
		"date":   {"2026-12-11"},
		"allDay": {"true"},
		"title":  {"CST Midnight Note"},
	})
	if annPost.Code != http.StatusSeeOther {
		t.Fatalf("POST annotations = %d, want 303", annPost.Code)
	}
	if locHdr := annPost.Header().Get("Location"); !strings.Contains(locHdr, "tz=America%2FChicago") {
		t.Fatalf("POST annotations Location = %q, want tz=America%%2FChicago", locHdr)
	}
	anns, _, err := h.svc.ListAnnotations(ctx, ownerP, site.ID, nil, nil, "", 1, 10)
	if err != nil || len(anns) != 1 {
		t.Fatalf("ListAnnotations = (%+v, %v), want 1", anns, err)
	}
	wantUTC := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	if !anns[0].EventDate.Equal(wantUTC) {
		t.Fatalf("stored annotation EventDate = %s, want %s (midnight America/Chicago as UTC)", anns[0].EventDate, wantUTC)
	}
	annGet := doReq(t, h.mux, http.MethodGet, "/websites/"+site.ID.String()+"/annotations?tz=America%2FChicago", owner.RawSessionToken, nil)
	if annGet.Code != http.StatusOK {
		t.Fatalf("GET annotations = %d, want 200", annGet.Code)
	}
	if !strings.Contains(annGet.Body.String(), `<time datetime="2026-12-11T06:00:00Z" data-tz-fmt="datetime">2026-12-11 06:00 UTC</time>`) {
		t.Fatalf("annotations HTML missing semantic <time> for 2026-12-11T06:00:00Z")
	}

	// 4. Dashboard, Link, Pixel, Board, and Public Share honor & propagate tz=America/Chicago (and share emits 0 cookies).
	link, err := h.svc.CreateLink(ctx, ownerP, "TZ Link", "https://tz.example.com/landing", "tz-lnk", nil)
	if err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	pixel, err := h.svc.CreatePixel(ctx, ownerP, "TZ Pixel", "tz-px", nil)
	if err != nil {
		t.Fatalf("CreatePixel: %v", err)
	}
	board, err := h.svc.CreateBoard(ctx, ownerP, domain.BoardTypeMixed, "TZ Board", "Board", domain.BoardParameters{}, nil)
	if err != nil {
		t.Fatalf("CreateBoard: %v", err)
	}
	allowFilter := true
	share, err := h.svc.CreateShare(ctx, ownerP, domain.ShareEntityWebsite, site.ID, "TZ Share", "tz-share-pub", domain.ShareParameters{
		Sections:    map[string]bool{"overview": true},
		AllowFilter: &allowFilter,
	})
	if err != nil {
		t.Fatalf("CreateShare: %v", err)
	}

	for _, p := range []string{
		"/dashboard?tz=America%2FChicago",
		"/links/" + link.ID.String() + "?tz=America%2FChicago",
		"/pixels/" + pixel.ID.String() + "?tz=America%2FChicago",
		"/boards/" + board.ID.String() + "?tz=America%2FChicago",
		"/share/" + share.Slug + "?tz=America%2FChicago",
	} {
		rr := doReq(t, h.mux, http.MethodGet, p, owner.RawSessionToken, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", p, rr.Code)
		}
		if !strings.Contains(rr.Body.String(), "tz=America%2FChicago") {
			t.Fatalf("GET %s did not propagate tz=America%%2FChicago in links", p)
		}
	}

	pubRR := doReq(t, h.mux, http.MethodGet, "/share/"+share.Slug+"?tz=America%2FChicago", "", nil)
	if pubRR.Code != http.StatusOK {
		t.Fatalf("public GET /share/%s = %d, want 200", share.Slug, pubRR.Code)
	}
	if len(pubRR.Result().Cookies()) != 0 || len(pubRR.Header().Values("Set-Cookie")) != 0 {
		t.Fatalf("public share unexpectedly set cookies: %v", pubRR.Header().Values("Set-Cookie"))
	}
}
