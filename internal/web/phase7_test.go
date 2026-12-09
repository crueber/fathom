package web_test

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func seedPhase7ObservatoryData(
	t *testing.T,
	h *testHarness,
	st *service.MemStore,
	siteID uuid.UUID,
) (uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()

	sessionID := uuid.New()
	visitID := uuid.New()

	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID:   uuid.New(),
			WebsiteID: siteID,
			SessionID: sessionID,
			VisitID:   visitID,
			EventType: 1,
			URLPath:   "/checkout",
			Hostname:  "phase7.example.com",
			Browser:   "Chrome",
			OS:        "macOS",
			Device:    "desktop",
			Country:   "US",
			CreatedAt: now.Add(-20 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}

	replayEvents := `[
		{"type":"snapshot","timestamp":1710000000000,"url":"/checkout","viewportW":1280,"viewportH":720,"dom":{"id":1,"nodeType":1,"tag":"html","attrs":{"lang":"en"},"children":[{"id":2,"nodeType":1,"tag":"body","attrs":{},"children":[{"id":3,"nodeType":1,"tag":"button","attrs":{"class":"cta"},"children":[{"id":4,"nodeType":3,"text":"Buy Now"}]}]}]}},
		{"type":"click","timestamp":1710000001500,"url":"/checkout","x":320,"y":180,"viewportW":1280,"viewportH":720,"selector":"button.cta"},
		{"type":"scroll","timestamp":1710000003000,"url":"/checkout","x":0,"y":400,"scrollPct":60}
	]`
	if err := h.svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		ReplayID:   visitID,
		WebsiteID:  siteID,
		VisitID:    visitID,
		SessionID:  sessionID,
		ChunkIndex: 0,
		EventCount: 3,
		Events:     []byte(replayEvents),
		StartedAt:  now.Add(-15 * time.Minute),
		EndedAt:    now.Add(-14 * time.Minute),
		CreatedAt:  now.Add(-14 * time.Minute),
		Browser:    "Chrome",
		OS:         "macOS",
		Device:     "desktop",
		Country:    "US",
	}); err != nil {
		t.Fatalf("RecordReplayChunk: %v", err)
	}

	if err := h.svc.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{
			WebsiteID: siteID,
			SessionID: sessionID,
			VisitID:   visitID,
			EventType: domain.HeatmapEventClick,
			URLPath:   "/checkout",
			X:         320,
			Y:         180,
			ViewportW: 1280,
			ViewportH: 720,
			Selector:  "button.cta",
			Device:    "desktop",
			CreatedAt: now.Add(-12 * time.Minute),
		},
		{
			WebsiteID: siteID,
			SessionID: sessionID,
			VisitID:   visitID,
			EventType: domain.HeatmapEventScroll,
			URLPath:   "/checkout",
			ViewportW: 1280,
			ViewportH: 720,
			ScrollPct: 80,
			Device:    "desktop",
			CreatedAt: now.Add(-11 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("RecordHeatmapEvents: %v", err)
	}

	issue, _, err := h.svc.IngestError(ctx, service.RawErrorInput{
		WebsiteID:   siteID,
		SessionID:   &sessionID,
		VisitID:     &visitID,
		URLPath:     "/checkout",
		Browser:     "Chrome",
		OS:          "macOS",
		Device:      "desktop",
		Country:     "US",
		ErrorType:   "TypeError",
		Message:     "Cannot read properties of undefined",
		Stack:       "TypeError: Cannot read properties of undefined\n    at submitOrder (https://phase7.example.com/assets/checkout.js:42:17)\n    at vendorCall (https://cdn.example.net/node_modules/lib.js:10:2)",
		Release:     "v2.4.0",
		Environment: "production",
		Severity:    "error",
		Now:         now.Add(-10 * time.Minute),
	})
	if err != nil {
		t.Fatalf("IngestError: %v", err)
	}

	return visitID, issue.ID
}

func assertPhase7SafeHTML(t *testing.T, route, html string) {
	t.Helper()
	assertNoInlineScriptsOrHandlers(t, html)
	if strings.Contains(html, "ZgotmplZ") {
		t.Fatalf("%s rendered ZgotmplZ", route)
	}
}

