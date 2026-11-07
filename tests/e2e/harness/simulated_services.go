package harness

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
)

// RoundFloor6 rounds a decimal down to 6 decimal places.
func RoundFloor6(d decimal.Decimal) decimal.Decimal {
	f, _ := d.Float64()
	floored := math.Floor(f*1e6) / 1e6
	return decimal.NewFromFloat(floored)
}

// -------------------------------------------------------------------------
// Simulated Ledger (Wallet-SVC)
// -------------------------------------------------------------------------

type UserBalance struct {
	Available decimal.Decimal
	Frozen    decimal.Decimal
}

type WithdrawalState struct {
	ID            uuid.UUID
	TenantUserID  uuid.UUID
	Amount        decimal.Decimal
	Fee           decimal.Decimal
	ReceiveAmount decimal.Decimal
	Status        string
}

type SimulatedLedger struct {
	mu           sync.RWMutex
	balances     map[uuid.UUID]*UserBalance // key: tenant_user_id
	withdrawals  map[uuid.UUID]*WithdrawalState
	f0UserID     uuid.UUID
	agreements   map[uuid.UUID]decimal.Decimal // tenant_user_id -> R1 or R2 rate
	ticketUsers  map[string]*uuid.UUID
	accountUsers map[string]*uuid.UUID
}

func NewSimulatedLedger() *SimulatedLedger {
	return &SimulatedLedger{
		balances:     make(map[uuid.UUID]*UserBalance),
		withdrawals:  make(map[uuid.UUID]*WithdrawalState),
		agreements:   make(map[uuid.UUID]decimal.Decimal),
		ticketUsers:  make(map[string]*uuid.UUID),
		accountUsers: make(map[string]*uuid.UUID),
		f0UserID:     uuid.New(),
	}
}

func (l *SimulatedLedger) SetF0(id uuid.UUID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.f0UserID = id
}

func (l *SimulatedLedger) SetRate(userID uuid.UUID, rate decimal.Decimal) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.agreements[userID] = rate
}

func (l *SimulatedLedger) GetBalance(userID uuid.UUID) (available, frozen decimal.Decimal) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if b, ok := l.balances[userID]; ok {
		return b.Available, b.Frozen
	}
	return decimal.Zero, decimal.Zero
}

func (l *SimulatedLedger) CreditAvailable(userID uuid.UUID, amount decimal.Decimal) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.balances[userID]; !ok {
		l.balances[userID] = &UserBalance{}
	}
	l.balances[userID].Available = l.balances[userID].Available.Add(amount)
}

func (l *SimulatedLedger) RequestWithdrawal(ctx context.Context, bus messaging.Publisher, tenantID, tenantUserID uuid.UUID, amount decimal.Decimal, toAddress, recipientEmail string) (*WithdrawalState, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	b, ok := l.balances[tenantUserID]
	if !ok || b.Available.LessThan(amount) {
		return nil, errors.New("insufficient balance")
	}

	fee := decimal.NewFromFloat(0.20) // 0.20 USDT fee
	if amount.LessThanOrEqual(fee) {
		return nil, errors.New("amount must exceed fee")
	}
	receiveAmount := amount.Sub(fee)

	// Atomic balance lock: deduct available, increase frozen
	b.Available = b.Available.Sub(amount)
	b.Frozen = b.Frozen.Add(amount)

	withdrawalID := uuid.New()
	w := &WithdrawalState{
		ID:            withdrawalID,
		TenantUserID:  tenantUserID,
		Amount:        amount,
		Fee:           fee,
		ReceiveAmount: receiveAmount,
		Status:        contracts.WithdrawalStatusPending,
	}
	l.withdrawals[withdrawalID] = w

	// Write outbox and publish to Kafka TopicWithdrawalsRequested
	event := &contracts.WithdrawalRequestEvent{
		WithdrawalID:   withdrawalID,
		TenantID:       tenantID,
		TenantUserID:   tenantUserID,
		RecipientEmail: recipientEmail,
		ToAddress:      toAddress,
		Amount:         amount,
		Fee:            fee,
		ReceiveAmount:  receiveAmount,
		Network:        contracts.NetworkBEP20,
		IdempotencyKey: fmt.Sprintf("wd_%s", withdrawalID.String()),
	}
	payload, _ := json.Marshal(event)
	_ = bus.Publish(ctx, contracts.TopicWithdrawalsRequested, withdrawalID.String(), payload)

	return w, nil
}

