package http

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestLimiterResetsPerWindow(t *testing.T) {
	l, now, a, b := newLimiter(2, time.Minute), time.Now(), uuid.New(), uuid.New()
	if !l.allow(a, now) || !l.allow(a, now) || l.allow(a, now) || !l.allow(b, now) {
		t.Fatal("limit must be two calls per member")
	}
	if !l.allow(a, now.Add(time.Minute)) {
		t.Fatal("a new window must reset the count")
	}
}