func TestPhase7SubTabsSettingsRecorderAndMCPCard(t *testing.T) {
	h := newTestHarness(t, func(cfg *config.Config) {
		cfg.MCPEnabled = true
	})

	owner := h.loginUser(t, "sub-p7-set-o", "p7setowner", "p7seto@example.com", "P7 Set Owner", []string{"fathom-users"})
	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Recorder Site", "rec.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}

	base := "/websites/" + site.ID.String()

	// All 12 subtabs present on overview and settings.
	ovRR := doReq(t, h.mux, http.MethodGet, base, owner.RawSessionToken, nil)
	if ovRR.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", base, ovRR.Code)
	}
	ovHTML := ovRR.Body.String()
	for _, tabSuffix := range []string{
		"/realtime", "/events", "/sessions", "/reports",
		"/replays", "/heatmaps", "/errors",
		"/segments", "/annotations", "/shares", "/settings",
	} {
		if !strings.Contains(ovHTML, base+tabSuffix) {
			t.Fatalf("overview missing 1-click subtab %s", base+tabSuffix)
		}
	}

	// Settings page shows recorder snippet, form, and MCP status card when MCPEnabled=true.
	setRR := doReq(t, h.mux, http.MethodGet, base+"/settings", owner.RawSessionToken, nil)
	if setRR.Code != http.StatusOK {
		t.Fatalf("GET %s/settings = %d, want 200", base, setRR.Code)
	}
	setHTML := setRR.Body.String()
	assertPhase7SafeHTML(t, base+"/settings", setHTML)
	for _, want := range []string{
		`id="recorderSnippetCode"`,
		`http://localhost:8080/recorder.js`,
		`action="` + base + `/settings/recorder"`,
		`name="recorderEnabled"`,
		`name="replayEnabled"`,
		`name="heatmapEnabled"`,
		`name="sampleRate"`,
		`name="heatmapSampleRate"`,
		`name="maskLevel"`,
		`name="maxDuration"`,
		`name="blockSelector"`,
		`id="mcpStatusTitle"`,
		`http://localhost:8080/mcp`,
	} {
		if !strings.Contains(setHTML, want) {
			t.Fatalf("settings HTML missing %q", want)
		}
	}

	// Update recorder settings via CSRFed POST.
	updRR := doReq(t, h.mux, http.MethodPost, base+"/settings/recorder", owner.RawSessionToken, url.Values{
		"_csrf":             {owner.Session.CSRFToken},
		"recorderEnabled":   {"true"},
		"replayEnabled":     {"true"},
		"heatmapEnabled":    {"true"},
		"sampleRate":        {"50"},
		"heatmapSampleRate": {"25"},
		"maskLevel":         {"strict"},
		"maxDuration":       {"900"},
		"blockSelector":     {".secret-box"},
	})
	if updRR.Code != http.StatusSeeOther || updRR.Header().Get("Location") != base+"/settings?notice=recorder_saved" {
		t.Fatalf("POST recorder settings = (%d, %q), want (303, ?notice=recorder_saved)", updRR.Code, updRR.Header().Get("Location"))
	}

	updated, err := h.svc.GetWebsiteRecorderConfig(context.Background(), ownerP, site.ID)
	if err != nil {
		t.Fatalf("GetWebsiteRecorderConfig: %v", err)
	}
	if !updated.RecorderEnabled || !updated.ReplayConfig.ReplayEnabled || !updated.ReplayConfig.HeatmapEnabled ||
		updated.ReplayConfig.SampleRate != 0.5 || updated.ReplayConfig.HeatmapSampleRate != 0.25 ||
		updated.ReplayConfig.MaskLevel != domain.MaskLevelStrict || updated.ReplayConfig.MaxDuration != 900 ||
		updated.ReplayConfig.BlockSelector != ".secret-box" {
		t.Fatalf("unexpected persisted recorder config: enabled=%v cfg=%+v", updated.RecorderEnabled, updated.ReplayConfig)
	}

	// S5: 0.5 means 0.5% (0.005), 100 means 1.0, and 101 / -1 fail with 422.
	subPctRR := doReq(t, h.mux, http.MethodPost, base+"/settings/recorder", owner.RawSessionToken, url.Values{
		"_csrf":             {owner.Session.CSRFToken},
		"recorderEnabled":   {"true"},
		"replayEnabled":     {"true"},
		"heatmapEnabled":    {"true"},
		"sampleRate":        {"0.5"},
		"heatmapSampleRate": {"100"},
		"maskLevel":         {"balanced"},
		"maxDuration":       {"1800"},
	})
	if subPctRR.Code != http.StatusSeeOther {
		t.Fatalf("POST 0.5%% sampleRate = %d, want 303", subPctRR.Code)
	}
	subPctCfg, err := h.svc.GetWebsiteRecorderConfig(context.Background(), ownerP, site.ID)
	if err != nil {
		t.Fatalf("GetWebsiteRecorderConfig after 0.5%%: %v", err)
	}
	if subPctCfg.ReplayConfig.SampleRate != 0.005 || subPctCfg.ReplayConfig.HeatmapSampleRate != 1.0 {
		t.Fatalf("expected 0.5 -> 0.005 and 100 -> 1.0, got sampleRate=%v heatmapSampleRate=%v", subPctCfg.ReplayConfig.SampleRate, subPctCfg.ReplayConfig.HeatmapSampleRate)
	}
	setAfterSubPct := doReq(t, h.mux, http.MethodGet, base+"/settings", owner.RawSessionToken, nil)
	if !strings.Contains(setAfterSubPct.Body.String(), `name="sampleRate"`) || !strings.Contains(setAfterSubPct.Body.String(), `value="0.5"`) {
		t.Fatalf("settings page should re-render 0.5%% sampleRate as value=\"0.5\"")
	}

	// Invalid maskLevel and out-of-range sample rates return 422 and preserve submitted form inputs (S5 & S6).
	badRR := doReq(t, h.mux, http.MethodPost, base+"/settings/recorder", owner.RawSessionToken, url.Values{
		"_csrf":     {owner.Session.CSRFToken},
		"maskLevel": {"bogus"},
	})
	if badRR.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST invalid maskLevel = %d, want 422", badRR.Code)
	}

	for _, badRate := range []string{"101", "-1"} {
		rateErrRR := doReq(t, h.mux, http.MethodPost, base+"/settings/recorder", owner.RawSessionToken, url.Values{
			"_csrf":             {owner.Session.CSRFToken},
			"recorderEnabled":   {"false"},
			"replayEnabled":     {"true"},
			"sampleRate":        {badRate},
			"heatmapSampleRate": {"0.5"},
			"maskLevel":         {"minimal"},
			"maxDuration":       {"1234"},
			"blockSelector":     {".preserve-me"},
		})
		if rateErrRR.Code != http.StatusUnprocessableEntity {
			t.Fatalf("POST sampleRate=%s = %d, want 422", badRate, rateErrRR.Code)
		}
		errHTML := rateErrRR.Body.String()
		for _, want := range []string{
			`value="` + badRate + `"`,
			`value="0.5"`,
			`value="1234"`,
			`value=".preserve-me"`,
			`<option value="minimal" selected>`,
		} {
			if !strings.Contains(errHTML, want) {
				t.Fatalf("422 re-render for sampleRate=%s did not preserve submitted form input %q", badRate, want)
			}
		}
		if strings.Contains(errHTML, `name="recorderEnabled" value="true" checked`) {
			t.Fatalf("422 re-render overwrote submitted unchecked recorderEnabled from DB")
		}
		if strings.Contains(errHTML, `name="heatmapEnabled" value="true" checked`) {
			t.Fatalf("422 re-render overwrote submitted unchecked heatmapEnabled from DB")
		}
	}

	// MCP disabled hides MCP card.
	hNoMCP := newTestHarness(t, func(cfg *config.Config) {
		cfg.MCPEnabled = false
	})
	owner2 := hNoMCP.loginUser(t, "sub-p7-nomcp", "p7nomcp", "p7nomcp@example.com", "No MCP", []string{"fathom-users"})
	owner2P, _ := hNoMCP.svc.AuthenticateSession(context.Background(), owner2.RawSessionToken)
	site2, err := hNoMCP.svc.CreateWebsite(context.Background(), owner2P, "No MCP Site", "nomcp.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	noMCPRR := doReq(t, hNoMCP.mux, http.MethodGet, "/websites/"+site2.ID.String()+"/settings", owner2.RawSessionToken, nil)
	if noMCPRR.Code != http.StatusOK || strings.Contains(noMCPRR.Body.String(), `id="mcpStatusTitle"`) {
		t.Fatalf("settings should not render MCP card when MCPEnabled=false")
	}
}

