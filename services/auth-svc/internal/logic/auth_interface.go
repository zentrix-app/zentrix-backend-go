package logic

import (
	"context"

	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/model"
)

// AuthLogicInterface defines authentication use-cases (business rules).
type AuthLogicInterface interface {
	Login(ctx context.Context, req *model.LoginRequest) (*model.LoginResponse, error)
	GetProfile(ctx context.Context, userID uint) (*model.GetProfileResponse, error)
}
