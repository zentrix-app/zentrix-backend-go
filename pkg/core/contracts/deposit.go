package contracts

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
)

// DepositAccount is the wallet brokers pay USDT to. Addresses are lower case.
type DepositAccount struct {
	ChainID  int64
	Token    string
	Treasury string
}

// Deposit is one confirmed token transfer to the treasury.
type Deposit struct {
	TxHash   string
	LogIndex int
	Block    int64
	At       time.Time
	From     string
	Amount   decimal.Decimal
}

// DepositScan is what one read of the chain found, up to and including block To.
type DepositScan struct {
	Deposits []Deposit
	To       int64
	// More is set while confirmed blocks after To are left to read.
	More bool
}

// DepositSource reads the treasury's incoming transfers (payout-svc).
type DepositSource interface {
	Account() DepositAccount
	// Scan reads the next blocks after after; 0 starts at the newest confirmed block and finds nothing.
	// A transfer may be returned again by a later scan.
	Scan(ctx context.Context, after int64) (DepositScan, error)
}
