package webhook

import "testing"

// The expected value comes from: printf '1700000000.{"id":"1"}' | openssl dgst -sha256 -hmac whsec_test
func TestSignMatchesAnIndependentHMAC(t *testing.T) {
	const want = "sha256=11bf4466ea17c3df3fd743af0b435368e16b7a05eb8eced85e8c4670767bdec5"
	if got := Sign("whsec_test", "1700000000", []byte(`{"id":"1"}`)); got != want {
		t.Errorf("Sign = %s, want %s", got, want)
	}
}
