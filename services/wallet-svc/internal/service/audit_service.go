package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository"
)

var ErrInvalidAuditInput = errors.New("invalid audit input")

type AuditEvent struct {
	ActorType      string
	ActorID        string
	Action         string
	ResourceType   string
	ResourceID     string
	Before         any
	After          any
	ChangedFields  []string
	Result         string
	Reason         string
	RequestID      string
	CorrelationID  string
	TraceID        string
	IdempotencyKey string
	IPAddress      string
	DeviceID       string
	UserAgent      string
	Service        string
	Channel        string
	OccurredAt     time.Time
}

type AuditService struct {
	repository repository.AuditRepository
	now        func() time.Time
}

func NewAuditService(repo repository.AuditRepository) *AuditService {
	return &AuditService{repository: repo, now: time.Now}
}

func NewAuditServiceWithClock(repo repository.AuditRepository, now func() time.Time) *AuditService {
	return &AuditService{repository: repo, now: now}
}

func (s *AuditService) Record(ctx context.Context, input AuditEvent) (*entity.AuditLog, error) {
	if input.ActorType == "" || input.Action == "" || input.ResourceType == "" ||
		input.Result == "" || input.Service == "" {
		return nil, ErrInvalidAuditInput
	}

	before, err := CanonicalizeAndMaskJSON(input.Before)
	if err != nil {
		return nil, err
	}
	after, err := CanonicalizeAndMaskJSON(input.After)
	if err != nil {
		return nil, err
	}
	occurredAt := input.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = s.now()
	}
	occurredAt = occurredAt.UTC()
	changedFields := append([]string(nil), input.ChangedFields...)
	sort.Strings(changedFields)

	return s.repository.Append(ctx, func(prevHash string) (*entity.AuditLog, error) {
		event := &entity.AuditLog{
			ImmutableEntity: entity.ImmutableEntity{ID: uuid.New()},
			ActorType:       input.ActorType,
			ActorID:         input.ActorID,
			Action:          input.Action,
			ResourceType:    input.ResourceType,
			ResourceID:      input.ResourceID,
			BeforeJSON:      before,
			AfterJSON:       after,
			ChangedFields:   changedFields,
			Result:          input.Result,
			Reason:          input.Reason,
			RequestID:       input.RequestID,
			CorrelationID:   input.CorrelationID,
			TraceID:         input.TraceID,
			IdempotencyKey:  input.IdempotencyKey,
			IPAddress:       input.IPAddress,
			DeviceID:        input.DeviceID,
			UserAgent:       input.UserAgent,
			Service:         input.Service,
			Channel:         input.Channel,
			OccurredAt:      occurredAt,
			PrevHash:        prevHash,
		}
		hash, err := hashAuditEvent(event)
		if err != nil {
			return nil, err
		}
		event.EventHash = hash
		return event, nil
	})
}

// CanonicalizeAndMaskJSON recursively masks sensitive object keys and returns
// deterministic JSON. Numbers are retained as json.Number to avoid precision loss.
func CanonicalizeAndMaskJSON(payload any) ([]byte, error) {
	if payload == nil {
		return nil, nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(maskSensitiveValue(value))
}

func maskSensitiveValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		masked := make(map[string]any, len(typed))
		for key, child := range typed {
			if isSensitiveKey(key) {
				masked[key] = "***"
			} else {
				masked[key] = maskSensitiveValue(child)
			}
		}
		return masked
	case []any:
		masked := make([]any, len(typed))
		for i := range typed {
			masked[i] = maskSensitiveValue(typed[i])
		}
		return masked
	default:
		return value
	}
}

func isSensitiveKey(key string) bool {
	normalized := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, key)
	for _, marker := range []string{
		"password", "token", "secret", "apikey", "authorization", "cookie", "privatekey",
	} {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}

func hashAuditEvent(event *entity.AuditLog) (string, error) {
	hashable := struct {
		ID             uuid.UUID       `json:"id"`
		ActorType      string          `json:"actor_type"`
		ActorID        string          `json:"actor_id"`
		Action         string          `json:"action"`
		ResourceType   string          `json:"resource_type"`
		ResourceID     string          `json:"resource_id"`
		Before         json.RawMessage `json:"before"`
		After          json.RawMessage `json:"after"`
		ChangedFields  []string        `json:"changed_fields"`
		Result         string          `json:"result"`
		Reason         string          `json:"reason"`
		RequestID      string          `json:"request_id"`
		CorrelationID  string          `json:"correlation_id"`
		TraceID        string          `json:"trace_id"`
		IdempotencyKey string          `json:"idempotency_key"`
		IPAddress      string          `json:"ip_address"`
		DeviceID       string          `json:"device_id"`
		UserAgent      string          `json:"user_agent"`
		Service        string          `json:"service"`
		Channel        string          `json:"channel"`
		OccurredAt     time.Time       `json:"occurred_at"`
		PrevHash       string          `json:"prev_hash"`
	}{
		ID:             event.ID,
		ActorType:      event.ActorType,
		ActorID:        event.ActorID,
		Action:         event.Action,
		ResourceType:   event.ResourceType,
		ResourceID:     event.ResourceID,
		Before:         event.BeforeJSON,
		After:          event.AfterJSON,
		ChangedFields:  event.ChangedFields,
		Result:         event.Result,
		Reason:         event.Reason,
		RequestID:      event.RequestID,
		CorrelationID:  event.CorrelationID,
		TraceID:        event.TraceID,
		IdempotencyKey: event.IdempotencyKey,
		IPAddress:      event.IPAddress,
		DeviceID:       event.DeviceID,
		UserAgent:      event.UserAgent,
		Service:        event.Service,
		Channel:        event.Channel,
		OccurredAt:     event.OccurredAt,
		PrevHash:       event.PrevHash,
	}
	canonical, err := json.Marshal(hashable)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}
