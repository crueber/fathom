package oidc

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	fCrypto "github.com/crueber/fathom/internal/crypto"
)

func signTestJWT(t *testing.T, priv *rsa.PrivateKey, kid string, payload map[string]any) string {
	t.Helper()
	header := map[string]any{"alg": "RS256", "typ": "JWT", "kid": kid}
	hBytes, _ := json.Marshal(header)
	pBytes, _ := json.Marshal(payload)
	signingInput := base64.RawURLEncoding.EncodeToString(hBytes) + "." + base64.RawURLEncoding.EncodeToString(pBytes)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestCoreOSProviderDiscoveryPKCEAndClaims(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	const kid = "test-key-1"

	var serverURL string
	var capturedChallenge, capturedVerifier, capturedNonce string

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 serverURL,
			"authorization_endpoint": serverURL + "/authorize",
			"token_endpoint":         serverURL + "/token",
			"jwks_uri":               serverURL + "/jwks",
			"end_session_endpoint":   serverURL + "/logout",
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA",
				"alg": "RS256",
				"use": "sig",
				"kid": kid,
				"n":   base64.RawURLEncoding.EncodeToString(priv.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.E)).Bytes()),
			}},
		})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		capturedVerifier = r.FormValue("code_verifier")
		now := time.Now().UTC()
		idTok := signTestJWT(t, priv, kid, map[string]any{
			"iss":                serverURL,
			"sub":                "passage-user-42",
			"aud":                "fathom-client",
			"iat":                now.Unix(),
			"exp":                now.Add(10 * time.Minute).Unix(),
			"nonce":              capturedNonce,
			"preferred_username": "alice",
			"email":              "alice@example.com",
			"name":               "Alice Admin",
			"groups":             []string{"fathom-admins", "fathom-team-ops"},
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "mock-access-token",
			"token_type":   "Bearer",
			"expires_in":   600,
			"id_token":     idTok,
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	serverURL = srv.URL

	prov := NewCoreOSProvider(func(context.Context) (ClientConfig, error) {
		return ClientConfig{
			Issuer:        serverURL,
			ClientID:      "fathom-client",
			ClientSecret:  "fathom-secret",
			RedirectURL:   "http://localhost:8080/auth/oidc/callback",
			Scopes:        []string{"openid", "profile", "email", "groups"},
			EmailClaim:    "email",
			NameClaim:     "name",
			UsernameClaim: "preferred_username",
			GroupsClaim:   "groups",
		}, nil
	}, srv.Client())

	verifier, challenge, err := fCrypto.GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE failed: %v", err)
	}
	capturedChallenge = challenge
	capturedNonce = "nonce-123"

	ctx := context.Background()
	authURL, err := prov.AuthCodeURL(ctx, "state-abc", capturedNonce, capturedChallenge)
	if err != nil {
		t.Fatalf("AuthCodeURL failed: %v", err)
	}
	parsed, _ := url.Parse(authURL)
	if parsed.Query().Get("code_challenge") != challenge || parsed.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("missing PKCE query params in %q", authURL)
	}

	claims, err := prov.ExchangeAndVerify(ctx, "auth-code-1", verifier, capturedNonce)
	if err != nil {
		t.Fatalf("ExchangeAndVerify failed: %v", err)
	}
	if capturedVerifier != verifier {
		t.Fatalf("expected verifier %q sent to token endpoint, got %q", verifier, capturedVerifier)
	}
	if claims.Subject != "passage-user-42" || claims.Username != "alice" || claims.Email != "alice@example.com" {
		t.Fatalf("unexpected identity claims: %+v", claims)
	}
	if !slices.Contains(claims.Groups, "fathom-admins") || !slices.Contains(claims.Groups, "fathom-team-ops") {
		t.Fatalf("unexpected groups claims: %+v", claims.Groups)
	}

	endURL := prov.EndSessionURL(ctx, "http://localhost:8080/login")
	if endURL == "" {
		t.Fatal("expected end_session_endpoint URL")
	}

	// Empty expectedNonce must fail closed.
	if _, err := prov.ExchangeAndVerify(ctx, "auth-code-1", verifier, ""); err == nil {
		t.Fatal("expected error when expectedNonce is empty")
	}
}

