package http

import (
	"sync"
	"time"

	"github.com/google/uuid"
)

// limiter counts calls per key in fixed one-minute windows; counters live in this process only.
type limiter struct {
	mu     sync.Mutex
	limit  int
	start  time.Time
	counts map[uuid.UUID]int
}

func newLimiter(perMinute int) *limiter {
	return &limiter{limit: perMinute, counts: map[uuid.UUID]int{}}
}

// take counts one call and returns 0, or how long to wait when the key has used up its window.
func (l *limiter) take(id uuid.UUID, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.start) >= time.Minute {
		l.start = now
		clear(l.counts)
	}
	if l.counts[id] >= l.limit {
		return l.start.Add(time.Minute).Sub(now)
	}
	l.counts[id]++
	return 0
}
