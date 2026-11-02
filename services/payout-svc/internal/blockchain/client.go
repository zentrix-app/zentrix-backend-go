package blockchain

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

const (
	// DefaultRequiredConfirmations defines the default confirmation block depth required on BNB Smart Chain.
	DefaultRequiredConfirmations int64 = 15
)

type ChainClient interface {
	SendToken(ctx context.Context, toAddress string, amount decimal.Decimal) (txHash string, err error)
	GetTransactionReceipt(ctx context.Context, txHash string) (confirmed bool, success bool, blockNumber int64, currentBlock int64, err error)
	GetHotWalletBalance(ctx context.Context) (nativeGas decimal.Decimal, usdtBalance decimal.Decimal, err error)
}

// MockChainClient simulates blockchain interaction for testing and dev environments.
type MockChainClient struct {
	logger        logger.Logger
	mu            sync.RWMutex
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

func (m *MockChainClient) SendToken(ctx context.Context, toAddress string, amount decimal.Decimal) (string, error) {
	bytes := make([]byte, 32)
	_, _ = rand.Read(bytes)
	txHash := "0x" + hex.EncodeToString(bytes)

	m.mu.Lock()
	m.currentHeight += 1
	m.txBlocks[txHash] = m.currentHeight
	m.mu.Unlock()

	if m.logger != nil {
		m.logger.Info("MockChainClient: broadcast token payout transaction",
			logger.String("to", toAddress),
			logger.String("amount", amount.String()),
			logger.String("tx_hash", txHash),
		)
	}

	return txHash, nil
}

func (m *MockChainClient) GetTransactionReceipt(ctx context.Context, txHash string) (confirmed bool, success bool, blockNumber int64, currentBlock int64, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Simulate chain block progression
	m.currentHeight += 2

	txBlock, exists := m.txBlocks[txHash]
	if !exists {
		return false, false, 0, m.currentHeight, fmt.Errorf("transaction not found")
	}

	confs := m.currentHeight - txBlock
	if confs >= DefaultRequiredConfirmations {
		return true, true, txBlock, m.currentHeight, nil
	}

	return false, true, txBlock, m.currentHeight, nil
}

func (m *MockChainClient) GetHotWalletBalance(ctx context.Context) (decimal.Decimal, decimal.Decimal, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	// Simulated balance: 3.5 BNB gas and 50,000 USDT liquidity
	return decimal.NewFromFloat(3.500000), decimal.NewFromFloat(50000.000000), nil
}

// AdvanceBlocks simulates passage of blocks for fast unit testing.
func (m *MockChainClient) AdvanceBlocks(count int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.currentHeight += count
}
