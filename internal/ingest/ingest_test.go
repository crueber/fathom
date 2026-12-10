package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/detect"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/ratelimit"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

// spyStore wraps *service.MemStore to assert exact call counts on MetadataStore & EventIngestor.
type spyStore struct {
	*service.MemStore
	getWebsiteCalls     atomic.Int64
	ingestEventsCalls   atomic.Int64
	ingestIdentifyCalls atomic.Int64
	claimSessionCalls   atomic.Int64
}

func newSpyStore() *spyStore {
	return &spyStore{MemStore: service.NewMemStore()}
}

func (s *spyStore) GetWebsiteByID(ctx context.Context, id uuid.UUID) (domain.Website, error) {
	s.getWebsiteCalls.Add(1)
	return s.MemStore.GetWebsiteByID(ctx, id)
}

func (s *spyStore) IngestEvents(ctx context.Context, batch []store.EventEnvelope) error {
	s.ingestEventsCalls.Add(1)
	return s.MemStore.IngestEvents(ctx, batch)
}

func (s *spyStore) IngestIdentify(ctx context.Context, batch []store.IdentifyEnvelope) error {
	s.ingestIdentifyCalls.Add(1)
	return s.MemStore.IngestIdentify(ctx, batch)
}

func (s *spyStore) ClaimAnonymousSession(ctx context.Context, req store.ClaimSessionRequest) (bool, error) {
	s.claimSessionCalls.Add(1)
	return s.MemStore.ClaimAnonymousSession(ctx, req)
}