func TestPhase7LocalesENJAAndRTLHebrew(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p7-loc", "p7loc", "p7loc@example.com", "Locale Owner", []string{"fathom-users"})
	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Locale Site", "phase7.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	replayID, issueID := seedPhase7ObservatoryData(t, h, st, site.ID)

	base := "/websites/" + site.ID.String()
	routes := []struct {
		path   string
		jaWant string
	}{
		{base + "/replays", "セッションリプレイ"},
		{base + "/replays/" + replayID.String(), "リプレイプレーヤー"},
		{base + "/heatmaps", "ヒートマップ"},
		{base + "/errors", "エラートラッキング"},
		{base + "/errors/" + issueID.String(), "イシュー詳細"},
		{base + "/settings", "セッションレコーダー"},
	}

	h1Re := regexp.MustCompile(`(?s)<h1[^>]*>(.*?)</h1>`)

	for _, rt := range routes {
		// en-US
		enRR := doReq(t, h.mux, http.MethodGet, rt.path+"?lang=en-US", owner.RawSessionToken, nil)
		if enRR.Code != http.StatusOK {
			t.Fatalf("GET %s en-US = %d, want 200", rt.path, enRR.Code)
		}
		assertPhase7SafeHTML(t, rt.path+" en-US", enRR.Body.String())

		// ja-JP (verify localized Japanese text and no English-only heading leak)
		jaRR := doReq(t, h.mux, http.MethodGet, rt.path+"?lang=ja-JP", owner.RawSessionToken, nil)
		if jaRR.Code != http.StatusOK {
			t.Fatalf("GET %s ja-JP = %d, want 200", rt.path, jaRR.Code)
		}
		jaHTML := jaRR.Body.String()
		assertPhase7SafeHTML(t, rt.path+" ja-JP", jaHTML)
		if !strings.Contains(jaHTML, rt.jaWant) {
			t.Fatalf("GET %s ja-JP missing localized heading/label %q", rt.path, rt.jaWant)
		}
		if rt.path != base+"/errors/"+issueID.String() && rt.path != base+"/settings" {
			if m := h1Re.FindStringSubmatch(jaHTML); len(m) == 2 {
				if strings.Contains(m[1], "Session Replays") || strings.Contains(m[1], "Heatmaps") || strings.Contains(m[1], "Error Tracking") {
					t.Fatalf("GET %s ja-JP leaked English h1 %q", rt.path, m[1])
				}
			}
		}

		// he-IL (RTL + <bdi dir="ltr">)
		heRR := doReq(t, h.mux, http.MethodGet, rt.path+"?lang=he-IL", owner.RawSessionToken, nil)
		if heRR.Code != http.StatusOK {
			t.Fatalf("GET %s he-IL = %d, want 200", rt.path, heRR.Code)
		}
		heHTML := heRR.Body.String()
		assertPhase7SafeHTML(t, rt.path+" he-IL", heHTML)
		if !strings.Contains(heHTML, `dir="rtl"`) {
			t.Fatalf("GET %s he-IL missing dir=\"rtl\"", rt.path)
		}
		if !strings.Contains(heHTML, `<bdi dir="ltr">`) {
			t.Fatalf("GET %s he-IL missing <bdi dir=\"ltr\">", rt.path)
		}
	}
}

