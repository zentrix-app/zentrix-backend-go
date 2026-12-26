package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrInvalidAgreementRate = errors.New("agreement rate must be between 0.00 and 100.00 with at most 2 decimal places")
	ErrNotF0IB              = errors.New("only F0 can set R1 commission rate for F1")
	ErrNotF1IB              = errors.New("only F1 can set R2 commission rate for F2s")
	ErrNotChildOfF0         = errors.New("beneficiary is not a direct F1 under this F0")
)

type AgreementService interface {
	SetR1(ctx context.Context, tenantID uuid.UUID, f0TenantUserID, f1TenantUserID uuid.UUID, rate decimal.Decimal) (*entity.CommissionAgreement, error)
	SetR2(ctx context.Context, tenantID uuid.UUID, f1TenantUserID uuid.UUID, rate decimal.Decimal) (*entity.CommissionAgreement, error)
	GetCurrentR1(ctx context.Context, tenantID, f0TenantUserID, f1TenantUserID uuid.UUID) (*entity.CommissionAgreement, error)
	GetCurrentR2(ctx context.Context, tenantID, f1TenantUserID uuid.UUID) (*entity.CommissionAgreement, error)
	ListAgreementHistory(ctx context.Context, tenantID, parentTenantUserID uuid.UUID, limit, offset int) ([]*entity.CommissionAgreement, error)
}

type agreementService struct {
	txManager      repository.TransactionManager
	tenantUserRepo repository.TenantUserRepository
	agreementRepo  repository.AgreementRepository
	notifier       *Notifier
}

func NewAgreementService(
	txManager repository.TransactionManager,
	tenantUserRepo repository.TenantUserRepository,
	agreementRepo repository.AgreementRepository,
	notifier *Notifier,
) AgreementService {
	return &agreementService{
		txManager:      txManager,
		tenantUserRepo: tenantUserRepo,
		agreementRepo:  agreementRepo,
		notifier:       notifier,
	}
}

func validateRate(rate decimal.Decimal) error {
	zero := decimal.Zero
	hundred := decimal.NewFromInt(100)

	if rate.LessThan(zero) || rate.GreaterThan(hundred) {
		return fmt.Errorf("%w: rate must be between 0 and 100", ErrInvalidAgreementRate)
	}

	// Max 2 decimal places check per Section 3
	if !rate.Round(2).Equal(rate) {
		return fmt.Errorf("%w: rate must have at most 2 decimal places", ErrInvalidAgreementRate)
	}
	return nil
}

// SetR1 implements Section 3: F0 sets % for specific F1.
func (s *agreementService) SetR1(
	ctx context.Context,
	tenantID uuid.UUID,
	f0TenantUserID uuid.UUID,
	f1TenantUserID uuid.UUID,
	rate decimal.Decimal,
) (*entity.CommissionAgreement, error) {
	if err := validateRate(rate); err != nil {
		return nil, err
	}

	var newAg *entity.CommissionAgreement

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.tenantUserRepo.LockTree(txCtx, tenantID); err != nil {
			return err
		}
		f0, err := s.tenantUserRepo.FindByID(txCtx, f0TenantUserID)
		if err != nil {
			return err
		}
		if f0.Role != entity.RoleF0 || f0.TenantID != tenantID {
			return ErrNotF0IB
		}

		f1, err := s.tenantUserRepo.FindByID(txCtx, f1TenantUserID)
		if err != nil {
			return err
		}
		if f1.Role != entity.RoleF1 || f1.ParentTenantUserID == nil || *f1.ParentTenantUserID != f0.ID {
			return ErrNotChildOfF0
		}

		now := time.Now().UTC()

		active, err := s.agreementRepo.FindCurrentR1(txCtx, tenantID, f0.ID, f1.ID)
		if err != nil && !errors.Is(err, repository.ErrAgreementNotFound) {
			return err
		}
		if active != nil {
			if err := s.agreementRepo.CloseAgreement(txCtx, active.ID, now); err != nil {
				return err
			}
		}

		newAg = &entity.CommissionAgreement{
			ID:                 uuid.New(),
			TenantID:           tenantID,
			ParentTenantUserID: f0.ID,
			ChildTenantUserID:  &f1.ID,
			Rate:               rate,
			EffectiveFrom:      now,
			EffectiveTo:        nil, // Open window
			CreatedBy:          f0.ID,
			CreatedAt:          now,
		}
		if err := s.agreementRepo.Create(txCtx, newAg); err != nil || sameRate(active, rate) {
			return err
		}
		return s.notifier.Member(txCtx, contracts.MemberNotice{
			TenantID: tenantID, TenantUserID: f1.ID, Kind: contracts.NoticeRateChanged,
			Title:   "Tỷ lệ hoa hồng của bạn đã thay đổi",
			Message: fmt.Sprintf("Mức mới là %s%%, áp dụng cho các lệnh đóng từ bây giờ.", rate),
		})
	})

	return newAg, err
}

