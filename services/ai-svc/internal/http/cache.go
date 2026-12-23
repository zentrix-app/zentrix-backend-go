package http

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/narrator"
)

const (
	briefingTTL        = 10 * time.Minute
	maxCachedBriefings = 5000
)

type briefingKey struct {
	member           uuid.UUID
	period, language string
}

type cachedBriefing struct {
	hash    [sha256.Size]byte
	text    narrator.BriefingDraft
	expires time.Time
}

// briefingCache keeps the latest generated text per key, still with neutral labels; it lives in this process only.
type briefingCache struct {
	mu      sync.Mutex
	entries map[briefingKey]cachedBriefing
}

func newBriefingCache() *briefingCache {
	return &briefingCache{entries: map[briefingKey]cachedBriefing{}}
}

// factsHash covers everything the model is told, so any changed number asks for new text.
func factsHash(parts ...any) ([sha256.Size]byte, error) {
	raw, err := json.Marshal(parts)
	if err != nil {
		return [sha256.Size]byte{}, fmt.Errorf("hash facts: %w", err)
	}
	return sha256.Sum256(raw), nil
}

func (c *briefingCache) get(key briefingKey, hash [sha256.Size]byte, now time.Time) (narrator.BriefingDraft, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || e.hash != hash || !now.Before(e.expires) {
		return narrator.BriefingDraft{}, false
	}
	return e.text, true
}

func (c *briefingCache) put(key briefingKey, hash [sha256.Size]byte, text narrator.BriefingDraft, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= maxCachedBriefings {
		for k, e := range c.entries {
			if !now.Before(e.expires) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= maxCachedBriefings {
			clear(c.entries)
		}
	}
	c.entries[key] = cachedBriefing{hash: hash, text: text, expires: now.Add(briefingTTL)}
}
