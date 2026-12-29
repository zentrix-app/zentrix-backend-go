package insight

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/repository"
)

var (
	lanID = uuid.New()
	hoaID = uuid.New()
)

func productInput(flows ...repository.ProductFlow) Input {
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	first := now.AddDate(0, 0, -60)
	return Input{
		Viewer: &repository.Viewer{ID: uuid.New(), Role: repository.RoleF0}, Period: "30d", English: true, Now: now, FirstCommission: &first,
		Branches: []repository.Branch{{ID: lanID, Name: "Lan Anh"}, {ID: hoaID, Name: "Hoa"}},
		Products: flows,
	}
}

// flow reads as: trades, lots and net now, then the same for the previous period.
func flow(branch *uuid.UUID, symbol string, trades int, lots, net string, previousTrades int, previousLots, previousNet string) repository.ProductFlow {
	return repository.ProductFlow{BranchID: branch, Symbol: symbol, Trades: trades, Lots: d(lots), Gross: d(net),
		PreviousTrades: previousTrades, PreviousLots: d(previousLots), PreviousNet: d(previousNet)}
}

func find(a *ProductAnalysis, id string) *ProductInsight {
	for i := range a.Insights {
		if a.Insights[i].ID == id {
			return &a.Insights[i]
		}
	}
	return nil
}

func TestTrendNamesTheCauseAndTheBranch(t *testing.T) {
	in := productInput(
		flow(&lanID, "XAUUSD", 20, "50", "500", 40, "100", "1000"),
		flow(&hoaID, "XAUUSD", 20, "18", "180", 20, "20", "200"),
	)
	i := find(Build(in).Briefing.Products, "product-down")
	if i == nil {
		t.Fatal("a 43% fall is not reported")
	}
	if !i.ImpactUSD.Equal(d("520")) || !i.Percent.Equal(d("43.3")) || i.Cause != causeVolume || i.BranchName != "Lan Anh" || !i.BranchUSD.Equal(d("500")) {
		t.Errorf("insight = %+v", i)
	}
	if !i.VolumeEffectUSD.Add(*i.PerLotEffectUSD).Equal(i.ImpactUSD.Neg()) {
		t.Errorf("effects %s and %s do not add up to the change", i.VolumeEffectUSD, i.PerLotEffectUSD)
	}
	if !strings.Contains(i.Summary, "trading fell from 120.00 to 68.00 lots") || !strings.Contains(i.Recommendation, "Lan Anh's branch") {
		t.Errorf("text = %q / %q", i.Summary, i.Recommendation)
	}

	// Same volume, less kept per lot: asking about lower trading would be wrong advice.
	in = productInput(flow(&lanID, "XAUUSD", 40, "100", "400", 40, "100", "1000"))
	i = find(Build(in).Briefing.Products, "product-down")
	if i == nil || i.Cause != causePerLot || !strings.Contains(i.Summary, "kept 4.00 USD, compared with 10.00 USD") || !strings.Contains(i.Recommendation, "took back") {
		t.Errorf("insight = %+v", i)
	}

	in = productInput(flow(nil, "XAUUSD", 40, "200", "2000", 40, "100", "1000"))
	i = find(Build(in).Briefing.Products, "product-up")
	if i == nil || i.Cause != causeVolume || i.BranchID != "" || i.Severity != severityPositive {
		t.Errorf("rise outside every branch = %+v", i)
	}
}

func TestTrendNeedsEnoughTradesAndHistory(t *testing.T) {
	for name, c := range map[string]struct {
		flow     repository.ProductFlow
		down, up bool
	}{
		"nearly stopped":             {flow(&lanID, "XAUUSD", 3, "3", "30", 60, "60", "600"), true, false},
		"stopped":                    {flow(&lanID, "XAUUSD", 0, "0", "0", 20, "60", "600"), true, false},
		"fall from too few trades":   {flow(&lanID, "XAUUSD", 3, "3", "30", 19, "60", "600"), false, false},
		"rise on too few trades":     {flow(&lanID, "XAUUSD", 19, "90", "900", 20, "60", "600"), false, false},
		"rise from too few trades":   {flow(&lanID, "XAUUSD", 20, "90", "900", 19, "60", "600"), false, false},
		"rise on enough trades":      {flow(&lanID, "XAUUSD", 20, "90", "900", 20, "60", "600"), false, true},
		"change below the threshold": {flow(&lanID, "XAUUSD", 20, "51", "510", 20, "60", "600"), false, false},
		"no income to compare with":  {flow(&lanID, "XAUUSD", 20, "51", "510", 20, "60", "-5"), false, false},
	} {
		a := Build(productInput(c.flow)).Briefing.Products
		if (find(a, "product-down") != nil) != c.down || (find(a, "product-up") != nil) != c.up {
			t.Errorf("%s: %+v", name, a.Insights)
		}
	}

	in := productInput(flow(&lanID, "XAUUSD", 90, "90", "900", 20, "10", "100"))
	late := in.Now.AddDate(0, 0, -59)
	for _, first := range []*time.Time{nil, &late} {
		in.FirstCommission = first
		a := Build(in).Briefing.Products
		if a.Comparable || a.Products[0].ChangePercent != nil || a.Products[0].PreviousNetUSD != nil || find(a, "product-up") != nil {
			t.Errorf("first commission %v: compared with a partly empty period: %+v", first, a)
		}
	}
}

