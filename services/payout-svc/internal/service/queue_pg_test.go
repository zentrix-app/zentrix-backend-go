//go:build pgintegration

package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
)

const (
	eventQueued = "notif:" + string(contracts.TemplateMemberNotice)
	eventAlert  = "notif:" + string(contracts.TemplateAdminAlert)
)

// setClock pins the service clock and returns a way to move it.
func (e *env) setClock(at time.Time) func(time.Duration) {
	var mu sync.Mutex
	e.svc.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return at }
	return func(d time.Duration) { mu.Lock(); defer mu.Unlock(); at = at.Add(d) }
}

// request sends a withdrawal of the given amount and returns its id.
func (e *env) request(amount string) uuid.UUID {
	e.t.Helper()
	req := e.newRequest("")
	req.Amount = decimal.RequireFromString(amount)
	req.ReceiveAmount = req.Amount.Sub(req.Fee)
	if _, err := e.pool.Exec(context.Background(), `UPDATE withdrawals SET amount = $2, receive_amount = $3 WHERE id = $1`,
		req.WithdrawalID, req.Amount, req.ReceiveAmount); err != nil {
		e.t.Fatal(err)
	}
	if err := e.svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
		e.t.Fatal(err)
	}
	return req.WithdrawalID
}

func (e *env) fund(amount int64) {
	e.chain.mu.Lock()
	defer e.chain.mu.Unlock()
	e.chain.available = decimal.NewFromInt(amount)
}

func (e *env) wantQueued(id uuid.UUID, reason string, next time.Time) {
	e.t.Helper()
	p := e.payout(id)
	if p.Status != entity.StatusQueued || p.TxHash != "" || *p.QueueReason != reason || !p.NextAttemptAt.Equal(next) {
		e.t.Fatalf("payout = %s %v next %v, want QUEUED %s at %v", p.Status, p.QueueReason, p.NextAttemptAt, reason, next)
	}
}

func (e *env) wantStatus(id uuid.UUID, status string) {
	e.t.Helper()
	if p := e.payout(id); p.Status != status {
		e.t.Fatalf("status = %s (%v), want %s", p.Status, p.FailureReason, status)
	}
}

// restarted is another process on the same database: nothing in memory carries over.
func (e *env) restarted() *payoutService {
	svc := NewPayoutService(repository.NewPayoutRepository(e.pool), database.NewOutboxRepository(e.pool), e.chain,
		e.svc.topics, 15, 2*time.Hour, logger.NewNopLogger(), WithLimitsFunc(e.svc.limits)).(*payoutService)
	svc.now = e.svc.now
	return svc
}

var queueStart = time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

func TestPG_QueuedPayoutIsSignedOnceAfterFundsArrive(t *testing.T) {
	e := newEnv(t)
	advance := e.setClock(queueStart)
	e.fund(100)
	id := e.request("400")
	e.wantQueued(id, entity.QueueVaultFunds, queueStart.Add(queueRetry))
	if check, err := e.svc.CheckRefund(context.Background(), id); err != nil || check.Code != contracts.ChainTransferCanLand {
		t.Fatalf("a queued payout may still be sent, so no admin may refund it: %+v %v", check, err)
	}

	// Still short: it keeps waiting without telling anyone again.
	advance(queueRetry)
	e.svc.ProcessQueue(context.Background())
	e.wantQueued(id, entity.QueueVaultFunds, queueStart.Add(2*queueRetry))
	wantEvents(t, e.events(id), eventQueued, eventAlert)

	e.fund(400)
	e.svc.ProcessQueue(context.Background()) // not due yet
	e.wantStatus(id, entity.StatusQueued)

	advance(queueRetry)
	workers := []*payoutService{e.restarted(), e.restarted()}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() { workers[i%2].ProcessQueue(context.Background()) })
	}
	wg.Wait()
	if s, b := e.chain.counts(); s != 1 || b != 1 {
		t.Fatalf("signs=%d broadcasts=%d, want 1 and 1", s, b)
	}
	p := e.payout(id)
	if p.Status != contracts.WithdrawalStatusBroadcast || p.QueueReason != nil || p.NextAttemptAt != nil || !p.BroadcastAt.Equal(queueStart.Add(2*queueRetry)) {
		t.Fatalf("payout = %+v", p)
	}
	wantEvents(t, e.events(id), eventQueued, eventAlert, "status:BROADCAST")
}

