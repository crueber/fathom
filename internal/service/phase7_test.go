package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

func gzipReplayTestPayload(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		t.Fatalf("gzip write failed: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip close failed: %v", err)
	}
	return buf.Bytes()
}

func TestScrubPIIAndNormalizeFingerprint(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJ1c2VyXzEyMyJ9.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"

	cases := []struct {
		name      string
		in        string
		wantSub   []string
		forbidSub []string
	}{
		{
			name:      "email",
			in:        "Failed login for alice.smith+test@corp.example.com at step 2",
			wantSub:   []string{"[email]"},
			forbidSub: []string{"alice.smith", "corp.example.com"},
		},
		{
			name:      "jwt and bearer and authorization header",
			in:        "Authorization: Bearer " + jwt + " failed; Bearer raw_token_12345",
			wantSub:   []string{"Authorization: [secret]", "Bearer [secret]"},
			forbidSub: []string{jwt, "raw_token_12345"},
		},
		{
			name:      "standalone jwt",
			in:        "Rejected JWT " + jwt + " at gateway",
			wantSub:   []string{"[jwt]"},
			forbidSub: []string{jwt},
		},
		{
			name:      "api secret tokens",
			in:        "keys: fathom_live_abc123 sk_live_123456789 ghp_abcdefghij1234 AIzaSyDaGmWKa4JsXZ-HjGw7ISLn_3namBGt",
			wantSub:   []string{"[secret]"},
			forbidSub: []string{"fathom_live_abc123", "sk_live_123456789", "ghp_abcdefghij1234", "AIzaSyDaGmWKa4JsXZ-HjGw7ISLn_3namBGt"},
		},
		{
			name:      "secret query parameters",
			in:        "GET https://api.example.com/cb?page=2&token=tok123&key=k456&secret=s789&password=pw1&passwd=pw2&auth=a3&code=c4&access_token=at5&api_key=ak6&apikey=ak7&client_secret=cs8&clientsecret=cs9&jwt=j10&session_id=sid11&sessionid=sid12&bearer=br13",
			wantSub:   []string{"page=2", "token=[redacted]", "key=[redacted]", "secret=[redacted]", "password=[redacted]", "passwd=[redacted]", "auth=[redacted]", "code=[redacted]", "access_token=[redacted]", "api_key=[redacted]", "apikey=[redacted]", "client_secret=[redacted]", "clientsecret=[redacted]", "jwt=[redacted]", "session_id=[redacted]", "sessionid=[redacted]", "bearer=[redacted]"},
			forbidSub: []string{"tok123", "k456", "s789", "pw1", "pw2", "a3", "c4", "at5", "ak6", "ak7", "cs8", "cs9", "j10", "sid11", "sid12", "br13"},
		},
		{
			name:      "credit card digit runs",
			in:        "declined 4111-1111-1111-1111 and 4242 4242 4242 4242 and 4532015112830366 at ts 1714564800000",
			wantSub:   []string{"[card]", "1714564800000"},
			forbidSub: []string{"4111-1111-1111-1111", "4242 4242 4242 4242", "4532015112830366"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ScrubPII(tc.in)
			for _, sub := range tc.wantSub {
				if !strings.Contains(got, sub) {
					t.Fatalf("ScrubPII(%q) = %q, expected substring %q", tc.in, got, sub)
				}
			}
			for _, sub := range tc.forbidSub {
				if strings.Contains(got, sub) {
					t.Fatalf("ScrubPII(%q) = %q, unexpectedly retained %q", tc.in, got, sub)
				}
			}
		})
	}

	m1 := NormalizeErrorMessageForFingerprint("User  550e8400-e29b-41d4-a716-446655440000   ptr 0x7fff5fbff8a0 failed after 15000ms for bob@example.com")
	m2 := NormalizeErrorMessageForFingerprint("User 123e4567-e89b-12d3-a456-426614174000 ptr 0xdeadbeef failed after 99999ms for carol@test.org")
	if m1 != m2 {
		t.Fatalf("expected identical normalized messages:\n  m1=%q\n  m2=%q", m1, m2)
	}
	if m1 != "User [uuid] ptr [hex] failed after [num]ms for [email]" {
		t.Fatalf("unexpected normalized message: %q", m1)
	}
}

func TestParseStackTraceV8FirefoxSafariAndFrameCap(t *testing.T) {
	v8Stack := `TypeError: Cannot read properties of undefined
    at handleClick (https://app.example.com/assets/app.js?token=secret123#frag:42:17)
    at async https://app.example.com/main.js?v=9:10:5
    at vendorCall (https://app.example.com/node_modules/lodash/index.js:120:4)
    at extCall (chrome-extension://abcdef/content.js:8:2)
    at relHandler (/static/chunk.js?k=1:77:3)`

	v8Frames := ParseStackTrace(v8Stack, "app.example.com")
	if len(v8Frames) != 5 {
		t.Fatalf("expected 5 V8 frames, got %d: %+v", len(v8Frames), v8Frames)
	}
	if v8Frames[0].Function != "handleClick" || v8Frames[0].File != "https://app.example.com/assets/app.js" || v8Frames[0].Line != 42 || v8Frames[0].Col != 17 || !v8Frames[0].InApp {
		t.Fatalf("unexpected V8 frame[0]: %+v", v8Frames[0])
	}
	if v8Frames[1].Function != "" || v8Frames[1].File != "https://app.example.com/main.js" || v8Frames[1].Line != 10 || v8Frames[1].Col != 5 || !v8Frames[1].InApp {
		t.Fatalf("unexpected V8 frame[1]: %+v", v8Frames[1])
	}
	if v8Frames[2].InApp {
		t.Fatalf("expected /node_modules/ frame to have InApp=false: %+v", v8Frames[2])
	}
	if v8Frames[3].InApp {
		t.Fatalf("expected chrome-extension frame to have InApp=false: %+v", v8Frames[3])
	}
	if !v8Frames[4].InApp || v8Frames[4].File != "/static/chunk.js" {
		t.Fatalf("expected relative /static/chunk.js to have InApp=true: %+v", v8Frames[4])
	}

	ffStack := `submitOrder@https://app.example.com/checkout.js?auth=xyz#top:99:12
@https://app.example.com/@scope/pkg.js:15:3
mozExt@moz-extension://1234/bg.js:1:2
safariExt@safari-extension://5678/bg.js:4:5
external@https://cdn.other.org/lib.js:22:1`

	ffFrames := ParseStackTrace(ffStack, "https://app.example.com")
	if len(ffFrames) != 5 {
		t.Fatalf("expected 5 Firefox/Safari frames, got %d: %+v", len(ffFrames), ffFrames)
	}
	if ffFrames[0].Function != "submitOrder" || ffFrames[0].File != "https://app.example.com/checkout.js" || ffFrames[0].Line != 99 || ffFrames[0].Col != 12 || !ffFrames[0].InApp {
		t.Fatalf("unexpected FF frame[0]: %+v", ffFrames[0])
	}
	if ffFrames[1].Function != "" || ffFrames[1].File != "https://app.example.com/@scope/pkg.js" || !ffFrames[1].InApp {
		t.Fatalf("unexpected FF scoped package frame[1]: %+v", ffFrames[1])
	}
	if ffFrames[2].InApp || ffFrames[3].InApp || ffFrames[4].InApp {
		t.Fatalf("expected extension and external frames to have InApp=false: %+v", ffFrames[2:])
	}

	// Verify 50-frame cap
	var huge strings.Builder
	for i := 0; i < 75; i++ {
		fmt.Fprintf(&huge, "    at fn%d (https://app.example.com/f%d.js:%d:1)\n", i, i, i+1)
	}
	capped := ParseStackTrace(huge.String(), "app.example.com")
	if len(capped) != 50 {
		t.Fatalf("expected stack frames capped at 50, got %d", len(capped))
	}
	if capped[49].Function != "fn49" {
		t.Fatalf("expected last capped frame to be fn49, got %+v", capped[49])
	}
}

