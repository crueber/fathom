package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type mcpTestFixture struct {
	mux         *http.ServeMux
	svc         *service.Service
	st          *service.MemStore
	alice       domain.Principal
	aliceKey    string
	aliceCookie string
	viewerKey   string
	bobKey      string
	siteID      uuid.UUID
	sessionID   uuid.UUID
	funnelID    uuid.UUID
	goalID      uuid.UUID
}

func setupMCPFixture(t *testing.T, enabled bool) mcpTestFixture {
	t.Helper()
	st := service.NewMemStore()
	cfg := config.Config{
		BaseURL:       "http://localhost:8080",
		AppSecret:     "mcp-test-secret-0123456789abcdef",
		SessionHours:  24,
		DefaultLocale: "en-US",
		MCPEnabled:    enabled,
		OIDC: config.OIDCConfig{
			Issuer:        "https://id.example.com",
			ClientID:      "fathom",
			AdminGroup:    "fathom-admins",
			UserGroup:     "fathom-users",
			ViewerGroup:   "fathom-viewers",
			TeamPrefix:    "fathom-team-",
			AutoProvision: true,
		},
	}
	svc := service.New(st, cfg)
	ctx := context.Background()

	aliceRes, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:      "https://id.example.com",
		Subject:     "sub-alice-mcp",
		Username:    "alicemcp",
		Email:       "alice@mcp.test",
		DisplayName: "Alice MCP",
		Groups:      []string{"fathom-users"},
	}, "127.0.0.1", "TestUA")
	if err != nil {
		t.Fatalf("CompleteOIDCLogin alice: %v", err)
	}
	alice := domain.Principal{
		User:       aliceRes.User,
		AuthMethod: domain.AuthSession,
		SessionID:  aliceRes.Session.ID,
		CSRFToken:  aliceRes.Session.CSRFToken,
	}
	aliceKey, err := svc.CreateAPIKey(ctx, alice, "Alice MCP Key", nil)
	if err != nil {
		t.Fatalf("CreateAPIKey alice: %v", err)
	}

	bobRes, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:      "https://id.example.com",
		Subject:     "sub-bob-mcp",
		Username:    "bobmcp",
		Email:       "bob@mcp.test",
		DisplayName: "Bob MCP",
		Groups:      []string{"fathom-users"},
	}, "127.0.0.1", "TestUA")
	if err != nil {
		t.Fatalf("CompleteOIDCLogin bob: %v", err)
	}
	bob := domain.Principal{
		User:       bobRes.User,
		AuthMethod: domain.AuthSession,
		SessionID:  bobRes.Session.ID,
		CSRFToken:  bobRes.Session.CSRFToken,
	}
	bobKey, err := svc.CreateAPIKey(ctx, bob, "Bob MCP Key", nil)
	if err != nil {
		t.Fatalf("CreateAPIKey bob: %v", err)
	}

	site, err := svc.CreateWebsite(ctx, alice, "MCP Site", "mcp.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}

	team, err := svc.CreateTeam(ctx, alice, "MCP Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	teamSite, err := svc.CreateWebsite(ctx, alice, "MCP Team Site", "team.example.com", &team.ID)
	if err != nil {
		t.Fatalf("CreateWebsite team: %v", err)
	}
	_ = teamSite

	viewerRes, err := svc.CompleteOIDCLogin(ctx, oidc.Claims{
		Issuer:      "https://id.example.com",
		Subject:     "sub-viewer-mcp",
		Username:    "viewermcp",
		Email:       "viewer@mcp.test",
		DisplayName: "Viewer MCP",
		Groups:      []string{"fathom-users"},
	}, "127.0.0.1", "TestUA")
	if err != nil {
		t.Fatalf("CompleteOIDCLogin viewer: %v", err)
	}
	viewer := domain.Principal{
		User:       viewerRes.User,
		AuthMethod: domain.AuthSession,
		SessionID:  viewerRes.Session.ID,
		CSRFToken:  viewerRes.Session.CSRFToken,
	}
	if _, err := svc.AddTeamMember(ctx, alice, team.ID, viewer.User.ID, domain.TeamRoleViewOnly); err != nil {
		t.Fatalf("AddTeamMember viewer: %v", err)
	}
	viewerKey, err := svc.CreateAPIKey(ctx, viewer, "Viewer MCP Key", nil)
	if err != nil {
		t.Fatalf("CreateAPIKey viewer: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	sessionID := uuid.New()
	visitID := uuid.New()
	lcpVal := 1234.0
	strPlan := "pro"

	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessionID, VisitID: visitID,
			EventType: 1, URLPath: "/home", Hostname: "mcp.example.com",
			Browser: "chrome", OS: "Linux", Device: "desktop", Country: "US",
			CreatedAt: now.Add(-10 * time.Minute),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessionID, VisitID: visitID,
			EventType: 2, EventName: "purchase", URLPath: "/checkout", Hostname: "mcp.example.com",
			Browser: "chrome", OS: "Linux", Device: "desktop", Country: "US",
			Properties: []store.DataProperty{{Key: "plan", StringValue: &strPlan, DataType: store.DataTypeString}},
			Revenue:    &store.RevenueRecord{EventName: "purchase", Currency: "USD", Amount: 99.5},
			CreatedAt:  now.Add(-5 * time.Minute),
		},
		{
			EventID: uuid.New(), WebsiteID: site.ID, SessionID: sessionID, VisitID: visitID,
			EventType: 5, URLPath: "/home", Hostname: "mcp.example.com",
			LCP: &lcpVal, Browser: "chrome", OS: "Linux", Device: "desktop", Country: "US",
			CreatedAt: now.Add(-4 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}

	funnel, err := svc.CreateFunnel(ctx, alice, site.ID, "Checkout Funnel", "", domain.FunnelParameters{
		Window: 60,
		Steps: []domain.FunnelStep{
			{Type: "path", Value: "/home"},
			{Type: "event", Value: "purchase"},
		},
	})
	if err != nil {
		t.Fatalf("CreateFunnel: %v", err)
	}

	goal, err := svc.CreateGoal(ctx, alice, site.ID, "Purchase Goal", "", domain.GoalParameters{
		Type:  "event",
		Value: "purchase",
	})
	if err != nil {
		t.Fatalf("CreateGoal: %v", err)
	}

	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		ReplayID:   uuid.New(),
		WebsiteID:  site.ID,
		VisitID:    visitID,
		SessionID:  sessionID,
		ChunkIndex: 0,
		EventCount: 1,
		Events:     []byte(`[{"type":"snapshot","url":"/home"}]`),
		StartedAt:  now.Add(-10 * time.Minute),
		EndedAt:    now.Add(-9 * time.Minute),
		CreatedAt:  now,
		Browser:    "chrome",
		OS:         "Linux",
		Device:     "desktop",
		Country:    "US",
	}); err != nil {
		t.Fatalf("RecordReplayChunk: %v", err)
	}

	if _, _, err := svc.IngestError(ctx, service.RawErrorInput{
		WebsiteID: site.ID,
		SessionID: &sessionID,
		VisitID:   &visitID,
		URLPath:   "/checkout",
		ErrorType: "ReferenceError",
		Message:   "x is not defined",
		Now:       now,
	}); err != nil {
		t.Fatalf("IngestError: %v", err)
	}

	mux := http.NewServeMux()
	Register(mux, svc, cfg, "1.2.3-test")

	return mcpTestFixture{
		mux:         mux,
		svc:         svc,
		st:          st,
		alice:       alice,
		aliceKey:    aliceKey.RawKey,
		aliceCookie: aliceRes.RawSessionToken,
		viewerKey:   viewerKey.RawKey,
		bobKey:      bobKey.RawKey,
		siteID:      site.ID,
		sessionID:   sessionID,
		funnelID:    funnel.ID,
		goalID:      goal.ID,
	}
}

func doMCPReq(mux *http.ServeMux, method, bearer string, cookie string, body string) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body != "" {
		reader = bytes.NewReader([]byte(body))
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "/mcp", reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "fathom_session", Value: cookie})
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestMCPDisabledReturns404(t *testing.T) {
	f := setupMCPFixture(t, false)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete, http.MethodOptions} {
		rec := doMCPReq(f.mux, method, f.aliceKey, "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 when MCPEnabled=false on %s /mcp, got %d", method, rec.Code)
		}
	}
}

