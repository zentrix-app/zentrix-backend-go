//go:build pgintegration

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/repository"
	"go.uber.org/zap"
)

// Run against a DB migrated with migrations/*.up.sql:
// PAYOUT_PG_TEST_DSN=postgres://... go test -tags pgintegration ./internal/service/

type fakeChain struct {
	mu           sync.Mutex
	prefix       string
	hang         map[string]bool
	receiptCalls int
	signs        int
	broadcasts   int
	signErr      error
	broadcastErr error
	receipts     map[string]blockchain.Receipt
	vault        blockchain.Vault // the one configured now
	vaultPaid    map[uuid.UUID]blockchain.Vault
	receiptErr   error
	vaultErr     error
	vaultAsOf    time.Time // zero means now
	paused       bool
	available    decimal.Decimal
	remaining    decimal.Decimal // of the vault's daily limit
	onSign       func()
	sanctioned   map[common.Address]bool
	signedTo     []uuid.UUID
}

func (c *fakeChain) VaultPaused(context.Context) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.paused, c.vaultErr
}

func (c *fakeChain) VaultAvailable(context.Context) (decimal.Decimal, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.available, c.vaultErr
}

func (c *fakeChain) VaultDailyRemaining(context.Context) (decimal.Decimal, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.remaining, c.vaultErr
}

func (c *fakeChain) IsSanctioned(_ context.Context, a common.Address) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sanctioned[a], nil
}

func (c *fakeChain) SignTransfer(context.Context, string, decimal.Decimal) (*blockchain.SignedTx, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.signErr != nil {
		return nil, c.signErr
	}
	c.signs++
	return &blockchain.SignedTx{Hash: fmt.Sprintf("0x%s%056x", c.prefix, c.signs)}, nil
}

func (c *fakeChain) SignPayout(ctx context.Context, req blockchain.PayoutRequest) (*blockchain.SignedTx, error) {
	tx, err := c.SignTransfer(ctx, req.ToAddress, req.NetAmount)
	if tx != nil {
		tx.Vault = c.Vault()
		c.mu.Lock()
		c.signedTo = append(c.signedTo, req.WithdrawalID)
		c.mu.Unlock()
		if c.onSign != nil {
			c.onSign()
		}
	}
	return tx, err
}

func (c *fakeChain) Vault() blockchain.Vault { return c.vault }

func (c *fakeChain) Broadcast(context.Context, *blockchain.SignedTx) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.broadcasts++
	return c.broadcastErr
}

func (c *fakeChain) GetReceipt(ctx context.Context, hash string) (blockchain.Receipt, error) {
	c.mu.Lock()
	c.receiptCalls++
	hang := c.hang[hash]
	r := c.receipts[hash]
	c.mu.Unlock()
	if hang {
		<-ctx.Done()
		return blockchain.Receipt{}, ctx.Err()
	}
	return r, c.receiptErr
}

func (c *fakeChain) VaultPaid(_ context.Context, vault blockchain.Vault, id uuid.UUID, _ int64) (bool, time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	by, paid := c.vaultPaid[id]
	paid = paid && by == vault
	if c.vaultAsOf.IsZero() {
		return paid, time.Now(), c.vaultErr
	}
	return paid, c.vaultAsOf, c.vaultErr
}

func (c *fakeChain) GetHotWalletBalance(context.Context) (decimal.Decimal, decimal.Decimal, error) {
	return decimal.Zero, decimal.Zero, nil
}

// lastHash is the hash of the newest signature.
func (c *fakeChain) lastHash() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return fmt.Sprintf("0x%s%056x", c.prefix, c.signs)
}

func (c *fakeChain) counts() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.signs, c.broadcasts
}

func (c *fakeChain) mine(hash string, success bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.receipts[hash] = blockchain.Receipt{Found: true, Success: success, BlockNumber: 100, CurrentBlock: 200}
}

