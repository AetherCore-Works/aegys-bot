package scraper

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// RateLimiter enforces both a global and per-host sliding-window request limit.
type RateLimiter struct {
	mu           sync.Mutex
	window       time.Duration
	globalLimit  int
	perHostLimit int
	globalHits   []time.Time
	hostHits     map[string][]time.Time
	nowFunc      func() time.Time
}

// NewRateLimiter creates a thread-safe sliding-window limiter with global and per-host caps.
func NewRateLimiter(globalPerMin, perHostPerMin int) *RateLimiter {
	if globalPerMin <= 0 {
		globalPerMin = 20
	}
	if perHostPerMin <= 0 {
		perHostPerMin = 6
	}
	return &RateLimiter{
		window:       time.Minute,
		globalLimit:  globalPerMin,
		perHostLimit: perHostPerMin,
		hostHits:     make(map[string][]time.Time),
		nowFunc:      time.Now,
	}
}

func (rl *RateLimiter) now() time.Time {
	if rl.nowFunc != nil {
		return rl.nowFunc()
	}
	return time.Now()
}

// Allow checks whether a request to host is permitted under both global and per-host limits.
func (rl *RateLimiter) Allow(host string) error {
	if rl == nil {
		return nil
	}
	h := strings.ToLower(strings.TrimSpace(host))
	now := rl.now()
	cutoff := now.Add(-rl.window)

	rl.mu.Lock()
	defer rl.mu.Unlock()

	rl.globalHits = pruneOld(rl.globalHits, cutoff)
	if len(rl.globalHits) >= rl.globalLimit {
		retryAfter := rl.window - now.Sub(rl.globalHits[0])
		if retryAfter < time.Second {
			retryAfter = time.Second
		}
		return fmt.Errorf("%w: global limit (%d/min) reached, retry in %s", ErrRateLimited, rl.globalLimit, retryAfter.Round(time.Second))
	}

	if h != "" {
		hits := pruneOld(rl.hostHits[h], cutoff)
		if len(hits) >= rl.perHostLimit {
			retryAfter := rl.window - now.Sub(hits[0])
			if retryAfter < time.Second {
				retryAfter = time.Second
			}
			rl.hostHits[h] = hits
			return fmt.Errorf("%w: host %q limit (%d/min) reached, retry in %s", ErrRateLimited, h, rl.perHostLimit, retryAfter.Round(time.Second))
		}
		rl.hostHits[h] = append(hits, now)
		// Opportunistically clean idle host keys so memory stays bounded.
		if len(rl.hostHits) > 256 {
			for k, v := range rl.hostHits {
				pruned := pruneOld(v, cutoff)
				if len(pruned) == 0 {
					delete(rl.hostHits, k)
				} else {
					rl.hostHits[k] = pruned
				}
			}
		}
	}

	rl.globalHits = append(rl.globalHits, now)
	return nil
}

func pruneOld(times []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(times) && times[idx].Before(cutoff) {
		idx++
	}
	if idx == 0 {
		return times
	}
	if idx >= len(times) {
		return times[:0]
	}
	return append(times[:0], times[idx:]...)
}
