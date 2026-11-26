package billing

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/xukunming/fluxgate/internal/domain"
)

const walFileName = "usage_wal.jsonl"

// WAL provides a crash-safe local disk JSONL Write-Ahead Log for usage billing events
// when Kafka or internal memory queues are temporarily saturated or unreachable.
type WAL struct {
	mu  sync.Mutex
	dir string
}

// NewWAL initializes a disk WAL directory.
func NewWAL(dir string) (*WAL, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "./data/wal"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create wal dir %q: %w", dir, err)
	}
	return &WAL{dir: dir}, nil
}

func (w *WAL) activePath() string {
	return filepath.Join(w.dir, walFileName)
}

// Append writes a single event as a newline-delimited JSON record and fsyncs to disk.
func (w *WAL) Append(ev *domain.UsageSettledEvent) error {
	if ev == nil {
		return nil
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal wal event: %w", err)
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	f, err := os.OpenFile(w.activePath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open wal file: %w", err)
	}
	_, writeErr := f.Write(append(b, '\n'))
	syncErr := f.Sync()
	closeErr := f.Close()

	if writeErr != nil {
		return writeErr
	}
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

// PendingCount returns the approximate number of queued events across active and replay WAL files.
func (w *WAL) PendingCount() (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	paths, err := w.listWALFilesLocked()
	if err != nil {
		return 0, err
	}
	total := 0
	for _, p := range paths {
		evs, err := readEventsFile(p)
		if err != nil {
			return total, err
		}
		total += len(evs)
	}
	return total, nil
}

// Drain atomically rotates the active WAL file and passes batches to fn.
// If fn returns an error midway, unconsumed events are preserved safely back on disk.
func (w *WAL) Drain(batchSize int, fn func([]domain.UsageSettledEvent) error) (int, error) {
	if batchSize <= 0 {
		batchSize = 200
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	active := w.activePath()
	if info, err := os.Stat(active); err == nil && info.Size() > 0 {
		replayPath := filepath.Join(w.dir, fmt.Sprintf("usage_wal.replay.%d.jsonl", time.Now().UnixNano()))
		if err := os.Rename(active, replayPath); err != nil {
			return 0, fmt.Errorf("rotate wal file: %w", err)
		}
	}

	replayFiles, err := filepath.Glob(filepath.Join(w.dir, "usage_wal.replay.*.jsonl"))
	if err != nil {
		return 0, err
	}
	sort.Strings(replayFiles)

	drained := 0
	for _, rp := range replayFiles {
		events, err := readEventsFile(rp)
		if err != nil {
			return drained, err
		}
		if len(events) == 0 {
			_ = os.Remove(rp)
			continue
		}

		for i := 0; i < len(events); i += batchSize {
			end := min(i+batchSize, len(events))
			chunk := events[i:end]
			if err := fn(chunk); err != nil {
				if rwErr := rewriteEventsFile(rp, events[i:]); rwErr != nil {
					return drained, fmt.Errorf("replay failed (%v) and rewrite failed (%v)", err, rwErr)
				}
				return drained, err
			}
			drained += len(chunk)
		}
		_ = os.Remove(rp)
	}

	return drained, nil
}

func (w *WAL) listWALFilesLocked() ([]string, error) {
	var paths []string
	replays, err := filepath.Glob(filepath.Join(w.dir, "usage_wal.replay.*.jsonl"))
	if err != nil {
		return nil, err
	}
	sort.Strings(replays)
	paths = append(paths, replays...)
	if _, err := os.Stat(w.activePath()); err == nil {
		paths = append(paths, w.activePath())
	}
	return paths, nil
}

func readEventsFile(path string) ([]domain.UsageSettledEvent, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var out []domain.UsageSettledEvent
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev domain.UsageSettledEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		out = append(out, ev)
	}
	return out, scanner.Err()
}

func rewriteEventsFile(path string, remaining []domain.UsageSettledEvent) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	for i := range remaining {
		b, err := json.Marshal(&remaining[i])
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
			return err
		}
		if _, err := f.Write(append(b, '\n')); err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
			return err
		}
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