func TestComputeErrorFingerprintAndDeterministicIssueID(t *testing.T) {
	siteA := uuid.New()
	siteB := uuid.New()

	frames1 := []domain.ErrorFrame{
		{Function: "a", File: "/a.js", Line: 1, Col: 2, InApp: true},
		{Function: "b", File: "/b.js", Line: 3, Col: 4, InApp: true},
		{Function: "c", File: "/c.js", Line: 5, Col: 6, InApp: true},
		{Function: "d", File: "/d1.js", Line: 7, Col: 8, InApp: true},
	}
	frames2 := []domain.ErrorFrame{
		{Function: "a", File: "/a.js", Line: 1, Col: 2, InApp: true},
		{Function: "b", File: "/b.js", Line: 3, Col: 4, InApp: true},
		{Function: "c", File: "/c.js", Line: 5, Col: 6, InApp: true},
		{Function: "d", File: "/d2.js", Line: 99, Col: 10, InApp: true},
	}

	fp1 := ComputeErrorFingerprint(siteA, "TypeError", "Request 550e8400-e29b-41d4-a716-446655440000 failed for user@a.com", frames1)
	fp2 := ComputeErrorFingerprint(siteA, "TypeError", "Request 123e4567-e89b-12d3-a456-426614174000 failed for other@b.org", frames2)
	if len(fp1) != 64 {
		t.Fatalf("expected 64-char SHA-256 hex fingerprint, got len=%d (%q)", len(fp1), fp1)
	}
	if fp1 != fp2 {
		t.Fatalf("expected identical fingerprints when volatile tokens & 4th frame differ: %q vs %q", fp1, fp2)
	}

	fpOtherSite := ComputeErrorFingerprint(siteB, "TypeError", "Request 550e8400-e29b-41d4-a716-446655440000 failed for user@a.com", frames1)
	if fpOtherSite == fp1 {
		t.Fatalf("expected different fingerprint across websites")
	}

	id1 := DeterministicIssueID(siteA, fp1)
	id2 := DeterministicIssueID(siteA, fp1)
	if id1 != id2 {
		t.Fatalf("expected deterministic UUIDv5 issue ID, got %s vs %s", id1, id2)
	}
	if id1 != domain.DeterministicIssueID(siteA, fp1) {
		t.Fatalf("expected service.DeterministicIssueID to match domain.DeterministicIssueID")
	}
	if id1.Version() != 5 {
		t.Fatalf("expected UUID version 5, got %d", id1.Version())
	}
	if DeterministicIssueID(siteB, fp1) == id1 {
		t.Fatalf("expected distinct issue ID across websites")
	}
}

