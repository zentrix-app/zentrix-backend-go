package service

import (
	"context"
	"errors"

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

	// 1. Check if token has been revoked in token store
	isRevoked, err := s.getTokenStore().IsRevoked(ctx, req.RefreshToken)
	if err != nil {
		s.logger.Error("check token revocation failed", logger.Error(err))
		return nil, ErrInternal
	}
	if isRevoked {
		s.logger.Warn("refresh attempted with revoked token")
		return nil, ErrUnauthorized
	}

	tokenType, err := s.jwtManager.TokenType(req.RefreshToken)
	if err != nil {
		return nil, ErrUnauthorized
	}

	var resp *dto.RefreshTokenResponse
	switch tokenType {
	case security.TokenTypeRefresh:
		resp, err = s.refreshUser(ctx, req.RefreshToken)
	case security.TokenTypeAdminRefresh:
		resp, err = s.refreshAdmin(ctx, req.RefreshToken)
	default:
		// Access tokens are not accepted here.
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}

	// 2. Token Rotation: Revoke old refresh token so it cannot be reused
	if rerr := s.getTokenStore().Revoke(ctx, req.RefreshToken, DefaultTokenRevocationTTL); rerr != nil {
		s.logger.Warn("failed to revoke old refresh token during rotation", logger.Error(rerr))
	}

	return resp, nil
}

func (s *authService) refreshUser(ctx context.Context, token string) (*dto.RefreshTokenResponse, error) {
	claims, err := s.jwtManager.ExtractRefreshUser(token)
	if err != nil {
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

func (s *authService) refreshAdmin(ctx context.Context, token string) (*dto.RefreshTokenResponse, error) {
	adminID, _, err := s.jwtManager.ExtractAdminRefreshClaims(token)
	if err != nil {
		return nil, ErrUnauthorized
	}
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