func seedTestWebsite(t *testing.T, st *spyStore, domainName string) domain.Website {
	t.Helper()
	now := time.Now().UTC()
	ownerID := uuid.New()
	w := domain.Website{
		ID:        uuid.New(),
		Name:      "Test Site",
		Domain:    domainName,
		UserID:    &ownerID,
		CreatedBy: ownerID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := st.CreateWebsite(context.Background(), w); err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	return w
}

func newTestMux(t *testing.T, st *spyStore, cfg config.Config) (*http.ServeMux, *Ingestor) {
	t.Helper()
	det, err := detect.New(cfg)
	if err != nil {
		t.Fatalf("detect.New: %v", err)
	}
	t.Cleanup(func() { _ = det.Close() })

	ing := NewIngestor(st, st, det, cfg)
	h := NewHandler(ing)
	mux := http.NewServeMux()
	Register(mux, h, cfg)
	return mux, ing
}

type staticIdentityAuthorizer struct {
	token     string
	websiteID uuid.UUID
}

func (a staticIdentityAuthorizer) AuthorizeWebsiteAPIKey(_ context.Context, rawToken string, websiteID uuid.UUID) bool {
	return rawToken == a.token && websiteID == a.websiteID
}

func TestTokenSignAndVerify(t *testing.T) {
	key := DeriveCacheHMACKey("super-secret-value")
	if len(key) != 32 {
		t.Fatalf("expected 32-byte HKDF cache HMAC key, got len=%d", len(key))
	}
	if bytes.Equal(key, DeriveSecretKey("super-secret-value")) {
		t.Fatal("expected HKDF cache key to be domain-separated from DeriveSecretKey")
	}

	now := time.Now().UTC().Unix()
	claims := CacheClaims{
		WebsiteID:     uuid.NewString(),
		SessionID:     uuid.NewString(),
		VisitID:       uuid.NewString(),
		IAT:           now,
		Exp:           now + int64(cacheTokenTTL.Seconds()),
		Aud:           cacheTokenAudience,
		UAHash:        computeUAHash("Mozilla/5.0"),
		IPPrefix:      computeIPPrefix("198.51.100.42"),
		SessionLinkID: "user-42",
		Type:          "cache",
	}

	tok, err := SignCacheToken(claims, key)
	if err != nil {
		t.Fatalf("SignCacheToken: %v", err)
	}

	got, err := VerifyCacheToken(tok, key)
	if err != nil {
		t.Fatalf("VerifyCacheToken: %v", err)
	}
	if got != claims {
		t.Fatalf("claims mismatch: got %+v want %+v", got, claims)
	}

	// Tampered signature must fail.
	parts := strings.Split(tok, ".")
	parts[2] = "tamperedSignature"
	if _, err := VerifyCacheToken(strings.Join(parts, "."), key); err == nil {
		t.Fatal("expected error for tampered signature")
	}

	// Wrong key must fail.
	if _, err := VerifyCacheToken(tok, DeriveCacheHMACKey("other-secret")); err == nil {
		t.Fatal("expected error for wrong key")
	}

	// alg=none must fail.
	noneTok := "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0." + parts[1] + "."
	if _, err := VerifyCacheToken(noneTok, key); err == nil {
		t.Fatal("expected error for alg=none")
	}

	// Wrong type must fail.
	wrongTypeTok, err := SignCacheToken(CacheClaims{
		WebsiteID: claims.WebsiteID,
		SessionID: claims.SessionID,
		VisitID:   claims.VisitID,
		IAT:       claims.IAT,
		Exp:       claims.Exp,
		Aud:       cacheTokenAudience,
		Type:      "auth",
	}, key)
	if err != nil {
		t.Fatalf("SignCacheToken wrongType: %v", err)
	}
	if _, err := VerifyCacheToken(wrongTypeTok, key); err == nil {
		t.Fatal("expected error for non-cache token type")
	}

	// Wrong audience must fail.
	wrongAudTok, err := SignCacheToken(CacheClaims{
		WebsiteID: claims.WebsiteID,
		SessionID: claims.SessionID,
		VisitID:   claims.VisitID,
		IAT:       claims.IAT,
		Exp:       claims.Exp,
		Aud:       "other-aud",
		Type:      "cache",
	}, key)
	if err != nil {
		t.Fatalf("SignCacheToken wrongAud: %v", err)
	}
	if _, err := VerifyCacheToken(wrongAudTok, key); err == nil {
		t.Fatal("expected error for wrong audience")
	}

	// Expired token must fail.
	expiredTok, err := SignCacheToken(CacheClaims{
		WebsiteID: claims.WebsiteID,
		SessionID: claims.SessionID,
		VisitID:   claims.VisitID,
		IAT:       now - 90000,
		Exp:       now - 10,
		Aud:       cacheTokenAudience,
		Type:      "cache",
	}, key)
	if err != nil {
		t.Fatalf("SignCacheToken expired: %v", err)
	}
	if _, err := VerifyCacheToken(expiredTok, key); err == nil {
		t.Fatal("expected error for expired cache token")
	}

	// Optional UAHash / IPPrefix binding checks.
	if !validateCacheBinding(got, "198.51.100.99", "Mozilla/5.0") {
		t.Fatal("expected same /24 IPv4 and matching UA to pass binding")
	}
	if validateCacheBinding(got, "198.51.101.42", "Mozilla/5.0") {
		t.Fatal("expected different /24 IPv4 to fail binding")
	}
	if validateCacheBinding(got, "198.51.100.42", "curl/8.5.0") {
		t.Fatal("expected different UA to fail binding")
	}

	// Empty AppSecret produces consistent per-process fallback keys.
	k1 := DeriveSecretKey("")
	k2 := DeriveSecretKey("")
	if !bytes.Equal(k1, k2) || len(k1) != 64 {
		t.Fatalf("expected consistent 64-byte per-process fallback key, got len=%d", len(k1))
	}
	hk1 := DeriveCacheHMACKey("")
	hk2 := DeriveCacheHMACKey("")
	if !bytes.Equal(hk1, hk2) || len(hk1) != 32 {
		t.Fatalf("expected consistent 32-byte per-process fallback HKDF key, got len=%d", len(hk1))
	}
}

func TestComputeSaltAndDeterministicUUID(t *testing.T) {
	ts := time.Date(2026, 12, 9, 15, 30, 0, 0, time.UTC) // Wednesday

	day1 := ComputeSalt("day", ts, "", false)
	day2 := ComputeSalt("daily", ts.Add(5*time.Hour), "", false)
	if day1 != day2 {
		t.Fatalf("expected day and daily salts in same UTC day to match: %s vs %s", day1, day2)
	}
	dayNext := ComputeSalt("day", ts.Add(24*time.Hour), "", false)
	if day1 == dayNext {
		t.Fatal("expected next UTC day salt to rotate")
	}

	// Sunday 2026-12-06 is start of week for Wednesday 2026-12-09.
	sunday := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	saturday := time.Date(2026, 12, 12, 23, 59, 0, 0, time.UTC)
	nextSunday := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	if ComputeSalt("week", sunday, "", false) != ComputeSalt("weekly", saturday, "", false) {
		t.Fatal("expected Sunday..Saturday to share weekly salt")
	}
	if ComputeSalt("week", sunday, "", false) == ComputeSalt("week", nextSunday, "", false) {
		t.Fatal("expected next Sunday to rotate weekly salt")
	}

	if ComputeSalt("", ts, "", false) != ComputeSalt("monthly", ts.AddDate(0, 0, 10), "", false) {
		t.Fatal("expected empty and monthly salts in same month to match")
	}
	if ComputeSalt("month", ts, "", false) == ComputeSalt("month", ts.AddDate(0, 1, 0), "", false) {
		t.Fatal("expected next month salt to rotate")
	}

	if ComputeSalt("custom-salt", ts, "", false) != ComputeSalt("  custom-salt  ", ts.AddDate(1, 0, 0), "", false) {
		t.Fatal("expected custom static salt to remain stable across time")
	}

	withClientDisabled := ComputeSalt("month", ts, "abc", false)
	withClientEnabled := ComputeSalt("month", ts, "abc", true)
	if withClientDisabled != ComputeSalt("month", ts, "", false) {
		t.Fatal("expected clientSalt to be ignored when enableClientSalt=false")
	}
	if withClientEnabled == withClientDisabled {
		t.Fatal("expected clientSalt to alter salt when enableClientSalt=true")
	}

	u1 := DeterministicUUID("sec", "site", "1.2.3.4", "ua", day1)
	u2 := DeterministicUUID("sec", "site", "1.2.3.4", "ua", day1)
	if u1 != u2 || u1.Version() != 5 {
		t.Fatalf("expected deterministic UUIDv5, got u1=%s (v%d) u2=%s", u1, u1.Version(), u2)
	}
}

func TestFlattenRevenueURLReferrerAndSafeParam(t *testing.T) {
	props, err := FlattenProperties(map[string]any{
		"plan": "pro",
		"meta": map[string]any{
			"seats":  float64(5),
			"active": true,
			"tags":   []any{"alpha", "beta"},
			"ts":     "2026-12-09T10:00:00Z",
		},
		"longKey_" + strings.Repeat("k", 520): strings.Repeat("v", 520),
	})
	if err != nil {
		t.Fatalf("FlattenProperties: %v", err)
	}
	byKey := make(map[string]store.DataProperty, len(props))
	for _, p := range props {
		byKey[p.Key] = p
	}
	if p := byKey["meta.seats"]; p.DataType != store.DataTypeNumber || p.NumberValue == nil || *p.NumberValue != 5 || p.StringValue == nil || *p.StringValue != "5.0000" {
		t.Fatalf("unexpected number prop: %+v", p)
	}
	if p := byKey["meta.active"]; p.DataType != store.DataTypeBoolean || p.StringValue == nil || *p.StringValue != "true" {
		t.Fatalf("unexpected boolean prop: %+v", p)
	}
	if p := byKey["meta.tags"]; p.DataType != store.DataTypeArray || p.StringValue == nil || *p.StringValue != `["alpha","beta"]` {
		t.Fatalf("unexpected array prop: %+v", p)
	}
	if p := byKey["meta.ts"]; p.DataType != store.DataTypeDate || p.DateValue == nil {
		t.Fatalf("unexpected date prop: %+v", p)
	}
	longKey := truncateRunes("longKey_"+strings.Repeat("k", 520), 500)
	if p, ok := byKey[longKey]; !ok || p.StringValue == nil || len([]rune(*p.StringValue)) != 500 {
		t.Fatalf("expected 500-rune truncation on key and value, got ok=%v prop=%+v", ok, p)
	}

	// Reject numbers >= 1e15.
	if _, err := FlattenProperties(map[string]any{"huge": 1e15}); err == nil {
		t.Fatal("expected error for number >= 1e15")
	}

	// Reject nesting deeper than 32 levels.
	deep := map[string]any{"leaf": "ok"}
	for i := 0; i < 33; i++ {
		deep = map[string]any{"n": deep}
	}
	if _, err := FlattenProperties(deep); err == nil {
		t.Fatal("expected error for depth > 32")
	}

	// Revenue validation & extraction.
	rev, err := ExtractRevenue(EventTypeCustom, "checkout", map[string]any{"revenue": 199.5, "currency": "usd"})
	if err != nil || rev == nil || rev.Currency != "USD" || rev.Amount != 199.5 || rev.EventName != "checkout" {
		t.Fatalf("unexpected revenue: rev=%+v err=%v", rev, err)
	}
	if _, err := ExtractRevenue(EventTypeCustom, "checkout", map[string]any{"revenue": 1e14, "currency": "USD"}); err == nil {
		t.Fatal("expected error for revenue >= 1e14")
	}
	if rev, err := ExtractRevenue(EventTypeCustom, "checkout", map[string]any{"revenue": 0, "currency": "USD"}); err != nil || rev != nil {
		t.Fatalf("expected nil revenue when amount == 0, got rev=%+v err=%v", rev, err)
	}

	// URL & marketing extraction.
	parsedURL := ParseURLAndMarketing("https://example.com/pricing/?utm_source=hn&utm_medium=social&utm_campaign=launch&utm_content=top&utm_term=analytics&gclid=g1&fbclid=f1&msclkid=m1&ttclid=t1&li_fat_id=l1&twclid=tw1", true)
	if parsedURL.Path != "/pricing" || parsedURL.UTMSource != "hn" || parsedURL.LIFatID != "l1" || parsedURL.TWCLID != "tw1" || parsedURL.GCLID != "g1" {
		t.Fatalf("unexpected parsed URL: %+v", parsedURL)
	}

	// Self-referral stripping (www. normalized).
	selfRef := ParseReferrer("https://www.Example.com/blog?p=1", "example.com")
	if selfRef.Domain != "" || selfRef.Path != "/blog" || selfRef.Query != "p=1" {
		t.Fatalf("expected self-referral domain stripped, got %+v", selfRef)
	}
	extRef := ParseReferrer("https://www.google.com/search?q=fathom", "www.example.com")
	if extRef.Domain != "google.com" || extRef.Path != "/search" || extRef.Query != "q=fathom" {
		t.Fatalf("unexpected external referrer: %+v", extRef)
	}

	// SafeStringParam formula injection guard.
	for _, bad := range []string{"=SUM(1,2)", "+cmd", "-1+1", "@evil", "\t=1", "\r=1", "  =SUM(A1)"} {
		if _, err := SafeStringParam(bad, 50); err == nil {
			t.Fatalf("expected SafeStringParam to reject %q", bad)
		}
	}
	if got, err := SafeStringParam("signup_complete", 50); err != nil || got != "signup_complete" {
		t.Fatalf("unexpected SafeStringParam valid output: %q, %v", got, err)
	}
}

func TestBotShortCircuitZeroDBCalls(t *testing.T) {
	st := newSpyStore()
	site := seedTestWebsite(t, st, "example.com")
	mux, _ := newTestMux(t, st, config.Config{AppSecret: "test-secret"})

	body, _ := json.Marshal(CollectRequest{
		Type: "event",
		Payload: CollectPayload{
			Website: site.ID.String(),
			URL:     "https://example.com/",
		},
	})

	for _, ua := range []string{
		"Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)",
		"curl/8.5.0",
		"GPTBot/1.0",
		"Custom-Health-Crawler/1.0",
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(body))
		req.RemoteAddr = "198.51.100.10:12345"
		req.Header.Set("User-Agent", ua)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("bot UA %q: status=%d want 200", ua, rec.Code)
		}
		var out map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal bot response: %v", err)
		}
		if out["beep"] != "boop" {
			t.Fatalf("bot UA %q: expected beep=boop, got %v", ua, out)
		}
	}

	// /api/batch must also short-circuit bots with zero DB calls.
	batchBody, _ := json.Marshal([]CollectRequest{{
		Type:    "event",
		Payload: CollectPayload{Website: site.ID.String(), URL: "/"},
	}})
	req := httptest.NewRequest(http.MethodPost, "/api/batch", bytes.NewReader(batchBody))
	req.RemoteAddr = "198.51.100.10:12345"
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Bingbot/2.0)")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"boop"`) {
		t.Fatalf("expected batch bot short-circuit, got %d %s", rec.Code, rec.Body.String())
	}

	if st.getWebsiteCalls.Load() != 0 || st.ingestEventsCalls.Load() != 0 || st.ingestIdentifyCalls.Load() != 0 || st.claimSessionCalls.Load() != 0 {
		t.Fatalf("expected zero DB/ingestor calls on bot requests, got website=%d events=%d identify=%d claim=%d",
			st.getWebsiteCalls.Load(), st.ingestEventsCalls.Load(), st.ingestIdentifyCalls.Load(), st.claimSessionCalls.Load())
	}
}

