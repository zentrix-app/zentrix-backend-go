package brokerv1

import (
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

func TestWebhookEnvelopeValidate(t *testing.T) {
	var nilEnv *WebhookEnvelope
	if err := nilEnv.Validate(); err == nil || !strings.Contains(err.Error(), "nil") {
		t.Fatalf("expected nil envelope error, got: %v", err)
	}

	valid := &WebhookEnvelope{
		SchemaVersion: SchemaVersion,
		Events:        []WebhookEvent{{EventID: "e1"}},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid envelope, got: %v", err)
	}

	invalidVersion := &WebhookEnvelope{
		SchemaVersion: "9.9",
		Events:        []WebhookEvent{{EventID: "e1"}},
	}
	if err := invalidVersion.Validate(); err == nil || !strings.Contains(err.Error(), "unsupported schema_version") {
		t.Fatalf("expected unsupported schema version error, got: %v", err)
	}

	emptyEvents := &WebhookEnvelope{
		SchemaVersion: SchemaVersion,
		Events:        []WebhookEvent{},
	}
	if err := emptyEvents.Validate(); err == nil || !strings.Contains(err.Error(), "1..1000") {
		t.Fatalf("expected events count error, got: %v", err)
	}

	tooManyEvents := &WebhookEnvelope{
		SchemaVersion: SchemaVersion,
		Events:        make([]WebhookEvent, MaxWebhookEvents+1),
	}
	if err := tooManyEvents.Validate(); err == nil || !strings.Contains(err.Error(), "1..1000") {
		t.Fatalf("expected events count error for >1000 events, got: %v", err)
	}
}

func TestClientUpsertValidate(t *testing.T) {
	valid := ClientUpsert{ClientID: "client-1", IsPartner: true, PartnerCode: "P-100"}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid client, got: %v", err)
	}

	invalid := ClientUpsert{ClientID: "   "}
	if err := invalid.Validate(); err == nil {
		t.Fatal("expected error for empty client_id")
	}
}

func TestAccountUpsertValidate(t *testing.T) {
	now := time.Now().UTC()
	tests := []struct {
		name    string
		acc     AccountUpsert
		wantErr string
	}{
		{
			name: "valid standard MT5",
			acc: AccountUpsert{
				ClientID: "c1", AccountNumber: "acc1", Platform: PlatformMT5,
				AccountType: AccountTypeStandard, Currency: contracts.CurrencyUSD,
				Status: AccountStatusActive, OpenedAt: &now,
			},
		},
		{
			name: "valid cent MT4",
			acc: AccountUpsert{
				ClientID: "c1", AccountNumber: "acc2", Platform: PlatformMT4,
				AccountType: AccountTypeCent, Currency: contracts.CurrencyUSC,
				Status: AccountStatusArchived,
			},
		},
		{
			name: "missing client_id",
			acc: AccountUpsert{
				AccountNumber: "acc1", Platform: PlatformMT5,
				AccountType: AccountTypeStandard, Currency: contracts.CurrencyUSD, Status: AccountStatusActive,
			},
			wantErr: "client_id is required",
		},
		{
			name: "missing account_number",
			acc: AccountUpsert{
				ClientID: "c1", Platform: PlatformMT5,
				AccountType: AccountTypeStandard, Currency: contracts.CurrencyUSD, Status: AccountStatusActive,
			},
			wantErr: "account_number is required",
		},
		{
			name: "invalid platform",
			acc: AccountUpsert{
				ClientID: "c1", AccountNumber: "acc1", Platform: "cTrader",
				AccountType: AccountTypeStandard, Currency: contracts.CurrencyUSD, Status: AccountStatusActive,
			},
			wantErr: "platform must be MT4 or MT5",
		},
		{
			name: "invalid status",
			acc: AccountUpsert{
				ClientID: "c1", AccountNumber: "acc1", Platform: PlatformMT4,
				AccountType: AccountTypeStandard, Currency: contracts.CurrencyUSD, Status: "SUSPENDED",
			},
			wantErr: "status must be ACTIVE or ARCHIVED",
		},
		{
			name: "mismatched currency for standard",
			acc: AccountUpsert{
				ClientID: "c1", AccountNumber: "acc1", Platform: PlatformMT5,
				AccountType: AccountTypeStandard, Currency: contracts.CurrencyUSC, Status: AccountStatusActive,
			},
			wantErr: "currency must be USD for STANDARD and USC for CENT",
		},
		{
			name: "mismatched currency for cent",
			acc: AccountUpsert{
				ClientID: "c1", AccountNumber: "acc1", Platform: PlatformMT5,
				AccountType: AccountTypeCent, Currency: contracts.CurrencyUSD, Status: AccountStatusActive,
			},
			wantErr: "currency must be USD for STANDARD and USC for CENT",
		},
		{
			name: "unknown account type",
			acc: AccountUpsert{
				ClientID: "c1", AccountNumber: "acc1", Platform: PlatformMT5,
				AccountType: "VIP", Currency: contracts.CurrencyUSD, Status: AccountStatusActive,
			},
			wantErr: "account_type must be STANDARD or CENT",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.acc.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
			}
		})
	}
}

