package service

import (
	"context"
	"testing"
	"time"

	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/entity"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/repository"
)

type auditRepositoryMemory struct {
	events []*entity.AuditLog
}

func (r *auditRepositoryMemory) Append(
	_ context.Context,
	build repository.AuditLogBuilder,
) (*entity.AuditLog, error) {
	prevHash := ""
	if len(r.events) > 0 {
		prevHash = r.events[len(r.events)-1].EventHash
	}
	event, err := build(prevHash)
	if err != nil {
		return nil, err
	}
	r.events = append(r.events, event)
	return event, nil
}

func TestCanonicalizeAndMaskJSON(t *testing.T) {
	t.Parallel()
	payload := map[string]any{
		"z":        1,
		"password": "do-not-store",
		"profile": map[string]any{
			"access_token": "also-secret",
			"name":         "Ada",
		},
	}

	masked, err := CanonicalizeAndMaskJSON(payload)
	if err != nil {
		t.Fatalf("CanonicalizeAndMaskJSON() error = %v", err)
	}
	want := `{"password":"***","profile":{"access_token":"***","name":"Ada"},"z":1}`
	if string(masked) != want {
		t.Fatalf("masked JSON = %s, want %s", masked, want)
	}
}

func TestAuditServiceCreatesHashChain(t *testing.T) {
	t.Parallel()
	repo := &auditRepositoryMemory{}
	now := time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)
	svc := NewAuditServiceWithClock(repo, func() time.Time { return now })
	base := AuditEvent{
		ActorType:    "user",
		ActorID:      "user-1",
		Action:       "update",
		ResourceType: "profile",
		ResourceID:   "user-1",
		Result:       "success",
		Service:      "auth-svc",
		After:        map[string]any{"password": "raw", "name": "Ada"},
	}

	first, err := svc.Record(context.Background(), base)
	if err != nil {
		t.Fatalf("first Record() error = %v", err)
	}
	base.RequestID = "request-2"
	second, err := svc.Record(context.Background(), base)
	if err != nil {
		t.Fatalf("second Record() error = %v", err)
	}

	if first.PrevHash != "" {
		t.Fatalf("first previous hash = %q, want empty", first.PrevHash)
	}
	if len(first.EventHash) != 64 {
		t.Fatalf("first hash length = %d, want 64", len(first.EventHash))
	}
	if second.PrevHash != first.EventHash {
		t.Fatalf("second previous hash = %q, want %q", second.PrevHash, first.EventHash)
	}
	if second.EventHash == first.EventHash {
		t.Fatal("distinct events produced the same hash")
	}
	if string(first.AfterJSON) != `{"name":"Ada","password":"***"}` {
		t.Fatalf("stored payload was not masked: %s", first.AfterJSON)
	}
}