func TestIPAndCIDRBlockShortCircuitZeroDBCalls(t *testing.T) {
	st := newSpyStore()
	site := seedTestWebsite(t, st, "example.com")
	mux, _ := newTestMux(t, st, config.Config{
		AppSecret:      "test-secret",
		TrustedProxies: []string{"loopback"},
		IgnoreIPs:      []string{"203.0.113.5", "198.51.100.0/24"},
	})

	body, _ := json.Marshal(CollectRequest{
		Type:    "event",
		Payload: CollectPayload{Website: site.ID.String(), URL: "/"},
	})

	// Blocked IP with bot UA must STILL return 403 first (IP block runs before bot check).
	req1 := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(body))
	req1.RemoteAddr = "203.0.113.5:5555"
	req1.Header.Set("User-Agent", "Googlebot/2.1")
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for blocked IP even with bot UA, got %d", rec1.Code)
	}

	// Blocked CIDR behind trusted loopback proxy via X-Forwarded-For.
	req2 := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(body))
	req2.RemoteAddr = "127.0.0.1:4321"
	req2.Header.Set("X-Forwarded-For", "198.51.100.77")
	req2.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Safari/605.1.15")
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for blocked CIDR, got %d", rec2.Code)
	}

	if st.getWebsiteCalls.Load() != 0 || st.ingestEventsCalls.Load() != 0 || st.ingestIdentifyCalls.Load() != 0 {
		t.Fatalf("expected zero DB/ingestor calls on blocked IPs, got website=%d events=%d identify=%d",
			st.getWebsiteCalls.Load(), st.ingestEventsCalls.Load(), st.ingestIdentifyCalls.Load())
	}
}

func TestSendPageviewCustomRevenuePerformanceIdentifyAndError(t *testing.T) {
	st := newSpyStore()
	site := seedTestWebsite(t, st, "example.com")
	cfg := config.Config{
		AppSecret:           "test-secret",
		RemoveTrailingSlash: true,
		TrustedProxies:      []string{"198.51.100.0/24"},
	}
	mux, ing := newTestMux(t, st, cfg)
	ing.SetIdentityAuthorizer(staticIdentityAuthorizer{token: "fathom_test_key", websiteID: site.ID})
	fixedNow := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	ing.nowFn = func() time.Time { return fixedNow }

	browserUA := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/130.0.0.0 Safari/537.36"

	// 1. Pageview with UTM, click IDs, self-referral stripping, and CDN geo headers.
	pvBody, _ := json.Marshal(CollectRequest{
		Type: "event",
		Payload: CollectPayload{
			Website:  site.ID.String(),
			Hostname: "example.com",
			Screen:   "1920x1080",
			Language: "en-US",
			Title:    "Pricing",
			URL:      "https://example.com/pricing/?utm_source=newsletter&utm_medium=email&gclid=g-99&li_fat_id=li-77",
			Referrer: "https://www.example.com/home?ref=nav",
		},
	})
	pvReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(pvBody))
	pvReq.RemoteAddr = "198.51.100.42:9000"
	pvReq.Header.Set("User-Agent", browserUA)
	pvReq.Header.Set("cf-ipcountry", "US")
	pvReq.Header.Set("cf-region-code", "CA")
	pvReq.Header.Set("cf-ipcity", "San%20Francisco")
	pvRec := httptest.NewRecorder()
	mux.ServeHTTP(pvRec, pvReq)

	if pvRec.Code != http.StatusOK {
		t.Fatalf("pageview status=%d body=%s", pvRec.Code, pvRec.Body.String())
	}
	// Verify scoped CORS headers.
	if pvRec.Header().Get("Access-Control-Allow-Origin") != "*" || pvRec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("missing expected CORS headers: %v", pvRec.Header())
	}

	var pvResp SendResponse
	if err := json.Unmarshal(pvRec.Body.Bytes(), &pvResp); err != nil {
		t.Fatalf("decode pvResp: %v", err)
	}
	if pvResp.Cache == "" || pvResp.SessionID == "" || pvResp.VisitID == "" {
		t.Fatalf("expected cache, sessionId, visitId in response: %+v", pvResp)
	}

	// 2. Custom event + nested properties + revenue + x-fathom-cache reuse (no extra GetWebsiteByID call!).
	customBody, _ := json.Marshal(CollectRequest{
		Type: "event",
		Payload: CollectPayload{
			Website:  site.ID.String(),
			Hostname: "example.com",
			URL:      "https://example.com/checkout",
			Referrer: "https://www.google.com/search?q=fathom",
			Name:     "purchase",
			Tag:      "v2",
			Data: map[string]any{
				"revenue":  249.75,
				"currency": "usd",
				"order": map[string]any{
					"annual": true,
					"seats":  10,
				},
			},
		},
	})
	customReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(customBody))
	customReq.RemoteAddr = "198.51.100.42:9001"
	customReq.Header.Set("User-Agent", browserUA)
	customReq.Header.Set("x-fathom-cache", pvResp.Cache)
	customRec := httptest.NewRecorder()
	mux.ServeHTTP(customRec, customReq)
	if customRec.Code != http.StatusOK {
		t.Fatalf("custom event status=%d body=%s", customRec.Code, customRec.Body.String())
	}
	if st.getWebsiteCalls.Load() != 1 {
		t.Fatalf("expected x-fathom-cache to skip second GetWebsiteByID, got %d calls", st.getWebsiteCalls.Load())
	}

	// 3. Performance event (Web Vitals).
	lcp, inp, cls, fcp, ttfb := 1234.5, 42.0, 0.0123, 610.2, 95.4
	perfBody, _ := json.Marshal(CollectRequest{
		Type: "performance",
		Payload: CollectPayload{
			Website:  site.ID.String(),
			Hostname: "example.com",
			URL:      "/pricing",
			LCP:      &lcp,
			INP:      &inp,
			CLS:      &cls,
			FCP:      &fcp,
			TTFB:     &ttfb,
		},
	})
	perfReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(perfBody))
	perfReq.RemoteAddr = "198.51.100.42:9002"
	perfReq.Header.Set("User-Agent", browserUA)
	perfReq.Header.Set("x-fathom-cache", pvResp.Cache)
	perfRec := httptest.NewRecorder()
	mux.ServeHTTP(perfRec, perfReq)
	if perfRec.Code != http.StatusOK {
		t.Fatalf("performance event status=%d body=%s", perfRec.Code, perfRec.Body.String())
	}

	// 4. Identify event claiming the anonymous session via matching IP/UA + x-fathom-cache.
	idBody, _ := json.Marshal(CollectRequest{
		Type: "identify",
		Payload: CollectPayload{
			Website: site.ID.String(),
			ID:      "user-42",
			Data: map[string]any{
				"tier":  "enterprise",
				"seats": 25,
			},
		},
	})
	idReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(idBody))
	idReq.RemoteAddr = "198.51.100.42:9003"
	idReq.Header.Set("User-Agent", browserUA)
	idReq.Header.Set("x-fathom-cache", pvResp.Cache)
	idReq.Header.Set("Authorization", "Bearer fathom_test_key")
	idRec := httptest.NewRecorder()
	mux.ServeHTTP(idRec, idReq)
	if idRec.Code != http.StatusOK {
		t.Fatalf("identify status=%d body=%s", idRec.Code, idRec.Body.String())
	}
	var idResp SendResponse
	_ = json.Unmarshal(idRec.Body.Bytes(), &idResp)
	if idResp.SessionID != pvResp.SessionID {
		t.Fatalf("expected ClaimAnonymousSession continuity: got session %s want %s", idResp.SessionID, pvResp.SessionID)
	}
	if st.claimSessionCalls.Load() != 1 {
		t.Fatalf("expected ClaimAnonymousSession to be called once, got %d", st.claimSessionCalls.Load())
	}

	// 5. Competing identify using the old anonymous cache from same IP/UA must fail claim and get isolated session.
	competeBody, _ := json.Marshal(CollectRequest{
		Type: "identify",
		Payload: CollectPayload{
			Website: site.ID.String(),
			ID:      "user-99",
		},
	})
	competeReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(competeBody))
	competeReq.RemoteAddr = "198.51.100.42:9004"
	competeReq.Header.Set("User-Agent", browserUA)
	competeReq.Header.Set("x-fathom-cache", pvResp.Cache)
	competeReq.Header.Set("Authorization", "Bearer fathom_test_key")
	competeRec := httptest.NewRecorder()
	mux.ServeHTTP(competeRec, competeReq)
	if competeRec.Code != http.StatusOK {
		t.Fatalf("competing identify status=%d", competeRec.Code)
	}
	var competeResp SendResponse
	_ = json.Unmarshal(competeRec.Body.Bytes(), &competeResp)
	if competeResp.SessionID == pvResp.SessionID {
		t.Fatalf("expected competing distinctId to NOT inherit claimed session %s", pvResp.SessionID)
	}

	// 5b. Identify using anonymous cache from a DIFFERENT IP must not call ClaimAnonymousSession.
	mismatchBody, _ := json.Marshal(CollectRequest{
		Type: "identify",
		Payload: CollectPayload{
			Website: site.ID.String(),
			ID:      "user-77",
		},
	})
	mismatchReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(mismatchBody))
	mismatchReq.RemoteAddr = "198.51.100.99:9004"
	mismatchReq.Header.Set("User-Agent", browserUA)
	mismatchReq.Header.Set("x-fathom-cache", pvResp.Cache)
	mismatchReq.Header.Set("Authorization", "Bearer fathom_test_key")
	mismatchRec := httptest.NewRecorder()
	mux.ServeHTTP(mismatchRec, mismatchReq)
	if mismatchRec.Code != http.StatusOK {
		t.Fatalf("mismatch identify status=%d", mismatchRec.Code)
	}
	var mismatchResp SendResponse
	_ = json.Unmarshal(mismatchRec.Body.Bytes(), &mismatchResp)
	if mismatchResp.SessionID == pvResp.SessionID {
		t.Fatalf("expected IP mismatch identify to NOT inherit session %s", pvResp.SessionID)
	}
	if st.claimSessionCalls.Load() != 2 {
		t.Fatalf("expected ClaimAnonymousSession still called only twice (not on IP mismatch), got %d", st.claimSessionCalls.Load())
	}

	// 6. Error payload is accepted gracefully without retry loops.
	errBody, _ := json.Marshal(CollectRequest{
		Type:    "error",
		Payload: CollectPayload{Website: site.ID.String()},
	})
	errReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(errBody))
	errReq.RemoteAddr = "198.51.100.42:9005"
	errReq.Header.Set("User-Agent", browserUA)
	errRec := httptest.NewRecorder()
	mux.ServeHTTP(errRec, errReq)
	if errRec.Code != http.StatusOK || !strings.Contains(errRec.Body.String(), `"phase-7"`) {
		t.Fatalf("expected deferred phase-7 200 response, got %d %s", errRec.Code, errRec.Body.String())
	}

	// Assert persisted MemStore state.
	events := st.IngestedEvents(site.ID)
	if len(events) != 3 {
		t.Fatalf("expected 3 events persisted, got %d", len(events))
	}
	ev0 := events[0]
	if ev0.EventType != EventTypePageView || ev0.URLPath != "/pricing" || ev0.UTMSource != "newsletter" || ev0.GCLID != "g-99" || ev0.LIFatID != "li-77" {
		t.Fatalf("unexpected pageview envelope: %+v", ev0)
	}
	if ev0.ReferrerDomain != "" || ev0.ReferrerPath != "/home" || ev0.Country != "US" || ev0.Region != "US-CA" || ev0.City != "San Francisco" {
		t.Fatalf("unexpected geo/referrer enrichment: %+v", ev0)
	}
	if ev0.Browser != "chrome" || ev0.OS != "Windows 10" || ev0.Device != "laptop" {
		t.Fatalf("unexpected UA enrichment: browser=%s os=%s device=%s", ev0.Browser, ev0.OS, ev0.Device)
	}

	ev1 := events[1]
	if ev1.EventType != EventTypeCustom || ev1.EventName != "purchase" || ev1.Tag != "v2" || ev1.ReferrerDomain != "google.com" {
		t.Fatalf("unexpected custom event: %+v", ev1)
	}
	if len(st.EventProperties(ev1.EventID)) == 0 {
		t.Fatal("expected flattened event properties stored")
	}
	revs := st.IngestedRevenues(site.ID)
	if len(revs) != 1 || revs[0].Currency != "USD" || revs[0].Amount != 249.75 {
		t.Fatalf("unexpected revenues: %+v", revs)
	}

	ev2 := events[2]
	if ev2.EventType != EventTypePerformance || ev2.LCP == nil || *ev2.LCP != 1234.5 || ev2.CLS == nil || *ev2.CLS != 0.0123 {
		t.Fatalf("unexpected performance event: %+v", ev2)
	}

	links := st.SessionLinks(site.ID)
	linkBySession := make(map[string]string, len(links))
	for _, l := range links {
		linkBySession[l.SessionID.String()] = l.DistinctID
	}
	if linkBySession[pvResp.SessionID] != "user-42" {
		t.Fatalf("expected anon session %s linked to user-42, got %+v", pvResp.SessionID, links)
	}
	if linkBySession[competeResp.SessionID] != "user-99" {
		t.Fatalf("expected isolated session %s linked to user-99, got %+v", competeResp.SessionID, links)
	}
	sessProps := st.SessionProperties(events[0].SessionID)
	if sessProps["tier"].StringValue == nil || *sessProps["tier"].StringValue != "enterprise" {
		t.Fatalf("unexpected session properties: %+v", sessProps)
	}
}

