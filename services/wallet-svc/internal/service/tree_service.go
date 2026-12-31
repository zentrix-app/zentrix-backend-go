package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrF2CannotViewTree   = errors.New("F2 is not permitted to view the affiliate tree")
	ErrMembershipNotFound = errors.New("tenant membership not found")
)

type TreeService interface {
	TreeAdminService
	GetDownline(ctx context.Context, tenantID uuid.UUID, viewerTenantUserID uuid.UUID) (*entity.TenantUser, []*entity.TenantUser, error)
	// GetUnlinked lists the F2s directly under an F0, who have no agent.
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
		if err := s.tenantUserRepo.LoadTotals(ctx, nil, existing); err != nil {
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

	if viewer.Role == entity.RoleF0 { // GetUnlinked lists his F2s without an agent
		directChildren = slices.DeleteFunc(directChildren, func(u *entity.TenantUser) bool { return u.Role != entity.RoleF1 })
	}
	result := slices.Clone(directChildren)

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

	if viewer.Role == entity.RoleF0 {
		if err := s.tenantUserRepo.LoadTotals(ctx, nil, viewer); err != nil {
			return nil, nil, err
		}
		if err := s.tenantUserRepo.LoadTotals(ctx, &viewer.ID, result...); err != nil {
			return nil, nil, err
		}
	} else if err := s.tenantUserRepo.LoadTotals(ctx, nil, append([]*entity.TenantUser{viewer}, result...)...); err != nil {
		return nil, nil, err
	}
	if viewer.Role == entity.RoleF1 && !isAdminViewer(ctx) {
		viewer.TotalLots = viewer.BranchLots
		for _, node := range result {
			node.TotalLots, node.TotalCommission = node.BranchLots, node.BranchCommission
		}
	}
	if err := s.tenantUserRepo.LoadFlows(ctx, viewer, result...); err != nil {
		return nil, nil, err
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

// enrichDownlineRates sets the R1/R2 now in force on downline nodes and an F1 viewer's own two rates; nil means that no deal applies.
func (s *treeService) enrichDownlineRates(
	ctx context.Context,
	tenantID uuid.UUID,
	viewer *entity.TenantUser,
	nodes []*entity.TenantUser,
) error {
	if s.agreementRepo == nil || viewer == nil {
		return nil
	}

	givers := []uuid.UUID{viewer.ID}
	if viewer.Role == entity.RoleF1 && viewer.ParentTenantUserID != nil {
		givers = append(givers, *viewer.ParentTenantUserID)
	}
	for _, node := range nodes {
		if node.Role == entity.RoleF1 {
			givers = append(givers, node.ID)
		}
	}
	rates, err := s.agreementRepo.RatesInForce(ctx, tenantID, givers, time.Now())
	if err != nil {
		return fmt.Errorf("find current rates: %w", err)
	}
	rateOf := func(deals map[uuid.UUID]decimal.Decimal, id uuid.UUID) *decimal.Decimal {
		if rate, ok := deals[id]; ok {
			return &rate
		}
		return nil
	}

	if viewer.Role == entity.RoleF1 {
		viewer.RebateRate, viewer.ReceivedRate = rateOf(rates.R2, viewer.ID), rateOf(rates.R1, viewer.ID)
	}
	for _, node := range nodes {
		switch node.Role {
		case entity.RoleF1:
			node.RebateRate = rateOf(rates.R1, node.ID)
		case entity.RoleF2:
			if node.ParentTenantUserID != nil {
				node.RebateRate = rateOf(rates.R2, *node.ParentTenantUserID)
			}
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
	users, err := s.tenantUserRepo.FindDirectTraders(ctx, f0.ID)
	if err != nil {
		return nil, err
	}
	if err := s.tenantUserRepo.LoadTotals(ctx, &f0.ID, users...); err != nil {
		return nil, err
	}
	return users, s.tenantUserRepo.LoadViewerIncome(ctx, f0, users...)
}
