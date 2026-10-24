package service

import (
	"context"
	"errors"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"

	_const "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/const"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/model"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"golang.org/x/crypto/bcrypt"
)

// AuthService defines the business operations for authentication and user accounts.
type AuthService interface {
	AdminLogin(ctx context.Context, req *model.AdminLoginRequest) (*model.AdminLoginResponse, error)
	SSOLogin(ctx context.Context, req *model.SSOLoginRequest) (*model.SSOLoginResponse, error)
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

func (s *authService) AdminLogin(ctx context.Context, req *model.AdminLoginRequest) (*model.AdminLoginResponse, error) {
	admin, err := s.adminRepo.FindByEmail(ctx, req.Email)
	if err != nil {
		if errors.Is(err, repository.ErrAdminNotFound) {
			return nil, errors.New(_const.CodeUserNotFound.Message())
		}
		s.logger.Error("find admin by email failed", logger.Error(err))
		return nil, errors.New(_const.CodeDBError.Message())
	}

	if admin.Status != "ACTIVE" {
		return nil, errors.New(_const.CodeLockingAccount.Message())
	}

	if err := bcrypt.CompareHashAndPassword([]byte(admin.PasswordHash), []byte(req.Password)); err != nil {
		return nil, errors.New(_const.CodeWrongPassword.Message())
	}

	// Update LastLoginAt
	now := time.Now().UTC()
	admin.LastLoginAt = &now
	_ = s.adminRepo.Update(ctx, admin)

	accessToken, err := s.jwtManager.GenerateAdminAccessToken(admin.ID.String(), admin.Role)
	if err != nil {
		s.logger.Error("generate admin access token failed", logger.Error(err))
		return nil, errors.New(_const.CodeInternalError.Message())
	}
	refreshToken, err := s.jwtManager.GenerateAdminRefreshToken(admin.ID.String(), admin.Role)
	if err != nil {
		s.logger.Error("generate admin refresh token failed", logger.Error(err))
		return nil, errors.New(_const.CodeInternalError.Message())
	}

	return &model.AdminLoginResponse{
		Status:       true,
		AdminID:      admin.ID,
		Role:         admin.Role,
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
	}, nil
}

func (s *authService) SSOLogin(ctx context.Context, req *model.SSOLoginRequest) (*model.SSOLoginResponse, error) {
	user, err := s.userRepo.FindByEmail(ctx, req.Email)
	if err != nil && !errors.Is(err, repository.ErrUserNotFound) {
		s.logger.Error("find user by email failed", logger.Error(err))
		return nil, errors.New(_const.CodeDBError.Message())
	}

	now := time.Now().UTC()
	if user == nil {
		// User does not exist, provision according to broker SSO
		user = &entity.User{
			Name:          req.Name,
			Email:         req.Email,
			EmailVerified: req.EmailVerified,
			Status:        "ACTIVE",
			LastLoginAt:   &now,
		}
		if err := s.userRepo.Create(ctx, user); err != nil {
			s.logger.Error("create sso user failed", logger.Error(err))
			return nil, errors.New(_const.CodeDBError.Message())
		}
	} else {
		if user.Status != "ACTIVE" {
			return nil, errors.New(_const.CodeLockingAccount.Message())
		}
		user.LastLoginAt = &now
		if req.EmailVerified && !user.EmailVerified {
			user.EmailVerified = true
		}
		if req.Name != "" && user.Name != req.Name {
			user.Name = req.Name
		}
		_ = s.userRepo.Update(ctx, user)
	}

	accessToken, err := s.jwtManager.GenerateAccessToken(uint(user.ID))
	if err != nil {
		s.logger.Error("generate user access token failed", logger.Error(err))
		return nil, errors.New(_const.CodeInternalError.Message())
	}
	refreshToken, err := s.jwtManager.GenerateRefreshToken(uint(user.ID))
	if err != nil {
		s.logger.Error("generate user refresh token failed", logger.Error(err))
		return nil, errors.New(_const.CodeInternalError.Message())
	}

	return &model.SSOLoginResponse{
		Status:       true,
		UserID:       user.ID,
		Email:        user.Email,
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
	}, nil
}

// Login handles legacy logins: routes admins to AdminLogin, and explicitly rejects passwordless bypass for users.
func (s *authService) Login(ctx context.Context, req *model.LoginRequest) (*model.LoginResponse, error) {
	adminRes, err := s.AdminLogin(ctx, &model.AdminLoginRequest{
		Email:     req.Email,
		Password:  req.Password,
		IPAddress: req.IPAddress,
		UserAgent: req.UserAgent,
	})
	if err == nil && adminRes != nil {
		return &model.LoginResponse{
			Status:       true,
			AccessToken:  adminRes.AccessToken,
			RefreshToken: adminRes.RefreshToken,
		}, nil
	}

	// Check if this is a User trying to log in with password
	user, uErr := s.userRepo.FindByEmail(ctx, req.Email)
	if uErr == nil && user != nil {
		return nil, errors.New("users must authenticate via broker SSO per user-spec.md Section 2 (users do not have passwords)")
	}

	return nil, errors.New(_const.CodeUserNotFound.Message())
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
