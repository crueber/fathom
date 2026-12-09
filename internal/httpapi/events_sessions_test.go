package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func TestParsePFQueryParamsAndHelpers(t *testing.T) {
	t.Run("parses pf_ parameters with typed, untyped, indexed, and dotted names", func(t *testing.T) {
		rawURL := "/api/websites/00000000-0000-0000-0000-000000000001/event-data-pivot" +
			"?pf_plan=1.eq.pro" +
			"&pf_tier=eq.plus" +
			"&pf_plan1=neq.free" +
			"&pf_v2.0=1.eq.beta" +
			"&pf_user%2Eplan.1=1.c.enterprise" +
			"&pf_amount=2.gte.100.50" +
			"&pf_active=3.t." +
			"&pf_created=4.af.2026-05-01T00:00:00Z" +
			"&pf_tags=5.nc.spam" +
			"&other=ignored"
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		got, err := parsePFQueryParams(req, "event")
		if err != nil {
			t.Fatalf("parsePFQueryParams failed: %v", err)
		}
		want := []store.PropertyFilterPredicate{
			{Scope: "event", Key: "plan", DataType: store.DataTypeString, Operator: store.OpEq, Value: "pro"},
			{Scope: "event", Key: "tier", DataType: store.DataTypeString, Operator: store.OpEq, Value: "plus"},
			{Scope: "event", Key: "plan", DataType: store.DataTypeString, Operator: store.OpNeq, Value: "free"},
			{Scope: "event", Key: "v2", DataType: store.DataTypeString, Operator: store.OpEq, Value: "beta"},
			{Scope: "event", Key: "user.plan", DataType: store.DataTypeString, Operator: store.OpContains, Value: "enterprise"},
			{Scope: "event", Key: "amount", DataType: store.DataTypeNumber, Operator: store.OpGTE, Value: "100.50"},
			{Scope: "event", Key: "active", DataType: store.DataTypeBoolean, Operator: store.OpTrue, Value: ""},
			{Scope: "event", Key: "created", DataType: store.DataTypeDate, Operator: store.OpAfter, Value: "2026-05-01T00:00:00Z"},
			{Scope: "event", Key: "tags", DataType: store.DataTypeArray, Operator: store.OpNotContains, Value: "spam"},
		}
		if len(got) != len(want) {
			t.Fatalf("got %d predicates, want %d: %+v", len(got), len(want), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("predicate[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	})

	t.Run("rejects malformed pf_ parameters with ErrValidation", func(t *testing.T) {
		bad := []string{
			"/?pf_=eq.x",
			"/?pf_0=eq.x",
			"/?pf_.0=eq.x",
			"/?pf_plan=missingdot",
			"/?pf_plan=2.",
			"/?pf_plan=9.eq.x",
			"/?pf_plan=1.gt.x",
			"/?pf_amount=2.eq.notanumber",
			"/?pf_created=4.eq.notadate",
			"/?pf_tags=5.c.",
		}
		for _, u := range bad {
			req := httptest.NewRequest(http.MethodGet, u, nil)
			if _, err := parsePFQueryParams(req, "session"); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("%s: expected ErrValidation, got %v", u, err)
			}
		}
	})

	t.Run("validates maxResults, dataType, and metric helpers", func(t *testing.T) {
		if n, err := parseOptionalMaxResults(httptest.NewRequest(http.MethodGet, "/", nil)); err != nil || n != 0 {
			t.Fatalf("empty maxResults = %d, %v", n, err)
		}
		if n, err := parseOptionalMaxResults(httptest.NewRequest(http.MethodGet, "/?maxResults=50", nil)); err != nil || n != 50 {
			t.Fatalf("maxResults=50 = %d, %v", n, err)
		}
		if n, err := parseOptionalMaxResults(httptest.NewRequest(http.MethodGet, "/?maxResults=10000", nil)); err != nil || n != 10000 {
			t.Fatalf("maxResults=10000 = %d, %v", n, err)
		}
		if n, err := parseOptionalMaxResults(httptest.NewRequest(http.MethodGet, "/?maxResults=25000", nil)); err != nil || n != 10000 {
			t.Fatalf("maxResults=25000 = %d, %v (want capped at 10000)", n, err)
		}
		for _, u := range []string{"/?maxResults=0", "/?maxResults=-5", "/?maxResults=abc"} {
			if _, err := parseOptionalMaxResults(httptest.NewRequest(http.MethodGet, u, nil)); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("expected ErrValidation for %s", u)
			}
		}

		if dt, err := parseOptionalDataType(httptest.NewRequest(http.MethodGet, "/", nil)); err != nil || dt != 0 {
			t.Fatalf("empty dataType = %d, %v", dt, err)
		}
		if dt, err := parseOptionalDataType(httptest.NewRequest(http.MethodGet, "/?dataType=0", nil)); err != nil || dt != 0 {
			t.Fatalf("dataType=0 = %d, %v", dt, err)
		}
		if dt, err := parseOptionalDataType(httptest.NewRequest(http.MethodGet, "/?dataType=2", nil)); err != nil || dt != 2 {
			t.Fatalf("dataType=2 = %d, %v", dt, err)
		}
		for _, u := range []string{"/?dataType=-1", "/?dataType=6", "/?dataType=str"} {
			if _, err := parseOptionalDataType(httptest.NewRequest(http.MethodGet, u, nil)); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("expected ErrValidation for %s", u)
			}
		}

		if m, err := parseNumericMetric(httptest.NewRequest(http.MethodGet, "/", nil)); err != nil || m != "sum" {
			t.Fatalf("default metric = %q, %v", m, err)
		}
		for _, okMetric := range []string{"sum", "avg", "count"} {
			if m, err := parseNumericMetric(httptest.NewRequest(http.MethodGet, "/?metric="+okMetric, nil)); err != nil || m != okMetric {
				t.Fatalf("metric=%s got %q, %v", okMetric, m, err)
			}
		}
		if _, err := parseNumericMetric(httptest.NewRequest(http.MethodGet, "/?metric=median", nil)); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("expected ErrValidation for metric=median")
		}
	})
}

type eventSessionFixture struct {
	mux          *http.ServeMux
	st           *service.MemStore
	aliceCookie  *http.Cookie
	aliceCSRF    string
	aliceAPIKey  string
	bobCookie    *http.Cookie
	viewerCookie *http.Cookie
	viewerCSRF   string
	websiteID    uuid.UUID
	sess1ID      uuid.UUID
	sess2ID      uuid.UUID
	sess3ID      uuid.UUID
	customEv1ID  uuid.UUID
	customEv2ID  uuid.UUID
}

func seedEventSessionHTTPFixture(t *testing.T) eventSessionFixture {
	t.Helper()
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, _, st := newTestMux(t, cfg, prov)

	aliceCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-alice",
		Username: "alice",
		Email:    "alice@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	aliceCSRF := fetchCSRFToken(t, mux, aliceCookie)

	keyReq := httptest.NewRequest(http.MethodPost, "/api/me/api-keys", strings.NewReader(`{"name":"Phase4 Key"}`))
	keyReq.Header.Set("Content-Type", "application/json")
	keyReq.Header.Set("X-CSRF-Token", aliceCSRF)
	keyReq.AddCookie(aliceCookie)
	keyRec := httptest.NewRecorder()
	mux.ServeHTTP(keyRec, keyReq)
	if keyRec.Code != http.StatusCreated {
		t.Fatalf("create API key failed: %d %s", keyRec.Code, keyRec.Body.String())
	}
	var keyResp struct {
		RawKey string `json:"rawKey"`
	}
	_ = json.Unmarshal(keyRec.Body.Bytes(), &keyResp)

	teamReq := httptest.NewRequest(http.MethodPost, "/api/teams", strings.NewReader(`{"name":"Phase4 Team"}`))
	teamReq.Header.Set("Content-Type", "application/json")
	teamReq.Header.Set("X-CSRF-Token", aliceCSRF)
	teamReq.AddCookie(aliceCookie)
	teamRec := httptest.NewRecorder()
	mux.ServeHTTP(teamRec, teamReq)
	if teamRec.Code != http.StatusCreated {
		t.Fatalf("create team failed: %d %s", teamRec.Code, teamRec.Body.String())
	}
	var teamResp struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(teamRec.Body.Bytes(), &teamResp)

	siteReq := httptest.NewRequest(
		http.MethodPost,
		"/api/websites",
		strings.NewReader(fmt.Sprintf(`{"name":"App","domain":"app.example.com","teamId":%q}`, teamResp.ID)),
	)
	siteReq.Header.Set("Content-Type", "application/json")
	siteReq.Header.Set("X-CSRF-Token", aliceCSRF)
	siteReq.AddCookie(aliceCookie)
	siteRec := httptest.NewRecorder()
	mux.ServeHTTP(siteRec, siteReq)
	if siteRec.Code != http.StatusCreated {
		t.Fatalf("create website failed: %d %s", siteRec.Code, siteRec.Body.String())
	}
	var siteResp struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(siteRec.Body.Bytes(), &siteResp)
	websiteID := siteResp.ID

	bobCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-bob",
		Username: "bob",
		Email:    "bob@example.com",
		Groups:   []string{"fathom-users"},
	}, "")

	viewerCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-viewer",
		Username: "viewer",
		Email:    "viewer@example.com",
		Groups:   []string{"fathom-viewers"},
	}, "")
	viewerCSRF := fetchCSRFToken(t, mux, viewerCookie)
	viewerUser, err := st.GetUserByUsername(context.Background(), "viewer")
	if err != nil {
		t.Fatalf("lookup viewer user: %v", err)
	}

	addMemberReq := httptest.NewRequest(
		http.MethodPost,
		fmt.Sprintf("/api/teams/%s/users", teamResp.ID),
		strings.NewReader(fmt.Sprintf(`{"userId":%q,"role":"team-view-only"}`, viewerUser.ID)),
	)
	addMemberReq.Header.Set("Content-Type", "application/json")
	addMemberReq.Header.Set("X-CSRF-Token", aliceCSRF)
	addMemberReq.AddCookie(aliceCookie)
	addMemberRec := httptest.NewRecorder()
	mux.ServeHTTP(addMemberRec, addMemberReq)
	if addMemberRec.Code != http.StatusCreated {
		t.Fatalf("add viewer failed: %d %s", addMemberRec.Code, addMemberRec.Body.String())
	}

	now := time.Now().UTC()
	sess1ID := uuid.New()
	sess2ID := uuid.New()
	sess3ID := uuid.New()
	visit1ID := uuid.New()
	visit2ID := uuid.New()
	visit3ID := uuid.New()
	customEv1ID := uuid.New()
	customEv2ID := uuid.New()

	strPtr := func(s string) *string { return &s }
	numPtr := func(n float64) *float64 { return &n }
	datePtr := func(t time.Time) *time.Time { return &t }
	evDate := now.Add(-1 * time.Hour).UTC().Truncate(time.Second)

	err = st.IngestEvents(context.Background(), []store.EventEnvelope{
		{
			EventID:        uuid.New(),
			WebsiteID:      websiteID,
			SessionID:      sess1ID,
			VisitID:        visit1ID,
			EventType:      1,
			URLPath:        "/home",
			PageTitle:      "Home",
			Hostname:       "app.example.com",
			ReferrerDomain: "google.com",
			Browser:        "Chrome",
			OS:             "Linux",
			Device:         "desktop",
			Screen:         "1920x1080",
			Language:       "en-US",
			Country:        "US",
			Region:         "CA",
			City:           "San Francisco",
			DistinctID:     "alice-distinct",
			CreatedAt:      now.Add(-40 * time.Minute),
		},
		{
			EventID:    customEv1ID,
			WebsiteID:  websiteID,
			SessionID:  sess1ID,
			VisitID:    visit1ID,
			EventType:  2,
			EventName:  "checkout",
			URLPath:    "/checkout",
			Hostname:   "app.example.com",
			Browser:    "Chrome",
			OS:         "Linux",
			Device:     "desktop",
			Country:    "US",
			DistinctID: "alice-distinct",
			Properties: []store.DataProperty{
				{Key: "plan", DataType: store.DataTypeString, StringValue: strPtr("pro")},
				{Key: "amount", DataType: store.DataTypeNumber, NumberValue: numPtr(99.5), StringValue: strPtr("99.5000")},
				{Key: "annual", DataType: store.DataTypeBoolean, StringValue: strPtr("true")},
				{Key: "renewalAt", DataType: store.DataTypeDate, DateValue: datePtr(evDate)},
				{Key: "tags", DataType: store.DataTypeArray, StringValue: strPtr(`["saas","b2b"]`)},
			},
			CreatedAt: now.Add(-30 * time.Minute),
		},
		{
			EventID:    uuid.New(),
			WebsiteID:  websiteID,
			SessionID:  sess2ID,
			VisitID:    visit2ID,
			EventType:  1,
			URLPath:    "/settings",
			PageTitle:  "Settings",
			Hostname:   "app.example.com",
			Browser:    "Firefox",
			OS:         "macOS",
			Device:     "desktop",
			Country:    "US",
			DistinctID: "alice-distinct",
			CreatedAt:  now.Add(-20 * time.Minute),
		},
		{
			EventID:    customEv2ID,
			WebsiteID:  websiteID,
			SessionID:  sess3ID,
			VisitID:    visit3ID,
			EventType:  2,
			EventName:  "checkout",
			URLPath:    "/checkout",
			Hostname:   "app.example.com",
			Browser:    "Safari",
			OS:         "iOS",
			Device:     "mobile",
			Country:    "DE",
			DistinctID: "charlie-distinct",
			Properties: []store.DataProperty{
				{Key: "plan", DataType: store.DataTypeString, StringValue: strPtr("free")},
				{Key: "amount", DataType: store.DataTypeNumber, NumberValue: numPtr(10.5), StringValue: strPtr("10.5000")},
				{Key: "annual", DataType: store.DataTypeBoolean, StringValue: strPtr("false")},
				{Key: "tags", DataType: store.DataTypeArray, StringValue: strPtr(`["starter"]`)},
			},
			CreatedAt: now.Add(-10 * time.Minute),
		},
	})
	if err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	err = st.IngestIdentify(context.Background(), []store.IdentifyEnvelope{
		{
			WebsiteID:  websiteID,
			SessionID:  sess1ID,
			DistinctID: "alice-distinct",
			Browser:    "Chrome",
			OS:         "Linux",
			Device:     "desktop",
			Country:    "US",
			Properties: []store.DataProperty{
				{Key: "tier", DataType: store.DataTypeString, StringValue: strPtr("enterprise")},
				{Key: "seats", DataType: store.DataTypeNumber, NumberValue: numPtr(25), StringValue: strPtr("25.0000")},
				{Key: "verified", DataType: store.DataTypeBoolean, StringValue: strPtr("true")},
				{Key: "signupAt", DataType: store.DataTypeDate, DateValue: datePtr(evDate)},
				{Key: "roles", DataType: store.DataTypeArray, StringValue: strPtr(`["admin","billing"]`)},
			},
			CreatedAt: now.Add(-35 * time.Minute),
		},
		{
			WebsiteID:  websiteID,
			SessionID:  sess2ID,
			DistinctID: "alice-distinct",
			Browser:    "Firefox",
			OS:         "macOS",
			Device:     "desktop",
			Country:    "US",
			CreatedAt:  now.Add(-20 * time.Minute),
		},
		{
			WebsiteID:  websiteID,
			SessionID:  sess3ID,
			DistinctID: "charlie-distinct",
			Browser:    "Safari",
			OS:         "iOS",
			Device:     "mobile",
			Country:    "DE",
			Properties: []store.DataProperty{
				{Key: "tier", DataType: store.DataTypeString, StringValue: strPtr("free")},
				{Key: "seats", DataType: store.DataTypeNumber, NumberValue: numPtr(1), StringValue: strPtr("1.0000")},
				{Key: "verified", DataType: store.DataTypeBoolean, StringValue: strPtr("false")},
				{Key: "roles", DataType: store.DataTypeArray, StringValue: strPtr(`["member"]`)},
			},
			CreatedAt: now.Add(-10 * time.Minute),
		},
	})
	if err != nil {
		t.Fatalf("IngestIdentify failed: %v", err)
	}

	return eventSessionFixture{
		mux:          mux,
		st:           st,
		aliceCookie:  aliceCookie,
		aliceCSRF:    aliceCSRF,
		aliceAPIKey:  keyResp.RawKey,
		bobCookie:    bobCookie,
		viewerCookie: viewerCookie,
		viewerCSRF:   viewerCSRF,
		websiteID:    websiteID,
		sess1ID:      sess1ID,
		sess2ID:      sess2ID,
		sess3ID:      sess3ID,
		customEv1ID:  customEv1ID,
		customEv2ID:  customEv2ID,
	}
}

