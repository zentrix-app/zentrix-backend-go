package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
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
	ErrAlreadyF0              = errors.New("user is already the F0 of this tenant")
	ErrTenantHasF0            = errors.New("this tenant already has an F0")
	ErrPromoteLinkedUser      = errors.New("cannot make F0: user already has an upline or downline in the tree")
	ErrIdentityMismatch       = errors.New("user_id and external_uuid belong to different memberships in this tenant")
	ErrMembershipNotFound     = errors.New("tenant membership not found")
)

type TreeService interface {
	CreateF0(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID string, referralCode string) (*entity.TenantUser, error)
	LinkReferral(ctx context.Context, tenantID uuid.UUID, tenantUserID uuid.UUID, referralCode string) (*entity.TenantUser, error)
	GetDownline(ctx context.Context, tenantID uuid.UUID, viewerTenantUserID uuid.UUID) (*entity.TenantUser, []*entity.TenantUser, error)
	GetUnlinked(ctx context.Context, tenantID uuid.UUID) ([]*entity.TenantUser, error)
	RegisterTrader(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID string) (*entity.TenantUser, error)
	GetMembership(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.TenantUser, error)
}

type treeService struct {
	txManager      repository.TransactionManager
	tenantUserRepo repository.TenantUserRepository
	agreementRepo  repository.AgreementRepository
}

func NewTreeService(
	txManager repository.TransactionManager,
	tenantUserRepo repository.TenantUserRepository,
	agreementRepo repository.AgreementRepository,
) TreeService {
	return &treeService{
		txManager:      txManager,
		tenantUserRepo: tenantUserRepo,
		agreementRepo:  agreementRepo,
	}
}

// CreateF0 makes a user the master IB (F0) of a tenant (Section 2: "F0 do Admin tạo").
//
// The person has usually logged in through the broker SSO already, which created
// their membership as an unlinked F2 ("chưa liên kết"). In that case the existing
// membership is promoted instead of inserting a second one. Only a membership that
// is still outside the tree (no upline, no downline) can be promoted, so making
// someone F0 never rewires an existing branch. Without a membership, a new one is
// created as before (admin pre-provisioning).
func (s *treeService) CreateF0(
	ctx context.Context,
	tenantID uuid.UUID,
	userID uint64,
	externalUUID string,
	referralCode string,
) (*entity.TenantUser, error) {
	code := strings.ToUpper(strings.TrimSpace(referralCode))
	externalUUID = strings.TrimSpace(externalUUID)
	if tenantID == uuid.Nil || userID == 0 || code == "" {
		return nil, errors.New("tenant_id, user_id and referral_code are required")
	}

	var f0 *entity.TenantUser
	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		existing, err := s.findMembership(txCtx, tenantID, userID, externalUUID)
		if err != nil {
			return err
		}

		now := time.Now().UTC()
		if existing == nil {
			if err := s.ensureNoF0(txCtx, tenantID); err != nil {
				return err
			}
			if externalUUID == "" {
				return errors.New("external_uuid is required when the user has never logged in to this broker")
			}
			id := uuid.New()
			f0 = &entity.TenantUser{
				ID:               id,
				TenantID:         tenantID,
				UserID:           userID,
				ExternalUserUUID: externalUUID,
				Role:             entity.RoleF0,
				ReferralCode:     &code,
				TreePath:         id.String(),
				Status:           "ACTIVE",
				CreatedAt:        now,
				UpdatedAt:        now,
			}
			if err := s.tenantUserRepo.Create(txCtx, f0); err != nil {
				return fmt.Errorf("create F0 failed: %w", err)
			}
			return nil
		}

		if existing.Role == entity.RoleF0 {
			return ErrAlreadyF0
		}
		if existing.ParentTenantUserID != nil || existing.LinkedAt != nil {
			return ErrPromoteLinkedUser
		}
		children, err := s.tenantUserRepo.FindChildren(txCtx, existing.ID)
		if err != nil {
			return err
		}
		if len(children) > 0 {
			return ErrPromoteLinkedUser
		}
		if err := s.ensureNoF0(txCtx, tenantID); err != nil {
			return err
		}

		existing.Role = entity.RoleF0
		existing.ReferralCode = &code
		existing.TreePath = existing.ID.String()
		existing.UpdatedAt = now
		if err := s.tenantUserRepo.Update(txCtx, existing); err != nil {
			return fmt.Errorf("promote to F0 failed: %w", err)
		}
		f0 = existing
		return nil
	})
	if err != nil {
		return nil, err
	}
	return f0, nil
}

