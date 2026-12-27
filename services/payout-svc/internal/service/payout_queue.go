package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
)

const (
	// queueRetry is how often payouts waiting for the vault are tried again.
	queueRetry = 5 * time.Minute
	// dailyMargin is how long after 00:00 UTC the new day is trusted: the vault goes by block time, not by this clock.
	dailyMargin = 2 * time.Minute
	// queueTTL is how long a payout may stay queued before it is refunded.
	queueTTL = 72 * time.Hour
	// queuedPayoutTimeout bounds one queued payout; it must stay well below staleSigning.
	queuedPayoutTimeout = 30 * time.Second
	// chainRetryDelay spaces the redeliveries of a request that failed only because the chain could not be read.
	chainRetryDelay = 15 * time.Second

	reasonSanctioned   = "the destination address is on a sanctions list"
	reasonQueueExpired = "the payout stayed queued for 72 hours without being sent"
)

// queueDecision is why a payout has to wait and until when.
type queueDecision struct {
	reason string
	next   time.Time
}

func waitsForVault(reason *string) bool {
	return reason != nil && strings.HasPrefix(*reason, "VAULT_")
}

// signOrQueue refuses, queues or signs an unsigned payout from its recorded withdrawal; it returns the transaction to broadcast.
// It runs inside a transaction under the signer lock.
func (s *payoutService) signOrQueue(ctx context.Context, p *entity.TrackedPayout, w *entity.WithdrawalRecord, now time.Time) (*blockchain.SignedTx, error) {
	// Nothing is signed yet, so refusing here is a safe refund (user-spec §6).
	reason := s.rejectReason(w)
	if reason == "" && common.IsHexAddress(w.WalletAddress) {
		sanctioned, err := s.sanctioned(ctx, common.HexToAddress(w.WalletAddress))
		if err != nil {
			return nil, err
		}
		if sanctioned {
			if err := s.alertAdmins(ctx, p, reasonSanctioned); err != nil {
				return nil, err
			}
			reason = reasonSanctioned
		}
	}
	if reason != "" {
		s.logger.WithContext(ctx).Warn("payout refused before signing", logger.String("withdrawal_id", p.WithdrawalID.String()), logger.String("reason", reason))
		return nil, s.fail(ctx, p, nil, reason, now)
	}

	wait, err := s.mustWait(ctx, p, w.Amount, now)
	if err != nil {
		return nil, err
	}
	if wait != nil && queueExpired(p, now) {
		return nil, s.fail(ctx, p, nil, reasonQueueExpired, now)
	}
	if wait != nil {
		return nil, s.queue(ctx, p, *wait, now)
	}
	return s.sign(ctx, p, w, now)
}

// mustWait tells whether the vault would revert this payout now but may pay it later; nil means it can be signed.
func (s *payoutService) mustWait(ctx context.Context, p *entity.TrackedPayout, amount decimal.Decimal, now time.Time) (*queueDecision, error) {
	// Payouts about to resume at midnight already count, or a small request would eat into the new limit first.
	ahead, err := s.repo.QueuedAhead(ctx, p, now.Add(2*dailyMargin))
	if err != nil {
		return nil, fmt.Errorf("find older queued payouts: %w", err)
	}
	if ahead != nil {
		return &queueDecision{*ahead.QueueReason, *ahead.NextAttemptAt}, nil
	}

	dayStart := now.UTC().Add(-dailyMargin).Truncate(24 * time.Hour)
	tomorrow := &queueDecision{entity.QueueDailyLimit, dayStart.Add(24*time.Hour + dailyMargin)}
	if daily := s.limits().Daily; daily.IsPositive() {
		spent, err := s.repo.SumSignedSince(ctx, dayStart)
		if err != nil {
			return nil, fmt.Errorf("sum today's payouts: %w", err)
		}
		if spent.Add(amount).GreaterThan(daily) {
			return tomorrow, nil
		}
	}

	paused, err := readChain(ctx, s, "vault_paused", s.chain.VaultPaused)
	if err != nil {
		return nil, err
	}
	if paused {
		return &queueDecision{entity.QueueVaultPaused, now.Add(queueRetry)}, nil
	}
	// Our sum goes by signing time, the vault's by block time, so around midnight only the vault knows its day.
	allowed, err := s.vaultCovers(ctx, amount, "vault_daily_remaining", s.chain.VaultDailyRemaining)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return tomorrow, nil
	}
	funded, err := s.vaultCovers(ctx, amount, "vault_available", s.chain.VaultAvailable)
	if err != nil {
		return nil, err
	}
	if !funded {
		return &queueDecision{entity.QueueVaultFunds, now.Add(queueRetry)}, nil
	}
	return nil, nil
}