// SetR2 implements Section 3: F1 sets common % for all their F2s (ChildTenantUserID = nil).
func (s *agreementService) SetR2(
	ctx context.Context,
	tenantID uuid.UUID,
	f1TenantUserID uuid.UUID,
	rate decimal.Decimal,
) (*entity.CommissionAgreement, error) {
	if err := validateRate(rate); err != nil {
		return nil, err
	}

	var newAg *entity.CommissionAgreement

	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.tenantUserRepo.LockTree(txCtx, tenantID); err != nil {
			return err
		}
		f1, err := s.tenantUserRepo.FindByID(txCtx, f1TenantUserID)
		if err != nil {
			return err
		}
		if f1.Role != entity.RoleF1 || f1.TenantID != tenantID {
			return ErrNotF1IB
		}

		now := time.Now().UTC()

		active, err := s.agreementRepo.FindCurrentR2(txCtx, tenantID, f1.ID)
		if err != nil && !errors.Is(err, repository.ErrAgreementNotFound) {
			return err
		}
		if active != nil {
			if err := s.agreementRepo.CloseAgreement(txCtx, active.ID, now); err != nil {
				return err
			}
		}

		newAg = &entity.CommissionAgreement{
			ID:                 uuid.New(),
			TenantID:           tenantID,
			ParentTenantUserID: f1.ID,
			ChildTenantUserID:  nil, // Applies to all F2s
			Rate:               rate,
			EffectiveFrom:      now,
			EffectiveTo:        nil, // Open window
			CreatedBy:          f1.ID,
			CreatedAt:          now,
		}
		if err := s.agreementRepo.Create(txCtx, newAg); err != nil || sameRate(active, rate) {
			return err
		}
		return s.notifyRateOfF2s(txCtx, f1)
	})

	return newAg, err
}

func sameRate(active *entity.CommissionAgreement, rate decimal.Decimal) bool {
	return active != nil && active.Rate.Equal(rate)
}

// notifyRateOfF2s leaves the number out: F2s may not read their F1's R2.
func (s *agreementService) notifyRateOfF2s(ctx context.Context, f1 *entity.TenantUser) error {
	f2s, err := s.tenantUserRepo.FindChildren(ctx, f1.ID)
	if err != nil {
		return err
	}
	notices := make([]contracts.MemberNotice, len(f2s))
	for i, f2 := range f2s {
		notices[i] = contracts.MemberNotice{
			TenantID: f2.TenantID, TenantUserID: f2.ID, Kind: contracts.NoticeRateChanged,
			Title:   "Tỷ lệ hoa hồng của bạn đã thay đổi",
			Message: "Mức mới áp dụng cho các lệnh đóng từ bây giờ. Lệnh đã đóng trước đó không bị tính lại.",
		}
	}
	return s.notifier.Members(ctx, notices)
}

func (s *agreementService) GetCurrentR1(ctx context.Context, tenantID, f0TenantUserID, f1TenantUserID uuid.UUID) (*entity.CommissionAgreement, error) {
	return s.agreementRepo.FindCurrentR1(ctx, tenantID, f0TenantUserID, f1TenantUserID)
}

func (s *agreementService) GetCurrentR2(ctx context.Context, tenantID, f1TenantUserID uuid.UUID) (*entity.CommissionAgreement, error) {
	return s.agreementRepo.FindCurrentR2(ctx, tenantID, f1TenantUserID)
}

func (s *agreementService) ListAgreementHistory(ctx context.Context, tenantID, parentTenantUserID uuid.UUID, limit, offset int) ([]*entity.CommissionAgreement, error) {
	return s.agreementRepo.ListHistory(ctx, tenantID, parentTenantUserID, limit, offset)
}
