package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
)

// SSOAuthorize returns the broker login URL for a tenant plus the encrypted login ticket.
func (s *authService) SSOAuthorize(ctx context.Context, req *dto.SSOAuthorizeRequest) (*dto.SSOAuthorizeResponse, error) {
	tenant, ssoTenant, err := s.loadSSOTenant(ctx, req.TenantCode)
	if err != nil {
		return nil, err
	}

	authURL, ticket, err := s.ssoClient.Authorize(ctx, ssoTenant, req.RedirectURI)
	if err != nil {
		return nil, s.mapSSOError(err, tenant)
	}
	return &dto.SSOAuthorizeResponse{AuthorizationURL: authURL, LoginTicket: ticket}, nil
}

// SSOLogin redeems the broker authorization code. The user is identified only by
// the verified id_token "sub" within the tenant (TenantUser.ExternalUserUuid),
// never by anything the client sends.
func (s *authService) SSOLogin(ctx context.Context, req *dto.SSOLoginRequest) (*dto.SSOLoginResponse, error) {
	tenant, ssoTenant, err := s.loadSSOTenant(ctx, req.TenantCode)
	if err != nil {
		return nil, err
	}

	identity, err := s.ssoClient.Exchange(ctx, ssoTenant, req.Code, req.State, req.LoginTicket)
	if err != nil {
		return nil, s.mapSSOError(err, tenant)
	}

	user, membership, err := s.resolveSSOUser(ctx, tenant.ID, identity, true)
	if err != nil {
		return nil, err
	}

	// The token is scoped to the tenant the user logged in through.
	claims := security.UserTokenClaims{
		UserID:       uint(user.ID),
		TenantID:     tenant.ID,
		TenantUserID: membership.ID,
		Role:         membership.Role,
	}
	accessToken, err := s.jwtManager.GenerateAccessToken(claims)
	if err != nil {
		s.logger.Error("generate user access token failed", logger.Error(err))
		return nil, ErrInternal
	}
	refreshToken, err := s.jwtManager.GenerateRefreshToken(claims)
	if err != nil {
		s.logger.Error("generate user refresh token failed", logger.Error(err))
		return nil, ErrInternal
	}

	return &dto.SSOLoginResponse{
		Status:       true,
		UserID:       user.ID,
		Email:        user.Email,
		TenantID:     tenant.ID,
		TenantUserID: membership.ID,
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
	}, nil
}

func (s *authService) loadSSOTenant(ctx context.Context, code string) (*entity.Tenant, sso.Tenant, error) {
	tenant, err := s.tenantRepo.FindByCode(ctx, code)
	if errors.Is(err, repository.ErrTenantNotFound) {
		return nil, sso.Tenant{}, ErrSSOTenantNotFound
	}
	if err != nil {
		s.logger.Error("find tenant failed", logger.Error(err))
		return nil, sso.Tenant{}, ErrDBError
	}
	if tenant.Status != entity.TenantStatusActive || tenant.SsoIssuer == "" || tenant.SsoClientID == "" {
		return nil, sso.Tenant{}, ErrSSOTenantNotFound
	}

	// An empty secret is allowed for brokers that register Zentrix as a public (PKCE-only) client.
	var clientSecret string
	if tenant.SsoClientSecretEnc != "" {
		if s.secretCipher == nil {
			s.logger.Error("tenant has an encrypted SSO secret but DATA_ENCRYPTION_KEY is not set", logger.String("tenant", tenant.Code))
			return nil, sso.Tenant{}, ErrInternal
		}
		plain, err := s.secretCipher.DecryptWithAAD(tenant.SsoClientSecretEnc, sso.ClientSecretAAD)
		if err != nil {
			s.logger.Error("decrypt tenant SSO secret failed", logger.String("tenant", tenant.Code), logger.Error(err))
			return nil, sso.Tenant{}, ErrInternal
		}
		clientSecret = string(plain)
	}

	return tenant, sso.Tenant{
		ID:           tenant.ID.String(),
		Issuer:       tenant.SsoIssuer,
		ClientID:     tenant.SsoClientID,
		ClientSecret: clientSecret,
	}, nil
}

// ResolveSSOUser provides access to resolveSSOUser for concurrency and race testing.
func ResolveSSOUser(svc AuthService, ctx context.Context, tenantID uuid.UUID, identity *sso.Identity, retry bool) (*entity.User, *entity.TenantUser, error) {
	if a, ok := svc.(*authService); ok {
		return a.resolveSSOUser(ctx, tenantID, identity, retry)
	}
	return nil, nil, errors.New("unsupported auth service implementation")
}

