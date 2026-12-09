// Package ingest implements Fathom's bot-first high-throughput analytics ingestion engine
// and the /api/send and /api/batch HTTP collection endpoints.
package ingest

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/crueber/fathom/internal/crypto"
)

const (
	cacheTokenType     = "cache"
	cacheTokenAudience = "fathom-collect"
	cacheTokenTTL      = 24 * time.Hour
)

var (
	// ErrInvalidCacheToken indicates a malformed, tampered, expired, or wrong-type x-fathom-cache JWT.
	ErrInvalidCacheToken = errors.New("invalid cache token")

	fallbackSecretOnce sync.Once
	fallbackSecretSeed []byte
)

// CacheClaims holds the payload of Fathom's x-fathom-cache HS256 JWT.
type CacheClaims struct {
	WebsiteID     string `json:"websiteId"`
	SessionID     string `json:"sessionId"`
	VisitID       string `json:"visitId"`
	IAT           int64  `json:"iat"`
	Exp           int64  `json:"exp,omitempty"`
	Aud           string `json:"aud,omitempty"`
	UAHash        string `json:"uaHash,omitempty"`
	IPPrefix      string `json:"ipPrefix,omitempty"`
	SessionLinkID string `json:"sessionLinkId,omitempty"`
	Type          string `json:"type"`
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ,omitempty"`
}

var hs256HeaderB64 = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

func processFallbackSecret() []byte {
	fallbackSecretOnce.Do(func() {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			// Fallback to deterministic non-empty seed only if OS CSPRNG fails.
			buf = []byte("fathom-ephemeral-fallback-seed")
		}
		fallbackSecretSeed = buf
	})
	return fallbackSecretSeed
}

// deriveSecretMaterial returns the SHA-512 digest bytes and lowercase hex string
// derived from appSecret, or from a per-process random fallback if appSecret is empty.
func deriveSecretMaterial(appSecret string) (key []byte, hexDigest string) {
	var seed []byte
	if trimmed := strings.TrimSpace(appSecret); trimmed != "" {
		seed = []byte(trimmed)
	} else {
		seed = processFallbackSecret()
	}
	sum := sha512.Sum512(seed)
	key = make([]byte, len(sum))
	copy(key, sum[:])
	return key, hex.EncodeToString(sum[:])
}

// DeriveSecretKey derives the 64-byte HMAC key as sha512(appSecret), falling back
// to a per-process random secret when appSecret is empty.
func DeriveSecretKey(appSecret string) []byte {
	key, _ := deriveSecretMaterial(appSecret)
	return key
}

// DeriveSecretHex derives the lowercase hex sha512(appSecret) string, falling back
// to a per-process random secret when appSecret is empty.
func DeriveSecretHex(appSecret string) string {
	_, hexDigest := deriveSecretMaterial(appSecret)
	return hexDigest
}

// DeriveCacheHMACKey derives an HKDF-SHA256 HMAC key for x-fathom-cache JWTs
// using purpose "fathom-cache-v1" when appSecret is configured, or an ephemeral
// per-process CSPRNG key in unit tests without AppSecret.
func DeriveCacheHMACKey(appSecret string) []byte {
	seed := strings.TrimSpace(appSecret)
	if seed == "" {
		seed = hex.EncodeToString(processFallbackSecret())
	}
	if key, err := crypto.DeriveHMACKey(seed, "fathom-cache-v1"); err == nil {
		return key
	}
	return processFallbackSecret()
}

func computeUAHash(ua string) string {
	trimmed := strings.TrimSpace(ua)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:16])
}

func computeIPPrefix(ip string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	bits := 24
	if addr.Is6() {
		bits = 48
	}
	p, err := addr.Prefix(bits)
	if err != nil {
		return ""
	}
	return p.String()
}

func validateCacheBinding(claims CacheClaims, ip, ua string) bool {
	if claims.UAHash != "" && computeUAHash(ua) != claims.UAHash {
		return false
	}
	if claims.IPPrefix != "" && computeIPPrefix(ip) != claims.IPPrefix {
		return false
	}
	return true
}

// SignCacheToken signs claims as a compact HS256 JWT using pure stdlib crypto.
func SignCacheToken(claims CacheClaims, key []byte) (string, error) {
	if len(key) == 0 {
		return "", errors.New("signing key must not be empty")
	}
	if claims.Type == "" {
		claims.Type = cacheTokenType
	}
	if claims.Aud == "" {
		claims.Aud = cacheTokenAudience
	}
	if claims.Exp == 0 {
		base := claims.IAT
		if base <= 0 {
			base = time.Now().UTC().Unix()
			claims.IAT = base
		}
		claims.Exp = base + int64(cacheTokenTTL.Seconds())
	}
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(payloadJSON)
	signingInput := hs256HeaderB64 + "." + payloadB64

	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(signingInput))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sigB64, nil
}

// VerifyCacheToken verifies an HS256 x-fathom-cache JWT and validates type, audience, and expiry.
func VerifyCacheToken(token string, key []byte) (CacheClaims, error) {
	return verifyCacheTokenAt(token, key, time.Now().UTC())
}

func verifyCacheTokenAt(token string, key []byte, now time.Time) (CacheClaims, error) {
	if token == "" || len(key) == 0 {
		return CacheClaims{}, ErrInvalidCacheToken
	}

	dot1 := strings.IndexByte(token, '.')
	if dot1 <= 0 {
		return CacheClaims{}, ErrInvalidCacheToken
	}
	rest := token[dot1+1:]
	dot2 := strings.IndexByte(rest, '.')
	if dot2 <= 0 {
		return CacheClaims{}, ErrInvalidCacheToken
	}
	headerB64 := token[:dot1]
	payloadB64 := rest[:dot2]
	sigB64 := rest[dot2+1:]
	if sigB64 == "" || strings.IndexByte(sigB64, '.') >= 0 {
		return CacheClaims{}, ErrInvalidCacheToken
	}

	headerRaw, err := base64.RawURLEncoding.DecodeString(headerB64)
	if err != nil {
		return CacheClaims{}, ErrInvalidCacheToken
	}
	var hdr jwtHeader
	if err := json.Unmarshal(headerRaw, &hdr); err != nil {
		return CacheClaims{}, ErrInvalidCacheToken
	}
	if hdr.Alg != "HS256" {
		return CacheClaims{}, ErrInvalidCacheToken
	}

	sigRaw, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return CacheClaims{}, ErrInvalidCacheToken
	}

	signingInput := token[:dot1+1+dot2]
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(signingInput))
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(sigRaw, expectedSig) {
		return CacheClaims{}, ErrInvalidCacheToken
	}

	payloadRaw, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return CacheClaims{}, ErrInvalidCacheToken
	}
	var claims CacheClaims
	if err := json.Unmarshal(payloadRaw, &claims); err != nil {
		return CacheClaims{}, ErrInvalidCacheToken
	}
	if claims.Type != cacheTokenType ||
		claims.Aud != cacheTokenAudience ||
		claims.WebsiteID == "" ||
		claims.SessionID == "" ||
		claims.VisitID == "" ||
		claims.Exp <= 0 ||
		now.UTC().Unix() >= claims.Exp {
		return CacheClaims{}, ErrInvalidCacheToken
	}
	return claims, nil
}
