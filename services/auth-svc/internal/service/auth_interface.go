package service

import (
	"context"

	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/model"
)

// AuthServiceInterface is the application service boundary exposed to controllers.
type AuthServiceInterface interface {
	Login(ctx context.Context, req *model.LoginRequest) (*model.LoginResponse, error)
	GetProfile(ctx context.Context, userID uint) (*model.GetProfileResponse, error)
}
