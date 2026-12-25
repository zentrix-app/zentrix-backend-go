package service

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrCutoffNotPast           = errors.New("cutoff_date must be before today (UTC)")
	ErrNothingToSettle         = errors.New("the broker owes nothing for this period")
	ErrSettlementNotOpen       = errors.New("settlement is already released")
	ErrSettlementHasPayments   = errors.New("settlement already has payments")
	ErrSettlementUnderpaid     = errors.New("the broker has not paid the whole expected amount")
	ErrPaymentAboveOutstanding = errors.New("payment is larger than the outstanding amount")
	ErrInvalidPayment          = errors.New("payment needs a positive amount with at most 2 decimals, a reference of at most 120 characters and a payment time that is not in the future")
	ErrInvalidNote             = errors.New("note must be at most 500 characters")
)

const (
	maxPaymentReference = 120
	maxNoteLength       = 500
	// paidAtSkew lets an admin ahead of UTC enter today's local date.
	paidAtSkew = 24 * time.Hour
)

type SettlementPaymentCommand struct {
	SettlementID uuid.UUID
	Amount       decimal.Decimal
	Reference    string
	Note         string
	PaidAt       time.Time
	AdminID      uuid.UUID
}

// SettlementService turns the broker's payments into available commission. Lock order: tenant, settlement, wallets.
type SettlementService struct {
	txManager repository.TransactionManager
	repo      *repository.SettlementRepository
	notifier  *Notifier
	audit     AuditFunc
}

func NewSettlementService(txManager repository.TransactionManager, repo *repository.SettlementRepository, notifier *Notifier, audit AuditFunc) *SettlementService {
	return &SettlementService{txManager: txManager, repo: repo, notifier: notifier, audit: audit}
}

// Create settles every unsettled transaction closed up to the end of the UTC day cutoffDate.
func (s *SettlementService) Create(ctx context.Context, tenantID uuid.UUID, cutoffDate time.Time, note string, adminID uuid.UUID) (*entity.Settlement, error) {
	note, err := cleanNote(note)
	if err != nil {
		return nil, err
	}
	cutoff := utcDay(cutoffDate).AddDate(0, 0, 1)
	if cutoff.After(utcDay(time.Now())) {
		return nil, ErrCutoffNotPast
	}

	var created *entity.Settlement
	err = s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.repo.LockTenant(txCtx, tenantID); err != nil {
			return err
		}
		id := uuid.New()
		expected, err := s.repo.TakeTransactions(txCtx, tenantID, id, cutoff)
		if err != nil {
			return err
		}
		if !expected.IsPositive() {
			return ErrNothingToSettle
		}
		credit, err := s.repo.FreeCredit(txCtx, tenantID)
		if err != nil {
			return err
		}
		if err := s.repo.Create(txCtx, id, tenantID, cutoff, decimal.Min(credit, expected), note, adminID); err != nil {
			return err
		}
		if created, err = s.repo.Find(txCtx, id); err != nil {
			return err
		}
		return s.audit(txCtx, settlementAudit(created, adminID, "settlement.create", nil, map[string]any{
			"cutoff": cutoff, "expected_usd": created.ExpectedUsd, "carried_usd": created.CarriedUsd, "trade_count": created.TradeCount,
			"clawback_count": created.ClawbackCount, "note": note,
		}))
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// AddPayment records one bank transfer and releases the commission once everything is paid.
func (s *SettlementService) AddPayment(ctx context.Context, cmd SettlementPaymentCommand) (*entity.Settlement, error) {
	note, err := cleanNote(cmd.Note)
	if err != nil {
		return nil, err
	}
	reference := strings.TrimSpace(cmd.Reference)
	if !cmd.Amount.IsPositive() || cmd.Amount.GreaterThanOrEqual(maxAdjustment) || !cmd.Amount.Equal(cmd.Amount.Truncate(entity.SettlementPaymentPlaces)) ||
		reference == "" || utf8.RuneCountInString(reference) > maxPaymentReference || cmd.PaidAt.IsZero() || cmd.PaidAt.After(time.Now().Add(paidAtSkew)) {
		return nil, ErrInvalidPayment
	}

	return s.change(ctx, cmd.SettlementID, func(txCtx context.Context, st *entity.Settlement) error {
		// First, so that sending a payment twice says so even when it completed the settlement.
		used, err := s.repo.ReferenceUsed(txCtx, st.TenantID, reference)
		if err != nil {
			return err
		}
		if used {
			return repository.ErrDuplicateReference
		}
		if st.Status != entity.SettlementStatusOpen {
			return ErrSettlementNotOpen
		}
		if cmd.Amount.GreaterThan(st.OutstandingUsd) {
			return ErrPaymentAboveOutstanding
		}
		if err := s.repo.AddPayment(txCtx, st, entity.SettlementPayment{
			AmountUsd: cmd.Amount, Reference: reference, Note: note, PaidAt: cmd.PaidAt.UTC(),
		}, cmd.AdminID); err != nil {
			return err
		}
		paid := st.PaidUsd.Add(cmd.Amount)
		released := st.Covered().Add(cmd.Amount).GreaterThanOrEqual(st.ExpectedUsd)
		if released {
			if err := s.release(txCtx, st); err != nil {
				return err
			}
		}
		return s.audit(txCtx, settlementAudit(st, cmd.AdminID, "settlement.payment",
			map[string]any{"paid_usd": st.PaidUsd},
			map[string]any{
				"paid_usd": paid, "carried_usd": st.CarriedUsd, "expected_usd": st.ExpectedUsd, "amount_usd": cmd.Amount, "reference": reference,
				"paid_at": cmd.PaidAt.UTC(), "note": note, "released": released,
			}))
	})
}

// Release is for a settlement covered without a further payment: clawbacks lowered it, maybe below zero, or credit pays it.
// What is covered beyond the expected amount becomes credit for the next settlement (FreeCredit).
func (s *SettlementService) Release(ctx context.Context, id, adminID uuid.UUID) (*entity.Settlement, error) {
	return s.change(ctx, id, func(txCtx context.Context, st *entity.Settlement) error {
		if st.Status != entity.SettlementStatusOpen {
			return ErrSettlementNotOpen
		}
		if st.Covered().LessThan(st.ExpectedUsd) {
			return ErrSettlementUnderpaid
		}
		if err := s.release(txCtx, st); err != nil {
			return err
		}
		return s.audit(txCtx, settlementAudit(st, adminID, "settlement.release",
			map[string]any{"status": st.Status},
			map[string]any{"status": entity.SettlementStatusReleased, "paid_usd": st.PaidUsd, "carried_usd": st.CarriedUsd, "expected_usd": st.ExpectedUsd}))
	})
}

// Delete undoes a settlement nobody paid for; its transactions wait for the next one.
func (s *SettlementService) Delete(ctx context.Context, id, adminID uuid.UUID) error {
	st, err := s.repo.Find(ctx, id)
	if err != nil {
		return err
	}
	return s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		// A recall locks its trade before the settlement; keeping recalls out avoids a deadlock with ReturnTransactions.
		if err := s.repo.LockTenant(txCtx, st.TenantID); err != nil {
			return err
		}
		if err := s.repo.Lock(txCtx, id); err != nil {
			return err
		}
		if st, err = s.repo.Find(txCtx, id); err != nil {
			return err
		}
		if st.Status != entity.SettlementStatusOpen {
			return ErrSettlementNotOpen
		}
		if len(st.Payments) > 0 {
			return ErrSettlementHasPayments
		}
		if err := s.repo.ReturnTransactions(txCtx, id); err != nil {
			return err
		}
		if err := s.repo.Delete(txCtx, id); err != nil {
			return err
		}
		return s.audit(txCtx, settlementAudit(st, adminID, "settlement.delete",
			map[string]any{"cutoff": st.Cutoff, "expected_usd": st.ExpectedUsd, "carried_usd": st.CarriedUsd, "trade_count": st.TradeCount}, nil))
	})
}

