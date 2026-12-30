package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// Edge cases of the commission split (user-spec 4.1-4.5) and its clawback.

func agreementAt(rate string) *entity.CommissionAgreement {
	if rate == "" {
		return nil
	}
	return &entity.CommissionAgreement{ID: uuid.New(), Rate: decimal.RequireFromString(rate)}
}

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func (f *affiliateFixture) setRates(r1, r2 string) {
	f.svc.agreementRepo = &memAgreements{r1: agreementAt(r1), r2: agreementAt(r2)}
}

func (f *affiliateFixture) comms() *memComms { return f.svc.commRepo.(*memComms) }

func (f *affiliateFixture) amount(tu *entity.TenantUser) decimal.Decimal {
	if w := f.wallets.ByTenantUser(tu.ID); w != nil {
		return w.HeldBalance
	}
	return decimal.Zero
}

func (f *affiliateFixture) tradeAmount(trader *entity.TenantUser, ticket string, closeTime time.Time, amount, currency string) error {
	f.own(&trader.ID)
	_, _, err := f.svc.ProcessTrade(context.Background(), IngestTradeCommand{
		TenantID: exnessID, TenantUserID: &trader.ID, TradingAccountID: f.accountID,
		ExternalTransactionID: ticket, Symbol: "XAUUSD", Lots: dec("2"),
		CloseTime: closeTime, RebateAmount: dec(amount), RebateCurrency: currency,
	})
	return err
}

// assertBalances checks F0 / F1 / F2 held balances: nothing is paid out before the broker pays.
func (f *affiliateFixture) assertBalances(t *testing.T, stage string, f0, f1, f2 string) {
	t.Helper()
	got := []decimal.Decimal{f.amount(f.minh), f.amount(f.lan), f.amount(f.hung)}
	for i, want := range []string{f0, f1, f2} {
		if !got[i].Equal(dec(want)) {
			t.Fatalf("%s: balances F0/F1/F2 = %s / %s / %s, want %s / %s / %s", stage, got[0], got[1], got[2], f0, f1, f2)
		}
	}
}

// assertNoZeroSlices checks that no commission row moves zero money.
func (f *affiliateFixture) assertNoZeroSlices(t *testing.T) {
	t.Helper()
	for _, c := range f.comms().rows {
		if c.CommissionAmount.IsZero() {
			t.Fatalf("zero-amount %s commission row written: %+v", c.Role, c)
		}
	}
}