// The process dies after the hash is committed: the next one tracks that hash and never signs again.
func TestPG_QueuedPayoutSurvivesARestartAfterSigning(t *testing.T) {
	e := newEnv(t)
	advance := e.setClock(queueStart)
	e.fund(100)
	id := e.request("400")
	e.fund(400)
	advance(queueRetry)
	crashed := e.restarted()
	crashed.repo = failLockAlways{crashed.repo}
	crashed.ProcessQueue(context.Background())
	e.wantStatus(id, entity.StatusSigning)

	next := e.restarted()
	next.ProcessQueue(context.Background())
	advance(staleSigning + time.Second)
	next.CheckPendingConfirmations(context.Background())
	e.wantStatus(id, contracts.WithdrawalStatusBroadcast)
	if s, _ := e.chain.counts(); s != 1 {
		t.Fatalf("signs = %d, want 1", s)
	}
}

// A payout queued yesterday and signed today must count toward today's limit even before its broadcast is recorded.
func TestPG_SignedFromQueueCountsTowardTheDayItWasSigned(t *testing.T) {
	e := newEnv(t)
	e.svc.limits = func() Limits { return Limits{Daily: decimal.NewFromInt(500)} }
	advance := e.setClock(queueStart)
	e.fund(0)
	first := e.request("400")
	e.fund(10_000)
	advance(24 * time.Hour)
	crashed := e.restarted()
	crashed.repo = failLockAlways{crashed.repo}
	crashed.ProcessQueue(context.Background())
	e.wantStatus(first, entity.StatusSigning)
	e.wantStatus(e.request("400"), entity.StatusQueued)
}

func TestPG_DailyLimitResumesAfterMidnightUTC(t *testing.T) {
	e := newEnv(t)
	e.svc.limits = func() Limits { return Limits{Daily: decimal.NewFromInt(1000)} }
	advance := e.setClock(queueStart)
	midnight := time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)
	resume := midnight.Add(dailyMargin)
	e.wantStatus(e.request("700"), contracts.WithdrawalStatusBroadcast)
	older, younger := e.request("900"), e.request("400")
	e.wantQueued(older, entity.QueueDailyLimit, resume)
	// Only the member hears about the daily limit.
	wantEvents(t, e.events(older), eventQueued)

	advance(midnight.Sub(queueStart) + time.Second)
	e.svc.ProcessQueue(context.Background())
	e.wantStatus(older, entity.StatusQueued) // the last block may still belong to yesterday
	// A small request right after midnight must not eat into the limit before the ones that waited.
	fresh := e.request("200")
	e.wantQueued(fresh, entity.QueueDailyLimit, resume)

	advance(dailyMargin - time.Second)
	e.svc.ProcessQueue(context.Background())
	e.wantStatus(older, contracts.WithdrawalStatusBroadcast)
	e.wantQueued(younger, entity.QueueDailyLimit, resume.Add(24*time.Hour))
	e.wantQueued(fresh, entity.QueueDailyLimit, resume.Add(24*time.Hour))
}

// The vault counts by block time: a payout signed yesterday but mined today uses today's limit, which our own sum misses.
func TestPG_VaultDailyLimitDecides(t *testing.T) {
	e := newEnv(t)
	advance := e.setClock(queueStart)
	next := time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC).Add(dailyMargin)
	e.chain.remaining = decimal.NewFromInt(500)
	first := e.request("300")
	e.wantStatus(first, contracts.WithdrawalStatusBroadcast)
	// 500 left in the vault, 300 of it taken by the payout that is not mined yet.
	second := e.request("300")
	e.wantQueued(second, entity.QueueDailyLimit, next)

	// Once mined it is already taken off what the vault reports.
	e.chain.mine(e.payout(first).TxHash, true)
	e.chain.remaining = decimal.NewFromInt(200)
	e.wantStatus(e.request("200"), contracts.WithdrawalStatusBroadcast)

	advance(next.Sub(queueStart))
	e.chain.mine(e.chain.lastHash(), true)
	e.svc.ProcessQueue(context.Background())
	e.wantQueued(second, entity.QueueDailyLimit, next.Add(24*time.Hour))
	e.chain.remaining = decimal.NewFromInt(500)
	advance(24 * time.Hour)
	e.svc.ProcessQueue(context.Background())
	e.wantStatus(second, contracts.WithdrawalStatusBroadcast)
}

