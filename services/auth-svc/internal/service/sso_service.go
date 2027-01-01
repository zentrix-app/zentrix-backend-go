package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
)

// maxDisplayName is the length of tenant_users.display_name and users.name.
const maxDisplayName = 200

// loginRetries covers every row a parallel login or tree sync can take first: the membership, the email and the placeholder.
const loginRetries = 3

// SSOAuthorize returns the broker login URL for a tenant plus the encrypted login ticket.
func (s *authService) SSOAuthorize(ctx context.Context, req *dto.SSOAuthorizeRequest) (*dto.SSOAuthorizeResponse, error) {
	tenant, ssoTenant, err := s.loadSSOTenant(ctx, req.TenantCode)
	if err != nil {
		return nil, err
	}
	if err := s.refuseSharedRedirect(ctx, tenant); err != nil {
		return nil, err
	}

	authURL, ticket, err := s.ssoClient.Authorize(ctx, ssoTenant, req.RedirectURI)
	if err != nil {
		return nil, s.mapSSOError(ctx, err, tenant)
	}
	return &dto.SSOAuthorizeResponse{AuthorizationURL: authURL, LoginTicket: ticket}, nil
}

// SSOLogin redeems the broker authorization code. The user is identified only by
// the verified id_token "sub" within the tenant (TenantUser.ExternalUserUuid),
// never by anything the client sends.
func (s *authService) SSOLogin(ctx context.Context, req *dto.SSOLoginRequest) (*dto.SSOLoginResponse, error) {
	tenant, ssoTenant, err := s.loadSSOTenant(ctx, req.TenantCode)
	if err != nil {
		s.incLogin("user", "failed")
		return nil, err
	}

	if err := s.refuseSharedRedirect(ctx, tenant); err != nil {
		s.incLogin("user", "failed")
		return nil, err
	}
	identity, err := s.ssoClient.Exchange(ctx, ssoTenant, req.Code, req.State, req.LoginTicket, req.Iss)
	if err != nil {
		s.incLogin("user", "failed")
		return nil, s.mapSSOError(ctx, err, tenant)
	}

	user, membership, err := s.resolveSSOUser(ctx, tenant, identity, loginRetries)
	if err != nil {
		s.incLogin("user", "failed")
		return nil, err
	}

	if err := waitPastSessionCutoff(ctx, tenant.SessionsRevokedAt); err != nil {
		s.logger.WithContext(ctx).Error("sso login could not get past the session cut-off", logger.Error(err))
		s.incLogin("user", "error")
		return nil, ErrInternal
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
		s.logger.WithContext(ctx).Error("generate user access token failed", logger.Error(err))
		s.incLogin("user", "error")
		return nil, ErrInternal
	}
	refreshToken, err := s.jwtManager.GenerateRefreshToken(claims)
	if err != nil {
		s.logger.WithContext(ctx).Error("generate user refresh token failed", logger.Error(err))
		s.incLogin("user", "error")
		return nil, ErrInternal
	}

	// Runs after signing: a settings change that commits later also cuts off these tokens.
	if err := s.tenantRepo.ConfirmUnchanged(ctx, tenant); err != nil {
		if errors.Is(err, repository.ErrTenantChanged) {
			s.logger.WithContext(ctx).Warn("tenant settings changed during an sso login", logger.String("tenant", tenant.Code))
			s.incLogin("user", "failed")
			return nil, ErrSSOFailed
		}
		s.logger.WithContext(ctx).Error("confirm tenant failed", logger.Error(err))
		s.incLogin("user", "error")
		return nil, ErrDBError
	}

	s.incLogin("user", "success")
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

// refuseSharedRedirect blocks logins while two brokers share a callback, which would allow an SSO mix-up.
func (s *authService) refuseSharedRedirect(ctx context.Context, tenant *entity.Tenant) error {
	active, err := s.tenantRepo.ActiveSSOCodes(ctx)
	if err != nil {
		s.logger.WithContext(ctx).Error("list active tenants failed", logger.Error(err))
		return ErrDBError
	}
	if others := s.ssoClient.SharedWith(tenant.Code, active); len(others) > 0 {
		s.logger.WithContext(ctx).Error("sso refused: active tenants share a callback, reserve one per tenant in AUTH_SSO_REDIRECT_URIS",
			logger.String("tenant", tenant.Code), logger.String("shared_with", strings.Join(others, ",")))
		return ErrSSORedirectShared
	}
	return nil
}

func (s *authService) loadSSOTenant(ctx context.Context, code string) (*entity.Tenant, sso.Tenant, error) {
	tenant, err := s.tenantRepo.FindByCode(ctx, code)
	if errors.Is(err, repository.ErrTenantNotFound) {
		return nil, sso.Tenant{}, ErrSSOTenantNotFound
	}
	if err != nil {
		s.logger.WithContext(ctx).Error("find tenant failed", logger.Error(err))
		return nil, sso.Tenant{}, ErrDBError
	}
	if tenant.Status != entity.TenantStatusActive || tenant.SsoIssuer == "" || tenant.SsoClientID == "" {
		return nil, sso.Tenant{}, ErrSSOTenantNotFound
	}

	client, err := s.ssoClientOf(ctx, tenant)
	if err != nil {
		return nil, sso.Tenant{}, err
	}
	return tenant, client, nil
}

// ssoClientOf decrypts the tenant's client secret, which is empty for brokers that register Zentrix as a public (PKCE-only) client.
func (s *authService) ssoClientOf(ctx context.Context, tenant *entity.Tenant) (sso.Tenant, error) {
	var clientSecret string
	if tenant.SsoClientSecretEnc != "" {
		if s.secretCipher == nil {
			s.logger.WithContext(ctx).Error("tenant has an encrypted SSO secret but DATA_ENCRYPTION_KEY is not set", logger.String("tenant", tenant.Code))
			return sso.Tenant{}, ErrInternal
		}
		plain, err := s.secretCipher.DecryptWithAAD(tenant.SsoClientSecretEnc, sso.ClientSecretAAD)
		if err != nil {
			s.logger.WithContext(ctx).Error("decrypt tenant SSO secret failed", logger.String("tenant", tenant.Code), logger.Error(err))
			return sso.Tenant{}, ErrInternal
		}
		clientSecret = string(plain)
	}

	return sso.Tenant{
		Code:         tenant.Code,
		ID:           tenant.ID.String(),
		Issuer:       tenant.SsoIssuer,
		ClientID:     tenant.SsoClientID,
		ClientSecret: clientSecret,
	}, nil
}

// resolveSSOUser finds the user behind (tenant, sub). On the first login in this tenant it
// claims the membership the broker's tree created, or provisions an unlinked F2.
func (s *authService) resolveSSOUser(ctx context.Context, tenant *entity.Tenant, identity *sso.Identity, retries int) (*entity.User, *entity.TenantUser, error) {
	now := time.Now().UTC()
	displayName := clipName(identity.Name)
	email := identity.Email
	if contracts.Undeliverable(email) {
		email = "" // Placeholder addresses live there: accepting one would link somebody to an unclaimed client.
	}

	membership, err := s.tenantUserRepo.FindByExternalUUID(ctx, tenant.ID, identity.Subject)
	switch {
	case err == nil:
		user, err := s.userRepo.FindByIDAnyStatus(ctx, membership.UserID)
		if errors.Is(err, repository.ErrUserNotFound) && retries > 0 {
			// A concurrent login just claimed the membership and removed the placeholder.
			return s.resolveSSOUser(ctx, tenant, identity, retries-1)
		}
		if err != nil {
			s.logger.WithContext(ctx).Error("find user of tenant membership failed", logger.Error(err))
			return nil, nil, ErrDBError
		}
		if user.Status != entity.UserStatusActive || membership.Status != entity.TenantUserStatusActive {
			return nil, nil, ErrAccountLocked
		}
		if !contracts.IsUnclaimedEmail(user.Email) {
			s.refreshMember(ctx, tenant, user, membership, email, identity.EmailVerified, displayName, now)
			return user, membership, nil
		}

	case errors.Is(err, repository.ErrTenantUserNotFound):
		membership = nil

	default:
		s.logger.WithContext(ctx).Error("find tenant membership failed", logger.Error(err))
		return nil, nil, ErrDBError
	}

	// First login in this tenant.
	if email == "" {
		return nil, nil, ErrSSOEmailRequired
	}

	user, err := s.userRepo.FindByEmailAnyStatus(ctx, email)
	switch {
	case err == nil:
		// Same person already known from another broker. Only link when this
		// broker vouches for the email, otherwise anyone could claim it.
		if !identity.EmailVerified {
			if retries > 0 {
				// A concurrent first login of this same identity may have just created that user.
				return s.resolveSSOUser(ctx, tenant, identity, retries-1)
			}
			return nil, nil, ErrSSOEmailNotVerified
		}
		if user.Status != entity.UserStatusActive {
			return nil, nil, ErrAccountLocked
		}
	case errors.Is(err, repository.ErrUserNotFound):
		user = &entity.User{
			Name:          displayName,
			Email:         email,
			EmailVerified: identity.EmailVerified,
			Status:        entity.UserStatusActive,
			LastLoginAt:   &now,
		}
	default:
		s.logger.WithContext(ctx).Error("find user by email failed", logger.Error(err))
		return nil, nil, ErrDBError
	}

	save := s.tenantUserRepo.ClaimMembership
	if membership == nil {
		id := uuid.New()
		membership = &entity.TenantUser{
			ID:               id,
			TenantID:         tenant.ID,
			ExternalUserUUID: identity.Subject,
			Role:             entity.RoleF2, // unlinked until the broker places them
			TreePath:         id.String(),
			Status:           entity.TenantUserStatusActive,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		save = s.tenantUserRepo.CreateMembership
	}
	membership.DisplayName = displayName
	if identity.EmailVerified {
		membership.ContactEmail = email
	}
	isNewUser := user.ID == 0
	err = save(ctx, tenant, user, membership)
	if errors.Is(err, repository.ErrTenantChanged) {
		return nil, nil, ErrSSOFailed
	}
	if errors.Is(err, repository.ErrDuplicate) {
		// Either a concurrent first login won the race (retry finds its rows), or
		// this user already has a different sub in this tenant (retry fails again).
		if retries > 0 {
			return s.resolveSSOUser(ctx, tenant, identity, retries-1)
		}
		s.logger.WithContext(ctx).Warn("sso membership conflict", logger.String("tenant", tenant.ID.String()))
		return nil, nil, ErrSSOConflict
	}
	if err != nil {
		s.logger.WithContext(ctx).Error("save sso membership failed", logger.Error(err))
		return nil, nil, ErrDBError
	}
	if !isNewUser {
		if err := s.userRepo.RecordLogin(ctx, user.ID, now, identity.EmailVerified); err != nil {
			s.logger.WithContext(ctx).Warn("record sso login failed", logger.Error(err))
		}
	}
	return user, membership, nil
}

// refreshMember records a returning member's login and takes over the name and email the provider reports now.
func (s *authService) refreshMember(ctx context.Context, tenant *entity.Tenant, user *entity.User, membership *entity.TenantUser, email string, verified bool, displayName string, now time.Time) {
	// users is shared by every broker of this person, so only this membership takes the provider's name.
	if err := s.userRepo.RecordLogin(ctx, user.ID, now, verified && strings.EqualFold(email, user.Email)); err != nil {
		s.logger.WithContext(ctx).Warn("record sso login failed", logger.Error(err))
	}
	if displayName != "" && displayName != membership.DisplayName {
		if err := s.tenantUserRepo.SetDisplayName(ctx, membership.ID, displayName); err != nil {
			s.logger.WithContext(ctx).Warn("update member display name failed", logger.Error(err))
		}
	}
	if verified && email != "" && !strings.EqualFold(email, membership.ContactEmail) {
		if err := s.tenantUserRepo.SetContactEmail(ctx, tenant, membership.ID, email, func(previous string) contracts.MemberNotice {
			return contactEmailNotice(membership, previous, email)
		}); err != nil {
			s.logger.WithContext(ctx).Warn("update member contact email failed", logger.Error(err))
		}
	}
}

// contactEmailNotice goes to the previous address, whose reader may be someone else, so the new one is masked.
func contactEmailNotice(m *entity.TenantUser, previous, next string) contracts.MemberNotice {
	return contracts.MemberNotice{
		TenantID:     m.TenantID,
		TenantUserID: m.ID,
		Kind:         contracts.NoticeContactEmail,
		Title:        "Email nhận thông báo đã thay đổi",
		Message: "Sàn vừa báo email mới của bạn là " + maskEmail(next) + ". Mã xác nhận và thông báo từ nay được gửi tới email mới. " +
			"Nếu bạn không đổi email, hãy liên hệ sàn và bộ phận hỗ trợ ngay.",
		Email: previous,
	}
}

// maskEmail keeps the first character and the domain.
func maskEmail(email string) string {
	local, domain, ok := strings.Cut(email, "@")
	if r := []rune(local); ok && len(r) > 0 {
		return string(r[0]) + "***@" + domain
	}
	return "***"
}

// mapSSOError logs the detailed cause and returns a client-safe error.
func (s *authService) mapSSOError(ctx context.Context, err error, tenant *entity.Tenant) error {
	s.logger.WithContext(ctx).Warn("sso failed", logger.String("tenant", tenant.Code), logger.Error(err))
	switch {
	case errors.Is(err, sso.ErrRedirectNotAllowed):
		return ErrSSORedirectNotAllowed
	case errors.Is(err, sso.ErrTenantNotSSO):
		return ErrSSOTenantNotFound
	case errors.Is(err, sso.ErrInvalidTicket),
		errors.Is(err, sso.ErrStateMismatch),
		errors.Is(err, sso.ErrIssuerMismatch),
		errors.Is(err, sso.ErrTokenExchange),
		errors.Is(err, sso.ErrInvalidIDToken):
		return ErrSSOFailed
	default:
		// OIDC discovery / network failure towards the broker.
		return ErrSSOProviderError
	}
}

// clipName keeps a provider's name within tenant_users.display_name.
func clipName(name string) string {
	if r := []rune(name); len(r) > maxDisplayName {
		return string(r[:maxDisplayName])
	}
	return name
}
