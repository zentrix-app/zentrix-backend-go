package service

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// balanceDelta is what one movement added to each balance.
type balanceDelta struct{ available, pending, held decimal.Decimal }

// newLedger describes the movement that led to the updated wallet. The balances before it derive from the updated row, so
// an interleaved credit cannot skew them. Call it while the wallet is locked, so rows sort in chain order.
func newLedger(updated *entity.WalletAccount, ledgerType string, amount decimal.Decimal, delta balanceDelta, refType string, refID uuid.UUID) *entity.WalletLedger {
	return &entity.WalletLedger{
		ID:              uuid.New(),
		TenantID:        updated.TenantID,
		WalletAccountID: updated.ID,
		Type:            ledgerType,
		Amount:          amount,
		AvailableBefore: updated.AvailableBalance.Sub(delta.available),
		AvailableAfter:  updated.AvailableBalance,
		PendingBefore:   updated.PendingBalance.Sub(delta.pending),
		PendingAfter:    updated.PendingBalance,
		HeldBefore:      updated.HeldBalance.Sub(delta.held),
		HeldAfter:       updated.HeldBalance,
		ReferenceType:   refType,
		ReferenceID:     refID,
		CreatedAt:       time.Now().UTC(),
	}
}
