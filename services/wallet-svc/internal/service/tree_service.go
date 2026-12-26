package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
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
	ErrF0InputRequired        = errors.New("tenant_id, user_id and referral_code are required")
	ErrExternalUUIDRequired   = errors.New("external_uuid is required when the user has never logged in to this broker")
	ErrReferralCodeTaken      = errors.New("referral code is already used in this tenant")
	ErrMembershipNotFound     = errors.New("tenant membership not found")
)

type TreeService interface {
	TreeAdminService
	CreateF0(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID string, referralCode string, mayCreate bool) (*entity.TenantUser, error)
	LinkReferral(ctx context.Context, tenantID uuid.UUID, tenantUserID uuid.UUID, referralCode string) (*entity.TenantUser, error)
	GetDownline(ctx context.Context, tenantID uuid.UUID, viewerTenantUserID uuid.UUID) (*entity.TenantUser, []*entity.TenantUser, error)
	// GetUnlinked lists the members without an upline, for their F0.
	GetUnlinked(ctx context.Context, f0 *entity.TenantUser) ([]*entity.TenantUser, error)
	RegisterTrader(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID string, mayCreate bool) (*entity.TenantUser, error)
	GetMembership(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*entity.TenantUser, error)
}

type treeService struct {
	txManager      repository.TransactionManager
	tenantUserRepo repository.TenantUserRepository
	agreementRepo  repository.AgreementRepository
	notifier       *Notifier
}

func NewTreeService(
	txManager repository.TransactionManager,
	tenantUserRepo repository.TenantUserRepository,
	agreementRepo repository.AgreementRepository,
	notifier *Notifier,
) TreeService {
	return &treeService{
		txManager:      txManager,
		tenantUserRepo: tenantUserRepo,
		agreementRepo:  agreementRepo,
		notifier:       notifier,
	}
}

// CreateF0 makes a user the master IB (F0) of a tenant (Section 2: "F0 do Admin tạo").
//
// The person has usually logged in through the broker SSO already, which created
// their membership as an unlinked F2 ("chưa liên kết"). In that case the existing
// membership is promoted instead of inserting a second one. Only a membership that
// is still outside the tree (no upline, no downline) can be promoted, so making
// someone F0 never rewires an existing branch. Without a membership, a new one is
// created only when mayCreate is set (super admin pre-provisioning).
func (s *treeService) CreateF0(
	ctx context.Context,
	tenantID uuid.UUID,
	userID uint64,
	externalUUID string,
	referralCode string,
	mayCreate bool,
) (*entity.TenantUser, error) {
	code := strings.ToUpper(strings.TrimSpace(referralCode))
	externalUUID = strings.TrimSpace(externalUUID)
	if tenantID == uuid.Nil || userID == 0 || code == "" {
		return nil, ErrF0InputRequired
	}

	var f0 *entity.TenantUser
	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.tenantUserRepo.LockTree(txCtx, tenantID); err != nil {
			return err
		}
		candidate, isNew, err := s.f0Candidate(txCtx, tenantID, userID, externalUUID, mayCreate)
		if err != nil {
			return err
		}
		if err := s.ensureNoF0(txCtx, tenantID); err != nil {
			return err
		}
		if err := s.installF0(txCtx, candidate, isNew, code); err != nil {
			return err
		}
		f0 = candidate
		return nil
	})
	if err != nil {
		return nil, err
	}
	return f0, nil
}

