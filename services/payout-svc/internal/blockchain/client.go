package blockchain

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"math/big"
	"sync"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

// DefaultRequiredConfirmations is the BSC block depth a payout needs before it is final.
const DefaultRequiredConfirmations int64 = 15

// ErrRejected means the network refused this exact transaction, so it can never be mined; it triggers a refund.
// Never return it for "already known", "nonce too low" or timeouts: those leave the outcome unknown.
var ErrRejected = errors.New("transaction rejected by the network")

// SignedTx is a transfer signed locally; its hash is known before it is broadcast.
type SignedTx struct {
	Hash string
	Raw  []byte
}

// Receipt is the on-chain state of a transaction.
type Receipt struct {
	Found        bool
	Success      bool
	BlockNumber  int64
	CurrentBlock int64
}

// PayoutRequest encapsulates the parameters needed to execute a payout.
type PayoutRequest struct {
	WithdrawalID uuid.UUID
	ToAddress    string
	GrossAmount  decimal.Decimal
	NetAmount    decimal.Decimal
	Fee          decimal.Decimal
	Expiry       *big.Int
}

type ChainClient interface {
	// SignTransfer signs a standard BEP-20 transfer; callers serialize signing across replicas (PayoutRepository.WithSignerLock).
	SignTransfer(ctx context.Context, toAddress string, amount decimal.Decimal) (*SignedTx, error)
	// SignPayout signs a payout via Vault contract allocateAndClaim, or falls back to SignTransfer.
	SignPayout(ctx context.Context, req PayoutRequest) (*SignedTx, error)
	Broadcast(ctx context.Context, tx *SignedTx) error
	GetReceipt(ctx context.Context, txHash string) (Receipt, error)
	GetHotWalletBalance(ctx context.Context) (nativeGas decimal.Decimal, usdtBalance decimal.Decimal, err error)
}

// MockChainClient simulates the chain for dev environments: a broadcast tx is mined in the next block.
type MockChainClient struct {
	logger        logger.Logger
	mu            sync.Mutex
	txBlocks      map[string]int64
	currentHeight int64
}

func NewMockChainClient(log logger.Logger) *MockChainClient {
	return &MockChainClient{
		logger:        log,
		txBlocks:      make(map[string]int64),
		currentHeight: 40000000,
	}
}

func (m *MockChainClient) SignTransfer(ctx context.Context, toAddress string, amount decimal.Decimal) (*SignedTx, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return &SignedTx{Hash: "0x" + hex.EncodeToString(b)}, nil
}

func (m *MockChainClient) SignPayout(ctx context.Context, req PayoutRequest) (*SignedTx, error) {
	return m.SignTransfer(ctx, req.ToAddress, req.NetAmount)
}

func (m *MockChainClient) Broadcast(ctx context.Context, tx *SignedTx) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.txBlocks[tx.Hash]; !ok {
		m.currentHeight++
		m.txBlocks[tx.Hash] = m.currentHeight
	}
	if m.logger != nil {
		m.logger.Info("MockChainClient: broadcast payout transaction", logger.String("tx_hash", tx.Hash))
	}
	return nil
}

func (m *MockChainClient) GetReceipt(ctx context.Context, txHash string) (Receipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.currentHeight += 2 // simulate block production between polls
	block, ok := m.txBlocks[txHash]
	if !ok {
		return Receipt{CurrentBlock: m.currentHeight}, nil
	}
	return Receipt{Found: true, Success: true, BlockNumber: block, CurrentBlock: m.currentHeight}, nil
}

func (m *MockChainClient) GetHotWalletBalance(ctx context.Context) (decimal.Decimal, decimal.Decimal, error) {
	return decimal.RequireFromString("3.5"), decimal.RequireFromString("50000"), nil
}