// change runs fn on the locked settlement and returns its new state.
func (s *SettlementService) change(ctx context.Context, id uuid.UUID, fn func(ctx context.Context, st *entity.Settlement) error) (*entity.Settlement, error) {
	var updated *entity.Settlement
	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.repo.Lock(txCtx, id); err != nil {
			return err
		}
		st, err := s.repo.Find(txCtx, id)
		if err != nil {
			return err
		}
		if err := fn(txCtx, st); err != nil {
			return err
		}
		updated, err = s.repo.Find(txCtx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func (s *SettlementService) release(ctx context.Context, st *entity.Settlement) error {
	members, err := s.repo.Release(ctx, st, contracts.CurrencyUSD)
	if err != nil {
		return err
	}
	notices := make([]contracts.MemberNotice, len(members))
	for i, m := range members {
		notices[i] = contracts.MemberNotice{
			TenantID: st.TenantID, TenantUserID: m.TenantUserID, Kind: contracts.NoticeCommissionReleased,
			Title:   "Hoa hồng đã được đối soát",
			Message: moneyText(m.Amount) + " USD hoa hồng đã chuyển vào số dư khả dụng của bạn.",
		}
	}
	if err := s.notifier.Members(ctx, notices); err != nil {
		return err
	}
	return s.notifier.Partner(ctx, contracts.PartnerEvent{
		Type: contracts.PartnerCommissionSettled, TenantID: st.TenantID,
		Data: map[string]any{"settlement_id": st.ID, "amount_usd": st.ExpectedUsd, "cutoff": st.Cutoff.UTC()},
	})
}

func settlementAudit(s *entity.Settlement, adminID uuid.UUID, action string, oldValue, newValue any) adminaccess.Entry {
	return adminaccess.Entry{
		AdminID:    adminID,
		Action:     action,
		Category:   adminaccess.CategorySettlement,
		TenantID:   &s.TenantID,
		TargetType: "settlement",
		TargetID:   s.ID.String(),
		OldValue:   oldValue,
		NewValue:   newValue,
	}
}

func cleanNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > maxNoteLength {
		return "", ErrInvalidNote
	}
	return note, nil
}