// f0Candidate returns the membership to make F0: the user's own when it is outside the tree, else a new unsaved one.
func (s *treeService) f0Candidate(ctx context.Context, tenantID uuid.UUID, userID uint64, externalUUID string, mayCreate bool) (candidate *entity.TenantUser, isNew bool, err error) {
	existing, err := s.findMembership(ctx, tenantID, userID, externalUUID)
	if err != nil {
		return nil, false, err
	}
	if existing == nil {
		if !mayCreate {
			return nil, false, ErrMembershipNotFound
		}
		if externalUUID == "" {
			return nil, false, ErrExternalUUIDRequired
		}
		now := time.Now().UTC()
		return &entity.TenantUser{
			ID:               uuid.New(),
			TenantID:         tenantID,
			UserID:           userID,
			ExternalUserUUID: externalUUID,
			Status:           entity.MemberStatusActive,
			CreatedAt:        now,
			UpdatedAt:        now,
		}, true, nil
	}

	if existing.Role == entity.RoleF0 {
		return nil, false, ErrAlreadyF0
	}
	if existing.ParentTenantUserID != nil || existing.LinkedAt != nil {
		return nil, false, ErrPromoteLinkedUser
	}
	// An F0 cannot be suspended, so a suspended member cannot become one either.
	if existing.Status != entity.MemberStatusActive {
		return nil, false, ErrMemberSuspended
	}
	children, err := s.tenantUserRepo.FindChildren(ctx, existing.ID)
	if err != nil {
		return nil, false, err
	}
	if len(children) > 0 {
		return nil, false, ErrPromoteLinkedUser
	}
	return existing, false, nil
}

