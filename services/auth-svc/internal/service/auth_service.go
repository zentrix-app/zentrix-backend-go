package service

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
	"golang.org/x/crypto/bcrypt"
)

// AuthService defines the business operations for authentication and user accounts.
type AuthService interface {
	AdminLogin(ctx context.Context, req *dto.AdminLoginRequest) (*dto.AdminLoginResponse, error)
	SSOAuthorize(ctx context.Context, req *dto.SSOAuthorizeRequest) (*dto.SSOAuthorizeResponse, error)
	SSOLogin(ctx context.Context, req *dto.SSOLoginRequest) (*dto.SSOLoginResponse, error)
	RefreshToken(ctx context.Context, req *dto.RefreshTokenRequest) (*dto.RefreshTokenResponse, error)
	Logout(ctx context.Context, req *dto.LogoutRequest) error
	Login(ctx context.Context, req *dto.LoginRequest) (*dto.LoginResponse, error)
	GetProfile(ctx context.Context, userID uint, tenantUserID ...*uuid.UUID) (*dto.GetProfileResponse, error)
}

type authService struct {
	userRepo       repository.UserRepository
	adminRepo      repository.AdminRepository
	tenantRepo     repository.TenantRepository
	tenantUserRepo repository.TenantUserRepository
	ssoClient      *sso.Client
	secretCipher   *security.Cipher
	jwtManager     *security.JWTManager
	tokenStore     TokenStore
	logger         logger.Logger
}

func (s *authService) getTokenStore() TokenStore {
	if s.tokenStore == nil {
		s.tokenStore = NewInMemoryTokenStore()
	}
	return s.tokenStore
}

// NewAuthService constructs a production AuthService.
func NewAuthService(
	userRepo repository.UserRepository,
	adminRepo repository.AdminRepository,
	tenantRepo repository.TenantRepository,
	tenantUserRepo repository.TenantUserRepository,
	ssoClient *sso.Client,
	secretCipher *security.Cipher,
	jwtManager *security.JWTManager,
	log logger.Logger,
	tokenStores ...TokenStore,
) AuthService {
	var ts TokenStore
	if len(tokenStores) > 0 && tokenStores[0] != nil {
		ts = tokenStores[0]
	} else {
		ts = NewInMemoryTokenStore()
	}
	return &authService{
		userRepo:       userRepo,
		adminRepo:      adminRepo,
		tenantRepo:     tenantRepo,
		tenantUserRepo: tenantUserRepo,
		ssoClient:      ssoClient,
		secretCipher:   secretCipher,
		jwtManager:     jwtManager,
		tokenStore:     ts,
		logger:         log,
	}
}

func (s *authService) Logout(ctx context.Context, req *dto.LogoutRequest) error {
	if req == nil || req.RefreshToken == "" {
		return ErrBadRequest
	}
	return s.getTokenStore().Revoke(ctx, req.RefreshToken, DefaultTokenRevocationTTL)
}

func (s *authService) AdminLogin(ctx context.Context, req *dto.AdminLoginRequest) (*dto.AdminLoginResponse, error) {
	admin, err := s.adminRepo.FindByEmail(ctx, req.Email)
	if err != nil {
		if errors.Is(err, repository.ErrAdminNotFound) {
			return nil, ErrUserNotFound
		}
		s.logger.Error("find admin by email failed", logger.Error(err))
		return nil, ErrDBError
	}

	if admin.Status != entity.AdminStatusActive {
		return nil, ErrAccountLocked
	}

	if err := bcrypt.CompareHashAndPassword([]byte(admin.PasswordHash), []byte(req.Password)); err != nil {
		return nil, ErrWrongPassword
	}

	now := time.Now().UTC()
	admin.LastLoginAt = &now
	_ = s.adminRepo.Update(ctx, admin)

	accessToken, err := s.jwtManager.GenerateAdminAccessToken(admin.ID.String(), admin.Role)
	if err != nil {
		s.logger.Error("generate admin access token failed", logger.Error(err))
		return nil, ErrInternal
	}
	refreshToken, err := s.jwtManager.GenerateAdminRefreshToken(admin.ID.String(), admin.Role)
	if err != nil {
		s.logger.Error("generate admin refresh token failed", logger.Error(err))
		return nil, ErrInternal
	}

	return &dto.AdminLoginResponse{
		Status:       true,
		AdminID:      admin.ID,
		Role:         admin.Role,
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
	}, nil
}

// Login handles legacy logins: routes admins to AdminLogin, and explicitly rejects passwordless bypass for users.
func (s *authService) Login(ctx context.Context, req *dto.LoginRequest) (*dto.LoginResponse, error) {
	adminRes, err := s.AdminLogin(ctx, &dto.AdminLoginRequest{
		Email:     req.Email,
		Password:  req.Password,
		IPAddress: req.IPAddress,
		UserAgent: req.UserAgent,
	})
	if err == nil && adminRes != nil {
		return &dto.LoginResponse{
			Status:       true,
			AccessToken:  adminRes.AccessToken,
			RefreshToken: adminRes.RefreshToken,
		}, nil
	}

	user, uErr := s.userRepo.FindByEmail(ctx, req.Email)
	if uErr == nil && user != nil {
		return nil, errors.New("users must authenticate via broker SSO per user-spec.md Section 2 (users do not have passwords)")
	}

	return nil, ErrUserNotFound
}
func (s *authService) GetProfile(ctx context.Context, userID uint, tenantUserID ...*uuid.UUID) (*dto.GetProfileResponse, error) {
	user, err := s.userRepo.FindByID(ctx, uint64(userID))
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			return nil, ErrUserNotFound
		}
		s.logger.Error("find user by id failed", logger.Error(err))
		return nil, ErrDBError
	}

	res := &dto.GetProfileResponse{
		ID:            user.ID,
		Email:         user.Email,
		Name:          user.Name,
		EmailVerified: user.EmailVerified,
		Status:        user.Status,
	}

	if len(tenantUserID) > 0 && tenantUserID[0] != nil && *tenantUserID[0] != uuid.Nil {
		profile, err := s.tenantUserRepo.FindProfileByID(ctx, *tenantUserID[0])
		if err == nil && profile != nil {
			res.Role = profile.Role
			res.TenantID = &profile.TenantID
			res.TenantUserID = &profile.ID
			if profile.ReferralCode != nil {
				res.ReferralCode = *profile.ReferralCode
			}
			if profile.ParentReferralCode != nil {
				res.ParentReferralCode = *profile.ParentReferralCode
			}
			res.LinkedAt = profile.LinkedAt
			res.IsLinked = profile.Role == entity.RoleF0 || profile.ParentTenantUserID != nil || profile.LinkedAt != nil
		}
	}

	return res, nil
}
