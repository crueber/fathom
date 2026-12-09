package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"strings"
	"testing"
)

func TestEncryptDecryptRoundTrip(t *testing.T) {
	secretKey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	plain := "oidc-client-secret-value"

	enc, err := Encrypt(plain, secretKey)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if enc == plain {
		t.Fatal("ciphertext must not equal plaintext")
	}

	dec, err := Decrypt(enc, secretKey)
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	if dec != plain {
		t.Fatalf("expected %q, got %q", plain, dec)
	}

	if _, err := Decrypt(enc, "wrong-key"); err == nil {
		t.Fatal("expected decryption failure with wrong key")
	}
}

func TestGeneratePKCEAndAPIKey(t *testing.T) {
	verifier, challenge, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE failed: %v", err)
	}
	sum := sha256.Sum256([]byte(verifier))
	expected := base64.RawURLEncoding.EncodeToString(sum[:])
	if challenge != expected {
		t.Fatalf("PKCE challenge mismatch: got %q, want %q", challenge, expected)
	}

	raw, prefix, hash, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey failed: %v", err)
	}
	if !strings.HasPrefix(raw, "fathom_") || !strings.HasPrefix(raw, prefix) {
		t.Fatalf("unexpected API key format: raw=%q prefix=%q", raw, prefix)
	}
	if hash != SHA256Hex(raw) {
		t.Fatal("API key hash mismatch")
	}
}

func TestHKDFKeySeparationAndEmptyRejection(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	aesKey, err := DeriveAESKey(secret)
	if err != nil {
		t.Fatalf("DeriveAESKey failed: %v", err)
	}
	if len(aesKey) != 32 {
		t.Fatalf("expected 32-byte AES key, got %d", len(aesKey))
	}

	hmacSess, err := DeriveHMACKey(secret, "session")
	if err != nil {
		t.Fatalf("DeriveHMACKey(session) failed: %v", err)
	}
	hmacSameNameAsAES, err := DeriveHMACKey(secret, "fathom-aes-gcm-v1")
	if err != nil {
		t.Fatalf("DeriveHMACKey(fathom-aes-gcm-v1) failed: %v", err)
	}
	hmacCache, err := DeriveHMACKey(secret, "cache")
	if err != nil {
		t.Fatalf("DeriveHMACKey(cache) failed: %v", err)
	}

	if bytes.Equal(aesKey, hmacSess) || bytes.Equal(aesKey, hmacSameNameAsAES) || bytes.Equal(hmacSess, hmacCache) {
		t.Fatal("HKDF keys must be strictly domain-separated across purposes")
	}

	for _, empty := range []string{"", "   "} {
		if _, err := DeriveAESKey(empty); err == nil {
			t.Fatalf("expected DeriveAESKey error for empty secret %q", empty)
		}
		if _, err := DeriveHMACKey(empty, "session"); err == nil {
			t.Fatalf("expected DeriveHMACKey error for empty secret %q", empty)
		}
		if _, err := Encrypt("plain", empty); err == nil {
			t.Fatalf("expected Encrypt error for empty secret %q", empty)
		}
		if _, err := Decrypt("Zm9v", empty); err == nil {
			t.Fatalf("expected Decrypt error for empty secret %q", empty)
		}
		if _, err := DecryptWithRotation("Zm9v", empty, secret); err == nil {
			t.Fatalf("expected DecryptWithRotation error for empty currentSecret %q", empty)
		}
	}
	if _, err := DeriveHMACKey(secret, ""); err == nil {
		t.Fatal("expected DeriveHMACKey error for empty purpose")
	}
}

func TestDecryptLegacySHA256AndRotationFallback(t *testing.T) {
	oldSecret := "old-0123456789abcdef0123456789abcdef0123456789abcdef0123456789ab"
	newSecret := "new-fedcba9876543210fedcba9876543210fedcba9876543210fedcba98765432"
	plain := "legacy-oidc-client-secret"

	// Encrypt using the pre-HKDF legacy SHA-256 key derivation.
	block, err := aes.NewCipher(deriveLegacyAESKey(oldSecret))
	if err != nil {
		t.Fatalf("aes.NewCipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("cipher.NewGCM: %v", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		t.Fatalf("rand nonce: %v", err)
	}
	legacyCiphertext := base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plain), nil))

	// Decrypt transparently falls back to legacy SHA-256 key derivation.
	got, err := Decrypt(legacyCiphertext, oldSecret)
	if err != nil {
		t.Fatalf("Decrypt legacy ciphertext failed: %v", err)
	}
	if got != plain {
		t.Fatalf("got %q, want %q", got, plain)
	}

	// DecryptWithRotation succeeds for both new HKDF ciphertexts and rotated/legacy ciphertexts.
	newCiphertext, err := Encrypt("current-secret-value", newSecret)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if got, err := DecryptWithRotation(newCiphertext, newSecret, oldSecret); err != nil || got != "current-secret-value" {
		t.Fatalf("DecryptWithRotation current failed: got=%q err=%v", got, err)
	}
	if got, err := DecryptWithRotation(legacyCiphertext, newSecret, oldSecret); err != nil || got != plain {
		t.Fatalf("DecryptWithRotation legacy previous failed: got=%q err=%v", got, err)
	}
	if _, err := DecryptWithRotation(legacyCiphertext, newSecret, ""); err == nil {
		t.Fatal("expected DecryptWithRotation failure when previousSecret is empty")
	}
}
