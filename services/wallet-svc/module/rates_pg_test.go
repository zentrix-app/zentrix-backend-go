//go:build pgintegration

package module

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// traderText is everything a change may tell an F2: the direction and the time, so no rate, amount or name.
const traderText = `Mức hoa hồng bạn nhận đã (tăng|giảm), áp dụng cho lệnh đóng từ \d{2}:\d{2}:\d{2} \d{2}/\d{2}/\d{4} \(giờ Việt Nam\)\.$`

func (p *pgEnv) setRate(route string, f0, f1 *pgMember, rate string) {
	p.t.Helper()
	code, body := p.call(p.super, http.MethodPost, "/agreements/"+route, fmt.Sprintf(
		`{"tenant_id":%q,"f0_tenant_user_id":%q,"f1_tenant_user_id":%q,"rate":%q}`, f0.tenant, f0.id, f1.id, rate))
	equal(p.t, http.StatusOK, code, body)
}

// told returns "title | message" of the member's notices of one kind, oldest first.
func (m *pgMember) told(kind string) []string {
	m.p.t.Helper()
	rows, err := m.p.db.Query(context.Background(), `
		SELECT d->>'title' || ' | ' || (d->>'message')
		FROM (SELECT created_at, convert_from(payload, 'UTF8')::jsonb->'data' AS d FROM outbox_messages WHERE service = 'wallet-svc-notices') o
		WHERE d->>'tenant_user_id' = $1 AND d->>'kind' = $2 ORDER BY created_at`, m.id.String(), kind)
	if err != nil {
		m.p.t.Fatal(err)
	}
	defer rows.Close()
	var texts []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			m.p.t.Fatal(err)
		}
		texts = append(texts, s)
	}
	if err := rows.Err(); err != nil {
		m.p.t.Fatal(err)
	}
	return texts
}

// requireTold checks the only notice of a kind that an F2 got.
func (m *pgMember) requireTold(kind, prefix, change string) {
	m.p.t.Helper()
	texts := m.told(kind)
	equal(m.p.t, 1, len(texts), texts)
	if !regexp.MustCompile("^" + regexp.QuoteMeta(prefix) + strings.Replace(traderText, "(tăng|giảm)", change, 1)).MatchString(texts[0]) {
		m.p.t.Fatalf("unexpected notice: %s", texts[0])
	}
}

func TestPG_RateNoticesFollowWhatEachOneReceives(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch() // 70 / 40
	other := f1.child("F2", time.Now())

	p.setRate("r1", f0, f1, "70")
	p.setRate("r2", f0, f1, "40")
	equal(t, 0, len(f1.told("RATE_CHANGED"))+len(f2.told("RATE_CHANGED")), "saved unchanged")

	p.setRate("r1", f0, f1, "61.5")
	equal(t, 1, len(f1.told("RATE_CHANGED")))
	for _, m := range []*pgMember{f2, other} {
		m.requireTold("RATE_CHANGED", "Mức hoa hồng của bạn đã giảm | ", "giảm")
	}
	p.setRate("r1", f0, f1, "70")
	texts := f1.told("RATE_CHANGED")
	equal(t, 2, len(texts))
	contains(t, texts[1], "70% hoa hồng để chia, áp dụng cho lệnh đóng từ ")
	contains(t, texts[1], "Ví dụ hoa hồng để chia là 100 USD: nhánh nhận 70 USD, trader nhận 28 USD (40% phần của nhánh), bạn giữ 42 USD.")

	p.setRate("r2", f0, f1, "45")
	equal(t, 2, len(f1.told("RATE_CHANGED")), "the F1 set R2 himself")
	texts = f2.told("RATE_CHANGED")
	equal(t, 3, len(texts))
	for i, change := range []string{"giảm", "tăng", "tăng"} {
		contains(t, texts[i], "đã "+change+", ")
	}
}