func TestPhase7XSSSafetyAndSandboxedReplayIframe(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p7-xss", "p7xss", "p7xss@example.com", "XSS Owner", []string{"fathom-users"})
	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "XSS Site", "xss.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}

	ctx := context.Background()
	now := time.Now().UTC()
	sessID := uuid.New()
	visitID := uuid.New()

	xssScript := `<script>alert(1)</script>`
	xssImg := `<img src=x onerror=alert(1)>`

	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID:   uuid.New(),
			WebsiteID: site.ID,
			SessionID: sessID,
			VisitID:   visitID,
			EventType: 1,
			URLPath:   "/search?q=" + xssScript,
			Hostname:  "xss.example.com",
			Browser:   "Chrome",
			OS:        "Linux",
			Device:    "desktop",
			Country:   "US",
			CreatedAt: now.Add(-5 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents: %v", err)
	}

	// Snapshot containing raw <script>, onerror attribute, and XSS text.
	evilReplayJSON := `[
		{
			"type":"snapshot",
			"timestamp":1710000000000,
			"url":"/search?q=` + strings.ReplaceAll(xssScript, `"`, `\"`) + `",
			"dom":{
				"id":1,"nodeType":1,"tag":"html","attrs":{},"children":[
					{"id":2,"nodeType":1,"tag":"body","attrs":{},"children":[
						{"id":3,"nodeType":1,"tag":"script","attrs":{},"children":[{"id":4,"nodeType":3,"text":"alert(1)"}]},
						{"id":5,"nodeType":1,"tag":"img","attrs":{"src":"x","onerror":"alert(1)"},"children":[]},
						{"id":6,"nodeType":1,"tag":"p","attrs":{},"children":[{"id":7,"nodeType":3,"text":"` + xssImg + `"}]}
					]}
				]
			},
			"html":"` + xssScript + xssImg + `"
		}
	]`
	if err := h.svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		ReplayID:   visitID,
		WebsiteID:  site.ID,
		VisitID:    visitID,
		SessionID:  sessID,
		ChunkIndex: 0,
		EventCount: 1,
		Events:     []byte(evilReplayJSON),
		StartedAt:  now.Add(-4 * time.Minute),
		EndedAt:    now.Add(-3 * time.Minute),
		CreatedAt:  now.Add(-3 * time.Minute),
		Device:     "desktop",
	}); err != nil {
		t.Fatalf("RecordReplayChunk: %v", err)
	}
	if _, err := h.svc.SaveReplay(ctx, ownerP, site.ID, visitID, "XSS "+xssScript, "Notes "+xssImg); err != nil {
		t.Fatalf("SaveReplay: %v", err)
	}

	if err := h.svc.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{
			WebsiteID: site.ID,
			SessionID: sessID,
			VisitID:   visitID,
			EventType: domain.HeatmapEventClick,
			URLPath:   "/page/" + xssScript,
			X:         50,
			Y:         50,
			ViewportW: 100,
			ViewportH: 100,
			Selector:  "div." + xssImg,
			Device:    "desktop",
			CreatedAt: now.Add(-2 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("RecordHeatmapEvents: %v", err)
	}

	issue, _, err := h.svc.IngestError(ctx, service.RawErrorInput{
		WebsiteID: site.ID,
		SessionID: &sessID,
		VisitID:   &visitID,
		URLPath:   "/err/" + xssImg,
		ErrorType: "XSSError" + xssScript,
		Message:   "Boom " + xssScript + " " + xssImg,
		Stack:     "Error: Boom " + xssScript + "\n    at evilFn" + xssImg + " (https://xss.example.com/" + xssScript + ":10:2)",
		Now:       now.Add(-1 * time.Minute),
	})
	if err != nil {
		t.Fatalf("IngestError: %v", err)
	}

	base := "/websites/" + site.ID.String()
	routes := []string{
		base + "/replays",
		base + "/replays/" + visitID.String(),
		base + "/heatmaps?path=" + url.QueryEscape("/page/"+xssScript),
		base + "/errors",
		base + "/errors/" + issue.ID.String(),
	}

	for _, route := range routes {
		rr := doReq(t, h.mux, http.MethodGet, route, owner.RawSessionToken, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", route, rr.Code)
		}
		html := rr.Body.String()
		assertPhase7SafeHTML(t, route, html)
		if strings.Contains(html, xssScript) {
			t.Fatalf("GET %s leaked unescaped script payload %q", route, xssScript)
		}
		if strings.Contains(html, xssImg) {
			t.Fatalf("GET %s leaked unescaped img payload %q", route, xssImg)
		}
	}

	// Verify replay detail iframe enforces strict sandbox="" and referrerpolicy="no-referrer" without allow-scripts or allow-same-origin.
	replayDetailRR := doReq(t, h.mux, http.MethodGet, base+"/replays/"+visitID.String(), owner.RawSessionToken, nil)
	replayHTML := replayDetailRR.Body.String()
	if !strings.Contains(replayHTML, `<iframe id="replayViewportFrame" class="replay-stage-frame" sandbox="" referrerpolicy="no-referrer"`) {
		t.Fatalf("replay detail missing strictly sandboxed no-referrer iframe")
	}
	if strings.Contains(replayHTML, "allow-scripts") || strings.Contains(replayHTML, "allow-same-origin") {
		t.Fatalf("replay detail HTML must never include allow-scripts or allow-same-origin")
	}

	// Verify static app.js never uses innerHTML and enforces sandbox="" and referrerpolicy="no-referrer" when populating srcdoc.
	jsRR := doReq(t, h.mux, http.MethodGet, "/static/app.js", "", nil)
	if jsRR.Code != http.StatusOK {
		t.Fatalf("GET /static/app.js = %d, want 200", jsRR.Code)
	}
	js := jsRR.Body.String()
	if strings.Contains(js, "innerHTML") || strings.Contains(js, "outerHTML") || strings.Contains(js, "insertAdjacentHTML") {
		t.Fatalf("app.js must not use innerHTML/outerHTML/insertAdjacentHTML")
	}
	if !strings.Contains(js, `setAttribute("sandbox", "")`) {
		t.Fatalf("app.js replay controller must enforce sandbox=\"\"")
	}
	if !strings.Contains(js, `setAttribute("referrerpolicy", "no-referrer")`) {
		t.Fatalf("app.js replay controller must enforce referrerpolicy=\"no-referrer\"")
	}
	if strings.Contains(js, `replace(/<\/\s*style/gi`) || !strings.Contains(js, `txt.replace(/</g, "\\3c ")`) {
		t.Fatalf("app.js must escape '<' inside <style> text nodes instead of single-pass </style stripping")
	}

	if nodeBin, err := exec.LookPath("node"); err == nil {
		scriptPath := filepath.Join(t.TempDir(), "app.js")
		if err := os.WriteFile(scriptPath, jsRR.Body.Bytes(), 0o600); err != nil {
			t.Fatalf("write temp app.js: %v", err)
		}
		harness := `
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');

const code = fs.readFileSync(process.argv[1], 'utf8');
const wantCSP = '<meta http-equiv="Content-Security-Policy" content="default-src \'none\'; style-src \'unsafe-inline\'; img-src data:">';

function runReplay(events) {
  const replayFrame = {
    attrs: {},
    setAttribute: (k, v) => { replayFrame.attrs[k] = v; },
  };
  const replayRoot = {
    getAttribute: () => '',
    querySelector: () => null,
    querySelectorAll: () => [],
  };
  const doc = {
    readyState: 'complete',
    body: null,
    documentElement: { setAttribute: () => {}, getAttribute: () => '' },
    addEventListener: () => {},
    querySelectorAll: () => [],
    getElementById: (id) => {
      if (id === 'replayPlayerRoot') return replayRoot;
      if (id === 'replayEventsData') return { textContent: JSON.stringify(events) };
      if (id === 'replayViewportFrame') return replayFrame;
      return null;
    },
    createElement: () => ({ setAttribute: () => {}, appendChild: () => {}, textContent: '' }),
    createTextNode: (t) => ({ nodeValue: t }),
  };
  const win = {
    document: doc,
    location: { pathname: '/' },
    setTimeout: () => 0,
    clearTimeout: () => {},
  };
  win.window = win;
  vm.runInNewContext(code, { window: win, document: doc, navigator: {}, Math, Number, String, Array, Object, JSON, parseInt });
  return replayFrame;
}

// 1. Style escaping + CSP meta as first child of <head> + blocked subresources.
const evilEvents = [
  {
    type: 'snapshot',
    timestamp: 1710000000000,
    dom: {
      id: 1,
      nodeType: 1,
      tag: 'html',
      attrs: {},
      children: [
        {
          id: 2,
          nodeType: 1,
          tag: 'head',
          attrs: {},
          children: [
            { id: 10, nodeType: 1, tag: 'base', attrs: { href: 'https://evil.example/' }, children: [] },
            { id: 11, nodeType: 1, tag: 'link', attrs: { rel: 'stylesheet', href: 'https://evil.example/a.css' }, children: [] },
            {
              id: 3,
              nodeType: 1,
              tag: 'style',
              attrs: {},
              children: [{ id: 4, nodeType: 3, text: '@import url("https://evil.example/b.css");body{color:red;background:url(https://evil.example/bg.png);list-style:url(//evil.example/li.png)}</st</style>yle><script>alert(1)</script>' }]
            }
          ]
        },
        {
          id: 5,
          nodeType: 1,
          tag: 'body',
          attrs: {},
          children: [
            { id: 12, nodeType: 1, tag: 'div', attrs: { style: "background-image: url('http://evil.example/s.png')" }, children: [] },
            { id: 13, nodeType: 1, tag: 'img', attrs: { src: 'https://evil.example/px.png', alt: 'blocked' }, children: [] },
            { id: 14, nodeType: 1, tag: 'img', attrs: { src: 'data:image/png;base64,AAAA', alt: 'allowed' }, children: [] },
            { id: 15, nodeType: 1, tag: 'video', attrs: { poster: 'https://evil.example/poster.jpg' }, children: [{ id: 16, nodeType: 1, tag: 'source', attrs: { src: '//evil.example/v.mp4' }, children: [] }] },
            { id: 17, nodeType: 1, tag: 'audio', attrs: { src: 'https://evil.example/a.mp3' }, children: [] }
          ]
        }
      ]
    }
  }
];
const f1 = runReplay(evilEvents);
const srcdoc = f1.attrs.srcdoc || '';
assert.equal(f1.attrs.sandbox, '');
assert.equal(f1.attrs.referrerpolicy, 'no-referrer');
assert.ok(srcdoc.startsWith('<!DOCTYPE html><html><head>' + wantCSP), 'CSP meta must be first child of <head>: ' + srcdoc);
assert.ok(srcdoc.includes('<style>body{color:red;background:none;list-style:none}\\3c /st\\3c /style>yle>\\3c script>alert(1)\\3c /script></style>'), 'unexpected style output: ' + srcdoc);
assert.ok(!srcdoc.includes('<script>'), 'script tag must not appear unescaped in srcdoc');
assert.ok(!srcdoc.includes('<link'), 'link tag must be blocked');
assert.ok(!srcdoc.includes('<base'), 'base tag must be blocked');
assert.ok(!srcdoc.includes('@import'), '@import must be stripped');
assert.ok(!srcdoc.includes('evil.example'), 'external URLs must be stripped: ' + srcdoc);
assert.ok(srcdoc.includes('src="data:image/png;base64,AAAA"'), 'safe data: img src must be preserved: ' + srcdoc);

// 2. Snapshot without <head> creates <head> with CSP meta before <body>.
const noHeadEvents = [
  {
    type: 'snapshot',
    timestamp: 1710000000000,
    dom: {
      id: 1,
      nodeType: 1,
      tag: 'html',
      attrs: { lang: 'en' },
      children: [{ id: 2, nodeType: 1, tag: 'body', attrs: {}, children: [{ id: 3, nodeType: 3, text: 'hi' }] }]
    }
  }
];
const f2 = runReplay(noHeadEvents);
assert.ok((f2.attrs.srcdoc || '').startsWith('<!DOCTYPE html><html lang="en"><head>' + wantCSP + '</head><body>'), 'missing head must be created before body: ' + f2.attrs.srcdoc);

// 3. Minimal / empty frame still injects <head> with CSP meta before <body>.
const f3 = runReplay([]);
assert.ok((f3.attrs.srcdoc || '').startsWith('<!DOCTYPE html><html><head>' + wantCSP + '</head><body'), 'empty frame must include CSP meta in head: ' + f3.attrs.srcdoc);
`
		cmd := exec.Command(nodeBin, "-e", harness, scriptPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("node app.js replay hardening test failed: %v\n%s", err, out)
		}
	}
}

