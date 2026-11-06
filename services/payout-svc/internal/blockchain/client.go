package blockchain

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"sync/atomic"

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

	currentNonce     uint64
	txNonces         map[string]uint64
	sendCalls        int64
	inFlight         int32
	rejectConcurrent bool
}

func NewMockChainClient(log logger.Logger) *MockChainClient {
	return &MockChainClient{
		logger:        log,
		txBlocks:      make(map[string]int64),
		txNonces:      make(map[string]uint64),
		currentHeight: 40000000,
		currentNonce:  0,
	}
}

func (m *MockChainClient) SetRejectConcurrent(reject bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rejectConcurrent = reject
}

func (m *MockChainClient) GetSendCalls() int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.sendCalls
}

func (m *MockChainClient) GetCurrentNonce() uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.currentNonce
}

func (m *MockChainClient) GetTxNonce(txHash string) (uint64, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n, ok := m.txNonces[txHash]
	return n, ok
}

func (m *MockChainClient) SendToken(ctx context.Context, toAddress string, amount decimal.Decimal) (string, error) {
	inFlight := atomic.AddInt32(&m.inFlight, 1)
	defer atomic.AddInt32(&m.inFlight, -1)

	m.mu.Lock()
	if m.rejectConcurrent && inFlight > 1 {
		m.mu.Unlock()
		return "", fmt.Errorf("EVM nonce collision: concurrent transaction broadcast detected")
	}

	m.sendCalls++
	m.currentNonce++
	assignedNonce := m.currentNonce
	m.currentHeight += 1

	bytes := make([]byte, 32)
	_, _ = rand.Read(bytes)
	txHash := "0x" + hex.EncodeToString(bytes)

	m.txBlocks[txHash] = m.currentHeight
	m.txNonces[txHash] = assignedNonce
	m.mu.Unlock()

	if m.logger != nil {
		m.logger.Info("MockChainClient: broadcast token payout transaction",
			logger.String("to", toAddress),
			logger.String("amount", amount.String()),
			logger.String("tx_hash", txHash),
			logger.Any("nonce", assignedNonce),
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