func TestCommissionSplitAndClawbackEdgeRates(t *testing.T) {
	// P = 1000, recall = 200. "" = no agreement in force at close time (treated as 0%).
	cases := []struct {
		name      string
		selfTrade bool // F1 trades for themselves (4.2)
		r1, r2    string
		split     [3]string // F0, F1, F2 after the trade
		afterClaw [3]string // after recalling 200
	}{
		{"spec example 70/40", false, "70", "40", [3]string{"300", "420", "280"}, [3]string{"240", "336", "224"}},
		{"R1=100 R2=40", false, "100", "40", [3]string{"0", "600", "400"}, [3]string{"0", "480", "320"}},
		{"R1=100 R2=100", false, "100", "100", [3]string{"0", "0", "1000"}, [3]string{"0", "0", "800"}},
		{"R1=100 R2=0", false, "100", "0", [3]string{"0", "1000", "0"}, [3]string{"0", "800", "0"}},
		{"R1=0 R2=40", false, "0", "40", [3]string{"1000", "0", "0"}, [3]string{"800", "0", "0"}},
		{"R1=70 R2=0", false, "70", "0", [3]string{"300", "700", "0"}, [3]string{"240", "560", "0"}},
		{"R1=70 R2=100", false, "70", "100", [3]string{"300", "0", "700"}, [3]string{"240", "0", "560"}},
		{"R1=33.25 R2=40", false, "33.25", "40", [3]string{"667.5", "199.5", "133"}, [3]string{"534", "159.6", "106.4"}},
		{"no R1 agreement", false, "", "40", [3]string{"1000", "0", "0"}, [3]string{"800", "0", "0"}},
		{"no R2 agreement", false, "70", "", [3]string{"300", "700", "0"}, [3]string{"240", "560", "0"}},
		{"no agreements", false, "", "", [3]string{"1000", "0", "0"}, [3]string{"800", "0", "0"}},
		{"F1 self-trade R1=70", true, "70", "40", [3]string{"300", "700", "0"}, [3]string{"240", "560", "0"}},
		{"F1 self-trade R1=100", true, "100", "40", [3]string{"0", "1000", "0"}, [3]string{"0", "800", "0"}},
		{"F1 self-trade R1=0", true, "0", "40", [3]string{"1000", "0", "0"}, [3]string{"800", "0", "0"}},
		{"F1 self-trade no R1", true, "", "", [3]string{"1000", "0", "0"}, [3]string{"800", "0", "0"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newAffiliateFixture()
			f.setRates(tc.r1, tc.r2)
			trader := f.hung
			if tc.selfTrade {
				trader = f.lan
			}
			if err := f.trade(trader, "T-1", oct10); err != nil {
				t.Fatalf("trade: %v", err)
			}
			f.assertBalances(t, "split", tc.split[0], tc.split[1], tc.split[2])

			if err := f.clawback("CB-1", "T-1", "200"); err != nil {
				t.Fatalf("clawback: %v", err)
			}
			f.assertBalances(t, "after clawback", tc.afterClaw[0], tc.afterClaw[1], tc.afterClaw[2])

			if err := f.clawback("CB-2", "T-1", "800"); err != nil {
				t.Fatalf("recalling the rest: %v", err)
			}
			f.assertBalances(t, "fully recalled", "0", "0", "0")
			f.assertNoZeroSlices(t)
		})
	}
}

func TestF0SelfTradeKeepsAllAndClawsBackFromF0(t *testing.T) {
	f := newAffiliateFixture()
	if err := f.trade(f.minh, "T-1", oct10); err != nil {
		t.Fatal(err)
	}
	f.assertBalances(t, "split", "1000", "0", "0")
	if err := f.clawback("CB-1", "T-1", "200"); err != nil {
		t.Fatal(err)
	}
	f.assertBalances(t, "after clawback", "800", "0", "0")
}

func TestRoundingExampleMatchesSpec(t *testing.T) {
	// Section 4.4: P = 0.123457, R1 = 70%, R2 = 33%.
	f := newAffiliateFixture()
	f.setRates("70", "33")
	if err := f.tradeAmount(f.hung, "T-1", oct10, "0.123457", "USD"); err != nil {
		t.Fatal(err)
	}
	f.assertBalances(t, "split", "0.037038", "0.057901", "0.028518")

	// Recalling the whole rebate reverses each slice exactly.
	if err := f.clawback("CB-1", "T-1", "0.123457"); err != nil {
		t.Fatal(err)
	}
	f.assertBalances(t, "after clawback", "0", "0", "0")
}

func TestTinyPartialClawbackSkipsZeroSlices(t *testing.T) {
	f := newAffiliateFixture()
	f.setRates("70", "33")
	if err := f.trade(f.hung, "T-1", oct10); err != nil {
		t.Fatal(err)
	}
	// F1 share = trunc(0.000001 * 70%) = 0, so F0 absorbs the whole recall.
	if err := f.clawback("CB-1", "T-1", "0.000001"); err != nil {
		t.Fatal(err)
	}
	f.assertBalances(t, "after clawback", "299.999999", "469", "231")
	f.assertNoZeroSlices(t)
}

// Splitting each recall on its own would take 0.00001 from the F0, who only got 0.000003.
func TestManySmallRecallsNeverTakeMoreThanASlice(t *testing.T) {
	f := newAffiliateFixture()
	f.setRates("70", "33")
	if err := f.tradeAmount(f.hung, "T-1", oct10, "0.00001", "USD"); err != nil {
		t.Fatal(err)
	}
	f.assertBalances(t, "split", "0.000003", "0.000005", "0.000002")
	for i := range 10 {
		if err := f.clawback("CB-"+string(rune('a'+i)), "T-1", "0.000001"); err != nil {
			t.Fatalf("recall %d: %v", i, err)
		}
	}
	f.assertBalances(t, "fully recalled", "0", "0", "0")
}