func TestPhase7RBACAndRecorderConfig(t *testing.T) {
	ctx := context.Background()
	svc, st, _ := newTestService(t, baseConfig())

	admin := seedTestUser(t, st, "p7admin", domain.RoleAdmin)
	owner := seedTestUser(t, st, "p7owner", domain.RoleUser)
	member := seedTestUser(t, st, "p7member", domain.RoleUser)
	viewer := seedTestUser(t, st, "p7viewer", domain.RoleUser)
	outsider := seedTestUser(t, st, "p7outsider", domain.RoleUser)

	team, err := svc.CreateTeam(ctx, owner, "Product Team")
	if err != nil {
		t.Fatalf("CreateTeam failed: %v", err)
	}
	if _, err := svc.AddTeamMember(ctx, owner, team.ID, member.User.ID, domain.TeamRoleMember); err != nil {
		t.Fatalf("AddTeamMember member failed: %v", err)
	}
	if _, err := svc.AddTeamMember(ctx, owner, team.ID, viewer.User.ID, domain.TeamRoleViewOnly); err != nil {
		t.Fatalf("AddTeamMember viewer failed: %v", err)
	}

	site, err := svc.CreateWebsite(ctx, owner, "App", "app.example.com", &team.ID)
	if err != nil {
		t.Fatalf("CreateWebsite failed: %v", err)
	}

	// Default recorder config
	pubCfg, err := svc.GetRecorderPublicConfig(ctx, site.ID)
	if err != nil {
		t.Fatalf("GetRecorderPublicConfig failed: %v", err)
	}
	if pubCfg.Enabled || pubCfg.MaskLevel != domain.MaskLevelBalanced || pubCfg.MaxDuration != domain.DefaultReplayMaxDuration {
		t.Fatalf("unexpected default public recorder config: %+v", pubCfg)
	}

	// Outsider must receive ErrNotFound BEFORE parameter validation across all endpoints!
	if _, err := svc.GetWebsiteRecorderConfig(ctx, outsider, site.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider GetWebsiteRecorderConfig: got %v, want ErrNotFound", err)
	}
	if _, err := svc.UpdateWebsiteRecorderConfig(ctx, outsider, site.ID, true, domain.ReplayConfig{MaskLevel: "bad"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider UpdateWebsiteRecorderConfig: got %v, want ErrNotFound", err)
	}
	if _, err := svc.ListReplays(ctx, outsider, site.ID, domain.ReplayListQuery{}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider ListReplays: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetReplay(ctx, outsider, site.ID, uuid.Nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider GetReplay(nil): got %v, want ErrNotFound", err)
	}
	if err := svc.DeleteReplay(ctx, outsider, site.ID, uuid.Nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider DeleteReplay(nil): got %v, want ErrNotFound", err)
	}
	if _, err := svc.SaveReplay(ctx, outsider, site.ID, uuid.Nil, strings.Repeat("x", 200), ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider SaveReplay(invalid): got %v, want ErrNotFound", err)
	}
	if err := svc.UnsaveReplay(ctx, outsider, site.ID, uuid.Nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider UnsaveReplay(nil): got %v, want ErrNotFound", err)
	}
	if _, err := svc.ListHeatmapPages(ctx, outsider, site.ID, time.Time{}, time.Time{}, "", 10); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider ListHeatmapPages: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetHeatmapSummary(ctx, outsider, site.ID, "", time.Time{}, time.Time{}, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider GetHeatmapSummary(empty path): got %v, want ErrNotFound", err)
	}
	if _, err := svc.ListErrorIssues(ctx, outsider, site.ID, domain.ErrorListQuery{Status: "bad"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider ListErrorIssues(bad status): got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetErrorStats(ctx, outsider, site.ID, time.Time{}, time.Time{}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider GetErrorStats: got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetErrorSeries(ctx, outsider, site.ID, nil, time.Time{}, time.Time{}, "UTC", "bad"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider GetErrorSeries(bad unit): got %v, want ErrNotFound", err)
	}
	if _, err := svc.GetErrorIssue(ctx, outsider, site.ID, uuid.Nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider GetErrorIssue(nil): got %v, want ErrNotFound", err)
	}
	if _, _, err := svc.ListErrorEvents(ctx, outsider, site.ID, uuid.Nil, 1, 10); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider ListErrorEvents(nil): got %v, want ErrNotFound", err)
	}
	if _, err := svc.UpdateErrorIssueStatus(ctx, outsider, site.ID, uuid.Nil, "bad"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider UpdateErrorIssueStatus(bad): got %v, want ErrNotFound", err)
	}
	if err := svc.DeleteErrorIssue(ctx, outsider, site.ID, uuid.Nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider DeleteErrorIssue(nil): got %v, want ErrNotFound", err)
	}

	// Viewer can read recorder config, cannot manage/write
	if w, err := svc.GetWebsiteRecorderConfig(ctx, viewer, site.ID); err != nil || w.ID != site.ID {
		t.Fatalf("viewer GetWebsiteRecorderConfig failed: w=%+v err=%v", w, err)
	}
	if _, err := svc.UpdateWebsiteRecorderConfig(ctx, viewer, site.ID, true, domain.DefaultReplayConfig()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer UpdateWebsiteRecorderConfig: got %v, want ErrForbidden", err)
	}
	if _, err := svc.SaveReplay(ctx, viewer, site.ID, uuid.New(), "n", ""); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer SaveReplay: got %v, want ErrForbidden", err)
	}
	if err := svc.UnsaveReplay(ctx, viewer, site.ID, uuid.New()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer UnsaveReplay: got %v, want ErrForbidden", err)
	}
	if _, err := svc.UpdateErrorIssueStatus(ctx, viewer, site.ID, uuid.New(), domain.ErrorStatusResolved); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer UpdateErrorIssueStatus: got %v, want ErrForbidden", err)
	}
	if err := svc.DeleteReplay(ctx, viewer, site.ID, uuid.New()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer DeleteReplay: got %v, want ErrForbidden", err)
	}
	if err := svc.DeleteErrorIssue(ctx, viewer, site.ID, uuid.New()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer DeleteErrorIssue: got %v, want ErrForbidden", err)
	}

	// Team member (writer, non-manager) cannot manage recorder config or delete replays/issues
	if _, err := svc.UpdateWebsiteRecorderConfig(ctx, member, site.ID, true, domain.DefaultReplayConfig()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("member UpdateWebsiteRecorderConfig: got %v, want ErrForbidden", err)
	}
	if err := svc.DeleteReplay(ctx, member, site.ID, uuid.New()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("member DeleteReplay: got %v, want ErrForbidden", err)
	}
	if err := svc.DeleteErrorIssue(ctx, member, site.ID, uuid.New()); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("member DeleteErrorIssue: got %v, want ErrForbidden", err)
	}

	// Owner/admin can update recorder config
	if _, err := svc.UpdateWebsiteRecorderConfig(ctx, owner, site.ID, true, domain.ReplayConfig{MaskLevel: "nope"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid MaskLevel, got %v", err)
	}
	updated, err := svc.UpdateWebsiteRecorderConfig(ctx, admin, site.ID, true, domain.ReplayConfig{
		ReplayEnabled:     true,
		HeatmapEnabled:    true,
		SampleRate:        0.5,
		HeatmapSampleRate: 0.8,
		MaskLevel:         domain.MaskLevelStrict,
		MaxDuration:       600,
		BlockSelector:     ".pii",
	})
	if err != nil {
		t.Fatalf("admin UpdateWebsiteRecorderConfig failed: %v", err)
	}
	if !updated.RecorderEnabled || updated.ReplayConfig.SampleRate != 0.5 || updated.ReplayConfig.MaskLevel != domain.MaskLevelStrict {
		t.Fatalf("unexpected updated website recorder config: %+v", updated)
	}
	pubCfg, err = svc.GetRecorderPublicConfig(ctx, site.ID)
	if err != nil || !pubCfg.Enabled || pubCfg.SampleRate != 0.5 || pubCfg.BlockSelector != ".pii" {
		t.Fatalf("unexpected public recorder config after update: %+v err=%v", pubCfg, err)
	}

	// Explicit sampleRate: 0 and heatmapSampleRate: 0 must be preserved (never overwritten to 1.0)
	zeroed, err := svc.UpdateWebsiteRecorderConfig(ctx, admin, site.ID, true, domain.ReplayConfig{
		ReplayEnabled:     true,
		HeatmapEnabled:    true,
		SampleRate:        0,
		HeatmapSampleRate: 0,
		MaskLevel:         domain.MaskLevelBalanced,
		MaxDuration:       1800,
	})
	if err != nil {
		t.Fatalf("UpdateWebsiteRecorderConfig zero sample rates failed: %v", err)
	}
	if zeroed.ReplayConfig.SampleRate != 0 || zeroed.ReplayConfig.HeatmapSampleRate != 0 {
		t.Fatalf("expected explicit 0 sample rates preserved, got %+v", zeroed.ReplayConfig)
	}
	zeroPub, err := svc.GetRecorderPublicConfig(ctx, site.ID)
	if err != nil || zeroPub.SampleRate != 0 || zeroPub.HeatmapSampleRate != 0 {
		t.Fatalf("expected public config to preserve explicit 0 sample rates, got %+v err=%v", zeroPub, err)
	}
}

func TestPhase7ReplaysHeatmapsErrorsAndResetWebsite(t *testing.T) {
	ctx := context.Background()
	cfg := baseConfig()
	cfg.ErrorsPerMinute = 2
	svc, st, nowPtr := newTestService(t, cfg)
	now := *nowPtr

	owner := seedTestUser(t, st, "owner", domain.RoleUser)
	member := seedTestUser(t, st, "member", domain.RoleUser)
	viewer := seedTestUser(t, st, "viewer", domain.RoleUser)

	team, err := svc.CreateTeam(ctx, owner, "Core")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	_, _ = svc.AddTeamMember(ctx, owner, team.ID, member.User.ID, domain.TeamRoleMember)
	_, _ = svc.AddTeamMember(ctx, owner, team.ID, viewer.User.ID, domain.TeamRoleViewOnly)

	site1, err := svc.CreateWebsite(ctx, owner, "Site1", "site1.example.com", &team.ID)
	if err != nil {
		t.Fatalf("CreateWebsite site1: %v", err)
	}
	site2, err := svc.CreateWebsite(ctx, owner, "Site2", "site2.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite site2: %v", err)
	}

	// --- 1. Replays ---
	sess1 := uuid.New()
	visit1 := uuid.New()
	sess2 := uuid.New()
	visit2 := uuid.New()
	otherSess := uuid.New()
	otherVisit := uuid.New()

	if err := st.IngestEvents(ctx, []store.EventEnvelope{
		{
			EventID: uuid.New(), WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1,
			EventType: 1, URLPath: "/pricing", Browser: "chrome", OS: "linux", Device: "desktop", Country: "US", CreatedAt: now,
		},
		{
			EventID: uuid.New(), WebsiteID: site1.ID, SessionID: sess2, VisitID: visit2,
			EventType: 1, URLPath: "/docs", Browser: "safari", OS: "ios", Device: "mobile", Country: "CA", CreatedAt: now.Add(time.Minute),
		},
	}); err != nil {
		t.Fatalf("IngestEvents failed: %v", err)
	}

	// Chunk validation
	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty chunk IDs, got %v", err)
	}
	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID: site1.ID, VisitID: visit1, SessionID: sess1, ChunkIndex: -1, Events: []byte("[]"),
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for negative chunkIndex, got %v", err)
	}
	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID: site1.ID, VisitID: visit1, SessionID: sess1, ChunkIndex: 0, Events: []byte("  "),
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty events, got %v", err)
	}

	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID: site1.ID, VisitID: visit1, SessionID: sess1, ChunkIndex: 0, EventCount: 2,
		Events:    gzipReplayTestPayload(t, []byte(`[{"type":2,"ts":1000},{"type":3,"ts":1010}]`)),
		StartedAt: now, EndedAt: now.Add(10 * time.Second), CreatedAt: now,
	}); err != nil {
		t.Fatalf("RecordReplayChunk 0 failed: %v", err)
	}
	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID: site1.ID, VisitID: visit1, SessionID: sess1, ChunkIndex: 1, EventCount: 1,
		Events:    []byte(`[{"type":3,"ts":2000}]`),
		StartedAt: now.Add(10 * time.Second), EndedAt: now.Add(25 * time.Second), CreatedAt: now.Add(25 * time.Second),
	}); err != nil {
		t.Fatalf("RecordReplayChunk 1 failed: %v", err)
	}
	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID: site1.ID, VisitID: visit2, SessionID: sess2, ChunkIndex: 0, EventCount: 1,
		Events:    []byte(`[{"type":2,"ts":3000}]`),
		StartedAt: now.Add(time.Minute), EndedAt: now.Add(75 * time.Second), CreatedAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatalf("RecordReplayChunk visit2 failed: %v", err)
	}
	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID: site2.ID, VisitID: otherVisit, SessionID: otherSess, ChunkIndex: 0, EventCount: 1,
		Events:    []byte(`[{"type":2,"ts":4000}]`),
		StartedAt: now, EndedAt: now.Add(5 * time.Second), CreatedAt: now,
	}); err != nil {
		t.Fatalf("RecordReplayChunk site2 failed: %v", err)
	}

	// SaveReplay validation & nonexistent visit
	if _, err := svc.SaveReplay(ctx, member, site1.ID, uuid.New(), "Missing", ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound saving nonexistent replay, got %v", err)
	}
	if _, err := svc.SaveReplay(ctx, member, site1.ID, visit1, strings.Repeat("a", 101), ""); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for >100 rune name, got %v", err)
	}
	saved, err := svc.SaveReplay(ctx, member, site1.ID, visit1, "  Pricing Bug ", " Stalled modal  ")
	if err != nil {
		t.Fatalf("SaveReplay failed: %v", err)
	}
	if saved.Name != "Pricing Bug" || saved.Notes != "Stalled modal" || saved.SessionID != sess1 {
		t.Fatalf("unexpected saved replay: %+v", saved)
	}

	listRes, err := svc.ListReplays(ctx, viewer, site1.ID, domain.ReplayListQuery{
		SavedOnly: true,
		Search:    "pricing",
	})
	if err != nil || listRes.Total != 1 || len(listRes.Data) != 1 {
		t.Fatalf("ListReplays saved/search failed: res=%+v err=%v", listRes, err)
	}
	sum := listRes.Data[0]
	if sum.ReplayID != visit1 || sum.ChunkCount != 2 || sum.EventCount != 3 || sum.DurationSeconds != 25 || sum.EntryPage != "/pricing" || !sum.IsSaved {
		t.Fatalf("unexpected replay summary: %+v", sum)
	}

	detail, err := svc.GetReplay(ctx, viewer, site1.ID, visit1)
	if err != nil || len(detail.Events) != 3 {
		t.Fatalf("GetReplay failed: len=%d err=%v", len(detail.Events), err)
	}

	if err := svc.UnsaveReplay(ctx, member, site1.ID, visit1); err != nil {
		t.Fatalf("UnsaveReplay failed: %v", err)
	}
	if err := svc.DeleteReplay(ctx, owner, site1.ID, visit2); err != nil {
		t.Fatalf("DeleteReplay failed: %v", err)
	}
	if _, err := svc.GetReplay(ctx, viewer, site1.ID, visit2); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after DeleteReplay, got %v", err)
	}

	// --- 2. Heatmaps ---
	if err := svc.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1, EventType: domain.HeatmapEventClick, URLPath: "/pricing", X: 500, Y: 250, ViewportW: 1000, ViewportH: 1000, Selector: "#cta", Device: "desktop", CreatedAt: now},
		{WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1, EventType: domain.HeatmapEventClick, URLPath: "/pricing", X: 505, Y: 255, ViewportW: 1000, ViewportH: 1000, Selector: "#cta", Device: "desktop", CreatedAt: now.Add(time.Second)},
		{WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1, EventType: domain.HeatmapEventScroll, URLPath: "/pricing", ScrollPct: 10, Device: "desktop", CreatedAt: now.Add(2 * time.Second)},
		{WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1, EventType: domain.HeatmapEventScroll, URLPath: "/pricing", ScrollPct: 40, Device: "desktop", CreatedAt: now.Add(3 * time.Second)},
		{WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1, EventType: domain.HeatmapEventScroll, URLPath: "/pricing", ScrollPct: 60, Device: "desktop", CreatedAt: now.Add(4 * time.Second)},
		{WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1, EventType: domain.HeatmapEventScroll, URLPath: "/pricing", ScrollPct: 90, Device: "desktop", CreatedAt: now.Add(5 * time.Second)},
		{WebsiteID: site2.ID, SessionID: otherSess, VisitID: otherVisit, EventType: domain.HeatmapEventClick, URLPath: "/other", X: 100, Y: 100, ViewportW: 1000, ViewportH: 1000, Selector: "a", Device: "desktop", CreatedAt: now},
	}); err != nil {
		t.Fatalf("RecordHeatmapEvents failed: %v", err)
	}

	hmPages, err := svc.ListHeatmapPages(ctx, viewer, site1.ID, now.Add(-time.Hour), now.Add(time.Hour), "desktop", 10)
	if err != nil || len(hmPages) != 1 || hmPages[0].Clicks != 2 || hmPages[0].Scrolls != 4 || hmPages[0].AvgScrollPct != 50 {
		t.Fatalf("unexpected ListHeatmapPages: pages=%+v err=%v", hmPages, err)
	}

	hmSum, err := svc.GetHeatmapSummary(ctx, viewer, site1.ID, "/pricing", now.Add(-time.Hour), now.Add(time.Hour), "desktop")
	if err != nil {
		t.Fatalf("GetHeatmapSummary failed: %v", err)
	}
	if hmSum.TotalClicks != 2 || hmSum.TotalScrolls != 4 || len(hmSum.Buckets) != 1 || hmSum.Buckets[0].XPct != 50 || hmSum.Buckets[0].YPct != 25 || hmSum.Buckets[0].Count != 2 {
		t.Fatalf("unexpected heatmap summary buckets: %+v", hmSum)
	}
	for i, b := range hmSum.ScrollBands {
		if b.Count != 1 {
			t.Fatalf("expected 1 scroll in band[%d] (%s), got %+v", i, b.Band, hmSum.ScrollBands)
		}
	}
	if len(hmSum.TopSelectors) != 1 || hmSum.TopSelectors[0].Selector != "#cta" || hmSum.TopSelectors[0].Count != 2 {
		t.Fatalf("unexpected top selectors: %+v", hmSum.TopSelectors)
	}

	// --- 3. Errors, PII scrubbing, Rate Limit, Status Transitions ---
	issue1, ev1, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID:   site1.ID,
		SessionID:   &sess1,
		VisitID:     &visit1,
		URLPath:     "/checkout?token=secret123",
		Browser:     "chrome",
		OS:          "linux",
		Device:      "desktop",
		Country:     "US",
		ErrorType:   "TypeError",
		Message:     "User alice@example.com failed with sk_live_123456789",
		Stack:       "TypeError: fail\n    at pay (https://site1.example.com/pay.js?key=abc:10:4)",
		Release:     "v1.0.0",
		Environment: "prod",
		Breadcrumbs: json.RawMessage(`[{"url":"https://site1.example.com?code=xyz","email":"alice@example.com"}]`),
		Context:     json.RawMessage(`{"auth":"Bearer my_secret_token"}`),
		Now:         now,
	})
	if err != nil {
		t.Fatalf("IngestError #1 failed: %v", err)
	}
	if strings.Contains(ev1.Message, "alice@example.com") || strings.Contains(ev1.Message, "sk_live_123456789") {
		t.Fatalf("expected PII scrubbed in event message, got %q", ev1.Message)
	}
	if !strings.Contains(ev1.URLPath, "token=[redacted]") {
		t.Fatalf("expected URLPath query scrubbed, got %q", ev1.URLPath)
	}
	if strings.Contains(string(ev1.Breadcrumbs), "alice@example.com") || strings.Contains(string(ev1.Breadcrumbs), "xyz") {
		t.Fatalf("expected breadcrumbs scrubbed, got %s", ev1.Breadcrumbs)
	}
	if strings.Contains(string(ev1.Context), "my_secret_token") {
		t.Fatalf("expected context scrubbed, got %s", ev1.Context)
	}
	if len(ev1.Frames) != 1 || !ev1.Frames[0].InApp || ev1.Frames[0].File != "https://site1.example.com/pay.js" {
		t.Fatalf("unexpected parsed frames on event: %+v", ev1.Frames)
	}

	// Resolve issue1, then ingest same error in same minute (#2 of 2) -> reopens resolved -> unresolved!
	resolved, err := svc.UpdateErrorIssueStatus(ctx, member, site1.ID, issue1.ID, domain.ErrorStatusResolved)
	if err != nil || resolved.Status != domain.ErrorStatusResolved || resolved.ResolvedAt == nil {
		t.Fatalf("UpdateErrorIssueStatus resolved failed: %+v err=%v", resolved, err)
	}

	issue1Reopened, _, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site1.ID,
		SessionID: &sess2,
		ErrorType: "TypeError",
		Message:   "User bob@example.com failed with sk_live_987654321",
		Stack:     "TypeError: fail\n    at pay (https://site1.example.com/pay.js:10:4)",
		Now:       now.Add(10 * time.Second),
	})
	if err != nil {
		t.Fatalf("IngestError #2 regression failed: %v", err)
	}
	if issue1Reopened.ID != issue1.ID || issue1Reopened.Occurrences != 2 || issue1Reopened.Status != domain.ErrorStatusUnresolved || issue1Reopened.ResolvedAt != nil {
		t.Fatalf("expected resolved issue to reopen on regression, got %+v", issue1Reopened)
	}

	// 3rd error in same minute exceeds ErrorsPerMinute=2 -> ErrRateLimited
	if _, _, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site1.ID,
		ErrorType: "TypeError",
		Message:   "rate limited",
		Now:       now.Add(20 * time.Second),
	}); !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited on 3rd error in same minute, got %v", err)
	}

	// Next minute succeeds; mark issue ignored and verify new occurrence keeps ignored status
	if _, err := svc.UpdateErrorIssueStatus(ctx, member, site1.ID, issue1.ID, domain.ErrorStatusIgnored); err != nil {
		t.Fatalf("UpdateErrorIssueStatus ignored failed: %v", err)
	}
	*nowPtr = now.Add(time.Minute)
	issueIgnored, _, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site1.ID,
		SessionID: &sess1,
		ErrorType: "TypeError",
		Message:   "User carol@example.com failed with sk_live_111111111",
		Stack:     "TypeError: fail\n    at pay (https://site1.example.com/pay.js:10:4)",
		Now:       *nowPtr,
	})
	if err != nil {
		t.Fatalf("IngestError next minute failed: %v", err)
	}
	if issueIgnored.Status != domain.ErrorStatusIgnored || issueIgnored.Occurrences != 3 {
		t.Fatalf("expected ignored issue to stay ignored with occurrences=3, got %+v", issueIgnored)
	}

	// Site2 error (must survive site1 reset)
	if _, _, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site2.ID,
		SessionID: &otherSess,
		ErrorType: "RangeError",
		Message:   "out of range",
		Now:       now,
	}); err != nil {
		t.Fatalf("IngestError site2 failed: %v", err)
	}

	// Stats, Series, Issue detail, Events list
	errStats, err := svc.GetErrorStats(ctx, viewer, site1.ID, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || errStats.TotalIssues != 1 || errStats.IgnoredIssues != 1 || errStats.TotalEvents != 3 || errStats.AffectedSessions != 2 {
		t.Fatalf("unexpected GetErrorStats: %+v err=%v", errStats, err)
	}
	if _, err := svc.GetErrorSeries(ctx, viewer, site1.ID, nil, now.Add(-time.Hour), now.Add(time.Hour), "UTC", "minute"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for unsupported unit=minute, got %v", err)
	}
	series, err := svc.GetErrorSeries(ctx, viewer, site1.ID, &issue1.ID, now.Add(-time.Hour), now.Add(time.Hour), "UTC", "hour")
	if err != nil || len(series) != 1 || series[0].Y != 3 {
		t.Fatalf("unexpected GetErrorSeries: %+v err=%v", series, err)
	}
	evList, evTotal, err := svc.ListErrorEvents(ctx, viewer, site1.ID, issue1.ID, 1, 10)
	if err != nil || evTotal != 3 || len(evList) != 3 {
		t.Fatalf("unexpected ListErrorEvents: total=%d len=%d err=%v", evTotal, len(evList), err)
	}
	gotIssue, err := svc.GetErrorIssue(ctx, viewer, site1.ID, issue1.ID)
	if err != nil || gotIssue.ID != issue1.ID {
		t.Fatalf("GetErrorIssue failed: %+v err=%v", gotIssue, err)
	}

	// --- 4. ResetWebsite purges all Phase 7 data for site1 while leaving site2 intact ---
	if err := svc.ResetWebsite(ctx, owner, site1.ID); err != nil {
		t.Fatalf("ResetWebsite site1 failed: %v", err)
	}

	replaysAfter, err := svc.ListReplays(ctx, viewer, site1.ID, domain.ReplayListQuery{})
	if err != nil || replaysAfter.Total != 0 {
		t.Fatalf("expected 0 replays after reset, got %+v err=%v", replaysAfter, err)
	}
	hmAfter, err := svc.ListHeatmapPages(ctx, viewer, site1.ID, now.Add(-time.Hour), now.Add(time.Hour), "", 10)
	if err != nil || len(hmAfter) != 0 {
		t.Fatalf("expected 0 heatmap pages after reset, got %+v err=%v", hmAfter, err)
	}
	issuesAfter, err := svc.ListErrorIssues(ctx, viewer, site1.ID, domain.ErrorListQuery{})
	if err != nil || issuesAfter.Total != 0 {
		t.Fatalf("expected 0 error issues after reset, got %+v err=%v", issuesAfter, err)
	}

	// Site2 data remains intact
	site2Replays, err := svc.ListReplays(ctx, owner, site2.ID, domain.ReplayListQuery{})
	if err != nil || site2Replays.Total != 1 {
		t.Fatalf("expected site2 replay preserved after site1 reset, got %+v err=%v", site2Replays, err)
	}
	site2Issues, err := svc.ListErrorIssues(ctx, owner, site2.ID, domain.ErrorListQuery{})
	if err != nil || site2Issues.Total != 1 {
		t.Fatalf("expected site2 error issue preserved after site1 reset, got %+v err=%v", site2Issues, err)
	}

	// DeleteErrorIssue on site2
	if err := svc.DeleteErrorIssue(ctx, owner, site2.ID, site2Issues.Data[0].ID); err != nil {
		t.Fatalf("DeleteErrorIssue site2 failed: %v", err)
	}
	if _, err := svc.GetErrorIssue(ctx, owner, site2.ID, site2Issues.Data[0].ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after DeleteErrorIssue, got %v", err)
	}
}

