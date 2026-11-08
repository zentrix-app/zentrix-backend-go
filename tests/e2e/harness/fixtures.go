package harness

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts/brokerv1"
)

// NewTradeRebateEvent creates a test RebateEvent with a closed trade conforming to contracts.TradeClosed.
func NewTradeRebateEvent(tenantID uuid.UUID, tenantUserID *uuid.UUID, ticket int64, account string, lots, rebate float64) *contracts.RebateEvent {
	return &contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion,
		Type:          contracts.RebateEventTrade,
		TenantID:      tenantID,
		Trade: &contracts.TradeClosed{
			TenantUserID:     tenantUserID,
			TradingAccountID: uuid.New(),
			AccountNumber:    account,
			Ticket:           fmt.Sprintf("%d", ticket),
			Symbol:           "EURUSD",
			Lots:             decimal.NewFromFloat(lots),
			CloseTime:        time.Now().UTC(),
			RebateAmount:     decimal.NewFromFloat(rebate),
			RebateCurrency:   contracts.CurrencyUSD,
		},
	}
}

// NewClawbackRebateEvent creates a test RebateEvent with a clawback reversal conforming to contracts.RebateClawback.
func NewClawbackRebateEvent(tenantID uuid.UUID, ticket int64, account string, amount float64, reason string) *contracts.RebateEvent {
	return &contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion,
		Type:          contracts.RebateEventClawback,
		TenantID:      tenantID,
		Clawback: &contracts.RebateClawback{
			ClawbackID:     fmt.Sprintf("claw_%d", ticket),
			OriginalTicket: fmt.Sprintf("%d", ticket),
			AccountNumber:  account,
			Amount:         decimal.NewFromFloat(amount),
			Currency:       contracts.CurrencyUSD,
			Reason:         reason,
			StatementDate:  time.Now().UTC().Format("2006-01-02"),
		},
	}
}

// NewWebhookEnvelope creates a signed broker webhook payload.
func NewWebhookEnvelope(secret []byte, events []brokerv1.WebhookEvent) (body []byte, ts string, sig string, err error) {
	env := brokerv1.WebhookEnvelope{
		SchemaVersion: brokerv1.SchemaVersion,
		Events:        events,
	}
	body, err = json.Marshal(env)
	if err != nil {
		return nil, "", "", err
	}
	ts, sig = brokerv1.SignNow(secret, body, time.Now().UTC())
	return body, ts, sig, nil
}
