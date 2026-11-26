package jwt

import (
	"errors"
	"testing"
	"time"
)

func TestJWTSignAndVerify(t *testing.T) {
	const secret = "super-secret-key"

	tok, exp, err := Sign("admin", secret, time.Hour)
	if err != nil {
		t.Fatalf("Sign failed: %v", err)
	}
	if time.Until(exp) <= 50*time.Minute {
		t.Fatalf("unexpected expiry %v", exp)
	}

	claims, err := Verify(tok, secret)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if claims.Subject != "admin" {
		t.Fatalf("subject=%q, want admin", claims.Subject)
	}

	// Wrong secret
	if _, err := Verify(tok, "wrong-secret"); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}

	// Malformed token
	if _, err := Verify("not.a.jwt.token", secret); !errors.Is(err, ErrMalformedToken) {
		t.Fatalf("expected ErrMalformedToken, got %v", err)
	}

	// Expired token
	expiredTok, _, err := Sign("admin", secret, -2*time.Second)
	if err != nil {
		t.Fatalf("Sign expired failed: %v", err)
	}
	if _, err := Verify(expiredTok, secret); !errors.Is(err, ErrExpiredToken) {
		t.Fatalf("expected ErrExpiredToken, got %v", err)
	}
}
