package repository

import (
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestViewerFlowsRollUp(t *testing.T) {
	d := decimal.NewFromInt
	lan, hoa := uuid.New(), uuid.New()
	flows := []ProductFlow{
		{BranchID: &lan, Symbol: "EURUSD", Gross: d(10), Clawback: d(4), Clawbacks: 2, Recent7d: d(3), Prior7d: d(7)},
		{Symbol: "EURUSD", Gross: d(1), Recent7d: d(1)}, // outside every branch
		{BranchID: &lan, Symbol: "GBPUSD", PreviousTrades: 9, PreviousNet: d(90)},
		{BranchID: &hoa, Symbol: "XAUUSD", Gross: d(20), Prior7d: d(20)},
		{BranchID: &lan, Symbol: "XAUUSD", Clawback: d(5), Clawbacks: 1},
	}

	symbols := SumSymbols(flows)
	if len(symbols) != 2 || symbols[0].Symbol != "EURUSD" || symbols[1].Symbol != "XAUUSD" {
		t.Fatalf("a symbol without current commission is listed: %+v", symbols)
	}
	if s := symbols[0]; !s.Gross.Equal(d(11)) || !s.Clawback.Equal(d(4)) || s.Clawbacks != 2 || !s.Recent7d.Equal(d(4)) || !s.Prior7d.Equal(d(7)) {
		t.Errorf("EURUSD = %+v", s)
	}
	if s := symbols[1]; !s.Gross.Equal(d(20)) || !s.Clawback.Equal(d(5)) || s.Clawbacks != 1 {
		t.Errorf("XAUUSD = %+v", s)
	}

	branches := []Branch{{ID: hoa}, {ID: lan}, {ID: uuid.New()}}
	AddViewerFlows(branches, flows)
	if b := branches[1]; !b.ViewerCommission.Equal(d(1)) || !b.ViewerClawback.Equal(d(9)) || b.ViewerClawbacks != 3 || !b.ViewerRecent7d.Equal(d(3)) || !b.ViewerPrior7d.Equal(d(7)) {
		t.Errorf("Lan = %+v", b)
	}
	if b := branches[0]; !b.ViewerPrior7d.Equal(d(20)) || b.ViewerClawbacks != 0 {
		t.Errorf("Hoa = %+v", b)
	}
	if b := branches[2]; !b.ViewerPrior7d.IsZero() || b.ViewerClawbacks != 0 {
		t.Errorf("idle branch = %+v", b)
	}
}