type env struct {
	t     *testing.T
	pool  *pgxpool.Pool
	chain *fakeChain
	svc   *payoutService
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dsn := os.Getenv("PAYOUT_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("PAYOUT_PG_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var dbName string
	if err := pool.QueryRow(context.Background(), `SELECT current_database()`).Scan(&dbName); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dbName, "test") {
		t.Fatalf("refusing to wipe payout rows in %q: use a database whose name contains \"test\"", dbName)
	}
	// The poller scans every row, so start each test from an empty payout state.
	for _, q := range []string{
		`DELETE FROM payout_transactions`,
		`DELETE FROM outbox_messages WHERE service IN ('` + contracts.ServicePayout + `', '` + NotificationOutboxService + `')`,
	} {
		if _, err := pool.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	chain := &fakeChain{prefix: uuid.NewString()[:8], hang: map[string]bool{}, receipts: map[string]blockchain.Receipt{}, vault: testVault, vaultPaid: map[uuid.UUID]blockchain.Vault{},
		available: decimal.NewFromInt(1_000_000), remaining: decimal.NewFromInt(1_000_000), sanctioned: map[common.Address]bool{}}
	svc := NewPayoutService(repository.NewPayoutRepository(pool), database.NewOutboxRepository(pool), chain,
		Topics{Status: "status", Notification: "notif"}, 15, 2*time.Hour, logger.NewZapLogger(zap.NewNop())).(*payoutService)
	return &env{t: t, pool: pool, chain: chain, svc: svc}
}

// newRequest seeds the PENDING withdrawal wallet-svc records first and returns the matching request.
func (e *env) newRequest(email string) *entity.WithdrawalRequestEvent {
	e.t.Helper()
	req := &entity.WithdrawalRequestEvent{
		WithdrawalID:   uuid.Must(uuid.NewV7()), // in creation order, which settles ties in the queue
		TenantID:       uuid.New(),
		TenantUserID:   uuid.New(),
		RecipientEmail: email,
		ToAddress:      "0x1111111111111111111111111111111111111111",
		Amount:         decimal.RequireFromString("400"),
		Fee:            decimal.RequireFromString("0.2"),
		ReceiveAmount:  decimal.RequireFromString("399.8"),
		Network:        contracts.NetworkBEP20,
	}
	exec := func(sql string, args ...any) {
		e.t.Helper()
		if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
			e.t.Fatal(err)
		}
	}
	id := req.TenantUserID
	exec(`INSERT INTO tenants (id, code, name) VALUES ($1::uuid, $1::uuid::text, 'pg')`, req.TenantID)
	exec(`WITH u AS (INSERT INTO users (email) VALUES ($1::uuid::text || '@pg.test') RETURNING id)
		INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role) SELECT $1::uuid, $2, id, $1::uuid::text, 'F2' FROM u`, id, req.TenantID)
	exec(`INSERT INTO wallet_accounts (id, tenant_id, tenant_user_id, currency) VALUES ($1, $2, $1, 'USD')`, id, req.TenantID)
	exec(`INSERT INTO user_wallets (id, tenant_id, tenant_user_id, wallet_address, status) VALUES ($1, $2, $1, $3, 'ACTIVE')`, id, req.TenantID, req.ToAddress)
	exec(`INSERT INTO withdrawals (id, tenant_id, tenant_user_id, wallet_account_id, user_wallet_id, amount, fee, receive_amount, wallet_address, idempotency_key)
		VALUES ($1::uuid, $2, $3, $3, $3, $4, $5, $6, $7, $1::uuid::text)`, req.WithdrawalID, req.TenantID, id, req.Amount, req.Fee, req.ReceiveAmount, req.ToAddress)
	return req
}

func (e *env) payout(id uuid.UUID) *entity.TrackedPayout {
	e.t.Helper()
	p, err := e.svc.repo.FindByID(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

// events returns the outbox topics/statuses written for a withdrawal, sorted.
func (e *env) events(id uuid.UUID) []string {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(),
		`SELECT topic, payload FROM outbox_messages WHERE service = ANY($1) AND key = $2`,
		[]string{contracts.ServicePayout, NotificationOutboxService}, id.String())
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var topic string
		var payload []byte
		if err := rows.Scan(&topic, &payload); err != nil {
			e.t.Fatal(err)
		}
		var ev struct {
			Status   string `json:"status"`
			Template string `json:"template"`
		}
		_ = json.Unmarshal(payload, &ev)
		out = append(out, topic+":"+ev.Status+ev.Template)
	}
	sort.Strings(out)
	return out
}

