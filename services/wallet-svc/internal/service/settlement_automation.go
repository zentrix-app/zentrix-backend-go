package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

var (
	ErrInvalidSettlementMode = errors.New("mode must be MANUAL, DAILY, WEEKLY, MONTHLY or REALTIME")
	ErrTreasuryNotConfigured = errors.New("the server reads no treasury, so it cannot tell when the broker paid")
	ErrInvalidBrokerWallet   = errors.New("a broker wallet needs an address of 0x and 40 hex digits that is not the treasury, and a label of at most 100 characters")
)

const (
	// realtimeEvery bounds the settlements of a broker whose prepaid money covers every new trade. Money that just arrived never waits.
	realtimeEvery = 5 * time.Minute
	// blockedRetry is how long a realtime release stopped by a statement waits before the statement is compared again.
	blockedRetry = 5 * time.Minute
	// maxScansPerRun lets other work continue while the chain is caught up after a long stop.
	maxScansPerRun = 20

	maxWalletLabel = 100
)

// SettlementAutomation reads what brokers pay on chain, books it, and makes settlements by each broker's rule.
// RunOnce is called by one worker at a time; several servers may run it together.
type SettlementAutomation struct {
	*SettlementService
	source  contracts.DepositSource // nil: nothing is read from the chain
	retryAt map[uuid.UUID]time.Time
}

func NewSettlementAutomation(settlements *SettlementService, source contracts.DepositSource) *SettlementAutomation {
	return &SettlementAutomation{SettlementService: settlements, source: source, retryAt: map[uuid.UUID]time.Time{}}
}

// RunOnce handles each broker in its own transaction, so one that fails does not hold up the others.
func (a *SettlementAutomation) RunOnce(ctx context.Context) error {
	failed := []error{a.readDeposits(ctx)}
	tenants, err := a.repo.AutomationTenants(ctx)
	if err != nil {
		return errors.Join(append(failed, fmt.Errorf("list brokers to settle: %w", err))...)
	}
	for _, id := range tenants {
		if err := a.runTenant(ctx, id); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			failed = append(failed, fmt.Errorf("settle broker %s: %w", id, err))
		}
	}
	return errors.Join(failed...)
}

func (a *SettlementAutomation) readDeposits(ctx context.Context) error {
	if a.source == nil {
		return nil
	}
	account := a.source.Account()
	for range maxScansPerRun {
		after, err := a.repo.LastScannedBlock(ctx, account)
		if err != nil {
			return err
		}
		scan, err := a.source.Scan(ctx, after)
		if err != nil {
			return err
		}
		if err := a.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
			return a.repo.SaveScan(txCtx, account, after, scan)
		}); err != nil {
			return fmt.Errorf("save deposits up to block %d: %w", scan.To, err)
		}
		if !scan.More {
			return nil
		}
	}
	return nil
}

func (a *SettlementAutomation) runTenant(ctx context.Context, tenantID uuid.UUID) error {
	return a.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := a.repo.LockTenant(txCtx, tenantID); err != nil {
			return err
		}
		rule, err := a.repo.Rule(txCtx, tenantID)
		if err != nil {
			return err
		}
		if err := a.repo.ClaimDeposits(txCtx, tenantID); err != nil {
			return err
		}
		if err := a.runSchedule(txCtx, rule); err != nil {
			return err
		}
		open, err := a.repo.OpenSettlements(txCtx, tenantID)
		if err != nil {
			return err
		}
		realtime := rule.Active && rule.Mode == entity.SettlementModeRealtime && !time.Now().Before(a.retryAt[tenantID])
		for _, id := range open {
			st, err := a.payFromDeposits(txCtx, id)
			if err != nil {
				return err
			}
			// Money an admin typed in still needs the admin's approval.
			if !realtime || !st.PaidOnChain() {
				realtime = false
				continue
			}
			if realtime, err = a.releaseRealtime(txCtx, rule, st); err != nil {
				return err
			}
		}
		if !realtime {
			return nil
		}
		return a.settleFunded(txCtx, rule)
	})
}

// runSchedule settles the last ended period once; a period in which the broker owes nothing is left to the next one.
func (a *SettlementAutomation) runSchedule(ctx context.Context, rule *entity.SettlementRule) error {
	cutoff, scheduled := rule.Mode.PeriodEnd(time.Now())
	if !scheduled || !rule.Active || (rule.LastCutoff != nil && !cutoff.After(*rule.LastCutoff)) {
		return nil
	}
	owed, err := a.repo.UnsettledSum(ctx, rule.TenantID, cutoff)
	if err != nil {
		return err
	}
	if owed.IsPositive() {
		if _, err := a.open(ctx, rule.TenantID, cutoff, entity.SettlementSourceSchedule, "", nil); err != nil {
			return err
		}
	}
	return a.repo.SetLastCutoff(ctx, rule.TenantID, cutoff)
}

