package narrator

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shopspring/decimal"
	"golang.org/x/text/unicode/norm"
)

const (
	currencyWords = `usdt?|dollars?|bucks?|eur|euros?|gbp|pounds?|vnd|vnđ|yen|cents?|đô`
	numberWords   = `one|two|three|four|five|six|seven|eight|nine|ten|half|một|hai|ba|bốn|tư|năm|lăm|sáu|bảy|bẩy|tám|chín|mười|rưỡi|nửa`
	countWords    = `days?|weeks?|months?|hours?|branch|branches|trades?|traders?|clients?|customers?|members?|agents?|symbols?|pairs?|accounts?|orders?|withdrawals?|signals?|alerts?|steps?|actions?|` +
		`ngày|tuần|tháng|giờ|nhánh|lệnh|giao dịch|khách|thành viên|đại lý|cặp|mã|tài khoản|tuyến|lần|kỳ|bước|việc|mục|cảnh báo|tín hiệu`
	adjectives = `active|idle|direct|affected|recent|different|main|top|largest|cooling|churn|unlinked|commission|trading|x`
	wordEnd    = `(?:$|[^\p{L}])`
	wordStart  = `(?:^|[^\p{L}])`
)

var (
	numberPattern  = regexp.MustCompile(`\d[\d,]*(?:\.\d+)?`)
	plainNumber    = regexp.MustCompile(`^(?:\d+|\d{1,3}(?:,\d{3})+)(?:\.\d+)?$`)
	decimalPattern = regexp.MustCompile(`^-?\d+(?:\.\d+)?$`)
	// "10.000" and "5 000" mean thousands to many readers, so they are never accepted.
	ambiguousDot   = regexp.MustCompile(`\.\d{3}$`)
	ambiguousSpace = regexp.MustCompile(`\d[ \x{00a0}\x{202f}]\d{3}(?:\D|$)`)
	linkPattern    = regexp.MustCompile(`(?i)https?:|www\.|\]\(`)
	labelPattern   = regexp.MustCompile(`(?i)Branch-\d+`)
	// The screens avoid these words, so an answer that uses one is replaced by the rule-based draft.
	jargonPattern = regexp.MustCompile(`(?i)` + wordStart + `(?:clawbacks?|clawed|downlines?|volumes?|deals?|r[12]|rò rỉ|thất thoát|tuyến dưới)(?:$|[^\p{L}\p{N}])`)
	termPattern   = regexp.MustCompile(`(?i)\b(?:f[0-2]|mt[45])\b`)

	// These read the text right before a number; "7-30" has no sign.
	minusBefore    = regexp.MustCompile(`(?:^|[^\p{L}\p{N}])[-−–]\s?[$€£¥₫]?$`)
	negativeBefore = regexp.MustCompile(`(?i)` + wordStart + `(?:âm|thiếu|nợ|negative|minus|short|owes?|overdrawn)(?:\s+(?:by|at|of|about|khoảng))?[\s:$]*$`)
	declineBefore  = regexp.MustCompile(`(?i)` + wordStart + `(?:giảm|sụt|down|fell|dropped|decreased|declined)(?:\s+(?:by|khoảng))?\s*$`)

	percentAfter    = regexp.MustCompile(`(?i)^\s*(?:%|(?:percent|per cent|pct|phần trăm)` + wordEnd + `)`)
	currencyAfter   = regexp.MustCompile(`(?i)^\s*(?:(?:us|u\.s\.)\s*)?(?:[$€£¥₫]|(?:` + currencyWords + `|đồng)` + wordEnd + `)`)
	currencyBefore  = regexp.MustCompile(`(?i)(?:[$€£¥₫]|` + wordStart + `(?:` + currencyWords + `))[\s:=]*[-−–]?\s*$`)
	multiplierAfter = regexp.MustCompile(`(?i)^\s*(?:k|m|mn|mm|b|bn|tr|tỷ|tỉ|trăm)` + wordEnd)
	countAfter      = regexp.MustCompile(`(?i)^(?:\s*(?:/|-|–|to|đến|of(?: the| your)?|trong(?: số)?)\s*\d+)?[\s-]*(?:(?:` + adjectives + `)\s+){0,2}(?:` + countWords + `)` + wordEnd)
	scoreBefore     = regexp.MustCompile(`\d\s*/\s*$`)

	// "tỷ lệ" and "phần trăm" contain words that otherwise multiply a number.
	ratioWords  = regexp.MustCompile(`(?i)(?:tỷ|tỉ)\s+(?:lệ|trọng|suất|số|giá)|phần trăm`)
	largeWords  = regexp.MustCompile(`(?i)` + wordStart + `(?:hundreds?|thousands?|millions?|billions?|trillions?|grand|dozens?|eleven|twelve|(?:thir|four|fif|six|seven|eigh|nine)teen|(?:twen|thir|for|fif|six|seven|eigh|nine)ty|trăm|nghìn|ngàn|triệu|tỷ|tỉ|chục|mươi)` + wordEnd)
	spelledUnit = regexp.MustCompile(`(?i)` + wordStart + `(?:` + numberWords + `)[\s-]+(?:(?:us|u\.s\.)\s*)?(?:%|[$€£¥₫]|(?:` + currencyWords + `|đồng|percent|per cent|phần trăm)` + wordEnd + `)`)
	unitSpelled = regexp.MustCompile(`(?i)(?:[$€£¥₫]|` + wordStart + `(?:` + currencyWords + `))[\s:]+(?:` + numberWords + `)` + wordEnd)

	smallCount = decimal.NewFromInt(10)
	fullScore  = decimal.NewFromInt(100)
)