// installF0 saves the candidate as the tenant's F0; the caller made sure there is no other.
func (s *treeService) installF0(ctx context.Context, candidate *entity.TenantUser, isNew bool, code string) error {
	if err := s.ensureCodeFree(ctx, candidate.TenantID, code, candidate.ID); err != nil {
		return err
	}
	candidate.Role = entity.RoleF0
	candidate.ReferralCode = &code
	candidate.TreePath = candidate.ID.String()
	if isNew {
		if err := s.tenantUserRepo.Create(ctx, candidate); err != nil {
			return fmt.Errorf("create F0 failed: %w", err)
		}
		return nil
	}
	if err := s.tenantUserRepo.LoadTotals(ctx, candidate); err != nil {
		return err
	}
	err := s.tenantUserRepo.Place(ctx, candidate)
	if errors.Is(err, repository.ErrMemberAlreadyPlaced) {
		return ErrPromoteLinkedUser
	}
	if err != nil {
		return fmt.Errorf("promote to F0 failed: %w", err)
	}
	return nil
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

// ensureCodeFree gives a readable error; the unique index still decides a race.
func (s *treeService) ensureCodeFree(ctx context.Context, tenantID uuid.UUID, code string, self uuid.UUID) error {
	owner, err := s.tenantUserRepo.FindByReferralCode(ctx, tenantID, code)
	if errors.Is(err, repository.ErrTenantUserNotFound) || (err == nil && owner.ID == self) {
		return nil
	}
	if err != nil {
		return err
	}
	return ErrReferralCodeTaken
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

// RegisterTrader returns the user's membership; only with mayCreate does it add a missing one, as an unlinked F2.
func (s *treeService) RegisterTrader(
	ctx context.Context,
	tenantID uuid.UUID,
	userID uint64,
	externalUUID string,
	mayCreate bool,
) (*entity.TenantUser, error) {
	existing, err := s.tenantUserRepo.FindByExternalUUID(ctx, tenantID, externalUUID)
	if err == nil && existing != nil {
		if err := s.tenantUserRepo.LoadTotals(ctx, existing); err != nil {
			return nil, err
		}
		return existing, nil
	}
	if err != nil && !errors.Is(err, repository.ErrTenantUserNotFound) {
		return nil, err
	}
	if !mayCreate {
		return nil, ErrMembershipNotFound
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
		if err := s.tenantUserRepo.LockTree(txCtx, tenantID); err != nil {
			return err
		}
		user, err := s.tenantUserRepo.FindByID(txCtx, tenantUserID)
		if err != nil {
			return err
		}

		if user.TenantID != tenantID {
			return repository.ErrTenantUserNotFound
		}

		// Rule 1: Cannot change upline ("Không thể đổi tuyến")
		if user.ParentTenantUserID != nil || user.LinkedAt != nil {
			return ErrCannotChangeUpline
		}

		// Rule 2: Cannot link to self
		parent, err := s.tenantUserRepo.FindByReferralCode(txCtx, tenantID, code)
		if errors.Is(err, repository.ErrTenantUserNotFound) {
			return ErrInvalidReferralCode
		}
		if err != nil {
			return err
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

		if err := s.tenantUserRepo.LoadTotals(txCtx, user); err != nil {
			return err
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

		err = s.tenantUserRepo.Place(txCtx, user)
		if errors.Is(err, repository.ErrMemberAlreadyPlaced) {
			return ErrCannotChangeUpline
		}
		if err != nil {
			return err
		}
		updatedUser = user
		return s.notifyLinked(txCtx, parent, user)
	})

	return updatedUser, err
}

// notifyLinked tells the direct upline and the broker about a new member.
func (s *treeService) notifyLinked(ctx context.Context, parent, member *entity.TenantUser) error {
	if err := s.notifier.Member(ctx, contracts.MemberNotice{
		TenantID: parent.TenantID, TenantUserID: parent.ID, Kind: contracts.NoticeMemberLinked,
		Title:   "Có thành viên mới trong nhánh của bạn",
		Message: fmt.Sprintf("%s vừa nhập mã giới thiệu của bạn.", member.UserName),
		Ref:     member.ID.String(),
	}); err != nil {
		return err
	}
	return s.notifier.Partner(ctx, contracts.PartnerEvent{
		Type: contracts.PartnerMemberLinked, TenantID: member.TenantID,
		Data: map[string]any{"member_id": member.ID, "role": member.Role, "linked_at": member.LinkedAt},
	})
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

	if err := s.tenantUserRepo.LoadTotals(ctx, append([]*entity.TenantUser{viewer}, result...)...); err != nil {
		return nil, nil, err
	}
	if viewer.Role == entity.RoleF1 && !isAdminViewer(ctx) {
		viewer.TotalLots = viewer.BranchLots
		for _, node := range result {
			node.TotalLots, node.TotalCommission = node.BranchLots, node.BranchCommission
		}
	}
	if viewer.Role == entity.RoleF0 {
		if err := s.tenantUserRepo.LoadViewerIncome(ctx, viewer, directChildren...); err != nil {
			return nil, nil, err
		}
	}
	if err := s.enrichDownlineRates(ctx, tenantID, viewer, result); err != nil {
		return nil, nil, err
	}

	return viewer, result, nil
}

// enrichDownlineRates sets the current R1/R2 on downline nodes; nil means that no deal was made.
func (s *treeService) enrichDownlineRates(
	ctx context.Context,
	tenantID uuid.UUID,
	viewer *entity.TenantUser,
	nodes []*entity.TenantUser,
) error {
	if s.agreementRepo == nil || viewer == nil {
		return nil
	}

	r2ByF1 := make(map[uuid.UUID]*decimal.Decimal)
	rateOf := func(ag *entity.CommissionAgreement, err error) (*decimal.Decimal, error) {
		if errors.Is(err, repository.ErrAgreementNotFound) || (err == nil && ag == nil) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("find current rate: %w", err)
		}
		return &ag.Rate, nil
	}
	lookupR2 := func(f1ID uuid.UUID) (*decimal.Decimal, error) {
		if rate, cached := r2ByF1[f1ID]; cached {
			return rate, nil
		}
		rate, err := rateOf(s.agreementRepo.FindCurrentR2(ctx, tenantID, f1ID))
		if err == nil {
			r2ByF1[f1ID] = rate
		}
		return rate, err
	}

	var err error
	if viewer.Role == entity.RoleF1 {
		if viewer.RebateRate, err = lookupR2(viewer.ID); err != nil {
			return err
		}
	}

	for _, node := range nodes {
		switch node.Role {
		case entity.RoleF1:
			if viewer.Role == entity.RoleF0 {
				node.RebateRate, err = rateOf(s.agreementRepo.FindCurrentR1(ctx, tenantID, viewer.ID, node.ID))
			}
		case entity.RoleF2:
			if node.ParentTenantUserID != nil {
				node.RebateRate, err = lookupR2(*node.ParentTenantUserID)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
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

func (s *treeService) GetUnlinked(ctx context.Context, f0 *entity.TenantUser) ([]*entity.TenantUser, error) {
	if f0.Role != entity.RoleF0 {
		return nil, ErrTradeAccessDenied
	}
	users, err := s.tenantUserRepo.FindUnlinkedByTenant(ctx, f0.TenantID)
	if err != nil {
		return nil, err
	}
	if err := s.tenantUserRepo.LoadTotals(ctx, users...); err != nil {
		return nil, err
	}
	return users, s.tenantUserRepo.LoadViewerIncome(ctx, f0, users...)
}
