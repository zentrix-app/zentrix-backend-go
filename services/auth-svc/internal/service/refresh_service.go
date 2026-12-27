package service

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
)

const (
	refreshGracePrefix  = "refresh-grace:"
	refreshFamilyPrefix = "refresh-family:"
	// refreshReuseGrace is how long an old token may come back, for example from a second tab, without ending the session.
	refreshReuseGrace = 10 * time.Second
)

// RefreshToken issues a new token pair and revokes the old refresh token (Token Rotation).
// Replaying an already-revoked refresh token is rejected, and ends the whole session after a short grace period.
// Nothing is copied from the old token except the identity: account, membership
// and tenant must still be ACTIVE, and the F0/F1/F2 role is re-read, so a refresh
// also picks up a role change.
func (s *authService) RefreshToken(ctx context.Context, req *dto.RefreshTokenRequest) (*dto.RefreshTokenResponse, error) {
	if req == nil || req.RefreshToken == "" {
		return nil, ErrUnauthorized
	}
	claims, err := s.jwtManager.ParseRefreshToken(req.RefreshToken)
	if err != nil {
		return nil, ErrUnauthorized
	}

	store := s.getTokenStore()
	ended, err := store.IsRevoked(ctx, refreshFamilyPrefix+claims.SessionID)
	if err != nil {
		s.logger.WithContext(ctx).Error("check session revocation failed", logger.Error(err))
		return nil, ErrInternal
	}
	if ended {
		return nil, ErrUnauthorized
	}
	isRevoked, err := store.IsRevoked(ctx, claims.ID)
	if err != nil {
		s.logger.WithContext(ctx).Error("check token revocation failed", logger.Error(err))
		return nil, ErrInternal
	}
	if isRevoked {
		s.endReusedSession(ctx, claims)
		return nil, ErrUnauthorized
	}

	var resp *dto.RefreshTokenResponse
	switch claims.TokenType {
	case security.TokenTypeRefresh:
		resp, err = s.refreshUser(ctx, claims)
	case security.TokenTypeAdminRefresh:
		resp, err = s.refreshAdmin(ctx, claims)
	default:
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}

	// Written before the claim, so a parallel refresh that sees the claim also sees the grace period.
	if err := store.Revoke(ctx, refreshGracePrefix+claims.ID, refreshReuseGrace); err != nil {
		s.logger.WithContext(ctx).Error("start refresh grace period failed", logger.Error(err))
		return nil, ErrInternal
	}
	// Only the caller that wins the claim on the jti may hand out the new pair.
	claimed, err := store.Claim(ctx, claims.ID, revocationTTL(claims.ExpiresAt))
	if err != nil {
		s.logger.WithContext(ctx).Error("revoke old refresh token during rotation failed", logger.Error(err))
		return nil, ErrInternal
	}
	if !claimed {
		s.logger.WithContext(ctx).Warn("concurrent reuse of a refresh token rejected")
		return nil, ErrUnauthorized
	}
	return resp, nil
}

// endReusedSession revokes every token of the login when an already rotated token comes back late.
func (s *authService) endReusedSession(ctx context.Context, claims *security.RefreshClaims) {
	inGrace, err := s.getTokenStore().IsRevoked(ctx, refreshGracePrefix+claims.ID)
	if err != nil || inGrace {
		s.logger.WithContext(ctx).Warn("refresh attempted with a rotated token", logger.Bool("in_grace", inGrace))
		return
	}
	s.logger.WithContext(ctx).Warn("refresh token reuse: session revoked", logger.String("session_id", claims.SessionID), logger.String("admin_id", claims.AdminID))
	if err := s.revokeSession(ctx, claims); err != nil {
		s.logger.WithContext(ctx).Error("revoke reused session failed", logger.Error(err))
	}
}

// revokeSession outlives the newest token the session can hold.
func (s *authService) revokeSession(ctx context.Context, claims *security.RefreshClaims) error {
	lifetime := DefaultTokenRevocationTTL
	if !claims.IssuedAt.IsZero() {
		lifetime = claims.ExpiresAt.Sub(claims.IssuedAt)
	}
	return s.getTokenStore().Revoke(ctx, refreshFamilyPrefix+claims.SessionID, lifetime+time.Minute)
}

// revocationTTL keeps a revoked jti until the token would have expired anyway.
func revocationTTL(expiresAt time.Time) time.Duration {
	ttl := time.Until(expiresAt) + time.Minute
	if ttl < time.Minute {
		return time.Minute
	}
	return ttl
}