func TestValidateIssuerURLAndSSRFGuards(t *testing.T) {
	// Valid URLs
	if got, err := ValidateIssuerURL("https://id.example.com/", true); err != nil || got != "https://id.example.com" {
		t.Fatalf("unexpected result for valid https: got=%q err=%v", got, err)
	}
	for _, homelabURL := range []string{
		"http://127.0.0.1:8080",
		"http://localhost:8080/auth",
		"http://passage.lan:9000",
		"http://192.168.1.50:8080",
	} {
		if _, err := ValidateIssuerURL(homelabURL, false); err != nil {
			t.Fatalf("expected %q allowed when blockPrivateIPs=false, got %v", homelabURL, err)
		}
	}

	// Always rejected (userinfo, metadata/link-local, non-http/https, IPv4-mapped metadata)
	alwaysRejected := []string{
		"",
		"https://user:pass@id.example.com",
		"https://user@id.example.com",
		"ftp://id.example.com",
		"http://169.254.169.254/latest/meta-data",
		"https://169.254.169.254",
		"https://[fe80::1]",
		"https://[::ffff:169.254.169.254]",
		"http://0.0.0.0:8080",
	}
	for _, raw := range alwaysRejected {
		for _, block := range []bool{false, true} {
			if _, err := ValidateIssuerURL(raw, block); err == nil {
				t.Fatalf("expected %q rejected (blockPrivateIPs=%v)", raw, block)
			}
		}
	}

	// Rejected when blockPrivateIPs=true
	privateBlocked := []string{
		"http://id.example.com",
		"http://127.0.0.1:8080",
		"https://127.0.0.1:8080",
		"https://10.0.0.5",
		"https://192.168.1.10",
		"https://172.16.0.1",
		"https://[::1]:8443",
	}
	for _, raw := range privateBlocked {
		if _, err := ValidateIssuerURL(raw, true); err == nil {
			t.Fatalf("expected %q rejected when blockPrivateIPs=true", raw)
		}
	}

	// Cross-host redirect is blocked by CoreOSProvider's safe HTTP client.
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/.well-known/openid-configuration", http.StatusFound)
	}))
	defer redirSrv.Close()

	redirProv := NewCoreOSProvider(func(context.Context) (ClientConfig, error) {
		return ClientConfig{
			Issuer:          redirSrv.URL,
			ClientID:        "cid",
			BlockPrivateIPs: false,
		}, nil
	}, redirSrv.Client())
	if _, err := redirProv.AuthCodeURL(context.Background(), "st", "nc", "ch"); err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("expected cross-host redirect error, got %v", err)
	}

	// DialContext blocks loopback when BlockPrivateIPs=true (tested even if URL uses localhost hostname).
	localhostURL := strings.Replace(redirSrv.URL, "127.0.0.1", "localhost", 1)
	_ = localhostURL
	// Direct safeClient DialContext check against 127.0.0.1 with blockPrivateIPs=true.
	strictClient := newSafeHTTPClient(nil, true)
	if _, err := strictClient.Get(redirSrv.URL); err == nil {
		t.Fatal("expected strict safe HTTP client to block dialing 127.0.0.1")
	}
}

func TestCoreOSProviderConcurrentRace(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	const kid = "race-key"
	var serverURL string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 serverURL,
			"authorization_endpoint": serverURL + "/authorize",
			"token_endpoint":         serverURL + "/token",
			"jwks_uri":               serverURL + "/jwks",
			"userinfo_endpoint":      serverURL + "/userinfo",
			"end_session_endpoint":   serverURL + "/logout",
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA", "alg": "RS256", "use": "sig", "kid": kid,
				"n": base64.RawURLEncoding.EncodeToString(priv.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.E)).Bytes()),
			}},
		})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		now := time.Now().UTC()
		idTok := signTestJWT(t, priv, kid, map[string]any{
			"iss": serverURL, "sub": "race-user", "aud": "race-client",
			"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
			"nonce": "nonce-race", "email": "race@example.com",
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "tok", "token_type": "Bearer", "expires_in": 300, "id_token": idTok,
		})
	})
	mux.HandleFunc("GET /userinfo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"groups": []string{"fathom-users"}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	serverURL = srv.URL

	var mu sync.Mutex
	var toggle int
	prov := NewCoreOSProvider(func(context.Context) (ClientConfig, error) {
		mu.Lock()
		toggle++
		secret := "s-a"
		if toggle%2 == 0 {
			secret = "s-b"
		}
		mu.Unlock()
		return ClientConfig{
			Issuer: serverURL, ClientID: "race-client", ClientSecret: secret,
			RedirectURL: "http://localhost:8080/auth/oidc/callback",
		}, nil
	}, srv.Client())

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := context.Background()
			_, _ = prov.AuthCodeURL(ctx, "st", "nonce-race", "ch")
			_, _ = prov.ExchangeAndVerify(ctx, "code", "ver", "nonce-race")
			_ = prov.EndSessionURL(ctx, "http://localhost:8080/login")
		}()
	}
	wg.Wait()
}