func TestCacheReuseVisitRolloverAndHistorical(t *testing.T) {
	st := newSpyStore()
	site := seedTestWebsite(t, st, "example.com")
	mux, ing := newTestMux(t, st, config.Config{AppSecret: "rollover-secret"})

	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	ing.nowFn = func() time.Time { return t0 }

	sendPV := func(cacheHdr string, ts any) SendResponse {
		body, _ := json.Marshal(CollectRequest{
			Type: "event",
			Payload: CollectPayload{
				Website:   site.ID.String(),
				URL:       "/",
				Timestamp: ts,
			},
		})
		req := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(body))
		req.RemoteAddr = "198.51.100.55:1000"
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/130.0")
		if cacheHdr != "" {
			req.Header.Set("x-fathom-cache", cacheHdr)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("sendPV status=%d body=%s", rec.Code, rec.Body.String())
		}
		var out SendResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}

	r1 := sendPV("", nil)

	// Within 30 minutes (+15m): both SessionID and VisitID stay the same.
	ing.nowFn = func() time.Time { return t0.Add(15 * time.Minute) }
	r2 := sendPV(r1.Cache, nil)
	if r2.SessionID != r1.SessionID || r2.VisitID != r1.VisitID {
		t.Fatalf("expected session/visit reuse within 30m: r1=%+v r2=%+v", r1, r2)
	}

	// After 30 minutes of inactivity (+1800s from r2): SessionID preserved, VisitID rolls over!
	ing.nowFn = func() time.Time { return t0.Add(15*time.Minute + 1800*time.Second) }
	r3 := sendPV(r2.Cache, nil)
	if r3.SessionID != r1.SessionID {
		t.Fatalf("expected same SessionID on visit rollover: got %s want %s", r3.SessionID, r1.SessionID)
	}
	if r3.VisitID == r2.VisitID {
		t.Fatalf("expected VisitID to roll over after 1800s, stayed %s", r3.VisitID)
	}

	// Historical timestamp skips 1800s rollover and derives deterministic hourly visitId.
	histTS1 := time.Date(2026, 11, 1, 8, 10, 0, 0, time.UTC).Unix()
	histTS2 := time.Date(2026, 11, 1, 8, 50, 0, 0, time.UTC).Unix() // +40m, same UTC hour
	h1 := sendPV("", histTS1)
	h2 := sendPV("", histTS2)
	if h1.SessionID != h2.SessionID || h1.VisitID != h2.VisitID {
		t.Fatalf("expected historical events in same UTC hour to share visitId without 30m rollover: h1=%+v h2=%+v", h1, h2)
	}
}

