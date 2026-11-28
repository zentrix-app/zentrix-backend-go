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
)

// RefreshToken issues a new token pair and revokes the old refresh token (Token Rotation).
// Replaying an already-revoked refresh token is immediately rejected.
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
	isRevoked, err := store.IsRevoked(ctx, claims.ID)
	if err != nil {
		s.logger.Error("check token revocation failed", logger.Error(err))
		return nil, ErrInternal
	}
	if isRevoked {
		s.logger.Warn("refresh attempted with revoked token")
		return nil, ErrUnauthorized
	}

	var resp *dto.RefreshTokenResponse
	switch claims.TokenType {
	case security.TokenTypeRefresh:
		resp, err = s.refreshUser(ctx, claims.User)
	case security.TokenTypeAdminRefresh:
		resp, err = s.refreshAdmin(ctx, claims.AdminID)
	default:
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}

	// Only the caller that wins the claim on the jti may hand out the new pair.
	claimed, err := store.Claim(ctx, claims.ID, revocationTTL(claims.ExpiresAt))
	if err != nil {
		s.logger.Error("revoke old refresh token during rotation failed", logger.Error(err))
		return nil, ErrInternal
	}
	if !claimed {
		s.logger.Warn("concurrent reuse of a refresh token rejected")
		return nil, ErrUnauthorized
	}
	return resp, nil
}

// revocationTTL keeps a revoked jti until the token would have expired anyway.
func revocationTTL(expiresAt time.Time) time.Duration {
	ttl := time.Until(expiresAt) + time.Minute
	if ttl < time.Minute {
		return time.Minute
	}
	return ttl
}

func (s *authService) refreshUser(ctx context.Context, claims *security.UserTokenClaims) (*dto.RefreshTokenResponse, error) {
	if claims == nil {
		return nil, ErrUnauthorized
	}
	user, err := s.userRepo.FindByIDAnyStatus(ctx, uint64(claims.UserID))
	if errors.Is(err, repository.ErrUserNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		s.logger.Error("refresh: find user failed", logger.Error(err))
		return nil, ErrDBError
	}

	membership, err := s.tenantUserRepo.FindByID(ctx, claims.TenantUserID)
	if errors.Is(err, repository.ErrTenantUserNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		s.logger.Error("refresh: find membership failed", logger.Error(err))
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
		s.logger.Error("refresh: find tenant failed", logger.Error(err))
		return nil, ErrDBError
	}

	if user.Status != entity.UserStatusActive || membership.Status != entity.TenantUserStatusActive || tenant.Status != entity.TenantStatusActive {
		return nil, ErrAccountLocked
	}

	fresh := security.UserTokenClaims{
		UserID:       uint(user.ID),
		TenantID:     tenant.ID,
		TenantUserID: membership.ID,
		Role:         membership.Role,
	}
	return s.issueUserPair(fresh)
}

func (s *authService) refreshAdmin(ctx context.Context, adminID string) (*dto.RefreshTokenResponse, error) {
	id, err := uuid.Parse(adminID)
	if err != nil {
		return nil, ErrUnauthorized
	}
	// FindByID only returns ACTIVE admins, so a disabled admin cannot refresh.
	admin, err := s.adminRepo.FindByID(ctx, id)
	if errors.Is(err, repository.ErrAdminNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		s.logger.Error("refresh: find admin failed", logger.Error(err))
		return nil, ErrDBError
	}

	access, err := s.jwtManager.GenerateAdminAccessToken(admin.ID.String(), admin.Role)
	if err != nil {
		return nil, ErrInternal
	}
	refresh, err := s.jwtManager.GenerateAdminRefreshToken(admin.ID.String(), admin.Role)
	if err != nil {
		return nil, ErrInternal
	}
	return &dto.RefreshTokenResponse{Status: true, AccessToken: access, RefreshToken: refresh}, nil
}

func (s *authService) issueUserPair(claims security.UserTokenClaims) (*dto.RefreshTokenResponse, error) {
	access, err := s.jwtManager.GenerateAccessToken(claims)
	if err != nil {
		s.logger.Error("generate user access token failed", logger.Error(err))
		return nil, ErrInternal
	}
	refresh, err := s.jwtManager.GenerateRefreshToken(claims)
	if err != nil {
		s.logger.Error("generate user refresh token failed", logger.Error(err))
		return nil, ErrInternal
	}
	return &dto.RefreshTokenResponse{Status: true, AccessToken: access, RefreshToken: refresh}, nil
}
