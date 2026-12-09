// Package httpapi implements Fathom's OIDC browser auth handlers, session/API-key/CSRF
// middleware, and Phase 1 JSON REST API endpoints.
package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/detect"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/service"
)

// SessionCookieName is the cookie storing Fathom's opaque browser session token.
const SessionCookieName = "fathom_session"

// SetSessionCookie writes the HttpOnly, SameSite=Lax browser session cookie.
func SetSessionCookie(w http.ResponseWriter, rawToken string, cfg config.Config) {
	hours := cfg.SessionHours
	if hours <= 0 {
		hours = 24
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   cfg.CookieSecure,
		MaxAge:   hours * 3600,
	})
}

// ClearSessionCookie expires the browser session cookie.
func ClearSessionCookie(w http.ResponseWriter, cfg config.Config) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   cfg.CookieSecure,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
	})
}

// AuthenticateRequest resolves the caller principal from Authorization Bearer API keys first,
// falling back to the fathom_session cookie.
func AuthenticateRequest(r *http.Request, svc *service.Service) (domain.Principal, bool) {
	if svc == nil {
		return domain.Principal{}, false
	}

	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authz) >= 7 && strings.EqualFold(authz[:7], "Bearer ") {
		rawKey := strings.TrimSpace(authz[7:])
		if rawKey == "" {
			return domain.Principal{}, false
		}
		p, err := svc.AuthenticateAPIKey(r.Context(), rawKey)
		if err != nil {
			return domain.Principal{}, false
		}
		return p, true
	}

	c, err := r.Cookie(SessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return domain.Principal{}, false
	}
	p, err := svc.AuthenticateSession(r.Context(), c.Value)
	if err != nil {
		return domain.Principal{}, false
	}
	return p, true
}

// ValidateCSRF enforces CSRF checks on mutating browser session requests.
// Bearer API keys bypass CSRF checks.
func ValidateCSRF(r *http.Request, p domain.Principal) bool {
	if p.AuthMethod == domain.AuthAPIKey {
		return true
	}
	if p.AuthMethod != domain.AuthSession {
		return false
	}

	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return true
	}

	if sfs := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); sfs != "" {
		if sfs != "same-origin" && sfs != "none" {
			return false
		}
	}

	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || r.Host == "" || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}

	if p.CSRFToken == "" {
		return false
	}
	candidate := r.Header.Get("X-CSRF-Token")
	if candidate == "" {
		ct := strings.ToLower(r.Header.Get("Content-Type"))
		if strings.HasPrefix(ct, "application/x-www-form-urlencoded") || strings.HasPrefix(ct, "multipart/form-data") {
			candidate = r.PostFormValue("_csrf")
		}
	}
	if candidate == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(p.CSRFToken)) == 1
}

// WriteJSON encodes payload as UTF-8 JSON with the provided HTTP status code.
func WriteJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// WriteError maps domain sentinel errors to consistent HTTP status codes and JSON error payloads.
func WriteError(w http.ResponseWriter, err error) {
	status, msg := mapErrorStatus(err)
	if errors.Is(err, domain.ErrRateLimited) {
		w.Header().Set("Retry-After", "60")
	}
	if status == http.StatusInternalServerError {
		slog.Error("httpapi internal error", "err", err)
	}
	WriteJSON(w, status, map[string]string{"error": msg})
}

const defaultHTTPReadTimeout = 15 * time.Second

func withReadTimeout(cfg config.Config, next http.HandlerFunc) http.HandlerFunc {
	timeout := time.Duration(cfg.DBStatementTimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = defaultHTTPReadTimeout
	}
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		targetDeadline := time.Now().Add(timeout)
		if existing, ok := ctx.Deadline(); !ok || existing.After(targetDeadline) {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
			r = r.WithContext(ctx)
		}
		next(w, r)
	}
}

func mapErrorStatus(err error) (int, string) {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return http.StatusNotFound, err.Error()
	case errors.Is(err, domain.ErrUnauthorized):
		return http.StatusUnauthorized, err.Error()
	case errors.Is(err, domain.ErrForbidden):
		return http.StatusForbidden, err.Error()
	case errors.Is(err, domain.ErrConflict):
		return http.StatusConflict, err.Error()
	case errors.Is(err, domain.ErrRateLimited):
		return http.StatusTooManyRequests, err.Error()
	case errors.Is(err, domain.ErrValidation):
		return http.StatusBadRequest, err.Error()
	case errors.Is(err, domain.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, domain.ErrTimeout.Error()
	default:
		return http.StatusInternalServerError, "internal server error"
	}
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func newClientIPExtractor(cfg config.Config) func(*http.Request) string {
	trustedProxies, err := detect.ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		slog.Warn("httpapi trusted proxies parse failed; ignoring proxy headers", "err", err)
		trustedProxies = nil
	}
	return func(r *http.Request) string {
		return detect.ExtractIP(r, cfg.ClientIPHeader, trustedProxies)
	}
}
