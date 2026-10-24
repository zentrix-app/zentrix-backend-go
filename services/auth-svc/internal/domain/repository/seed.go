package repository

import (
	"errors"

	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/domain/entity"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// SeedDemoUser inserts a demo account if it does not already exist.
//
//	email:    demo@example.com
//	password: Demo@123
func SeedDemoUser(db *gorm.DB) error {
	const email = "demo@example.com"

	var count int64
	if err := db.Model(&entity.User{}).Where("email = ? AND is_deleted = FALSE", email).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	hash, err := bcrypt.GenerateFromPassword([]byte("Demo@123"), bcrypt.DefaultCost)
	if err != nil {
		return err
	}

	user := &entity.User{
		Email:        email,
		Username:     "demo",
		PasswordHash: string(hash),
		FirstName:    "Demo",
		LastName:     "User",
		IsActive:     true,
		IsVerified:   true,
	}

	if err := db.Create(user).Error; err != nil {
		return errors.New("seed demo user: " + err.Error())
	}
	return nil
}
