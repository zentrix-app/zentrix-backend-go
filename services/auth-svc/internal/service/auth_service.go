package service

import (
	"context"
	"errors"

	_const "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/const"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/domain/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/model"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"golang.org/x/crypto/bcrypt"
)

// AuthService defines the business operations for authentication and user accounts.
type AuthService interface {
	Login(ctx context.Context, req *model.LoginRequest) (*model.LoginResponse, error)
	GetProfile(ctx context.Context, userID uint) (*model.GetProfileResponse, error)
}

type authService struct {
	userRepo   repository.UserRepository
	adminRepo  repository.AdminRepository
	jwtManager *security.JWTManager
	logger     logger.Logger
}

// NewAuthService constructs a production AuthService.
func NewAuthService(
	userRepo repository.UserRepository,
	adminRepo repository.AdminRepository,
	jwtManager *security.JWTManager,
	log logger.Logger,
) AuthService {
	return &authService{
		userRepo:   userRepo,
		adminRepo:  adminRepo,
		jwtManager: jwtManager,
		logger:     log,
	}
}

func (s *authService) Login(ctx context.Context, req *model.LoginRequest) (*model.LoginResponse, error) {
	// 1. First check if login is an Admin account
	admin, err := s.adminRepo.FindByEmail(ctx, req.Email)
	if err == nil && admin != nil {
		if admin.Status != "ACTIVE" {
			return nil, errors.New(_const.CodeLockingAccount.Message())
		}
		if err := bcrypt.CompareHashAndPassword([]byte(admin.PasswordHash), []byte(req.Password)); err != nil {
			return nil, errors.New(_const.CodeWrongPassword.Message())
		}
		// Admin authenticated
		accessToken, err := s.jwtManager.GenerateAccessToken(1) // Admin demo token ID
		if err != nil {
			s.logger.Error("generate access token failed", logger.Error(err))
			return nil, errors.New(_const.CodeInternalError.Message())
		}
		refreshToken, err := s.jwtManager.GenerateRefreshToken(1)
		if err != nil {
			s.logger.Error("generate refresh token failed", logger.Error(err))
			return nil, errors.New(_const.CodeInternalError.Message())
		}
		return &model.LoginResponse{
			Status:       true,
			AccessToken:  accessToken,
			RefreshToken: refreshToken,
		}, nil
	}

	// 2. Otherwise check User account
	user, err := s.userRepo.FindByEmail(ctx, req.Email)
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			return nil, errors.New(_const.CodeUserNotFound.Message())
		}
		s.logger.Error("find user by email failed", logger.Error(err))
		return nil, errors.New(_const.CodeDBError.Message())
	}

	if user.Status != "ACTIVE" {
		return nil, errors.New(_const.CodeLockingAccount.Message())
	}
	if !user.EmailVerified {
		return nil, errors.New(_const.CodeUserNotActivated.Message())
	}

	accessToken, err := s.jwtManager.GenerateAccessToken(uint(user.ID))
	if err != nil {
		s.logger.Error("generate access token failed", logger.Error(err))
		return nil, errors.New(_const.CodeInternalError.Message())
	}
	refreshToken, err := s.jwtManager.GenerateRefreshToken(uint(user.ID))
	if err != nil {
		s.logger.Error("generate refresh token failed", logger.Error(err))
		return nil, errors.New(_const.CodeInternalError.Message())
	}

	return &model.LoginResponse{
		Status:       true,
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
	}, nil
}

func (s *authService) GetProfile(ctx context.Context, userID uint) (*model.GetProfileResponse, error) {
	user, err := s.userRepo.FindByID(ctx, uint64(userID))
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			return nil, errors.New(_const.CodeUserNotFound.Message())
		}
		s.logger.Error("find user by id failed", logger.Error(err))
		return nil, errors.New(_const.CodeDBError.Message())
	}

	return &model.GetProfileResponse{
		ID:            user.ID,
		Email:         user.Email,
		Name:          user.Name,
		EmailVerified: user.EmailVerified,
		Status:        user.Status,
	}, nil
}
