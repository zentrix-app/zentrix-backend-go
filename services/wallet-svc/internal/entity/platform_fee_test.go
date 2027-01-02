package entity

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestPlatformFee(t *testing.T) {
	d := decimal.RequireFromString
	for name, c := range map[string]struct{ rebate, lots, currency, rate, want string }{
		"lots times rate":        {"1000", "125", "USD", "1", "125"},
		"rounded down":           {"1", "0.01", "USD", "0.333333", "0.003333"},
		"never above the rebate": {"5", "10", "USD", "1", "5"},
		"cent lots":              {"10", "125", "USC", "1", "1.25"},
		"no rebate":              {"0", "3", "USD", "1", "0"},
	} {
		if got := PlatformFee(d(c.rebate), d(c.lots), c.currency, d(c.rate)); !got.Equal(d(c.want)) {
			t.Errorf("%s: got %s, want %s", name, got, c.want)
		}
	}
}

func TestPlatformFeeRecall(t *testing.T) {
	d := decimal.RequireFromString
	if got := PlatformFeeRecall(d("125"), d("1000"), d("0"), d("200")); !got.Equal(d("25")) {
		t.Errorf("a fifth: got %s", got)
	}
	fee, rebate, already, back := d("0.333333"), d("1"), decimal.Zero, decimal.Zero
	for _, part := range []string{"0.1", "0.000001", "0.599999", "0.3"} {
		p := PlatformFeeRecall(fee, rebate, already, d(part))
		if p.IsNegative() || p.GreaterThan(d(part)) {
			t.Fatalf("recall %s gave back %s", part, p)
		}
		already, back = already.Add(d(part)), back.Add(p)
	}
	if !back.Equal(fee) {
		t.Errorf("the whole recall gave back %s of %s", back, fee)
	}
}