// payFromDeposits books waiting money on an open settlement and returns its new state.
func (a *SettlementAutomation) payFromDeposits(ctx context.Context, id uuid.UUID) (*entity.Settlement, error) {
	if err := a.repo.Lock(ctx, id); err != nil {
		return nil, err
	}
	st, err := a.repo.Find(ctx, id)
	if err != nil {
		return nil, err
	}
	need := st.ExpectedUsd.Sub(st.Covered())
	if !need.IsPositive() {
		return st, nil
	}
	deposits, err := a.repo.WaitingDeposits(ctx, st.TenantID)
	if err != nil || len(deposits) == 0 {
		return st, err
	}
	for _, d := range deposits {
		if !need.IsPositive() {
			break
		}
		amount := decimal.Min(need, d.Remaining)
		if err := a.repo.AddPayment(ctx, st, entity.SettlementPayment{
			AmountUsd: amount, Reference: cleanReference(d.TxHash), PaidAt: d.ReceivedAt, DepositID: &d.ID,
		}, nil); err != nil {
			return nil, err
		}
		if err := a.repo.UseDeposit(ctx, d.ID, amount); err != nil {
			return nil, err
		}
		need = need.Sub(amount)
	}
	return a.repo.Find(ctx, id)
}

// settleFunded settles and releases as many of the oldest trades as the broker's money covers.
func (a *SettlementAutomation) settleFunded(ctx context.Context, rule *entity.SettlementRule) error {
	last, newMoney, err := a.repo.RealtimeSince(ctx, rule.TenantID)
	if err != nil || (!newMoney && time.Since(last) < realtimeEvery) {
		return err
	}
	funds, err := a.repo.FreeCredit(ctx, rule.TenantID)
	if err != nil {
		return err
	}
	deposits, err := a.repo.WaitingDeposits(ctx, rule.TenantID)
	if err != nil {
		return err
	}
	for _, d := range deposits {
		funds = funds.Add(d.Remaining)
	}
	if !funds.IsPositive() {
		return a.block(ctx, rule, nil)
	}
	cutoff, err := a.repo.FundedCutoff(ctx, rule.TenantID, funds)
	if err != nil {
		return err
	}
	if cutoff == nil {
		return a.block(ctx, rule, nil)
	}
	days, err := a.repo.UnsettledDays(ctx, rule.TenantID, *cutoff)
	if err != nil {
		return err
	}
	if match, err := a.statementsMatch(ctx, rule, days); err != nil || !match {
		return err
	}
	st, err := a.open(ctx, rule.TenantID, *cutoff, entity.SettlementSourceRealtime, "", nil)
	if err != nil {
		return err
	}
	if st, err = a.payFromDeposits(ctx, st.ID); err != nil {
		return err
	}
	// A late trade recorded since the cutoff was chosen may cost more than the money left; it then waits for the next transfer.
	if st.Covered().LessThan(st.ExpectedUsd) {
		return nil
	}
	_, err = a.release(ctx, st, true)
	return err
}

// releaseRealtime releases an open settlement the chain paid for; false means it stays open.
func (a *SettlementAutomation) releaseRealtime(ctx context.Context, rule *entity.SettlementRule, st *entity.Settlement) (bool, error) {
	if st.Covered().LessThan(st.ExpectedUsd) {
		return false, nil
	}
	days, err := a.repo.SettlementDays(ctx, st.ID)
	if err != nil {
		return false, err
	}
	if match, err := a.statementsMatch(ctx, rule, days); err != nil || !match {
		return false, err
	}
	_, err = a.release(ctx, st, true)
	return true, err
}

// statementsMatch stops the realtime release while a statement of days differs from the recorded trades.
func (a *SettlementAutomation) statementsMatch(ctx context.Context, rule *entity.SettlementRule, days []string) (bool, error) {
	differ, err := a.differingDays(ctx, rule.TenantID, days)
	if err != nil {
		return false, err
	}
	if len(differ) == 0 {
		return true, a.block(ctx, rule, nil)
	}
	a.retryAt[rule.TenantID] = time.Now().Add(blockedRetry)
	return false, a.block(ctx, rule, &differ[0])
}