// ensureNoF0 keeps one F0 per tenant: unlinked trades go to "the" F0 of the
// broker (also enforced by the ux_tenant_users_one_f0 index).
func (s *treeService) ensureNoF0(ctx context.Context, tenantID uuid.UUID) error {
	_, err := s.tenantUserRepo.FindF0ByTenant(ctx, tenantID)
	if err == nil {
		return ErrTenantHasF0
	}
	if errors.Is(err, repository.ErrTenantUserNotFound) {
		return nil
	}
	return err
}

// findMembership looks the user up in the tenant by user_id and, when given,
// checks that external_uuid points at the same membership.
func (s *treeService) findMembership(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID string) (*entity.TenantUser, error) {
	byUser, err := s.tenantUserRepo.FindByUserID(ctx, tenantID, userID)
	if err != nil && !errors.Is(err, repository.ErrTenantUserNotFound) {
		return nil, err
	}
	if externalUUID == "" {
		return byUser, nil
	}

	byExternal, err := s.tenantUserRepo.FindByExternalUUID(ctx, tenantID, externalUUID)
	if err != nil && !errors.Is(err, repository.ErrTenantUserNotFound) {
		return nil, err
	}
	switch {
	case byUser == nil && byExternal == nil:
		return nil, nil
	case byUser != nil && byExternal != nil && byUser.ID == byExternal.ID:
		return byUser, nil
	default:
		// The broker identity belongs to someone else, or the user is known
		// in this tenant under a different broker identity.
		return nil, ErrIdentityMismatch
	}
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
		user.TreePath = parent.TreePath + entity.TreePathSeparator + user.ID.String()
		user.LinkedAt = &now
		user.UpdatedAt = now

		if parent.Role == entity.RoleF0 {
			user.Role = entity.RoleF1
			if user.ReferralCode == nil {
				generatedCode := fmt.Sprintf("%s%s", entity.ReferralCodePrefix, strings.ToUpper(user.ID.String()[:entity.ReferralCodePrefixLen]))
				user.ReferralCode = &generatedCode
			}
		} else if parent.Role == entity.RoleF1 {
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

	// If viewer is F0, batch fetch F2s under all F1s in one single query
	if viewer.Role == entity.RoleF0 && len(directChildren) > 0 {
		f1IDs := make([]uuid.UUID, len(directChildren))
		for i, f1 := range directChildren {
			f1IDs[i] = f1.ID
		}
		f2s, err := s.tenantUserRepo.FindChildrenByParentIDs(ctx, f1IDs)
		if err != nil {
			return nil, nil, err
		}
		result = append(result, f2s...)
	}

	s.enrichDownlineRates(ctx, tenantID, viewer, result)

	return viewer, result, nil
}

// enrichDownlineRates populates active R1/R2 agreement rates onto downline nodes when available.
func (s *treeService) enrichDownlineRates(
	ctx context.Context,
	tenantID uuid.UUID,
	viewer *entity.TenantUser,
	nodes []*entity.TenantUser,
) {
	if s.agreementRepo == nil || viewer == nil {
		return
	}

	r2ByF1 := make(map[uuid.UUID]*decimal.Decimal)
	lookupR2 := func(f1ID uuid.UUID) *decimal.Decimal {
		if rate, cached := r2ByF1[f1ID]; cached {
			return rate
		}
		var ratePtr *decimal.Decimal
		if ag, err := s.agreementRepo.FindCurrentR2(ctx, tenantID, f1ID); err == nil && ag != nil {
			rate := ag.Rate
			ratePtr = &rate
		}
		r2ByF1[f1ID] = ratePtr
		return ratePtr
	}

	if viewer.Role == entity.RoleF1 {
		viewer.RebateRate = lookupR2(viewer.ID)
	}

	for _, node := range nodes {
		switch node.Role {
		case entity.RoleF1:
			if viewer.Role == entity.RoleF0 {
				if ag, err := s.agreementRepo.FindCurrentR1(ctx, tenantID, viewer.ID, node.ID); err == nil && ag != nil {
					rate := ag.Rate
					node.RebateRate = &rate
				}
			}
		case entity.RoleF2:
			if node.ParentTenantUserID != nil {
				node.RebateRate = lookupR2(*node.ParentTenantUserID)
			}
		}
	}
}

// GetMembership returns the caller's own tenant_user row; a row of another tenant counts as missing.
func (s *treeService) GetMembership(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.TenantUser, error) {
	tu, err := s.tenantUserRepo.FindByID(ctx, tenantUserID)
	if errors.Is(err, repository.ErrTenantUserNotFound) {
		return nil, ErrMembershipNotFound
	}
	if err != nil {
		return nil, err
	}
	if tu.TenantID != tenantID {
		return nil, ErrMembershipNotFound
	}
	return tu, nil
}

func (s *treeService) GetUnlinked(ctx context.Context, tenantID uuid.UUID) ([]*entity.TenantUser, error) {
	return s.tenantUserRepo.FindUnlinkedByTenant(ctx, tenantID)
}
