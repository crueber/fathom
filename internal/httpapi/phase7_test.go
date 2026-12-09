package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/service"
	"github.com/google/uuid"
)

type phase7HTTPFixture struct {
	mux         *http.ServeMux
	svc         *service.Service
	st          *service.MemStore
	alice       domain.Principal
	aliceCookie *http.Cookie
	aliceCSRF   string
	aliceAPIKey string
	memberCook  *http.Cookie
	memberCSRF  string
	viewerCook  *http.Cookie
	viewerCSRF  string
	bobCookie   *http.Cookie
	bobCSRF     string
	websiteID   uuid.UUID
	visitID     uuid.UUID
	issueID     uuid.UUID
}

func seedPhase7HTTPFixture(t *testing.T) phase7HTTPFixture {
	t.Helper()
	cfg := testConfig()
	prov := &mockOIDCProvider{configured: true}
	mux, svc, st := newTestMux(t, cfg, prov)

	aliceCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-alice-p7",
		Username: "alicep7",
		Email:    "alicep7@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	aliceCSRF := fetchCSRFToken(t, mux, aliceCookie)
	alicePrincipal, err := svc.AuthenticateSession(context.Background(), aliceCookie.Value)
	if err != nil {
		t.Fatalf("AuthenticateSession alice: %v", err)
	}

	keyRec := doReportReq(mux, http.MethodPost, "/api/me/api-keys", `{"name":"P7 Key"}`, aliceCookie, aliceCSRF, "")
	if keyRec.Code != http.StatusCreated {
		t.Fatalf("create API key failed: %d %s", keyRec.Code, keyRec.Body.String())
	}
	var keyResp struct {
		RawKey string `json:"rawKey"`
	}
	_ = json.Unmarshal(keyRec.Body.Bytes(), &keyResp)

	teamRec := doReportReq(mux, http.MethodPost, "/api/teams", `{"name":"P7 Team"}`, aliceCookie, aliceCSRF, "")
	if teamRec.Code != http.StatusCreated {
		t.Fatalf("create team failed: %d %s", teamRec.Code, teamRec.Body.String())
	}
	var teamResp struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(teamRec.Body.Bytes(), &teamResp)

	memberCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-member-p7",
		Username: "memberp7",
		Email:    "memberp7@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	memberCSRF := fetchCSRFToken(t, mux, memberCookie)
	memberPrincipal, _ := svc.AuthenticateSession(context.Background(), memberCookie.Value)
	if _, err := svc.AddTeamMember(context.Background(), alicePrincipal, teamResp.ID, memberPrincipal.User.ID, domain.TeamRoleMember); err != nil {
		t.Fatalf("AddTeamMember member: %v", err)
	}

	viewerCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-viewer-p7",
		Username: "viewerp7",
		Email:    "viewerp7@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	viewerCSRF := fetchCSRFToken(t, mux, viewerCookie)
	viewerPrincipal, _ := svc.AuthenticateSession(context.Background(), viewerCookie.Value)
	if _, err := svc.AddTeamMember(context.Background(), alicePrincipal, teamResp.ID, viewerPrincipal.User.ID, domain.TeamRoleViewOnly); err != nil {
		t.Fatalf("AddTeamMember viewer: %v", err)
	}

	bobCookie, _ := loginViaProvider(t, mux, prov, oidc.Claims{
		Issuer:   "https://id.example.com",
		Subject:  "sub-bob-p7",
		Username: "bobp7",
		Email:    "bobp7@example.com",
		Groups:   []string{"fathom-users"},
	}, "")
	bobCSRF := fetchCSRFToken(t, mux, bobCookie)

	siteBody, _ := json.Marshal(map[string]any{
		"name":   "P7 App",
		"domain": "p7.example.com",
		"teamId": teamResp.ID,
	})
	siteRec := doReportReq(mux, http.MethodPost, "/api/websites", string(siteBody), aliceCookie, aliceCSRF, "")
	if siteRec.Code != http.StatusCreated {
		t.Fatalf("create website failed: %d %s", siteRec.Code, siteRec.Body.String())
	}
	var siteResp struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(siteRec.Body.Bytes(), &siteResp)

	now := time.Now().UTC().Truncate(time.Second)
	sessionID := uuid.New()
	visitID := uuid.New()

	if err := svc.RecordReplayChunk(context.Background(), domain.ReplayChunkInput{
		ReplayID:   uuid.New(),
		WebsiteID:  siteResp.ID,
		VisitID:    visitID,
		SessionID:  sessionID,
		ChunkIndex: 0,
		EventCount: 2,
		Events:     []byte(`[{"type":"snapshot","url":"/pricing"},{"type":"click","x":10,"y":20}]`),
		StartedAt:  now.Add(-2 * time.Minute),
		EndedAt:    now.Add(-1 * time.Minute),
		CreatedAt:  now,
		Browser:    "chrome",
		OS:         "Linux",
		Device:     "desktop",
		Country:    "US",
	}); err != nil {
		t.Fatalf("RecordReplayChunk: %v", err)
	}

	if err := svc.RecordHeatmapEvents(context.Background(), []domain.HeatmapEventInput{
		{
			HeatmapID: uuid.New(), WebsiteID: siteResp.ID, SessionID: sessionID, VisitID: visitID,
			EventType: domain.HeatmapEventClick, URLPath: "/pricing", X: 100, Y: 200,
			ViewportW: 1000, ViewportH: 800, Selector: "button.buy", Device: "desktop", CreatedAt: now,
		},
		{
			HeatmapID: uuid.New(), WebsiteID: siteResp.ID, SessionID: sessionID, VisitID: visitID,
			EventType: domain.HeatmapEventScroll, URLPath: "/pricing", ScrollPct: 80,
			ViewportW: 1000, ViewportH: 800, Device: "desktop", CreatedAt: now,
		},
	}); err != nil {
		t.Fatalf("RecordHeatmapEvents: %v", err)
	}

	issue, _, err := svc.IngestError(context.Background(), service.RawErrorInput{
		WebsiteID:   siteResp.ID,
		SessionID:   &sessionID,
		VisitID:     &visitID,
		URLPath:     "/pricing",
		Browser:     "chrome",
		OS:          "Linux",
		Device:      "desktop",
		Country:     "US",
		ErrorType:   "TypeError",
		Message:     "Cannot read properties of undefined",
		Stack:       "TypeError: boom\n    at buy (https://p7.example.com/app.js:10:5)",
		Environment: "production",
		Release:     "1.0.0",
		Severity:    "error",
		Now:         now,
	})
	if err != nil {
		t.Fatalf("IngestError: %v", err)
	}

	return phase7HTTPFixture{
		mux:         mux,
		svc:         svc,
		st:          st,
		alice:       alicePrincipal,
		aliceCookie: aliceCookie,
		aliceCSRF:   aliceCSRF,
		aliceAPIKey: keyResp.RawKey,
		memberCook:  memberCookie,
		memberCSRF:  memberCSRF,
		viewerCook:  viewerCookie,
		viewerCSRF:  viewerCSRF,
		bobCookie:   bobCookie,
		bobCSRF:     bobCSRF,
		websiteID:   siteResp.ID,
		visitID:     visitID,
		issueID:     issue.ID,
	}
}

