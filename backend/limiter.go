package main

import (
	"sync"
	"time"
)

// limiter allows max attempts per key in each window. It lives in memory, so
// the limit is per server process and resets on restart.
type limiter struct {
	max    int
	window time.Duration

	mu   sync.Mutex
	seen map[string]attempts
}

type attempts struct {
	count int
	since time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, seen: map[string]attempts{}}
}

// allow counts the attempt before the passphrase is checked, so parallel
// guesses cannot slip past the limit.
func (l *limiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, a := range l.seen {
		if now.Sub(a.since) >= l.window {
			delete(l.seen, k)
		}
	}
	a, ok := l.seen[key]
	if !ok {
		a.since = now
	}
	if a.count >= l.max {
		return false
	}
	a.count++
	l.seen[key] = a
	return true
}

// reset forgets a key after a correct passphrase, so valid downloads do not
// use up the allowance.
func (l *limiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.seen, key)
}