// One rate-limited RPC call must not refund the queue.
func TestPG_SigningRPCErrorRefundsNobody(t *testing.T) {
	e := newEnv(t)
	advance := e.setClock(queueStart)
	e.fund(0)
	first, second := e.request("400"), e.request("300")
	e.fund(10_000)
	advance(queueRetry)
	e.chain.signErr = errors.New("get pending nonce: 429 Too Many Requests")
	e.svc.ProcessQueue(context.Background())
	for _, id := range []uuid.UUID{first, second} {
		e.wantQueued(id, entity.QueueVaultFunds, queueStart.Add(queueRetry))
		wantEvents(t, e.events(id), eventQueued, eventAlert)
	}

	e.chain.signErr = nil
	e.svc.ProcessQueue(context.Background())
	if want := []uuid.UUID{first, second}; !slices.Equal(e.chain.signedTo, want) {
		t.Fatalf("signed %v, want %v", e.chain.signedTo, want)
	}

	e.chain.signErr = errors.New("get pending nonce: 429 Too Many Requests")
	fresh := e.newRequest("")
	if err := e.svc.ProcessWithdrawalRequest(context.Background(), fresh); !errors.Is(err, contracts.ErrChainRead) {
		t.Fatalf("err = %v, want a retry", err)
	}
	wantEvents(t, e.events(fresh.WithdrawalID))
	e.chain.signErr = nil
	if err := e.svc.ProcessWithdrawalRequest(context.Background(), fresh); err != nil {
		t.Fatal(err)
	}
	e.wantStatus(fresh.WithdrawalID, contracts.WithdrawalStatusBroadcast)
}

func TestPG_ShutdownStopsTheQueueBetweenPayouts(t *testing.T) {
	e := newEnv(t)
	advance := e.setClock(queueStart)
	e.fund(0)
	first, second := e.request("400"), e.request("300")
	e.fund(10_000)
	advance(queueRetry)
	ctx, stop := context.WithCancel(context.Background())
	e.chain.onSign = stop
	e.svc.ProcessQueue(ctx)
	e.wantStatus(first, contracts.WithdrawalStatusBroadcast)
	e.wantStatus(second, entity.StatusQueued)
	if signs, broadcasts := e.chain.counts(); signs != 1 || broadcasts != 1 {
		t.Fatalf("signs=%d broadcasts=%d, want 1 and 1", signs, broadcasts)
	}
}

// A large payout that never fits must not take the small ones behind it down with it.
func TestPG_ExpiryOfTheOldestLetsTheNextOnesTry(t *testing.T) {
	for name, gap := range map[string]time.Duration{"queued a minute later": time.Minute, "queued together": 0} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			advance := e.setClock(queueStart)
			e.fund(300)
			big := e.request("400")
			advance(gap + time.Microsecond)
			small := e.request("50")
			for range int(queueTTL/queueRetry) - 1 {
				advance(queueRetry)
				if name == "queued together" {
					break // the server was down for the rest
				}
				e.svc.ProcessQueue(context.Background())
			}
			e.wantStatus(small, entity.StatusQueued)
			advance(queueStart.Add(queueTTL + time.Second).Sub(e.svc.now()))
			e.svc.ProcessQueue(context.Background())
			e.wantStatus(big, contracts.WithdrawalStatusFailed)
			e.wantStatus(small, contracts.WithdrawalStatusBroadcast)
		})
	}
}

