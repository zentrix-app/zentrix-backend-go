package service

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository"
)

type moneyService struct {
	orders      repository.OrderRepository
	fills       repository.TradeFillRepository
	withdrawals repository.WithdrawalRepository
	tx          repository.TransactionManager
}

func NewMoneyService(
	orders repository.OrderRepository,
	fills repository.TradeFillRepository,
	withdrawals repository.WithdrawalRepository,
	tx repository.TransactionManager,
) MoneyService {
	return &moneyService{orders: orders, fills: fills, withdrawals: withdrawals, tx: tx}
}

func (s *moneyService) IngestOrder(ctx context.Context, command IngestOrderCommand) (*entity.Order, error) {
	if command.TenantID == uuid.Nil || command.TenantUserID == uuid.Nil ||
		(command.ExchangeOrderID == "" && command.ClientOrderID == "") ||
		command.Market == "" || command.Asset == "" || !command.Quantity.IsPositive() {
		return nil, ErrInvalidMoneyRequest
	}

	if command.ExchangeOrderID != "" {
		if existing, err := s.orders.FindByExchangeOrderID(ctx, command.TenantID, command.ExchangeOrderID); err == nil {
			return existing, nil
		} else if !errors.Is(err, repository.ErrNotFound) {
			return nil, err
		}
	}
	if command.ClientOrderID != "" {
		if existing, err := s.orders.FindByClientOrderID(ctx, command.TenantID, command.ClientOrderID); err == nil {
			return existing, nil
		} else if !errors.Is(err, repository.ErrNotFound) {
			return nil, err
		}
	}

	status := command.Status
	if status == "" {
		status = entity.OrderStatusSubmitted
	}
	clientOrderID := command.ClientOrderID
	if clientOrderID == "" {
		clientOrderID = command.ExchangeOrderID
	}

	order := &entity.Order{
		BaseEntity:      entity.BaseEntity{ID: uuid.New(), RowVersion: 1},
		TenantID:        command.TenantID,
		TenantUserID:    command.TenantUserID,
		ClientOrderID:   clientOrderID,
		ExchangeOrderID: command.ExchangeOrderID,
		Market:          command.Market,
		Side:            command.Side,
		OrderType:       command.OrderType,
		Asset:           command.Asset,
		Quantity:        command.Quantity,
		LimitPrice:      command.LimitPrice,
		Status:          status,
	}
	err := s.tx.WithinTransaction(ctx, func(txCtx context.Context) error {
		created, err := s.orders.Create(txCtx, order)
		if err != nil {
			return err
		}
		if !created {
			if command.ExchangeOrderID != "" {
				order, err = s.orders.FindByExchangeOrderID(txCtx, command.TenantID, command.ExchangeOrderID)
				return err
			}
			order, err = s.orders.FindByClientOrderID(txCtx, command.TenantID, clientOrderID)
			return err
		}
		return nil
	})
	return order, err
}

func (s *moneyService) RecordTradeFill(ctx context.Context, command RecordTradeFillCommand) (*entity.TradeFill, error) {
	if command.TenantID == uuid.Nil || command.OrderID == uuid.Nil || command.ExchangeFillID == "" ||
		!command.Quantity.IsPositive() || !command.Price.IsPositive() {
		return nil, ErrInvalidMoneyRequest
	}
	if fill, err := s.fills.FindByExchangeFillID(ctx, command.TenantID, command.ExchangeFillID); err == nil {
		return fill, nil
	} else if !errors.Is(err, repository.ErrNotFound) {
		return nil, err
	}

	fill := &entity.TradeFill{
		ImmutableEntity: entity.ImmutableEntity{ID: uuid.New(), RowVersion: 1},
		TenantID:        command.TenantID,
		OrderID:         command.OrderID,
		ExchangeFillID:  command.ExchangeFillID,
		Asset:           command.Asset,
		Quantity:        command.Quantity,
		Price:           command.Price,
		FeeAsset:        command.FeeAsset,
		FeeAmount:       command.FeeAmount,
	}
	err := s.tx.WithinTransaction(ctx, func(txCtx context.Context) error {
		if _, err := s.orders.FindByID(txCtx, command.TenantID, command.OrderID); err != nil {
			return err
		}
		created, err := s.fills.Create(txCtx, fill)
		if err != nil {
			return err
		}
		if !created {
			fill, err = s.fills.FindByExchangeFillID(txCtx, command.TenantID, command.ExchangeFillID)
			return err
		}
		order, err := s.orders.FindByID(txCtx, command.TenantID, command.OrderID)
		if err != nil {
			return err
		}
		order.Status = entity.OrderStatusFilled
		return s.orders.Update(txCtx, order)
	})
	return fill, err
}

func (s *moneyService) IngestWithdrawal(ctx context.Context, command IngestWithdrawalCommand) (*entity.Withdrawal, error) {
	if command.TenantID == uuid.Nil || command.TenantUserID == uuid.Nil ||
		(command.ExchangeWithdrawalID == "" && command.ClientWithdrawalID == "") ||
		command.Asset == "" || command.Destination == "" || !command.Amount.IsPositive() {
		return nil, ErrInvalidMoneyRequest
	}

	if command.ExchangeWithdrawalID != "" {
		if existing, err := s.withdrawals.FindByExchangeWithdrawalID(ctx, command.TenantID, command.ExchangeWithdrawalID); err == nil {
			return existing, nil
		} else if !errors.Is(err, repository.ErrNotFound) {
			return nil, err
		}
	}
	if command.ClientWithdrawalID != "" {
		if existing, err := s.withdrawals.FindByClientWithdrawalID(ctx, command.TenantID, command.ClientWithdrawalID); err == nil {
			return existing, nil
		} else if !errors.Is(err, repository.ErrNotFound) {
			return nil, err
		}
	}

	status := command.Status
	if status == "" {
		status = entity.WithdrawalStatusSubmitted
	}
	clientID := command.ClientWithdrawalID
	if clientID == "" {
		clientID = command.ExchangeWithdrawalID
	}

	withdrawal := &entity.Withdrawal{
		BaseEntity:           entity.BaseEntity{ID: uuid.New(), RowVersion: 1},
		TenantID:             command.TenantID,
		TenantUserID:         command.TenantUserID,
		ClientWithdrawalID:   clientID,
		ExchangeWithdrawalID: command.ExchangeWithdrawalID,
		Asset:                command.Asset,
		Amount:               command.Amount,
		Destination:          command.Destination,
		Network:              command.Network,
		Status:               status,
	}
	created, err := s.withdrawals.Create(ctx, withdrawal)
	if err != nil {
		return nil, err
	}
	if !created {
		if command.ExchangeWithdrawalID != "" {
			return s.withdrawals.FindByExchangeWithdrawalID(ctx, command.TenantID, command.ExchangeWithdrawalID)
		}
		return s.withdrawals.FindByClientWithdrawalID(ctx, command.TenantID, clientID)
	}
	return withdrawal, nil
}
