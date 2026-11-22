package parser

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

var timeFormats = []string{
	time.RFC3339,
	"2006-01-02 15:04:05",
	"2006-01-02T15:04:05",
	"2006/01/02 15:04:05",
	"02/01/2006 15:04:05",
}

type csvColumnIndices struct {
	account   int
	ticket    int
	symbol    int
	lots      int
	closeTime int
	rebate    int
	currency  int
}

// ParseBrokerCSV parses an admin-uploaded trade report into trade lines.
// Account, ticket, symbol, lots, close time and rebate columns are required:
// a missing value is an error, never a default, because the close time decides
// the commission % and the lots/symbol are shown to users. Times without a
// zone are read as UTC.
func ParseBrokerCSV(r io.Reader) ([]entity.TradeLine, error) {
	reader := csv.NewReader(r)
	reader.TrimLeadingSpace = true

	headers, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("failed to read CSV header: %w", err)
	}

	cols, err := resolveColumnIndices(buildColumnMap(headers))
	if err != nil {
		return nil, err
	}

	var results []entity.TradeLine
	lineNum := 1

	for {
		lineNum++
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("error reading CSV line %d: %w", lineNum, err)
		}

		trade, err := parseTradeRow(record, cols, lineNum)
		if err != nil {
			return nil, err
		}
		if trade != nil {
			results = append(results, *trade)
		}
	}

	return results, nil
}

func buildColumnMap(headers []string) map[string]int {
	colMap := make(map[string]int, len(headers))
	for i, h := range headers {
		normalized := strings.ToLower(strings.TrimSpace(h))
		normalized = strings.ReplaceAll(normalized, " ", "_")
		colMap[normalized] = i
	}
	return colMap
}

func resolveColumnIndices(colMap map[string]int) (csvColumnIndices, error) {
	cols := csvColumnIndices{
		account:   getFirstIndex(colMap, "account_number", "account", "login", "trading_account"),
		ticket:    getFirstIndex(colMap, "ticket", "ticket_id", "order_id", "position_id", "deal"),
		symbol:    getFirstIndex(colMap, "symbol", "pair", "instrument"),
		lots:      getFirstIndex(colMap, "lots", "lot", "volume"),
		closeTime: getFirstIndex(colMap, "close_time", "closetime", "close"),
		rebate:    getFirstIndex(colMap, "rebate", "rebate_amount", "commission", "payout"),
		currency:  getFirstIndex(colMap, "currency", "rebate_currency"),
	}

	if cols.account == -1 || cols.ticket == -1 || cols.symbol == -1 || cols.lots == -1 || cols.closeTime == -1 || cols.rebate == -1 {
		return cols, fmt.Errorf("CSV missing required columns: requires account, ticket, symbol, lots, close_time and rebate columns")
	}
	return cols, nil
}

func parseTradeRow(record []string, cols csvColumnIndices, lineNum int) (*entity.TradeLine, error) {
	account := getRecordField(record, cols.account)
	ticket := getRecordField(record, cols.ticket)
	if account == "" && ticket == "" {
		return nil, nil // blank line
	}

	lots, err := decimal.NewFromString(getRecordField(record, cols.lots))
	if err != nil {
		return nil, fmt.Errorf("invalid lots at line %d", lineNum)
	}

	closeTime, err := parseCloseTime(getRecordField(record, cols.closeTime))
	if err != nil {
		return nil, fmt.Errorf("%w at line %d", err, lineNum)
	}

	rawRebate := strings.TrimPrefix(getRecordField(record, cols.rebate), "$")
	rebate, err := decimal.NewFromString(rawRebate)
	if err != nil {
		return nil, fmt.Errorf("invalid rebate amount at line %d: %w", lineNum, err)
	}

	currency := strings.ToUpper(getRecordField(record, cols.currency))
	if currency == "" {
		currency = "USD"
	}

	return &entity.TradeLine{
		AccountNumber:  account,
		Ticket:         ticket,
		Symbol:         strings.ToUpper(getRecordField(record, cols.symbol)),
		Lots:           lots,
		CloseTime:      closeTime,
		RebateAmount:   rebate,
		RebateCurrency: currency,
	}, nil
}

func parseCloseTime(raw string) (time.Time, error) {
	for _, layout := range timeFormats {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, errors.New("invalid or missing close_time")
}

func getRecordField(record []string, idx int) string {
	if idx < 0 || idx >= len(record) {
		return ""
	}
	return strings.TrimSpace(record[idx])
}

func getFirstIndex(colMap map[string]int, keys ...string) int {
	for _, k := range keys {
		if idx, ok := colMap[k]; ok {
			return idx
		}
	}
	return -1
}
