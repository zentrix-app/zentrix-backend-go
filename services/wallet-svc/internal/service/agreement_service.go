package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrInvalidAgreementRate = errors.New("agreement rate must be between 0.00 and 100.00 with at most 2 decimal places")
	ErrNotF0IB              = errors.New("only F0 can set R1 commission rate for F1")
	ErrNotF1IB              = errors.New("only F1 can set R2 commission rate for F2s")
	ErrNotChildOfF0         = errors.New("beneficiary is not a direct F1 under this F0")
)

// recentPerLotWindow is how far back RecentPerLot of MyRates looks.
const recentPerLotWindow = 30 * 24 * time.Hour

type AgreementService interface {
	SetR1(ctx context.Context, tenantID uuid.UUID, f0TenantUserID, f1TenantUserID uuid.UUID, rate decimal.Decimal) (*entity.CommissionAgreement, error)
	SetR2(ctx context.Context, tenantID uuid.UUID, f1TenantUserID uuid.UUID, rate decimal.Decimal) (*entity.CommissionAgreement, error)
	GetCurrentR1(ctx context.Context, tenantID, f0TenantUserID, f1TenantUserID uuid.UUID) (*entity.CommissionAgreement, error)
	GetCurrentR2(ctx context.Context, tenantID, f1TenantUserID uuid.UUID) (*entity.CommissionAgreement, error)
	ListAgreementHistory(ctx context.Context, tenantID, parentTenantUserID uuid.UUID, limit, offset int) ([]*entity.CommissionAgreement, error)
	// MyRates shows a member the deals he may know about; an F2 only learns whether he earns and what a lot brought him.
	MyRates(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*dto.MyRatesResponse, error)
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
			// The deals a new F0 took over start with him, which the broker's clock may put a little ahead. A deal must last.
			if !active.EffectiveFrom.Before(now) {
				now = active.EffectiveFrom.Add(time.Microsecond)
			}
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
		r2, err := orNoDeal(s.agreementRepo.FindCurrentR2(txCtx, tenantID, f1.ID))
		if err != nil {
			return err
		}
		if err := s.notifier.Member(txCtx, contracts.MemberNotice{
			TenantID: tenantID, TenantUserID: f1.ID, Kind: contracts.NoticeRateChanged,
			Title:   "Tỷ lệ hoa hồng của bạn đã thay đổi",
			Message: branchRateText(newAg, r2),
		}); err != nil {
			return err
		}
		return s.notifyTraders(txCtx, f1.ID, traderRate(active, r2), traderRate(newAg, r2), now)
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
		r1, err := currentR1(txCtx, s.agreementRepo, f1)
		if err != nil {
			return err
		}
		return s.notifyTraders(txCtx, f1.ID, traderRate(r1, active), traderRate(r1, newAg), now)
	})

	return newAg, err
}

func sameRate(active *entity.CommissionAgreement, rate decimal.Decimal) bool {
	return active != nil && active.Rate.Equal(rate)
}

// currentR1 is the deal an F1 has with his F0, nil without one.
func currentR1(ctx context.Context, deals repository.AgreementRepository, f1 *entity.TenantUser) (*entity.CommissionAgreement, error) {
	if f1.ParentTenantUserID == nil {
		return nil, nil
	}
	return orNoDeal(deals.FindCurrentR1(ctx, f1.TenantID, *f1.ParentTenantUserID, f1.ID))
}

// branchDeals is the current R1 and R2 of an F1, each nil without a deal.
func branchDeals(ctx context.Context, deals repository.AgreementRepository, f1 *entity.TenantUser) (r1, r2 *entity.CommissionAgreement, err error) {
	if r1, err = currentR1(ctx, deals, f1); err != nil {
		return nil, nil, err
	}
	if r2, err = orNoDeal(deals.FindCurrentR2(ctx, f1.TenantID, f1.ID)); err != nil {
		return nil, nil, err
	}
	return r1, r2, nil
}

// traderRate is what an F2 gets of 100 paid by the broker; a missing deal counts as 0%.
func traderRate(r1, r2 *entity.CommissionAgreement) decimal.Decimal {
	if r1 == nil || r2 == nil {
		return decimal.Zero
	}
	return r1.Rate.Mul(r2.Rate).Div(entity.Hundred)
}

