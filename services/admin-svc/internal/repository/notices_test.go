package repository

import (
	"testing"
	"time"
)

func TestPeriodEnd(t *testing.T) {
	for cutoff, want := range map[string]string{
		"2027-01-02T00:00:00Z":             "hết ngày 01/01/2027",
		"2027-01-02T07:00:00+07:00":        "hết ngày 01/01/2027",
		"2027-01-02T03:05:30.123456Z":      "03:05 02/01/2027 (UTC)",
		"2027-01-02T00:00:00.000001Z":      "00:00 02/01/2027 (UTC)",
		"2027-01-02T10:05:30.123456+07:00": "03:05 02/01/2027 (UTC)",
	} {
		at, err := time.Parse(time.RFC3339Nano, cutoff)
		if err != nil {
			t.Fatal(err)
		}
		if got := periodEnd(at); got != want {
			t.Errorf("%s: got %q, want %q", cutoff, got, want)
		}
	}
}