// vaultCovers reports whether what the vault has left (funds or daily limit) covers amount on top of every payout already signed.
// In-flight payouts are always read before the vault: one mined in between is counted twice, never missed.
func (s *payoutService) vaultCovers(ctx context.Context, amount decimal.Decimal, method string, read func(context.Context) (decimal.Decimal, error)) (bool, error) {
	inFlight, err := s.repo.InFlight(ctx)
	if err != nil {
		return false, fmt.Errorf("list in-flight payouts: %w", err)
	}
	left, err := readChain(ctx, s, method, read)
	if err != nil || left.LessThan(amount) {
		return false, err
	}
	reserved := decimal.Zero
	for _, p := range inFlight {
		reserved = reserved.Add(p.Amount)
	}
	if left.GreaterThanOrEqual(amount.Add(reserved)) {
		return true, nil
	}

	// A mined payout still waiting for confirmations is already taken off by the vault, so only unmined ones are reserved.
	reserved = decimal.Zero
	for _, p := range inFlight {
		r, err := s.getReceipt(ctx, p.TxHash)
		if err != nil {
			return false, err
		}
		if !r.Found {
			reserved = reserved.Add(p.Amount)
		}
	}
	if left, err = readChain(ctx, s, method, read); err != nil {
		return false, err
	}
	return left.GreaterThanOrEqual(amount.Add(reserved)), nil
}

// queue parks an unsigned payout. The member is told the first time; admins when it starts to wait for the vault.
func (s *payoutService) queue(ctx context.Context, p *entity.TrackedPayout, d queueDecision, now time.Time) error {
	if err := s.repo.Queue(ctx, p.WithdrawalID, d.reason, d.next, now); err != nil {
		return err
	}
	if waitsForVault(&d.reason) {
		if err := s.repo.HoldVaultQueue(ctx, d.reason, d.next); err != nil {
			return err
		}
		if !waitsForVault(p.QueueReason) {
			if err := s.alertAdmins(ctx, p, "payout queued: "+d.reason); err != nil {
				return err
			}
		}
	}
	if p.QueuedSince != nil {
		return nil
	}
	s.incTx("queued")
	s.logger.WithContext(ctx).Warn("payout queued", logger.String("withdrawal_id", p.WithdrawalID.String()), logger.String("reason", d.reason))
	return s.save(ctx, NotificationOutboxService, s.topics.Notification, p.WithdrawalID, contracts.MemberNotice{
		TenantID:     p.TenantID,
		TenantUserID: p.TenantUserID,
		Kind:         contracts.NoticeWithdrawalQueued,
		Title:        "Lệnh rút đang chờ chi trả",
		Message: fmt.Sprintf("Lệnh rút %s USDT đang xếp hàng và sẽ tự động được gửi, bạn không cần tạo lệnh mới. Nếu sau 72 giờ chưa gửi được, tiền sẽ hoàn về số dư của bạn.",
			p.Amount.String()),
		Ref: p.WithdrawalID.String(),
	}.Event(now))
}

// ProcessQueue settles every due queued payout, oldest first. An error stops the cycle, so nothing overtakes the failed one.
func (s *payoutService) ProcessQueue(ctx context.Context) {
	for ctx.Err() == nil {
		now := s.now()
		// Skips the signer lock while the queue is idle.
		due, err := s.repo.HasDueQueued(ctx, now, now.Add(-queueTTL))
		if err == nil && due {
			due, err = s.processNextQueued(ctx)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.logger.WithContext(ctx).Error("process queued payout failed, will retry", logger.Error(err))
			return
		}
		if !due {
			return
		}
	}
}

func (s *payoutService) processNextQueued(ctx context.Context) (bool, error) {
	var p *entity.TrackedPayout
	err := s.repo.WithSignerLock(ctx, func(ctx context.Context) error {
		// A shutdown takes effect between payouts, never in the middle of one.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), queuedPayoutTimeout)
		defer cancel()
		var signed *blockchain.SignedTx
		err := s.repo.WithinTransaction(ctx, func(ctx context.Context) error {
			now := s.now()
			var err error
			if p, err = s.repo.NextQueued(ctx, now, now.Add(-queueTTL)); err != nil || p == nil {
				return err
			}
			ctx = logger.ContextWithRequestID(ctx, p.RequestID)
			if signed, err = s.settleQueued(ctx, p, now); err != nil {
				return err
			}
			return s.wakeQueueBehind(ctx, p, now)
		})
		if err != nil || signed == nil {
			return err
		}
		return s.broadcast(logger.ContextWithRequestID(ctx, p.RequestID), p.WithdrawalID, signed)
	})
	return p != nil, err
}

