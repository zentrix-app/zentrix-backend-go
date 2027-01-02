package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
	ErrCutoffNotPast           = errors.New("cutoff_date must be before today (UTC); leave it out to settle until now")
	ErrNothingToSettle         = errors.New("the broker owes nothing for this period")
	ErrSettlementNotOpen       = errors.New("settlement is already released")
	ErrSettlementHasPayments   = errors.New("settlement already has payments")
	ErrSettlementUnderpaid     = errors.New("the broker has not paid the whole expected amount")
	ErrPaymentAboveOutstanding = errors.New("payment is larger than the outstanding amount")
	ErrInvalidPayment          = errors.New("payment needs a positive amount with at most 2 decimals, a reference of at most 120 characters and a payment time that is not in the future")
	ErrPaymentFromChain        = errors.New("the server reads this transfer from the chain and books it by itself")
	ErrStatementMismatch       = errors.New("broker statements differ from the recorded trades")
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
	// AllowOverpaid accepts more than the outstanding amount; the excess becomes credit on release.
	AllowOverpaid bool
}

// StatementCheck returns those of days (YYYY-MM-DD, UTC) whose statement differs from the recorded trades, oldest first.
type StatementCheck func(ctx context.Context, tenantID uuid.UUID, days []string) ([]string, error)

// SettlementService records the broker's payments and, once an admin approves, makes the commission available. Lock order: tenant, settlement, wallets.
type SettlementService struct {
	txManager repository.TransactionManager
	repo      *repository.SettlementRepository
	notifier  *Notifier
	audit     AuditFunc
	// statements is nil when wallet-svc runs without admin-svc; releases are then not checked against statements.
	statements StatementCheck
}

func NewSettlementService(txManager repository.TransactionManager, repo *repository.SettlementRepository, notifier *Notifier, audit AuditFunc, statements StatementCheck) *SettlementService {
	return &SettlementService{txManager: txManager, repo: repo, notifier: notifier, audit: audit, statements: statements}
}