func (e *env) ageBroadcast(id uuid.UUID, age time.Duration) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE payout_transactions SET broadcast_at = now() - $2::interval, expires_at = expires_at - $2::interval, updated_at = now() - interval '1 minute' WHERE withdrawal_id = $1`,
		id, fmt.Sprintf("%d seconds", int(age.Seconds()))); err != nil {
		e.t.Fatal(err)
	}
}

func wantEvents(t *testing.T, got []string, want ...string) {
	t.Helper()
	sort.Strings(want)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

func TestPG_RedeliveryNeverSignsTwice(t *testing.T) {
	e := newEnv(t)
	req := e.newRequest("u@x.io")
	for i := 0; i < 3; i++ {
		if err := e.svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	if s, b := e.chain.counts(); s != 1 || b != 1 {
		t.Fatalf("signs=%d broadcasts=%d", s, b)
	}
	if p := e.payout(req.WithdrawalID); p.Status != contracts.WithdrawalStatusBroadcast || p.TxHash == "" {
		t.Fatalf("payout = %+v", p)
	}
	wantEvents(t, e.events(req.WithdrawalID), "status:BROADCAST")
}

// failLock fails the post-broadcast write once, like a DB blip after the money left.
type failLock struct {
	repository.PayoutRepository
	once sync.Once
}

func (r *failLock) Lock(ctx context.Context, id uuid.UUID) (*entity.TrackedPayout, error) {
	var err error
	r.once.Do(func() { err = errors.New("connection reset") })
	if err != nil {
		return nil, err
	}
	return r.PayoutRepository.Lock(ctx, id)
}

func TestPG_LostWriteAfterBroadcastIsTrackedNotResent(t *testing.T) {
	e := newEnv(t)
	e.svc.repo = &failLock{PayoutRepository: e.svc.repo}
	req := e.newRequest("u@x.io")

	if err := e.svc.ProcessWithdrawalRequest(context.Background(), req); err == nil {
		t.Fatal("want error so subscriber retries")
	}
	if err := e.svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if s, b := e.chain.counts(); s != 1 || b != 1 {
		t.Fatalf("redelivery signed again: signs=%d broadcasts=%d", s, b)
	}
	if p := e.payout(req.WithdrawalID); p.Status != contracts.WithdrawalStatusBroadcast {
		t.Fatalf("status = %s", p.Status)
	}
	wantEvents(t, e.events(req.WithdrawalID), "status:BROADCAST")
}

func TestPG_ConcurrentDeliveriesSendOnce(t *testing.T) {
	e := newEnv(t)
	req := e.newRequest("u@x.io")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := e.svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if s, b := e.chain.counts(); s != 1 || b != 1 {
		t.Fatalf("signs=%d broadcasts=%d", s, b)
	}
	wantEvents(t, e.events(req.WithdrawalID), "status:BROADCAST")
}

func TestPG_FailureBeforeSubmissionRefundsWithoutRetry(t *testing.T) {
	t.Run("can never be signed", func(t *testing.T) {
		e := newEnv(t)
		e.chain.signErr = fmt.Errorf("%w: bad split", blockchain.ErrUnpayable)
		req := e.newRequest("u@x.io")
		if err := e.svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
			t.Fatalf("FAILED was published, so the message must not be retried: %v", err)
		}
		e.chain.signErr = nil
		_ = e.svc.ProcessWithdrawalRequest(context.Background(), req)
		if s, b := e.chain.counts(); s != 0 || b != 0 {
			t.Fatalf("paid after refund: signs=%d broadcasts=%d", s, b)
		}
		wantEvents(t, e.events(req.WithdrawalID), "status:FAILED")
	})

	t.Run("rejected by network", func(t *testing.T) {
		e := newEnv(t)
		e.chain.broadcastErr = errors.New("execution reverted")
		req := e.newRequest("")
		if err := e.svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		e.svc.CheckPendingConfirmations(context.Background())
		if p := e.payout(req.WithdrawalID); p.Status != contracts.WithdrawalStatusBroadcast || p.TxHash == "" || p.ExpiresAt == nil {
			t.Fatalf("a signed transfer must stay tracked: %+v", p)
		}
		// Another node relayed the very transaction the first one refused.
		e.chain.mine(e.payout(req.WithdrawalID).TxHash, true)
		e.svc.CheckPendingConfirmations(context.Background())
		wantEvents(t, e.events(req.WithdrawalID), "status:BROADCAST", "status:CONFIRMED")
	})
}

func TestPG_MissingReceiptRefundsOnlyOnceTheVaultProvesIt(t *testing.T) {
	for name, tc := range map[string]struct {
		age    time.Duration
		change func(e *env, id uuid.UUID)
		want   string
	}{
		"expired and unpaid":         {90 * time.Minute, func(*env, uuid.UUID) {}, contracts.WithdrawalStatusFailed},
		"deadline not reached":       {30 * time.Minute, func(*env, uuid.UUID) {}, contracts.WithdrawalStatusBroadcast},
		"final block before expiry":  {90 * time.Minute, func(e *env, _ uuid.UUID) { e.chain.vaultAsOf = time.Now().Add(-time.Hour) }, contracts.WithdrawalStatusBroadcast},
		"vault unreadable":           {90 * time.Minute, func(e *env, _ uuid.UUID) { e.chain.vaultErr = errors.New("rpc down") }, contracts.WithdrawalStatusBroadcast},
		"vault unreadable for long":  {3 * time.Hour, func(e *env, _ uuid.UUID) { e.chain.vaultErr = errors.New("rpc down") }, contracts.WithdrawalStatusNeedsReview},
		"paid, receipt pruned":       {90 * time.Minute, func(e *env, id uuid.UUID) { e.chain.vaultPaid[id] = testVault }, contracts.WithdrawalStatusBroadcast},
		"paid, receipt still pruned": {3 * time.Hour, func(e *env, id uuid.UUID) { e.chain.vaultPaid[id] = testVault }, contracts.WithdrawalStatusNeedsReview},
		"receipt unreadable":         {90 * time.Minute, func(e *env, _ uuid.UUID) { e.chain.receiptErr = errors.New("rpc down") }, contracts.WithdrawalStatusBroadcast},
		"receipt long unreadable":    {3 * time.Hour, func(e *env, _ uuid.UUID) { e.chain.receiptErr = errors.New("rpc down") }, contracts.WithdrawalStatusNeedsReview},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			p := e.broadcast("")
			e.ageBroadcast(p.WithdrawalID, tc.age)
			tc.change(e, p.WithdrawalID)
			e.svc.CheckPendingConfirmations(context.Background())
			if got := e.payout(p.WithdrawalID).Status; got != tc.want {
				t.Fatalf("status = %s, want %s", got, tc.want)
			}
		})
	}
}

// The configured vault may change while payouts of the previous one are unresolved.
func TestPG_VaultChangeNeverRefundsAPaidPayout(t *testing.T) {
	ctx := context.Background()
	expect := func(e *env, id uuid.UUID, status, code string, overridable bool) {
		e.t.Helper()
		if got := e.payout(id).Status; got != status {
			e.t.Fatalf("status = %s, want %s", got, status)
		}
		if check, err := e.svc.CheckRefund(ctx, id); err != nil || check.Code != code || check.Overridable != overridable {
			e.t.Fatalf("refund check = %+v %v, want %q", check, err, code)
		}
	}
	forget := func(e *env, id uuid.UUID) {
		e.t.Helper()
		if _, err := e.pool.Exec(ctx, `UPDATE payout_transactions SET vault_address = NULL, chain_id = NULL, expires_at = NULL WHERE withdrawal_id = $1`, id); err != nil {
			e.t.Fatal(err)
		}
	}

	t.Run("paid by the previous vault, receipt pruned", func(t *testing.T) {
		e := newEnv(t)
		p := e.broadcast("")
		if p.VaultAddress != testVault.Address.Hex() || p.ChainID != testVault.ChainID {
			t.Fatalf("vault not recorded with the hash: %+v", p)
		}
		e.chain.vaultPaid[p.WithdrawalID] = testVault
		e.chain.vault = otherVault
		for _, rerr := range []error{errors.New("rpc down"), nil} {
			e.chain.receiptErr = rerr
			e.ageBroadcast(p.WithdrawalID, 90*time.Minute)
			e.svc.CheckPendingConfirmations(ctx)
			expect(e, p.WithdrawalID, contracts.WithdrawalStatusBroadcast, contracts.ChainTransferCanLand, false)
		}
		e.ageBroadcast(p.WithdrawalID, 2*time.Hour)
		e.svc.CheckPendingConfirmations(ctx)
		expect(e, p.WithdrawalID, contracts.WithdrawalStatusNeedsReview, contracts.ChainTransferPaid, false)
	})
	t.Run("unpaid by the previous vault", func(t *testing.T) {
		e := newEnv(t)
		p := e.broadcast("")
		e.chain.vault = otherVault
		e.ageBroadcast(p.WithdrawalID, 90*time.Minute)
		e.svc.CheckPendingConfirmations(ctx)
		expect(e, p.WithdrawalID, contracts.WithdrawalStatusFailed, "", false)
	})
	t.Run("another chain", func(t *testing.T) {
		e := newEnv(t)
		p := e.broadcast("")
		e.chain.vault = blockchain.Vault{ChainID: 56, Address: testVault.Address}
		e.ageBroadcast(p.WithdrawalID, time.Minute)
		e.svc.CheckPendingConfirmations(ctx)
		expect(e, p.WithdrawalID, contracts.WithdrawalStatusNeedsReview, contracts.ChainTransferCanLand, false)
		e.ageBroadcast(p.WithdrawalID, 90*time.Minute)
		expect(e, p.WithdrawalID, contracts.WithdrawalStatusNeedsReview, contracts.ChainVaultUnverifiable, true)
	})
	t.Run("signed before the vault was recorded", func(t *testing.T) {
		e := newEnv(t)
		mined, lost, reverted := e.broadcast(""), e.broadcast(""), e.broadcast("")
		e.chain.mine(mined.TxHash, true)
		e.chain.mine(reverted.TxHash, false)
		for _, p := range []*entity.TrackedPayout{mined, lost, reverted} {
			forget(e, p.WithdrawalID)
			e.ageBroadcast(p.WithdrawalID, 3*time.Hour)
		}
		e.svc.CheckPendingConfirmations(ctx)
		expect(e, mined.WithdrawalID, contracts.WithdrawalStatusConfirmed, contracts.ChainTransferPaid, false)
		expect(e, reverted.WithdrawalID, contracts.WithdrawalStatusNeedsReview, contracts.ChainVaultUnverifiable, true)
		// The timeout may have been longer when it was signed, so only the longest deadline ever used settles it.
		expect(e, lost.WithdrawalID, contracts.WithdrawalStatusNeedsReview, contracts.ChainTransferCanLand, false)
		e.ageBroadcast(lost.WithdrawalID, 7*24*time.Hour+time.Minute)
		expect(e, lost.WithdrawalID, contracts.WithdrawalStatusNeedsReview, contracts.ChainVaultUnverifiable, true)
	})
}

func TestPG_UnknownBroadcastOutcomeIsNeverRefunded(t *testing.T) {
	e := newEnv(t)
	e.chain.broadcastErr = errors.New("rpc timeout")
	req := e.newRequest("u@x.io")
	if err := e.svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if p := e.payout(req.WithdrawalID); p.Status != contracts.WithdrawalStatusBroadcast {
		t.Fatalf("status = %s, want BROADCAST", p.Status)
	}
	wantEvents(t, e.events(req.WithdrawalID), "status:BROADCAST")
}

func (e *env) broadcast(email string) *entity.TrackedPayout {
	e.t.Helper()
	req := e.newRequest(email)
	if err := e.svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
		e.t.Fatal(err)
	}
	return e.payout(req.WithdrawalID)
}

func TestPG_ReceiptIsCheckedBeforeTimeout(t *testing.T) {
	e := newEnv(t)
	p := e.broadcast("u@x.io")
	e.chain.mine(p.TxHash, true)
	e.ageBroadcast(p.WithdrawalID, 3*time.Hour)

	e.svc.CheckPendingConfirmations(context.Background())

	got := e.payout(p.WithdrawalID)
	if got.Status != contracts.WithdrawalStatusConfirmed || got.ConfirmedBlock == nil || *got.ConfirmedBlock != 100 {
		t.Fatalf("mined tx after the timeout must confirm: %+v", got)
	}
	wantEvents(t, e.events(p.WithdrawalID), "notif:PAYOUT_RECEIPT", "status:BROADCAST", "status:CONFIRMED")

	var data map[string]any
	if err := e.pool.QueryRow(context.Background(),
		`SELECT convert_from(payload, 'UTF8')::jsonb->'data' FROM outbox_messages WHERE key = $1 AND topic = 'notif'`, p.WithdrawalID.String()).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if data["amount"] != "400.000000" || data["fee"] != "0.200000" || data["receive_amount"] != "399.800000" {
		t.Fatalf("receipt data = %v", data)
	}
}

func TestPG_TimeoutAndRevert(t *testing.T) {
	e := newEnv(t)
	stuck := e.broadcast("u@x.io")
	e.ageBroadcast(stuck.WithdrawalID, 3*time.Hour)
	reverted := e.broadcast("")
	e.chain.mine(reverted.TxHash, false)
	pending := e.broadcast("u@x.io")

	e.svc.CheckPendingConfirmations(context.Background())

	if s := e.payout(stuck.WithdrawalID).Status; s != contracts.WithdrawalStatusFailed {
		t.Fatalf("stuck = %s", s)
	}
	wantEvents(t, e.events(stuck.WithdrawalID), "status:BROADCAST", "status:FAILED")

	if s := e.payout(reverted.WithdrawalID).Status; s != contracts.WithdrawalStatusFailed {
		t.Fatalf("reverted = %s", s)
	}
	wantEvents(t, e.events(reverted.WithdrawalID), "status:BROADCAST", "status:FAILED")

	if s := e.payout(pending.WithdrawalID).Status; s != contracts.WithdrawalStatusBroadcast {
		t.Fatalf("pending = %s", s)
	}
}

func TestPG_ConcurrentPollersConfirmOnce(t *testing.T) {
	e := newEnv(t)
	p := e.broadcast("u@x.io")
	e.chain.mine(p.TxHash, true)
	e.ageBroadcast(p.WithdrawalID, time.Minute)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); e.svc.CheckPendingConfirmations(context.Background()) }()
	}
	wg.Wait()
	wantEvents(t, e.events(p.WithdrawalID), "notif:PAYOUT_RECEIPT", "status:BROADCAST", "status:CONFIRMED")
}

func TestPG_NoEmailNoReceipt(t *testing.T) {
	e := newEnv(t)
	p := e.broadcast("")
	e.chain.mine(p.TxHash, true)
	e.ageBroadcast(p.WithdrawalID, time.Minute)
	e.svc.CheckPendingConfirmations(context.Background())
	wantEvents(t, e.events(p.WithdrawalID), "status:BROADCAST", "status:CONFIRMED")
}

// failLockAlways keeps the post-broadcast write failing, so the message ends in the DLQ.
type failLockAlways struct{ repository.PayoutRepository }

func (r failLockAlways) Lock(context.Context, uuid.UUID) (*entity.TrackedPayout, error) {
	return nil, errors.New("db down")
}

func TestPG_PollerRecoversStaleSigning(t *testing.T) {
	e := newEnv(t)
	realRepo := e.svc.repo
	e.svc.repo = failLockAlways{realRepo}
	stale, fresh := e.newRequest("u@x.io"), e.newRequest("u@x.io")
	for _, req := range []*entity.WithdrawalRequestEvent{stale, fresh} {
		if err := e.svc.ProcessWithdrawalRequest(context.Background(), req); err == nil {
			t.Fatal("want error")
		}
	}
	e.svc.repo = realRepo
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE payout_transactions SET updated_at = now() - interval '10 minutes' WHERE withdrawal_id = $1`, stale.WithdrawalID); err != nil {
		t.Fatal(err)
	}

	e.svc.CheckPendingConfirmations(context.Background())

	if p := e.payout(stale.WithdrawalID); p.Status != contracts.WithdrawalStatusBroadcast {
		t.Fatalf("stale SIGNING not recovered: %s", p.Status)
	}
	wantEvents(t, e.events(stale.WithdrawalID), "status:BROADCAST")
	if p := e.payout(fresh.WithdrawalID); p.Status != entity.StatusSigning {
		t.Fatalf("in-flight SIGNING taken over: %s", p.Status)
	}
	if s, b := e.chain.counts(); s != 2 || b != 2 {
		t.Fatalf("signs=%d broadcasts=%d", s, b)
	}
}