func TestServiceRequireReplayErrorStoreNilGuard(t *testing.T) {
	st := struct{ store.MetadataStore }{NewMemStore()}
	svc := New(st, baseConfig())
	if err := svc.requireReplayErrorStore(); err == nil {
		t.Fatalf("expected error when store does not implement ReplayErrorStore")
	}
	if _, err := svc.GetRecorderPublicConfig(context.Background(), uuid.New()); err == nil {
		t.Fatalf("expected error from GetRecorderPublicConfig when ReplayErrorStore unavailable")
	}
}

func TestPhase7IngestErrorCapsBoundedGzipAndDeleteUserSetNull(t *testing.T) {
	ctx := context.Background()
	cfg := baseConfig()
	cfg.ErrorsPerMinute = 50
	svc, st, nowPtr := newTestService(t, cfg)
	now := *nowPtr

	owner := seedTestUser(t, st, "bounds-owner", domain.RoleUser)
	member := seedTestUser(t, st, "bounds-member", domain.RoleUser)
	team, err := svc.CreateTeam(ctx, owner, "Bounds Team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := svc.AddTeamMember(ctx, owner, team.ID, member.User.ID, domain.TeamRoleMember); err != nil {
		t.Fatalf("AddTeamMember: %v", err)
	}
	site, err := svc.CreateWebsite(ctx, owner, "Bounds Site", "bounds.example.com", &team.ID)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}

	// 1. IngestError bounds Message (<=500 runes) and Stack (<=8192 bytes) before scrubbing,
	// and rejects Breadcrumbs/Context > 8192 bytes cleanly.
	longMsg := strings.Repeat("m", 2500)
	longStack := strings.Repeat("s", 12_000)
	issue, ev, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site.ID,
		ErrorType: "RangeError",
		Message:   longMsg,
		Stack:     longStack,
		Now:       now,
	})
	if err != nil {
		t.Fatalf("IngestError with long message/stack failed: %v", err)
	}
	if utf8.RuneCountInString(ev.Message) != domain.MaxErrorMessageRunes {
		t.Fatalf("expected message capped at %d runes, got %d", domain.MaxErrorMessageRunes, utf8.RuneCountInString(ev.Message))
	}
	if len(issue.SampleStack) != 8_192 {
		t.Fatalf("expected SampleStack capped at 8192 bytes, got %d", len(issue.SampleStack))
	}

	oversizedBreadcrumbs := json.RawMessage(`[{"msg":"` + strings.Repeat("b", 8_500) + `"}]`)
	if _, _, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID:   site.ID,
		ErrorType:   "TypeError",
		Message:     "boom",
		Breadcrumbs: oversizedBreadcrumbs,
		Now:         now,
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for >8192 breadcrumbs, got %v", err)
	}

	oversizedContext := json.RawMessage(`{"blob":"` + strings.Repeat("c", 8_500) + `"}`)
	if _, _, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site.ID,
		ErrorType: "TypeError",
		Message:   "boom",
		Context:   oversizedContext,
		Now:       now,
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for >8192 context, got %v", err)
	}

	// 2. Bounded gzip decompression rejects compressed payload > MaxDecompressedReplayBytes.
	oversizedReplay := append([]byte(`["`), bytes.Repeat([]byte("r"), domain.MaxDecompressedReplayBytes+64)...)
	oversizedReplay = append(oversizedReplay, []byte(`"]`)...)
	bomb := gzipReplayTestPayload(t, oversizedReplay)

	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID:  site.ID,
		VisitID:    uuid.New(),
		SessionID:  uuid.New(),
		ChunkIndex: 0,
		EventCount: 1,
		Events:     bomb,
		StartedAt:  now,
		EndedAt:    now,
		CreatedAt:  now,
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for oversized gzip replay chunk, got %v", err)
	}
	if _, err := decodeMemReplayChunkEvents(bomb); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation from decodeMemReplayChunkEvents for gzip bomb, got %v", err)
	}

	// 3. MemStore DeleteUser mirrors ON DELETE SET NULL on savedReplays.UserID and errorIssues.ResolvedBy.
	visitID := uuid.New()
	sessID := uuid.New()
	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID:  site.ID,
		VisitID:    visitID,
		SessionID:  sessID,
		ChunkIndex: 0,
		EventCount: 1,
		Events:     []byte(`[{"type":"snapshot"}]`),
		StartedAt:  now,
		EndedAt:    now,
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("RecordReplayChunk: %v", err)
	}
	if _, err := svc.SaveReplay(ctx, member, site.ID, visitID, "Member Save", ""); err != nil {
		t.Fatalf("SaveReplay: %v", err)
	}
	if _, err := svc.UpdateErrorIssueStatus(ctx, member, site.ID, issue.ID, domain.ErrorStatusResolved); err != nil {
		t.Fatalf("UpdateErrorIssueStatus: %v", err)
	}
	if err := st.DeleteUser(ctx, member.User.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}

	sv := st.savedReplays[memReplayVisitKey{websiteID: site.ID, visitID: visitID}]
	if sv.UserID != nil {
		t.Fatalf("expected savedReplay.UserID nil after DeleteUser, got %v", *sv.UserID)
	}
	gotIssue, err := svc.GetErrorIssue(ctx, owner, site.ID, issue.ID)
	if err != nil {
		t.Fatalf("GetErrorIssue after DeleteUser: %v", err)
	}
	if gotIssue.ResolvedBy != nil {
		t.Fatalf("expected errorIssue.ResolvedBy nil after DeleteUser, got %v", *gotIssue.ResolvedBy)
	}
}

