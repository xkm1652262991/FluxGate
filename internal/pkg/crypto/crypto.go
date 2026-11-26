// Package crypto provides API key generation, SHA-256 hashing, and AES-256-GCM credential encryption.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

const (
	apiKeyPrefixHeader = "sk-fg-"
	apiKeyRandLen      = 40
	apiKeyDisplayPref  = 10
	alphanumericChars  = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

// GenerateAPIKey creates a random client API key (sk-fg-<40 alnum chars>),
// a displayable masked prefix, and its deterministic SHA-256 hex digest.
func GenerateAPIKey() (rawKey, prefix, keyHash string, err error) {
	buf := make([]byte, apiKeyRandLen)
	const maxValid = 248 // 62 * 4: rejection sampling avoids modulo bias.
	var sample [1]byte

	for i := 0; i < apiKeyRandLen; {
		if _, err = io.ReadFull(rand.Reader, sample[:]); err != nil {
			return "", "", "", fmt.Errorf("read random entropy: %w", err)
		}
		if sample[0] >= maxValid {
			continue
		}
		buf[i] = alphanumericChars[sample[0]%byte(len(alphanumericChars))]
		i++
	}

	rawKey = apiKeyPrefixHeader + string(buf)
	prefix = rawKey[:apiKeyDisplayPref]
	keyHash = HashAPIKey(rawKey)
	return rawKey, prefix, keyHash, nil
}

// HashAPIKey computes the lowercase hex SHA-256 digest of a raw API key.
func HashAPIKey(rawKey string) string {
	sum := sha256.Sum256([]byte(rawKey))
	return hex.EncodeToString(sum[:])
}

// ParseAESKeyHex decodes a 64-character hex string into a 32-byte AES-256 key.
func ParseAESKeyHex(hexKey string) ([]byte, error) {
	key, err := hex.DecodeString(hexKey)
	if err != nil {
		return nil, fmt.Errorf("decode AES key hex: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("AES-256 key must be 32 bytes, got %d", len(key))
	}
	return key, nil
}

// EncryptAESGCM encrypts plaintext using AES-256-GCM with a fresh random 12-byte nonce
// and encodes nonce||ciphertext as standard base64.
func EncryptAESGCM(plaintext string, key32 []byte) (string, error) {
	if len(key32) != 32 {
		return "", errors.New("AES-256-GCM requires a 32-byte key")
	}
	block, err := aes.NewCipher(key32)
	if err != nil {
		return "", fmt.Errorf("create AES cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("create GCM: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}

	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptAESGCM decodes base64(nonce||ciphertext) and authenticates/decrypts with AES-256-GCM.
func DecryptAESGCM(cipherBase64 string, key32 []byte) (string, error) {
	if len(key32) != 32 {
		return "", errors.New("AES-256-GCM requires a 32-byte key")
	}
	raw, err := base64.StdEncoding.DecodeString(cipherBase64)
	if err != nil {
		return "", fmt.Errorf("decode base64 ciphertext: %w", err)
	}
	block, err := aes.NewCipher(key32)
	if err != nil {
		return "", fmt.Errorf("create AES cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("create GCM: %w", err)
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("ciphertext shorter than nonce")
	}

	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("decrypt AES-GCM: %w", err)
	}
	return string(plaintext), nil
}
