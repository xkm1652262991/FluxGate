package balancer

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// RouterConfig controls Peak-EWMA decay rates and 3-tier semantic circuit-breaker thresholds.
type RouterConfig struct {
	AlphaUp               float64
	AlphaDown             float64
	InitTTFTMs            float64
	InitTPOTMs            float64
	SlowTTFTMs            float64
	WindowBuckets         int
	BucketDuration        time.Duration
	MinSamples            int
	FailureRatioThreshold float64
	OpenDuration          time.Duration
	HalfOpenMaxProbes     int
	NowFn                 func() time.Time
}

// DefaultRouterConfig returns the production parameters defined in docs/tech-spec.md Section 6.
func DefaultRouterConfig() RouterConfig {
	return RouterConfig{
		AlphaUp:               0.5,
		AlphaDown:             0.2,
		InitTTFTMs:            150,
		InitTPOTMs:            15,
		SlowTTFTMs:            8000,
		WindowBuckets:         10,
		BucketDuration:        6 * time.Second,
		MinSamples:            10,
		FailureRatioThreshold: 0.40,
		OpenDuration:          30 * time.Second,
		HalfOpenMaxProbes:     3,
		NowFn:                 time.Now,
	}
}

type breakerTransition struct {
	Changed     bool
	State       string // closed | cooling_429 | open | hard_tripped
	Reason      string
	UntilUnixMs int64
}

type windowBucket struct {
	bucketIdx int64
	total     int
	bad       int
}

type channelState struct {
	mu       sync.Mutex
	cfg      RouterConfig
	inflight atomic.Int64

	ewmaTTFT float64
	ewmaTPOT float64

	breakerState      string // closed | cooling_429 | open | half_open | hard_tripped
	tripReason        string
	cooldownUntil     time.Time
	consecutive429    int
	openUntil         time.Time
	halfOpenAdmitted  int
	halfOpenSucceeded int

	buckets []windowBucket
}

func newChannelState(cfg RouterConfig) *channelState {
	nb := cfg.WindowBuckets
	if nb <= 0 {
		nb = 10
	}
	return &channelState{
		cfg:          cfg,
		ewmaTTFT:     cfg.InitTTFTMs,
		ewmaTPOT:     cfg.InitTPOTMs,
		breakerState: "closed",
		buckets:      make([]windowBucket, nb),
	}
}

func (s *channelState) cost(weight int) float64 {
	if weight <= 0 {
		weight = 100
	}
	s.mu.Lock()
	ttft := s.ewmaTTFT
	tpot := s.ewmaTPOT
	s.mu.Unlock()

	inf := s.inflight.Load()
	return (ttft + 20.0*tpot) * float64(1+inf) / float64(weight)
}

func (s *channelState) canAdmit(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.advanceTimersLocked(now)
	switch s.breakerState {
	case "closed":
		return true
	case "half_open":
		return s.halfOpenAdmitted < s.cfg.HalfOpenMaxProbes
	default:
		return false
	}
}

func (s *channelState) commitSelection(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.advanceTimersLocked(now)
	switch s.breakerState {
	case "closed":
		return true
	case "half_open":
		if s.halfOpenAdmitted < s.cfg.HalfOpenMaxProbes {
			s.halfOpenAdmitted++
			return true
		}
		return false
	default:
		return false
	}
}

func (s *channelState) advanceTimersLocked(now time.Time) {
	switch s.breakerState {
	case "cooling_429":
		if !now.Before(s.cooldownUntil) {
			s.breakerState = "closed"
			s.tripReason = ""
		}
	case "open":
		if !now.Before(s.openUntil) {
			s.breakerState = "half_open"
			s.halfOpenAdmitted = 0
			s.halfOpenSucceeded = 0
			s.tripReason = "L3 half-open probing"
		}
	}
}

