package entity

import (
	"time"

	"github.com/google/uuid"
)

// BaseEntity contains the identity, audit, optimistic-locking, and soft-delete
// fields shared by mutable domain entities. Timestamps are stored as UTC by
// convention at application and database boundaries.
type BaseEntity struct {
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CreatedByType string     `gorm:"column:created_by_type;size:32;not null;default:system" json:"created_by_type"`
	CreatedBy     *uuid.UUID `gorm:"column:created_by;type:uuid" json:"created_by,omitempty"`
	CreatedAt     time.Time  `gorm:"column:created_at;type:timestamptz;not null;autoCreateTime" json:"created_at"`
	UpdatedByType string     `gorm:"column:updated_by_type;size:32;not null;default:system" json:"updated_by_type"`
	UpdatedBy     *uuid.UUID `gorm:"column:updated_by;type:uuid" json:"updated_by,omitempty"`
	UpdatedAt     time.Time  `gorm:"column:updated_at;type:timestamptz;not null;autoUpdateTime" json:"updated_at"`
	IsDeleted     bool       `gorm:"column:is_deleted;not null;default:false;index" json:"is_deleted"`
	DeletedByType *string    `gorm:"column:deleted_by_type;size:32" json:"deleted_by_type,omitempty"`
	DeletedBy     *uuid.UUID `gorm:"column:deleted_by;type:uuid" json:"deleted_by,omitempty"`
	DeletedAt     *time.Time `gorm:"column:deleted_at;type:timestamptz;index" json:"deleted_at,omitempty"`
	RowVersion    int64      `gorm:"column:row_version;not null;default:1" json:"row_version"`
}

// ImmutableEntity is the reduced audit shape for append-only/reference data.
type ImmutableEntity struct {
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CreatedByType string     `gorm:"column:created_by_type;size:32;not null;default:system" json:"created_by_type"`
	CreatedBy     *uuid.UUID `gorm:"column:created_by;type:uuid" json:"created_by,omitempty"`
	CreatedAt     time.Time  `gorm:"column:created_at;type:timestamptz;not null;autoCreateTime" json:"created_at"`
	RowVersion    int64      `gorm:"column:row_version;not null;default:1" json:"row_version"`
}
