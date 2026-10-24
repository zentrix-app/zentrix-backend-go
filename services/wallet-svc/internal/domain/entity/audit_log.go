package entity

import "time"

// AuditLog is an append-only, hash-chained audit event. BeforeJSON and
// AfterJSON must contain masked canonical JSON, never raw secrets.
type AuditLog struct {
	ImmutableEntity
	ActorType      string    `gorm:"column:actor_type;size:32;not null" json:"actor_type"`
	ActorID        string    `gorm:"column:actor_id;size:100;not null;index" json:"actor_id"`
	Action         string    `gorm:"column:action;size:100;not null;index" json:"action"`
	ResourceType   string    `gorm:"column:resource_type;size:100;not null;index" json:"resource_type"`
	ResourceID     string    `gorm:"column:resource_id;size:100;not null;index" json:"resource_id"`
	BeforeJSON     []byte    `gorm:"column:before_json;type:jsonb" json:"before,omitempty"`
	AfterJSON      []byte    `gorm:"column:after_json;type:jsonb" json:"after,omitempty"`
	ChangedFields  []string  `gorm:"column:changed_fields;serializer:json" json:"changed_fields,omitempty"`
	Result         string    `gorm:"column:result;size:32;not null" json:"result"`
	Reason         string    `gorm:"column:reason;size:500" json:"reason,omitempty"`
	RequestID      string    `gorm:"column:request_id;size:100;index" json:"request_id,omitempty"`
	CorrelationID  string    `gorm:"column:correlation_id;size:100;index" json:"correlation_id,omitempty"`
	TraceID        string    `gorm:"column:trace_id;size:100;index" json:"trace_id,omitempty"`
	IdempotencyKey string    `gorm:"column:idempotency_key;size:100;index" json:"idempotency_key,omitempty"`
	IPAddress      string    `gorm:"column:ip_address;size:64" json:"ip_address,omitempty"`
	DeviceID       string    `gorm:"column:device_id;size:100" json:"device_id,omitempty"`
	UserAgent      string    `gorm:"column:user_agent;size:512" json:"user_agent,omitempty"`
	Service        string    `gorm:"column:service;size:100;not null;index" json:"service"`
	Channel        string    `gorm:"column:channel;size:50" json:"channel,omitempty"`
	OccurredAt     time.Time `gorm:"column:occurred_at;type:timestamptz;not null;index" json:"occurred_at"`
	PrevHash       string    `gorm:"column:prev_hash;size:64;not null" json:"prev_hash"`
	EventHash      string    `gorm:"column:event_hash;size:64;not null;uniqueIndex" json:"event_hash"`
}

func (AuditLog) TableName() string { return "audit_logs" }
