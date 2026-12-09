package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestDashboardRangeSelectorAndPostPreservation(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-dash-range", "dashrange", "dashrange@example.com", "Dash Range", []string{"fathom-users"})

	ownerP, err := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	if err != nil {
		t.Fatalf("AuthenticateSession: %v", err)
	}

	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Range Site", "range.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seedWebAnalytics(t, st, site.ID)

	// 1. GET /dashboard defaults to 30d.
	rrDefault := doReq(t, h.mux, http.MethodGet, "/dashboard", owner.RawSessionToken, nil)
	if rrDefault.Code != http.StatusOK {
		t.Fatalf("GET /dashboard status = %d, want 200", rrDefault.Code)
	}
	htmlDefault := rrDefault.Body.String()
	assertPhase6HTMLSafety(t, "/dashboard", htmlDefault)
	for _, want := range []string{
		`class="analytics-toolbar"`,
		`class="range-group"`,
		`aria-label="Date range"`,
		`<a href="/dashboard?range=30d" class="range-btn" aria-current="page">Last 30 days</a>`,
		`<span class="kpi-sub">Last 30 days</span>`,
		`<span class="kpi-sub">Last 5 minutes</span>`,
		`<span class="kpi-sub">All workspaces</span>`,
		`<span class="role-pill">Last 30 days</span>`,
		`href="/websites/` + site.ID.String() + `?range=30d"`,
		`<input type="hidden" name="range" value="30d">`,
	} {
		if !strings.Contains(htmlDefault, want) {
			t.Fatalf("GET /dashboard missing %q", want)
		}
	}

	// 2. GET /dashboard?range=7d marks 7d active and propagates ?range=7d.
	rr7d := doReq(t, h.mux, http.MethodGet, "/dashboard?range=7d", owner.RawSessionToken, nil)
	if rr7d.Code != http.StatusOK {
		t.Fatalf("GET /dashboard?range=7d status = %d, want 200", rr7d.Code)
	}
	html7d := rr7d.Body.String()
	assertPhase6HTMLSafety(t, "/dashboard?range=7d", html7d)
	for _, want := range []string{
		`<a href="/dashboard?range=7d" class="range-btn" aria-current="page">Last 7 days</a>`,
		`<span class="kpi-sub">Last 7 days</span>`,
		`<span class="kpi-sub">Last 5 minutes</span>`,
		`<span class="kpi-sub">All workspaces</span>`,
		`<span class="role-pill">Last 7 days</span>`,
		`href="/websites/` + site.ID.String() + `?range=7d"`,
		`<input type="hidden" name="range" value="7d">`,
	} {
		if !strings.Contains(html7d, want) {
			t.Fatalf("GET /dashboard?range=7d missing %q", want)
		}
	}
	if strings.Contains(html7d, `<a href="/dashboard?range=30d" class="range-btn" aria-current="page">`) {
		t.Fatalf("GET /dashboard?range=7d unexpectedly marked 30d as active")
	}

	// 3. POST /dashboard preserves valid range=7d via form field across redirect.
	postFormRR := doReq(t, h.mux, http.MethodPost, "/dashboard", owner.RawSessionToken, url.Values{
		"_csrf":       {owner.Session.CSRFToken},
		"range":       {"7d"},
		"name":        {"Range Home"},
		"description": {"Saved with 7d"},
		"layout":      {`{"rows":[]}`},
	})
	if postFormRR.Code != http.StatusSeeOther || postFormRR.Header().Get("Location") != "/dashboard?notice=saved&range=7d" {
		t.Fatalf("POST /dashboard (form range=7d) = (%d, %q), want (303, /dashboard?notice=saved&range=7d)",
			postFormRR.Code, postFormRR.Header().Get("Location"))
	}

	// 4. POST /dashboard?range=24h preserves valid range=24h via query param across redirect.
	postQueryRR := doReq(t, h.mux, http.MethodPost, "/dashboard?range=24h", owner.RawSessionToken, url.Values{
		"_csrf":  {owner.Session.CSRFToken},
		"name":   {"Range Home 24h"},
		"layout": {`{"rows":[]}`},
	})
	if postQueryRR.Code != http.StatusSeeOther || postQueryRR.Header().Get("Location") != "/dashboard?notice=saved&range=24h" {
		t.Fatalf("POST /dashboard?range=24h = (%d, %q), want (303, /dashboard?notice=saved&range=24h)",
			postQueryRR.Code, postQueryRR.Header().Get("Location"))
	}

	// 5. POST /dashboard with invalid range does not preserve bogus range on redirect.
	postBadRangeRR := doReq(t, h.mux, http.MethodPost, "/dashboard?range=bogus", owner.RawSessionToken, url.Values{
		"_csrf":  {owner.Session.CSRFToken},
		"name":   {"Range Home Clean"},
		"layout": {`{"rows":[]}`},
	})
	if postBadRangeRR.Code != http.StatusSeeOther || postBadRangeRR.Header().Get("Location") != "/dashboard?notice=saved" {
		t.Fatalf("POST /dashboard?range=bogus = (%d, %q), want (303, /dashboard?notice=saved)",
			postBadRangeRR.Code, postBadRangeRR.Header().Get("Location"))
	}

	// 6. POST /dashboard validation error re-renders preserving form range=7d.
	postErrRR := doReq(t, h.mux, http.MethodPost, "/dashboard", owner.RawSessionToken, url.Values{
		"_csrf":  {owner.Session.CSRFToken},
		"range":  {"7d"},
		"name":   {"Range Err"},
		"layout": {`{not-json`},
	})
	if postErrRR.Code != http.StatusBadRequest {
		t.Fatalf("POST /dashboard invalid JSON status = %d, want 400", postErrRR.Code)
	}
	if !strings.Contains(postErrRR.Body.String(), `<a href="/dashboard?range=7d" class="range-btn" aria-current="page">Last 7 days</a>`) {
		t.Fatalf("POST /dashboard error re-render did not preserve 7d range")
	}
}
