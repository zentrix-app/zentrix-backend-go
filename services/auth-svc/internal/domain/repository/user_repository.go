package repository

import (
	"context"
	"errors"

	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/entity"
)

var ErrUserNotFound = errors.New("user not found")

// UserRepository defines persistence operations for User.
type UserRepository interface {
	FindByEmail(ctx context.Context, email string) (*entity.User, error)
	FindByID(ctx context.Context, id uint) (*entity.User, error)
	Create(ctx context.Context, user *entity.User) error
}
