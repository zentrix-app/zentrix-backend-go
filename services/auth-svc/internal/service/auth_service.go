package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
	"golang.org/x/crypto/bcrypt"
)

// AuthService defines the business operations for authentication and user accounts.
type AuthService interface {
	AdminLogin(ctx context.Context, req *dto.AdminLoginRequest) (*dto.AdminLoginResponse, error)
	AdminLoginMethod() dto.AdminLoginMethod
	RequestAdminLoginCode(ctx context.Context, req *dto.AdminLoginCodeRequest) (*dto.AdminLoginCodeResponse, error)
	VerifyAdminLoginCode(ctx context.Context, req *dto.AdminLoginVerifyRequest) (*dto.AdminLoginResponse, error)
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
	// allowMissingAdminTOTP lets admins without an enrolled secret log in (local/development only).
	allowMissingAdminTOTP bool
	// loginEmails, when set, are the only admins and they sign in with an emailed code.
	loginEmails []string
	sendEmail   SendEmail
	loginTotal  *prometheus.CounterVec
}

// Option configures optional AuthService behaviour.
type Option func(*authService)

// WithTokenStore sets the store used for refresh rotation, logout and TOTP replay.
func WithTokenStore(ts TokenStore) Option {
	return func(s *authService) {
		if ts != nil {
			s.tokenStore = ts
		}
	}
}

// WithAllowMissingAdminTOTP skips 2FA for admins without a TOTP secret; never enable outside local envs.
func WithAllowMissingAdminTOTP(allow bool) Option {
	return func(s *authService) { s.allowMissingAdminTOTP = allow }
}

// WithMetrics attaches Prometheus collectors to AuthService.
func WithMetrics(m *telemetry.Metrics) Option {
	return func(s *authService) {
		if m == nil {
			return
		}
		s.loginTotal = m.GetOrCreateCounterVec(prometheus.CounterOpts{
			Name: "zentrix_auth_login_total",
			Help: "Total login attempts partitioned by type (user, admin) and status.",
		}, []string{"type", "status"})
		for _, typ := range []string{"user", "admin"} {
			for _, st := range []string{"success", "failed"} {
				s.loginTotal.WithLabelValues(typ, st)
			}
		}
	}
}

func (s *authService) incLogin(loginType, status string) {
	if s.loginTotal != nil {
		s.loginTotal.WithLabelValues(loginType, status).Inc()
	}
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
	opts ...Option,
) AuthService {
	s := &authService{
		userRepo:       userRepo,
		adminRepo:      adminRepo,
		tenantRepo:     tenantRepo,
		tenantUserRepo: tenantUserRepo,
		ssoClient:      ssoClient,
		secretCipher:   secretCipher,
		jwtManager:     jwtManager,
		logger:         log,
	}
	for _, opt := range opts {
		opt(s)
	}
	if s.tokenStore == nil {
		s.tokenStore = NewInMemoryTokenStore()
	}
	return s
}

// Logout revokes the refresh token by its jti, so any re-encoding of it is revoked too.
func (s *authService) Logout(ctx context.Context, req *dto.LogoutRequest) error {
	if req == nil || req.RefreshToken == "" {
		return ErrBadRequest
	}
	claims, err := s.jwtManager.ParseRefreshToken(req.RefreshToken)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return nil
		}
		return ErrUnauthorized
	}
	if err := s.getTokenStore().Revoke(ctx, claims.ID, revocationTTL(claims.ExpiresAt)); err != nil {
		s.logger.WithContext(ctx).Error("logout: revoke refresh token failed", logger.Error(err))
		return ErrInternal
	}
	if err := s.revokeSession(ctx, claims); err != nil {
		s.logger.WithContext(ctx).Error("logout: revoke session failed", logger.Error(err))
		return ErrInternal
	}
	return nil
}

// dummyPasswordHash lets unknown emails cost one bcrypt compare, like known ones.
var dummyPasswordHash = sync.OnceValue(func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte("zentrix-unknown-admin"), bcrypt.DefaultCost)
	return h
})