// resolveSSOUser finds the user behind (tenant, sub), or provisions the user and
// an unlinked F2 membership on first login in this tenant.
func (s *authService) resolveSSOUser(ctx context.Context, tenantID uuid.UUID, identity *sso.Identity, retry bool) (*entity.User, *entity.TenantUser, error) {
	now := time.Now().UTC()

	membership, err := s.tenantUserRepo.FindByExternalUUID(ctx, tenantID, identity.Subject)
	switch {
	case err == nil:
		user, err := s.userRepo.FindByIDAnyStatus(ctx, membership.UserID)
		if err != nil {
			s.logger.Error("find user of tenant membership failed", logger.Error(err))
			return nil, nil, ErrDBError
		}
		if user.Status != entity.UserStatusActive || membership.Status != entity.TenantUserStatusActive {
			return nil, nil, ErrAccountLocked
		}
		// The email is the account key across brokers, so a broker-side email
		// change is not copied here; only the display data is refreshed.
		user.LastLoginAt = &now
		if identity.Name != "" {
			user.Name = identity.Name
		}
		if identity.EmailVerified && strings.EqualFold(identity.Email, user.Email) {
			user.EmailVerified = true
		}
		if err := s.userRepo.Update(ctx, user); err != nil {
			s.logger.Warn("update user on sso login failed", logger.Error(err))
		}
		return user, membership, nil

	case !errors.Is(err, repository.ErrTenantUserNotFound):
		s.logger.Error("find tenant membership failed", logger.Error(err))
		return nil, nil, ErrDBError
	}

	// First login in this tenant.
	if identity.Email == "" {
		return nil, nil, ErrSSOEmailRequired
	}

	user, err := s.userRepo.FindByEmailAnyStatus(ctx, identity.Email)
	switch {
	case err == nil:
		// Same person already known from another broker. Only link when this
		// broker vouches for the email, otherwise anyone could claim it.
		if !identity.EmailVerified {
			return nil, nil, ErrSSOEmailNotVerified
		}
		if user.Status != entity.UserStatusActive {
			return nil, nil, ErrAccountLocked
		}
		user.LastLoginAt = &now
	case errors.Is(err, repository.ErrUserNotFound):
		user = &entity.User{
			Name:          identity.Name,
			Email:         identity.Email,
			EmailVerified: identity.EmailVerified,
			Status:        entity.UserStatusActive,
			LastLoginAt:   &now,
		}
	default:
		s.logger.Error("find user by email failed", logger.Error(err))
		return nil, nil, ErrDBError
	}

	id := uuid.New()
	membership = &entity.TenantUser{
		ID:               id,
		TenantID:         tenantID,
		ExternalUserUUID: identity.Subject,
		Role:             entity.RoleF2, // unlinked until a referral code is entered
		TreePath:         id.String(),
		Status:           entity.TenantUserStatusActive,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	isNewUser := user.ID == 0
	err = s.tenantUserRepo.CreateMembership(ctx, user, membership)
	if errors.Is(err, repository.ErrDuplicate) {
		// Either a concurrent first login won the race (retry finds its rows), or
		// this user already has a different sub in this tenant (retry fails again).
		if retry {
			return s.resolveSSOUser(ctx, tenantID, identity, false)
		}
		s.logger.Warn("sso membership conflict", logger.String("tenant", tenantID.String()))
		return nil, nil, ErrSSOConflict
	}
	if err != nil {
		s.logger.Error("create sso membership failed", logger.Error(err))
		return nil, nil, ErrDBError
	}
	if !isNewUser {
		if err := s.userRepo.Update(ctx, user); err != nil {
			s.logger.Warn("update user on sso login failed", logger.Error(err))
		}
	}
	return user, membership, nil
}

// mapSSOError logs the detailed cause and returns a client-safe error.
func (s *authService) mapSSOError(err error, tenant *entity.Tenant) error {
	s.logger.Warn("sso failed", logger.String("tenant", tenant.Code), logger.Error(err))
	switch {
	case errors.Is(err, sso.ErrRedirectNotAllowed):
		return ErrSSORedirectNotAllowed
	case errors.Is(err, sso.ErrTenantNotSSO):
		return ErrSSOTenantNotFound
	case errors.Is(err, sso.ErrInvalidTicket),
		errors.Is(err, sso.ErrStateMismatch),
		errors.Is(err, sso.ErrTokenExchange),
		errors.Is(err, sso.ErrInvalidIDToken):
		return ErrSSOFailed
	default:
		// OIDC discovery / network failure towards the broker.
		return ErrSSOProviderError
	}
}
