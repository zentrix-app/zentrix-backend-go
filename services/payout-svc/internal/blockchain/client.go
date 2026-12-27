package blockchain

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"math/big"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

// DefaultRequiredConfirmations is the BSC block depth a payout needs before it is final.
const DefaultRequiredConfirmations int64 = 15

// SignedTx is a transfer signed locally; its hash is known before it is broadcast.
type SignedTx struct {
	Hash string
	Raw  []byte
	// Vault is the only contract that can pay with this transaction.
	Vault Vault
}

// Vault identifies a payout vault: the same address on another chain is another contract.
type Vault struct {
	ChainID int64
	Address common.Address
}

// Receipt is the on-chain state of a transaction.
type Receipt struct {
	Found        bool
	Success      bool
	BlockNumber  int64
	CurrentBlock int64
	// Payouts are the PaidOut events of any contract in this transaction; callers must check PaidOut.Vault.
	Payouts []PaidOut
}

// PaidOut is one payout event, in units of the configured token.
type PaidOut struct {
	Vault       Vault
	PayoutID    common.Hash
	Recipient   common.Address
	GrossAmount decimal.Decimal
	NetAmount   decimal.Decimal
}

// PayoutID is the vault's id of a withdrawal; the vault pays each id at most once.
func PayoutID(withdrawalID uuid.UUID) common.Hash { return crypto.Keccak256Hash(withdrawalID[:]) }

// PayoutRequest encapsulates the parameters needed to execute a payout.
type PayoutRequest struct {
	WithdrawalID uuid.UUID
	ToAddress    string
	GrossAmount  decimal.Decimal
	NetAmount    decimal.Decimal
	Fee          decimal.Decimal
	Expiry       *big.Int
}

// ErrUnpayable marks a payout that can never be signed; any other SignPayout error may pass on a later try.
var ErrUnpayable = errors.New("payout can never be signed")

type ChainClient interface {
	// SignTransfer signs a standard BEP-20 transfer; callers serialize signing across replicas (PayoutRepository.WithSignerLock).
	SignTransfer(ctx context.Context, toAddress string, amount decimal.Decimal) (*SignedTx, error)
	// SignPayout signs a payout via Vault contract allocateAndClaim.
	SignPayout(ctx context.Context, req PayoutRequest) (*SignedTx, error)
	// Vault is the vault that new payouts are signed for.
	Vault() Vault
	// Broadcast refuses a transaction signed for another vault or chain; its errors never prove that the transaction cannot be mined: another node may still relay it.
	Broadcast(ctx context.Context, tx *SignedTx) error
	// GetReceipt reports Found=false also when the node pruned the receipt; only VaultPaid settles a missing one.
	GetReceipt(ctx context.Context, txHash string) (Receipt, error)
	// VaultPaid asks the vault the payout was signed for, as of the block that is confirmations deep, whether it paid this withdrawal.
	// asOf is that block's time: when it is past the signed deadline, an unpaid answer is final.
	VaultPaid(ctx context.Context, vault Vault, withdrawalID uuid.UUID, confirmations int64) (paid bool, asOf time.Time, err error)
	// VaultPaused reports whether the vault refuses every payout right now.
	VaultPaused(ctx context.Context) (bool, error)
	// VaultAvailable is what the vault can still pay, as of the latest block; signed payouts not mined yet are still in it.
	VaultAvailable(ctx context.Context) (decimal.Decimal, error)
	// VaultDailyRemaining is what the vault's own daily limit still allows, by the time of the latest block.
	VaultDailyRemaining(ctx context.Context) (decimal.Decimal, error)
	// IsSanctioned asks the sanctions oracle; always false when none is configured.
	IsSanctioned(ctx context.Context, address common.Address) (bool, error)
	GetHotWalletBalance(ctx context.Context) (nativeGas decimal.Decimal, usdtBalance decimal.Decimal, err error)
}

// MockChainClient simulates the chain for dev environments: a broadcast tx is mined in the next block.
type MockChainClient struct {
	logger        logger.Logger
	mu            sync.Mutex
	txBlocks      map[string]int64
	payouts       map[string]PaidOut
	currentHeight int64
}

// mockVault is on the local dev chain, so a mock payout is never looked up on a real one.
var mockVault = Vault{ChainID: 31337, Address: common.HexToAddress("0x000000000000000000000000000000000000dEaD")}

func (m *MockChainClient) Vault() Vault { return mockVault }

func NewMockChainClient(log logger.Logger) *MockChainClient {
	return &MockChainClient{
		logger:        log,
		txBlocks:      make(map[string]int64),
		payouts:       make(map[string]PaidOut),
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
	tx, err := m.SignTransfer(ctx, req.ToAddress, req.NetAmount)
	if err != nil {
		return nil, err
	}
	tx.Vault = mockVault
	m.mu.Lock()
	defer m.mu.Unlock()
	m.payouts[tx.Hash] = PaidOut{mockVault, PayoutID(req.WithdrawalID), common.HexToAddress(req.ToAddress), req.GrossAmount, req.NetAmount}
	return tx, nil
}

func (m *MockChainClient) Broadcast(ctx context.Context, tx *SignedTx) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.txBlocks[tx.Hash]; !ok {
		m.currentHeight++
		m.txBlocks[tx.Hash] = m.currentHeight
	}
	if m.logger != nil {
		m.logger.WithContext(ctx).Info("MockChainClient: broadcast payout transaction", logger.String("tx_hash", tx.Hash))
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
	r := Receipt{Found: true, Success: true, BlockNumber: block, CurrentBlock: m.currentHeight}
	if paid, ok := m.payouts[txHash]; ok {
		r.Payouts = []PaidOut{paid}
	}
	return r, nil
}

func (m *MockChainClient) VaultPaid(_ context.Context, _ Vault, withdrawalID uuid.UUID, _ int64) (bool, time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for hash, p := range m.payouts {
		if _, mined := m.txBlocks[hash]; mined && p.PayoutID == PayoutID(withdrawalID) {
			return true, time.Now().UTC(), nil
		}
	}
	return false, time.Now().UTC(), nil
}

func (m *MockChainClient) GetHotWalletBalance(ctx context.Context) (decimal.Decimal, decimal.Decimal, error) {
	return decimal.RequireFromString("3.5"), mockVaultFunds, nil
}

var mockVaultFunds = decimal.NewFromInt(50000)

func (m *MockChainClient) VaultPaused(context.Context) (bool, error) { return false, nil }

func (m *MockChainClient) VaultAvailable(context.Context) (decimal.Decimal, error) {
	return mockVaultFunds, nil
}

func (m *MockChainClient) VaultDailyRemaining(context.Context) (decimal.Decimal, error) {
	return mockVaultFunds, nil
}

func (m *MockChainClient) IsSanctioned(context.Context, common.Address) (bool, error) {
	return false, nil
}