func doGet(mux *http.ServeMux, path string, cookie *http.Cookie, apiKey string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestEventAndSessionAuthAndRBAC(t *testing.T) {
	fx := seedEventSessionHTTPFixture(t)

	readEndpoints := []string{
		fmt.Sprintf("/api/websites/%s/events?period=24h", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/events/series?period=24h&timezone=UTC", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/events/stats?period=24h", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/event-data?period=24h", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/event-data/events?period=24h", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/event-data/fields?period=24h", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/event-data/properties?period=24h", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/event-data/stats?period=24h", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/event-data/values?period=24h&propertyName=plan", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/event-data/%s", fx.websiteID, fx.customEv1ID),
		fmt.Sprintf("/api/websites/%s/event-data-pivot?period=24h&eventName=checkout", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/event-data-pivot/array-series?period=24h&eventName=checkout&propertyName=tags", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/event-data-pivot/date-series?period=24h&eventName=checkout&propertyName=renewalAt", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/event-data-pivot/numeric-series?period=24h&eventName=checkout&propertyName=amount&metric=sum", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/event-data-pivot/numeric-stats?period=24h&eventName=checkout&propertyName=amount", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/event-data-pivot/property-series?period=24h&eventName=checkout&propertyName=plan", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/sessions?period=24h", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/sessions/stats?period=24h", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/sessions/weekly?period=24h&timezone=UTC", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/sessions/%s", fx.websiteID, fx.sess1ID),
		fmt.Sprintf("/api/websites/%s/sessions/%s/activity?period=24h", fx.websiteID, fx.sess1ID),
		fmt.Sprintf("/api/websites/%s/sessions/%s/properties", fx.websiteID, fx.sess1ID),
		fmt.Sprintf("/api/websites/%s/session-data/properties?period=24h", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/session-data/values?period=24h&propertyName=tier", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/session-data-pivot?period=24h&propertyName=tier", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/session-data/stats?period=24h&propertyName=tier", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/session-data/array-series?period=24h&propertyName=roles", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/session-data/date-series?period=24h&propertyName=signupAt", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/session-data/numeric-series?period=24h&propertyName=seats&metric=avg", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/session-data/numeric-stats?period=24h&propertyName=seats", fx.websiteID),
		fmt.Sprintf("/api/websites/%s/session-data/property-series?period=24h&propertyName=tier", fx.websiteID),
	}

	for _, ep := range readEndpoints {
		// Unauthenticated -> 401 + Cache-Control: no-store
		unauthRec := doGet(fx.mux, ep, nil, "")
		if unauthRec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s unauthenticated = %d, want 401", ep, unauthRec.Code)
		}
		if cc := unauthRec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("GET %s Cache-Control = %q, want no-store", ep, cc)
		}

		// Bob (unrelated) -> 404 default-deny
		bobRec := doGet(fx.mux, ep, fx.bobCookie, "")
		if bobRec.Code != http.StatusNotFound {
			t.Fatalf("GET %s for Bob = %d, want 404 (%s)", ep, bobRec.Code, bobRec.Body.String())
		}

		// Viewer (team-view-only) -> 200
		viewerRec := doGet(fx.mux, ep, fx.viewerCookie, "")
		if viewerRec.Code != http.StatusOK {
			t.Fatalf("GET %s for Viewer = %d, want 200 (%s)", ep, viewerRec.Code, viewerRec.Body.String())
		}
		if cc := viewerRec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("GET %s Cache-Control = %q, want no-store", ep, cc)
		}
	}

	// CSRF and RBAC on DELETE /sessions/{sessionId}
	delPath := fmt.Sprintf("/api/websites/%s/sessions/%s", fx.websiteID, fx.sess3ID)

	// Missing CSRF on browser session -> 403
	noCSRFReq := httptest.NewRequest(http.MethodDelete, delPath, nil)
	noCSRFReq.AddCookie(fx.aliceCookie)
	noCSRFRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(noCSRFRec, noCSRFReq)
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("DELETE without CSRF = %d, want 403", noCSRFRec.Code)
	}
	if cc := noCSRFRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("DELETE Cache-Control = %q, want no-store", cc)
	}

	// Team viewer with valid CSRF -> 403
	viewerDelReq := httptest.NewRequest(http.MethodDelete, delPath, nil)
	viewerDelReq.AddCookie(fx.viewerCookie)
	viewerDelReq.Header.Set("X-CSRF-Token", fx.viewerCSRF)
	viewerDelRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(viewerDelRec, viewerDelReq)
	if viewerDelRec.Code != http.StatusForbidden {
		t.Fatalf("DELETE by viewer = %d, want 403 (%s)", viewerDelRec.Code, viewerDelRec.Body.String())
	}

	// Unrelated Bob with CSRF -> 404
	bobCSRF := fetchCSRFToken(t, fx.mux, fx.bobCookie)
	bobDelReq := httptest.NewRequest(http.MethodDelete, delPath, nil)
	bobDelReq.AddCookie(fx.bobCookie)
	bobDelReq.Header.Set("X-CSRF-Token", bobCSRF)
	bobDelRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(bobDelRec, bobDelReq)
	if bobDelRec.Code != http.StatusNotFound {
		t.Fatalf("DELETE by Bob = %d, want 404 (%s)", bobDelRec.Code, bobDelRec.Body.String())
	}

	// Owner Alice with CSRF -> 200 {"ok": true}
	aliceDelReq := httptest.NewRequest(http.MethodDelete, delPath, nil)
	aliceDelReq.AddCookie(fx.aliceCookie)
	aliceDelReq.Header.Set("X-CSRF-Token", fx.aliceCSRF)
	aliceDelRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(aliceDelRec, aliceDelReq)
	if aliceDelRec.Code != http.StatusOK {
		t.Fatalf("DELETE by Alice = %d, want 200 (%s)", aliceDelRec.Code, aliceDelRec.Body.String())
	}
	var okResp struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(aliceDelRec.Body.Bytes(), &okResp); err != nil || !okResp.OK {
		t.Fatalf("expected {ok:true}, got %s", aliceDelRec.Body.String())
	}

	// Deleting already deleted session -> 404 (via Bearer API key, bypassing CSRF)
	missingDelReq := httptest.NewRequest(http.MethodDelete, delPath, nil)
	missingDelReq.Header.Set("Authorization", "Bearer "+fx.aliceAPIKey)
	missingDelRec := httptest.NewRecorder()
	fx.mux.ServeHTTP(missingDelRec, missingDelReq)
	if missingDelRec.Code != http.StatusNotFound {
		t.Fatalf("DELETE missing session = %d, want 404", missingDelRec.Code)
	}
}