// notifyTraders tells every F2 of an F1 that he gets more or less from now on.
func (s *agreementService) notifyTraders(ctx context.Context, f1ID uuid.UUID, before, after decimal.Decimal, at time.Time) error {
	change := traderChange(before, after)
	if change == "" {
		return nil
	}
	f2s, err := s.tenantUserRepo.FindChildren(ctx, f1ID)
	if err != nil {
		return err
	}
	title, message := "Mức hoa hồng của bạn đã "+change, traderChangeText(change, at)
	notices := make([]contracts.MemberNotice, len(f2s))
	for i, f2 := range f2s {
		notices[i] = contracts.MemberNotice{
			TenantID: f2.TenantID, TenantUserID: f2.ID, Kind: contracts.NoticeRateChanged, Title: title, Message: message,
		}
	}
	return s.notifier.Members(ctx, notices)
}

// traderChange is the direction an F2's rate moved in, empty when it did not.
func traderChange(before, after decimal.Decimal) string {
	switch after.Cmp(before) {
	case 1:
		return "tăng"
	case -1:
		return "giảm"
	}
	return ""
}

// traderChangeText names no rate, amount or person: an F2 may not learn his upline's deals.
func traderChangeText(change string, at time.Time) string {
	return fmt.Sprintf("Mức hoa hồng bạn nhận đã %s, %s.", change, appliesFrom(at))
}

// appliesFrom names the first whole second that uses the change, because brokers report close times in whole seconds.
func appliesFrom(at time.Time) string {
	if whole := at.Truncate(time.Second); whole.Before(at) {
		at = whole.Add(time.Second)
	}
	return "áp dụng cho lệnh đóng từ " + at.In(vietnamTime).Format("15:04:05 02/01/2006") + " (giờ Việt Nam)"
}

// branchRateText explains a new R1 to its F1 with an example whose parts add up.
func branchRateText(r1, r2 *entity.CommissionAgreement) string {
	text := fmt.Sprintf("Mức mới của nhánh bạn là %s%% hoa hồng để chia, %s.", r1.Rate, appliesFrom(r1.EffectiveFrom))
	branch := r1.Rate // of 100 USD
	switch {
	case branch.IsZero():
		return text + " Bạn và trader của bạn không có hoa hồng từ các lệnh này."
	case r2 == nil:
		return text + fmt.Sprintf(" Ví dụ hoa hồng để chia là 100 USD: nhánh nhận %s USD và bạn giữ toàn bộ. Bạn chưa đặt tỷ lệ cho trader của mình.", branch)
	}
	trader := traderRate(r1, r2).Truncate(2)
	return text + fmt.Sprintf(" Ví dụ hoa hồng để chia là 100 USD: nhánh nhận %s USD, trader nhận %s USD (%s%% phần của nhánh), bạn giữ %s USD.",
		branch, trader, r2.Rate, branch.Sub(trader))
}

func (s *agreementService) MyRates(ctx context.Context, tenantID, tenantUserID uuid.UUID) (*dto.MyRatesResponse, error) {
	me, err := s.tenantUserRepo.FindByID(ctx, tenantUserID)
	if errors.Is(err, repository.ErrTenantUserNotFound) {
		return nil, ErrMembershipNotFound
	}
	if err != nil {
		return nil, err
	}
	if me.TenantID != tenantID {
		return nil, ErrMembershipNotFound
	}

	res := &dto.MyRatesResponse{Role: me.Role}
	switch me.Role {
	case entity.RoleF0:
		res.Earns = true
	case entity.RoleF1:
		r1, r2, err := branchDeals(ctx, s.agreementRepo, me)
		if err != nil {
			return nil, err
		}
		res.Received, res.Given = myRate(r1, dto.RateOfTotal), myRate(r2, dto.RateOfBranch)
		res.Earns = r1 != nil && r1.Rate.IsPositive()
	default:
		if me.ParentTenantUserID != nil {
			f1, err := s.tenantUserRepo.FindByID(ctx, *me.ParentTenantUserID)
			if err != nil {
				return nil, err
			}
			r1, r2, err := branchDeals(ctx, s.agreementRepo, f1)
			if err != nil {
				return nil, err
			}
			res.Earns = traderRate(r1, r2).IsPositive()
		}
		if res.RecentPerLot, err = s.agreementRepo.NetPerLot(ctx, me.ID, time.Now().Add(-recentPerLotWindow)); err != nil {
			return nil, err
		}
	}
	return res, nil
}

func myRate(ag *entity.CommissionAgreement, of string) *dto.MyRate {
	if ag == nil {
		return nil
	}
	return &dto.MyRate{Rate: ag.Rate, Of: of, Since: ag.EffectiveFrom.UTC()}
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
