package contracts

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func validTrade() *RebateEvent {
	return &RebateEvent{
		SchemaVersion: CurrentSchemaVersion,
		Type:          RebateEventTrade,
		TenantID:      uuid.New(),
		Trade: &TradeClosed{
			TradingAccountID: uuid.New(), AccountNumber: "51234567", Ticket: "88812345", Symbol: "XAUUSD",
			Lots: decimal.RequireFromString("125"), CloseTime: time.Now().UTC(),
			RebateAmount: decimal.RequireFromString("1000"), RebateCurrency: CurrencyUSD,
		},
	}
}

func TestRoundTripKeepsEveryField(t *testing.T) {
	in := validTrade()
	raw, _ := json.Marshal(in)
	// Field names are part of the contract.
	for _, name := range []string{`"tenant_id"`, `"trading_account_id"`, `"ticket"`, `"close_time"`, `"rebate_amount":"1000"`} {
		if !strings.Contains(string(raw), name) {
			t.Errorf("payload missing %s: %s", name, raw)
		}
	}
	var out RebateEvent
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.TenantID != in.TenantID || out.Trade.Ticket != "88812345" || !out.Trade.RebateAmount.Equal(in.Trade.RebateAmount) {
		t.Fatalf("lost data: %+v", out.Trade)
	}
	if err := out.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidate(t *testing.T) {
	var nilEvent *RebateEvent
	if !errors.Is(nilEvent.Validate(), ErrNilRebateEvent) {
		t.Fatalf("expected ErrNilRebateEvent, got %v", nilEvent.Validate())
	}

	cases := map[string]func(e *RebateEvent){
		"wrong version":          func(e *RebateEvent) { e.SchemaVersion = 2 },
		"no tenant":              func(e *RebateEvent) { e.TenantID = uuid.Nil },
		"missing close_time":     func(e *RebateEvent) { e.Trade.CloseTime = time.Time{} },
		"negative rebate":        func(e *RebateEvent) { e.Trade.RebateAmount = decimal.RequireFromString("-1") },
		"bad currency":           func(e *RebateEvent) { e.Trade.RebateCurrency = "EUR" },
		"zero lots":              func(e *RebateEvent) { e.Trade.Lots = decimal.Zero },
		"both payloads":          func(e *RebateEvent) { e.Clawback = &RebateClawback{} },
		"clawback without trade": func(e *RebateEvent) { e.Type = RebateEventClawback },
	}
	for name, mutate := range cases {
		e := validTrade()
		mutate(e)
		if err := e.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	cb := &RebateEvent{SchemaVersion: 1, Type: RebateEventClawback, TenantID: uuid.New(), Clawback: &RebateClawback{
		ClawbackID: "CB-1", OriginalTicket: "88812345", AccountNumber: "51234567", Amount: decimal.RequireFromString("200"), Currency: CurrencyUSD,
	}}
	if err := cb.Validate(); err != nil {
		t.Fatal(err)
	}
	cb.Clawback.OriginalTicket = ""
	if cb.Validate() == nil {
		t.Error("clawback without original_ticket accepted")
	}
	cb.Clawback.OriginalTicket = "88812345"
	cb.Clawback.AccountNumber = ""
	if cb.Validate() == nil {
		t.Error("clawback without account_number accepted")
	}
}

func TestPartitionKeyGroupsTradeAndItsClawback(t *testing.T) {
	trade := validTrade()
	cb := &RebateEvent{TenantID: trade.TenantID, Clawback: &RebateClawback{AccountNumber: trade.Trade.AccountNumber}}
	if trade.PartitionKey() != cb.PartitionKey() {
		t.Fatal("trade and clawback of one account must share a partition key")
	}

	var nilEvent *RebateEvent
	if key := nilEvent.PartitionKey(); key != "" {
		t.Fatalf("expected empty key for nil event, got %q", key)
	}
}
