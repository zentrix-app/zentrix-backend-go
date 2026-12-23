package http

import (
	"sync"
	"time"

	"github.com/google/uuid"
)

// limiter counts calls per member in fixed windows; counters live in this process only.
type limiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	start  time.Time
	counts map[uuid.UUID]int
}

func newLimiter(limit int, window time.Duration) *limiter {
	return &limiter{limit: limit, window: window, counts: map[uuid.UUID]int{}}
}

func (l *limiter) allow(id uuid.UUID, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.start) >= l.window {
		l.start = now
		clear(l.counts)
	}
	if l.counts[id] >= l.limit {
		return false
	}
	l.counts[id]++
	return true
}