func TestPG_RateNoticesWithoutADeal(t *testing.T) {
	p := newPgEnv(t)
	f0 := p.member("1")
	f1 := f0.child("F1", time.Now())
	f2 := f1.child("F2", time.Now())

	p.setRate("r1", f0, f1, "70")
	p.setRate("r1", f0, f1, "50")
	equal(t, 0, len(f2.told("RATE_CHANGED")), "0% before and after")
	texts := f1.told("RATE_CHANGED")
	equal(t, 2, len(texts))
	contains(t, texts[0], "nhánh nhận 70 USD và bạn giữ toàn bộ. Bạn chưa đặt tỷ lệ cho trader của mình.")

	p.setRate("r2", f0, f1, "40")
	f2.requireTold("RATE_CHANGED", "Mức hoa hồng của bạn đã tăng | ", "tăng")

	// Without an R1 no R2 pays anything.
	idle := f0.child("F1", time.Now())
	trader := idle.child("F2", time.Now())
	p.setRate("r2", f0, idle, "40")
	equal(t, 0, len(trader.told("RATE_CHANGED")))
}

func TestPG_BranchMoveTellsTheDirectionInOneNotice(t *testing.T) {
	const moved = "Tuyến đại lý đã được cập nhật | Tuyến đại lý của bạn đã được cập nhật theo dữ liệu của sàn."
	for name, c := range map[string]struct{ r1, r2, change string }{
		"lower R1":          {"50", "40", "giảm"},
		"no R2":             {"90", "", "giảm"},
		"higher":            {"80", "40", "tăng"},
		"same by other way": {"40", "70", ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPgEnv(t)
			f0, _, f2 := p.branch() // 70 / 40
			since := time.Now().Add(-time.Hour)
			b := f0.child("F1", since)
			p.deal(f0, &b.id, c.r1, since)
			if c.r2 != "" {
				p.deal(b, nil, c.r2, since)
			}
			f2.becomes("F2", b, time.Now())
			equal(t, 0, len(f2.told("RATE_CHANGED")))
			if c.change == "" {
				texts := f2.told("BRANCH_MOVED")
				equal(t, 1, len(texts))
				equal(t, moved, texts[0])
				return
			}
			f2.requireTold("BRANCH_MOVED", moved+" ", c.change)
		})
	}
}

func TestPG_MyRatesNeverGiveAnF2ARate(t *testing.T) {
	p := newPgEnv(t)
	f0, f1, f2 := p.branch() // 70 / 40
	idle := f0.child("F1", time.Now())
	idleTrader := idle.child("F2", time.Now())
	p.deal(idle, nil, "40", time.Now())
	mine := func(m *pgMember) string {
		t.Helper()
		code, body := p.do(m.token(), http.MethodGet, "/agreements/mine", "")
		equal(t, http.StatusOK, code, body)
		var res struct{ Data json.RawMessage }
		if err := json.Unmarshal([]byte(body), &res); err != nil {
			t.Fatal(err)
		}
		return regexp.MustCompile(`"since":"[^"]+"`).ReplaceAllString(string(res.Data), `"since":"T"`)
	}
	f2.trade("t1", "2", time.Now().Add(-time.Hour))
	f2.trade("t2", "3", time.Now().Add(-time.Hour))
	f2.trade("old", "1", time.Now().Add(-40*24*time.Hour)) // outside the window, and before the link
	code, body := f0.clawback("cb", "t1", "500", "USD")
	equal(t, http.StatusOK, code, body)

	const nothing = `"received":null,"given":null,`
	for name, c := range map[string]struct {
		m    *pgMember
		want string
	}{
		"F0":                      {f0, `{"role":"F0",` + nothing + `"earns":true,"recentPerLot":null}`},
		"F1":                      {f1, `{"role":"F1","received":{"rate":"70","of":"total","since":"T"},"given":{"rate":"40","of":"branch","since":"T"},"earns":true,"recentPerLot":null}`},
		"F1 without R1":           {idle, `{"role":"F1","received":null,"given":{"rate":"40","of":"branch","since":"T"},"earns":false,"recentPerLot":null}`},
		"F2: (280+280-140) / 5":   {f2, `{"role":"F2",` + nothing + `"earns":true,"recentPerLot":"84"}`},
		"F2 of an F1 without R1":  {idleTrader, `{"role":"F2",` + nothing + `"earns":false,"recentPerLot":null}`},
		"F2 who was never linked": {f0.outsider(), `{"role":"F2",` + nothing + `"earns":false,"recentPerLot":null}`},
	} {
		equal(t, c.want, mine(c.m), name)
	}
	code, _ = p.call(p.super, http.MethodGet, "/agreements/mine", "")
	equal(t, http.StatusForbidden, code, "admins have no rates")
}