func TestPG_HangingReceiptDoesNotStallOthers(t *testing.T) {
	e := newEnv(t)
	e.svc.receiptTimeout = 50 * time.Millisecond
	stuck := e.broadcast("u@x.io")
	e.chain.hang[stuck.TxHash] = true
	e.ageBroadcast(stuck.WithdrawalID, time.Minute)
	mined := e.broadcast("u@x.io")
	e.chain.mine(mined.TxHash, true)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	e.svc.CheckPendingConfirmations(ctx)

	if s := e.payout(mined.WithdrawalID).Status; s != contracts.WithdrawalStatusConfirmed {
		t.Fatalf("payout behind a hanging receipt = %s", s)
	}
	if s := e.payout(stuck.WithdrawalID).Status; s != contracts.WithdrawalStatusBroadcast {
		t.Fatalf("hanging payout = %s", s)
	}
}

func TestPG_ClockStepBackDoesNotSpin(t *testing.T) {
	e := newEnv(t)
	p := e.broadcast("u@x.io")
	e.ageBroadcast(p.WithdrawalID, time.Minute)
	base := time.Now().UTC()
	var mu sync.Mutex
	step := 0
	e.svc.now = func() time.Time { // every call is earlier than the previous one
		mu.Lock()
		defer mu.Unlock()
		step++
		return base.Add(-time.Duration(step) * time.Second)
	}
	e.svc.CheckPendingConfirmations(context.Background())
	if c := e.chain.receiptCalls; c != 1 {
		t.Fatalf("receipt calls = %d, want 1", c)
	}
}