func TestClientUpsertTier(t *testing.T) {
	now := time.Now()
	at := func(d time.Duration) *time.Time { v := now.Add(d); return &v }
	for name, tc := range map[string]struct {
		c  ClientUpsert
		ok bool
	}{
		"no tier":                  {ClientUpsert{}, true},
		"F0":                       {ClientUpsert{Tier: TierF0, TierSince: at(-time.Hour)}, true},
		"F0 with parent":           {ClientUpsert{Tier: TierF0, ParentClientID: "p"}, false},
		"F1":                       {ClientUpsert{Tier: TierF1, ParentClientID: "p"}, true},
		"F1 without parent":        {ClientUpsert{Tier: TierF1}, false},
		"F2":                       {ClientUpsert{Tier: TierF2, ParentClientID: "p"}, true},
		"F2 without agent":         {ClientUpsert{Tier: TierF2}, true},
		"blank parent":             {ClientUpsert{Tier: TierF2, ParentClientID: " "}, false},
		"own parent":               {ClientUpsert{Tier: TierF2, ParentClientID: "c"}, false},
		"unknown tier":             {ClientUpsert{Tier: "F3"}, false},
		"parent without tier":      {ClientUpsert{ParentClientID: "p"}, false},
		"since without tier":       {ClientUpsert{TierSince: at(0)}, false},
		"clock slightly ahead":     {ClientUpsert{Tier: TierF2, TierSince: at(4 * time.Minute)}, true},
		"future":                   {ClientUpsert{Tier: TierF2, TierSince: at(6 * time.Minute)}, false},
		"zero date":                {ClientUpsert{Tier: TierF2, TierSince: &time.Time{}}, false},
		"longest name, characters": {ClientUpsert{Name: strings.Repeat("é", 200)}, true},
		"name too long":            {ClientUpsert{Name: strings.Repeat("x", 201)}, false},
		"parent too long":          {ClientUpsert{Tier: TierF2, ParentClientID: strings.Repeat("x", 101)}, false},
	} {
		tc.c.ClientID = "c"
		if err := tc.c.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTradeLineValidate(t *testing.T) {
	now := time.Now().UTC()
	valid := TradeLine{
		Ticket: "1001", AccountNumber: "acc1", Symbol: "EURUSD",
		Lots: decimal.RequireFromString("1.50"), CloseTime: now,
		RebateAmount: decimal.RequireFromString("15.500000"), RebateCurrency: contracts.CurrencyUSD,
	}

	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid trade line, got: %v", err)
	}

	cases := []struct {
		name    string
		mutate  func(*TradeLine)
		wantErr string
	}{
		{"missing ticket", func(t *TradeLine) { t.Ticket = "" }, "ticket is required"},
		{"missing account_number", func(t *TradeLine) { t.AccountNumber = " " }, "account_number is required"},
		{"missing symbol", func(t *TradeLine) { t.Symbol = "" }, "symbol is required"},
		{"zero lots", func(t *TradeLine) { t.Lots = decimal.Zero }, "lots must be positive"},
		{"negative lots", func(t *TradeLine) { t.Lots = decimal.RequireFromString("-0.01") }, "lots must be positive"},
		{"lots too many decimals", func(t *TradeLine) { t.Lots = decimal.RequireFromString("1.005") }, "at most 2 decimals"},
		{"zero close time", func(t *TradeLine) { t.CloseTime = time.Time{} }, "close_time is required"},
		{"negative rebate", func(t *TradeLine) { t.RebateAmount = decimal.RequireFromString("-0.01") }, "rebate_amount must not be negative"},
		{"rebate too many decimals", func(t *TradeLine) { t.RebateAmount = decimal.RequireFromString("1.1234567") }, "more than 6 decimals"},
		{"unsupported currency", func(t *TradeLine) { t.RebateCurrency = "EUR" }, "rebate_currency must be USD or USC"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			copy := valid
			tc.mutate(&copy)
			err := copy.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got: %v", tc.wantErr, err)
			}
		})
	}
}

