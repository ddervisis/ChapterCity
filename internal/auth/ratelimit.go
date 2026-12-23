package auth

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	defaultLoginBurst      = 5
	defaultLoginRefillRate = rate.Limit(5.0 / 60.0) // 5 attempts per minute sustained
	limiterEntryTTL        = 15 * time.Minute
	maxTrackedIPs          = 4096
)

type ipEntry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// LoginRateLimiter enforces bounded per-IP brute-force rate limiting on forms login attempts.
type LoginRateLimiter struct {
	mu      sync.Mutex
	entries map[string]*ipEntry
	rate    rate.Limit
	burst   int
	now     func() time.Time
}

// NewLoginRateLimiter constructs a LoginRateLimiter with sensible defaults (burst 5, 5/min sustained).
func NewLoginRateLimiter() *LoginRateLimiter {
	return NewLoginRateLimiterWithParams(defaultLoginRefillRate, defaultLoginBurst)
}

// NewLoginRateLimiterWithParams constructs a LoginRateLimiter with explicit rate and burst.
func NewLoginRateLimiterWithParams(r rate.Limit, burst int) *LoginRateLimiter {
	return &LoginRateLimiter{
		entries: make(map[string]*ipEntry),
		rate:    r,
		burst:   burst,
		now:     time.Now,
	}
}

// Allow reports whether clientIP may perform another login attempt right now.
func (l *LoginRateLimiter) Allow(clientIP string) bool {
	if clientIP == "" {
		clientIP = "unknown"
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	if len(l.entries) >= maxTrackedIPs {
		l.evictStaleLocked(now)
	}

	entry, ok := l.entries[clientIP]
	if !ok {
		if len(l.entries) >= maxTrackedIPs {
			l.evictOldestLocked()
		}
		entry = &ipEntry{
			limiter:  rate.NewLimiter(l.rate, l.burst),
			lastSeen: now,
		}
		l.entries[clientIP] = entry
	} else {
		entry.lastSeen = now
	}

	return entry.limiter.AllowN(now, 1)
}

func (l *LoginRateLimiter) evictStaleLocked(now time.Time) {
	cutoff := now.Add(-limiterEntryTTL)
	for ip, entry := range l.entries {
		if entry.lastSeen.Before(cutoff) {
			delete(l.entries, ip)
		}
	}
}

func (l *LoginRateLimiter) evictOldestLocked() {
	var oldestIP string
	var oldestTime time.Time

	for ip, entry := range l.entries {
		if oldestIP == "" || entry.lastSeen.Before(oldestTime) {
			oldestIP = ip
			oldestTime = entry.lastSeen
		}
	}

	if oldestIP != "" {
		delete(l.entries, oldestIP)
	}
}