// Create settles every unsettled transaction closed up to the end of the UTC day cutoffDate, or closed until now when it is nil.
func (s *SettlementService) Create(ctx context.Context, tenantID uuid.UUID, cutoffDate *time.Time, note string, adminID uuid.UUID) (*entity.Settlement, error) {
	note, err := cleanNote(note)
	if err != nil {
		return nil, err
	}
	cutoff := time.Now().UTC().Truncate(time.Microsecond) // what the column stores
	if cutoffDate != nil {
		end := utcDay(*cutoffDate).AddDate(0, 0, 1)
		if end.After(cutoff) {
			return nil, ErrCutoffNotPast
		}
		cutoff = end
	}

	var created *entity.Settlement
	err = s.txManager.WithinTransaction(ctx, func(txCtx context.Context) (err error) {
		if err := s.repo.LockTenant(txCtx, tenantID); err != nil {
			return err
		}
		if created, err = s.open(txCtx, tenantID, cutoff, entity.SettlementSourceManual, note, &adminID); err != nil {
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

// open makes the settlement of everything unsettled before cutoff. The caller holds LockTenant and rolls back on an error.
func (s *SettlementService) open(ctx context.Context, tenantID uuid.UUID, cutoff time.Time, source, note string, adminID *uuid.UUID) (*entity.Settlement, error) {
	id := uuid.New()
	expected, err := s.repo.TakeTransactions(ctx, tenantID, id, cutoff)
	if err != nil {
		return nil, err
	}
	if !expected.IsPositive() {
		return nil, ErrNothingToSettle
	}
	credit, err := s.repo.FreeCredit(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if err := s.repo.Create(ctx, &entity.Settlement{
		ID: id, TenantID: tenantID, Cutoff: cutoff, Source: source, CarriedUsd: decimal.Min(credit, expected), Note: note,
	}, adminID); err != nil {
		return nil, err
	}
	return s.repo.Find(ctx, id)
}

// AddPayment only records one bank transfer; the commission stays held until Release.
func (s *SettlementService) AddPayment(ctx context.Context, cmd SettlementPaymentCommand) (*entity.Settlement, error) {
	note, err := cleanNote(cmd.Note)
	if err != nil {
		return nil, err
	}
	reference := cleanReference(cmd.Reference)
	if !cmd.Amount.IsPositive() || cmd.Amount.GreaterThanOrEqual(maxAdjustment) || !cmd.Amount.Equal(cmd.Amount.Truncate(entity.SettlementPaymentPlaces)) ||
		reference == "" || utf8.RuneCountInString(reference) > maxPaymentReference || cmd.PaidAt.IsZero() || cmd.PaidAt.After(time.Now().Add(paidAtSkew)) {
		return nil, ErrInvalidPayment
	}

	return s.change(ctx, cmd.SettlementID, func(txCtx context.Context, st *entity.Settlement) error {
		// First, so that sending a payment twice says so even after the release.
		used, err := s.repo.ReferenceUsed(txCtx, st.TenantID, reference)
		if err != nil {
			return err
		}
		if used {
			return repository.ErrDuplicateReference
		}
		onChain, err := s.repo.IsDeposit(txCtx, reference)
		if err != nil {
			return err
		}
		if onChain {
			return ErrPaymentFromChain
		}
		if st.Status != entity.SettlementStatusOpen {
			return ErrSettlementNotOpen
		}
		if !cmd.AllowOverpaid && cmd.Amount.GreaterThan(st.OutstandingUsd) {
			return ErrPaymentAboveOutstanding
		}
		if err := s.repo.AddPayment(txCtx, st, entity.SettlementPayment{
			AmountUsd: cmd.Amount, Reference: reference, Note: note, PaidAt: cmd.PaidAt.UTC(),
		}, &cmd.AdminID); err != nil {
			return err
		}
		paid := st.PaidUsd.Add(cmd.Amount)
		return s.audit(txCtx, settlementAudit(st, cmd.AdminID, "settlement.payment",
			map[string]any{"paid_usd": st.PaidUsd},
			map[string]any{
				"paid_usd": paid, "carried_usd": st.CarriedUsd, "expected_usd": st.ExpectedUsd, "amount_usd": cmd.Amount, "reference": reference,
				"paid_at": cmd.PaidAt.UTC(), "note": note, "allow_overpaid": cmd.AllowOverpaid,
			}))
	})
}

// VoidPayment removes a mistyped payment of an open settlement; the audit log keeps it.
func (s *SettlementService) VoidPayment(ctx context.Context, id, paymentID, adminID uuid.UUID) (*entity.Settlement, error) {
	return s.change(ctx, id, func(txCtx context.Context, st *entity.Settlement) error {
		if st.Status != entity.SettlementStatusOpen {
			return ErrSettlementNotOpen
		}
		i := slices.IndexFunc(st.Payments, func(p entity.SettlementPayment) bool { return p.ID == paymentID })
		if i < 0 {
			return repository.ErrSettlementPaymentNotFound
		}
		if st.Payments[i].DepositID != nil {
			return ErrPaymentFromChain
		}
		if err := s.repo.DeletePayment(txCtx, id, paymentID); err != nil {
			return err
		}
		p := st.Payments[i]
		return s.audit(txCtx, settlementAudit(st, adminID, "settlement.payment_void",
			map[string]any{"paid_usd": st.PaidUsd, "payment_id": p.ID, "amount_usd": p.AmountUsd, "reference": p.Reference, "paid_at": p.PaidAt, "note": p.Note},
			map[string]any{"paid_usd": st.PaidUsd.Sub(p.AmountUsd)}))
	})
}

// Release is the admin's approval of the broker's money. Only it and the realtime rule make held commission available.
// What is covered beyond the expected amount becomes credit for the next settlement (FreeCredit).
// overrideReason is needed when a statement of the settlement's days differs from the recorded trades.
func (s *SettlementService) Release(ctx context.Context, id, adminID uuid.UUID, overrideReason string) (*entity.Settlement, error) {
	overrideReason, err := cleanNote(overrideReason)
	if err != nil {
		return nil, err
	}
	return s.change(ctx, id, func(txCtx context.Context, st *entity.Settlement) error {
		if st.Status != entity.SettlementStatusOpen {
			return ErrSettlementNotOpen
		}
		if st.Covered().LessThan(st.ExpectedUsd) {
			return ErrSettlementUnderpaid
		}
		days, err := s.repo.SettlementDays(txCtx, id)
		if err != nil {
			return err
		}
		differ, err := s.differingDays(txCtx, st.TenantID, days)
		if err != nil {
			return err
		}
		if len(differ) > 0 && overrideReason == "" {
			return fmt.Errorf("%w on %s", ErrStatementMismatch, strings.Join(differ, ", "))
		}
		fee, err := s.release(txCtx, st, false)
		if err != nil {
			return err
		}
		released := map[string]any{"status": entity.SettlementStatusReleased, "paid_usd": st.PaidUsd, "carried_usd": st.CarriedUsd, "expected_usd": st.ExpectedUsd}
		if len(differ) > 0 {
			released["differing_statements"], released["override_reason"] = differ, overrideReason
		}
		if err := s.audit(txCtx, settlementAudit(st, adminID, "settlement.release", map[string]any{"status": st.Status}, released)); err != nil || fee.IsZero() {
			return err
		}
		// An entry of its own: the operators of the broker read the one above.
		return s.audit(txCtx, platformAudit(adminID, "platform_fee.release", "settlement", id, nil, map[string]any{"platform_fee_usd": fee}))
	})
}

func (s *SettlementService) differingDays(ctx context.Context, tenantID uuid.UUID, days []string) ([]string, error) {
	if s.statements == nil || len(days) == 0 {
		return nil, nil
	}
	return s.statements(ctx, tenantID, days)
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

// change runs fn on the locked settlement and returns its new state. The tenant lock keeps the automation out, so a transfer
// is never booked twice.
func (s *SettlementService) change(ctx context.Context, id uuid.UUID, fn func(ctx context.Context, st *entity.Settlement) error) (*entity.Settlement, error) {
	var updated *entity.Settlement
	st, err := s.repo.Find(ctx, id)
	if err != nil {
		return nil, err
	}
	err = s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.repo.LockTenant(txCtx, st.TenantID); err != nil {
			return err
		}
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

// release moves the commission, tells the members and returns the platform fee, which nobody outside Zentrix may learn. A
// realtime broker is released many times a day, so its members hear of the first time only.
func (s *SettlementService) release(ctx context.Context, st *entity.Settlement, realtime bool) (decimal.Decimal, error) {
	members, fee, err := s.repo.Release(ctx, st, contracts.CurrencyUSD)
	if err != nil {
		return fee, err
	}
	var told map[uuid.UUID]bool
	text := " USD hoa hồng đã chuyển vào số dư khả dụng của bạn."
	if realtime {
		ids := make([]uuid.UUID, len(members))
		for i, m := range members {
			ids[i] = m.TenantUserID
		}
		if told, err = s.repo.ReleasedToday(ctx, st.ID, ids); err != nil {
			return fee, err
		}
		text += " Các khoản tiếp theo trong ngày sẽ tự vào ví, không báo thêm."
	}
	notices := make([]contracts.MemberNotice, 0, len(members))
	for _, m := range members {
		if told[m.TenantUserID] {
			continue
		}
		notices = append(notices, contracts.MemberNotice{
			TenantID: st.TenantID, TenantUserID: m.TenantUserID, Kind: contracts.NoticeCommissionReleased,
			Title:   "Hoa hồng đã được đối soát",
			Message: moneyText(m.Amount) + text,
		})
	}
	if err := s.notifier.Members(ctx, notices); err != nil {
		return fee, err
	}
	return fee, s.notifier.Partner(ctx, contracts.PartnerEvent{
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

// cleanReference makes one bank code compare equal however it was typed.
func cleanReference(reference string) string {
	return strings.ToUpper(strings.Join(strings.Fields(reference), ""))
}

func cleanNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > maxNoteLength {
		return "", ErrInvalidNote
	}
	return note, nil
}