func TestEventsAndEventDataEndpoints(t *testing.T) {
	fx := seedEventSessionHTTPFixture(t)

	// 1. GET /events with maxResults capping and orderBy echo
	evRec := doGet(
		fx.mux,
		fmt.Sprintf("/api/websites/%s/events?period=24h&page=1&pageSize=2&maxResults=2&orderBy=createdAt", fx.websiteID),
		nil, fx.aliceAPIKey,
	)
	if evRec.Code != http.StatusOK {
		t.Fatalf("GET /events = %d: %s", evRec.Code, evRec.Body.String())
	}
	var evResp cappedPagedResponse[domain.WebsiteEventRow]
	if err := json.Unmarshal(evRec.Body.Bytes(), &evResp); err != nil {
		t.Fatalf("decode /events: %v", err)
	}
	if evResp.Count != 2 || len(evResp.Data) != 2 || !evResp.IsCapped || evResp.OrderBy != "createdAt" || evResp.Page != 1 || evResp.PageSize != 2 {
		t.Fatalf("unexpected /events response: %+v", evResp)
	}

	// 2. GET /events/series validation & results
	badTZ := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/events/series?period=24h&timezone=Invalid/Zone", fx.websiteID), nil, fx.aliceAPIKey)
	if badTZ.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid timezone, got %d", badTZ.Code)
	}
	badPeriod := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/events/series?period=99y", fx.websiteID), nil, fx.aliceAPIKey)
	if badPeriod.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid period, got %d", badPeriod.Code)
	}
	seriesRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/events/series?period=24h&unit=hour&timezone=US/Eastern", fx.websiteID), nil, fx.aliceAPIKey)
	if seriesRec.Code != http.StatusOK {
		t.Fatalf("GET /events/series = %d: %s", seriesRec.Code, seriesRec.Body.String())
	}
	var series []domain.EventSeriesPoint
	if err := json.Unmarshal(seriesRec.Body.Bytes(), &series); err != nil || len(series) == 0 {
		t.Fatalf("unexpected /events/series: %+v err=%v", series, err)
	}

	// 3. GET /events/stats -> { data: { events, visitors, visits, uniqueEvents, comparison } }
	statsRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/events/stats?period=24h", fx.websiteID), nil, fx.aliceAPIKey)
	if statsRec.Code != http.StatusOK {
		t.Fatalf("GET /events/stats = %d: %s", statsRec.Code, statsRec.Body.String())
	}
	var statsWrap struct {
		Data domain.EventStatsWithComparison `json:"data"`
	}
	if err := json.Unmarshal(statsRec.Body.Bytes(), &statsWrap); err != nil {
		t.Fatalf("decode /events/stats: %v", err)
	}
	if statsWrap.Data.Events != 2 || statsWrap.Data.Visitors != 2 || statsWrap.Data.UniqueEvents != 1 {
		t.Fatalf("unexpected /events/stats: %+v", statsWrap.Data)
	}

	// 4. GET /event-data, /event-data/events, /event-data/fields, /event-data/properties, /event-data/stats, /event-data/values, /event-data/{id}
	edRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/event-data?period=24h", fx.websiteID), nil, fx.aliceAPIKey)
	if edRec.Code != http.StatusOK {
		t.Fatalf("GET /event-data = %d: %s", edRec.Code, edRec.Body.String())
	}
	var edList pagedDataResponse[domain.EventDataGroup]
	if err := json.Unmarshal(edRec.Body.Bytes(), &edList); err != nil || edList.Count != 2 {
		t.Fatalf("unexpected /event-data: %+v err=%v", edList, err)
	}

	edEventsRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/event-data/events?period=24h&event=checkout", fx.websiteID), nil, fx.aliceAPIKey)
	if edEventsRec.Code != http.StatusOK {
		t.Fatalf("GET /event-data/events = %d: %s", edEventsRec.Code, edEventsRec.Body.String())
	}
	var edEvents []domain.EventDataEventRow
	if err := json.Unmarshal(edEventsRec.Body.Bytes(), &edEvents); err != nil || len(edEvents) == 0 {
		t.Fatalf("unexpected /event-data/events: %+v err=%v", edEvents, err)
	}

	edStatsRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/event-data/stats?period=24h", fx.websiteID), nil, fx.aliceAPIKey)
	if edStatsRec.Code != http.StatusOK {
		t.Fatalf("GET /event-data/stats = %d: %s", edStatsRec.Code, edStatsRec.Body.String())
	}
	var edStats domain.EventDataStats
	if err := json.Unmarshal(edStatsRec.Body.Bytes(), &edStats); err != nil || edStats.Events != 2 || edStats.Properties != 5 {
		t.Fatalf("unexpected /event-data/stats: %+v err=%v", edStats, err)
	}

	// /event-data/values requires propertyName
	missingProp := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/event-data/values?period=24h", fx.websiteID), nil, fx.aliceAPIKey)
	if missingProp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when propertyName missing on /event-data/values, got %d", missingProp.Code)
	}
	valuesRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/event-data/values?period=24h&eventName=checkout&propertyName=tags&dataType=5", fx.websiteID), nil, fx.aliceAPIKey)
	if valuesRec.Code != http.StatusOK {
		t.Fatalf("GET /event-data/values = %d: %s", valuesRec.Code, valuesRec.Body.String())
	}
	var vals []domain.EventDataValueRow
	if err := json.Unmarshal(valuesRec.Body.Bytes(), &vals); err != nil || len(vals) != 3 {
		t.Fatalf("unexpected /event-data/values for tags array: %+v err=%v", vals, err)
	}
	if valuesDT0 := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/event-data/values?period=24h&eventName=checkout&propertyName=plan&dataType=0", fx.websiteID), nil, fx.aliceAPIKey); valuesDT0.Code != http.StatusOK {
		t.Fatalf("GET /event-data/values?dataType=0 = %d: %s", valuesDT0.Code, valuesDT0.Body.String())
	}
	if badPage := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/events?period=24h&page=999999999999", fx.websiteID), nil, fx.aliceAPIKey); badPage.Code != http.StatusBadRequest {
		t.Fatalf("GET /events?page=999999999999 = %d, want 400", badPage.Code)
	}

	byIDRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/event-data/%s", fx.websiteID, fx.customEv1ID), nil, fx.aliceAPIKey)
	if byIDRec.Code != http.StatusOK {
		t.Fatalf("GET /event-data/{id} = %d: %s", byIDRec.Code, byIDRec.Body.String())
	}
	var items []domain.EventDataItem
	if err := json.Unmarshal(byIDRec.Body.Bytes(), &items); err != nil || len(items) != 5 {
		t.Fatalf("unexpected /event-data/{id}: %+v err=%v", items, err)
	}

	// 5. Event-data-pivot endpoints + pf_* filtering + numeric metric validation
	missingEvName := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/event-data-pivot?period=24h", fx.websiteID), nil, fx.aliceAPIKey)
	if missingEvName.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when eventName missing on /event-data-pivot, got %d", missingEvName.Code)
	}
	pivotRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/event-data-pivot?period=24h&eventName=checkout&pf_plan=1.eq.pro", fx.websiteID), nil, fx.aliceAPIKey)
	if pivotRec.Code != http.StatusOK {
		t.Fatalf("GET /event-data-pivot = %d: %s", pivotRec.Code, pivotRec.Body.String())
	}
	var pivotResp cappedPagedResponse[domain.DataPivotRow]
	if err := json.Unmarshal(pivotRec.Body.Bytes(), &pivotResp); err != nil || pivotResp.Count != 1 || len(pivotResp.Data) != 1 {
		t.Fatalf("unexpected /event-data-pivot with pf_plan=pro: %+v err=%v", pivotResp, err)
	}
	if pivotResp.Data[0].EventID != fx.customEv1ID {
		t.Fatalf("expected customEv1ID %s, got %s", fx.customEv1ID, pivotResp.Data[0].EventID)
	}

	badMetric := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/event-data-pivot/numeric-series?period=24h&eventName=checkout&propertyName=amount&metric=bogus", fx.websiteID), nil, fx.aliceAPIKey)
	if badMetric.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bogus metric, got %d", badMetric.Code)
	}

	numStatsRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/event-data-pivot/numeric-stats?period=24h&eventName=checkout&propertyName=amount", fx.websiteID), nil, fx.aliceAPIKey)
	if numStatsRec.Code != http.StatusOK {
		t.Fatalf("GET /event-data-pivot/numeric-stats = %d: %s", numStatsRec.Code, numStatsRec.Body.String())
	}
	var numStats domain.NumericStats
	if err := json.Unmarshal(numStatsRec.Body.Bytes(), &numStats); err != nil || numStats.Total != 110 || numStats.Average != 55 {
		t.Fatalf("unexpected /event-data-pivot/numeric-stats: %+v err=%v", numStats, err)
	}

	for _, ep := range []struct {
		name string
		path string
		min  int
	}{
		{"array-series", fmt.Sprintf("/api/websites/%s/event-data-pivot/array-series?period=24h&eventName=checkout&propertyName=tags", fx.websiteID), 3},
		{"date-series", fmt.Sprintf("/api/websites/%s/event-data-pivot/date-series?period=24h&eventName=checkout&propertyName=renewalAt", fx.websiteID), 1},
		{"numeric-series avg", fmt.Sprintf("/api/websites/%s/event-data-pivot/numeric-series?period=24h&eventName=checkout&propertyName=amount&metric=avg", fx.websiteID), 1},
		{"property-series", fmt.Sprintf("/api/websites/%s/event-data-pivot/property-series?period=24h&eventName=checkout&propertyName=plan", fx.websiteID), 2},
	} {
		rec := doGet(fx.mux, ep.path, nil, fx.aliceAPIKey)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d: %s", ep.name, rec.Code, rec.Body.String())
		}
		var pts []domain.PivotSeriesPoint
		if err := json.Unmarshal(rec.Body.Bytes(), &pts); err != nil || len(pts) < ep.min {
			t.Fatalf("%s unexpected points (want >= %d): %+v err=%v", ep.name, ep.min, pts, err)
		}
	}

	edFieldsRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/event-data/fields?period=24h&eventName=checkout", fx.websiteID), nil, fx.aliceAPIKey)
	if edFieldsRec.Code != http.StatusOK {
		t.Fatalf("GET /event-data/fields = %d: %s", edFieldsRec.Code, edFieldsRec.Body.String())
	}
	var edFields []domain.EventDataFieldRow
	if err := json.Unmarshal(edFieldsRec.Body.Bytes(), &edFields); err != nil || len(edFields) != 5 {
		t.Fatalf("unexpected /event-data/fields: %+v err=%v", edFields, err)
	}

	edPropsRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/event-data/properties?period=24h", fx.websiteID), nil, fx.aliceAPIKey)
	if edPropsRec.Code != http.StatusOK {
		t.Fatalf("GET /event-data/properties = %d: %s", edPropsRec.Code, edPropsRec.Body.String())
	}
	var edProps []domain.EventDataEventRow
	if err := json.Unmarshal(edPropsRec.Body.Bytes(), &edProps); err != nil || len(edProps) != 5 {
		t.Fatalf("unexpected /event-data/properties: %+v err=%v", edProps, err)
	}
}

