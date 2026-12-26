//go:build pgintegration

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/entity"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// untraced counts the events of a withdrawal and those that lost its request ID.
func (e *env) untraced(id uuid.UUID, requestID string) (total, lost int) {
	e.t.Helper()
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*), count(*) FILTER (WHERE request_id IS DISTINCT FROM $2) FROM outbox_messages WHERE key = $1`,
		id.String(), requestID).Scan(&total, &lost); err != nil {
		e.t.Fatal(err)
	}
	return total, lost
}

func TestPG_RequestIDFollowsThePayoutIntoThePoller(t *testing.T) {
	e := newEnv(t)
	core, logs := observer.New(zap.InfoLevel)
	e.svc.logger = logger.NewZapLogger(zap.New(core))
	req := e.newRequest("u@x.io")
	if err := e.svc.ProcessWithdrawalRequest(logger.ContextWithRequestID(context.Background(), "req-a"), req); err != nil {
		t.Fatal(err)
	}
	// Without a request of its own, a payout must not pick up the ID of the one polled before it.
	other := e.broadcast("u@x.io")
	e.ageBroadcast(req.WithdrawalID, 2*time.Minute)

	e.chain.receiptErr = errors.New("node down")
	e.svc.CheckPendingConfirmations(context.Background())
	failed := logs.FilterMessage("get payout receipt failed").All()
	if len(failed) != 2 || failed[0].ContextMap()["request_id"] != "req-a" || failed[1].ContextMap()["request_id"] != nil {
		t.Fatalf("poller log lines = %v", failed)
	}

	e.chain.receiptErr = nil
	p := e.payout(req.WithdrawalID)
	e.chain.mine(p.TxHash, true)
	e.ageBroadcast(req.WithdrawalID, 2*time.Minute)
	e.svc.CheckPendingConfirmations(context.Background())
	wantEvents(t, e.events(req.WithdrawalID), "status:BROADCAST", "status:CONFIRMED", "notif:"+string(contracts.TemplatePayoutReceipt))
	if total, lost := e.untraced(req.WithdrawalID, "req-a"); total != 3 || lost != 0 {
		t.Fatalf("%d of %d events lost the request ID", lost, total)
	}
	if total, tagged := e.untraced(other.WithdrawalID, ""); total != 1 || tagged != 1 {
		t.Fatalf("events of the other payout: total=%d", total)
	}
	if got := e.payout(other.WithdrawalID).RequestID; got != "" {
		t.Fatalf("other payout has request ID %q", got)
	}
}

func TestPG_RequestIDSurvivesTheQueue(t *testing.T) {
	e := newEnv(t)
	e.chain.available = decimal.Zero
	req := e.newRequest("")
	if err := e.svc.ProcessWithdrawalRequest(logger.ContextWithRequestID(context.Background(), "req-q"), req); err != nil {
		t.Fatal(err)
	}
	if p := e.payout(req.WithdrawalID); p.Status != entity.StatusQueued {
		t.Fatalf("status = %s, want QUEUED", p.Status)
	}
	e.chain.available = decimal.NewFromInt(1000)
	if _, err := e.pool.Exec(context.Background(), `UPDATE payout_transactions SET next_attempt_at = now() - interval '1 minute' WHERE withdrawal_id = $1`, req.WithdrawalID); err != nil {
		t.Fatal(err)
	}
	e.svc.ProcessQueue(context.Background())
	if p := e.payout(req.WithdrawalID); p.Status != contracts.WithdrawalStatusBroadcast {
		t.Fatalf("status = %s, want BROADCAST", p.Status)
	}
	if total, lost := e.untraced(req.WithdrawalID, "req-q"); total < 2 || lost != 0 {
		t.Fatalf("%d of %d events lost the request ID", lost, total)
	}
}