func TestScrubPIIIPsPhonesAndIdempotency(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJ1c2VyXzEyMyJ9.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"

	cases := []struct {
		name      string
		in        string
		wantSub   []string
		forbidSub []string
	}{
		{
			name:      "ipv4 addresses",
			in:        "dial tcp 192.168.1.100:5432 and 10.0.0.1 failed, version 1.2.3.4.5",
			wantSub:   []string{"dial tcp [ip]:5432 and [ip] failed", "1.2.3.4.5"},
			forbidSub: []string{"192.168.1.100", "10.0.0.1"},
		},
		{
			name:      "ipv6 full compressed and ipv4-mapped",
			in:        "hosts 2001:0db8:85a3:0000:0000:8a2e:0370:7334 and 2001:db8::1 and [::1]:8080 and fe80::1ff:fe23:4567:890a and ::ffff:192.0.2.128",
			wantSub:   []string{"[ip]", "[[ip]]:8080"},
			forbidSub: []string{"2001:", "8a2e", "::1", "fe80", "192.0.2.128"},
		},
		{
			name:      "ipv6 preserves stack line col time and cpp scope",
			in:        "at fn (https://app.example.com/app.js:42:17) at 12:34:56 in std::1 or foo::dead",
			wantSub:   []string{"app.js:42:17", "12:34:56", "std::1", "foo::dead"},
			forbidSub: []string{"[ip]"},
		},
		{
			name:      "e164 and grouped phone numbers",
			in:        "call +1-555-123-4567 or (555) 123-4567 or 555.123.4567 or 0412 345 678 or +44 20 7946 0958 or +15551234567",
			wantSub:   []string{"[phone]"},
			forbidSub: []string{"555-123-4567", "(555)", "555.123.4567", "0412 345 678", "7946 0958", "+15551234567"},
		},
		{
			name:      "phone rules preserve dates timestamps uuids stack lines and cards",
			in:        "date 2026-12-09 ts 1714564800000 uuid 550e8400-1234-4567-8901-446655440000 stack app.js:123:4567 card 4111-1111-1111-1111",
			wantSub:   []string{"2026-12-09", "1714564800000", "550e8400-1234-4567-8901-446655440000", "app.js:123:4567", "[card]"},
			forbidSub: []string{"[phone]"},
		},
		{
			name:      "authorization header with jwt does not leave trailing bracket",
			in:        "Authorization: Bearer " + jwt + " and Authorization: [secret] and Bearer abc123",
			wantSub:   []string{"Authorization: [secret]", "Bearer [secret]"},
			forbidSub: []string{jwt, "[secret]]", "abc123"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			once := ScrubPII(tc.in)
			for _, sub := range tc.wantSub {
				if !strings.Contains(once, sub) {
					t.Fatalf("ScrubPII(%q) = %q, expected %q", tc.in, once, sub)
				}
			}
			for _, sub := range tc.forbidSub {
				if strings.Contains(once, sub) {
					t.Fatalf("ScrubPII(%q) = %q, unexpectedly retained %q", tc.in, once, sub)
				}
			}
			twice := ScrubPII(once)
			if twice != once {
				t.Fatalf("ScrubPII is not idempotent:\n  once =%q\n  twice=%q", once, twice)
			}
		})
	}

	// Verify NormalizeErrorMessageForFingerprint scrubs IPs and phones before longNumPattern
	normIP1 := NormalizeErrorMessageForFingerprint("Timeout connecting to 192.168.1.10 and 2001:db8::1 from +1-555-123-4567")
	normIP2 := NormalizeErrorMessageForFingerprint("Timeout connecting to 10.0.0.55 and ::1 from (555) 987-6543")
	if normIP1 != normIP2 || normIP1 != "Timeout connecting to [ip] and [ip] from [phone]" {
		t.Fatalf("unexpected fingerprint normalization for IP/phone:\n  normIP1=%q\n  normIP2=%q", normIP1, normIP2)
	}
}

