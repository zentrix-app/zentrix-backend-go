package parser_test

import (
	"strings"
	"testing"

	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/parser"
)

func TestParseBrokerCSV_Standard(t *testing.T) {
	csvData := `account_number,ticket,symbol,lots,close_time,rebate,currency
51234567,tx-001,XAUUSD,1.25,2026-10-10 14:30:00,10.00,USD
51234568,tx-002,EURUSD,0.50,2026-10-10 15:00:00,4.00,USD
`
	trades, err := parser.ParseBrokerCSV(strings.NewReader(csvData))
	if err != nil {
		t.Fatalf("expected no error parsing valid CSV, got: %v", err)
	}

	if len(trades) != 2 {
		t.Fatalf("expected 2 trades, got: %d", len(trades))
	}

	if trades[0].AccountNumber != "51234567" || trades[0].Ticket != "tx-001" {
		t.Errorf("unexpected trade 0: %+v", trades[0])
	}
	if trades[0].RebateAmount.String() != "10" {
		t.Errorf("expected rebate 10, got: %s", trades[0].RebateAmount.String())
	}
}

func TestParseBrokerCSV_MissingColumns(t *testing.T) {
	csvData := `random_header,another_col
123,456
`
	_, err := parser.ParseBrokerCSV(strings.NewReader(csvData))
	if err == nil {
		t.Fatalf("expected error for missing required columns, got nil")
	}
}

func TestParseBrokerCSV_WithDollarPrefix(t *testing.T) {
	csvData := `account_number,ticket,symbol,lots,close_time,rebate,currency
51234567,tx-100,GBPUSD,2.0,2026-10-10 16:00:00,$15.50,USD
`
	trades, err := parser.ParseBrokerCSV(strings.NewReader(csvData))
	if err != nil {
		t.Fatalf("expected no error parsing CSV with dollar prefix, got: %v", err)
	}

	if len(trades) != 1 {
		t.Fatalf("expected 1 trade, got: %d", len(trades))
	}

	if trades[0].RebateAmount.String() != "15.5" {
		t.Errorf("expected rebate 15.5, got: %s", trades[0].RebateAmount.String())
	}
}

func TestParseBrokerCSV_NeverInventsValues(t *testing.T) {
	cases := map[string]string{
		"missing close_time column": "account_number,ticket,symbol,lots,rebate\n51234567,tx-1,XAUUSD,1.25,10\n",
		"missing lots column":       "account_number,ticket,symbol,close_time,rebate\n51234567,tx-1,XAUUSD,2026-10-10 14:30:00,10\n",
		"empty close_time value":    "account_number,ticket,symbol,lots,close_time,rebate\n51234567,tx-1,XAUUSD,1.25,,10\n",
		"unparseable close_time":    "account_number,ticket,symbol,lots,close_time,rebate\n51234567,tx-1,XAUUSD,1.25,yesterday,10\n",
		"empty lots value":          "account_number,ticket,symbol,lots,close_time,rebate\n51234567,tx-1,XAUUSD,,2026-10-10 14:30:00,10\n",
	}
	for name, data := range cases {
		if _, err := parser.ParseBrokerCSV(strings.NewReader(data)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