func TestWebsiteCacheTTLAndInvalidation(t *testing.T) {
	st := newSpyStore()
	site := seedTestWebsite(t, st, "example.com")
	mux, ing := newTestMux(t, st, config.Config{AppSecret: "cache-secret"})

	t0 := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	ing.nowFn = func() time.Time { return t0 }

	send := func() int {
		body, _ := json.Marshal(CollectRequest{
			Type:    "event",
			Payload: CollectPayload{Website: site.ID.String(), URL: "/"},
		})
		req := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(body))
		req.RemoteAddr = "198.51.100.77:1000"
		req.Header.Set("User-Agent", "Mozilla/5.0 Firefox/130.0")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}

	if code := send(); code != http.StatusOK {
		t.Fatalf("first send status=%d", code)
	}
	if code := send(); code != http.StatusOK {
		t.Fatalf("second send status=%d", code)
	}
	if got := st.getWebsiteCalls.Load(); got != 1 {
		t.Fatalf("expected website cache hit on second call (1 DB read), got %d", got)
	}

	// Explicit invalidation forces re-read.
	ing.InvalidateWebsite(site.ID)
	_ = send()
	if got := st.getWebsiteCalls.Load(); got != 2 {
		t.Fatalf("expected DB read after InvalidateWebsite, got %d", got)
	}

	// TTL expiration after 61s forces re-read.
	ing.nowFn = func() time.Time { return t0.Add(61 * time.Second) }
	_ = send()
	if got := st.getWebsiteCalls.Load(); got != 3 {
		t.Fatalf("expected DB read after cache TTL expiration, got %d", got)
	}
}

func TestBatchBulkIngestionAndPartialErrors(t *testing.T) {
	st := newSpyStore()
	site := seedTestWebsite(t, st, "example.com")
	mux, ing := newTestMux(t, st, config.Config{
		AppSecret:          "batch-secret",
		CollectAPIEndpoint: "/api/collect",
	})
	ing.SetIdentityAuthorizer(staticIdentityAuthorizer{token: "fathom_batch_key", websiteID: site.ID})

	// Test custom CollectAPIEndpoint & OPTIONS preflight CORS.
	optReq := httptest.NewRequest(http.MethodOptions, "/api/collect", nil)
	optRec := httptest.NewRecorder()
	mux.ServeHTTP(optRec, optReq)
	if optRec.Code != http.StatusNoContent || optRec.Header().Get("Access-Control-Allow-Methods") != "POST, OPTIONS" {
		t.Fatalf("unexpected OPTIONS response: %d %v", optRec.Code, optRec.Header())
	}

	lcp := 850.0
	items := []CollectRequest{
		{Type: "event", Payload: CollectPayload{Website: site.ID.String(), URL: "/a"}},
		{Type: "event", Payload: CollectPayload{Website: "not-a-uuid", URL: "/bad"}},
		{Type: "event", Payload: CollectPayload{Website: site.ID.String(), URL: "/b", Name: "signup", Data: map[string]any{"revenue": 49.0, "currency": "EUR"}}},
		{Type: "event", Payload: CollectPayload{Website: site.ID.String(), URL: "/c", Name: "=SUM(1,1)"}},
		{Type: "performance", Payload: CollectPayload{Website: site.ID.String(), URL: "/a", LCP: &lcp}},
		{Type: "identify", Payload: CollectPayload{Website: site.ID.String(), ID: "acct-7", Data: map[string]any{"role": "admin"}}},
		{Type: "bogus", Payload: CollectPayload{Website: site.ID.String()}},
		{Type: "error", Payload: CollectPayload{Website: site.ID.String()}},
	}
	body, _ := json.Marshal(items)

	req := httptest.NewRequest(http.MethodPost, "/api/batch", bytes.NewReader(body))
	req.RemoteAddr = "198.51.100.88:5000"
	req.Header.Set("User-Agent", "Mozilla/5.0 Chrome/130.0.0.0 Safari/537.36")
	req.Header.Set("Authorization", "Bearer fathom_batch_key")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("batch status=%d body=%s", rec.Code, rec.Body.String())
	}

	var resp BatchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal batch response: %v", err)
	}
	if resp.Size != 8 || resp.Processed != 5 || resp.Errors != 3 || len(resp.Details) != 3 || resp.Cache == "" {
		t.Fatalf("unexpected batch response: %+v", resp)
	}
	if resp.Details[0].Index != 1 || resp.Details[1].Index != 3 || resp.Details[2].Index != 6 {
		t.Fatalf("unexpected error detail indices: %+v", resp.Details)
	}

	// Single bulk IngestEvents + single bulk IngestIdentify call!
	if st.ingestEventsCalls.Load() != 1 || st.ingestIdentifyCalls.Load() != 1 {
		t.Fatalf("expected 1 bulk IngestEvents and 1 bulk IngestIdentify, got events=%d identify=%d",
			st.ingestEventsCalls.Load(), st.ingestIdentifyCalls.Load())
	}
	if got := len(st.IngestedEvents(site.ID)); got != 3 {
		t.Fatalf("expected 3 ingested events, got %d", got)
	}
	if got := len(st.IngestedIdentifies(site.ID)); got != 1 {
		t.Fatalf("expected 1 ingested identify, got %d", got)
	}

	// Reject batch > 500 items.
	tooMany := make([]CollectRequest, 501)
	tooManyBody, _ := json.Marshal(tooMany)
	reqBig := httptest.NewRequest(http.MethodPost, "/api/batch", bytes.NewReader(tooManyBody))
	reqBig.RemoteAddr = "198.51.100.88:5000"
	reqBig.Header.Set("User-Agent", "Mozilla/5.0 Chrome/130.0.0.0")
	recBig := httptest.NewRecorder()
	mux.ServeHTTP(recBig, reqBig)
	if recBig.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >500 batch items, got %d", recBig.Code)
	}
}

func TestUntrustedCallerCannotSpoofCDNHeaders(t *testing.T) {
	st := newSpyStore()
	site := seedTestWebsite(t, st, "example.com")
	mux, _ := newTestMux(t, st, config.Config{
		AppSecret:      "cdn-spoof-secret",
		TrustedProxies: []string{"10.0.0.0/8"},
	})

	body, _ := json.Marshal(CollectRequest{
		Type: "event",
		Payload: CollectPayload{
			Website: site.ID.String(),
			URL:     "https://example.com/",
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(body))
	req.RemoteAddr = "203.0.113.55:4444"
	req.Header.Set("User-Agent", "Mozilla/5.0 Chrome/130.0.0.0")
	req.Header.Set("CF-IPCountry", "DE")
	req.Header.Set("cf-region-code", "BE")
	req.Header.Set("cf-ipcity", "Berlin")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	events := st.IngestedEvents(site.ID)
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	if events[0].Country != "" || events[0].Region != "" || events[0].City != "" {
		t.Fatalf("expected untrusted caller CDN geo headers ignored, got country=%q region=%q city=%q",
			events[0].Country, events[0].Region, events[0].City)
	}
}

func TestIdentifySessionDataAuthGuard(t *testing.T) {
	st := newSpyStore()
	site := seedTestWebsite(t, st, "example.com")
	mux, ing := newTestMux(t, st, config.Config{AppSecret: "identify-guard-secret"})
	ing.SetIdentityAuthorizer(staticIdentityAuthorizer{token: "fathom_guard_key", websiteID: site.ID})
	ua := "Mozilla/5.0 Chrome/130.0.0.0"

	// 1. Unauthenticated identify modifying session_data without cache token must fail with 401.
	spoofBody, _ := json.Marshal(CollectRequest{
		Type: "identify",
		Payload: CollectPayload{
			Website: site.ID.String(),
			ID:      "victim@example.com",
			Data:    map[string]any{"role": "hijacked"},
		},
	})
	spoofReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(spoofBody))
	spoofReq.RemoteAddr = "203.0.113.10:1234"
	spoofReq.Header.Set("User-Agent", ua)
	spoofRec := httptest.NewRecorder()
	mux.ServeHTTP(spoofRec, spoofReq)
	if spoofRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated identify with session_data, got %d %s", spoofRec.Code, spoofRec.Body.String())
	}
	if got := len(st.IngestedIdentifies(site.ID)); got != 0 {
		t.Fatalf("expected 0 identifies stored on unauthenticated spoof, got %d", got)
	}

	// 2. Establish anonymous session via pageview, then identify legitimately with cache token.
	pvBody, _ := json.Marshal(CollectRequest{
		Type:    "event",
		Payload: CollectPayload{Website: site.ID.String(), URL: "/"},
	})
	pvReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(pvBody))
	pvReq.RemoteAddr = "203.0.113.10:1234"
	pvReq.Header.Set("User-Agent", ua)
	pvRec := httptest.NewRecorder()
	mux.ServeHTTP(pvRec, pvReq)
	var pvResp SendResponse
	_ = json.Unmarshal(pvRec.Body.Bytes(), &pvResp)

	legitBody, _ := json.Marshal(CollectRequest{
		Type: "identify",
		Payload: CollectPayload{
			Website: site.ID.String(),
			ID:      "alice@example.com",
			Data:    map[string]any{"plan": "pro"},
		},
	})
	legitReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(legitBody))
	legitReq.RemoteAddr = "203.0.113.10:1235"
	legitReq.Header.Set("User-Agent", ua)
	legitReq.Header.Set("x-fathom-cache", pvResp.Cache)
	legitReq.Header.Set("Authorization", "Bearer fathom_guard_key")
	legitRec := httptest.NewRecorder()
	mux.ServeHTTP(legitRec, legitReq)
	if legitRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on legitimate identify with cache token, got %d %s", legitRec.Code, legitRec.Body.String())
	}
	var legitResp SendResponse
	_ = json.Unmarshal(legitRec.Body.Bytes(), &legitResp)

	// 3. Using alice's linked cache token to overwrite bob's session_data must fail with 401.
	crossBody, _ := json.Marshal(CollectRequest{
		Type: "identify",
		Payload: CollectPayload{
			Website: site.ID.String(),
			ID:      "bob@example.com",
			Data:    map[string]any{"plan": "spoofed"},
		},
	})
	crossReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(crossBody))
	crossReq.RemoteAddr = "203.0.113.10:1236"
	crossReq.Header.Set("User-Agent", ua)
	crossReq.Header.Set("x-fathom-cache", legitResp.Cache)
	crossRec := httptest.NewRecorder()
	mux.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when linked token attempts to overwrite different distinct_id data, got %d %s", crossRec.Code, crossRec.Body.String())
	}
}

