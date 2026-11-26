package idgen

import (
	"sync"
	"testing"
	"time"
)

func TestNewUUIDv7_FormatAndTimestamp(t *testing.T) {
	before := time.Now().UnixMilli()
	id := NewUUIDv7()
	after := time.Now().UnixMilli()

	if len(id) != 36 {
		t.Fatalf("expected length 36, got %d (%q)", len(id), id)
	}
	if id[14] != '7' {
		t.Fatalf("expected version nibble '7' at index 14, got %c in %q", id[14], id)
	}
	switch id[19] {
	case '8', '9', 'a', 'b':
	default:
		t.Fatalf("expected RFC 9562 variant nibble at index 19, got %c in %q", id[19], id)
	}

	ts, err := ExtractTimestampMs(id)
	if err != nil {
		t.Fatalf("ExtractTimestampMs unexpected error: %v", err)
	}
	if ts < before || ts > after+5 {
		t.Fatalf("extracted timestamp %d outside expected [%d, %d]", ts, before, after)
	}
}

func TestNewUUIDv7_StrictMonotonicOrderSingleThread(t *testing.T) {
	const n = 5000
	prev := NewUUIDv7()
	for i := 0; i < n; i++ {
		cur := NewUUIDv7()
		if cur <= prev {
			t.Fatalf("non-monotonic UUIDv7 at step %d: prev=%s cur=%s", i, prev, cur)
		}
		prev = cur
	}
}

func TestNewUUIDv7_ConcurrentMonotonicAndUnique(t *testing.T) {
	const goroutines = 50
	const perGoroutine = 200
	total := goroutines * perGoroutine

	results := make(chan string, total)
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for g := 0; g < goroutines; g++ {
		go func() {
			defer wg.Done()
			prev := ""
			for i := 0; i < perGoroutine; i++ {
				id := NewUUIDv7()
				if prev != "" && id <= prev {
					t.Errorf("per-goroutine UUIDv7 decreased: prev=%s cur=%s", prev, id)
				}
				prev = id
				results <- id
			}
		}()
	}

	wg.Wait()
	close(results)

	seen := make(map[string]struct{}, total)
	for id := range results {
		if _, exists := seen[id]; exists {
			t.Fatalf("duplicate UUIDv7 generated: %s", id)
		}
		seen[id] = struct{}{}
		if _, err := ExtractTimestampMs(id); err != nil {
			t.Fatalf("invalid generated UUIDv7 %s: %v", id, err)
		}
	}
	if len(seen) != total {
		t.Fatalf("expected %d unique IDs, got %d", total, len(seen))
	}
}
