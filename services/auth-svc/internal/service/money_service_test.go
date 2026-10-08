package service

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/entity"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/repository"
)

type fakeTransaction struct{}

func (fakeTransaction) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type fakeOrderRepository struct {
	byClient   map[string]*entity.Order
	byExchange map[string]*entity.Order
	byID       map[uuid.UUID]*entity.Order
}

func newFakeOrderRepository() *fakeOrderRepository {
	return &fakeOrderRepository{
		byClient:   map[string]*entity.Order{},
		byExchange: map[string]*entity.Order{},
		byID:       map[uuid.UUID]*entity.Order{},
	}
}

func (f *fakeOrderRepository) key(tenantID uuid.UUID, id string) string {
	return tenantID.String() + ":" + id
}

func (f *fakeOrderRepository) Create(_ context.Context, order *entity.Order) (bool, error) {
	clientKey := f.key(order.TenantID, order.ClientOrderID)
	if _, exists := f.byClient[clientKey]; exists {
		return false, nil
	}
	if order.ExchangeOrderID != "" {
		if _, exists := f.byExchange[f.key(order.TenantID, order.ExchangeOrderID)]; exists {
			return false, nil
		}
		f.byExchange[f.key(order.TenantID, order.ExchangeOrderID)] = order
	}
	f.byClient[clientKey] = order
	f.byID[order.ID] = order
	return true, nil
}

func (f *fakeOrderRepository) FindByID(_ context.Context, tenantID, id uuid.UUID) (*entity.Order, error) {
	order, ok := f.byID[id]
	if !ok || order.TenantID != tenantID {
		return nil, repository.ErrNotFound
	}
	return order, nil
}

func (f *fakeOrderRepository) FindByClientOrderID(_ context.Context, tenantID uuid.UUID, clientOrderID string) (*entity.Order, error) {
	order, ok := f.byClient[f.key(tenantID, clientOrderID)]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return order, nil
}

func (f *fakeOrderRepository) FindByExchangeOrderID(_ context.Context, tenantID uuid.UUID, exchangeOrderID string) (*entity.Order, error) {
	order, ok := f.byExchange[f.key(tenantID, exchangeOrderID)]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return order, nil
}

func (*fakeOrderRepository) Update(context.Context, *entity.Order) error { return nil }

type fakeWithdrawalRepository struct {
	byClient   map[string]*entity.Withdrawal
	byExchange map[string]*entity.Withdrawal
	byID       map[uuid.UUID]*entity.Withdrawal
}

func newFakeWithdrawalRepository() *fakeWithdrawalRepository {
	return &fakeWithdrawalRepository{
		byClient:   map[string]*entity.Withdrawal{},
		byExchange: map[string]*entity.Withdrawal{},
		byID:       map[uuid.UUID]*entity.Withdrawal{},
	}
}

func (f *fakeWithdrawalRepository) key(tenantID uuid.UUID, id string) string {
	return tenantID.String() + ":" + id
}

func (f *fakeWithdrawalRepository) Create(_ context.Context, withdrawal *entity.Withdrawal) (bool, error) {
	clientKey := f.key(withdrawal.TenantID, withdrawal.ClientWithdrawalID)
	if _, exists := f.byClient[clientKey]; exists {
		return false, nil
	}
	if withdrawal.ExchangeWithdrawalID != "" {
		if _, exists := f.byExchange[f.key(withdrawal.TenantID, withdrawal.ExchangeWithdrawalID)]; exists {
			return false, nil
		}
		f.byExchange[f.key(withdrawal.TenantID, withdrawal.ExchangeWithdrawalID)] = withdrawal
	}
	f.byClient[clientKey] = withdrawal
	f.byID[withdrawal.ID] = withdrawal
	return true, nil
}

func (f *fakeWithdrawalRepository) FindByID(_ context.Context, tenantID, id uuid.UUID) (*entity.Withdrawal, error) {
	withdrawal, ok := f.byID[id]
	if !ok || withdrawal.TenantID != tenantID {
		return nil, repository.ErrNotFound
	}
	return withdrawal, nil
}

func (f *fakeWithdrawalRepository) FindByClientWithdrawalID(_ context.Context, tenantID uuid.UUID, clientWithdrawalID string) (*entity.Withdrawal, error) {
	withdrawal, ok := f.byClient[f.key(tenantID, clientWithdrawalID)]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return withdrawal, nil
}

