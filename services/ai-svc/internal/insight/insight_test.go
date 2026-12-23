package insight

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/repository"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func ptr(s string) *decimal.Decimal { v := d(s); return &v }

func f0Input() Input {
	return Input{
		Viewer: &repository.Viewer{ID: uuid.New(), Role: repository.RoleF0}, Period: "30d", English: true,
		Now:   time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC),
		Flows: []repository.SymbolFlow{{Symbol: "XAUUSD", Gross: d("100"), Clawback: d("20"), Clawbacks: 2, Recent7d: d("10"), Prior7d: d("40")}},
		Branches: []repository.Branch{
			{ID: uuid.New(), Name: "Lan Anh", R1: ptr("50"), Lots: d("60"), Commission: d("90"), ViewerRecent7d: d("10"), ViewerPrior7d: d("40")},
			{ID: uuid.New(), Name: "Lan", R1: ptr("70"), Lots: d("1"), Commission: d("10"), ViewerRecent7d: d("5")},
			{ID: uuid.New(), Name: "Quiet"},
		},
	}
}

func TestBuildScoresAndFlags(t *testing.T) {
	b := Build(f0Input()).Briefing
	// 86 - clawback 18 - churn 12 - concentration 10 - idle 8
	if b.HealthScore != 38 || b.HealthStatus != critical {
		t.Errorf("health = %d %s", b.HealthScore, b.HealthStatus)
	}
	if b.Summary.MomentumPct == nil || !b.Summary.MomentumPct.Equal(d("-75")) || !b.Summary.TotalCommission.Equal(d("80")) {
		t.Errorf("summary = %+v", b.Summary)
	}
	flags := []string{b.Branches[0].EfficiencyFlag, b.Branches[1].EfficiencyFlag, b.Branches[2].EfficiencyFlag}
	if strings.Join(flags, ",") != "topPerformer,highRateLowVol,noDeal" || b.Branches[2].Health != watch {
		t.Errorf("flags = %v, quiet branch health = %s", flags, b.Branches[2].Health)
	}
	if len(b.ChurnSignals) != 2 || b.ChurnSignals[0].Type != signalCooling || b.ChurnSignals[1].Type != signalSilent || b.ChurnSignals[1].DropPercent != nil {
		t.Errorf("signals = %+v", b.ChurnSignals)
	}
	if len(b.Playbook) != maxPlaybook || b.Playbook[0].Severity != severityCritical {
		t.Errorf("playbook = %+v", b.Playbook)
	}
}

func TestEmptyAccountHasArraysNotNull(t *testing.T) {
	for _, role := range []string{repository.RoleF0, repository.RoleF1, repository.RoleF2} {
		r := Build(Input{Viewer: &repository.Viewer{Role: role}, Period: "7d"})
		raw, err := json.Marshal(r.Briefing)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"playbook", "branches", "by_symbol", "offenders", "churn_signals", "symbol_mix", "suggested_prompts"} {
			if strings.Contains(string(raw), `"`+key+`":null`) {
				t.Errorf("%s: %s is null", role, key)
			}
		}
		for _, q := range []string{"clawback", "top", "risk", "withdraw", "r1", "hello"} {
			if reply := r.Reply(q, nil, time.Now()); reply.Content == "" || strings.Contains(reply.Content, "%!") {
				t.Errorf("%s %q: %q", role, q, reply.Content)
			}
		}
	}
}

