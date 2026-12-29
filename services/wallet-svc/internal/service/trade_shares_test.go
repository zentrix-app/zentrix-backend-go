package service

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

func TestViewTrade(t *testing.T) {
	dec := func(s string) *decimal.Decimal {
		if s == "" {
			return nil
		}
		d := decimal.RequireFromString(s)
		return &d
	}
	f0, f1, f2, other := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	// paid builds the slices of a trade from the shares of F0, F1 and F2; "" is a member without one.
	paid := func(r1, r2 string, shares ...string) []*entity.CommissionTransaction {
		var out []*entity.CommissionTransaction
		for i, share := range shares {
			if share != "" {
				out = append(out, &entity.CommissionTransaction{
					BeneficiaryTenantUserID: []uuid.UUID{f0, f1, f2}[i], Role: []string{"F0", "F1", "F2"}[i],
					R1Used: dec(r1), R2Used: dec(r2), CommissionAmount: *dec(share), Held: true,
				})
			}
		}
		return out
	}
	released := paid("70", "40", "30", "42", "28")
	for _, c := range released {
		c.Held = false
	}
	recalled := func(a0, a1, a2 string) map[uuid.UUID]decimal.Decimal {
		return map[uuid.UUID]decimal.Decimal{f0: *dec(a0), f1: *dec(a1), f2: *dec(a2)}
	}
	normal := paid("70", "40", "30", "42", "28")
	const split100 = `{"total":"100","r1":"70","branch":"70","r2":"40","agent":"42","trader":"28"`
	mine := func(amount, recalled, net, state string) string {
		return `{"amount":"` + amount + `","recalled":"` + recalled + `","net":"` + net + `","state":"` + state + `","zeroReason":null}`
	}
	none := func(reason string) string {
		return `{"amount":"0","recalled":"0","net":"0","state":"none","zeroReason":"` + reason + `"}`
	}

	for name, tc := range map[string]struct {
		viewer uuid.UUID
		role   string // the viewer's current role
		p      string
		lots   string
		trade  repository.TradeSlices
		view   string
		mine   string
		rebate string
	}{
		"F0": {f0, "F0", "100", "2", repository.TradeSlices{Paid: normal, Linked: true},
			`{"viewerRole":"F0","split":` + split100 + `,"master":"30"},"perLot":null}`, mine("30", "0", "30", "held"), "100"},
		"F1": {f1, "F1", "100", "2", repository.TradeSlices{Paid: normal, Linked: true},
			`{"viewerRole":"F1","split":` + split100 + `},"perLot":null}`, mine("42", "0", "42", "held"), "70"},
		"F2": {f2, "F2", "100", "2", repository.TradeSlices{Paid: normal, Linked: true},
			`{"viewerRole":"F2","perLot":"14"}`, mine("28", "0", "28", "held"), "28"},
		"released, F2": {f2, "F2", "100", "2", repository.TradeSlices{Paid: released, Linked: true},
			`{"viewerRole":"F2","perLot":"14"}`, mine("28", "0", "28", "released"), "28"},
		"partly recalled, F1": {f1, "F1", "100", "1", repository.TradeSlices{Paid: normal, Linked: true, Recalled: recalled("6", "8.4", "5.6")},
			`{"viewerRole":"F1","split":` + split100 + `},"perLot":null}`, mine("42", "8.4", "33.6", "held"), "70"},
		"partly recalled, F2": {f2, "F2", "100", "1", repository.TradeSlices{Paid: normal, Linked: true, Recalled: recalled("6", "8.4", "5.6")},
			`{"viewerRole":"F2","perLot":"22.4"}`, mine("28", "5.6", "22.4", "held"), "28"},
		"wholly recalled, F2": {f2, "F2", "100", "1", repository.TradeSlices{Paid: released, Linked: true, Recalled: recalled("30", "42", "28")},
			`{"viewerRole":"F2","perLot":"0"}`, mine("28", "28", "0", "recalled"), "28"},
		"clawback row, F2": {f2, "F2", "-20", "0", repository.TradeSlices{Paid: paid("70", "40", "-6", "-8.4", "-5.6"), Linked: true},
			`{"viewerRole":"F2","perLot":null}`, mine("-5.6", "0", "-5.6", "held"), "-5.6"},
		"clawback row, F1": {f1, "F1", "-20", "0", repository.TradeSlices{Paid: paid("70", "40", "-6", "-8.4", "-5.6"), Linked: true},
			`{"viewerRole":"F1","split":{"total":"-20","r1":"70","branch":"-14","r2":"40","agent":"-8.4","trader":"-5.6"},"perLot":null}`, mine("-8.4", "0", "-8.4", "held"), "-14"},
		"F1's own trade": {f1, "F1", "100", "1", repository.TradeSlices{Paid: paid("70", "", "30", "70", ""), Linked: true},
			`{"viewerRole":"F1","split":{"total":"100","r1":"70","branch":"70","r2":null,"agent":"70","trader":"0"},"perLot":null}`, mine("70", "0", "70", "held"), "70"},
		"a former F0, now an F2": {f0, "F2", "100", "1", repository.TradeSlices{Paid: normal, Linked: true},
			`{"viewerRole":"F0","split":` + split100 + `,"master":"30"},"perLot":null}`, mine("30", "0", "30", "held"), "100"},
		"the next F0": {other, "F0", "100", "1", repository.TradeSlices{Paid: normal, Linked: true},
			`{"viewerRole":"F0","split":` + split100 + `,"master":"30"},"perLot":null}`, none(dto.ZeroEarlierUpline), "100"},
		"no R1, F1": {f1, "F1", "100", "1", repository.TradeSlices{Paid: paid("", "40", "100"), Linked: true},
			`{"viewerRole":"F1","split":{"total":"100","r1":null,"branch":"0","r2":null,"agent":"0","trader":"0"},"perLot":null}`, none(dto.ZeroNoDealR1), "0"},
		"no R1, F2": {f2, "F2", "100", "1", repository.TradeSlices{Paid: paid("", "40", "100"), Linked: true},
			`{"viewerRole":"F2","perLot":"0"}`, none(dto.ZeroNoRebate), "0"},
		"no R2, F2": {f2, "F2", "100", "1", repository.TradeSlices{Paid: paid("70", "", "30", "70"), Linked: true},
			`{"viewerRole":"F2","perLot":"0"}`, none(dto.ZeroNoRebate), "0"},
		"R1 of 0%, F1": {f1, "F1", "100", "1", repository.TradeSlices{Paid: paid("0", "40", "100"), Linked: true},
			`{"viewerRole":"F1","split":{"total":"100","r1":"0","branch":"0","r2":"40","agent":"0","trader":"0"},"perLot":null}`, none(dto.ZeroRate), "0"},
		"R1 of 0%, F2": {f2, "F2", "100", "1", repository.TradeSlices{Paid: paid("0", "40", "100"), Linked: true},
			`{"viewerRole":"F2","perLot":"0"}`, none(dto.ZeroNoRebate), "0"},
		"R1 of 100%, F0": {f0, "F0", "100", "1", repository.TradeSlices{Paid: paid("100", "40", "", "60", "40"), Linked: true},
			`{"viewerRole":"F0","split":{"total":"100","r1":"100","branch":"100","r2":"40","agent":"60","trader":"40","master":"0"},"perLot":null}`, none(dto.ZeroRate), "100"},
		"not linked, F2": {f2, "F2", "100", "1", repository.TradeSlices{Paid: paid("", "", "100")},
			`{"viewerRole":"F2","perLot":"0"}`, none(dto.ZeroNotLinked), "0"},
		"no rebate at all, F2": {f2, "F2", "0", "1", repository.TradeSlices{Linked: true},
			`{"viewerRole":"F2","perLot":"0"}`, none(dto.ZeroNoRebate), "0"},
	} {
		tx := &entity.Transaction{RebateUsd: *dec(tc.p), Lots: *dec(tc.lots)}
		got := viewTrade(&entity.TenantUser{ID: tc.viewer, Role: tc.role}, tx, &tc.trade)
		view, err := json.Marshal(got.TradeViewDTO)
		if err != nil {
			t.Fatal(err)
		}
		share, err := json.Marshal(got.mine)
		if err != nil {
			t.Fatal(err)
		}
		if string(view) != tc.view || string(share) != tc.mine || got.rebate.String() != tc.rebate {
			t.Errorf("%s:\n got %s\n     %s rebate %s\nwant %s\n     %s rebate %s", name, view, share, got.rebate, tc.view, tc.mine, tc.rebate)
		}
	}
}

