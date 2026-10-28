package service

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	_const "github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/const"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
)

// RefreshToken issues a new token pair. Nothing is copied from the old token
// except the identity: account, membership and tenant must still be ACTIVE,
// and the F0/F1/F2 role is re-read, so a refresh also picks up a role change.
//
// Refresh tokens are not stored, so they cannot be revoked one by one; a
// locked user or suspended membership is cut off at the next refresh instead.
func (s *authService) RefreshToken(ctx context.Context, req *dto.RefreshTokenRequest) (*dto.RefreshTokenResponse, error) {
	unauthorized := errors.New(_const.CodeUnauthorized.Message())

	tokenType, err := s.jwtManager.TokenType(req.RefreshToken)
	if err != nil {
		return nil, unauthorized
	}

	switch tokenType {
	case security.TokenTypeRefresh:
		return s.refreshUser(ctx, req.RefreshToken)
	case security.TokenTypeAdminRefresh:
		return s.refreshAdmin(ctx, req.RefreshToken)
	default:
		// Access tokens are not accepted here.
		return nil, unauthorized
	}
}

func (s *authService) refreshUser(ctx context.Context, token string) (*dto.RefreshTokenResponse, error) {
	unauthorized := errors.New(_const.CodeUnauthorized.Message())
	locked := errors.New(_const.CodeLockingAccount.Message())

	claims, err := s.jwtManager.ExtractRefreshUser(token)
	if err != nil {
		return nil, unauthorized
	}

	user, err := s.ssoRepo.FindUserByIDAnyStatus(ctx, uint64(claims.UserID))
	if errors.Is(err, repository.ErrUserNotFound) {
		return nil, unauthorized
	}
	if err != nil {
		s.logger.Error("refresh: find user failed", logger.Error(err))
		return nil, errors.New(_const.CodeDBError.Message())
	}

	membership, err := s.ssoRepo.FindTenantUserByID(ctx, claims.TenantUserID)
	if errors.Is(err, repository.ErrTenantUserNotFound) {
		return nil, unauthorized
	}
	if err != nil {
		s.logger.Error("refresh: find membership failed", logger.Error(err))
		return nil, errors.New(_const.CodeDBError.Message())
	}
	if membership.UserID != user.ID || membership.TenantID != claims.TenantID {
		return nil, unauthorized
	}

	tenant, err := s.ssoRepo.FindTenantByID(ctx, claims.TenantID)
	if errors.Is(err, repository.ErrTenantNotFound) {
		return nil, unauthorized
	}
	if err != nil {
		s.logger.Error("refresh: find tenant failed", logger.Error(err))
		return nil, errors.New(_const.CodeDBError.Message())
	}

	if user.Status != statusActive || membership.Status != statusActive || tenant.Status != statusActive {
		return nil, locked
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
	unauthorized := errors.New(_const.CodeUnauthorized.Message())

	adminID, _, err := s.jwtManager.ExtractAdminRefreshClaims(token)
	if err != nil {
		return nil, unauthorized
	}
	id, err := uuid.Parse(adminID)
	if err != nil {
		return nil, unauthorized
	}
	// FindByID only returns ACTIVE admins, so a disabled admin cannot refresh.
	admin, err := s.adminRepo.FindByID(ctx, id)
	if errors.Is(err, repository.ErrAdminNotFound) {
		return nil, unauthorized
	}
	if err != nil {
		s.logger.Error("refresh: find admin failed", logger.Error(err))
		return nil, errors.New(_const.CodeDBError.Message())
	}

	access, err := s.jwtManager.GenerateAdminAccessToken(admin.ID.String(), admin.Role)
	if err != nil {
		return nil, errors.New(_const.CodeInternalError.Message())
	}
	refresh, err := s.jwtManager.GenerateAdminRefreshToken(admin.ID.String(), admin.Role)
	if err != nil {
		return nil, errors.New(_const.CodeInternalError.Message())
	}
	return &dto.RefreshTokenResponse{Status: true, AccessToken: access, RefreshToken: refresh}, nil
}

func (s *authService) issueUserPair(claims security.UserTokenClaims) (*dto.RefreshTokenResponse, error) {
	access, err := s.jwtManager.GenerateAccessToken(claims)
	if err != nil {
		s.logger.Error("generate user access token failed", logger.Error(err))
		return nil, errors.New(_const.CodeInternalError.Message())
	}
	refresh, err := s.jwtManager.GenerateRefreshToken(claims)
	if err != nil {
		s.logger.Error("generate user refresh token failed", logger.Error(err))
		return nil, errors.New(_const.CodeInternalError.Message())
	}
	return &dto.RefreshTokenResponse{Status: true, AccessToken: access, RefreshToken: refresh}, nil
}
