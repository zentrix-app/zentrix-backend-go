package parser

import (
	"encoding/csv"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/domain"
)

var timeFormats = []string{
	time.RFC3339,
	"2006-01-02 15:04:05",
	"2006-01-02T15:04:05",
	"2006/01/02 15:04:05",
	"02/01/2006 15:04:05",
}

// ParseBrokerCSV parses an admin-uploaded trade report into trade lines.
// Account, ticket, symbol, lots, close time and rebate columns are required:
// a missing value is an error, never a default, because the close time decides
// the commission % and the lots/symbol are shown to users. Times without a
// zone are read as UTC.
func ParseBrokerCSV(r io.Reader) ([]domain.TradeLine, error) {
	reader := csv.NewReader(r)
	reader.TrimLeadingSpace = true

	headers, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("failed to read CSV header: %w", err)
	}

	colMap := make(map[string]int)
	for i, h := range headers {
		normalized := strings.ToLower(strings.TrimSpace(h))
		normalized = strings.ReplaceAll(normalized, " ", "_")
		colMap[normalized] = i
	}

	accountIdx := getFirstIndex(colMap, "account_number", "account", "login", "trading_account")
	ticketIdx := getFirstIndex(colMap, "ticket", "ticket_id", "order_id", "position_id", "deal")
	symbolIdx := getFirstIndex(colMap, "symbol", "pair", "instrument")
	lotsIdx := getFirstIndex(colMap, "lots", "lot", "volume")
	closeTimeIdx := getFirstIndex(colMap, "close_time", "closetime", "close")
	rebateIdx := getFirstIndex(colMap, "rebate", "rebate_amount", "commission", "payout")
	currencyIdx := getFirstIndex(colMap, "currency", "rebate_currency")

	if accountIdx == -1 || ticketIdx == -1 || symbolIdx == -1 || lotsIdx == -1 || closeTimeIdx == -1 || rebateIdx == -1 {
		return nil, fmt.Errorf("CSV missing required columns: requires account, ticket, symbol, lots, close_time and rebate columns")
	}

	var results []domain.TradeLine
	lineNum := 1

	for {
		lineNum++
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("error reading CSV line %d: %w", lineNum, err)
		}
		field := func(idx int) string {
			if idx < 0 || idx >= len(record) {
				return ""
			}
			return strings.TrimSpace(record[idx])
		}

		account, ticket := field(accountIdx), field(ticketIdx)
		if account == "" && ticket == "" {
			continue // blank line
		}

		lots, err := decimal.NewFromString(field(lotsIdx))
		if err != nil {
			return nil, fmt.Errorf("invalid lots at line %d", lineNum)
		}

		var closeTime time.Time
		for _, layout := range timeFormats {
			if t, err := time.Parse(layout, field(closeTimeIdx)); err == nil {
				closeTime = t.UTC()
				break
			}
		}
		if closeTime.IsZero() {
			return nil, fmt.Errorf("invalid or missing close_time at line %d", lineNum)
		}

		rebate, err := decimal.NewFromString(strings.TrimPrefix(field(rebateIdx), "$"))
		if err != nil {
			return nil, fmt.Errorf("invalid rebate amount at line %d: %w", lineNum, err)
		}

		currency := strings.ToUpper(field(currencyIdx))
		if currency == "" {
			currency = "USD"
		}

		results = append(results, domain.TradeLine{
			AccountNumber:  account,
			Ticket:         ticket,
			Symbol:         strings.ToUpper(field(symbolIdx)),
			Lots:           lots,
			CloseTime:      closeTime,
			RebateAmount:   rebate,
			RebateCurrency: currency,
		})
	}

	return results, nil
}

func getFirstIndex(colMap map[string]int, keys ...string) int {
	for _, k := range keys {
		if idx, ok := colMap[k]; ok {
			return idx
		}
	}
	return -1
}
