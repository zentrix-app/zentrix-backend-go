package insight

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Short names such as "An" are also common words, so they match exactly, including case and diacritics.
const foldMinRunes = 4

// foldRune lowers a letter and drops its diacritics; a combining mark folds to nothing.
func foldRune(r rune) []rune {
	r = unicode.ToLower(r)
	if r == 'đ' {
		return []rune{'d'}
	}
	if r < utf8.RuneSelf {
		return []rune{r}
	}
	var out []rune
	for _, d := range norm.NFD.String(string(r)) {
		if !unicode.IsMark(d) {
			out = append(out, d)
		}
	}
	return out
}

func foldText(s string) string {
	var out strings.Builder
	for _, r := range s {
		out.WriteString(string(foldRune(r)))
	}
	return out.String()
}

// ContainsWord reports whether name appears in text as whole words.
func ContainsWord(text, name string) bool { return ReplaceWord(text, name, "") != text }

// ReplaceWord replaces whole-word occurrences of name; longer names also match without case or diacritics.
func ReplaceWord(text, name, with string) string {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	if n < 2 {
		return text
	}
	fold := func(r rune) []rune { return []rune{r} }
	if n >= foldMinRunes {
		fold = foldRune
	}
	var want []rune
	for _, r := range name {
		want = append(want, fold(r)...)
	}
	if len(want) == 0 {
		return text
	}
	src := []rune(text)
	isWord := func(i int) bool {
		return i >= 0 && i < len(src) && (unicode.IsLetter(src[i]) || unicode.IsDigit(src[i]) || unicode.IsMark(src[i]))
	}
	// match returns the end of a match that starts at i, or -1.
	match := func(i int) int {
		k := 0
		for ; i < len(src) && k < len(want); i++ {
			for _, r := range fold(src[i]) {
				if k == len(want) || r != want[k] {
					return -1
				}
				k++
			}
		}
		for i < len(src) && unicode.IsMark(src[i]) {
			i++
		}
		if k < len(want) || isWord(i) {
			return -1
		}
		return i
	}
	var out strings.Builder
	for i := 0; i < len(src); {
		if !isWord(i - 1) {
			if end := match(i); end >= 0 {
				out.WriteString(with)
				i = end
				continue
			}
		}
		out.WriteRune(src[i])
		i++
	}
	return out.String()
}