func (s *channelState) reportSuccess(now time.Time, ttftMs, tpotMs float64) breakerTransition {
	s.mu.Lock()
	defer s.mu.Unlock()

	if ttftMs > 0 {
		alpha := s.cfg.AlphaDown
		if ttftMs > s.ewmaTTFT {
			alpha = s.cfg.AlphaUp
		}
		s.ewmaTTFT = alpha*ttftMs + (1.0-alpha)*s.ewmaTTFT
	}
	if tpotMs > 0 {
		alpha := s.cfg.AlphaDown
		if tpotMs > s.ewmaTPOT {
			alpha = s.cfg.AlphaUp
		}
		s.ewmaTPOT = alpha*tpotMs + (1.0-alpha)*s.ewmaTPOT
	}

	isSlow := s.cfg.SlowTTFTMs > 0 && ttftMs > s.cfg.SlowTTFTMs

	if s.breakerState == "half_open" {
		if isSlow {
			s.breakerState = "open"
			s.openUntil = now.Add(s.cfg.OpenDuration)
			s.tripReason = fmt.Sprintf("L3 probe slow TTFT (%.0fms)", ttftMs)
			return breakerTransition{
				Changed:     true,
				State:       "open",
				Reason:      s.tripReason,
				UntilUnixMs: s.openUntil.UnixMilli(),
			}
		}
		s.halfOpenSucceeded++
		if s.halfOpenSucceeded >= s.cfg.HalfOpenMaxProbes {
			s.breakerState = "closed"
			s.consecutive429 = 0
			s.halfOpenAdmitted = 0
			s.halfOpenSucceeded = 0
			s.tripReason = ""
			s.resetBucketsLocked()
			return breakerTransition{Changed: true, State: "closed"}
		}
		return breakerTransition{}
	}

	if s.breakerState == "hard_tripped" {
		return breakerTransition{}
	}

	s.consecutive429 = 0
	s.recordSampleLocked(now, isSlow)
	if isSlow {
		if s.maybeTripL3Locked(now, fmt.Sprintf("L3 slow TTFT (%.0fms)", ttftMs)) {
			return breakerTransition{
				Changed:     true,
				State:       "open",
				Reason:      s.tripReason,
				UntilUnixMs: s.openUntil.UnixMilli(),
			}
		}
	}
	return breakerTransition{}
}

func (s *channelState) reportFailure(now time.Time, statusCode, retryAfterSec int, slowTTFT bool) breakerTransition {
	s.mu.Lock()
	defer s.mu.Unlock()

	// L1: Immediate hard trip on invalid/exhausted credentials.
	if statusCode == 401 || statusCode == 402 {
		wasHard := s.breakerState == "hard_tripped"
		s.breakerState = "hard_tripped"
		s.tripReason = fmt.Sprintf("L1 hard trip: HTTP %d", statusCode)
		return breakerTransition{
			Changed: !wasHard,
			State:   "hard_tripped",
			Reason:  s.tripReason,
		}
	}
	if s.breakerState == "hard_tripped" {
		return breakerTransition{}
	}

	// L2: Rate-limit 429 cooldown isolation (does not pollute L3 5xx buckets).
	if statusCode == 429 {
		s.consecutive429++
		var cooldown time.Duration
		if retryAfterSec > 0 {
			sec := retryAfterSec
			if sec < 2 {
				sec = 2
			} else if sec > 120 {
				sec = 120
			}
			cooldown = time.Duration(sec) * time.Second
		} else {
			shift := min(5, max(0, s.consecutive429-1))
			sec := min(120, 5*(1<<shift))
			cooldown = time.Duration(sec) * time.Second
		}
		s.breakerState = "cooling_429"
		s.cooldownUntil = now.Add(cooldown)
		s.tripReason = fmt.Sprintf("L2 429 cooldown (%ds)", int(cooldown.Seconds()))
		return breakerTransition{
			Changed:     true,
			State:       "cooling_429",
			Reason:      s.tripReason,
			UntilUnixMs: s.cooldownUntil.UnixMilli(),
		}
	}

	// L3: 5xx / network errors / slow TTFT.
	if statusCode >= 500 || statusCode == 0 || slowTTFT {
		if s.breakerState == "half_open" {
			s.breakerState = "open"
			s.openUntil = now.Add(s.cfg.OpenDuration)
			s.tripReason = fmt.Sprintf("L3 probe failed: HTTP %d", statusCode)
			return breakerTransition{
				Changed:     true,
				State:       "open",
				Reason:      s.tripReason,
				UntilUnixMs: s.openUntil.UnixMilli(),
			}
		}
		s.recordSampleLocked(now, true)
		if s.maybeTripL3Locked(now, fmt.Sprintf("L3 HTTP %d threshold exceeded", statusCode)) {
			return breakerTransition{
				Changed:     true,
				State:       "open",
				Reason:      s.tripReason,
				UntilUnixMs: s.openUntil.UnixMilli(),
			}
		}
	}
	return breakerTransition{}
}