func TestPhase7ServerTimeRateLimitRecursiveJSONScrubAndMessageCap(t *testing.T) {
	ctx := context.Background()
	cfg := baseConfig()
	cfg.ErrorsPerMinute = 2
	svc, st, nowPtr := newTestService(t, cfg)
	serverNow := *nowPtr

	owner := seedTestUser(t, st, "sec-owner", domain.RoleUser)
	site, err := svc.CreateWebsite(ctx, owner, "Sec Site", "sec.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}

	// 1. M1: Spoofing input.Now across future and past minutes must NOT bypass server-side rate limit.
	_, evFuture, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site.ID,
		ErrorType: "Error",
		Message:   "one",
		Now:       serverNow.Add(10 * time.Minute),
	})
	if err != nil {
		t.Fatalf("IngestError #1 failed: %v", err)
	}
	if !evFuture.CreatedAt.Equal(serverNow) {
		t.Fatalf("expected future input.Now clamped to serverNow %v, got %v", serverNow, evFuture.CreatedAt)
	}

	_, evPast, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site.ID,
		ErrorType: "Error",
		Message:   "two",
		Now:       serverNow.Add(-30 * time.Minute),
	})
	if err != nil {
		t.Fatalf("IngestError #2 failed: %v", err)
	}
	if wantMin := serverNow.Add(-5 * time.Minute); !evPast.CreatedAt.Equal(wantMin) {
		t.Fatalf("expected stale input.Now clamped to %v, got %v", wantMin, evPast.CreatedAt)
	}

	// 3rd attempt in same server minute with rotated client Now MUST fail with ErrRateLimited!
	if _, _, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site.ID,
		ErrorType: "Error",
		Message:   "three",
		Now:       serverNow.Add(5 * time.Minute),
	}); !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited despite client Now rotation, got %v", err)
	}

	// Advance server clock to next minute to test M2 and M7
	*nowPtr = serverNow.Add(2 * time.Minute)
	cfg.ErrorsPerMinute = 50
	svc.cfg = cfg

	// 2. M2: Recursive JSON scrubbing on keys, strings, and json.Number values + depth limit 16.
	_, evJSON, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site.ID,
		ErrorType: "TypeError",
		Message:   "json scrub test",
		Breadcrumbs: json.RawMessage(`[
			{"alice@example.com": "call +1-555-123-4567", "status": 200, "ts": 1714564800000, "card": 4111111111111111}
		]`),
		Context: json.RawMessage(`{"192.168.1.9": {"secretNum": 12345678901234567890, "code": 404, "ip": "2001:db8::1"}}`),
	})
	if err != nil {
		t.Fatalf("IngestError JSON scrub failed: %v", err)
	}
	bcStr := string(evJSON.Breadcrumbs)
	ctxStr := string(evJSON.Context)
	if strings.Contains(bcStr, "alice@example.com") || strings.Contains(bcStr, "555-123-4567") || strings.Contains(bcStr, "4111111111111111") {
		t.Fatalf("expected PII scrubbed in breadcrumbs, got %s", bcStr)
	}
	if !strings.Contains(bcStr, `"[email]":"call [phone]"`) || !strings.Contains(bcStr, `"[card]"`) {
		t.Fatalf("expected redacted markers in breadcrumbs, got %s", bcStr)
	}
	if !strings.Contains(bcStr, `"status":200`) || !strings.Contains(bcStr, `"ts":1714564800000`) {
		t.Fatalf("expected harmless numbers preserved in breadcrumbs, got %s", bcStr)
	}
	if strings.Contains(ctxStr, "192.168.1.9") || strings.Contains(ctxStr, "12345678901234567890") || strings.Contains(ctxStr, "2001:db8::1") {
		t.Fatalf("expected PII scrubbed in context, got %s", ctxStr)
	}
	if !strings.Contains(ctxStr, `"[ip]"`) || !strings.Contains(ctxStr, `"code":404`) || !strings.Contains(ctxStr, `"[redacted]"`) {
		t.Fatalf("expected redacted keys/numbers and preserved 404 in context, got %s", ctxStr)
	}

	// Depth 16 succeeds; depth 17 fails with ErrValidation.
	deep16 := `"leaf"`
	for i := 0; i < 16; i++ {
		deep16 = `{"k":` + deep16 + `}`
	}
	if _, _, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site.ID,
		ErrorType: "Error",
		Message:   "depth16",
		Context:   json.RawMessage(deep16),
	}); err != nil {
		t.Fatalf("expected JSON depth 16 to succeed, got %v", err)
	}
	deep17 := `{"k":` + deep16 + `}`
	if _, _, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site.ID,
		ErrorType: "Error",
		Message:   "depth17",
		Context:   json.RawMessage(deep17),
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for JSON depth 17, got %v", err)
	}

	// 3. M7: 500-rune message cap before hash & insert ensures deterministic deduplication.
	prefix500 := strings.Repeat("a", 495) + "ééééé"
	msg1500A := prefix500 + strings.Repeat("x", 1000)
	msg1500B := prefix500 + strings.Repeat("y", 1000)

	i1, e1, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site.ID,
		ErrorType: "RangeError",
		Message:   msg1500A,
	})
	if err != nil {
		t.Fatalf("IngestError 1500A failed: %v", err)
	}
	i2, e2, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site.ID,
		ErrorType: "RangeError",
		Message:   msg1500B,
	})
	if err != nil {
		t.Fatalf("IngestError 1500B failed: %v", err)
	}
	if utf8.RuneCountInString(e1.Message) != domain.MaxErrorMessageRunes || utf8.RuneCountInString(e2.Message) != domain.MaxErrorMessageRunes {
		t.Fatalf("expected 500-rune messages, got %d and %d", utf8.RuneCountInString(e1.Message), utf8.RuneCountInString(e2.Message))
	}
	if i1.ID != i2.ID || i1.Fingerprint != i2.Fingerprint || i2.Occurrences != 2 {
		t.Fatalf("expected 1500-rune messages sharing 500-rune prefix to deduplicate: i1=%+v i2=%+v", i1, i2)
	}
}

