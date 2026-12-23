package database

import (
	"slices"
	"testing"
)

func TestNoTransactionStatements(t *testing.T) {
	for _, tc := range []struct {
		body string
		want []string
		ok   bool
	}{
		{"SELECT 1;\n-- migrate:no-transaction\n", nil, false},
		{"-- migrate:no-transaction\nSELECT 1;\n", []string{"SELECT 1;\n"}, true},
		{"-- migrate:no-transaction\nSELECT 1;\n-- migrate:next\nSELECT 2;\n", []string{"SELECT 1;", "SELECT 2;\n"}, true},
	} {
		got, ok := noTransactionStatements(tc.body)
		if ok != tc.ok || !slices.Equal(got, tc.want) {
			t.Errorf("%q = %q, %v", tc.body, got, ok)
		}
	}
}