func (s *channelState) applyRemoteSync(now time.Time, state, reason string, untilUnixMs int64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.breakerState == "hard_tripped" && state != "closed" {
		return
	}
	nowMs := now.UnixMilli()
	switch state {
	case "closed":
		s.breakerState = "closed"
		s.tripReason = ""
		s.cooldownUntil = time.Time{}
		s.consecutive429 = 0
		s.openUntil = time.Time{}
		s.halfOpenAdmitted = 0
		s.halfOpenSucceeded = 0
		s.resetBucketsLocked()
	case "open":
		if untilUnixMs <= nowMs {
			return
		}
		s.breakerState = "open"
		s.openUntil = time.UnixMilli(untilUnixMs)
		s.halfOpenAdmitted = 0
		s.halfOpenSucceeded = 0
		if reason != "" {
			s.tripReason = reason
		} else if s.tripReason == "" {
			s.tripReason = "L3 cluster open"
		}
	case "cooling_429":
		if untilUnixMs <= nowMs {
			return
		}
		s.breakerState = "cooling_429"
		s.cooldownUntil = time.UnixMilli(untilUnixMs)
		if reason != "" {
			s.tripReason = reason
		} else if s.tripReason == "" {
			s.tripReason = "L2 cluster 429 cooldown"
		}
	case "hard_tripped":
		s.breakerState = "hard_tripped"
		if reason != "" {
			s.tripReason = reason
		} else if s.tripReason == "" {
			s.tripReason = "L1 cluster hard trip"
		}
	}
}

func (s *channelState) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.breakerState = "closed"
	s.tripReason = ""
	s.cooldownUntil = time.Time{}
	s.consecutive429 = 0
	s.openUntil = time.Time{}
	s.halfOpenAdmitted = 0
	s.halfOpenSucceeded = 0
	s.resetBucketsLocked()
}

func (s *channelState) recordSampleLocked(now time.Time, bad bool) {
	dur := int64(s.cfg.BucketDuration)
	if dur <= 0 {
		dur = int64(6 * time.Second)
	}
	idx := now.UnixNano() / dur
	slot := int(idx % int64(len(s.buckets)))
	if slot < 0 {
		slot += len(s.buckets)
	}
	if s.buckets[slot].bucketIdx != idx {
		s.buckets[slot] = windowBucket{bucketIdx: idx}
	}
	s.buckets[slot].total++
	if bad {
		s.buckets[slot].bad++
	}
}

func (s *channelState) windowCountsLocked(now time.Time) (total, bad int) {
	dur := int64(s.cfg.BucketDuration)
	if dur <= 0 {
		dur = int64(6 * time.Second)
	}
	curIdx := now.UnixNano() / dur
	nb := int64(len(s.buckets))
	for _, b := range s.buckets {
		age := curIdx - b.bucketIdx
		if b.bucketIdx > 0 && age >= 0 && age < nb {
			total += b.total
			bad += b.bad
		}
	}
	return total, bad
}

func (s *channelState) maybeTripL3Locked(now time.Time, reason string) bool {
	if s.breakerState == "open" {
		return false
	}
	total, bad := s.windowCountsLocked(now)
	if total >= s.cfg.MinSamples && float64(bad)/float64(total) >= s.cfg.FailureRatioThreshold {
		s.breakerState = "open"
		s.openUntil = now.Add(s.cfg.OpenDuration)
		s.tripReason = fmt.Sprintf("%s (%d/%d)", reason, bad, total)
		return true
	}
	return false
}

func (s *channelState) resetBucketsLocked() {
	for i := range s.buckets {
		s.buckets[i] = windowBucket{}
	}
}