// The example of the contract: one F2 trade and one own trade of 100 USD at 70% / 40%, the first still held.
func TestSummarize(t *testing.T) {
	n := func(v int64) decimal.Decimal { return decimal.NewFromInt(v) }
	flows := []entity.PaidFlow{
		{Kind: entity.FlowOwn, TradeFlow: entity.TradeFlow{Trades: 1, Lots: n(1), Total: n(100), Branch: n(70), Agent: n(70), Mine: n(70)}, Earned: n(70)},
		{Kind: entity.FlowDownline, TradeFlow: entity.TradeFlow{Trades: 1, Lots: n(1), Total: n(100), Branch: n(70), Agent: n(42), Trader: n(28), Mine: n(42)}, Earned: n(42), Held: n(42)},
	}
	for name, tc := range map[string]struct {
		role  string
		flows []entity.PaidFlow
		want  string
	}{
		"F1": {"F1", flows, `{"role":"F1","days":30,"mine":{"earned":"112","recalled":"0","net":"112","held":"42","released":"70"},"trades":2,"lots":"2","perLot":null,` +
			`"sum":{"trades":2,"lots":"2","total":"200","branch":"140","agent":"112","trader":"28","mine":"112"},` +
			`"groups":[{"kind":"downline","trades":1,"lots":"1","total":"100","branch":"70","agent":"42","trader":"28","mine":"42"},` +
			`{"kind":"own","trades":1,"lots":"1","total":"100","branch":"70","agent":"70","trader":"0","mine":"70"}]}`},
		"F2": {"F2", []entity.PaidFlow{{Kind: entity.FlowOwn, TradeFlow: entity.TradeFlow{Trades: 3, Lots: n(4), Total: n(100), Branch: n(70), Agent: n(42), Trader: n(28), Mine: n(28)}, Earned: n(35), Held: n(8)}},
			`{"role":"F2","days":30,"mine":{"earned":"35","recalled":"7","net":"28","held":"8","released":"20"},"trades":3,"lots":"4","perLot":"7"}`},
		"F2 without trades": {"F2", nil, `{"role":"F2","days":30,"mine":{"earned":"0","recalled":"0","net":"0","held":"0","released":"0"},"trades":0,"lots":"0","perLot":null}`},
		"F0 without trades": {"F0", nil, `{"role":"F0","days":30,"mine":{"earned":"0","recalled":"0","net":"0","held":"0","released":"0"},"trades":0,"lots":"0","perLot":null,` +
			`"sum":{"trades":0,"lots":"0","total":"0","master":"0","branch":"0","agent":"0","trader":"0","mine":"0"},"groups":[]}`},
	} {
		got, err := json.Marshal(summarize(tc.role, 30, tc.flows))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, tc.want)
		}
	}
}