func TestAudit_DistinctIDTakeoverBlocked(t *testing.T) {
	cfg := config.Config{
		AppSecret:       "audit-distinct-id-takeover-secret",
		RecordWorkers:   2,
		RecordQueueSize: 16,
	}
	st := newSpyStore()
	svc := service.New(st, cfg)
	det, err := detect.New(cfg)
	if err != nil {
		t.Fatalf("detect.New: %v", err)
	}
	defer func() { _ = det.Close() }()

	ing := NewIngestor(st, st, det, cfg)
	ing.SetPhase7Service(svc)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = ing.Close(ctx)
	}()

	fixedNow := time.Date(2026, 12, 9, 14, 0, 0, 0, time.UTC)
	ing.nowFn = func() time.Time { return fixedNow }

	now := fixedNow
	owner := domain.User{
		ID:          uuid.New(),
		OIDCIssuer:  "https://id.example.com",
		OIDCSubject: "sub-audit-owner",
		Username:    "auditowner",
		Email:       "owner@example.com",
		Role:        domain.RoleAdmin,
		IsActive:    true,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := st.CreateUser(context.Background(), owner); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	principal := domain.Principal{User: owner, AuthMethod: domain.AuthSession}
	site := seedTestWebsite(t, st, "victim.example.com")
	if _, err := svc.UpdateWebsiteRecorderConfig(context.Background(), principal, site.ID, true, domain.DefaultReplayConfig()); err != nil {
		t.Fatalf("UpdateWebsiteRecorderConfig: %v", err)
	}

	const validAPIKey = "fathom_audit_valid_key"
	ing.SetIdentityAuthorizer(staticIdentityAuthorizer{token: validAPIKey, websiteID: site.ID})

	h := NewHandler(ing)
	mux := http.NewServeMux()
	Register(mux, h, cfg)

	const victimID = "victim@example.com"
	sessionSalt := ComputeSalt(cfg.SaltRotation, fixedNow, "", cfg.EnableClientSalt)
	victimIdentifiedSessionID := DeterministicUUID(ing.secretHex, site.ID.String(), victimID, sessionSalt)

	attackerUA := "Mozilla/5.0 (X11; Linux x86_64) Firefox/130.0"
	attackerAddr := "203.0.113.50:4321"

	// 1. Unauthenticated POST /api/send type:"event" with payload.id="victim@example.com"
	// returns 200 for anonymous event ONLY, with SessionLinkID=="" and SessionID != victimIdentifiedSessionID.
	evBody, _ := json.Marshal(CollectRequest{
		Type: "event",
		Payload: CollectPayload{
			Website: site.ID.String(),
			URL:     "https://victim.example.com/",
			ID:      victimID,
		},
	})
	evReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(evBody))
	evReq.RemoteAddr = attackerAddr
	evReq.Header.Set("User-Agent", attackerUA)
	evRec := httptest.NewRecorder()
	mux.ServeHTTP(evRec, evReq)
	if evRec.Code != http.StatusOK {
		t.Fatalf("unauthenticated event status=%d body=%s", evRec.Code, evRec.Body.String())
	}
	var evResp SendResponse
	if err := json.Unmarshal(evRec.Body.Bytes(), &evResp); err != nil {
		t.Fatalf("decode evResp: %v", err)
	}
	if evResp.SessionID == victimIdentifiedSessionID.String() {
		t.Fatalf("unauthenticated event must never resolve to victim identified session %s", victimIdentifiedSessionID)
	}
	mintedClaims, err := verifyCacheTokenAt(evResp.Cache, ing.secretKey, fixedNow)
	if err != nil {
		t.Fatalf("verifyCacheTokenAt: %v", err)
	}
	if mintedClaims.SessionLinkID != "" {
		t.Fatalf("expected minted cache token SessionLinkID empty, got %q", mintedClaims.SessionLinkID)
	}
	if mintedClaims.SessionID == victimIdentifiedSessionID.String() {
		t.Fatalf("minted cache token must not contain victim identified session %s", victimIdentifiedSessionID)
	}
	if events := st.IngestedEvents(site.ID); len(events) != 1 || events[0].DistinctID != "" {
		t.Fatalf("expected 1 anonymous event with empty DistinctID, got %+v", events)
	}

	// Reusing that token on type:"identify" (with data) returns 401 and writes 0 session_data.
	idHijackBody, _ := json.Marshal(CollectRequest{
		Type: "identify",
		Payload: CollectPayload{
			Website: site.ID.String(),
			ID:      victimID,
			Data:    map[string]any{"role": "hijacked"},
		},
	})
	idHijackReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(idHijackBody))
	idHijackReq.RemoteAddr = attackerAddr
	idHijackReq.Header.Set("User-Agent", attackerUA)
	idHijackReq.Header.Set("x-fathom-cache", evResp.Cache)
	idHijackRec := httptest.NewRecorder()
	mux.ServeHTTP(idHijackRec, idHijackReq)
	if idHijackRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated identify with minted token, got %d %s", idHijackRec.Code, idHijackRec.Body.String())
	}
	if props := st.SessionProperties(victimIdentifiedSessionID); len(props) != 0 {
		t.Fatalf("expected 0 session_data written to victim session, got %+v", props)
	}
	if links := st.SessionLinks(site.ID); len(links) != 0 {
		t.Fatalf("expected 0 session_links written, got %+v", links)
	}

	// Also block unauthenticated identify without data.
	idNoDataBody, _ := json.Marshal(CollectRequest{
		Type:    "identify",
		Payload: CollectPayload{Website: site.ID.String(), ID: victimID},
	})
	idNoDataReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(idNoDataBody))
	idNoDataReq.RemoteAddr = attackerAddr
	idNoDataReq.Header.Set("User-Agent", attackerUA)
	idNoDataReq.Header.Set("x-fathom-cache", evResp.Cache)
	idNoDataRec := httptest.NewRecorder()
	mux.ServeHTTP(idNoDataRec, idNoDataReq)
	if idNoDataRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated identify without data, got %d %s", idNoDataRec.Code, idNoDataRec.Body.String())
	}

	// 2. Reusing that minted cache token on POST /api/record writes nothing under victimIdentifiedSessionID.
	recBody, _ := json.Marshal(map[string]any{
		"websiteId":  site.ID.String(),
		"chunkIndex": 0,
		"startedAt":  fixedNow.Add(-2 * time.Second).Format(time.RFC3339),
		"endedAt":    fixedNow.Format(time.RFC3339),
		"events":     []map[string]any{{"type": "snapshot", "url": "/"}},
		"heatmaps":   []map[string]any{{"type": "click", "eventType": 1, "urlPath": "/", "x": 10, "y": 20, "viewportW": 1000, "viewportH": 800}},
	})
	recReq := httptest.NewRequest(http.MethodPost, "/api/record", bytes.NewReader(recBody))
	recReq.RemoteAddr = attackerAddr
	recReq.Header.Set("User-Agent", attackerUA)
	recReq.Header.Set("x-fathom-cache", evResp.Cache)
	recRec := httptest.NewRecorder()
	mux.ServeHTTP(recRec, recReq)
	if recRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/record with anonymous cache token, got %d %s", recRec.Code, recRec.Body.String())
	}
	flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer flushCancel()
	if err := ing.Flush(flushCtx); err != nil {
		t.Fatalf("ing.Flush: %v", err)
	}
	replays, err := svc.ListReplays(context.Background(), principal, site.ID, domain.ReplayListQuery{})
	if err != nil {
		t.Fatalf("ListReplays: %v", err)
	}
	for _, r := range replays.Data {
		if r.SessionID == victimIdentifiedSessionID {
			t.Fatalf("replay chunk unexpectedly attributed to victim identified session %s", victimIdentifiedSessionID)
		}
	}
	if _, ok := st.AnalyticsSession(victimIdentifiedSessionID); ok {
		t.Fatalf("expected no analytics session created for victim identified session %s", victimIdentifiedSessionID)
	}

	// 3. Single POST /api/batch [event{id:"victim@example.com"}, identify{id:"victim@example.com", data:{role:"hijacked"}}]
	// returns 401 and writes 0 events/session_data/session_links.
	batchBody, _ := json.Marshal([]CollectRequest{
		{Type: "event", Payload: CollectPayload{Website: site.ID.String(), URL: "/batch-hijack", ID: victimID}},
		{Type: "identify", Payload: CollectPayload{Website: site.ID.String(), ID: victimID, Data: map[string]any{"role": "hijacked"}}},
	})
	batchReq := httptest.NewRequest(http.MethodPost, "/api/batch", bytes.NewReader(batchBody))
	batchReq.RemoteAddr = attackerAddr
	batchReq.Header.Set("User-Agent", attackerUA)
	batchRec := httptest.NewRecorder()
	mux.ServeHTTP(batchRec, batchReq)
	if batchRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated batch containing identify, got %d %s", batchRec.Code, batchRec.Body.String())
	}
	if got := len(st.IngestedEvents(site.ID)); got != 1 {
		t.Fatalf("expected batch abort to persist 0 additional events (still 1), got %d", got)
	}
	if got := len(st.IngestedIdentifies(site.ID)); got != 0 {
		t.Fatalf("expected 0 identifies persisted after 401 batch, got %d", got)
	}
	if got := len(st.SessionLinks(site.ID)); got != 0 {
		t.Fatalf("expected 0 session_links persisted after 401 batch, got %d", got)
	}
	if props := st.SessionProperties(victimIdentifiedSessionID); len(props) != 0 {
		t.Fatalf("expected 0 session_data persisted after 401 batch, got %+v", props)
	}

	// 4. Unauthenticated payload.ip / payload.userAgent overrides are ignored.
	spoofOverrideUA := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Safari/605.1.15"
	overrideBody, _ := json.Marshal(CollectRequest{
		Type: "event",
		Payload: CollectPayload{
			Website:   site.ID.String(),
			URL:       "/override-check",
			IP:        "198.51.100.200",
			UserAgent: spoofOverrideUA,
		},
	})
	overrideReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(overrideBody))
	overrideReq.RemoteAddr = attackerAddr
	overrideReq.Header.Set("User-Agent", attackerUA)
	overrideRec := httptest.NewRecorder()
	mux.ServeHTTP(overrideRec, overrideReq)
	if overrideRec.Code != http.StatusOK {
		t.Fatalf("override check event status=%d body=%s", overrideRec.Code, overrideRec.Body.String())
	}
	var overrideResp SendResponse
	_ = json.Unmarshal(overrideRec.Body.Bytes(), &overrideResp)
	expectedAnonSession := DeterministicUUID(ing.secretHex, site.ID.String(), "203.0.113.50", attackerUA, sessionSalt)
	if overrideResp.SessionID != expectedAnonSession.String() {
		t.Fatalf("expected unauthenticated payload.ip/userAgent overrides ignored (session %s), got %s", expectedAnonSession, overrideResp.SessionID)
	}
	events := st.IngestedEvents(site.ID)
	lastEv := events[len(events)-1]
	if lastEv.Browser != "firefox" {
		t.Fatalf("expected header UA browser firefox (ignoring payload.userAgent override), got %q", lastEv.Browser)
	}

	// 5. Authorized Authorization: Bearer <key> identify succeeds (200) and persists session_data.
	authIDBody, _ := json.Marshal(CollectRequest{
		Type: "identify",
		Payload: CollectPayload{
			Website: site.ID.String(),
			ID:      victimID,
			Data:    map[string]any{"role": "verified-member"},
		},
	})
	authIDReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(authIDBody))
	authIDReq.RemoteAddr = attackerAddr
	authIDReq.Header.Set("User-Agent", attackerUA)
	authIDReq.Header.Set("Authorization", "Bearer "+validAPIKey)
	authIDRec := httptest.NewRecorder()
	mux.ServeHTTP(authIDRec, authIDReq)
	if authIDRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on authorized Bearer identify, got %d %s", authIDRec.Code, authIDRec.Body.String())
	}
	var authIDResp SendResponse
	_ = json.Unmarshal(authIDRec.Body.Bytes(), &authIDResp)
	if authIDResp.SessionID != victimIdentifiedSessionID.String() {
		t.Fatalf("expected authorized identify session %s, got %s", victimIdentifiedSessionID, authIDResp.SessionID)
	}
	props := st.SessionProperties(victimIdentifiedSessionID)
	if props["role"].StringValue == nil || *props["role"].StringValue != "verified-member" {
		t.Fatalf("expected persisted session_data role=verified-member, got %+v", props)
	}
	if links := st.SessionLinks(site.ID); len(links) != 1 || links[0].DistinctID != victimID {
		t.Fatalf("expected 1 session_link for %s, got %+v", victimID, links)
	}
}

