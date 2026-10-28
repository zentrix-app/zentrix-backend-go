package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	_const "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/const"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
)

const (
	statusActive = "ACTIVE"
	roleF2       = "F2"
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
		return nil, errors.New(_const.CodeInternalError.Message())
	}
	refreshToken, err := s.jwtManager.GenerateRefreshToken(claims)
	if err != nil {
		s.logger.Error("generate user refresh token failed", logger.Error(err))
		return nil, errors.New(_const.CodeInternalError.Message())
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
	tenant, err := s.ssoRepo.FindTenantByCode(ctx, code)
	if errors.Is(err, repository.ErrTenantNotFound) {
		return nil, sso.Tenant{}, errors.New(_const.CodeSSOTenantNotFound.Message())
	}
	if err != nil {
		s.logger.Error("find tenant failed", logger.Error(err))
		return nil, sso.Tenant{}, errors.New(_const.CodeDBError.Message())
	}
	if tenant.Status != statusActive || tenant.SsoIssuer == "" || tenant.SsoClientID == "" {
		return nil, sso.Tenant{}, errors.New(_const.CodeSSOTenantNotFound.Message())
	}

	// An empty secret is allowed for brokers that register Zentrix as a public (PKCE-only) client.
	var clientSecret string
	if tenant.SsoClientSecretEnc != "" {
		if s.secretCipher == nil {
			s.logger.Error("tenant has an encrypted SSO secret but DATA_ENCRYPTION_KEY is not set", logger.String("tenant", tenant.Code))
			return nil, sso.Tenant{}, errors.New(_const.CodeInternalError.Message())
		}
		plain, err := s.secretCipher.DecryptWithAAD(tenant.SsoClientSecretEnc, sso.ClientSecretAAD)
		if err != nil {
			s.logger.Error("decrypt tenant SSO secret failed", logger.String("tenant", tenant.Code), logger.Error(err))
			return nil, sso.Tenant{}, errors.New(_const.CodeInternalError.Message())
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

// resolveSSOUser finds the user behind (tenant, sub), or provisions the user and
// an unlinked F2 membership on first login in this tenant.
func (s *authService) resolveSSOUser(ctx context.Context, tenantID uuid.UUID, identity *sso.Identity, retry bool) (*entity.User, *entity.TenantUser, error) {
	now := time.Now().UTC()

	membership, err := s.ssoRepo.FindTenantUserByExternalUUID(ctx, tenantID, identity.Subject)
	switch {
	case err == nil:
		user, err := s.ssoRepo.FindUserByIDAnyStatus(ctx, membership.UserID)
		if err != nil {
			s.logger.Error("find user of tenant membership failed", logger.Error(err))
			return nil, nil, errors.New(_const.CodeDBError.Message())
		}
		if user.Status != statusActive || membership.Status != statusActive {
			return nil, nil, errors.New(_const.CodeLockingAccount.Message())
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
		return nil, nil, errors.New(_const.CodeDBError.Message())
	}

	// First login in this tenant.
	if identity.Email == "" {
		return nil, nil, errors.New(_const.CodeSSOEmailRequired.Message())
	}

	user, err := s.ssoRepo.FindUserByEmailAnyStatus(ctx, identity.Email)
	switch {
	case err == nil:
		// Same person already known from another broker. Only link when this
		// broker vouches for the email, otherwise anyone could claim it.
		if !identity.EmailVerified {
			return nil, nil, errors.New(_const.CodeSSOEmailNotVerified.Message())
		}
		if user.Status != statusActive {
			return nil, nil, errors.New(_const.CodeLockingAccount.Message())
		}
		user.LastLoginAt = &now
	case errors.Is(err, repository.ErrUserNotFound):
		user = &entity.User{
			Name:          identity.Name,
			Email:         identity.Email,
			EmailVerified: identity.EmailVerified,
			Status:        statusActive,
			LastLoginAt:   &now,
		}
	default:
		s.logger.Error("find user by email failed", logger.Error(err))
		return nil, nil, errors.New(_const.CodeDBError.Message())
	}

	id := uuid.New()
	membership = &entity.TenantUser{
		ID:               id,
		TenantID:         tenantID,
		ExternalUserUUID: identity.Subject,
		Role:             roleF2, // unlinked until a referral code is entered
		TreePath:         id.String(),
		Status:           statusActive,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	isNewUser := user.ID == 0
	err = s.ssoRepo.CreateMembership(ctx, user, membership)
	if errors.Is(err, repository.ErrDuplicate) {
		// Either a concurrent first login won the race (retry finds its rows), or
		// this user already has a different sub in this tenant (retry fails again).
		if retry {
			return s.resolveSSOUser(ctx, tenantID, identity, false)
		}
		s.logger.Warn("sso membership conflict", logger.String("tenant", tenantID.String()))
		return nil, nil, errors.New(_const.CodeSSOConflict.Message())
	}
	if err != nil {
		s.logger.Error("create sso membership failed", logger.Error(err))
		return nil, nil, errors.New(_const.CodeDBError.Message())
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
		return errors.New(_const.CodeSSORedirectNotAllowed.Message())
	case errors.Is(err, sso.ErrTenantNotSSO):
		return errors.New(_const.CodeSSOTenantNotFound.Message())
	case errors.Is(err, sso.ErrInvalidTicket),
		errors.Is(err, sso.ErrStateMismatch),
		errors.Is(err, sso.ErrTokenExchange),
		errors.Is(err, sso.ErrInvalidIDToken):
		return errors.New(_const.CodeSSOFailed.Message())
	default:
		// OIDC discovery / network failure towards the broker.
		return errors.New(_const.CodeSSOProviderError.Message())
	}
}