func (s *authService) refreshUser(ctx context.Context, refresh *security.RefreshClaims) (*dto.RefreshTokenResponse, error) {
	claims := refresh.User
	if claims == nil {
		return nil, ErrUnauthorized
	}
	user, err := s.userRepo.FindByIDAnyStatus(ctx, uint64(claims.UserID))
	if errors.Is(err, repository.ErrUserNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		s.logger.WithContext(ctx).Error("refresh: find user failed", logger.Error(err))
		return nil, ErrDBError
	}

	membership, err := s.tenantUserRepo.FindByID(ctx, claims.TenantUserID)
	if errors.Is(err, repository.ErrTenantUserNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		s.logger.WithContext(ctx).Error("refresh: find membership failed", logger.Error(err))
		return nil, ErrDBError
	}
	if membership.UserID != user.ID || membership.TenantID != claims.TenantID {
		return nil, ErrUnauthorized
	}

	tenant, err := s.tenantRepo.FindByID(ctx, claims.TenantID)
	if errors.Is(err, repository.ErrTenantNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		s.logger.WithContext(ctx).Error("refresh: find tenant failed", logger.Error(err))
		return nil, ErrDBError
	}

	if user.Status != entity.UserStatusActive || membership.Status != entity.TenantUserStatusActive || tenant.Status != entity.TenantStatusActive {
		return nil, ErrAccountLocked
	}

	if adminaccess.TokenRevoked(refresh.IssuedAt, tenant.SessionsRevokedAt) {
		return nil, ErrUnauthorized
	}

	fresh := security.UserTokenClaims{
		UserID:       uint(user.ID),
		TenantID:     tenant.ID,
		TenantUserID: membership.ID,
		Role:         membership.Role,
		SessionID:    refresh.SessionID,
	}
	pair, err := s.issueUserPair(ctx, fresh)
	if err != nil {
		return nil, err
	}
	// Runs after signing: an SSO settings change that committed meanwhile wins.
	if err := s.tenantRepo.ConfirmUnchanged(ctx, tenant); err != nil {
		if errors.Is(err, repository.ErrTenantChanged) {
			return nil, ErrUnauthorized
		}
		s.logger.WithContext(ctx).Error("refresh: confirm tenant failed", logger.Error(err))
		return nil, ErrDBError
	}
	return pair, nil
}

func (s *authService) refreshAdmin(ctx context.Context, claims *security.RefreshClaims) (*dto.RefreshTokenResponse, error) {
	id, err := uuid.Parse(claims.AdminID)
	if err != nil {
		return nil, ErrUnauthorized
	}
	// FindByID only returns ACTIVE admins, so a disabled admin cannot refresh.
	admin, err := s.adminRepo.FindByID(ctx, id)
	if errors.Is(err, repository.ErrAdminNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		s.logger.WithContext(ctx).Error("refresh: find admin failed", logger.Error(err))
		return nil, ErrDBError
	}
	if adminaccess.TokenRevoked(claims.IssuedAt, admin.SessionsRevokedAt) {
		s.logger.WithContext(ctx).Warn("refresh attempted with a revoked admin session", logger.String("admin_id", claims.AdminID))
		return nil, ErrUnauthorized
	}

	access, err := s.jwtManager.GenerateAdminAccessToken(admin.ID.String(), admin.Role)
	if err != nil {
		return nil, ErrInternal
	}
	refresh, err := s.jwtManager.GenerateAdminRefreshToken(admin.ID.String(), admin.Role, claims.SessionID)
	if err != nil {
		return nil, ErrInternal
	}
	// Runs after signing: a reset or disable that committed meanwhile wins.
	if err := s.adminRepo.ConfirmActive(ctx, admin); err != nil {
		if errors.Is(err, repository.ErrAdminNotFound) {
			return nil, ErrUnauthorized
		}
		s.logger.WithContext(ctx).Error("refresh: confirm admin failed", logger.Error(err))
		return nil, ErrDBError
	}
	return &dto.RefreshTokenResponse{Status: true, AccessToken: access, RefreshToken: refresh}, nil
}

func (s *authService) issueUserPair(ctx context.Context, claims security.UserTokenClaims) (*dto.RefreshTokenResponse, error) {
	access, err := s.jwtManager.GenerateAccessToken(claims)
	if err != nil {
		s.logger.WithContext(ctx).Error("generate user access token failed", logger.Error(err))
		return nil, ErrInternal
	}
	refresh, err := s.jwtManager.GenerateRefreshToken(claims)
	if err != nil {
		s.logger.WithContext(ctx).Error("generate user refresh token failed", logger.Error(err))
		return nil, ErrInternal
	}
	return &dto.RefreshTokenResponse{Status: true, AccessToken: access, RefreshToken: refresh}, nil
}