func TestClawbackLineValidateAndID(t *testing.T) {
	valid := ClawbackLine{
		ClawbackID: "CB-001", OriginalTicket: "1001", AccountNumber: "acc1",
		Amount: decimal.RequireFromString("5.000000"), Currency: contracts.CurrencyUSD,
		Reason: "SCALPING",
	}

	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid clawback line, got: %v", err)
	}
	if id := valid.ID("2026-10-22"); id != "CB-001" {
		t.Fatalf("expected explicit ID, got %s", id)
	}

	validNoID := valid
	validNoID.ClawbackID = ""
	if id := validNoID.ID("2026-10-22"); id != "CB-2026-10-22-1001" {
		t.Fatalf("expected generated ID CB-2026-10-22-1001, got %s", id)
	}

	cases := []struct {
		name    string
		mutate  func(*ClawbackLine)
		wantErr string
	}{
		{"missing ticket", func(c *ClawbackLine) { c.OriginalTicket = "" }, "original_ticket is required"},
		{"missing account_number", func(c *ClawbackLine) { c.AccountNumber = " " }, "account_number is required"},
		{"zero amount", func(c *ClawbackLine) { c.Amount = decimal.Zero }, "amount must be positive"},
		{"negative amount", func(c *ClawbackLine) { c.Amount = decimal.RequireFromString("-1") }, "amount must be positive"},
		{"amount too many decimals", func(c *ClawbackLine) { c.Amount = decimal.RequireFromString("1.1234567") }, "more than 6 decimals"},
		{"bad currency", func(c *ClawbackLine) { c.Currency = "GBP" }, "currency must be USD or USC"},
		{"invalid reason", func(c *ClawbackLine) { c.Reason = "INVALID" }, "reason must be SCALPING, FRAUD, CHARGEBACK or OTHER"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			copy := valid
			tc.mutate(&copy)
			err := copy.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got: %v", tc.wantErr, err)
			}
		})
	}
}

func TestAccountTypeFor(t *testing.T) {
	if got := AccountTypeFor(contracts.CurrencyUSC); got != AccountTypeCent {
		t.Fatalf("expected %s for USC, got %s", AccountTypeCent, got)
	}
	if got := AccountTypeFor(contracts.CurrencyUSD); got != AccountTypeStandard {
		t.Fatalf("expected %s for USD, got %s", AccountTypeStandard, got)
	}
}

func TestToUsd(t *testing.T) {
	val := decimal.RequireFromString("250")
	if got := ToUsd(val, contracts.CurrencyUSD); !got.Equal(val) {
		t.Fatalf("USD should be unchanged, got %s", got)
	}

	uscVal := decimal.RequireFromString("250")
	expected := decimal.RequireFromString("2.5")
	if got := ToUsd(uscVal, contracts.CurrencyUSC); !got.Equal(expected) {
		t.Fatalf("USC 250 should be 2.5 USD, got %s", got)
	}
}

