package service

import (
	"context"

	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/logic"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/model"
)

type authService struct {
	authLogic logic.AuthLogicInterface
}

// NewAuthService constructs AuthServiceInterface from AuthLogicInterface.
func NewAuthService(authLogic logic.AuthLogicInterface) AuthServiceInterface {
	return &authService{authLogic: authLogic}
}

func (s *authService) Login(ctx context.Context, req *model.LoginRequest) (*model.LoginResponse, error) {
	return s.authLogic.Login(ctx, req)
}

func (s *authService) GetProfile(ctx context.Context, userID uint) (*model.GetProfileResponse, error) {
	return s.authLogic.GetProfile(ctx, userID)
}