func (a *SettlementAutomation) block(ctx context.Context, rule *entity.SettlementRule, day *string) error {
	if day == rule.BlockedDate || (day != nil && rule.BlockedDate != nil && *day == *rule.BlockedDate) {
		return nil
	}
	rule.BlockedDate = day
	return a.repo.SetBlockedDate(ctx, rule.TenantID, day)
}

// SetMode changes how a broker is settled from now on; settlements that exist stay as they are.
func (a *SettlementAutomation) SetMode(ctx context.Context, tenantID uuid.UUID, mode entity.SettlementMode, adminID uuid.UUID) error {
	if !mode.Valid() {
		return ErrInvalidSettlementMode
	}
	if mode == entity.SettlementModeRealtime && a.source == nil {
		return ErrTreasuryNotConfigured
	}
	return a.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := a.repo.LockTenant(txCtx, tenantID); err != nil {
			return err
		}
		rule, err := a.repo.Rule(txCtx, tenantID)
		if err != nil || rule.Mode == mode {
			return err
		}
		if err := a.repo.SetMode(txCtx, tenantID, mode, adminID); err != nil {
			return err
		}
		return a.auditRule(txCtx, adminID, "settlement.rule_update", &tenantID, "tenant", tenantID.String(),
			map[string]any{"mode": rule.Mode}, map[string]any{"mode": mode})
	})
}

// AddWallet makes address a sender of the broker; the next run also claims what it sent before.
func (a *SettlementAutomation) AddWallet(ctx context.Context, tenantID uuid.UUID, address, label string, adminID uuid.UUID) (*entity.BrokerWallet, error) {
	address, label = strings.TrimSpace(address), strings.TrimSpace(label)
	if !evmAddressRegex.MatchString(address) || utf8.RuneCountInString(label) > maxWalletLabel {
		return nil, ErrInvalidBrokerWallet
	}
	address = strings.ToLower(address)
	if a.source != nil && address == a.source.Account().Treasury {
		return nil, ErrInvalidBrokerWallet
	}
	var wallet *entity.BrokerWallet
	err := a.txManager.WithinTransaction(ctx, func(txCtx context.Context) (err error) {
		if wallet, err = a.repo.AddBrokerWallet(txCtx, tenantID, address, label, adminID); err != nil {
			return err
		}
		return a.auditRule(txCtx, adminID, "settlement.wallet_add", &tenantID, "broker_wallet", wallet.ID.String(), nil,
			map[string]any{"address": address, "label": label})
	})
	if err != nil {
		return nil, err
	}
	return wallet, nil
}

// RemoveWallet stops counting new transfers of the wallet; those already received stay with the broker.
func (a *SettlementAutomation) RemoveWallet(ctx context.Context, id, adminID uuid.UUID) error {
	return a.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		w, err := a.repo.DeleteBrokerWallet(txCtx, id)
		if err != nil {
			return err
		}
		return a.auditRule(txCtx, adminID, "settlement.wallet_remove", &w.TenantID, "broker_wallet", id.String(),
			map[string]any{"address": w.Address, "label": w.Label}, nil)
	})
}

// IgnoreDeposit marks a transfer of an unknown sender as no broker's payment.
func (a *SettlementAutomation) IgnoreDeposit(ctx context.Context, id uuid.UUID, reason string, adminID uuid.UUID) error {
	reason, err := cleanNote(reason)
	if err != nil {
		return err
	}
	if reason == "" {
		return ErrInvalidNote
	}
	return a.setIgnored(ctx, id, true, reason, adminID, "settlement.deposit_ignore")
}

func (a *SettlementAutomation) RestoreDeposit(ctx context.Context, id, adminID uuid.UUID) error {
	return a.setIgnored(ctx, id, false, "", adminID, "settlement.deposit_restore")
}

func (a *SettlementAutomation) setIgnored(ctx context.Context, id uuid.UUID, ignored bool, reason string, adminID uuid.UUID, action string) error {
	return a.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		hash, err := a.repo.SetDepositIgnored(txCtx, id, ignored, reason)
		if err != nil {
			return err
		}
		return a.auditRule(txCtx, adminID, action, nil, "deposit", id.String(), nil, map[string]any{"tx_hash": hash, "reason": reason})
	})
}

func (a *SettlementAutomation) auditRule(ctx context.Context, adminID uuid.UUID, action string, tenantID *uuid.UUID, target, id string, oldValue, newValue any) error {
	return a.audit(ctx, adminaccess.Entry{AdminID: adminID, Action: action, Category: adminaccess.CategorySettlement, TenantID: tenantID,
		TargetType: target, TargetID: id, OldValue: oldValue, NewValue: newValue})
}
