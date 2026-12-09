// Package server wires the Fathom HTTP router, OIDC endpoints, REST API,
// ingestion handlers, tracker script, Astral Observatory UI, and security headers.
package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/httpapi"
	"github.com/crueber/fathom/internal/ingest"
	"github.com/crueber/fathom/internal/mcp"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/service"
	"github.com/crueber/fathom/internal/tracker"
	"github.com/crueber/fathom/internal/web"
	"github.com/google/uuid"
)

type healthResponse struct {
	Status  string `json:"status"`
	Service string `json:"service"`
	Version string `json:"version"`
}

// New constructs a minimal health-only HTTP handler (used when no database is configured).
func New(version string) http.Handler {
	return NewAppWithIngest(version, nil, nil, nil, config.Config{DefaultLocale: "en-US"})
}

// NewApp constructs the HTTP handler with OIDC auth, REST API, and Astral Observatory UI.
func NewApp(version string, svc *service.Service, prov oidc.Provider, cfg config.Config) http.Handler {
	return NewAppWithIngest(version, svc, prov, nil, cfg)
}

// NewAppWithIngest constructs the full Fathom HTTP handler including ingestion and tracker routes.
func NewAppWithIngest(version string, svc *service.Service, prov oidc.Provider, ing *ingest.Ingestor, cfg config.Config) http.Handler {
	if version == "" {
		version = "dev"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if svc != nil {
			pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if err := svc.Ping(pingCtx); err != nil {
				writeJSON(w, http.StatusServiceUnavailable, healthResponse{
					Status:  "unavailable",
					Service: "fathom",
					Version: version,
				})
				return
			}
		}
		writeJSON(w, http.StatusOK, healthResponse{
			Status:  "ok",
			Service: "fathom",
			Version: version,
		})
	})

	if svc != nil {
		httpapi.RegisterOIDC(mux, svc, prov, cfg)
		httpapi.RegisterAPI(mux, svc, prov, cfg)
		mcp.Register(mux, svc, cfg, version)
		tracker.Register(mux, cfg)

		if ing != nil {
			ing.SetPhase7Service(svc)
			ing.SetIdentityAuthorizer(serviceIdentityAuthorizer{svc: svc})
			ingest.Register(mux, ingest.NewHandler(ing), cfg)
		}

		oidcReady := func(context.Context) bool { return false }
		if prov != nil {
			oidcReady = prov.IsConfigured
		}
		web.Register(mux, web.Deps{
			Service:   svc,
			Config:    cfg,
			OIDCReady: oidcReady,
			Auth: func(r *http.Request) (domain.Principal, bool) {
				return httpapi.AuthenticateRequest(r, svc)
			},
			CheckCSRF: httpapi.ValidateCSRF,
		})
	}

	// Explicit catch-all returns HTTP 404 without leaking stack traces or server headers.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if svc == nil ||
			strings.HasPrefix(r.URL.Path, "/api/") ||
			strings.HasPrefix(r.URL.Path, "/q/") ||
			strings.HasPrefix(r.URL.Path, "/p/") ||
			strings.HasPrefix(r.URL.Path, "/mcp") ||
			(r.Method != http.MethodGet && r.Method != http.MethodHead) {
			writeJSON(w, http.StatusNotFound, map[string]string{
				"error": "not found",
			})
			return
		}
		web.NotFoundHandler(w, r)
	})

	return securityHeaders(mux)
}

type serviceIdentityAuthorizer struct {
	svc *service.Service
}

func (a serviceIdentityAuthorizer) AuthorizeWebsiteAPIKey(ctx context.Context, rawToken string, websiteID uuid.UUID) bool {
	if a.svc == nil || websiteID == uuid.Nil {
		return false
	}
	p, err := a.svc.AuthenticateAPIKey(ctx, rawToken)
	if err != nil {
		return false
	}
	if p.User.Role == domain.RoleViewOnly {
		return false
	}
	ws, err := a.svc.GetWebsite(ctx, p, websiteID)
	if err != nil {
		return false
	}
	return ws.EffectiveRole != string(domain.RoleViewOnly) &&
		ws.EffectiveRole != string(domain.TeamRoleViewOnly)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

const defaultContentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'self'; form-action 'self'"

const defaultPermissionsPolicy = "accelerometer=(), camera=(), geolocation=(), gyroscope=(), magnetometer=(), microphone=(), payment=(), usb=()"

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		if w.Header().Get("Content-Security-Policy") == "" {
			w.Header().Set("Content-Security-Policy", defaultContentSecurityPolicy)
		}
		w.Header().Set("Permissions-Policy", defaultPermissionsPolicy)
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		corp := "same-origin"
		if isCrossOriginResourcePath(r.URL.Path) {
			corp = "cross-origin"
		}
		w.Header().Set("Cross-Origin-Resource-Policy", corp)
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		next.ServeHTTP(w, r)
	})
}

func isCrossOriginResourcePath(p string) bool {
	switch p {
	case "/script.js", "/recorder.js", "/api/send", "/api/batch", "/api/record":
		return true
	}
	if strings.HasPrefix(p, "/q/") || strings.HasPrefix(p, "/p/") {
		return true
	}
	const prefix = "/api/websites/"
	const suffix = "/recorder"
	if strings.HasPrefix(p, prefix) && strings.HasSuffix(p, suffix) && len(p) > len(prefix)+len(suffix) {
		websiteID := p[len(prefix) : len(p)-len(suffix)]
		return !strings.Contains(websiteID, "/")
	}
	return false
}
