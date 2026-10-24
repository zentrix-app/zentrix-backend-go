package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrCannotChangeUpline     = errors.New("cannot change upline: user already linked in tree")
	ErrCannotLinkSelf         = errors.New("cannot link to self")
	ErrInvalidReferralCode    = errors.New("referral code does not exist")
	ErrF2HasNoReferralCode    = errors.New("F2 has no referral code and cannot have downlines")
	ErrCircularTreeDependency = errors.New("cannot link to a downline in the tree")
	ErrF2CannotViewTree       = errors.New("F2 is not permitted to view the affiliate tree")
	ErrUnauthorizedTreeAction = errors.New("unauthorized action on affiliate tree")
)

type TreeService interface {
	CreateF0(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID string, referralCode string) (*entity.TenantUser, error)
	LinkReferral(ctx context.Context, tenantID uuid.UUID, tenantUserID uuid.UUID, referralCode string) (*entity.TenantUser, error)
	GetDownline(ctx context.Context, tenantID uuid.UUID, viewerTenantUserID uuid.UUID) (*entity.TenantUser, []*entity.TenantUser, error)
	RegisterTrader(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID string) (*entity.TenantUser, error)
}

type treeService struct {
	txManager      repository.TransactionManager
	tenantUserRepo repository.TenantUserRepository
}

func NewTreeService(
	txManager repository.TransactionManager,
	tenantUserRepo repository.TenantUserRepository,
) TreeService {
	return &treeService{
		txManager:      txManager,
		tenantUserRepo: tenantUserRepo,
	}
}

// CreateF0 creates the master IB (F0) for a tenant as specified in Section 2.
func (s *treeService) CreateF0(
	ctx context.Context,
	tenantID uuid.UUID,
	userID uint64,
	externalUUID string,
	referralCode string,
) (*entity.TenantUser, error) {
	if tenantID == uuid.Nil || externalUUID == "" || referralCode == "" {
		return nil, errors.New("tenant_id, external_uuid, and referral_code are required")
	}

	id := uuid.New()
	code := strings.ToUpper(strings.TrimSpace(referralCode))
	f0 := &entity.TenantUser{
		ID:               id,
		TenantID:         tenantID,
		UserID:           userID,
		ExternalUserUUID: externalUUID,
		Role:             entity.RoleF0,
		ReferralCode:     &code,
		TreePath:         id.String(),
		Status:           "ACTIVE",
		CreatedAt:        time.Now().UTC(),
		UpdatedAt:        time.Now().UTC(),
	}

	if err := s.tenantUserRepo.Create(ctx, f0); err != nil {
		return nil, fmt.Errorf("create F0 failed: %w", err)
	}
	return f0, nil
}

// RegisterTrader registers a user in a tenant in unlinked F2 status before referral entry.
func (s *treeService) RegisterTrader(
	ctx context.Context,
	tenantID uuid.UUID,
	userID uint64,
	externalUUID string,
) (*entity.TenantUser, error) {
	existing, err := s.tenantUserRepo.FindByExternalUUID(ctx, tenantID, externalUUID)
	if err == nil && existing != nil {
		return existing, nil
	}

	id := uuid.New()
	tu := &entity.TenantUser{
		ID:               id,
		TenantID:         tenantID,
		UserID:           userID,
		ExternalUserUUID: externalUUID,
		Role:             entity.RoleF2, // Default unlinked F2
		TreePath:         id.String(),
		Status:           "ACTIVE",
		CreatedAt:        time.Now().UTC(),
		UpdatedAt:        time.Now().UTC(),
	}
	if err := s.tenantUserRepo.Create(ctx, tu); err != nil {
		return nil, err
	}
	return tu, nil
}

// LinkReferral implements Section 2 & 7:
// F1 enters F0's code -> becomes F1 under F0
// F2 enters F1's code -> becomes F2 under F1
func (s *treeService) LinkReferral(
	ctx context.Context,
	tenantID uuid.UUID,
	tenantUserID uuid.UUID,
	referralCode string,
) (*entity.TenantUser, error) {
	code := strings.ToUpper(strings.TrimSpace(referralCode))
	if code == "" {
		return nil, ErrInvalidReferralCode
	}

	var updatedUser *entity.TenantUser

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		user, err := s.tenantUserRepo.FindByID(txCtx, tenantUserID)
		if err != nil {
			return err
		}

		// Rule 1: Cannot change upline ("Không thể đổi tuyến")
		if user.ParentTenantUserID != nil || user.LinkedAt != nil {
			return ErrCannotChangeUpline
		}

		// Rule 2: Cannot link to self
		parent, err := s.tenantUserRepo.FindByReferralCode(txCtx, tenantID, code)
		if err != nil {
			return ErrInvalidReferralCode
		}
		if parent.ID == user.ID {
			return ErrCannotLinkSelf
		}

		// Rule 3: F2 cannot have referral code
		if parent.Role == entity.RoleF2 {
			return ErrF2HasNoReferralCode
		}

		// Rule 4: Circular check
		if strings.Contains(parent.TreePath, user.ID.String()) {
			return ErrCircularTreeDependency
		}

		now := time.Now().UTC()
		user.ParentTenantUserID = &parent.ID
		user.TreePath = parent.TreePath + "/" + user.ID.String()
		user.LinkedAt = &now
		user.UpdatedAt = now

		if parent.Role == entity.RoleF0 {
			// Linking under F0 makes user an F1
			user.Role = entity.RoleF1
			if user.ReferralCode == nil {
				// Generate F1 referral code if absent
				generatedCode := fmt.Sprintf("REF-%s", strings.ToUpper(user.ID.String()[:8]))
				user.ReferralCode = &generatedCode
			}
		} else if parent.Role == entity.RoleF1 {
			// Linking under F1 makes user an F2
			user.Role = entity.RoleF2
			user.ReferralCode = nil // F2 does not have referral code per Section 2
		}

		if err := s.tenantUserRepo.Update(txCtx, user); err != nil {
			return err
		}
		updatedUser = user
		return nil
	})

	return updatedUser, err
}

// GetDownline implements Section 1: "giấu tuyến trên, minh bạch tuyến dưới".
// F0 sees all F0 -> F1 -> F2
// F1 sees only F1 -> F2
// F2 cannot view the tree
func (s *treeService) GetDownline(
	ctx context.Context,
	tenantID uuid.UUID,
	viewerTenantUserID uuid.UUID,
) (*entity.TenantUser, []*entity.TenantUser, error) {
	viewer, err := s.tenantUserRepo.FindByID(ctx, viewerTenantUserID)
	if err != nil {
		return nil, nil, err
	}

	if viewer.Role == entity.RoleF2 {
		return nil, nil, ErrF2CannotViewTree
	}

	directChildren, err := s.tenantUserRepo.FindChildren(ctx, viewer.ID)
	if err != nil {
		return nil, nil, err
	}

	result := make([]*entity.TenantUser, 0, len(directChildren))
	result = append(result, directChildren...)

	// If viewer is F0, also fetch F2s under each F1
	if viewer.Role == entity.RoleF0 {
		for _, f1 := range directChildren {
			f2s, err := s.tenantUserRepo.FindChildren(ctx, f1.ID)
			if err == nil && len(f2s) > 0 {
				result = append(result, f2s...)
			}
		}
	}

	return viewer, result, nil
}
