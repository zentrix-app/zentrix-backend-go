package service

import (
	"fmt"
	"testing"
)

func (f *affiliateFixture) charge(perLot string) *memFees {
	fees, rate := f.svc.platformFees.(*memFees), dec(perLot)
	fees.rate = &rate
	return fees
}

// The example of user-spec 4.7.
func TestPlatformFeeIsTakenBeforeTheSplit(t *testing.T) {
	f := newAffiliateFixture()
	fees := f.charge("1")
	if err := f.trade(f.hung, "T-1", oct10); err != nil {
		t.Fatal(err)
	}
	f.assertBalances(t, "split", "262.5", "367.5", "245")
	fees.rate = nil // a later rate never changes the trade, nor makes its redelivery a conflict
	if err := f.trade(f.hung, "T-1", oct10); err != nil {
		t.Fatal(err)
	}
	if err := f.clawback("CB-1", "T-1", "200"); err != nil {
		t.Fatal(err)
	}
	f.assertBalances(t, "recalled", "210", "294", "196")

	trade, recall := f.txs.rows[0], f.txs.rows[1]
	if !trade.RebateUsd.Equal(dec("1000")) || !trade.PlatformFeeUsd.Equal(dec("125")) || !trade.PlatformFeeHeld || !trade.PlatformFeePerLot.Equal(dec("1")) {
		t.Errorf("trade: %+v", trade)
	}
	if !recall.RebateUsd.Equal(dec("-200")) || !recall.PlatformFeeUsd.Equal(dec("-25")) || !recall.PlatformFeeHeld || !recall.PlatformFeePerLot.Equal(dec("1")) {
		t.Errorf("recall: %+v", recall)
	}
	for _, c := range f.comms().rows {
		if !c.BaseAmount.Equal(dec("875")) && !c.BaseAmount.Equal(dec("-175")) {
			t.Errorf("base amount %s is not the net rebate", c.BaseAmount)
		}
	}
	if len(fees.recalls) != 0 {
		t.Error("a held fee was taken out of the platform wallet")
	}
}

func TestRecallOfAReleasedFeeIsPostedAtOnce(t *testing.T) {
	f := newAffiliateFixture()
	fees := f.charge("8") // the whole rebate, so no share tells whether the trade was released
	if err := f.trade(f.hung, "T-1", oct10); err != nil {
		t.Fatal(err)
	}
	f.txs.rows[0].PlatformFeeHeld = false
	if err := f.clawback("CB-1", "T-1", "200"); err != nil {
		t.Fatal(err)
	}
	if len(fees.recalls) != 1 || !fees.recalls[0].PlatformFeeUsd.Equal(dec("-200")) || fees.recalls[0].PlatformFeeHeld || fees.recalls[0].SettlementID != nil {
		t.Fatalf("recalls %+v", fees.recalls)
	}
	if len(f.comms().rows) != 0 {
		t.Fatalf("%d commission rows", len(f.comms().rows))
	}
}

// Each recall is worth 0.000001 to the members. Measured against the gross total, every one would fall on the F0 alone.
func TestManyRecallsOfAChargedTradeNeverTakeMoreThanASlice(t *testing.T) {
	f := newAffiliateFixture()
	f.setRates("70", "33")
	f.charge("7.99999992") // 125 lots: 999.99999
	if err := f.trade(f.hung, "T-1", oct10); err != nil {
		t.Fatal(err)
	}
	f.assertBalances(t, "split", "0.000003", "0.000005", "0.000002")
	for i := range 10 {
		if err := f.clawback(fmt.Sprint("CB-", i), "T-1", "100"); err != nil {
			t.Fatal(err)
		}
		if f.amount(f.minh).IsNegative() || f.amount(f.lan).IsNegative() || f.amount(f.hung).IsNegative() {
			t.Fatalf("recall %d took more than a slice holds", i)
		}
	}
	f.assertBalances(t, "fully recalled", "0", "0", "0")
	f.assertNoZeroSlices(t)
}

func TestValidSymbol(t *testing.T) {
	for symbol, want := range map[string]bool{"XAUUSD": true, "": true, "XAU\x00USD": false, "XAU\xff": false} {
		if got := validSymbol(symbol); got != want {
			t.Errorf("%q: got %v", symbol, got)
		}
	}
}