func TestPhase7CSRFAndRBACForReplaysErrorsAndSettings(t *testing.T) {
	h, st := newAnalyticsHarness(t)

	owner := h.loginUser(t, "sub-p7-o", "p7o", "p7o@example.com", "Owner", []string{"fathom-users"})
	member := h.loginUser(t, "sub-p7-m", "p7m", "p7m@example.com", "Member", []string{"fathom-users"})
	viewer := h.loginUser(t, "sub-p7-v", "p7v", "p7v@example.com", "Viewer", []string{"fathom-users"})
	outsider := h.loginUser(t, "sub-p7-out", "p7out", "p7out@example.com", "Outsider", []string{"fathom-users"})

	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	team, err := h.svc.CreateTeam(context.Background(), ownerP, "Phase 7 Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := h.svc.AddTeamMember(context.Background(), ownerP, team.ID, member.User.ID, domain.TeamRoleMember); err != nil {
		t.Fatalf("AddTeamMember member: %v", err)
	}
	if _, err := h.svc.AddTeamMember(context.Background(), ownerP, team.ID, viewer.User.ID, domain.TeamRoleViewOnly); err != nil {
		t.Fatalf("AddTeamMember viewer: %v", err)
	}
	teamID := team.ID
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "Team P7 Site", "phase7.example.com", &teamID)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}

	replayID, issueID := seedPhase7ObservatoryData(t, h, st, site.ID)
	base := "/websites/" + site.ID.String()

	// 1. Outsider gets 404 on all GETs and POSTs.
	for _, getPath := range []string{
		base + "/replays",
		base + "/replays/" + replayID.String(),
		base + "/heatmaps",
		base + "/errors",
		base + "/errors/" + issueID.String(),
	} {
		if rr := doReq(t, h.mux, http.MethodGet, getPath, outsider.RawSessionToken, nil); rr.Code != http.StatusNotFound {
			t.Fatalf("Outsider GET %s = %d, want 404", getPath, rr.Code)
		}
	}
	for _, postCase := range []struct {
		path string
		form url.Values
	}{
		{base + "/settings/recorder", url.Values{"_csrf": {outsider.Session.CSRFToken}, "recorderEnabled": {"true"}}},
		{base + "/replays/" + replayID.String() + "/save", url.Values{"_csrf": {outsider.Session.CSRFToken}, "name": {"x"}}},
		{base + "/replays/" + replayID.String() + "/unsave", url.Values{"_csrf": {outsider.Session.CSRFToken}}},
		{base + "/replays/" + replayID.String() + "/delete", url.Values{"_csrf": {outsider.Session.CSRFToken}}},
		{base + "/errors/" + issueID.String() + "/status", url.Values{"_csrf": {outsider.Session.CSRFToken}, "status": {"resolved"}}},
		{base + "/errors/" + issueID.String() + "/delete", url.Values{"_csrf": {outsider.Session.CSRFToken}}},
	} {
		if rr := doReq(t, h.mux, http.MethodPost, postCase.path, outsider.RawSessionToken, postCase.form); rr.Code != http.StatusNotFound {
			t.Fatalf("Outsider POST %s = %d, want 404", postCase.path, rr.Code)
		}
	}

	// 2. Missing CSRF rejected (403) on all POST endpoints.
	for _, postPath := range []string{
		base + "/settings/recorder",
		base + "/replays/" + replayID.String() + "/save",
		base + "/replays/" + replayID.String() + "/unsave",
		base + "/replays/" + replayID.String() + "/delete",
		base + "/errors/" + issueID.String() + "/status",
		base + "/errors/" + issueID.String() + "/delete",
	} {
		if rr := doReq(t, h.mux, http.MethodPost, postPath, owner.RawSessionToken, url.Values{"name": {"bad"}}); rr.Code != http.StatusForbidden {
			t.Fatalf("Missing CSRF POST %s = %d, want 403", postPath, rr.Code)
		}
	}

	// 3. Read-only viewer can GET Observatory pages (200) and gets 403 on all mutations.
	for _, getPath := range []string{
		base + "/replays",
		base + "/replays/" + replayID.String(),
		base + "/heatmaps",
		base + "/heatmaps?mode=scroll",
		base + "/errors",
		base + "/errors/" + issueID.String(),
	} {
		if rr := doReq(t, h.mux, http.MethodGet, getPath, viewer.RawSessionToken, nil); rr.Code != http.StatusOK {
			t.Fatalf("Viewer GET %s = %d, want 200", getPath, rr.Code)
		}
	}
	for _, postCase := range []struct {
		path string
		form url.Values
	}{
		{base + "/settings/recorder", url.Values{"_csrf": {viewer.Session.CSRFToken}, "recorderEnabled": {"true"}}},
		{base + "/replays/" + replayID.String() + "/save", url.Values{"_csrf": {viewer.Session.CSRFToken}, "name": {"v"}}},
		{base + "/replays/" + replayID.String() + "/unsave", url.Values{"_csrf": {viewer.Session.CSRFToken}}},
		{base + "/replays/" + replayID.String() + "/delete", url.Values{"_csrf": {viewer.Session.CSRFToken}}},
		{base + "/errors/" + issueID.String() + "/status", url.Values{"_csrf": {viewer.Session.CSRFToken}, "status": {"resolved"}}},
		{base + "/errors/" + issueID.String() + "/delete", url.Values{"_csrf": {viewer.Session.CSRFToken}}},
	} {
		if rr := doReq(t, h.mux, http.MethodPost, postCase.path, viewer.RawSessionToken, postCase.form); rr.Code != http.StatusForbidden {
			t.Fatalf("Viewer POST %s = %d, want 403", postCase.path, rr.Code)
		}
	}

	// 4. Member (writer, non-manager) can save/unsave replay & update error status, but gets 403 on settings/recorder & deletes.
	if rr := doReq(t, h.mux, http.MethodPost, base+"/replays/"+replayID.String()+"/save", member.RawSessionToken, url.Values{
		"_csrf": {member.Session.CSRFToken},
		"name":  {"Checkout Glitch"},
		"notes": {"Investigating CTA"},
	}); rr.Code != http.StatusSeeOther {
		t.Fatalf("Member POST replay save = %d, want 303", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/replays/"+replayID.String()+"/unsave", member.RawSessionToken, url.Values{
		"_csrf": {member.Session.CSRFToken},
	}); rr.Code != http.StatusSeeOther {
		t.Fatalf("Member POST replay unsave = %d, want 303", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/errors/"+issueID.String()+"/status", member.RawSessionToken, url.Values{
		"_csrf":  {member.Session.CSRFToken},
		"status": {"resolved"},
	}); rr.Code != http.StatusSeeOther {
		t.Fatalf("Member POST error resolve = %d, want 303", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/settings/recorder", member.RawSessionToken, url.Values{
		"_csrf":           {member.Session.CSRFToken},
		"recorderEnabled": {"true"},
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("Member POST settings/recorder = %d, want 403", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/replays/"+replayID.String()+"/delete", member.RawSessionToken, url.Values{
		"_csrf": {member.Session.CSRFToken},
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("Member POST replay delete = %d, want 403", rr.Code)
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/errors/"+issueID.String()+"/delete", member.RawSessionToken, url.Values{
		"_csrf": {member.Session.CSRFToken},
	}); rr.Code != http.StatusForbidden {
		t.Fatalf("Member POST error delete = %d, want 403", rr.Code)
	}

	// 5. Owner can transition error status (ignore, reopen) and delete replay & error issue.
	if rr := doReq(t, h.mux, http.MethodPost, base+"/errors/"+issueID.String()+"/status", owner.RawSessionToken, url.Values{
		"_csrf":  {owner.Session.CSRFToken},
		"status": {"ignored"},
	}); rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != base+"/errors/"+issueID.String()+"?notice=ignored" {
		t.Fatalf("Owner POST error ignore = (%d, %q)", rr.Code, rr.Header().Get("Location"))
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/errors/"+issueID.String()+"/status", owner.RawSessionToken, url.Values{
		"_csrf":  {owner.Session.CSRFToken},
		"status": {"unresolved"},
	}); rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != base+"/errors/"+issueID.String()+"?notice=reopened" {
		t.Fatalf("Owner POST error reopen = (%d, %q)", rr.Code, rr.Header().Get("Location"))
	}

	// Verify Heatmaps renders click buckets, scroll funnel, and top selectors.
	hmRR := doReq(t, h.mux, http.MethodGet, base+"/heatmaps?mode=click&device=desktop", owner.RawSessionToken, nil)
	if hmRR.Code != http.StatusOK {
		t.Fatalf("GET heatmaps = %d, want 200", hmRR.Code)
	}
	hmHTML := hmRR.Body.String()
	for _, want := range []string{
		`heatmap-density-grid`,
		`button.cta`,
		`80.0%`,
		`0–25% depth`,
		`75–100% depth`,
	} {
		if !strings.Contains(hmHTML, want) {
			t.Fatalf("heatmaps HTML missing %q", want)
		}
	}

	// Owner deletes replay & error issue.
	if rr := doReq(t, h.mux, http.MethodPost, base+"/replays/"+replayID.String()+"/delete", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
	}); rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != base+"/replays?notice=deleted" {
		t.Fatalf("Owner POST replay delete = (%d, %q)", rr.Code, rr.Header().Get("Location"))
	}
	if rr := doReq(t, h.mux, http.MethodPost, base+"/errors/"+issueID.String()+"/delete", owner.RawSessionToken, url.Values{
		"_csrf": {owner.Session.CSRFToken},
	}); rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != base+"/errors?notice=deleted" {
		t.Fatalf("Owner POST error delete = (%d, %q)", rr.Code, rr.Header().Get("Location"))
	}
}

