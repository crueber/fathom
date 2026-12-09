package httpapi

import (
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/crueber/fathom/internal/config"
	"github.com/crueber/fathom/internal/crypto"
	"github.com/crueber/fathom/internal/domain"
	"github.com/crueber/fathom/internal/oidc"
	"github.com/crueber/fathom/internal/service"
)

const oidcTxCookieName = "fathom_oidc_tx"

var (
	ephemeralTxOnce   sync.Once
	ephemeralTxSecret string
)

type oidcTx struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	Next     string `json:"next"`
}

// RegisterOIDC registers browser OIDC login, callback, and logout handlers on mux.
func RegisterOIDC(mux *http.ServeMux, svc *service.Service, prov oidc.Provider, cfg config.Config) {
	extractIP := newClientIPExtractor(cfg)
	mux.HandleFunc("GET /auth/oidc/login", func(w http.ResponseWriter, r *http.Request) {
		if prov == nil || !prov.IsConfigured(r.Context()) {
			http.Redirect(w, r, "/login?error=unconfigured", http.StatusFound)
			return
		}

		state, err := crypto.RandomHex(24)
		if err != nil {
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}
		nonce, err := crypto.RandomHex(24)
		if err != nil {
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}
		verifier, challenge, err := crypto.GeneratePKCE()
		if err != nil {
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}

		tx := oidcTx{
			State:    state,
			Nonce:    nonce,
			Verifier: verifier,
			Next:     sanitizeNextPath(r.URL.Query().Get("next")),
		}
		rawTx, err := json.Marshal(tx)
		if err != nil {
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}
		sealedTx, err := crypto.Encrypt(string(rawTx), oidcTxSecret(cfg))
		if err != nil {
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}

		authURL, err := prov.AuthCodeURL(r.Context(), state, nonce, challenge)
		if err != nil {
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}

		http.SetCookie(w, &http.Cookie{
			Name:     oidcTxCookieName,
			Value:    sealedTx,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   cfg.CookieSecure,
			MaxAge:   600,
		})
		http.Redirect(w, r, authURL, http.StatusFound)
	})

	mux.HandleFunc("GET /auth/oidc/callback", func(w http.ResponseWriter, r *http.Request) {
		txCookie, err := r.Cookie(oidcTxCookieName)
		clearOIDCTxCookie(w, cfg)

		if strings.TrimSpace(r.URL.Query().Get("error")) != "" {
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}
		if err != nil || strings.TrimSpace(txCookie.Value) == "" {
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}

		plainTx, err := crypto.Decrypt(txCookie.Value, oidcTxSecret(cfg))
		if err != nil {
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}
		var tx oidcTx
		if err := json.Unmarshal([]byte(plainTx), &tx); err != nil {
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}

		state := r.URL.Query().Get("state")
		if tx.State == "" || subtle.ConstantTimeCompare([]byte(state), []byte(tx.State)) != 1 {
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}

		code := strings.TrimSpace(r.URL.Query().Get("code"))
		if code == "" {
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}

		if prov == nil {
			http.Redirect(w, r, "/login?error=unconfigured", http.StatusFound)
			return
		}

		claims, err := prov.ExchangeAndVerify(r.Context(), code, tx.Verifier, tx.Nonce)
		if err != nil {
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}

		res, err := svc.CompleteOIDCLogin(r.Context(), claims, extractIP(r), r.UserAgent())
		if err != nil {
			if errors.Is(err, domain.ErrForbidden) {
				http.Redirect(w, r, "/login?error=denied", http.StatusFound)
				return
			}
			http.Redirect(w, r, "/login?error=failed", http.StatusFound)
			return
		}

		SetSessionCookie(w, res.RawSessionToken, cfg)
		http.Redirect(w, r, sanitizeNextPath(tx.Next), http.StatusFound)
	})

	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
		if p, ok := AuthenticateRequest(r, svc); ok {
			if !ValidateCSRF(r, p) {
				WriteError(w, domain.ErrForbidden)
				return
			}
			_ = svc.Logout(r.Context(), p.SessionID)
		}
		ClearSessionCookie(w, cfg)

		target := "/login"
		if prov != nil {
			postLogout := "/login"
			if base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"); base != "" {
				postLogout = base + "/login"
			}
			if endURL := prov.EndSessionURL(r.Context(), postLogout); endURL != "" {
				target = endURL
			}
		}
		http.Redirect(w, r, target, http.StatusFound)
	})
}

func clearOIDCTxCookie(w http.ResponseWriter, cfg config.Config) {
	http.SetCookie(w, &http.Cookie{
		Name:     oidcTxCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   cfg.CookieSecure,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
	})
}

func oidcTxSecret(cfg config.Config) string {
	if strings.TrimSpace(cfg.AppSecret) != "" {
		derived, err := crypto.DeriveHMACKey(cfg.AppSecret, "fathom-oidc-tx-v1")
		if err != nil {
			panic("derive OIDC tx secret: " + err.Error())
		}
		return hex.EncodeToString(derived)
	}
	// Generate a per-process random fallback when FATHOM_APP_SECRET is unset
	// so OIDC transaction cookies are never sealed with a static hardcoded key.
	ephemeralTxOnce.Do(func() {
		s, err := crypto.RandomHex(32)
		if err != nil {
			panic("crypto/rand failed generating ephemeral OIDC tx secret: " + err.Error())
		}
		ephemeralTxSecret = s
	})
	return ephemeralTxSecret
}

func sanitizeNextPath(next string) string {
	next = strings.TrimSpace(next)
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.Contains(next, "\\") {
		return "/websites"
	}
	for _, r := range next {
		if r < 0x20 || r == 0x7f {
			return "/websites"
		}
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return "/websites"
	}
	return next
}