// settleQueued drops, refuses, refunds, keeps or signs one due payout; it returns the transaction to broadcast.
func (s *payoutService) settleQueued(ctx context.Context, p *entity.TrackedPayout, now time.Time) (*blockchain.SignedTx, error) {
	w, err := s.repo.FindWithdrawal(ctx, p.WithdrawalID)
	if err != nil && !errors.Is(err, repository.ErrWithdrawalNotFound) {
		return nil, fmt.Errorf("read recorded withdrawal: %w", err)
	}
	if w == nil || w.Status != contracts.WithdrawalStatusPending {
		return nil, s.dropQueued(ctx, p, now)
	}
	if !w.MatchesPayout(p) {
		return nil, s.needsReview(ctx, p, reasonMismatch, now)
	}
	signed, err := s.signOrQueue(ctx, p, w, now)
	if errors.Is(err, contracts.ErrChainRead) && queueExpired(p, now) {
		return nil, s.fail(ctx, p, nil, reasonQueueExpired, now)
	}
	return signed, err
}

// wakeQueueBehind lets the payouts behind p try for themselves once p no longer waits for the vault: they may fit now.
func (s *payoutService) wakeQueueBehind(ctx context.Context, p *entity.TrackedPayout, now time.Time) error {
	if !waitsForVault(p.QueueReason) {
		return nil
	}
	after, err := s.repo.FindByID(ctx, p.WithdrawalID)
	if err != nil || waitsForVault(after.QueueReason) {
		return err
	}
	return s.repo.WakeVaultQueue(ctx, now)
}

func queueExpired(p *entity.TrackedPayout, now time.Time) bool {
	return p.QueuedSince != nil && !now.Before(p.QueuedSince.Add(queueTTL))
}

// dropQueued closes a queued payout whose withdrawal was settled elsewhere. It sends no status event: a FAILED one would ask for another refund.
func (s *payoutService) dropQueued(ctx context.Context, p *entity.TrackedPayout, now time.Time) error {
	reason := errNotPayable.Error()
	if err := s.repo.Transition(ctx, p.WithdrawalID, repository.Transition{
		From: []string{entity.StatusQueued}, Status: contracts.WithdrawalStatusFailed, FailureReason: &reason, At: now,
	}); err != nil {
		return err
	}
	s.incTx("failed")
	return s.alertAdmins(ctx, p, reason)
}

// readChain bounds one chain read; its error is transient and carries contracts.ErrChainRead.
func readChain[T any](ctx context.Context, s *payoutService, method string, read func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, s.receiptTimeout)
	defer cancel()
	started := time.Now()
	v, err := read(ctx)
	s.observeRPC(method, started, err)
	if err != nil {
		return v, fmt.Errorf("%w: %w", contracts.ErrChainRead, err)
	}
	return v, nil
}

func (s *payoutService) VaultAvailable(ctx context.Context) (decimal.Decimal, error) {
	return readChain(ctx, s, "vault_available", s.chain.VaultAvailable)
}

func (s *payoutService) sanctioned(ctx context.Context, address common.Address) (bool, error) {
	return readChain(ctx, s, "is_sanctioned", func(ctx context.Context) (bool, error) { return s.chain.IsSanctioned(ctx, address) })
}

func (s *payoutService) ScreenAddress(ctx context.Context, address string) (bool, error) {
	if !common.IsHexAddress(address) {
		return false, fmt.Errorf("invalid address %q", address)
	}
	return s.sanctioned(ctx, common.HexToAddress(address))
}

func (s *payoutService) Ledger(ctx context.Context, since time.Time) (entity.PayoutLedger, error) {
	signed, err := s.repo.SignedSince(ctx, since)
	if err != nil {
		return entity.PayoutLedger{}, err
	}
	ledger := entity.PayoutLedger{Payouts: make([]entity.LedgerPayout, len(signed))}
	for i, p := range signed {
		ledger.Payouts[i] = entity.LedgerPayout{PayoutID: blockchain.PayoutID(p.WithdrawalID).Hex(), Wallet: p.Wallet, Gross: p.Gross}
	}
	return ledger, nil
}

// retryLater delays the redelivery of a request that only an unreadable chain held back.
func retryLater(err error) error {
	if errors.Is(err, contracts.ErrChainRead) {
		return &database.RetryAfterError{Err: err, Delay: chainRetryDelay}
	}
	return err
}