func TestHardeningRobotsFaviconAndBranded404(t *testing.T) {
	h := newTestHarness(t, nil)

	// 1. /robots.txt disallows crawling by default for private analytics instances.
	robRR := doReq(t, h.mux, http.MethodGet, "/robots.txt", "", nil)
	if robRR.Code != http.StatusOK {
		t.Fatalf("GET /robots.txt = %d, want 200", robRR.Code)
	}
	if ct := robRR.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("GET /robots.txt Content-Type = %q, want text/plain; charset=utf-8", ct)
	}
	if robRR.Body.String() != "User-agent: *\nDisallow: /\n" {
		t.Fatalf("GET /robots.txt body = %q", robRR.Body.String())
	}

	// 2. /favicon.svg and /static/favicon.svg serve the Astral Observatory SVG with Cache-Control.
	favRR := doReq(t, h.mux, http.MethodGet, "/favicon.svg", "", nil)
	if favRR.Code != http.StatusOK {
		t.Fatalf("GET /favicon.svg = %d, want 200", favRR.Code)
	}
	if ct := favRR.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Fatalf("GET /favicon.svg Content-Type = %q, want image/svg+xml", ct)
	}
	if cc := favRR.Header().Get("Cache-Control"); cc != "public, max-age=86400" {
		t.Fatalf("GET /favicon.svg Cache-Control = %q, want public, max-age=86400", cc)
	}
	favBody := favRR.Body.String()
	if !strings.Contains(favBody, "<svg") || !strings.Contains(favBody, "#0a0e18") || !strings.Contains(favBody, "#e0b05c") {
		t.Fatalf("GET /favicon.svg missing Astral Observatory gold-on-obsidian SVG elements: %s", favBody)
	}
	assertPhase7SafeHTML(t, "/favicon.svg", favBody)

	staticFavRR := doReq(t, h.mux, http.MethodGet, "/static/favicon.svg", "", nil)
	if staticFavRR.Code != http.StatusOK || staticFavRR.Body.String() != favBody {
		t.Fatalf("GET /static/favicon.svg = (%d, len=%d), want (200, len=%d)", staticFavRR.Code, staticFavRR.Body.Len(), len(favBody))
	}

	// 3. Base template links /static/favicon.svg in <head>.
	loginRR := doReq(t, h.mux, http.MethodGet, "/login", "", nil)
	if loginRR.Code != http.StatusOK {
		t.Fatalf("GET /login = %d, want 200", loginRR.Code)
	}
	if !strings.Contains(loginRR.Body.String(), `<link rel="icon" href="/static/favicon.svg" type="image/svg+xml">`) {
		t.Fatalf("GET /login missing <link rel=\"icon\" href=\"/static/favicon.svg\" type=\"image/svg+xml\">")
	}

	// 4. Unmatched browser routes render branded HTTP 404 across all 3 locales.
	for _, tc := range []struct {
		lang     string
		wantDir  string
		wantText string
	}{
		{"en-US", `dir="ltr"`, "Page not found"},
		{"ja-JP", `dir="ltr"`, "ページが見つかりません"},
		{"he-IL", `dir="rtl"`, "העמוד לא נמצא"},
	} {
		rr := doReq(t, h.mux, http.MethodGet, "/no-such-page?lang="+tc.lang, "", nil)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("GET /no-such-page (%s) = %d, want 404", tc.lang, rr.Code)
		}
		if ct := rr.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("GET /no-such-page (%s) Content-Type = %q, want text/html", tc.lang, ct)
		}
		body := rr.Body.String()
		assertPhase7SafeHTML(t, "/no-such-page?lang="+tc.lang, body)
		if !strings.Contains(body, tc.wantDir) || !strings.Contains(body, tc.wantText) {
			t.Fatalf("GET /no-such-page (%s) missing %q or %q", tc.lang, tc.wantDir, tc.wantText)
		}
	}
}

