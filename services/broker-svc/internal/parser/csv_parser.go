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

// ParseBrokerCSV parses a standard Forex Broker IB CSV report into RawBrokerTrade records.
func ParseBrokerCSV(r io.Reader) ([]domain.RawBrokerTrade, error) {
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
	closeTimeIdx := getFirstIndex(colMap, "close_time", "closetime", "time", "date")
	rebateIdx := getFirstIndex(colMap, "rebate", "rebate_amount", "commission", "payout")
	currencyIdx := getFirstIndex(colMap, "currency", "rebate_currency")

	if accountIdx == -1 || ticketIdx == -1 || rebateIdx == -1 {
		return nil, fmt.Errorf("CSV missing required columns: requires account, ticket and rebate columns")
	}

	var results []domain.RawBrokerTrade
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

		account := strings.TrimSpace(record[accountIdx])
		ticket := strings.TrimSpace(record[ticketIdx])
		if account == "" || ticket == "" {
			continue // Skip blank lines
		}

		symbol := "XAUUSD"
		if symbolIdx != -1 && symbolIdx < len(record) {
			symbol = strings.ToUpper(strings.TrimSpace(record[symbolIdx]))
		}

		lots := decimal.NewFromFloat(1.0)
		if lotsIdx != -1 && lotsIdx < len(record) {
			if l, err := decimal.NewFromString(strings.TrimSpace(record[lotsIdx])); err == nil {
				lots = l
			}
		}

		var closeTime time.Time
		if closeTimeIdx != -1 && closeTimeIdx < len(record) {
			tStr := strings.TrimSpace(record[closeTimeIdx])
			for _, layout := range timeFormats {
				if t, err := time.Parse(layout, tStr); err == nil {
					closeTime = t
					break
				}
			}
		}
		if closeTime.IsZero() {
			closeTime = time.Now().UTC()
		}

		rawRebate := strings.TrimPrefix(strings.TrimSpace(record[rebateIdx]), "$")
		rebate, err := decimal.NewFromString(rawRebate)
		if err != nil {
			return nil, fmt.Errorf("invalid rebate amount at line %d: %w", lineNum, err)
		}

		currency := "USD"
		if currencyIdx != -1 && currencyIdx < len(record) {
			c := strings.ToUpper(strings.TrimSpace(record[currencyIdx]))
			if c != "" {
				currency = c
			}
		}

		results = append(results, domain.RawBrokerTrade{
			AccountNumber:  account,
			TicketID:       ticket,
			Symbol:         symbol,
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
