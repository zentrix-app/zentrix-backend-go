package idempotency

import (
	"context"
	"sync"
	"time"
)

type memoryEntry struct {
	expiresAt time.Time
}

// InMemoryDeduplicator provides thread-safe in-memory event deduplication with TTL eviction.
type InMemoryDeduplicator struct {
	mu         sync.RWMutex
	items      map[string]memoryEntry
	ttl        time.Duration
	stopCh     chan struct{}
	stopOnce   sync.Once
	tickerDone chan struct{}
}

// NewInMemoryDeduplicator creates a new InMemoryDeduplicator with a background eviction loop.
func NewInMemoryDeduplicator(ttl time.Duration, cleanupInterval time.Duration) *InMemoryDeduplicator {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if cleanupInterval <= 0 {
		cleanupInterval = DefaultCleanupInterval
	}

	d := &InMemoryDeduplicator{
		items:      make(map[string]memoryEntry),
		ttl:        ttl,
		stopCh:     make(chan struct{}),
		tickerDone: make(chan struct{}),
	}

	go d.cleanupLoop(cleanupInterval)
	return d
}

// ShouldProcess checks whether eventID has already been recorded and is unexpired.
// If not, it records eventID with current timestamp + TTL and returns true.
func (m *InMemoryDeduplicator) ShouldProcess(ctx context.Context, eventID string) (bool, error) {
	if eventID == "" {
		return false, ErrEmptyEventID
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	now := time.Now()

	m.mu.Lock()
	defer m.mu.Unlock()

	if entry, exists := m.items[eventID]; exists {
		if entry.expiresAt.After(now) {
			return false, nil
		}
		// Expired entry, allow re-recording
	}

	m.items[eventID] = memoryEntry{
		expiresAt: now.Add(m.ttl),
	}
	return true, nil
}

// Release removes eventID from the in-memory cache, allowing re-processing.
func (m *InMemoryDeduplicator) Release(ctx context.Context, eventID string) error {
	if eventID == "" {
		return ErrEmptyEventID
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, eventID)
	return nil
}

// cleanupLoop periodically sweeps and removes expired entries until closed.
func (m *InMemoryDeduplicator) cleanupLoop(interval time.Duration) {
	defer close(m.tickerDone)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.evictExpired()
		}
	}
}

// evictExpired removes expired keys from the in-memory map.
func (m *InMemoryDeduplicator) evictExpired() {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()

	for id, entry := range m.items {
		if now.After(entry.expiresAt) {
			delete(m.items, id)
		}
	}
}

// Close stops the background eviction loop and waits for it to exit cleanly.
func (m *InMemoryDeduplicator) Close() error {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
	<-m.tickerDone
	return nil
}