func TestPhase7ReplayBoundsAndMemStoreAtomicity(t *testing.T) {
	ctx := context.Background()
	svc, st, nowPtr := newTestService(t, baseConfig())
	now := *nowPtr

	owner := seedTestUser(t, st, "bounds2-owner", domain.RoleUser)
	site1, err := svc.CreateWebsite(ctx, owner, "Site1", "s1.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite site1: %v", err)
	}
	site2, err := svc.CreateWebsite(ctx, owner, "Site2", "s2.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite site2: %v", err)
	}

	visit1 := uuid.New()
	sess1 := uuid.New()

	// 1. M8: chunkIndex > 511 rejected with ErrValidation
	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID:  site1.ID,
		VisitID:    visit1,
		SessionID:  sess1,
		ChunkIndex: domain.MaxReplayChunkIndex + 1,
		EventCount: 1,
		Events:     []byte(`[{"type":2}]`),
		StartedAt:  now,
		EndedAt:    now,
		CreatedAt:  now,
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for chunkIndex=512, got %v", err)
	}

	// 2. M8: cumulative visit byte quota (>16 MiB compressed) rejected with ErrValidation
	// Construct high-entropy incompressible JSON chunks (~4.2 MiB compressed each, < 10 MiB decompressed) -> 4th exceeds 16 MiB
	incompressible := make([]byte, 0, 5_600_000)
	incompressible = append(incompressible, `["`...)
	var state uint64 = 0x123456789abcdef0
	const b64Chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	for i := 0; i < 5_500_000; i++ {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		incompressible = append(incompressible, b64Chars[state&0x3f])
	}
	incompressible = append(incompressible, `"]`...)
	compressedChunk := gzipReplayTestPayload(t, incompressible)
	if len(compressedChunk) <= domain.MaxReplayVisitBytes/4 || len(compressedChunk) >= domain.MaxReplayVisitBytes/3 {
		t.Fatalf("expected incompressible chunk in (4 MiB, 5.33 MiB), got %d", len(compressedChunk))
	}

	for idx := 0; idx < 3; idx++ {
		if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
			WebsiteID:  site1.ID,
			VisitID:    visit1,
			SessionID:  sess1,
			ChunkIndex: idx,
			EventCount: 1,
			Events:     compressedChunk,
			StartedAt:  now,
			EndedAt:    now,
			CreatedAt:  now,
		}); err != nil {
			t.Fatalf("RecordReplayChunk(%d) failed: %v", idx, err)
		}
	}
	// Replacing existing chunk 2 keeps total <= 16 MiB and must succeed
	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID:  site1.ID,
		VisitID:    visit1,
		SessionID:  sess1,
		ChunkIndex: 2,
		EventCount: 1,
		Events:     compressedChunk,
		StartedAt:  now,
		EndedAt:    now,
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("RecordReplayChunk(replace 2) failed: %v", err)
	}
	// Total so far is ~3 * compressedChunk (> 12 MiB); adding 4th exceeds 16 MiB -> ErrValidation
	if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID:  site1.ID,
		VisitID:    visit1,
		SessionID:  sess1,
		ChunkIndex: 3,
		EventCount: 1,
		Events:     compressedChunk,
		StartedAt:  now,
		EndedAt:    now,
		CreatedAt:  now,
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation when cumulative visit bytes exceed MaxReplayVisitBytes, got %v", err)
	}

	// 3. M8: GetReplay bounds merged events at MaxReplayReadEvents (20,000)
	visit2 := uuid.New()
	sess2 := uuid.New()
	var bigArr bytes.Buffer
	bigArr.WriteByte('[')
	for i := 0; i < 6000; i++ {
		if i > 0 {
			bigArr.WriteByte(',')
		}
		bigArr.WriteString(`{"t":1}`)
	}
	bigArr.WriteByte(']')
	chunk6k := gzipReplayTestPayload(t, bigArr.Bytes())
	for idx := 0; idx < 4; idx++ {
		if err := svc.RecordReplayChunk(ctx, domain.ReplayChunkInput{
			WebsiteID:  site1.ID,
			VisitID:    visit2,
			SessionID:  sess2,
			ChunkIndex: idx,
			EventCount: 6000,
			Events:     chunk6k,
			StartedAt:  now,
			EndedAt:    now,
			CreatedAt:  now,
		}); err != nil {
			t.Fatalf("RecordReplayChunk big(%d) failed: %v", idx, err)
		}
	}
	detail, err := svc.GetReplay(ctx, owner, site1.ID, visit2)
	if err != nil {
		t.Fatalf("GetReplay failed: %v", err)
	}
	if len(detail.Events) != domain.MaxReplayReadEvents {
		t.Fatalf("expected GetReplay bounded at %d events, got %d", domain.MaxReplayReadEvents, len(detail.Events))
	}

	// 4. S2 & S9: MemStore.RecordHeatmapEvents is atomic on missing website, session mismatch, and duplicate HeatmapID
	hmID := uuid.New()
	missingSite := uuid.New()
	if err := st.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{HeatmapID: hmID, WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1, EventType: domain.HeatmapEventClick, URLPath: "/ok"},
		{WebsiteID: missingSite, SessionID: uuid.New(), VisitID: uuid.New(), EventType: domain.HeatmapEventClick, URLPath: "/bad"},
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for missing website in batch, got %v", err)
	}
	pages, err := st.ListHeatmapPages(ctx, site1.ID, now.Add(-time.Hour), now.Add(time.Hour), "", 10)
	if err != nil || len(pages) != 0 {
		t.Fatalf("expected atomic rollback on failed RecordHeatmapEvents batch, got pages=%+v err=%v", pages, err)
	}

	// Cross-tenant session rejection
	if err := st.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{WebsiteID: site2.ID, SessionID: sess1, VisitID: uuid.New(), EventType: domain.HeatmapEventClick, URLPath: "/x"},
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for cross-website session in RecordHeatmapEvents, got %v", err)
	}
	if err := st.RecordReplayChunk(ctx, domain.ReplayChunkInput{
		WebsiteID: site2.ID, VisitID: uuid.New(), SessionID: sess1, ChunkIndex: 0, Events: []byte("[]"),
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for cross-website session in RecordReplayChunk, got %v", err)
	}
	if _, _, err := st.RecordErrorEvent(ctx, domain.ErrorEventInput{
		WebsiteID: site2.ID, SessionID: &sess1, ErrorType: "Error", Message: "x",
	}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for cross-website session in RecordErrorEvent, got %v", err)
	}

	// Duplicate HeatmapID -> ErrConflict and atomic rollback
	if err := st.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{HeatmapID: hmID, WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1, EventType: domain.HeatmapEventClick, URLPath: "/ok", CreatedAt: now},
	}); err != nil {
		t.Fatalf("RecordHeatmapEvents valid failed: %v", err)
	}
	if err := st.RecordHeatmapEvents(ctx, []domain.HeatmapEventInput{
		{HeatmapID: uuid.New(), WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1, EventType: domain.HeatmapEventClick, URLPath: "/rollback", CreatedAt: now},
		{HeatmapID: hmID, WebsiteID: site1.ID, SessionID: sess1, VisitID: visit1, EventType: domain.HeatmapEventClick, URLPath: "/dup", CreatedAt: now},
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict for duplicate HeatmapID, got %v", err)
	}
	pages, err = st.ListHeatmapPages(ctx, site1.ID, now.Add(-time.Hour), now.Add(time.Hour), "", 10)
	if err != nil || len(pages) != 1 || pages[0].URLPath != "/ok" {
		t.Fatalf("expected only /ok persisted after duplicate HeatmapID rollback, got %+v err=%v", pages, err)
	}
}