func TestSessionsAndSessionDataEndpoints(t *testing.T) {
	fx := seedEventSessionHTTPFixture(t)

	// 1. GET /sessions
	sessRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/sessions?period=24h&search=alice-distinct", fx.websiteID), nil, fx.aliceAPIKey)
	if sessRec.Code != http.StatusOK {
		t.Fatalf("GET /sessions = %d: %s", sessRec.Code, sessRec.Body.String())
	}
	var sessList cappedPagedResponse[domain.WebsiteSessionRow]
	if err := json.Unmarshal(sessRec.Body.Bytes(), &sessList); err != nil || sessList.Count != 2 {
		t.Fatalf("unexpected /sessions response: %+v err=%v", sessList, err)
	}

	// 2. GET /sessions/stats -> { pageviews: {value}, visitors: {value}, visits: {value}, countries: {value}, events: {value} }
	statsRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/sessions/stats?period=24h", fx.websiteID), nil, fx.aliceAPIKey)
	if statsRec.Code != http.StatusOK {
		t.Fatalf("GET /sessions/stats = %d: %s", statsRec.Code, statsRec.Body.String())
	}
	var statsResp sessionStatsDTO
	if err := json.Unmarshal(statsRec.Body.Bytes(), &statsResp); err != nil {
		t.Fatalf("decode /sessions/stats: %v", err)
	}
	if statsResp.Pageviews.Value != 2 || statsResp.Visitors.Value != 3 || statsResp.Visits.Value != 3 || statsResp.Countries.Value != 2 || statsResp.Events.Value != 2 {
		t.Fatalf("unexpected /sessions/stats: %+v", statsResp)
	}

	// 3. GET /sessions/weekly -> 7x24 matrix
	weeklyRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/sessions/weekly?period=24h&timezone=UTC", fx.websiteID), nil, fx.aliceAPIKey)
	if weeklyRec.Code != http.StatusOK {
		t.Fatalf("GET /sessions/weekly = %d: %s", weeklyRec.Code, weeklyRec.Body.String())
	}
	var matrix [7][24]int64
	if err := json.Unmarshal(weeklyRec.Body.Bytes(), &matrix); err != nil {
		t.Fatalf("decode /sessions/weekly: %v", err)
	}
	var sum int64
	for d := 0; d < 7; d++ {
		for h := 0; h < 24; h++ {
			sum += matrix[d][h]
		}
	}
	if sum == 0 {
		t.Fatalf("expected non-zero weekly traffic counts in 7x24 matrix")
	}

	// 4. GET /sessions/{sessionId} -> stitchedSessionCount = 2 for alice-distinct,
	// plus unconditional canDelete, distinctIds, stitchedSessionCount for single session & viewer.
	detailRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/sessions/%s", fx.websiteID, fx.sess1ID), nil, fx.aliceAPIKey)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("GET /sessions/{id} = %d: %s", detailRec.Code, detailRec.Body.String())
	}
	var detail domain.WebsiteSessionDetail
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode /sessions/{id}: %v", err)
	}
	if detail.StitchedSessionCount != 2 || detail.DistinctID != "alice-distinct" || detail.ReferrerDomain != "google.com" || !detail.CanDelete {
		t.Fatalf("unexpected session detail: %+v", detail)
	}

	singleRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/sessions/%s", fx.websiteID, fx.sess3ID), nil, fx.aliceAPIKey)
	if singleRec.Code != http.StatusOK {
		t.Fatalf("GET /sessions/{sess3} = %d: %s", singleRec.Code, singleRec.Body.String())
	}
	var singleRaw map[string]any
	if err := json.Unmarshal(singleRec.Body.Bytes(), &singleRaw); err != nil {
		t.Fatalf("decode /sessions/{sess3} raw: %v", err)
	}
	for _, key := range []string{"canDelete", "distinctIds", "stitchedSessionCount"} {
		if _, ok := singleRaw[key]; !ok {
			t.Fatalf("missing key %q in /sessions/{sess3} JSON: %s", key, singleRec.Body.String())
		}
	}
	if singleRaw["canDelete"] != true || singleRaw["stitchedSessionCount"] != float64(1) {
		t.Fatalf("unexpected single session raw fields: %v", singleRaw)
	}

	viewerSessRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/sessions/%s", fx.websiteID, fx.sess3ID), fx.viewerCookie, "")
	if viewerSessRec.Code != http.StatusOK {
		t.Fatalf("GET /sessions/{sess3} viewer = %d: %s", viewerSessRec.Code, viewerSessRec.Body.String())
	}
	var viewerRaw map[string]any
	if err := json.Unmarshal(viewerSessRec.Body.Bytes(), &viewerRaw); err != nil {
		t.Fatalf("decode viewer /sessions/{sess3}: %v", err)
	}
	if canDel, ok := viewerRaw["canDelete"]; !ok || canDel != false {
		t.Fatalf("expected canDelete:false for viewer, got %v (%s)", canDel, viewerSessRec.Body.String())
	}

	if badSessPage := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/sessions?period=24h&page=999999999999", fx.websiteID), nil, fx.aliceAPIKey); badSessPage.Code != http.StatusBadRequest {
		t.Fatalf("GET /sessions?page=999999999999 = %d, want 400", badSessPage.Code)
	}
	if sdValuesDT0 := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/session-data/values?period=24h&propertyName=tier&dataType=0", fx.websiteID), nil, fx.aliceAPIKey); sdValuesDT0.Code != http.StatusOK {
		t.Fatalf("GET /session-data/values?dataType=0 = %d: %s", sdValuesDT0.Code, sdValuesDT0.Body.String())
	}

	// 5. GET /sessions/{sessionId}/activity -> stitched activity includes events from sess1 + sess2
	actRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/sessions/%s/activity?period=24h", fx.websiteID, fx.sess1ID), nil, fx.aliceAPIKey)
	if actRec.Code != http.StatusOK {
		t.Fatalf("GET /sessions/{id}/activity = %d: %s", actRec.Code, actRec.Body.String())
	}
	var activity []domain.SessionActivityRow
	if err := json.Unmarshal(actRec.Body.Bytes(), &activity); err != nil || len(activity) != 3 {
		t.Fatalf("expected 3 stitched activity rows across sess1+sess2, got %+v err=%v", activity, err)
	}
	// distinctId override on /activity
	actOverrideRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/sessions/%s/activity?period=24h&distinctId=alice-distinct", fx.websiteID, fx.sess2ID), nil, fx.aliceAPIKey)
	if actOverrideRec.Code != http.StatusOK {
		t.Fatalf("GET /sessions/{id}/activity with distinctId = %d: %s", actOverrideRec.Code, actOverrideRec.Body.String())
	}
	var activityOverride []domain.SessionActivityRow
	if err := json.Unmarshal(actOverrideRec.Body.Bytes(), &activityOverride); err != nil || len(activityOverride) != 3 {
		t.Fatalf("expected 3 stitched activity rows with distinctId override, got %+v err=%v", activityOverride, err)
	}

	// 6. GET /sessions/{sessionId}/properties
	propsRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/sessions/%s/properties", fx.websiteID, fx.sess1ID), nil, fx.aliceAPIKey)
	if propsRec.Code != http.StatusOK {
		t.Fatalf("GET /sessions/{id}/properties = %d: %s", propsRec.Code, propsRec.Body.String())
	}
	var sessProps []domain.SessionDataPropertyRow
	if err := json.Unmarshal(propsRec.Body.Bytes(), &sessProps); err != nil || len(sessProps) != 5 {
		t.Fatalf("unexpected /sessions/{id}/properties: %+v err=%v", sessProps, err)
	}

	// 7. Session-data pivot, stats, series, and validation
	missingPropPivot := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/session-data-pivot?period=24h", fx.websiteID), nil, fx.aliceAPIKey)
	if missingPropPivot.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when propertyName missing on /session-data-pivot, got %d", missingPropPivot.Code)
	}
	missingPropStats := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/session-data/stats?period=24h", fx.websiteID), nil, fx.aliceAPIKey)
	if missingPropStats.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when propertyName missing on /session-data/stats, got %d", missingPropStats.Code)
	}

	sdPivotRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/session-data-pivot?period=24h&propertyName=tier&pf_seats=2.gt.10", fx.websiteID), nil, fx.aliceAPIKey)
	if sdPivotRec.Code != http.StatusOK {
		t.Fatalf("GET /session-data-pivot = %d: %s", sdPivotRec.Code, sdPivotRec.Body.String())
	}
	var sdPivot cappedPagedResponse[domain.DataPivotRow]
	if err := json.Unmarshal(sdPivotRec.Body.Bytes(), &sdPivot); err != nil || sdPivot.Count != 1 || sdPivot.Data[0].SessionID != fx.sess1ID {
		t.Fatalf("unexpected /session-data-pivot with pf_seats>10: %+v err=%v", sdPivot, err)
	}

	sdStatsRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/session-data/stats?period=24h&propertyName=tier", fx.websiteID), nil, fx.aliceAPIKey)
	if sdStatsRec.Code != http.StatusOK {
		t.Fatalf("GET /session-data/stats = %d: %s", sdStatsRec.Code, sdStatsRec.Body.String())
	}
	var sdStats []domain.SessionDataActivityStatsRow
	if err := json.Unmarshal(sdStatsRec.Body.Bytes(), &sdStats); err != nil || len(sdStats) != 2 {
		t.Fatalf("unexpected /session-data/stats: %+v err=%v", sdStats, err)
	}

	sdNumStatsRec := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/session-data/numeric-stats?period=24h&propertyName=seats", fx.websiteID), nil, fx.aliceAPIKey)
	if sdNumStatsRec.Code != http.StatusOK {
		t.Fatalf("GET /session-data/numeric-stats = %d: %s", sdNumStatsRec.Code, sdNumStatsRec.Body.String())
	}
	var sdNumStats domain.NumericStats
	if err := json.Unmarshal(sdNumStatsRec.Body.Bytes(), &sdNumStats); err != nil || sdNumStats.Total != 26 || sdNumStats.Average != 13 {
		t.Fatalf("unexpected /session-data/numeric-stats: %+v err=%v", sdNumStats, err)
	}

	for _, ep := range []struct {
		name string
		path string
		min  int
	}{
		{"session array-series", fmt.Sprintf("/api/websites/%s/session-data/array-series?period=24h&propertyName=roles", fx.websiteID), 3},
		{"session date-series", fmt.Sprintf("/api/websites/%s/session-data/date-series?period=24h&propertyName=signupAt", fx.websiteID), 1},
		{"session numeric-series sum", fmt.Sprintf("/api/websites/%s/session-data/numeric-series?period=24h&propertyName=seats&metric=sum", fx.websiteID), 1},
		{"session property-series", fmt.Sprintf("/api/websites/%s/session-data/property-series?period=24h&propertyName=tier", fx.websiteID), 2},
	} {
		rec := doGet(fx.mux, ep.path, nil, fx.aliceAPIKey)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d: %s", ep.name, rec.Code, rec.Body.String())
		}
		var pts []domain.PivotSeriesPoint
		if err := json.Unmarshal(rec.Body.Bytes(), &pts); err != nil || len(pts) < ep.min {
			t.Fatalf("%s unexpected points (want >= %d): %+v err=%v", ep.name, ep.min, pts, err)
		}
	}

	badSDMetric := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/session-data/numeric-series?period=24h&propertyName=seats&metric=invalid", fx.websiteID), nil, fx.aliceAPIKey)
	if badSDMetric.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid session-data metric, got %d", badSDMetric.Code)
	}

	// 8. Collision override via ?distinctId= on /sessions/{id}/activity
	sessCollID := uuid.New()
	sessKiosk2ID := uuid.New()
	now := time.Now().UTC()
	if err := fx.st.IngestEvents(context.Background(), []store.EventEnvelope{
		{
			EventID: uuid.New(), WebsiteID: fx.websiteID, SessionID: sessCollID, VisitID: uuid.New(), EventType: 1,
			URLPath: "/kiosk-1", Hostname: "app.example.com", CreatedAt: now.Add(-5 * time.Minute),
		},
		{
			EventID: uuid.New(), WebsiteID: fx.websiteID, SessionID: sessKiosk2ID, VisitID: uuid.New(), EventType: 1,
			URLPath: "/kiosk-2", Hostname: "app.example.com", CreatedAt: now.Add(-4 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents collision fixture: %v", err)
	}
	if err := fx.st.IngestIdentify(context.Background(), []store.IdentifyEnvelope{
		{WebsiteID: fx.websiteID, SessionID: sessCollID, DistinctID: "kiosk-user-1", CreatedAt: now.Add(-5 * time.Minute)},
		{WebsiteID: fx.websiteID, SessionID: sessCollID, DistinctID: "kiosk-user-2", CreatedAt: now.Add(-4 * time.Minute)},
		{WebsiteID: fx.websiteID, SessionID: sessKiosk2ID, DistinctID: "kiosk-user-1", CreatedAt: now.Add(-3 * time.Minute)},
	}); err != nil {
		t.Fatalf("IngestIdentify collision fixture: %v", err)
	}

	collNoOverride := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/sessions/%s/activity?period=24h", fx.websiteID, sessCollID), nil, fx.aliceAPIKey)
	if collNoOverride.Code != http.StatusOK {
		t.Fatalf("GET collided activity = %d: %s", collNoOverride.Code, collNoOverride.Body.String())
	}
	var collRows []domain.SessionActivityRow
	if err := json.Unmarshal(collNoOverride.Body.Bytes(), &collRows); err != nil || len(collRows) != 1 {
		t.Fatalf("expected 1 activity row under collision guard, got %+v err=%v", collRows, err)
	}

	collOverride := doGet(fx.mux, fmt.Sprintf("/api/websites/%s/sessions/%s/activity?period=24h&distinctId=kiosk-user-1", fx.websiteID, sessCollID), nil, fx.aliceAPIKey)
	if collOverride.Code != http.StatusOK {
		t.Fatalf("GET collided activity with distinctId override = %d: %s", collOverride.Code, collOverride.Body.String())
	}
	var overrideRows []domain.SessionActivityRow
	if err := json.Unmarshal(collOverride.Body.Bytes(), &overrideRows); err != nil || len(overrideRows) != 2 {
		t.Fatalf("expected 2 stitched activity rows with distinctId override, got %+v err=%v", overrideRows, err)
	}
}