func TestPG_SmallerPayoutsNeverOvertakeOneWaitingForFunds(t *testing.T) {
	e := newEnv(t)
	advance := e.setClock(queueStart)
	e.fund(300)
	big := e.request("400")
	advance(time.Minute)
	small := e.request("50") // the vault could pay it
	// It waits together with the older one.
	e.wantQueued(small, entity.QueueVaultFunds, queueStart.Add(queueRetry))

	advance(queueRetry - time.Minute)
	e.svc.ProcessQueue(context.Background())
	advance(time.Minute)
	e.svc.ProcessQueue(context.Background())
	if s, _ := e.chain.counts(); s != 0 {
		t.Fatalf("signed %v while the oldest payout was waiting", e.chain.signedTo)
	}

	e.fund(450)
	advance(queueRetry)
	third := e.request("10")
	e.svc.ProcessQueue(context.Background())
	if want := []uuid.UUID{big, small}; !slices.Equal(e.chain.signedTo, want) {
		t.Fatalf("signed %v, want %v", e.chain.signedTo, want)
	}
	// 450 funded, 450 signed but not mined: the balance still shows 450, and all of it is taken.
	e.wantStatus(third, entity.StatusQueued)
	e.chain.mine(e.payout(big).TxHash, true)
	e.chain.mine(e.payout(small).TxHash, true)
	e.fund(10)
	advance(queueRetry)
	e.svc.ProcessQueue(context.Background())
	e.wantStatus(third, contracts.WithdrawalStatusBroadcast)
}

func TestPG_PausedVaultQueuesUntilItOpens(t *testing.T) {
	e := newEnv(t)
	advance := e.setClock(queueStart)
	e.chain.paused = true
	id := e.request("400")
	e.wantQueued(id, entity.QueueVaultPaused, queueStart.Add(queueRetry))
	wantEvents(t, e.events(id), eventQueued, eventAlert)
	e.chain.paused = false
	advance(queueRetry)
	e.svc.ProcessQueue(context.Background())
	e.wantStatus(id, contracts.WithdrawalStatusBroadcast)
}

func TestPG_QueueExpiryRefundsOnlyUnsignedPayouts(t *testing.T) {
	e := newEnv(t)
	advance := e.setClock(queueStart)
	e.fund(400)
	signed := e.request("400")
	e.fund(0)
	waiting := e.request("300")
	advance(time.Hour)
	younger := e.request("200")

	advance(queueTTL - time.Hour - time.Second)
	e.svc.ProcessQueue(context.Background())
	e.wantStatus(waiting, entity.StatusQueued)

	advance(time.Second)
	e.chain.vaultErr = errors.New("rpc down") // a refund needs no chain: nothing was signed
	e.svc.ProcessQueue(context.Background())
	p := e.payout(waiting)
	if p.Status != contracts.WithdrawalStatusFailed || p.TxHash != "" || *p.FailureReason != reasonQueueExpired {
		t.Fatalf("payout = %+v", p)
	}
	wantEvents(t, e.events(waiting), eventQueued, eventAlert, "status:FAILED")
	e.wantStatus(signed, contracts.WithdrawalStatusBroadcast)
	e.wantStatus(younger, entity.StatusQueued)

	// Money that arrives later cannot pay a refunded withdrawal.
	e.chain.vaultErr = nil
	e.fund(10_000)
	advance(queueRetry)
	e.svc.ProcessQueue(context.Background())
	if want := []uuid.UUID{signed, younger}; !slices.Equal(e.chain.signedTo, want) {
		t.Fatalf("signed %v, want %v", e.chain.signedTo, want)
	}
}

func TestPG_UnreadableVaultKeepsTheQueueUntouched(t *testing.T) {
	e := newEnv(t)
	advance := e.setClock(queueStart)
	e.fund(0)
	id := e.request("400")
	advance(queueRetry)
	e.chain.vaultErr = errors.New("rpc down")
	e.svc.ProcessQueue(context.Background())
	e.wantQueued(id, entity.QueueVaultFunds, queueStart.Add(queueRetry))
	fresh := e.newRequest("")
	e.chain.vaultErr = nil
	e.fund(10_000)
	e.svc.ProcessQueue(context.Background())
	e.wantStatus(id, contracts.WithdrawalStatusBroadcast)

	e.chain.vaultErr = errors.New("rpc down")
	if err := e.svc.ProcessWithdrawalRequest(context.Background(), fresh); !errors.Is(err, contracts.ErrChainRead) {
		t.Fatalf("err = %v, want a retry", err)
	}
	if _, err := e.svc.repo.FindByID(context.Background(), fresh.WithdrawalID); !errors.Is(err, repository.ErrPayoutNotFound) {
		t.Fatalf("the claim must be rolled back, got %v", err)
	}
}

