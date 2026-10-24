package repository

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/domain/entity"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// SeedDemoData inserts a demo Admin and User matching schema.md if they do not exist.
func SeedDemoData(db *gorm.DB) error {
	ctx := context.Background()

	// Seed Admin: ops@zentrix.io / Admin@123
	const adminEmail = "ops@zentrix.io"
	var adminCount int64
	if err := db.WithContext(ctx).Model(&entity.Admin{}).Where("LOWER(email) = LOWER(?)", adminEmail).Count(&adminCount).Error; err != nil {
		return err
	}
	if adminCount == 0 {
		hash, err := bcrypt.GenerateFromPassword([]byte("Admin@123"), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		admin := &entity.Admin{
			ID:           uuid.New(),
			Email:        adminEmail,
			PasswordHash: string(hash),
			Role:         "SUPER_ADMIN",
			Status:       "ACTIVE",
		}
		if err := db.WithContext(ctx).Create(admin).Error; err != nil {
			return errors.New("seed admin: " + err.Error())
		}
	}

	// Seed Demo User: hung@gmail.com (Trần Văn Hùng)
	const userEmail = "hung@gmail.com"
	var userCount int64
	if err := db.WithContext(ctx).Model(&entity.User{}).Where("LOWER(email) = LOWER(?)", userEmail).Count(&userCount).Error; err != nil {
		return err
	}
	if userCount == 0 {
		user := &entity.User{
			Name:          "Trần Văn Hùng",
			Email:         userEmail,
			EmailVerified: true,
			Status:        "ACTIVE",
		}
		if err := db.WithContext(ctx).Create(user).Error; err != nil {
			return errors.New("seed demo user: " + err.Error())
		}
	}

	return nil
}

// SeedDemoUser backwards compatibility wrapper.
func SeedDemoUser(db *gorm.DB) error {
	return SeedDemoData(db)
}
