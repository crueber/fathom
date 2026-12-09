package ingest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/ratelimit"
)

const (
	maxSendBodyBytes        int64   = 64 << 10 // 64 KB
	maxBatchBodyBytes       int64   = 1 << 20  // 1 MB
	defaultIngestRatePerSec float64 = 20
	defaultIngestRateBurst  int     = 120
)

// Handler exposes HTTP collection handlers for /api/send, /api/batch, and /api/record.
type Handler struct {
	svc       *Ingestor
	ipLimiter *ratelimit.IPLimiter
}

// NewHandler constructs an HTTP Handler backed by svc.
func NewHandler(svc *Ingestor) *Handler {
	return &Handler{
		svc:       svc,
		ipLimiter: ratelimit.NewIPLimiter(defaultIngestRatePerSec, defaultIngestRateBurst),
	}
}

// SetIPLimiter overrides the per-IP rate limiter on h (nil disables per-IP limiting).
func (h *Handler) SetIPLimiter(l *ratelimit.IPLimiter) {
	h.ipLimiter = l
}

// ValidateCollectEndpoint normalizes raw and rejects collisions with /api/batch or /api/record.
func ValidateCollectEndpoint(raw string) (string, error) {
	sendPath := strings.TrimSpace(raw)
	if sendPath == "" {
		sendPath = "/api/send"
	}
	if !strings.HasPrefix(sendPath, "/") {
		sendPath = "/" + sendPath
	}
	if len(sendPath) > 1 {
		sendPath = strings.TrimRight(sendPath, "/")
		if sendPath == "" {
			sendPath = "/"
		}
	}
	if sendPath == "/api/batch" || sendPath == "/api/record" {
		return "", fmt.Errorf("collect endpoint %q collides with reserved route", sendPath)
	}
	return sendPath, nil
}

// Register mounts collection routes (/api/send or cfg.CollectAPIEndpoint, /api/batch, and /api/record)
// wrapped with the scoped collectionCORS middleware.
func Register(mux *http.ServeMux, h *Handler, cfg config.Config) {
	sendHandler := collectionCORS(http.HandlerFunc(h.HandleSend))
	batchHandler := collectionCORS(http.HandlerFunc(h.HandleBatch))
	recordHandler := collectionCORS(http.HandlerFunc(h.HandleRecord))
	preflightHandler := collectionCORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	sendPath, err := ValidateCollectEndpoint(cfg.CollectAPIEndpoint)
	if err != nil {
		slog.Error("invalid collect endpoint configuration; skipping custom send route", "endpoint", cfg.CollectAPIEndpoint, "error", err)
	} else {
		mux.Handle("POST "+sendPath, sendHandler)
		mux.Handle("OPTIONS "+sendPath, preflightHandler)
	}
	mux.Handle("POST /api/batch", batchHandler)
	mux.Handle("OPTIONS /api/batch", preflightHandler)
	mux.Handle("POST /api/record", recordHandler)
	mux.Handle("OPTIONS /api/record", preflightHandler)
}

func collectionCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "*")
		w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		w.Header().Set("Access-Control-Max-Age", "86400")
		w.Header().Set("Cache-Control", "no-cache")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// HandleSend processes POST /api/send with strict bot and IP/ASN short-circuit ordering.
func (h *Handler) HandleSend(w http.ResponseWriter, r *http.Request) {
	body, ip, ua, ok := h.preflightAndRead(w, r, maxSendBodyBytes)
	if !ok {
		return
	}

	var req CollectRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json payload"})
		return
	}
	if strings.EqualFold(strings.TrimSpace(req.Type), "error") && int64(len(body)) > maxErrorBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "error payload too large"})
		return
	}

	claims := h.extractCacheClaims(r, ip, ua)
	resp, err := h.svc.ProcessSend(r.Context(), r, ip, ua, claims, req)
	if err != nil {
		h.writeProcessError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// HandleBatch processes POST /api/batch (up to 500 items) with strict bot and IP/ASN short-circuit ordering.
func (h *Handler) HandleBatch(w http.ResponseWriter, r *http.Request) {
	body, ip, ua, ok := h.preflightAndRead(w, r, maxBatchBodyBytes)
	if !ok {
		return
	}

	var rawItems []json.RawMessage
	if err := json.Unmarshal(body, &rawItems); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json batch payload"})
		return
	}
	if len(rawItems) > maxBatchItems {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "batch exceeds maximum of 500 items"})
		return
	}

	items := make([]CollectRequest, len(rawItems))
	for i, rawItem := range rawItems {
		if err := json.Unmarshal(rawItem, &items[i]); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json batch payload"})
			return
		}
		if strings.EqualFold(strings.TrimSpace(items[i].Type), "error") && int64(len(rawItem)) > maxErrorBodyBytes {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "error payload too large"})
			return
		}
	}

	claims := h.extractCacheClaims(r, ip, ua)
	resp, err := h.svc.ProcessBatch(r.Context(), r, ip, ua, claims, items)
	if err != nil {
		h.writeProcessError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// preflightAndRead enforces the strict ingestion preflight pipeline:
// 1. Client IP extraction
// 2. IP/CIDR blocklist check -> 403 immediately
// 3. Bot User-Agent check -> 200 {"beep":"boop"} immediately
// 4. ASN blocklist check (when GeoLite2-ASN loaded) -> 403 immediately
// 5. Proxy-aware per-IP rate limit -> 429 Retry-After: 60
// 6. Bounded body read
func (h *Handler) preflightAndRead(w http.ResponseWriter, r *http.Request, maxBytes int64) (body []byte, ip string, ua string, ok bool) {
	ip = h.svc.det.ExtractIP(r)
	ua = r.UserAgent()

	if h.svc.det.IsBlockedIP(ip) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return nil, "", "", false
	}

	if !h.svc.cfg.DisableBotCheck && h.svc.det.IsBot(ua) {
		writeJSON(w, http.StatusOK, map[string]string{"beep": "boop"})
		return nil, "", "", false
	}

	if h.svc.det.IsBlocked(ip) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return nil, "", "", false
	}

	if h.ipLimiter != nil {
		if allowed, retryAfter := h.ipLimiter.Allow(ip); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
			return nil, "", "", false
		}
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
			return nil, "", "", false
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unable to read request body"})
		return nil, "", "", false
	}

	return raw, ip, ua, true
}

func (h *Handler) extractCacheClaims(r *http.Request, ip, ua string) *CacheClaims {
	raw := strings.TrimSpace(r.Header.Get("x-fathom-cache"))
	if raw == "" {
		return nil
	}
	claims, err := verifyCacheTokenAt(raw, h.svc.secretKey, h.svc.now())
	if err != nil || !validateCacheBinding(claims, ip, ua) {
		return nil
	}
	return &claims
}

func (h *Handler) writeProcessError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrBotDetected):
		writeJSON(w, http.StatusOK, map[string]string{"beep": "boop"})
	case errors.Is(err, ErrBlockedClient):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
	case errors.Is(err, ErrUnauthorizedIdentify):
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
	case errors.Is(err, domain.ErrRateLimited):
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
	case errors.Is(err, ErrWebsiteNotFound), errors.Is(err, domain.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "website not found"})
	case isItemValidationError(err):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
