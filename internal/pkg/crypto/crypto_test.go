package crypto

import (
	"bytes"
	"strings"
	"testing"
)

func TestGenerateAPIKeyAndHash(t *testing.T) {
	k1, p1, h1, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey failed: %v", err)
	}
	k2, _, h2, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey 2nd call failed: %v", err)
	}

	if !strings.HasPrefix(k1, "sk-fg-") || len(k1) != 46 {
		t.Fatalf("unexpected key format: %q (len=%d)", k1, len(k1))
	}
	if p1 != k1[:10] {
		t.Fatalf("unexpected prefix %q for key %q", p1, k1)
	}
	if len(h1) != 64 || h1 != HashAPIKey(k1) {
		t.Fatalf("hash mismatch: got %q, want %q", h1, HashAPIKey(k1))
	}
	if k1 == k2 || h1 == h2 {
		t.Fatal("expected distinct API keys across calls")
	}
}

func TestAESGCMRoundTripAndTamperDetection(t *testing.T) {
	key, err := ParseAESKeyHex("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("ParseAESKeyHex failed: %v", err)
	}

	secret := "sk-upstream-super-secret-token-value"
	ct1, err := EncryptAESGCM(secret, key)
	if err != nil {
		t.Fatalf("EncryptAESGCM failed: %v", err)
	}
	ct2, err := EncryptAESGCM(secret, key)
	if err != nil {
		t.Fatalf("EncryptAESGCM 2nd call failed: %v", err)
	}
	if ct1 == ct2 {
		t.Fatal("expected distinct ciphertexts due to random nonces")
	}

	got, err := DecryptAESGCM(ct1, key)
	if err != nil {
		t.Fatalf("DecryptAESGCM failed: %v", err)
	}
	if got != secret {
		t.Fatalf("decrypted mismatch: got %q, want %q", got, secret)
	}

	// Tamper with ciphertext
	tampered := []byte(ct1)
	if tampered[len(tampered)-2] == 'A' {
		tampered[len(tampered)-2] = 'B'
	} else {
		tampered[len(tampered)-2] = 'A'
	}
	if _, err := DecryptAESGCM(string(tampered), key); err == nil {
		t.Fatal("expected decryption failure on tampered ciphertext")
	}

	// Reject wrong key lengths
	if _, err := EncryptAESGCM(secret, bytes.Repeat([]byte{1}, 16)); err == nil {
		t.Fatal("expected error for non-32-byte key")
	}
}