func TestPhase7ErrorQuotaIsolationDailyCapAndDeepCredentialScrub(t *testing.T) {
	ctx := context.Background()
	cfg := baseConfig()
	cfg.ErrorsPerMinute = 50
	cfg.ErrorsDailyLimit = 15
	svc, st, nowPtr := newTestService(t, cfg)
	now := *nowPtr

	owner := seedTestUser(t, st, "quota-owner", domain.RoleUser)
	site, err := svc.CreateWebsite(ctx, owner, "Quota Site", "quota.example.com", nil)
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}

	// 1. Attacker IP hits per-IP burst cap (10) WITHOUT exhausting website's ErrorsPerMinute (50) for legitimate IPs.
	for i := 0; i < errorIPLimitBurst; i++ {
		if _, _, err := svc.IngestError(ctx, RawErrorInput{
			WebsiteID: site.ID,
			ClientIP:  "198.51.100.99",
			ErrorType: "Error",
			Message:   fmt.Sprintf("attacker flood %d", i),
			Now:       now,
		}); err != nil {
			t.Fatalf("attacker error %d unexpected failure: %v", i, err)
		}
	}
	if _, _, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site.ID,
		ClientIP:  "198.51.100.99",
		ErrorType: "Error",
		Message:   "attacker blocked",
		Now:       now,
	}); !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited on attacker IP after burst, got %v", err)
	}

	// Legitimate IP still succeeds because attacker did NOT exhaust website minute quota!
	awsFixture := "AKIA" + "IOSFODNN7EXAMPLE"
	_, legitEv, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID:   site.ID,
		ClientIP:    "203.0.113.50",
		ErrorType:   "Error",
		Message:     "aws " + awsFixture + " slack xoxb-123456-789012-abcdef",
		Release:     "rel-alice@example.com",
		Environment: "env-Bearer my_secret_token",
		Context: json.RawMessage(`{
			"password": "hunter2-plain-value",
			"passwd": "pw2",
			"secret": "sec3",
			"token": "raw-tok-4",
			"access_token": "at-5",
			"refresh_token": "rt-6",
			"api_key": 123456,
			"apikey": "ak-8",
			"client_secret": "cs-9",
			"authorization": "Basic dXNlcjpwYXNz",
			"cookie": "sid=abc",
			"set-cookie": ["a=1", "b=2"],
			"session": "sess-val",
			"session_id": "sid-val",
			"credential": {"user": "root", "pass": "toor"},
			"private_key": "-----BEGIN KEY-----",
			"safeField": "ok"
		}`),
		Breadcrumbs: json.RawMessage(`[{"token":"bc-tok","msg":"xoxp-999-abc"}]`),
		Now:         now,
	})
	if err != nil {
		t.Fatalf("legitimate IP error failed: %v", err)
	}
	if strings.Contains(legitEv.Message, awsFixture) || strings.Contains(legitEv.Message, "xoxb-123456") {
		t.Fatalf("expected AWS/Slack tokens scrubbed from message, got %q", legitEv.Message)
	}
	if strings.Contains(legitEv.Release, "alice@example.com") || strings.Contains(legitEv.Environment, "my_secret_token") {
		t.Fatalf("expected PII scrubbed from Release/Environment, got release=%q env=%q", legitEv.Release, legitEv.Environment)
	}
	ctxStr := string(legitEv.Context)
	for _, secretVal := range []string{
		"hunter2-plain-value", "pw2", "sec3", "raw-tok-4", "at-5", "rt-6",
		"123456", "ak-8", "cs-9", "dXNlcjpwYXNz", "sid=abc", "a=1", "b=2",
		"sess-val", "sid-val", "root", "toor", "BEGIN KEY",
	} {
		if strings.Contains(ctxStr, secretVal) {
			t.Fatalf("sensitive JSON value %q leaked in context: %s", secretVal, ctxStr)
		}
	}
	if !strings.Contains(ctxStr, `"safeField":"ok"`) {
		t.Fatalf("expected harmless field preserved in context: %s", ctxStr)
	}
	bcStr := string(legitEv.Breadcrumbs)
	if strings.Contains(bcStr, "bc-tok") || strings.Contains(bcStr, "xoxp-999-abc") {
		t.Fatalf("expected breadcrumb credentials scrubbed, got %s", bcStr)
	}

	// 2. Daily limit enforcement (ErrorsDailyLimit=15): 11 ingested so far (10 attacker + 1 legit).
	// Advance minute, ingest 4 more from distinct IPs (total 15), 16th hits daily cap -> ErrRateLimited.
	*nowPtr = now.Add(2 * time.Minute)
	for i := 0; i < 4; i++ {
		if _, _, err := svc.IngestError(ctx, RawErrorInput{
			WebsiteID: site.ID,
			ClientIP:  fmt.Sprintf("203.0.113.%d", 60+i),
			ErrorType: "Error",
			Message:   "daily quota fill",
			Now:       *nowPtr,
		}); err != nil {
			t.Fatalf("daily fill %d failed: %v", i, err)
		}
	}
	if _, _, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site.ID,
		ClientIP:  "203.0.113.90",
		ErrorType: "Error",
		Message:   "exceeds daily cap",
		Now:       *nowPtr,
	}); !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited when ErrorsDailyLimit exceeded, got %v", err)
	}

	// Next UTC day resets daily cap.
	*nowPtr = now.Add(24 * time.Hour)
	if _, _, err := svc.IngestError(ctx, RawErrorInput{
		WebsiteID: site.ID,
		ClientIP:  "203.0.113.91",
		ErrorType: "Error",
		Message:   "next day allowed",
		Now:       *nowPtr,
	}); err != nil {
		t.Fatalf("expected next UTC day error to succeed, got %v", err)
	}
}
