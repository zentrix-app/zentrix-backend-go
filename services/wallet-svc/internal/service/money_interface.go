package service

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
)

var ErrInvalidMoneyRequest = errors.New("invalid money request")

type IngestOrderCommand struct {
	TenantID, TenantUserID                 uuid.UUID
	ClientOrderID, ExchangeOrderID         string
	Market, Side, OrderType, Asset, Status string
	Quantity                               entity.Amount
	LimitPrice                             *entity.Amount
}

type RecordTradeFillCommand struct {
	TenantID, OrderID               uuid.UUID
	ExchangeFillID, Asset, FeeAsset string
	Quantity, Price, FeeAmount      entity.Amount
}

type IngestWithdrawalCommand struct {
	TenantID, TenantUserID                                                        uuid.UUID
	ClientWithdrawalID, ExchangeWithdrawalID, Asset, Destination, Network, Status string
	Amount                                                                        entity.Amount
}

// MoneyService records orders, fills, and withdrawals the exchange sends.
// The venue decides whether a trade is accepted; this service does not place
// orders or validate symbols.
type MoneyService interface {
	IngestOrder(context.Context, IngestOrderCommand) (*entity.Order, error)
	RecordTradeFill(context.Context, RecordTradeFillCommand) (*entity.TradeFill, error)
	IngestWithdrawal(context.Context, IngestWithdrawalCommand) (*entity.Withdrawal, error)
}