func (l *SimulatedLedger) ProcessRebateEvent(ctx context.Context, bus messaging.Publisher, event *contracts.RebateEvent) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if event.Type == contracts.RebateEventTrade && event.Trade != nil {
		rebate := event.Trade.RebateAmount
		if event.Trade.TenantUserID == nil {
			// Unassigned trading account: 100% to F0
			if _, ok := l.balances[l.f0UserID]; !ok {
				l.balances[l.f0UserID] = &UserBalance{}
			}
			l.balances[l.f0UserID].Available = l.balances[l.f0UserID].Available.Add(rebate)
			return nil
		}

		uID := *event.Trade.TenantUserID
		l.ticketUsers[event.Trade.Ticket] = event.Trade.TenantUserID
		l.accountUsers[event.Trade.AccountNumber] = event.Trade.TenantUserID

		// Calculate 3-tier tree distribution
		// F1: R1 * Rebate (floored)
		r1Rate := l.agreements[uID]
		if r1Rate.IsZero() {
			r1Rate = decimal.NewFromFloat(0.40) // 40% default
		}
		f1Share := RoundFloor6(rebate.Mul(r1Rate))
		f0Share := rebate.Sub(f1Share) // Remainder to F0

		if _, ok := l.balances[uID]; !ok {
			l.balances[uID] = &UserBalance{}
		}
		l.balances[uID].Available = l.balances[uID].Available.Add(f1Share)

		if _, ok := l.balances[l.f0UserID]; !ok {
			l.balances[l.f0UserID] = &UserBalance{}
		}
		l.balances[l.f0UserID].Available = l.balances[l.f0UserID].Available.Add(f0Share)

		// Alert Notification-SVC
		notif := &contracts.NotificationEvent{
			ID:        uuid.New().String(),
			Channel:   contracts.ChannelEmail,
			Template:  contracts.TemplateAdminAlert,
			Recipient: "admin@zentrix.local",
			Data: map[string]interface{}{
				"ticket": event.Trade.Ticket,
				"amount": rebate.String(),
			},
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		}
		pl, _ := json.Marshal(notif)
		_ = bus.Publish(ctx, contracts.TopicNotificationEvents, notif.ID, pl)

	} else if event.Type == contracts.RebateEventClawback && event.Clawback != nil {
		clawbackAmount := event.Clawback.Amount

		// Reconcile in-flight Trade if Clawback arrived concurrently
		var targetUser *uuid.UUID
		for attempt := 0; attempt < 5; attempt++ {
			targetUser = l.ticketUsers[event.Clawback.OriginalTicket]
			if targetUser == nil {
				targetUser = l.accountUsers[event.Clawback.AccountNumber]
			}
			if targetUser != nil {
				break
			}
			l.mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			l.mu.Lock()
		}

		if targetUser == nil {
			if _, ok := l.balances[l.f0UserID]; !ok {
				l.balances[l.f0UserID] = &UserBalance{}
			}
			l.balances[l.f0UserID].Available = l.balances[l.f0UserID].Available.Sub(clawbackAmount)
			return nil
		}

		uID := *targetUser
		r1Rate := l.agreements[uID]
		if r1Rate.IsZero() {
			r1Rate = decimal.NewFromFloat(0.40)
		}
		f1Share := RoundFloor6(clawbackAmount.Mul(r1Rate))
		f0Share := clawbackAmount.Sub(f1Share)

		if _, ok := l.balances[uID]; !ok {
			l.balances[uID] = &UserBalance{}
		}
		// Clawback can make balance negative per spec
		l.balances[uID].Available = l.balances[uID].Available.Sub(f1Share)

		if _, ok := l.balances[l.f0UserID]; !ok {
			l.balances[l.f0UserID] = &UserBalance{}
		}
		l.balances[l.f0UserID].Available = l.balances[l.f0UserID].Available.Sub(f0Share)
	}

	return nil
}

func (l *SimulatedLedger) ProcessStatusUpdate(ctx context.Context, event *contracts.WithdrawalStatusUpdateEvent) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	w, ok := l.withdrawals[event.WithdrawalID]
	if !ok {
		return errors.New("withdrawal not found")
	}

	// Guard against redundant settlement
	if w.Status == contracts.WithdrawalStatusConfirmed || w.Status == contracts.WithdrawalStatusFailed {
		return nil
	}

	w.Status = event.Status
	b := l.balances[w.TenantUserID]
	if b == nil {
		return nil
	}

	if event.Status == contracts.WithdrawalStatusConfirmed {
		// Permanently clear frozen amount (already deducted from available)
		b.Frozen = b.Frozen.Sub(w.Amount)
	} else if event.Status == contracts.WithdrawalStatusFailed {
		// Refund frozen amount back to available balance
		b.Frozen = b.Frozen.Sub(w.Amount)
		b.Available = b.Available.Add(w.Amount)
	}

	return nil
}

// -------------------------------------------------------------------------
// Simulated Hot Wallet (Payout-SVC)
// -------------------------------------------------------------------------

type SimulatedHotWallet struct {
	signingMu       sync.Mutex
	nonce           int64
	processedKeys   map[string]string // key: idempotency_key -> tx_hash
	txMu            sync.RWMutex
	FailNextSigning bool
	TimeoutOnNext   bool
}

func NewSimulatedHotWallet() *SimulatedHotWallet {
	return &SimulatedHotWallet{
		processedKeys: make(map[string]string),
	}
}

