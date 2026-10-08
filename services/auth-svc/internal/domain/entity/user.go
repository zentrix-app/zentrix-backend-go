package entity

import (
	"time"

	"github.com/google/uuid"
)

// User is the persistence model for authentication.
type User struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	Email        string    `gorm:"uniqueIndex;size:255;not null" json:"email"`
	Username     string    `gorm:"uniqueIndex;size:50;not null" json:"username"`
	PasswordHash string    `gorm:"column:password_hash;size:255;not null" json:"-"`
	FirstName    string    `gorm:"size:100" json:"first_name"`
	LastName     string    `gorm:"size:100" json:"last_name"`
	Phone        string    `gorm:"size:30" json:"phone"`
	AvatarURL    string    `gorm:"size:512" json:"avatar_url"`
	IsActive     bool      `gorm:"default:true" json:"is_active"`
	IsVerified   bool      `gorm:"default:false" json:"is_verified"`
	CreatedByType string     `gorm:"size:32;not null;default:system" json:"created_by_type"`
	CreatedBy     *uuid.UUID `gorm:"type:uuid" json:"created_by,omitempty"`
	CreatedAt     time.Time  `gorm:"type:timestamptz;not null;autoCreateTime" json:"created_at"`
	UpdatedByType string     `gorm:"size:32;not null;default:system" json:"updated_by_type"`
	UpdatedBy     *uuid.UUID `gorm:"type:uuid" json:"updated_by,omitempty"`
	UpdatedAt     time.Time  `gorm:"type:timestamptz;not null;autoUpdateTime" json:"updated_at"`
	IsDeleted     bool       `gorm:"not null;default:false;index" json:"is_deleted"`
	DeletedByType *string    `gorm:"size:32" json:"deleted_by_type,omitempty"`
	DeletedBy     *uuid.UUID `gorm:"type:uuid" json:"deleted_by,omitempty"`
	DeletedAt     *time.Time `gorm:"type:timestamptz;index" json:"deleted_at,omitempty"`
	RowVersion    int64      `gorm:"not null;default:1" json:"row_version"`
}

func (User) TableName() string {
	return "users"
}
