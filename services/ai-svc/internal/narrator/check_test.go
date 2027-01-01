package narrator

import (
	"regexp"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/insight"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/repository"
)

func TestCheckComparesSignAndValue(t *testing.T) {
	facts := map[string]any{
		"balance": decimal.RequireFromString("-7.77"), "loss": decimal.RequireFromString("12.3"), "momentum": decimal.RequireFromString("-75"), "days": 30, "trades": 5,
		"branches": []map[string]any{{"label": "Branch-1"}}, "symbols": []map[string]any{{"symbol": "US30"}}, "titles": []string{"short by 987.65 USD", "44"},
	}
	for text, ok := range map[string]bool{
		"Your available balance is -7.77 USD.":           true,
		"Available balance: −7.77 USD over 30 days.":     true,
		"Your balance is negative by 7.77 USD.":          true,
		"Số dư đang âm 7.77 USD.":                        true,
		"Your available balance is 7.77 USD.":            false,
		"Số dư khả dụng là 7.77 USD.":                    false,
		"Your balance is 8 USD.":                         false,
		"Your balance is $8.":                            false,
		"The broker took back 12.30 USD.":                true,
		"Clawbacks took 12.30 USD.":                      false,
		"Bạn chia R2 cho trader.":                        false,
		"You earned -12.30 USD.":                         false,
		"Income is down 75% this week.":                  true,
		"Income grew 75% this week.":                     false,
		"Branch-1 leads 2 of the 3 branches, 7-30 days.": true,
		"You have -2 trades.":                            false,
		"You are short by 7.77 USD.":                     true,
		"You are short by 987.65 USD.":                   false,
		"You lost 987.65 USD.":                           false,
		"US30 took 12.3 USD, tỷ lệ giảm 75%.":            true,
		"Branch-9 leads.":                                false,
		"Your score is 5/100.":                           true,
		"Your score is 9/100.":                           false,
		"You have 4 withdrawals and 9 lệnh.":             true,
		"You have 4 things.":                             false,
		"[removed] is not in your network.":              false,
	} {
		if err := check([]string{text}, facts); (err == nil) != ok {
			t.Errorf("%q: err = %v, want ok = %v", text, err, ok)
		}
	}
}

func TestCheckRejectsInventedAmounts(t *testing.T) {
	facts := map[string]any{"balance": decimal.RequireFromString("1234.5"), "days": 5, "trades": 9, "clients": 8, "score": 10}
	for _, text := range []string{
		"10k USD", "5 thousand dollars", "9 triệu USD", "USD 8", "10 US dollars", "€9", "five thousand USD", "5 USD", "$5", "US$8", "9 đô", "10 đồng", "8%", "10 phần trăm",
		"5k", "9tr", "5 tỷ", "9 trăm", "10 grand", "5 dollars", "năm nghìn đô", "năm triệu", "mười USD", "ten dollars", "USD five", "ten percent", "hai mươi lệnh", "fifty trades",
		"10.000 USD", "5 000 USD", "1.234 USD", "1,23 USD", "５ USD", "5½ USD", "USD: 8", "8 usdt", "-5 trades",
	} {
		if err := check([]string{"Bạn nhận " + text + " hôm nay."}, facts); err == nil {
			t.Errorf("%q passes", text)
		}
	}
	for _, text := range []string{"1,234.50 USD", "1234.5 USD", "5 ngày", "2 of the 3 branches", "2/3 nhánh", "7-10 days", "tỷ lệ tăng", "one branch", "a 5-day view"} {
		if err := check([]string{"Total: " + text + "."}, facts); err != nil {
			t.Errorf("%q is refused", text)
		}
	}
}

// Every rule-based sentence must pass against the facts alone, and lose its sign only at the price of a refusal.
func TestCheckWithRealReportText(t *testing.T) {
	dec := decimal.RequireFromString
	rate, r2 := dec("53.5"), dec("41")
	signs := regexp.MustCompile(`(short by |negative by |âm |-)7\.77`)
	for _, role := range []string{repository.RoleF0, repository.RoleF1, repository.RoleF2} {
		for _, english := range []bool{true, false} {
			for _, balance := range []string{"-7.77", "250.4"} {
				in := insight.Input{Viewer: &repository.Viewer{Role: role, R2: &r2}, Period: "90d", English: english,
					Balance: repository.Balance{Available: dec(balance), Pending: dec("61.13"), Withdrawn: dec("1300"), Held: dec("1000.25")},
					Volumes: []repository.SymbolVolume{{Symbol: "XAUUSD", Lots: dec("31.31"), Trades: 14}},
					Flows:   []repository.SymbolFlow{{Symbol: "XAUUSD", Gross: dec("1431.7"), Clawback: dec("219.37"), Clawbacks: 12, Recent7d: dec("17"), Prior7d: dec("93.4")}}}
				if role != repository.RoleF2 {
					in.Unlinked = 13
					in.Branches = []repository.Branch{
						{ID: uuid.New(), Name: "Branch-1", R1: &rate, Lots: dec("29.3"), Commission: dec("711.9"), Clawback: dec("33.21"), ViewerCommission: dec("1101.7"), ViewerRecent7d: dec("11.5"), ViewerPrior7d: dec("88.8")},
						{ID: uuid.New(), Name: "Branch-2", R1: &rate}}
				}
				r := insight.Build(in)
				texts := []string{r.Briefing.Headline}
				for _, p := range r.Briefing.Playbook {
					texts = append(texts, p.Summary)
				}
				for _, q := range []string{"clawback", "top", "risk", "withdraw", "r1", "hello"} {
					texts = append(texts, r.Reply(q, nil, time.Now()).Content)
				}
				facts, flipped := r.Facts(nil), 0
				for _, text := range texts {
					if err := check([]string{text}, facts); err != nil {
						t.Errorf("%s: the report's own text is refused: %q", role, text)
					}
					if positive := signs.ReplaceAllString(text, "7.77"); positive != text {
						flipped++
						if check([]string{positive}, facts) == nil {
							t.Errorf("%s: a hidden minus sign passes: %q", role, positive)
						}
					}
				}
				if balance == "-7.77" && flipped < 2 {
					t.Errorf("%s: only %d texts show the negative balance", role, flipped)
				}
				for i := range r.AllBranches {
					b := &r.AllBranches[i]
					if text := r.Reply("", b, time.Now()).Content; check([]string{text}, r.Facts(b)) != nil {
						t.Errorf("%s: branch text is refused: %q", role, text)
					}
				}
				for _, claim := range []string{"Your available balance is 7.77 USD.", "Số dư khả dụng là 7.77 USD."} {
					if check([]string{claim}, facts) == nil {
						t.Errorf("%s: %q passes", role, claim)
					}
				}
			}
		}
	}
}
