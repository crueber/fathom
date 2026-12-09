package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/detect"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/store"
	"github.com/google/uuid"
)

type noopIngestStore struct {
	website domain.Website
}

func (n *noopIngestStore) GetWebsiteByID(context.Context, uuid.UUID) (domain.Website, error) {
	return n.website, nil
}
func (n *noopIngestStore) IngestEvents(context.Context, []store.EventEnvelope) error {
	return nil
}
func (n *noopIngestStore) IngestIdentify(context.Context, []store.IdentifyEnvelope) error {
	return nil
}
func (n *noopIngestStore) ClaimAnonymousSession(context.Context, store.ClaimSessionRequest) (bool, error) {
	return true, nil
}
func (n *noopIngestStore) ResetWebsiteData(context.Context, uuid.UUID, time.Time) error {
	return nil
}

type noopMetaStore struct {
	store.MetadataStore
	website domain.Website
}

func (m *noopMetaStore) GetWebsiteByID(context.Context, uuid.UUID) (domain.Website, error) {
	return m.website, nil
}

func newBenchSetup(b *testing.B) (*http.ServeMux, uuid.UUID, string) {
	b.Helper()
	siteID := uuid.New()
	now := time.Now().UTC()
	site := domain.Website{ID: siteID, Name: "Bench", Domain: "bench.example", CreatedAt: now, UpdatedAt: now}

	cfg := config.Config{AppSecret: "bench-secret", CollectAPIEndpoint: "/api/send"}
	det, err := detect.New(cfg)
	if err != nil {
		b.Fatalf("detect.New: %v", err)
	}
	b.Cleanup(func() { _ = det.Close() })

	meta := &noopMetaStore{website: site}
	ingStore := &noopIngestStore{website: site}
	svc := NewIngestor(meta, ingStore, det, cfg)
	h := NewHandler(svc)
	h.SetIPLimiter(nil)
	mux := http.NewServeMux()
	Register(mux, h, cfg)

	cacheTok, err := SignCacheToken(CacheClaims{
		WebsiteID: siteID.String(),
		SessionID: uuid.NewString(),
		VisitID:   uuid.NewString(),
		IAT:       now.Unix(),
		Type:      "cache",
	}, svc.secretKey)
	if err != nil {
		b.Fatalf("SignCacheToken: %v", err)
	}
	return mux, siteID, cacheTok
}

func BenchmarkSendEvent(b *testing.B) {
	mux, siteID, cacheTok := newBenchSetup(b)
	payload, err := json.Marshal(CollectRequest{
		Type: "event",
		Payload: CollectPayload{
			Website:  siteID.String(),
			Hostname: "bench.example",
			Screen:   "1920x1080",
			Language: "en-US",
			Title:    "Benchmark",
			URL:      "https://bench.example/pricing?utm_source=bench&gclid=123",
			Referrer: "https://google.com/search?q=analytics",
			Name:     "checkout",
			Data: map[string]any{
				"plan":     "pro",
				"revenue":  99.0,
				"currency": "USD",
			},
		},
	})
	if err != nil {
		b.Fatalf("marshal payload: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(payload))
		req.RemoteAddr = "198.51.100.10:12345"
		req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/130.0.0.0 Safari/537.36")
		req.Header.Set("x-fathom-cache", cacheTok)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("unexpected status %d", rec.Code)
		}
	}
}

func BenchmarkSendBotShortCircuit(b *testing.B) {
	mux, siteID, _ := newBenchSetup(b)
	payload, err := json.Marshal(CollectRequest{
		Type: "event",
		Payload: CollectPayload{
			Website: siteID.String(),
			URL:     "https://bench.example/",
		},
	})
	if err != nil {
		b.Fatalf("marshal payload: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/send", bytes.NewReader(payload))
		req.RemoteAddr = "198.51.100.10:12345"
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("unexpected status %d", rec.Code)
		}
	}
}