func TestPG_SanctionedWhileQueuedIsRefundedUnsigned(t *testing.T) {
	e := newEnv(t)
	advance := e.setClock(queueStart)
	e.fund(0)
	id := e.request("400")
	e.chain.sanctioned[common.HexToAddress(e.payout(id).ToAddress)] = true
	e.fund(10_000)
	advance(queueRetry)
	e.svc.ProcessQueue(context.Background())
	p := e.payout(id)
	if s, _ := e.chain.counts(); s != 0 || p.Status != contracts.WithdrawalStatusFailed || *p.FailureReason != reasonSanctioned {
		t.Fatalf("signs = %d, payout = %+v", s, p)
	}
	wantEvents(t, e.events(id), eventQueued, eventAlert, eventAlert, "status:FAILED")
}

// While a payout waits, only wallet-svc's record decides whether and what to pay.
func TestPG_QueuedPayoutFollowsTheRecordedWithdrawal(t *testing.T) {
	for name, tc := range map[string]struct {
		change string
		want   string
		events []string
	}{
		"already refunded": {`UPDATE withdrawals SET status = 'FAILED' WHERE id = $1`, contracts.WithdrawalStatusFailed, []string{eventAlert}},
		"changed address": {`UPDATE withdrawals SET wallet_address = '0x2222222222222222222222222222222222222222' WHERE id = $1`,
			contracts.WithdrawalStatusNeedsReview, []string{eventAlert, "status:NEEDS_REVIEW"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			advance := e.setClock(queueStart)
			e.fund(0)
			id := e.request("400")
			if _, err := e.pool.Exec(context.Background(), tc.change, id); err != nil {
				t.Fatal(err)
			}
			e.fund(10_000)
			advance(queueRetry)
			e.svc.ProcessQueue(context.Background())
			e.wantStatus(id, tc.want)
			if s, _ := e.chain.counts(); s != 0 {
				t.Fatalf("signs = %d", s)
			}
			wantEvents(t, e.events(id), append(tc.events, eventQueued, eventAlert)...)
		})
	}
}

// Decodes and compares the ledger the way vault-watchdog does before it decides to pause the vault.
func TestPG_LedgerMatchesTheWatchdog(t *testing.T) {
	e := newEnv(t)
	advance := e.setClock(queueStart)
	old := e.request("111")
	advance(48 * time.Hour)
	paid := e.request("400.25")
	failed := e.request("20")
	e.chain.mine(e.payout(failed).TxHash, false)
	advance(time.Minute)
	e.svc.CheckPendingConfirmations(context.Background())
	e.wantStatus(failed, contracts.WithdrawalStatusFailed)
	e.fund(0)
	queued := e.request("30")

	ledger, err := e.svc.Ledger(context.Background(), queueStart.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(ledger)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Payouts []struct {
			PayoutID string          `json:"payout_id"`
			Wallet   string          `json:"wallet"`
			Gross    decimal.Decimal `json:"gross"`
		} `json:"payouts"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	got := map[common.Hash]string{}
	for _, p := range body.Payouts {
		if !common.IsHexAddress(p.Wallet) || !strings.EqualFold(p.Wallet, "0x1111111111111111111111111111111111111111") {
			t.Fatalf("wallet %q", p.Wallet)
		}
		got[common.HexToHash(p.PayoutID)] = p.Gross.Shift(6).BigInt().String()
	}
	if len(got) != 2 || got[blockchain.PayoutID(paid)] != "400250000" || got[blockchain.PayoutID(failed)] != "20000000" {
		t.Fatalf("ledger = %s; must hold every signed payout in the window, not %s (too old) or %s (unsigned)", raw, old, queued)
	}

	empty, err := e.svc.Ledger(context.Background(), queueStart.Add(1000*time.Hour))
	if raw, _ := json.Marshal(empty); err != nil || string(raw) != `{"payouts":[]}` {
		t.Fatalf("empty ledger = %s %v", raw, err)
	}
}