func TestMCPAuthBearerOnlyAndSessionCookiesRejected(t *testing.T) {
	f := setupMCPFixture(t, true)

	// OPTIONS returns 204 without auth
	optRec := doMCPReq(f.mux, http.MethodOptions, "", "", "")
	if optRec.Code != http.StatusNoContent || optRec.Header().Get("Allow") != "POST, DELETE, OPTIONS" {
		t.Fatalf("unexpected OPTIONS /mcp: code=%d allow=%q", optRec.Code, optRec.Header().Get("Allow"))
	}
	if optRec.Header().Get("Access-Control-Allow-Origin") == "*" {
		t.Fatal("OPTIONS /mcp must never emit wildcard Access-Control-Allow-Origin")
	}

	assert401 := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: expected 401, got %d %s", name, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("WWW-Authenticate"); got != `Bearer realm="Fathom MCP"` {
			t.Fatalf("%s: expected WWW-Authenticate header, got %q", name, got)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("%s: expected Cache-Control: no-store, got %q", name, cc)
		}
	}

	assert401("no-auth POST", doMCPReq(f.mux, http.MethodPost, "", "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	assert401("cookie-only POST", doMCPReq(f.mux, http.MethodPost, "", f.aliceCookie, `{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	assert401("cookie-only GET", doMCPReq(f.mux, http.MethodGet, "", f.aliceCookie, ""))
	assert401("non-fathom bearer", doMCPReq(f.mux, http.MethodPost, "not_a_fathom_key", "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	assert401("invalid fathom bearer", doMCPReq(f.mux, http.MethodPost, "fathom_invalid_key_12345", "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`))
}

func TestMCPHandshakeToolsListAll23AndRBAC(t *testing.T) {
	f := setupMCPFixture(t, true)

	// GET /mcp -> 405 Method Not Allowed with Allow: POST, DELETE, OPTIONS and Cache-Control: no-store
	getRec := doMCPReq(f.mux, http.MethodGet, f.aliceKey, "", "")
	if getRec.Code != http.StatusMethodNotAllowed ||
		getRec.Header().Get("Allow") != "POST, DELETE, OPTIONS" ||
		getRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 405 Allow: POST, DELETE, OPTIONS on GET /mcp, got %d allow=%q cc=%q %s",
			getRec.Code, getRec.Header().Get("Allow"), getRec.Header().Get("Cache-Control"), getRec.Body.String())
	}

	// DELETE /mcp
	delRec := doMCPReq(f.mux, http.MethodDelete, f.aliceKey, "", "")
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on DELETE /mcp, got %d", delRec.Code)
	}

	// initialize
	initRec := doMCPReq(f.mux, http.MethodPost, f.aliceKey, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initialize failed: %d %s", initRec.Code, initRec.Body.String())
	}
	var initResp struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
			ServerInfo      struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(initRec.Body.Bytes(), &initResp); err != nil {
		t.Fatalf("unmarshal initialize: %v", err)
	}
	if initResp.Result.ProtocolVersion != "2025-03-26" || initResp.Result.ServerInfo.Name != "fathom-mcp" || initResp.Result.ServerInfo.Version != "1.2.3-test" {
		t.Fatalf("unexpected initialize result: %+v", initResp.Result)
	}

	// notifications/initialized -> 202
	notifRec := doMCPReq(f.mux, http.MethodPost, f.aliceKey, "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if notifRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on notification, got %d", notifRec.Code)
	}

	// ping
	pingRec := doMCPReq(f.mux, http.MethodPost, f.aliceKey, "", `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if pingRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on ping, got %d", pingRec.Code)
	}

	// tools/list -> exact 23 read-only tools
	listRec := doMCPReq(f.mux, http.MethodPost, f.aliceKey, "", `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	if listRec.Code != http.StatusOK {
		t.Fatalf("tools/list failed: %d %s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Result struct {
			Tools []ToolDefinition `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	expectedTools := []string{
		"list_websites", "get_website", "get_website_stats", "get_pageviews",
		"get_metrics", "get_realtime", "get_date_range", "list_events",
		"get_event_data_properties", "list_sessions", "get_session_details",
		"get_session_activity", "list_funnels", "get_funnel_stats",
		"list_goals", "get_goal_stats", "get_retention", "get_journeys",
		"get_attribution", "get_revenue_stats", "get_performance_stats",
		"list_errors", "list_replays",
	}
	if len(listResp.Result.Tools) != len(expectedTools) {
		t.Fatalf("expected %d tools, got %d", len(expectedTools), len(listResp.Result.Tools))
	}
	gotNames := make(map[string]bool, len(listResp.Result.Tools))
	for _, tl := range listResp.Result.Tools {
		gotNames[tl.Name] = true
		if len(tl.InputSchema) == 0 {
			t.Fatalf("tool %q missing inputSchema", tl.Name)
		}
	}
	for _, want := range expectedTools {
		if !gotNames[want] {
			t.Fatalf("missing expected tool %q", want)
		}
	}

	// Invoke all 23 tools via tools/call using Alice's Bearer API key
	callCases := []struct {
		name string
		args map[string]any
	}{
		{"list_websites", map[string]any{}},
		{"get_website", map[string]any{"websiteId": f.siteID.String()}},
		{"get_website_stats", map[string]any{"websiteId": f.siteID.String(), "period": "24h"}},
		{"get_pageviews", map[string]any{"websiteId": f.siteID.String(), "period": "24h", "unit": "hour"}},
		{"get_metrics", map[string]any{"websiteId": f.siteID.String(), "type": "path"}},
		{"get_realtime", map[string]any{"websiteId": f.siteID.String()}},
		{"get_date_range", map[string]any{"websiteId": f.siteID.String()}},
		{"list_events", map[string]any{"websiteId": f.siteID.String()}},
		{"get_event_data_properties", map[string]any{"websiteId": f.siteID.String()}},
		{"list_sessions", map[string]any{"websiteId": f.siteID.String()}},
		{"get_session_details", map[string]any{"websiteId": f.siteID.String(), "sessionId": f.sessionID.String()}},
		{"get_session_activity", map[string]any{"websiteId": f.siteID.String(), "sessionId": f.sessionID.String()}},
		{"list_funnels", map[string]any{"websiteId": f.siteID.String()}},
		{"get_funnel_stats", map[string]any{"websiteId": f.siteID.String(), "funnelId": f.funnelID.String()}},
		{"list_goals", map[string]any{"websiteId": f.siteID.String()}},
		{"get_goal_stats", map[string]any{"websiteId": f.siteID.String(), "goalId": f.goalID.String()}},
		{"get_retention", map[string]any{"websiteId": f.siteID.String()}},
		{"get_journeys", map[string]any{"websiteId": f.siteID.String(), "steps": 2}},
		{"get_attribution", map[string]any{"websiteId": f.siteID.String(), "model": "first-click", "type": "event", "step": "purchase"}},
		{"get_revenue_stats", map[string]any{"websiteId": f.siteID.String(), "currency": "USD"}},
		{"get_performance_stats", map[string]any{"websiteId": f.siteID.String(), "metric": "lcp"}},
		{"list_errors", map[string]any{"websiteId": f.siteID.String()}},
		{"list_replays", map[string]any{"websiteId": f.siteID.String()}},
	}

	for i, tc := range callCases {
		payload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      100 + i,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      tc.name,
				"arguments": tc.args,
			},
		})
		rec := doMCPReq(f.mux, http.MethodPost, f.aliceKey, "", string(payload))
		if rec.Code != http.StatusOK {
			t.Fatalf("tool %s HTTP status %d: %s", tc.name, rec.Code, rec.Body.String())
		}
		var resp struct {
			Error  *rpcError       `json:"error"`
			Result *toolCallResult `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("tool %s unmarshal: %v", tc.name, err)
		}
		if resp.Error != nil || resp.Result == nil || resp.Result.IsError || len(resp.Result.Content) != 1 || resp.Result.Content[0].Text == "" {
			t.Fatalf("tool %s unexpected result: error=%+v result=%+v", tc.name, resp.Error, resp.Result)
		}
	}

	// RBAC check: Bob's API key cannot see Alice's site
	bobListPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      200,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "list_websites",
			"arguments": map[string]any{},
		},
	})
	bobListRec := doMCPReq(f.mux, http.MethodPost, f.bobKey, "", string(bobListPayload))
	var bobListResp struct {
		Result toolCallResult `json:"result"`
	}
	_ = json.Unmarshal(bobListRec.Body.Bytes(), &bobListResp)
	if bobListResp.Result.IsError || bobListResp.Result.Content[0].Text != "[]" {
		t.Fatalf("expected Bob list_websites to return [], got %+v", bobListResp.Result)
	}

	bobGetPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      201,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "get_website_stats",
			"arguments": map[string]any{"websiteId": f.siteID.String()},
		},
	})
	bobGetRec := doMCPReq(f.mux, http.MethodPost, f.bobKey, "", string(bobGetPayload))
	var bobGetResp struct {
		Result toolCallResult `json:"result"`
	}
	_ = json.Unmarshal(bobGetRec.Body.Bytes(), &bobGetResp)
	if !bobGetResp.Result.IsError || bobGetResp.Result.Content[0].Text != "not found" {
		t.Fatalf("expected Bob get_website_stats on Alice site to fail RBAC with 'not found', got %+v", bobGetResp.Result)
	}
}

func TestMCPConformanceErrorsBatchNullIDRateLimitAndRBAC(t *testing.T) {
	f := setupMCPFixture(t, true)

	// 1. Strict CORS: configured BaseURL allowed, evil origin omitted, never '*'
	allowedOptReq := httptest.NewRequest(http.MethodOptions, "/mcp", nil)
	allowedOptReq.Header.Set("Origin", "http://localhost:8080")
	allowedOptRec := httptest.NewRecorder()
	f.mux.ServeHTTP(allowedOptRec, allowedOptReq)
	if allowedOptRec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:8080" {
		t.Fatalf("expected configured Origin allowed, got %q", allowedOptRec.Header().Get("Access-Control-Allow-Origin"))
	}

	evilOptReq := httptest.NewRequest(http.MethodOptions, "/mcp", nil)
	evilOptReq.Header.Set("Origin", "https://evil.example.com")
	evilOptRec := httptest.NewRecorder()
	f.mux.ServeHTTP(evilOptRec, evilOptReq)
	if acao := evilOptRec.Header().Get("Access-Control-Allow-Origin"); acao != "" {
		t.Fatalf("expected evil Origin to omit Access-Control-Allow-Origin, got %q", acao)
	}

	// 2. JSON-RPC error matrix: -32700, -32600, -32601, -32602, 413
	errorCases := []struct {
		name       string
		body       string
		wantHTTP   int
		wantRPCErr int
	}{
		{"malformed JSON -> -32700", `{bad json`, http.StatusBadRequest, -32700},
		{"empty body -> -32700", `   `, http.StatusBadRequest, -32700},
		{"empty batch [] -> -32600", `[]`, http.StatusBadRequest, -32600},
		{"invalid jsonrpc version -> -32600", `{"jsonrpc":"1.0","id":1,"method":"ping"}`, http.StatusBadRequest, -32600},
		{"missing method -> -32600", `{"jsonrpc":"2.0","id":1}`, http.StatusBadRequest, -32600},
		{"unknown method -> -32601", `{"jsonrpc":"2.0","id":1,"method":"does/notExist"}`, http.StatusOK, -32601},
		{"bad tools/call params -> -32602", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":"not-an-object"}`, http.StatusOK, -32602},
		{"unknown tool -> -32602", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`, http.StatusOK, -32602},
		{"oversized body -> 413", `{"jsonrpc":"2.0","id":1,"method":"ping","params":"` + strings.Repeat("a", maxMCPBodyBytes+100) + `"}`, http.StatusRequestEntityTooLarge, -32600},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doMCPReq(f.mux, http.MethodPost, f.aliceKey, "", tc.body)
			if rec.Code != tc.wantHTTP {
				t.Fatalf("expected HTTP %d, got %d %s", tc.wantHTTP, rec.Code, rec.Body.String())
			}
			var resp rpcResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal response: %v (%s)", err, rec.Body.String())
			}
			if resp.Error == nil || resp.Error.Code != tc.wantRPCErr {
				t.Fatalf("expected RPC error %d, got %+v", tc.wantRPCErr, resp.Error)
			}
		})
	}

	// 3. Explicit "id": null MUST be treated as a request and return id: null (NOT 202)
	nullIDRec := doMCPReq(f.mux, http.MethodPost, f.aliceKey, "", `{"jsonrpc":"2.0","id":null,"method":"ping"}`)
	if nullIDRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for explicit id:null request, got %d %s", nullIDRec.Code, nullIDRec.Body.String())
	}
	var nullResp rpcResponse
	if err := json.Unmarshal(nullIDRec.Body.Bytes(), &nullResp); err != nil {
		t.Fatalf("unmarshal id:null response: %v", err)
	}
	if string(bytes.TrimSpace(nullResp.ID)) != "null" || nullResp.Error != nil {
		t.Fatalf("expected id:null success response, got id=%s err=%+v", string(nullResp.ID), nullResp.Error)
	}

	// 4. JSON-RPC batch arrays [...]
	// Mixed batch: initialize + notification (omitted) + id:null ping + invalid item 123
	batchBody := `[
		{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}},
		{"jsonrpc":"2.0","method":"notifications/initialized"},
		{"jsonrpc":"2.0","id":null,"method":"ping"},
		123
	]`
	batchRec := doMCPReq(f.mux, http.MethodPost, f.aliceKey, "", batchBody)
	if batchRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on JSON-RPC batch, got %d %s", batchRec.Code, batchRec.Body.String())
	}
	if batchRec.Header().Get("Mcp-Session-Id") == "" {
		t.Fatal("expected Mcp-Session-Id header when batch includes initialize")
	}
	var batchResps []rpcResponse
	if err := json.Unmarshal(batchRec.Body.Bytes(), &batchResps); err != nil {
		t.Fatalf("unmarshal batch responses: %v (%s)", err, batchRec.Body.String())
	}
	if len(batchResps) != 3 {
		t.Fatalf("expected 3 responses (notification omitted), got %d: %s", len(batchResps), batchRec.Body.String())
	}
	if string(batchResps[0].ID) != "1" || batchResps[0].Error != nil {
		t.Fatalf("unexpected batch[0]: %+v", batchResps[0])
	}
	if string(batchResps[1].ID) != "null" || batchResps[1].Error != nil {
		t.Fatalf("unexpected batch[1] (id:null): %+v", batchResps[1])
	}
	if batchResps[2].Error == nil || batchResps[2].Error.Code != -32600 {
		t.Fatalf("expected batch[2] -32600 invalid request, got %+v", batchResps[2])
	}

	// Notifications-only batch -> 202 Accepted
	notifBatchRec := doMCPReq(f.mux, http.MethodPost, f.aliceKey, "", `[{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","method":"notifications/cancelled"}]`)
	if notifBatchRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 for notifications-only batch, got %d %s", notifBatchRec.Code, notifBatchRec.Body.String())
	}

	// 5. View-only vs cross-team RBAC enforcement
	// Viewer belongs to Alice's team (can see MCP Team Site, CANNOT see Alice's personal MCP Site).
	viewerListRec := doMCPReq(f.mux, http.MethodPost, f.viewerKey, "", `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"list_websites","arguments":{}}}`)
	if viewerListRec.Code != http.StatusOK {
		t.Fatalf("viewer list_websites failed: %d", viewerListRec.Code)
	}
	var viewerListResp struct {
		Result toolCallResult `json:"result"`
	}
	_ = json.Unmarshal(viewerListRec.Body.Bytes(), &viewerListResp)
	if viewerListResp.Result.IsError || !strings.Contains(viewerListResp.Result.Content[0].Text, "MCP Team Site") || strings.Contains(viewerListResp.Result.Content[0].Text, f.siteID.String()) {
		t.Fatalf("viewer should see team site and not Alice personal site, got %s", viewerListResp.Result.Content[0].Text)
	}

	viewerPersonalRec := doMCPReq(f.mux, http.MethodPost, f.viewerKey, "", `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"list_events","arguments":{"websiteId":"`+f.siteID.String()+`"}}}`)
	var viewerPersonalResp struct {
		Result toolCallResult `json:"result"`
	}
	_ = json.Unmarshal(viewerPersonalRec.Body.Bytes(), &viewerPersonalResp)
	if !viewerPersonalResp.Result.IsError || viewerPersonalResp.Result.Content[0].Text != "not found" {
		t.Fatalf("expected cross-team/personal site access by viewer to fail with not found, got %+v", viewerPersonalResp.Result)
	}

	// 6. Per-API-key rate limiter (120 burst -> 429 + Retry-After: 60 for Alice, Bob unaffected)
	var got429 bool
	for i := 0; i < mcpRateBurst+5; i++ {
		rec := doMCPReq(f.mux, http.MethodPost, f.aliceKey, "", `{"jsonrpc":"2.0","id":99,"method":"ping"}`)
		if rec.Code == http.StatusTooManyRequests {
			if rec.Header().Get("Retry-After") != "60" {
				t.Fatalf("expected Retry-After: 60 on 429, got %q", rec.Header().Get("Retry-After"))
			}
			got429 = true
			break
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("unexpected status %d before rate limit: %s", rec.Code, rec.Body.String())
		}
	}
	if !got429 {
		t.Fatal("expected 429 Too Many Requests after exceeding Alice API key rate limit")
	}

	// Bob's API key has an independent rate-limit bucket and still succeeds.
	bobRec := doMCPReq(f.mux, http.MethodPost, f.bobKey, "", `{"jsonrpc":"2.0","id":100,"method":"ping"}`)
	if bobRec.Code != http.StatusOK {
		t.Fatalf("expected Bob API key to remain unthrottled (200), got %d %s", bobRec.Code, bobRec.Body.String())
	}
}
