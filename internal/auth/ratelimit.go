package auth

import (
	"sync"
	"time"
)

type attemptRecord struct {
	failures []time.Time
	lockedTo time.Time
}

// RateLimiter tracks failed login attempts per client IP with bounded memory.
type RateLimiter struct {
	mu          sync.Mutex
	maxAttempts int
	window      time.Duration
	lockout     time.Duration
	records     map[string]*attemptRecord
	lastSweep   time.Time
}

// NewRateLimiter creates a per-IP login rate limiter.
func NewRateLimiter(maxAttempts int, window, lockout time.Duration) *RateLimiter {
	return &RateLimiter{
		maxAttempts: maxAttempts,
		window:      window,
		lockout:     lockout,
		records:     make(map[string]*attemptRecord),
		lastSweep:   time.Now(),
	}
}

// Allow reports whether the IP is currently allowed to attempt login.
// If blocked, it also returns the remaining wait duration.
func (rl *RateLimiter) Allow(ip string) (bool, time.Duration) {
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	rl.sweepLocked(now)

	rec, ok := rl.records[ip]
	if !ok {
		return true, 0
	}
	if now.Before(rec.lockedTo) {
		return false, time.Until(rec.lockedTo)
	}
	return true, 0
}

// RecordFailure records a failed login attempt for the IP.
func (rl *RateLimiter) RecordFailure(ip string) {
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	rec, ok := rl.records[ip]
	if !ok {
		rec = &attemptRecord{}
		rl.records[ip] = rec
	}

	cutoff := now.Add(-rl.window)
	kept := rec.failures[:0]
	for _, t := range rec.failures {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	rec.failures = append(kept, now)

	if len(rec.failures) >= rl.maxAttempts {
		rec.lockedTo = now.Add(rl.lockout)
		rec.failures = nil
	}
}

// Reset clears failure history after a successful login.
func (rl *RateLimiter) Reset(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	delete(rl.records, ip)
}

func (rl *RateLimiter) sweepLocked(now time.Time) {
	if now.Sub(rl.lastSweep) < 5*time.Minute {
		return
	}
	rl.lastSweep = now
	cutoff := now.Add(-rl.window)
	for ip, rec := range rl.records {
		if now.Before(rec.lockedTo) {
			continue
		}
		if len(rec.failures) == 0 || rec.failures[len(rec.failures)-1].Before(cutoff) {
			delete(rl.records, ip)
		}
	}
}