// AdminLogin requires email + password + TOTP; every credential failure is ErrInvalidCredentials.
func (s *authService) AdminLogin(ctx context.Context, req *dto.AdminLoginRequest) (*dto.AdminLoginResponse, error) {
	if req == nil {
		return nil, ErrBadRequest
	}
	if s.AdminLoginMethod() != dto.AdminLoginPassword {
		return nil, ErrPasswordLoginOff
	}
	key := loginAttemptKey(req.Email)
	if err := s.reserveAttempt(ctx, key); err != nil {
		var throttled *ThrottledError
		if errors.As(err, &throttled) {
			s.logger.WithContext(ctx).Warn("admin login throttled due to repeated failures", logger.String("email", req.Email))
			s.incLogin("admin", "throttled")
			return nil, err
		}
		s.incLogin("admin", "error")
		return nil, err
	}

	admin, err := s.adminRepo.FindByEmail(ctx, req.Email)
	if err != nil {
		if errors.Is(err, repository.ErrAdminNotFound) {
			_ = bcrypt.CompareHashAndPassword(dummyPasswordHash(), []byte(req.Password))
			s.incLogin("admin", "failed")
			return nil, ErrInvalidCredentials
		}
		s.releaseAttempt(ctx, key)
		s.logger.WithContext(ctx).Error("find admin by email failed", logger.Error(err))
		s.incLogin("admin", "error")
		return nil, ErrDBError
	}

	if err := bcrypt.CompareHashAndPassword([]byte(admin.PasswordHash), []byte(req.Password)); err != nil {
		s.incLogin("admin", "failed")
		return nil, ErrInvalidCredentials
	}
	if err := s.verifyAdminTOTP(ctx, admin, req.TotpCode); err != nil {
		if !errors.Is(err, ErrInvalidCredentials) {
			s.releaseAttempt(ctx, key)
		}
		s.incLogin("admin", "failed")
		return nil, err
	}
	if admin.Status != entity.AdminStatusActive {
		s.releaseAttempt(ctx, key)
		s.incLogin("admin", "locked")
		return nil, ErrAccountLocked
	}
	s.clearAttempts(ctx, key)
	return s.startAdminSession(ctx, admin)
}

// startAdminSession issues the tokens of an admin whose credentials were just checked.
func (s *authService) startAdminSession(ctx context.Context, admin *entity.Admin) (*dto.AdminLoginResponse, error) {
	now := time.Now().UTC()
	if err := waitPastSessionCutoff(ctx, admin.SessionsRevokedAt); err != nil {
		s.logger.WithContext(ctx).Error("admin login could not get past the session cut-off", logger.Error(err))
		s.incLogin("admin", "error")
		return nil, ErrInternal
	}

	accessToken, err := s.jwtManager.GenerateAdminAccessToken(admin.ID.String(), admin.Role)
	if err != nil {
		s.logger.WithContext(ctx).Error("generate admin access token failed", logger.Error(err))
		s.incLogin("admin", "error")
		return nil, ErrInternal
	}
	refreshToken, err := s.jwtManager.GenerateAdminRefreshToken(admin.ID.String(), admin.Role)
	if err != nil {
		s.logger.WithContext(ctx).Error("generate admin refresh token failed", logger.Error(err))
		s.incLogin("admin", "error")
		return nil, ErrInternal
	}

	// Runs after signing, so a reset or disable that commits later also cuts off these tokens.
	if err := s.adminRepo.TouchLogin(ctx, admin, now); err != nil {
		if errors.Is(err, repository.ErrAdminNotFound) {
			s.incLogin("admin", "failed")
			return nil, ErrInvalidCredentials
		}
		s.logger.WithContext(ctx).Error("record admin login failed", logger.Error(err))
		s.incLogin("admin", "error")
		return nil, ErrDBError
	}

	s.incLogin("admin", "success")
	return &dto.AdminLoginResponse{
		Status:       true,
		AdminID:      admin.ID,
		Role:         admin.Role,
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
	}, nil
}

// Login is the deprecated password endpoint and never issues tokens (admins: /auth/admin/login, users: SSO).
func (s *authService) Login(ctx context.Context, req *dto.LoginRequest) (*dto.LoginResponse, error) {
	return nil, ErrLegacyLoginDisabled
}

func (s *authService) GetProfile(ctx context.Context, userID uint, tenantUserID ...*uuid.UUID) (*dto.GetProfileResponse, error) {
	user, err := s.userRepo.FindByID(ctx, uint64(userID))
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			return nil, ErrUserNotFound
		}
		s.logger.WithContext(ctx).Error("find user by id failed", logger.Error(err))
		return nil, ErrDBError
	}

	res := &dto.GetProfileResponse{
		ID:            user.ID,
		Email:         user.Email,
		EmailVerified: user.EmailVerified,
		Status:        user.Status,
	}

	if len(tenantUserID) > 0 && tenantUserID[0] != nil && *tenantUserID[0] != uuid.Nil {
		profile, err := s.tenantUserRepo.FindProfileByID(ctx, *tenantUserID[0])
		if err == nil && profile != nil {
			res.Role = profile.Role
			// Never users.name: another broker may have supplied it.
			res.Name = profile.DisplayName
			res.TenantID = &profile.TenantID
			res.TenantCode = profile.TenantCode
			res.TenantName = profile.TenantName
			res.TenantUserID = &profile.ID
			res.LinkedAt = profile.LinkedAt
			res.IsLinked = profile.Role == entity.RoleF0 || profile.ParentTenantUserID != nil
		}
	}

	return res, nil
}
