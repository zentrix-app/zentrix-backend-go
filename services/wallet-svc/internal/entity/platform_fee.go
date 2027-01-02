package entity

import (
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

// PlatformFeeDefaultSymbol is the rate of every symbol without one of its own.
const PlatformFeeDefaultSymbol = "*"

const (
	PlatformLedgerFee          = "FEE"
	PlatformLedgerClawback     = "CLAWBACK"
	PlatformLedgerTransfer     = "TRANSFER"
	PlatformLedgerTransferVoid = "TRANSFER_VOID"
)

// PlatformFee is Zentrix's part of a trade: lots x rate rounded down, never more than the rebate. A cent lot is 1/100 of a lot.
func PlatformFee(rebateUsd, lots decimal.Decimal, rebateCurrency string, usdPerLot decimal.Decimal) decimal.Decimal {
	fee := lots.Mul(usdPerLot)
	if rebateCurrency == contracts.CurrencyUSC {
		fee = fee.Div(Hundred)
	}
	return decimal.Min(Truncate6(fee), rebateUsd)
}

// PlatformFeeRecall is the part of fee a recall gives back, when already was recalled before. It takes the difference of
// running totals, so recalls that add up to the whole rebate give back exactly the whole fee.
func PlatformFeeRecall(fee, rebateUsd, already, recall decimal.Decimal) decimal.Decimal {
	if !rebateUsd.IsPositive() {
		return decimal.Zero
	}
	upTo := func(recalled decimal.Decimal) decimal.Decimal { return Truncate6(fee.Mul(recalled).Div(rebateUsd)) }
	return upTo(already.Add(recall)).Sub(upTo(already))
}