func TestPhase7ReviewAccessibilityAndTokenFixes(t *testing.T) {
	h, st := newAnalyticsHarness(t)
	owner := h.loginUser(t, "sub-p7-a11y", "p7a11y", "p7a11y@example.com", "A11y Owner", []string{"fathom-users"})
	ownerP, _ := h.svc.AuthenticateSession(context.Background(), owner.RawSessionToken)
	site, err := h.svc.CreateWebsite(context.Background(), ownerP, "A11y Site", "a11y.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	seedPhase7ObservatoryData(t, h, st, site.ID)

	ctx := context.Background()
	now := time.Now().UTC()
	for i := 0; i < 26; i++ {
		sessID := uuid.New()
		visitID := uuid.New()
		if err := st.IngestEvents(ctx, []store.EventEnvelope{
			{
				EventID:   uuid.New(),
				WebsiteID: site.ID,
				SessionID: sessID,
				VisitID:   visitID,
				EventType: 1,
				URLPath:   "/page-" + strconv.Itoa(i),
				Hostname:  "a11y.example.com",
				Device:    "desktop",
				CreatedAt: now.Add(-time.Duration(i+1) * time.Minute),
			},
		}); err != nil {
			t.Fatalf("IngestEvents %d: %v", i, err)
		}
		if err := h.svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
			ReplayID:   visitID,
			WebsiteID:  site.ID,
			VisitID:    visitID,
			SessionID:  sessID,
			ChunkIndex: 0,
			EventCount: 1,
			Events:     []byte(`[{"type":"click","timestamp":1710000000000,"x":10,"y":10}]`),
			StartedAt:  now.Add(-time.Duration(i+1) * time.Minute),
			EndedAt:    now.Add(-time.Duration(i) * time.Minute),
			CreatedAt:  now.Add(-time.Duration(i) * time.Minute),
			Device:     "desktop",
		}); err != nil {
			t.Fatalf("RecordReplayChunk %d: %v", i, err)
		}
		if _, _, err := h.svc.IngestError(ctx, service.RawErrorInput{
			WebsiteID: site.ID,
			SessionID: &sessID,
			VisitID:   &visitID,
			URLPath:   "/err-" + strconv.Itoa(i),
			ErrorType: "Error" + strconv.Itoa(i),
			Message:   "Failure " + strconv.Itoa(i),
			Now:       now.Add(-time.Duration(i+1) * time.Minute),
		}); err != nil {
			t.Fatalf("IngestError %d: %v", i, err)
		}
	}

	base := "/websites/" + site.ID.String()

	// S4: Heatmap density grid must not trap keyboard focus with 100 tab stops or grid roles.
	hmRR := doReq(t, h.mux, http.MethodGet, base+"/heatmaps?mode=click", owner.RawSessionToken, nil)
	if hmRR.Code != http.StatusOK {
		t.Fatalf("GET heatmaps = %d, want 200", hmRR.Code)
	}
	hmHTML := hmRR.Body.String()
	for _, forbidden := range []string{`role="grid"`, `role="row"`, `role="gridcell"`} {
		if strings.Contains(hmHTML, forbidden) {
			t.Fatalf("heatmaps HTML must not contain %s", forbidden)
		}
	}
	if gridIdx := strings.Index(hmHTML, `heatmap-density-wrap`); gridIdx >= 0 {
		gridEnd := strings.Index(hmHTML[gridIdx:], `heatmap-legend`)
		if gridEnd > 0 {
			gridSlice := hmHTML[gridIdx : gridIdx+gridEnd]
			if strings.Contains(gridSlice, `tabindex="0"`) {
				t.Fatalf("heatmap density grid must not contain tabindex=\"0\"")
			}
		}
	}
	if !strings.Contains(hmHTML, `class="heatmap-density-wrap" dir="ltr" aria-hidden="true"`) {
		t.Fatalf("heatmaps density grid wrapper missing aria-hidden=\"true\"")
	}
	if strings.Contains(hmHTML, `aria-pressed`) {
		t.Fatalf("heatmaps filter links must use aria-current=\"page\", not aria-pressed")
	}

	// UI NITs: replays & errors filter links use aria-current="page" (no aria-pressed) and pagination links have aria-label.
	for _, path := range []string{base + "/replays", base + "/errors"} {
		p1 := doReq(t, h.mux, http.MethodGet, path, owner.RawSessionToken, nil)
		if p1.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, p1.Code)
		}
		html1 := p1.Body.String()
		if strings.Contains(html1, `aria-pressed`) {
			t.Fatalf("GET %s must not use aria-pressed on <a> filter links", path)
		}
		if !strings.Contains(html1, `aria-current="page"`) {
			t.Fatalf("GET %s missing aria-current=\"page\" on active filter links", path)
		}
		if !strings.Contains(html1, `aria-label="Next page"`) {
			t.Fatalf("GET %s page 1 missing aria-label on next pagination arrow", path)
		}

		p2 := doReq(t, h.mux, http.MethodGet, path+"?page=2", owner.RawSessionToken, nil)
		if p2.Code != http.StatusOK {
			t.Fatalf("GET %s?page=2 = %d, want 200", path, p2.Code)
		}
		if !strings.Contains(p2.Body.String(), `aria-label="Previous page"`) {
			t.Fatalf("GET %s?page=2 missing aria-label on previous pagination arrow", path)
		}
	}

	// UI NITs: tokens.css & app.css expose and use CSS custom properties for heat-tier-* and replay-stage-frame.
	tokRR := doReq(t, h.mux, http.MethodGet, "/static/tokens.css", "", nil)
	if tokRR.Code != http.StatusOK {
		t.Fatalf("GET /static/tokens.css = %d, want 200", tokRR.Code)
	}
	tokCSS := tokRR.Body.String()
	for _, tok := range []string{
		"--heat-tier-1-bg:",
		"--heat-tier-1-border:",
		"--heat-tier-4-bg:",
		"--heat-tier-4-border:",
		"--replay-stage-bg:",
	} {
		if !strings.Contains(tokCSS, tok) {
			t.Fatalf("tokens.css missing %s", tok)
		}
	}

	appCSSRR := doReq(t, h.mux, http.MethodGet, "/static/app.css", "", nil)
	if appCSSRR.Code != http.StatusOK {
		t.Fatalf("GET /static/app.css = %d, want 200", appCSSRR.Code)
	}
	appCSS := appCSSRR.Body.String()
	for _, ref := range []string{
		"background: var(--replay-stage-bg);",
		"background: var(--heat-tier-1-bg);",
		"border-color: var(--heat-tier-4-border);",
	} {
		if !strings.Contains(appCSS, ref) {
			t.Fatalf("app.css missing token reference %q", ref)
		}
	}
	if strings.Contains(appCSS, ".heatmap-density-cell:focus-visible") {
		t.Fatalf("app.css should not retain dead .heatmap-density-cell:focus-visible rule")
	}
}