func TestPhase7PublicRecorderConfigAndAuthRBAC(t *testing.T) {
	f := seedPhase7HTTPFixture(t)

	// 1. Public unauthenticated OPTIONS & GET /api/websites/{id}/recorder
	optReq := httptest.NewRequest(http.MethodOptions, "/api/websites/"+f.websiteID.String()+"/recorder", nil)
	optRec := httptest.NewRecorder()
	f.mux.ServeHTTP(optRec, optReq)
	if optRec.Code != http.StatusNoContent || optRec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("unexpected public recorder OPTIONS: %d %+v", optRec.Code, optRec.Header())
	}

	pubReq := httptest.NewRequest(http.MethodGet, "/api/websites/"+f.websiteID.String()+"/recorder", nil)
	pubRec := httptest.NewRecorder()
	f.mux.ServeHTTP(pubRec, pubReq)
	if pubRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for public recorder config, got %d %s", pubRec.Code, pubRec.Body.String())
	}
	if cc := pubRec.Header().Get("Cache-Control"); cc != "public, max-age=300" {
		t.Fatalf("expected Cache-Control public, max-age=300, got %q", cc)
	}
	if acao := pubRec.Header().Get("Access-Control-Allow-Origin"); acao != "*" {
		t.Fatalf("expected Access-Control-Allow-Origin *, got %q", acao)
	}
	var pubCfg domain.RecorderPublicConfig
	if err := json.Unmarshal(pubRec.Body.Bytes(), &pubCfg); err != nil || pubCfg.Enabled {
		t.Fatalf("unexpected default public config: %+v err=%v", pubCfg, err)
	}

	// Non-existent website -> 404
	notFoundReq := httptest.NewRequest(http.MethodGet, "/api/websites/"+uuid.NewString()+"/recorder", nil)
	notFoundRec := httptest.NewRecorder()
	f.mux.ServeHTTP(notFoundRec, notFoundReq)
	if notFoundRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown website recorder config, got %d", notFoundRec.Code)
	}

	// 2. Authenticated recorder config GET + PATCH (CSRF & RBAC)
	base := "/api/websites/" + f.websiteID.String()
	// Missing CSRF on PATCH -> 403
	noCSRFRec := doReportReq(f.mux, http.MethodPatch, base+"/recorder", `{"recorderEnabled":true}`, f.aliceCookie, "", "")
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF, got %d", noCSRFRec.Code)
	}
	// Viewer cannot PATCH -> 403, Outsider -> 404
	if rec := doReportReq(f.mux, http.MethodPatch, base+"/recorder", `{"recorderEnabled":true}`, f.viewerCook, f.viewerCSRF, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected viewer 403 on PATCH recorder, got %d", rec.Code)
	}
	if rec := doReportReq(f.mux, http.MethodPatch, base+"/recorder", `{"recorderEnabled":true}`, f.bobCookie, f.bobCSRF, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("expected outsider 404 on PATCH recorder, got %d", rec.Code)
	}

	// Manager updates recorder config
	patchRec := doReportReq(f.mux, http.MethodPatch, base+"/recorder", `{"recorderEnabled":true,"maskLevel":"strict","sampleRate":0.5}`, f.aliceCookie, f.aliceCSRF, "")
	if patchRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on PATCH recorder, got %d %s", patchRec.Code, patchRec.Body.String())
	}
	cfgGetRec := doReportReq(f.mux, http.MethodGet, base+"/recorder/config", "", f.viewerCook, "", "")
	if cfgGetRec.Code != http.StatusOK || !strings.Contains(cfgGetRec.Body.String(), `"strict"`) {
		t.Fatalf("unexpected GET /recorder/config: %d %s", cfgGetRec.Code, cfgGetRec.Body.String())
	}

	// Manager sets explicit sampleRate: 0 and heatmapSampleRate: 0 -> preserved as 0
	patchZeroRec := doReportReq(f.mux, http.MethodPatch, base+"/recorder", `{"recorderEnabled":true,"sampleRate":0,"heatmapSampleRate":0}`, f.aliceCookie, f.aliceCSRF, "")
	if patchZeroRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on PATCH zero sample rates, got %d %s", patchZeroRec.Code, patchZeroRec.Body.String())
	}
	var zeroDTO struct {
		ReplayConfig domain.ReplayConfig `json:"replayConfig"`
	}
	if err := json.Unmarshal(patchZeroRec.Body.Bytes(), &zeroDTO); err != nil {
		t.Fatalf("unmarshal PATCH zero response: %v", err)
	}
	if zeroDTO.ReplayConfig.SampleRate != 0 || zeroDTO.ReplayConfig.HeatmapSampleRate != 0 {
		t.Fatalf("expected explicit 0 sample rates preserved, got %+v", zeroDTO.ReplayConfig)
	}
	pubZeroReq := httptest.NewRequest(http.MethodGet, base+"/recorder", nil)
	pubZeroRec := httptest.NewRecorder()
	f.mux.ServeHTTP(pubZeroRec, pubZeroReq)
	var pubZeroCfg domain.RecorderPublicConfig
	if err := json.Unmarshal(pubZeroRec.Body.Bytes(), &pubZeroCfg); err != nil {
		t.Fatalf("unmarshal public zero config: %v", err)
	}
	if pubZeroCfg.SampleRate != 0 || pubZeroCfg.HeatmapSampleRate != 0 {
		t.Fatalf("expected public config to preserve explicit 0 sample rates, got %+v", pubZeroCfg)
	}

	// 3. Replays endpoints + RBAC + CSRF
	listRepRec := doReportReq(f.mux, http.MethodGet, base+"/replays?device=desktop&page=1&pageSize=10", "", f.viewerCook, "", "")
	if listRepRec.Code != http.StatusOK || !strings.Contains(listRepRec.Body.String(), f.visitID.String()) {
		t.Fatalf("unexpected GET /replays: %d %s", listRepRec.Code, listRepRec.Body.String())
	}
	if rec := doReportReq(f.mux, http.MethodGet, base+"/replays", "", f.bobCookie, "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("expected outsider 404 on GET /replays, got %d", rec.Code)
	}

	getRepRec := doReportReq(f.mux, http.MethodGet, base+"/replays/"+f.visitID.String(), "", f.viewerCook, "", "")
	if getRepRec.Code != http.StatusOK || !strings.Contains(getRepRec.Body.String(), `"snapshot"`) {
		t.Fatalf("unexpected GET /replays/{id}: %d %s", getRepRec.Code, getRepRec.Body.String())
	}

	// Viewer cannot save replay (403); member can save & unsave (200)
	if rec := doReportReq(f.mux, http.MethodPost, base+"/replays/"+f.visitID.String()+"/save", `{"name":"Bug"}`, f.viewerCook, f.viewerCSRF, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected viewer 403 on save replay, got %d", rec.Code)
	}
	saveRec := doReportReq(f.mux, http.MethodPost, base+"/replays/"+f.visitID.String()+"/save", `{"name":"Checkout crash","notes":"Repro steps"}`, f.memberCook, f.memberCSRF, "")
	if saveRec.Code != http.StatusOK {
		t.Fatalf("expected member 200 on save replay, got %d %s", saveRec.Code, saveRec.Body.String())
	}
	savedOnlyRec := doReportReq(f.mux, http.MethodGet, base+"/replays?savedOnly=true", "", f.viewerCook, "", "")
	if savedOnlyRec.Code != http.StatusOK || !strings.Contains(savedOnlyRec.Body.String(), "Checkout crash") {
		t.Fatalf("expected saved replay in savedOnly=true query: %d %s", savedOnlyRec.Code, savedOnlyRec.Body.String())
	}
	unsaveRec := doReportReq(f.mux, http.MethodDelete, base+"/replays/"+f.visitID.String()+"/save", "", f.memberCook, f.memberCSRF, "")
	if unsaveRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on unsave replay, got %d %s", unsaveRec.Code, unsaveRec.Body.String())
	}

	// Member cannot delete replay (403); manager (via API key without CSRF) can delete (200)
	if rec := doReportReq(f.mux, http.MethodDelete, base+"/replays/"+f.visitID.String(), "", f.memberCook, f.memberCSRF, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected member 403 on delete replay, got %d", rec.Code)
	}
	delRepRec := doReportReq(f.mux, http.MethodDelete, base+"/replays/"+f.visitID.String(), "", nil, "", f.aliceAPIKey)
	if delRepRec.Code != http.StatusOK {
		t.Fatalf("expected manager API key 200 on delete replay, got %d %s", delRepRec.Code, delRepRec.Body.String())
	}

	// 4. Heatmaps endpoints
	hmPagesRec := doReportReq(f.mux, http.MethodGet, base+"/heatmaps/pages?device=desktop", "", f.viewerCook, "", "")
	if hmPagesRec.Code != http.StatusOK || !strings.Contains(hmPagesRec.Body.String(), "/pricing") {
		t.Fatalf("unexpected GET /heatmaps/pages: %d %s", hmPagesRec.Code, hmPagesRec.Body.String())
	}
	hmSumRec := doReportReq(f.mux, http.MethodGet, base+"/heatmaps?urlPath=/pricing&device=desktop", "", f.viewerCook, "", "")
	if hmSumRec.Code != http.StatusOK || !strings.Contains(hmSumRec.Body.String(), `"totalClicks":1`) {
		t.Fatalf("unexpected GET /heatmaps: %d %s", hmSumRec.Code, hmSumRec.Body.String())
	}

	// 5. Errors endpoints + RBAC + CSRF
	errListRec := doReportReq(f.mux, http.MethodGet, base+"/errors?status=unresolved&search=undefined", "", f.viewerCook, "", "")
	if errListRec.Code != http.StatusOK || !strings.Contains(errListRec.Body.String(), f.issueID.String()) {
		t.Fatalf("unexpected GET /errors: %d %s", errListRec.Code, errListRec.Body.String())
	}
	errStatsRec := doReportReq(f.mux, http.MethodGet, base+"/errors/stats", "", f.viewerCook, "", "")
	if errStatsRec.Code != http.StatusOK || !strings.Contains(errStatsRec.Body.String(), `"totalIssues":1`) {
		t.Fatalf("unexpected GET /errors/stats: %d %s", errStatsRec.Code, errStatsRec.Body.String())
	}
	errSeriesRec := doReportReq(f.mux, http.MethodGet, base+"/errors/series?unit=day&timezone=UTC&issueId="+f.issueID.String(), "", f.viewerCook, "", "")
	if errSeriesRec.Code != http.StatusOK || !strings.Contains(errSeriesRec.Body.String(), `"y":1`) {
		t.Fatalf("unexpected GET /errors/series: %d %s", errSeriesRec.Code, errSeriesRec.Body.String())
	}
	errGetRec := doReportReq(f.mux, http.MethodGet, base+"/errors/"+f.issueID.String(), "", f.viewerCook, "", "")
	if errGetRec.Code != http.StatusOK || !strings.Contains(errGetRec.Body.String(), `"TypeError"`) {
		t.Fatalf("unexpected GET /errors/{id}: %d %s", errGetRec.Code, errGetRec.Body.String())
	}
	errEventsRec := doReportReq(f.mux, http.MethodGet, base+"/errors/"+f.issueID.String()+"/events?page=1&pageSize=10", "", f.viewerCook, "", "")
	if errEventsRec.Code != http.StatusOK || !strings.Contains(errEventsRec.Body.String(), `"count":1`) {
		t.Fatalf("unexpected GET /errors/{id}/events: %d %s", errEventsRec.Code, errEventsRec.Body.String())
	}

	// Viewer cannot PATCH error status (403); member can (200)
	if rec := doReportReq(f.mux, http.MethodPatch, base+"/errors/"+f.issueID.String(), `{"status":"resolved"}`, f.viewerCook, f.viewerCSRF, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected viewer 403 on PATCH error issue, got %d", rec.Code)
	}
	patchErrRec := doReportReq(f.mux, http.MethodPatch, base+"/errors/"+f.issueID.String(), `{"status":"resolved"}`, f.memberCook, f.memberCSRF, "")
	if patchErrRec.Code != http.StatusOK || !strings.Contains(patchErrRec.Body.String(), `"resolved"`) {
		t.Fatalf("expected member 200 on PATCH error issue, got %d %s", patchErrRec.Code, patchErrRec.Body.String())
	}

	// Member cannot DELETE error issue (403); manager can (200)
	if rec := doReportReq(f.mux, http.MethodDelete, base+"/errors/"+f.issueID.String(), "", f.memberCook, f.memberCSRF, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected member 403 on DELETE error issue, got %d", rec.Code)
	}
	delErrRec := doReportReq(f.mux, http.MethodDelete, base+"/errors/"+f.issueID.String(), "", f.aliceCookie, f.aliceCSRF, "")
	if delErrRec.Code != http.StatusOK {
		t.Fatalf("expected manager 200 on DELETE error issue, got %d %s", delErrRec.Code, delErrRec.Body.String())
	}

	// 6. WriteError sets Retry-After: 60 for domain.ErrRateLimited
	rlRec := httptest.NewRecorder()
	WriteError(rlRec, domain.ErrRateLimited)
	if rlRec.Code != http.StatusTooManyRequests || rlRec.Header().Get("Retry-After") != "60" {
		t.Fatalf("expected 429 Retry-After: 60 from WriteError, got %d retry=%q", rlRec.Code, rlRec.Header().Get("Retry-After"))
	}
}

