// Package crypto provides stdlib cryptographic helpers: SHA-256 digests,
// HKDF key derivation, PKCE S256 generation, AES-256-GCM encryption for stored OIDC secrets, and API key generation.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
)

const hkdfSalt = "fathom-hkdf-v1"

// SHA256Hex returns the lowercase hex SHA-256 digest of s.
func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return fmt.Sprintf("%x", sum[:])
}

// RandomHex returns n random bytes hex-encoded (2*n characters).
func RandomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return fmt.Sprintf("%x", buf), nil
}

// GeneratePKCE generates an RFC 7636 PKCE verifier and S256 code challenge.
func GeneratePKCE() (verifier string, challenge string, err error) {
	buf := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", "", fmt.Errorf("generate pkce verifier: %w", err)
	}
	verifier = base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// GenerateAPIKey creates a personal API key with prefix "fathom_" + 32 hex chars.
func GenerateAPIKey() (raw string, prefix string, hash string, err error) {
	secret, err := RandomHex(16)
	if err != nil {
		return "", "", "", err
	}
	raw = "fathom_" + secret
	prefix = raw[:15]
	hash = SHA256Hex(raw)
	return raw, prefix, hash, nil
}

// GenerateAccessCode creates an uppercase team invite code.
func GenerateAccessCode() (string, error) {
	h, err := RandomHex(8)
	if err != nil {
		return "", err
	}
	return strings.ToUpper(h), nil
}

// DeriveAESKey derives a 32-byte AES-256-GCM key from secret via HKDF-SHA256.
func DeriveAESKey(secret string) ([]byte, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, errors.New("encryption key material must not be empty")
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), []byte(hkdfSalt), "fathom-aes-gcm-v1", 32)
	if err != nil {
		return nil, fmt.Errorf("derive aes key: %w", err)
	}
	return key, nil
}

// DeriveHMACKey derives a purpose-separated 32-byte HMAC key from secret via HKDF-SHA256.
func DeriveHMACKey(secret, purpose string) ([]byte, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, errors.New("HMAC key material must not be empty")
	}
	if strings.TrimSpace(purpose) == "" {
		return nil, errors.New("HMAC purpose must not be empty")
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), []byte(hkdfSalt), "fathom-hmac-v1:"+purpose, 32)
	if err != nil {
		return nil, fmt.Errorf("derive hmac key: %w", err)
	}
	return key, nil
}

func deriveLegacyAESKey(keyMaterial string) []byte {
	sum := sha256.Sum256([]byte("fathom-enc-v1:" + keyMaterial))
	return sum[:]
}

// Encrypt encrypts plaintext using AES-256-GCM with an HKDF-derived key from keyMaterial.
func Encrypt(plaintext, keyMaterial string) (string, error) {
	key, err := DeriveAESKey(keyMaterial)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("new cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("new gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt decrypts a base64 AES-256-GCM payload produced by Encrypt,
// trying HKDF-derived keys first and transparently falling back to legacy SHA-256 keys.
func Decrypt(ciphertext, keyMaterial string) (string, error) {
	if strings.TrimSpace(keyMaterial) == "" {
		return "", errors.New("encryption key material must not be empty")
	}
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return "", fmt.Errorf("decode ciphertext: %w", err)
	}

	hkdfKey, err := DeriveAESKey(keyMaterial)
	if err != nil {
		return "", err
	}
	if plain, err := decryptWithKey(raw, hkdfKey); err == nil {
		return plain, nil
	}
	return decryptWithKey(raw, deriveLegacyAESKey(keyMaterial))
}

// DecryptWithRotation attempts decryption with currentSecret, falling back to
// previousSecret when non-empty to support zero-downtime secret rotation.
func DecryptWithRotation(ciphertext, currentSecret, previousSecret string) (string, error) {
	if strings.TrimSpace(currentSecret) == "" {
		return "", errors.New("encryption key material must not be empty")
	}
	plain, err := Decrypt(ciphertext, currentSecret)
	if err == nil {
		return plain, nil
	}
	if strings.TrimSpace(previousSecret) != "" {
		if prevPlain, prevErr := Decrypt(ciphertext, previousSecret); prevErr == nil {
			return prevPlain, nil
		}
	}
	return "", err
}

func decryptWithKey(raw, key []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("new cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("new gcm: %w", err)
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("ciphertext too short")
	}
	nonce := raw[:gcm.NonceSize()]
	data := raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, data, nil)
	if err != nil {
		return "", fmt.Errorf("decrypt: %w", err)
	}
	return string(plain), nil
}