func (hw *SimulatedHotWallet) ProcessWithdrawalRequest(ctx context.Context, bus messaging.Publisher, event *contracts.WithdrawalRequestEvent) error {
	// 1. Critical EVM Hot Wallet Nonce Signing Lock (eliminates double-spending and nonce collision)
	hw.signingMu.Lock()
	defer hw.signingMu.Unlock()

	// 2. Idempotency Check
	hw.txMu.RLock()
	_, alreadyProcessed := hw.processedKeys[event.IdempotencyKey]
	hw.txMu.RUnlock()
	if alreadyProcessed {
		// Drop duplicate broadcast
		return nil
	}

	// 3. Handle Failure or Timeout Test Scenarios
	if hw.FailNextSigning {
		hw.FailNextSigning = false
		failReason := "EVM transaction reverted: out of gas"
		statusEvent := &contracts.WithdrawalStatusUpdateEvent{
			WithdrawalID:  event.WithdrawalID,
			Status:        contracts.WithdrawalStatusFailed,
			FailureReason: &failReason,
			UpdatedAt:     time.Now().UTC(),
		}
		pl, _ := json.Marshal(statusEvent)
		_ = bus.Publish(ctx, contracts.TopicWithdrawalsStatusUpdated, event.WithdrawalID.String(), pl)
		return nil
	}

	if hw.TimeoutOnNext {
		hw.TimeoutOnNext = false
		// Edge Case 1: Timeout on broadcast -> Keep in BROADCAST status, do not broadcast again
		txHash := hw.generateTxHash()
		hw.txMu.Lock()
		hw.processedKeys[event.IdempotencyKey] = txHash
		hw.txMu.Unlock()

		statusEvent := &contracts.WithdrawalStatusUpdateEvent{
			WithdrawalID: event.WithdrawalID,
			Status:       contracts.WithdrawalStatusBroadcast,
			TxHash:       &txHash,
			UpdatedAt:    time.Now().UTC(),
		}
		pl, _ := json.Marshal(statusEvent)
		_ = bus.Publish(ctx, contracts.TopicWithdrawalsStatusUpdated, event.WithdrawalID.String(), pl)
		return nil
	}

	// 4. Successful Signing & Broadcast
	hw.nonce++
	txHash := hw.generateTxHash()
	hw.txMu.Lock()
	hw.processedKeys[event.IdempotencyKey] = txHash
	hw.txMu.Unlock()

	// Publish BROADCAST
	broadcastEvent := &contracts.WithdrawalStatusUpdateEvent{
		WithdrawalID: event.WithdrawalID,
		Status:       contracts.WithdrawalStatusBroadcast,
		TxHash:       &txHash,
		UpdatedAt:    time.Now().UTC(),
	}
	bPl, _ := json.Marshal(broadcastEvent)
	_ = bus.Publish(ctx, contracts.TopicWithdrawalsStatusUpdated, event.WithdrawalID.String(), bPl)

	// Simulate 15 block confirmation
	blockNumber := int64(34892100) + hw.nonce
	confirmedEvent := &contracts.WithdrawalStatusUpdateEvent{
		WithdrawalID: event.WithdrawalID,
		Status:       contracts.WithdrawalStatusConfirmed,
		TxHash:       &txHash,
		BlockNumber:  &blockNumber,
		UpdatedAt:    time.Now().UTC(),
	}
	cPl, _ := json.Marshal(confirmedEvent)
	_ = bus.Publish(ctx, contracts.TopicWithdrawalsStatusUpdated, event.WithdrawalID.String(), cPl)

	// Publish Payout Receipt to Notification-SVC
	receipt := &contracts.NotificationEvent{
		ID:        fmt.Sprintf("notif_rcpt_%s", event.WithdrawalID.String()),
		Channel:   contracts.ChannelEmail,
		Template:  contracts.TemplatePayoutReceipt,
		Recipient: event.RecipientEmail,
		Data: map[string]interface{}{
			"withdrawal_id":  event.WithdrawalID.String(),
			"amount":         event.Amount.String(),
			"receive_amount": event.ReceiveAmount.String(),
			"tx_hash":        txHash,
		},
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	rPl, _ := json.Marshal(receipt)
	_ = bus.Publish(ctx, contracts.TopicNotificationEvents, receipt.ID, rPl)

	return nil
}

func (hw *SimulatedHotWallet) generateTxHash() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "0x" + hex.EncodeToString(b)
}

// -------------------------------------------------------------------------
// Simulated Notification Receiver (Notification-SVC)
// -------------------------------------------------------------------------

type SimulatedNotificationReceiver struct {
	mu        sync.RWMutex
	delivered map[string]*contracts.NotificationEvent // key: notification ID (deduplicated)
	count     int
}

func NewSimulatedNotificationReceiver() *SimulatedNotificationReceiver {
	return &SimulatedNotificationReceiver{
		delivered: make(map[string]*contracts.NotificationEvent),
	}
}

func (n *SimulatedNotificationReceiver) ProcessNotification(ctx context.Context, event *contracts.NotificationEvent) error {
	n.mu.Lock()
	defer n.mu.Unlock()

	// Idempotency check: duplicate event IDs dropped
	if _, exists := n.delivered[event.ID]; exists {
		return nil
	}

	n.delivered[event.ID] = event
	n.count++
	return nil
}

func (n *SimulatedNotificationReceiver) GetDeliveredCount() int {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.count
}

func (n *SimulatedNotificationReceiver) GetNotification(id string) *contracts.NotificationEvent {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.delivered[id]
}