// known holds what the backend computed: amounts keep their sign, counts are whole numbers without a unit.
type known struct {
	amounts, counts, labels map[string]bool
	symbols                 []*regexp.Regexp
}

// readFacts takes values from data fields only: a sentence such as "short by 7.77" would lose the sign.
func readFacts(facts any) (*known, error) {
	raw, err := json.Marshal(facts)
	if err != nil {
		return nil, fmt.Errorf("encode facts: %w", err)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return nil, fmt.Errorf("decode facts: %w", err)
	}
	k := &known{amounts: map[string]bool{}, counts: map[string]bool{}, labels: map[string]bool{}}
	var symbols []string
	var walk func(key string, node any)
	walk = func(key string, node any) {
		switch v := node.(type) {
		case map[string]any:
			for name, child := range v {
				walk(name, child)
			}
		case []any:
			for _, child := range v {
				walk(key, child)
			}
		case json.Number:
			k.counts[v.String()] = true
		case string:
			switch {
			case key == "label":
				k.labels[strings.ToLower(v)] = true
			case key == "symbol":
				symbols = append(symbols, v)
			case decimalPattern.MatchString(v):
				n := decimal.RequireFromString(v)
				for _, r := range []decimal.Decimal{n, n.Round(0), n.Round(1), n.Round(2)} {
					k.amounts[canonical(r)] = true
				}
			}
		}
	}
	walk("", tree)
	sort.Slice(symbols, func(i, j int) bool { return len(symbols[i]) > len(symbols[j]) })
	for _, s := range symbols {
		if strings.IndexFunc(s, unicode.IsLetter) >= 0 {
			k.symbols = append(k.symbols, regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])`+regexp.QuoteMeta(s)+`($|[^\p{L}\p{N}])`))
		}
	}
	return k, nil
}

// canonical drops trailing zeros, so 12.50 equals 12.5.
func canonical(d decimal.Decimal) string { return decimal.RequireFromString(d.String()).String() }

// check rejects empty or oversized text, links, placeholders, jargon, unknown labels, and any number the facts do not contain.
func check(texts []string, facts any) error {
	k, err := readFacts(facts)
	if err != nil {
		return err
	}
	for _, text := range texts {
		if strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > maxOutputRunes {
			return fmt.Errorf("%w: empty or too long", ErrUnusable)
		}
		if linkPattern.MatchString(text) || strings.Contains(text, "[") {
			return fmt.Errorf("%w: contains a link or a placeholder", ErrUnusable)
		}
		text = norm.NFC.String(text)
		if jargonPattern.MatchString(text) {
			return fmt.Errorf("%w: uses a word the screens avoid", ErrUnusable)
		}
		if !k.accepts(text) {
			return fmt.Errorf("%w: contains a number or label the backend did not compute", ErrUnusable)
		}
	}
	return nil
}

func (k *known) accepts(text string) bool {
	for _, label := range labelPattern.FindAllString(text, -1) {
		if !k.labels[strings.ToLower(label)] {
			return false
		}
	}
	// Labels, symbols such as US30 and terms such as F1 carry digits that are not amounts.
	text = labelPattern.ReplaceAllString(text, "x")
	for _, symbol := range k.symbols {
		// Twice, because neighbours share the separator between them.
		text = symbol.ReplaceAllString(symbol.ReplaceAllString(text, "${1}x${2}"), "${1}x${2}")
	}
	text = termPattern.ReplaceAllString(text, "x")

	otherDigit := func(r rune) bool { return unicode.IsNumber(r) && (r < '0' || r > '9') }
	if strings.IndexFunc(text, otherDigit) >= 0 || ambiguousSpace.MatchString(text) ||
		largeWords.MatchString(ratioWords.ReplaceAllString(text, " ")) || spelledUnit.MatchString(text) || unitSpelled.MatchString(text) {
		return false
	}
	for _, at := range numberPattern.FindAllStringIndex(text, -1) {
		digits := strings.TrimRight(text[at[0]:at[1]], ",")
		if !k.acceptsNumber(text[:at[0]], digits, text[at[0]+len(digits):]) {
			return false
		}
	}
	return true
}

func (k *known) acceptsNumber(before, digits, after string) bool {
	if !plainNumber.MatchString(digits) || ambiguousDot.MatchString(digits) || multiplierAfter.MatchString(after) {
		return false
	}
	n := decimal.RequireFromString(strings.ReplaceAll(digits, ",", ""))
	if minusBefore.MatchString(before) || negativeBefore.MatchString(before) {
		n = n.Neg()
	}
	value, percent := canonical(n), percentAfter.MatchString(after)
	if k.amounts[value] || percent && declineBefore.MatchString(before) && k.amounts[canonical(n.Neg())] {
		return true
	}
	if percent || currencyAfter.MatchString(after) || currencyBefore.MatchString(before) || n.IsNegative() || !n.IsInteger() {
		return false
	}
	return k.counts[value] || n.LessThanOrEqual(smallCount) && countAfter.MatchString(after) ||
		n.Equal(fullScore) && scoreBefore.MatchString(before)
}