func TestFindBranchPrefersLongestName(t *testing.T) {
	r := Build(f0Input())
	for text, want := range map[string]string{"how is lan anh doing": "Lan Anh", "ask Lan now": "Lan", "lan can xem": "", "planning": ""} {
		got := ""
		if b := r.FindBranch("", text); b != nil {
			got = b.Name
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

func TestMaskRoundTrip(t *testing.T) {
	in := f0Input()
	m := NewMask(in.Branches, []string{"XAUUSD"})
	for text, want := range map[string]string{
		"Lan Anh vs Lan, MINH TRAN, a.b@c.vn, 0x3996d1e25b279a7e48e2fa831813a61866c66eb7, 5123456": "Branch-1 vs Branch-2, [removed], [email], [address], [number]",
		"lãn ành và quiet clawback xauusd 30d r1 512 345 678 9":                                    "Branch-1 và Branch-3 clawback xauusd 30d r1 [number]",
		"Hoa hồng của Hoa là bao nhiêu?":                                                           "Hoa hồng của [removed] là bao nhiêu?",
	} {
		if got := m.Text(text); got != want {
			t.Errorf("masked = %q, want %q", got, want)
		}
	}
	if got := m.Restore("Branch-1 and Branch-2, not Branch-12"); got != "Lan Anh and Lan, not Branch-12" {
		t.Errorf("restored = %q", got)
	}
	raw, _ := json.Marshal(Build(m.Input(in)).Facts(nil))
	if strings.Contains(string(raw), "Lan") || strings.Contains(string(raw), in.Branches[0].ID.String()) {
		t.Errorf("facts carry identity: %s", raw)
	}
	if in.Branches[0].Name != "Lan Anh" {
		t.Error("masking changed the original input")
	}
}

func TestMaskFindsNamesWithoutDiacriticsAndSingleParts(t *testing.T) {
	m := NewMask([]repository.Branch{{ID: uuid.New(), Name: "Nguyễn Đức Khải"}, {ID: uuid.New(), Name: "Nguyễn Thị Hằng"}}, nil)
	for text, want := range map[string]string{
		"nguyen duc khai top?": "Branch-1 top?",
		"NGUYỄN THỊ HẰNG":      "Branch-2",
		"khai và Hang":         "Branch-1 và Branch-2",
		"nguyen":               "[removed]",
	} {
		if got := m.Text(text); got != want {
			t.Errorf("%q masked = %q, want %q", text, got, want)
		}
	}
	if b := Build(Input{Viewer: &repository.Viewer{Role: repository.RoleF1}, Period: "7d", Branches: []repository.Branch{{ID: uuid.New(), Name: "Nguyễn Đức Khải"}}}).
		FindBranch("", "nguyen duc khai"); b == nil {
		t.Error("a branch name typed without diacritics is not found")
	}
}

// The mask has no list of uplines, so any two names outside the viewer's branches must look the same.
func TestMaskHidesWhetherANameIsKnown(t *testing.T) {
	m := NewMask(f0Input().Branches, nil)
	want := m.Text("Does Minh Tran earn more than me?")
	if strings.Contains(strings.ToLower(want), "minh") {
		t.Fatalf("name kept: %q", want)
	}
	for _, name := range []string{"minh tran", "Trần Minh", "Peter Quill", "zzz", "M\u200binh", "Nguyễn Văn Bình An"} {
		if got := m.Text("Does " + name + " earn more than me?"); got != want {
			t.Errorf("%q gives %q, want %q", name, got, want)
		}
	}
}

const (
	vietnameseNames = "An Anh Ánh Ân Ái Bá Bách Bạch Bảo Bằng Băng Bích Biên Bình Bùi Ca Cảnh Cao Cát Cẩm Châu Chi Chí Chính Chiến Chu Chung Chương Công Cù Cúc Cung Cương Cường Dân Danh Di Diễm Diên Diễn Diệp Diệu Doãn Doanh Dung Dũng Duy Duyên Dư Dương Đài Đại Đàm Đan Đào Đạo Đạt Đăng Đặng Điền Điệp Đinh Đình Định Đoàn Đỗ Đôn Đông Đồng Đổng Độ Đức Gia Giang Giao Giáp Hà Hạ Hải Hàn Hán Hạnh Hào Hảo Hân Hằng Hậu Hiên Hiền Hiển Hiện Hiệp Hiếu Hiệu Hoa Hòa Hoài Hoan Hoàn Hoàng Hoành Hồ Hội Hồng Hợp Huân Huấn Huệ Hùng Hưng Huy Huyền Huỳnh Hương Hướng Hường Hữu Hỷ Kha Khả Khải Khang Khánh Khiêm Khiết Khoa Khôi Khổng Khuê Khương Kiên Kiệt Kiều Kim Kính Kỳ Ký La Lã Lạc Lai Lại Lam Lãm Lâm Lan Lành Lân Lâu Lê Lệ Lễ Liêm Liên Liễu Linh Lĩnh Loan Long Lò Lộ Lộc Lợi Lục Lụa Luân Luận Lương Lượng Lường Lưu Ly Lý Ma Mã Mạc Mai Mạnh Mẫn Mận Mến Mi Miên Minh Mơ Mộng Mùi Mỹ My Na Nam Nga Ngà Ngân Nghi Nghị Nghĩa Nghiêm Ngọ Ngoan Ngọc Ngô Nguyên Nguyễn Nguyện Nguyệt Nhã Nhàn Nhạn Nhân Nhật Nhi Nhiên Nhu Nhung Như Nhựt Ninh Nữ Nương Oanh Ông Phan Phát Phẩm Phi Phí Phó Phong Phú Phúc Phùng Phụng Phước Phương Phượng Quan Quản Quang Quách Quân Quế Quốc Quý Quỳnh Quyên Quyền Quyết San Sang Sáng Sâm Sen Sinh Song Sơn Sương Sử Sỹ Tài Tạ Tâm Tân Tấn Tăng Thạch Thái Thanh Thành Thảo Thạnh Thắm Thắng Thân Thế Thi Thị Thiên Thiện Thịnh Thoa Thoại Thọ Thơ Thu Thuận Thuần Thục Thùy Thủy Thúy Thư Thức Thương Thường Thy Tiên Tiến Tiền Tiệp Tín Tình Tính Toàn Toại Toản Tô Tôn Tống Trà Trác Trang Trâm Trân Trần Trí Triết Triều Triệu Trinh Trịnh Trọng Trúc Trung Trực Trương Trường Tú Tuân Tuấn Tuệ Tùng Tuyên Tuyến Tuyền Tuyển Tuyết Tường Ty Từ Uyên Ứng Văn Vân Vi Vĩ Viên Việt Vinh Võ Vũ Vương Vượng Vy Xuân Xuyên Xuyến Yên Yến Ý"
	englishNames    = "Will Mark Grace Rose Frank Bill Sue Drew Art Hope May June Rich Guy Chase Grant Dean Max Lee Kim Ray Jack Peter David Anna Mary Robin Pat Penny"
)

func TestVocabularyHasNoUsualNames(t *testing.T) {
	m := NewMask(nil, nil)
	for _, name := range strings.Fields(vietnameseNames + " " + englishNames) {
		for _, typed := range []string{name, strings.ToUpper(name)} {
			if got := m.Text(typed); got != removed {
				t.Errorf("%q reaches the model as %q", typed, got)
			}
		}
		if lower := strings.ToLower(name); isCommon(lower) && !lowerOnly[lower] {
			t.Errorf("%q is on the allow-list", lower)
		}
	}
	// Without diacritics these are function words no question can do without.
	function := wordSet("ai bao khong la my than the to trong")
	for _, name := range strings.Fields(vietnameseNames) {
		if plain := foldText(name); isCommon(plain) && !function[plain] {
			t.Errorf("%q (%s) is on the allow-list", plain, name)
		}
	}
	for _, person := range []string{"Thành Công", "Trọng Trường", "Hoa Hồng", "Cao Thành"} {
		if got := m.Text(person); got != removed {
			t.Errorf("%q reaches the model as %q", person, got)
		}
	}
	for _, question := range []string{"Nhánh nào cao nhất?", "Tình hình dòng tiền hiện tại thế nào?", "My balance and my commission", "tỷ trọng tuyến dưới", "Số dư khả dụng của tôi"} {
		if got := m.Text(question); got != question {
			t.Errorf("%q became %q", question, got)
		}
	}
}

func TestOwnNamePartsWinOverCommonWords(t *testing.T) {
	m := NewMask([]repository.Branch{{ID: uuid.New(), Name: "Cao Quyết Thành"}, {ID: uuid.New(), Name: "Will Top"}}, nil)
	for text, want := range map[string]string{
		"thành có lãi không": "Branch-1 có lãi không",
		"Quyết và will":      "Branch-1 và Branch-2",
		"Top or top branch":  "Branch-2 or top branch",
	} {
		if got := m.Text(text); got != want {
			t.Errorf("%q masked = %q, want %q", text, got, want)
		}
	}
}

func TestMaskHidesSplitDigitRuns(t *testing.T) {
	m := NewMask(nil, nil)
	for _, number := range []string{"0912/345/678", "0912.345.678", "0912 - 345 - 678", "(0912) 345 678", "0912\\345\\678", "0912_345_678", "0912–345–678", "+84 912 345 678"} {
		if got := m.Text("call " + number); strings.ContainsAny(got, "0123456789") {
			t.Errorf("%q masked = %q", number, got)
		}
	}
	if got := m.Text("7/30 days, top 3"); got != "7/30 days, top 3" {
		t.Errorf("short numbers masked = %q", got)
	}
}

func TestMaskReplacesLabelsInOnePass(t *testing.T) {
	m := NewMask([]repository.Branch{{ID: uuid.New(), Name: "Branch-2"}, {ID: uuid.New(), Name: "Lan Pham"}, {ID: uuid.New(), Name: "Branch"}}, nil)
	if got := m.Restore("Branch-1, Branch-2, branch-3, Branch-4, XBranch-1"); got != "Branch-2, Lan Pham, Branch, Branch-4, XBranch-1" {
		t.Errorf("restored = %q", got)
	}
	if got := m.Text("Lan Pham vs Branch-2"); got != "Branch-2 vs Branch-1" {
		t.Errorf("masked = %q", got)
	}
}

func TestAmount(t *testing.T) {
	for in, want := range map[string]string{"0": "0.00", "-1234567.891": "-1,234,567.89", "999.999": "1,000.00", "12.5": "12.50"} {
		if got := Amount(d(in)); got != want {
			t.Errorf("%s = %s, want %s", in, got, want)
		}
	}
}

// Lan's branch earned 90; that is not Lan's own income, so every sentence must say "branch".
func TestBranchTotalsAreNotToldAsOnePersons(t *testing.T) {
	for _, english := range []bool{true, false} {
		in := f0Input()
		in.English, in.Branches = english, in.Branches[:1]
		noun := regexp.MustCompile(`(?i)nhánh Lan Anh|Lan Anh's branch`)
		r := Build(in)
		texts := []string{r.Reply("top", nil, in.Now).Content, r.Reply("", &r.AllBranches[0], in.Now).Content}
		for _, p := range r.Briefing.Playbook {
			texts = append(texts, p.Title, p.Summary)
		}
		found := false
		for _, text := range texts {
			if rest := noun.ReplaceAllString(text, ""); strings.Contains(rest, "Lan Anh") || strings.Contains(text, "%!") {
				t.Errorf("reads as one person: %q", text)
			}
			found = found || strings.Contains(text, "90.00 USD")
		}
		if !found {
			t.Error("no sentence shows the branch total")
		}
		in.Viewer = &repository.Viewer{Role: repository.RoleF1}
		r = Build(in)
		for _, text := range []string{r.Briefing.Headline, r.Reply("top", nil, in.Now).Content, r.Reply("risk", nil, in.Now).Content, r.Reply("", &r.AllBranches[0], in.Now).Content} {
			if lower := strings.ToLower(text); strings.Contains(lower, "nhánh") || strings.Contains(lower, "branch") || strings.Contains(text, "%!") {
				t.Errorf("an F1's trader is called a branch: %q", text)
			}
		}
	}
}

func TestRestoreNamesABranchForF0(t *testing.T) {
	in := f0Input()
	for text, want := range map[string]string{
		"Branch-1 received 90 USD. Branch-2 has 1 lot, unlike Branch-1.": "Branch Lan Anh received 90 USD. Branch Lan has 1 lot, unlike branch Lan Anh.",
		"Branch-1's branch and branch Branch-2":                          "Lan Anh's branch and branch Lan",
	} {
		if got := NewMask(in.Branches, nil).ForViewer(in).Restore(text); got != want {
			t.Errorf("restored = %q, want %q", got, want)
		}
	}
	in.English = false
	if got := NewMask(in.Branches, nil).ForViewer(in).Restore("Branch-1 nhận 90 USD, nhánh Branch-2 thì không"); got != "Nhánh Lan Anh nhận 90 USD, nhánh Lan thì không" {
		t.Errorf("restored = %q", got)
	}
	in.Viewer = &repository.Viewer{Role: repository.RoleF1}
	if got := NewMask(in.Branches, nil).ForViewer(in).Restore("Branch-1 leads"); got != "Lan Anh leads" {
		t.Errorf("restored = %q", got)
	}
}