func TestStatementValidateHeader(t *testing.T) {
	now := time.Now().UTC()
	validStatement := func() *Statement {
		return &Statement{
			SchemaVersion: SchemaVersion,
			StatementDate: "2026-10-22",
			Clients:       []ClientUpsert{{ClientID: "c1"}},
			Accounts: []AccountUpsert{{
				ClientID: "c1", AccountNumber: "acc1", Platform: PlatformMT5,
				AccountType: AccountTypeStandard, Currency: contracts.CurrencyUSD, Status: AccountStatusActive,
			}},
			Trades: []TradeLine{
				{
					Ticket: "T1", AccountNumber: "acc1", Symbol: "EURUSD",
					Lots: decimal.RequireFromString("1"), CloseTime: now,
					RebateAmount: decimal.RequireFromString("100"), RebateCurrency: contracts.CurrencyUSD,
				},
				{
					Ticket: "T2", AccountNumber: "acc2", Symbol: "GBPUSD",
					Lots: decimal.RequireFromString("1"), CloseTime: now,
					RebateAmount: decimal.RequireFromString("500"), RebateCurrency: contracts.CurrencyUSC, // 5 USD
				},
			},
			Clawbacks: []ClawbackLine{
				{
					ClawbackID: "CB1", OriginalTicket: "T0", AccountNumber: "acc1",
					Amount: decimal.RequireFromString("20"), Currency: contracts.CurrencyUSD,
					Reason: "SCALPING",
				},
			},
			Totals: StatementTotals{
				TradeCount:       2,
				ClawbackCount:    1,
				RebateTotalUsd:   decimal.RequireFromString("105"), // 100 + 5
				ClawbackTotalUsd: decimal.RequireFromString("20"),
			},
		}
	}

	t.Run("valid statement", func(t *testing.T) {
		st := validStatement()
		if err := st.ValidateHeader(); err != nil {
			t.Fatalf("expected valid header, got: %v", err)
		}
	})

	t.Run("unsupported schema version", func(t *testing.T) {
		st := validStatement()
		st.SchemaVersion = "2.0"
		if err := st.ValidateHeader(); err == nil || !strings.Contains(err.Error(), "unsupported schema_version") {
			t.Fatalf("expected schema version error, got: %v", err)
		}
	})

	t.Run("invalid date", func(t *testing.T) {
		st := validStatement()
		st.StatementDate = "22-10-2026"
		if err := st.ValidateHeader(); err == nil || !strings.Contains(err.Error(), "YYYY-MM-DD") {
			t.Fatalf("expected date format error, got: %v", err)
		}
	})

	t.Run("trade count mismatch", func(t *testing.T) {
		st := validStatement()
		st.Totals.TradeCount = 3
		if err := st.ValidateHeader(); err == nil || !strings.Contains(err.Error(), "totals.trade_count") {
			t.Fatalf("expected trade count mismatch error, got: %v", err)
		}
	})

	t.Run("clawback count mismatch", func(t *testing.T) {
		st := validStatement()
		st.Totals.ClawbackCount = 0
		if err := st.ValidateHeader(); err == nil || !strings.Contains(err.Error(), "totals.clawback_count") {
			t.Fatalf("expected clawback count mismatch error, got: %v", err)
		}
	})

	t.Run("rebate total mismatch", func(t *testing.T) {
		st := validStatement()
		st.Totals.RebateTotalUsd = decimal.RequireFromString("999")
		if err := st.ValidateHeader(); err == nil || !strings.Contains(err.Error(), "totals.rebate_total_usd") {
			t.Fatalf("expected rebate total mismatch error, got: %v", err)
		}
	})

	t.Run("clawback total mismatch", func(t *testing.T) {
		st := validStatement()
		st.Totals.ClawbackTotalUsd = decimal.RequireFromString("999")
		if err := st.ValidateHeader(); err == nil || !strings.Contains(err.Error(), "totals.clawback_total_usd") {
			t.Fatalf("expected clawback total mismatch error, got: %v", err)
		}
	})

	t.Run("6-decimal rounding tolerance for cent accounts", func(t *testing.T) {
		st := validStatement()
		// Trade in USC with 6 decimals: 1.234567 USC
		// Divided by 100 in ToUsd: 0.01234567 USD (8 decimals)
		// Total reported by broker rounded to 6 decimals: 100 + 0.012346 = 100.012346
		st.Trades[1].RebateAmount = decimal.RequireFromString("1.234567")
		st.Totals.RebateTotalUsd = decimal.RequireFromString("100.012346")
		if err := st.ValidateHeader(); err != nil {
			t.Fatalf("expected rounding tolerance to accept 6-decimal rounded total, got: %v", err)
		}
	})

	t.Run("nil statement", func(t *testing.T) {
		var nilSt *Statement
		if err := nilSt.ValidateHeader(); err == nil || !strings.Contains(err.Error(), "nil") {
			t.Fatalf("expected nil error, got: %v", err)
		}
	})
}