func TestQualityPrefersAWarningOverPraise(t *testing.T) {
	gold, euro, few := flow(nil, "XAUUSD", 20, "10", "100", 0, "0", "0"), flow(nil, "EURUSD", 20, "10", "60", 0, "0", "0"), flow(nil, "GBPJPY", 19, "1", "90", 0, "0", "0")
	i := find(Build(productInput(gold, euro, few)).Briefing.Products, "product-quality")
	if i == nil || i.Symbol != "XAUUSD" || i.Severity != severityInfo {
		t.Errorf("best per lot = %+v", i)
	}
	if i := find(Build(productInput(gold, few)).Briefing.Products, "product-quality"); i != nil {
		t.Errorf("one rated product is called the best: %+v", i)
	}
	few.Clawback, euro.Clawback = d("80"), d("15")
	i = find(Build(productInput(gold, euro, few)).Briefing.Products, "product-quality")
	if i == nil || i.Symbol != "EURUSD" || i.Severity != severityCritical || !i.Percent.Equal(d("25")) ||
		!strings.Contains(i.Summary, "earned 6.00 USD but kept 4.50 USD") || !strings.Contains(i.Href, "type=CLAWBACK") {
		t.Errorf("clawbacks = %+v", i)
	}
}

func TestDependencyComparesWithinOneBranch(t *testing.T) {
	in := productInput(
		flow(&lanID, "XAUUSD", 20, "10", "65", 0, "0", "0"), flow(&lanID, "EURUSD", 20, "10", "35", 0, "0", "0"),
		flow(&hoaID, "XAUUSD", 40, "90", "500", 0, "0", "0"), flow(&hoaID, "EURUSD", 40, "90", "500", 0, "0", "0"),
	)
	i := find(Build(in).Briefing.Products, "product-dependency")
	if i == nil || i.BranchName != "Lan Anh" || !i.Percent.Equal(d("65")) || i.Severity != severityInfo {
		t.Errorf("small branch = %+v", i)
	}
	in.Products = in.Products[:2]
	if i := find(Build(in).Briefing.Products, "product-dependency"); i == nil || i.Severity != severityWarning {
		t.Errorf("main branch = %+v", i)
	}
	in.Products[0].Trades = 19
	if i := find(Build(in).Briefing.Products, "product-dependency"); i != nil {
		t.Errorf("concluded from 19 trades: %+v", i)
	}
}

func TestProductAnswerAndAudience(t *testing.T) {
	in := productInput(flow(&lanID, "XAUUSD", 20, "50", "500", 40, "100", "1000"))
	in.English = false
	r := Build(in)
	question := r.Briefing.SuggestedPrompts[0].Prompt
	if got := NewMask(nil, nil).Text(question); got != question {
		t.Errorf("suggested question reaches the model as %q", got)
	}
	reply := r.Reply(question, nil, in.Now)
	if !strings.Contains(reply.Content, "nhánh Lan Anh") || strings.Contains(reply.Content, "%!") || reply.Table == nil || reply.Table.Rows[0].Cells[3] != "-50%" {
		t.Errorf("reply = %+v", reply)
	}
	in.Products[0].Trades, in.Products[0].PreviousTrades = 5, 5
	if reply := Build(in).Reply(question, nil, in.Now); !strings.Contains(reply.Content, "ít nhất 20 lệnh") {
		t.Errorf("little data: %q", reply.Content)
	}
	in.Viewer = &repository.Viewer{Role: repository.RoleF2}
	if r := Build(in); r.Briefing.Products != nil || r.Reply(question, nil, in.Now).Content == "" {
		t.Error("an F2 must get no product analysis and still an answer")
	}
}