func TestPG_NotificationsUseSeparateOutbox(t *testing.T) {
	e := newEnv(t)
	p := e.broadcast("trader@example.com")
	e.chain.mine(p.TxHash, true)
	e.ageBroadcast(p.WithdrawalID, time.Minute)
	e.svc.CheckPendingConfirmations(context.Background())
	var notif int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM outbox_messages WHERE service = $1 AND key = $2`, NotificationOutboxService, p.WithdrawalID.String()).Scan(&notif); err != nil {
		t.Fatal(err)
	}
	if notif != 1 {
		t.Fatalf("notification rows in own outbox = %d, want 1", notif)
	}
}

func TestPG_SignerLockSerializesReplicas(t *testing.T) {
	e := newEnv(t)
	// Two repositories stand in for two replicas: only the advisory lock is shared.
	replicas := []repository.PayoutRepository{repository.NewPayoutRepository(e.pool), repository.NewPayoutRepository(e.pool)}
	var mu sync.Mutex
	inside, maxInside := 0, 0
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(r repository.PayoutRepository) {
			defer wg.Done()
			err := r.WithSignerLock(context.Background(), func(context.Context) error {
				mu.Lock()
				inside++
				if inside > maxInside {
					maxInside = inside
				}
				mu.Unlock()
				time.Sleep(10 * time.Millisecond)
				mu.Lock()
				inside--
				mu.Unlock()
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}(replicas[i%2])
	}
	wg.Wait()
	if maxInside != 1 {
		t.Fatalf("max concurrent signers = %d, want 1", maxInside)
	}
}

func TestPG_DailyLimitCountsSignedPayouts(t *testing.T) {
	e := newEnv(t)
	e.svc.limits = func() Limits { return Limits{MaxPerPayout: decimal.NewFromInt(1000), Daily: decimal.NewFromInt(1000)} }
	first := e.broadcast("")  // 400
	second := e.broadcast("") // 800 total
	if first.Status != contracts.WithdrawalStatusBroadcast || second.Status != contracts.WithdrawalStatusBroadcast {
		t.Fatalf("statuses = %s, %s", first.Status, second.Status)
	}
	third := e.newRequest("")
	if err := e.svc.ProcessWithdrawalRequest(context.Background(), third); err != nil {
		t.Fatal(err)
	}
	p := e.payout(third.WithdrawalID)
	if p.Status != entity.StatusQueued || *p.QueueReason != entity.QueueDailyLimit {
		t.Fatalf("third payout = %+v, want QUEUED for the daily limit", p)
	}
	if signs, _ := e.chain.counts(); signs != 2 {
		t.Fatalf("signed %d txs, want 2", signs)
	}
}

// A forged or stale request must never move money that wallet-svc did not hold.
func TestPG_RequestMustMatchTheRecordedWithdrawal(t *testing.T) {
	e := newEnv(t)
	for name, forge := range map[string]func(r *entity.WithdrawalRequestEvent){
		"amount": func(r *entity.WithdrawalRequestEvent) {
			r.Amount, r.ReceiveAmount = decimal.NewFromInt(900), decimal.RequireFromString("899.8")
		},
		"address": func(r *entity.WithdrawalRequestEvent) { r.ToAddress = "0x2222222222222222222222222222222222222222" },
		"tenant":  func(r *entity.WithdrawalRequestEvent) { r.TenantID = uuid.New() },
		"member":  func(r *entity.WithdrawalRequestEvent) { r.TenantUserID = uuid.New() },
	} {
		req := e.newRequest("")
		tenant, address := req.TenantID, req.ToAddress
		forge(req)
		if err := e.svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
			t.Fatal(name, err)
		}
		p := e.payout(req.WithdrawalID)
		if p.Status != contracts.WithdrawalStatusNeedsReview || p.TxHash != "" || p.TenantID != tenant || p.ToAddress != address {
			t.Fatalf("%s: payout = %+v", name, p)
		}
		wantEvents(t, e.events(req.WithdrawalID), "status:NEEDS_REVIEW", "notif:"+string(contracts.TemplateAdminAlert))
		if check, err := e.svc.CheckRefund(context.Background(), req.WithdrawalID); check.Code != "" || err != nil {
			t.Fatalf("%s: nothing was signed, so a refund is safe: %+v %v", name, check, err)
		}
	}
	for _, status := range []string{"PENDING_APPROVAL", "FAILED", "CONFIRMED", ""} {
		req := e.newRequest("")
		if status == "" {
			req.WithdrawalID = uuid.New()
		} else if _, err := e.pool.Exec(context.Background(), `UPDATE withdrawals SET status = $2 WHERE id = $1`, req.WithdrawalID, status); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.ProcessWithdrawalRequest(context.Background(), req); err != nil {
			t.Fatal(status, err)
		}
		if _, err := e.svc.repo.FindByID(context.Background(), req.WithdrawalID); !errors.Is(err, repository.ErrPayoutNotFound) {
			t.Fatalf("%q: claim must be rolled back, got %v", status, err)
		}
		wantEvents(t, e.events(req.WithdrawalID), "notif:"+string(contracts.TemplateAdminAlert))
	}
	if s, b := e.chain.counts(); s != 0 || b != 0 {
		t.Fatalf("signs=%d broadcasts=%d, want none", s, b)
	}
}
