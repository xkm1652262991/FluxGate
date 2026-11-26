// Package idgen provides RFC 9562 compliant monotonic UUIDv7 generation.
package idgen

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const maxSeq12Bit = 0x0fff

type v7State struct {
	mu      sync.Mutex
	lastMs  int64
	lastSeq uint16
}

var defaultGen = &v7State{}

// NewUUIDv7 generates a time-ordered RFC 9562 UUIDv7 string in canonical 8-4-4-4-12 lowercase hex.
// Within the same millisecond, a 12-bit monotonic sequence counter ensures lexicographical ordering.
func NewUUIDv7() string {
	var b [16]byte
	if _, err := rand.Read(b[8:]); err != nil {
		// Fallback only if OS entropy source unexpectedly fails.
		binary.BigEndian.PutUint64(b[8:], uint64(time.Now().UnixNano()))
	}

	defaultGen.mu.Lock()
	nowMs := time.Now().UnixMilli()
	if nowMs > defaultGen.lastMs {
		defaultGen.lastMs = nowMs
		defaultGen.lastSeq = 0
	} else {
		defaultGen.lastSeq++
		if defaultGen.lastSeq > maxSeq12Bit {
			defaultGen.lastMs++
			defaultGen.lastSeq = 0
		}
	}
	ms := uint64(defaultGen.lastMs)
	seq := defaultGen.lastSeq
	defaultGen.mu.Unlock()

	// 48-bit Unix millisecond timestamp.
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)

	// Version 7 (0111) + 12-bit monotonic sequence.
	b[6] = 0x70 | byte((seq>>8)&0x0f)
	b[7] = byte(seq & 0xff)

	// RFC 9562 variant (10xxxxxx).
	b[8] = (b[8] & 0x3f) | 0x80

	var dst [36]byte
	hex.Encode(dst[0:8], b[0:4])
	dst[8] = '-'
	hex.Encode(dst[9:13], b[4:6])
	dst[13] = '-'
	hex.Encode(dst[14:18], b[6:8])
	dst[18] = '-'
	hex.Encode(dst[19:23], b[8:10])
	dst[23] = '-'
	hex.Encode(dst[24:36], b[10:16])

	return string(dst[:])
}

// ExtractTimestampMs parses a canonical UUIDv7 string and returns its embedded Unix millisecond timestamp.
func ExtractTimestampMs(id string) (int64, error) {
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		return 0, fmt.Errorf("invalid UUID format: %q", id)
	}
	compact := strings.ReplaceAll(id, "-", "")
	raw, err := hex.DecodeString(compact)
	if err != nil || len(raw) != 16 {
		return 0, fmt.Errorf("invalid UUID hex: %q", id)
	}
	if (raw[6] >> 4) != 7 {
		return 0, errors.New("UUID is not version 7")
	}

	ts := (uint64(raw[0]) << 40) |
		(uint64(raw[1]) << 32) |
		(uint64(raw[2]) << 24) |
		(uint64(raw[3]) << 16) |
		(uint64(raw[4]) << 8) |
		uint64(raw[5])
	return int64(ts), nil
}