func TestPropertyCountCapAndBatchCap(t *testing.T) {
	many := make(map[string]any, 51)
	for i := 0; i < 50; i++ {
		many[string(rune('a'+i%26))+"_"+strconv.Itoa(i)] = i
	}
	props50, err := FlattenProperties(many)
	if err != nil || len(props50) != 50 {
		t.Fatalf("expected 50 properties to succeed, got len=%d err=%v", len(props50), err)
	}
	many["extra_51"] = "boom"
	if _, err := FlattenProperties(many); err == nil {
		t.Fatal("expected error when flattened properties exceed 50")
	}

	st := newSpyStore()
	site := seedTestWebsite(t, st, "example.com")
	mux, _ := newTestMux(t, st, config.Config{AppSecret: "prop-cap-secret"})
	ua := "Mozilla/5.0 Chrome/130.0.0.0"

	// /api/send with 51 properties returns 400.
	sendBody, _ := json.Marshal(CollectRequest{
		Type:    "event",
		Payload: CollectPayload{Website: site.ID.String(), URL: "/", Name: "test", Data: many},
	})
	sendReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(sendBody))
	sendReq.RemoteAddr = "203.0.113.11:1000"
	sendReq.Header.Set("User-Agent", ua)
	sendRec := httptest.NewRecorder()
	mux.ServeHTTP(sendRec, sendReq)
	if sendRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >50 properties on /api/send, got %d %s", sendRec.Code, sendRec.Body.String())
	}

	// /api/batch with 11 items x 50 properties = 550 (>500 cap) returns 400 with zero events persisted.
	props50Map := make(map[string]any, 50)
	for i := 0; i < 50; i++ {
		props50Map["k_"+strconv.Itoa(i)] = i
	}
	items := make([]CollectRequest, 11)
	for i := range items {
		items[i] = CollectRequest{
			Type:    "event",
			Payload: CollectPayload{Website: site.ID.String(), URL: "/", Name: "ev", Data: props50Map},
		}
	}
	batchBody, _ := json.Marshal(items)
	batchReq := httptest.NewRequest(http.MethodPost, "/api/batch", bytes.NewReader(batchBody))
	batchReq.RemoteAddr = "203.0.113.11:1001"
	batchReq.Header.Set("User-Agent", ua)
	batchRec := httptest.NewRecorder()
	mux.ServeHTTP(batchRec, batchReq)
	if batchRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >500 batch properties, got %d %s", batchRec.Code, batchRec.Body.String())
	}
	if len(st.IngestedEvents(site.ID)) != 0 {
		t.Fatalf("expected 0 events persisted when batch exceeds 500 properties, got %d", len(st.IngestedEvents(site.ID)))
	}
}