func (f *fakeWithdrawalRepository) FindByExchangeWithdrawalID(_ context.Context, tenantID uuid.UUID, exchangeWithdrawalID string) (*entity.Withdrawal, error) {
	withdrawal, ok := f.byExchange[f.key(tenantID, exchangeWithdrawalID)]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return withdrawal, nil
}

func (*fakeWithdrawalRepository) Update(context.Context, *entity.Withdrawal) error { return nil }

type fakeFillRepository struct {
	byExchange map[string]*entity.TradeFill
}

func (f *fakeFillRepository) Create(_ context.Context, fill *entity.TradeFill) (bool, error) {
	key := fill.TenantID.String() + ":" + fill.ExchangeFillID
	if _, exists := f.byExchange[key]; exists {
		return false, nil
	}
	f.byExchange[key] = fill
	return true, nil
}

func (f *fakeFillRepository) FindByExchangeFillID(_ context.Context, tenantID uuid.UUID, exchangeFillID string) (*entity.TradeFill, error) {
	fill, ok := f.byExchange[tenantID.String()+":"+exchangeFillID]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return fill, nil
}

func TestIngestOrderIsIdempotent(t *testing.T) {
	orders := newFakeOrderRepository()
	svc := NewMoneyService(orders, &fakeFillRepository{byExchange: map[string]*entity.TradeFill{}}, newFakeWithdrawalRepository(), fakeTransaction{})
	command := IngestOrderCommand{
		TenantID: uuid.New(), TenantUserID: uuid.New(), ExchangeOrderID: "ex-1",
		ClientOrderID: "cli-1", Market: "BTCUSDT", Side: "BUY", OrderType: "MARKET",
		Asset: "USDT", Quantity: entity.Amount("100"), Status: entity.OrderStatusSubmitted,
	}

	first, err := svc.IngestOrder(context.Background(), command)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.IngestOrder(context.Background(), command)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Fatalf("duplicate ingest created two orders: %s / %s", first.ID, second.ID)
	}
}

func TestRecordTradeFillIsIdempotent(t *testing.T) {
	orders := newFakeOrderRepository()
	fills := &fakeFillRepository{byExchange: map[string]*entity.TradeFill{}}
	svc := NewMoneyService(orders, fills, newFakeWithdrawalRepository(), fakeTransaction{})
	order, err := svc.IngestOrder(context.Background(), IngestOrderCommand{
		TenantID: uuid.New(), TenantUserID: uuid.New(), ExchangeOrderID: "ex-2",
		Market: "BTCUSDT", Side: "BUY", OrderType: "LIMIT", Asset: "USDT",
		Quantity: entity.Amount("50"),
	})
	if err != nil {
		t.Fatal(err)
	}

	command := RecordTradeFillCommand{
		TenantID: order.TenantID, OrderID: order.ID, ExchangeFillID: "fill-1",
		Asset: "BTC", Quantity: entity.Amount("0.001"), Price: entity.Amount("50000"),
		FeeAsset: "USDT", FeeAmount: entity.Amount("0.1"),
	}
	first, err := svc.RecordTradeFill(context.Background(), command)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.RecordTradeFill(context.Background(), command)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Fatalf("duplicate fill created two records: %s / %s", first.ID, second.ID)
	}
}

func TestIngestWithdrawalIsIdempotent(t *testing.T) {
	withdrawals := newFakeWithdrawalRepository()
	svc := NewMoneyService(newFakeOrderRepository(), &fakeFillRepository{byExchange: map[string]*entity.TradeFill{}}, withdrawals, fakeTransaction{})
	command := IngestWithdrawalCommand{
		TenantID: uuid.New(), TenantUserID: uuid.New(), ExchangeWithdrawalID: "wd-1",
		ClientWithdrawalID: "cli-wd-1", Asset: "USDT", Amount: entity.Amount("100"),
		Destination: "TXYZ", Network: "TRC20", Status: entity.WithdrawalStatusSubmitted,
	}

	first, err := svc.IngestWithdrawal(context.Background(), command)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.IngestWithdrawal(context.Background(), command)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Fatalf("duplicate ingest created two withdrawals: %s / %s", first.ID, second.ID)
	}
}