func TestCentAccountIsConvertedBeforeSplit(t *testing.T) {
	f := newAffiliateFixture()
	if err := f.tradeAmount(f.hung, "T-1", oct10, "100000", "USC"); err != nil {
		t.Fatal(err)
	}
	f.assertBalances(t, "split", "300", "420", "280")
	if got := f.txs.rows[0].RebateUsd; !got.Equal(dec("1000")) {
		t.Fatalf("RebateUsd = %s, want 1000", got)
	}
}

func TestF1SelfTradeClosedBeforeLinkIsSplitAsOfTheLink(t *testing.T) {
	f := newAffiliateFixture()
	beforeLink := f.lan.LinkedAt.Add(-time.Hour)
	if err := f.trade(f.lan, "T-1", beforeLink); err != nil {
		t.Fatal(err)
	}
	f.assertBalances(t, "split", "300", "700", "0")
}

func TestTradeClosedBeforeAgreementGivesDownlineZero(t *testing.T) {
	// schema.md walkthrough: Lan sets R2 at 14:30, Hùng closed a trade at 14:20.
	f := newAffiliateFixture()
	r2From := time.Date(2026, 10, 10, 14, 30, 0, 0, time.UTC)
	r2 := agreementAt("40")
	r2.EffectiveFrom = r2From
	f.svc.agreementRepo = &memAgreements{r1: agreementAt("70"), r2: r2}

	if err := f.trade(f.hung, "T-1", r2From.Add(-10*time.Minute)); err != nil {
		t.Fatalf("a trade without an agreement must not fail (it would be retried forever): %v", err)
	}
	f.assertBalances(t, "before R2", "300", "700", "0")

	if err := f.trade(f.hung, "T-2", r2From); err != nil {
		t.Fatal(err)
	}
	f.assertBalances(t, "R2 applies from its EffectiveFrom", "600", "1120", "280")
}

func TestZeroRebateTradeIsRecordedWithoutCommission(t *testing.T) {
	f := newAffiliateFixture()
	// 0.00005 USC = 0.0000005 USD, which truncates to 0.
	for i, tc := range []struct{ amount, currency string }{{"0", "USD"}, {"0.00005", "USC"}} {
		ticket := []string{"T-0", "T-1"}[i]
		if err := f.tradeAmount(f.hung, ticket, oct10, tc.amount, tc.currency); err != nil {
			t.Fatalf("%s %s: %v", tc.amount, tc.currency, err)
		}
	}
	if len(f.txs.rows) != 2 || !f.txs.rows[0].Lots.Equal(dec("2")) || !f.txs.rows[1].RebateUsd.IsZero() {
		t.Fatalf("zero-rebate trades must be recorded for volume/history: %+v", f.txs.rows)
	}
	if len(f.comms().rows) != 0 {
		t.Fatalf("no commission rows expected, got %d", len(f.comms().rows))
	}
	f.assertBalances(t, "split", "0", "0", "0")

	// Redelivery is a no-op and nothing can be recalled from it.
	if err := f.tradeAmount(f.hung, "T-0", oct10, "0", "USD"); err != nil || len(f.txs.rows) != 2 {
		t.Fatalf("duplicate must be a no-op: %v", err)
	}
	if err := f.clawback("CB-1", "T-0", "1"); !errors.Is(err, ErrClawbackExceedsOriginal) || !IsPermanent(err) {
		t.Fatalf("want permanent ErrClawbackExceedsOriginal, got %v", err)
	}
}

func TestNegativeRebateIsRejected(t *testing.T) {
	f := newAffiliateFixture()
	for _, amount := range []string{"-1", "-0.0000001"} {
		err := f.tradeAmount(f.hung, "T-"+amount, oct10, amount, "USD")
		if !errors.Is(err, ErrInvalidTradeInput) || !IsPermanent(err) {
			t.Fatalf("%s: want permanent ErrInvalidTradeInput, got %v", amount, err)
		}
	}
}