func TestWebsiteNegativeCacheAndBatchDedup(t *testing.T) {
	st := newSpyStore()
	mux, ing := newTestMux(t, st, config.Config{AppSecret: "neg-cache-secret"})
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	ing.nowFn = func() time.Time { return t0 }

	missingID := uuid.New()
	items := make([]CollectRequest, 20)
	for i := range items {
		items[i] = CollectRequest{
			Type:    "event",
			Payload: CollectPayload{Website: missingID.String(), URL: "/"},
		}
	}
	batchBody, _ := json.Marshal(items)
	req1 := httptest.NewRequest(http.MethodPost, "/api/batch", bytes.NewReader(batchBody))
	req1.RemoteAddr = "203.0.113.12:1000"
	req1.Header.Set("User-Agent", "Mozilla/5.0 Chrome/130.0.0.0")
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 batch summary, got %d", rec1.Code)
	}
	if st.getWebsiteCalls.Load() != 1 {
		t.Fatalf("expected batch dedup to call GetWebsiteByID once for 20 items, got %d", st.getWebsiteCalls.Load())
	}

	// Second /api/send within 30s negative cache TTL must hit DB zero additional times.
	sendBody, _ := json.Marshal(items[0])
	req2 := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(sendBody))
	req2.RemoteAddr = "203.0.113.12:1001"
	req2.Header.Set("User-Agent", "Mozilla/5.0 Chrome/130.0.0.0")
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotFound {
		t.Fatalf("expected 404 from negative cache, got %d", rec2.Code)
	}
	if st.getWebsiteCalls.Load() != 1 {
		t.Fatalf("expected negative cache hit within 30s, got %d GetWebsiteByID calls", st.getWebsiteCalls.Load())
	}

	// After 31s negative cache expires, DB is queried again.
	ing.nowFn = func() time.Time { return t0.Add(31 * time.Second) }
	req3 := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(sendBody))
	req3.RemoteAddr = "203.0.113.12:1002"
	req3.Header.Set("User-Agent", "Mozilla/5.0 Chrome/130.0.0.0")
	rec3 := httptest.NewRecorder()
	mux.ServeHTTP(rec3, req3)
	if st.getWebsiteCalls.Load() != 2 {
		t.Fatalf("expected GetWebsiteByID after 30s negative cache expiration, got %d", st.getWebsiteCalls.Load())
	}
}

func TestIngestRateLimitAndDuplicateCollectEndpointGuard(t *testing.T) {
	if _, err := ValidateCollectEndpoint("/api/batch"); err == nil {
		t.Fatal("expected ValidateCollectEndpoint to reject /api/batch collision")
	}
	if _, err := ValidateCollectEndpoint("/api/record/"); err == nil {
		t.Fatal("expected ValidateCollectEndpoint to reject /api/record collision")
	}
	if got, err := ValidateCollectEndpoint("api/collect/"); err != nil || got != "/api/collect" {
		t.Fatalf("expected normalized /api/collect, got %q err=%v", got, err)
	}

	st := newSpyStore()
	site := seedTestWebsite(t, st, "example.com")
	det, err := detect.New(config.Config{TrustedProxies: []string{"10.0.0.0/8"}})
	if err != nil {
		t.Fatalf("detect.New: %v", err)
	}
	defer func() { _ = det.Close() }()

	ing := NewIngestor(st, st, det, config.Config{AppSecret: "rl-secret"})
	h := NewHandler(ing)
	h.SetIPLimiter(ratelimit.NewIPLimiter(0.1, 2))
	// Registering with colliding CollectAPIEndpoint on a fresh mux must not panic.
	Register(http.NewServeMux(), h, config.Config{CollectAPIEndpoint: "/api/batch"})
	Register(http.NewServeMux(), h, config.Config{CollectAPIEndpoint: "/api/record"})

	mux := http.NewServeMux()
	Register(mux, h, config.Config{CollectAPIEndpoint: "/api/send"})

	body, _ := json.Marshal(CollectRequest{
		Type:    "event",
		Payload: CollectPayload{Website: site.ID.String(), URL: "/"},
	})
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(body))
		req.RemoteAddr = "10.1.2.3:5000"
		req.Header.Set("X-Forwarded-For", "198.51.100.77")
		req.Header.Set("User-Agent", "Mozilla/5.0 Chrome/130.0.0.0")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if i < 2 && rec.Code != http.StatusOK {
			t.Fatalf("req %d: expected 200, got %d", i, rec.Code)
		}
		if i == 2 {
			if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "60" {
				t.Fatalf("req %d: expected 429 Retry-After:60, got %d retry=%q", i, rec.Code, rec.Header().Get("Retry-After"))
			}
		}
	}
	// Different forwarded client IP behind same trusted proxy still succeeds.
	otherReq := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(body))
	otherReq.RemoteAddr = "10.1.2.3:5001"
	otherReq.Header.Set("X-Forwarded-For", "198.51.100.88")
	otherReq.Header.Set("User-Agent", "Mozilla/5.0 Chrome/130.0.0.0")
	otherRec := httptest.NewRecorder()
	mux.ServeHTTP(otherRec, otherReq)
	if otherRec.Code != http.StatusOK {
		t.Fatalf("expected different client IP behind trusted proxy to pass, got %d", otherRec.Code)
	}
}

func TestHeaderFallbacksWebsiteIDAndHostname(t *testing.T) {
	st := newSpyStore()
	site := seedTestWebsite(t, st, "example.com")
	mux, _ := newTestMux(t, st, config.Config{AppSecret: "header-fallback-secret"})

	// Empty payload.website and payload.hostname fall back to x-fathom-website-id and x-fathom-hostname.
	body, _ := json.Marshal(CollectRequest{
		Type: "event",
		Payload: CollectPayload{
			URL: "https://url-host.example/landing",
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(body))
	req.RemoteAddr = "198.51.100.42:9001"
	req.Header.Set("User-Agent", "Mozilla/5.0 Chrome/130.0.0.0")
	req.Header.Set("x-fathom-website-id", site.ID.String())
	req.Header.Set("x-fathom-hostname", "Header-Host.example:8443")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with x-fathom-* header fallbacks, got %d body=%s", rec.Code, rec.Body.String())
	}

	var resp SendResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Cache == "" || resp.SessionID == "" || resp.VisitID == "" {
		t.Fatalf("expected cache, sessionId, visitId in response: %+v", resp)
	}

	events := st.IngestedEvents(site.ID)
	if len(events) != 1 {
		t.Fatalf("expected 1 persisted event, got %d", len(events))
	}
	if events[0].Hostname != "header-host.example" {
		t.Fatalf("expected x-fathom-hostname fallback normalized to header-host.example, got %q", events[0].Hostname)
	}

	// Explicit payload.website and payload.hostname take precedence over headers.
	bodyExplicit, _ := json.Marshal(CollectRequest{
		Type: "event",
		Payload: CollectPayload{
			Website:  site.ID.String(),
			Hostname: "payload-host.example",
			URL:      "/pricing",
		},
	})
	reqExplicit := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(bodyExplicit))
	reqExplicit.RemoteAddr = "198.51.100.42:9002"
	reqExplicit.Header.Set("User-Agent", "Mozilla/5.0 Chrome/130.0.0.0")
	reqExplicit.Header.Set("x-fathom-website-id", uuid.NewString())
	reqExplicit.Header.Set("x-fathom-hostname", "ignored-header.example")
	recExplicit := httptest.NewRecorder()
	mux.ServeHTTP(recExplicit, reqExplicit)
	if recExplicit.Code != http.StatusOK {
		t.Fatalf("expected 200 with explicit payload fields, got %d body=%s", recExplicit.Code, recExplicit.Body.String())
	}

	events = st.IngestedEvents(site.ID)
	if len(events) != 2 {
		t.Fatalf("expected 2 persisted events, got %d", len(events))
	}
	if events[1].Hostname != "payload-host.example" {
		t.Fatalf("expected payload.hostname precedence payload-host.example, got %q", events[1].Hostname)
	}
}