func TestPhase7AuthAndCrossTenantRBACMatrix(t *testing.T) {
	f := seedPhase7HTTPFixture(t)
	base := "/api/websites/" + f.websiteID.String()

	endpoints := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"GET recorder config", http.MethodGet, base + "/recorder/config", ""},
		{"PATCH recorder config", http.MethodPatch, base + "/recorder", `{"recorderEnabled":true}`},
		{"GET replays list", http.MethodGet, base + "/replays", ""},
		{"GET replay detail", http.MethodGet, base + "/replays/" + f.visitID.String(), ""},
		{"POST replay save", http.MethodPost, base + "/replays/" + f.visitID.String() + "/save", `{"name":"x"}`},
		{"DELETE replay unsave", http.MethodDelete, base + "/replays/" + f.visitID.String() + "/save", ""},
		{"DELETE replay", http.MethodDelete, base + "/replays/" + f.visitID.String(), ""},
		{"GET heatmap pages", http.MethodGet, base + "/heatmaps/pages", ""},
		{"GET heatmap summary", http.MethodGet, base + "/heatmaps", ""},
		{"GET errors list", http.MethodGet, base + "/errors", ""},
		{"GET errors stats", http.MethodGet, base + "/errors/stats", ""},
		{"GET errors series", http.MethodGet, base + "/errors/series", ""},
		{"GET error issue", http.MethodGet, base + "/errors/" + f.issueID.String(), ""},
		{"PATCH error issue", http.MethodPatch, base + "/errors/" + f.issueID.String(), `{"status":"resolved"}`},
		{"DELETE error issue", http.MethodDelete, base + "/errors/" + f.issueID.String(), ""},
		{"GET error issue events", http.MethodGet, base + "/errors/" + f.issueID.String() + "/events", ""},
	}

	for _, ep := range endpoints {
		t.Run("unauthenticated_401_"+ep.name, func(t *testing.T) {
			rec := doReportReq(f.mux, ep.method, ep.path, ep.body, nil, "", "")
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s without auth: expected 401, got %d %s", ep.method, ep.path, rec.Code, rec.Body.String())
			}
		})

		t.Run("outsider_404_"+ep.name, func(t *testing.T) {
			rec := doReportReq(f.mux, ep.method, ep.path, ep.body, f.bobCookie, f.bobCSRF, "")
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s as outsider: expected 404, got %d %s", ep.method, ep.path, rec.Code, rec.Body.String())
			}
		})
	}
}
