package blockchain

import (
	"context"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

// mockEVMClient implements EVMClient for isolated unit testing.
type mockEVMClient struct {
	receiptFn      func(ctx context.Context, txHash common.Hash) (*types.Receipt, error)
	blockNumberFn  func(ctx context.Context) (uint64, error)
	sendTxFn       func(ctx context.Context, tx *types.Transaction) error
	pendingNonceFn func(ctx context.Context, account common.Address) (uint64, error)
	gasPriceFn     func(ctx context.Context) (*big.Int, error)
	balanceAtFn    func(ctx context.Context, account common.Address, blockNumber *big.Int) (*big.Int, error)
	callContractFn func(ctx context.Context, msg ethereum.CallMsg, blockNumber *big.Int) ([]byte, error)
	chainIDFn      func(ctx context.Context) (*big.Int, error)
}

func (m *mockEVMClient) TransactionReceipt(ctx context.Context, txHash common.Hash) (*types.Receipt, error) {
	if m.receiptFn != nil {
		return m.receiptFn(ctx, txHash)
	}
	return &types.Receipt{
		Status:      types.ReceiptStatusSuccessful,
		BlockNumber: big.NewInt(12345),
	}, nil
}

func (m *mockEVMClient) BlockNumber(ctx context.Context) (uint64, error) {
	if m.blockNumberFn != nil {
		return m.blockNumberFn(ctx)
	}
	return 12365, nil // 20 confirmations > 15
}

func (m *mockEVMClient) SendTransaction(ctx context.Context, tx *types.Transaction) error {
	if m.sendTxFn != nil {
		return m.sendTxFn(ctx, tx)
	}
	return nil
}

func (m *mockEVMClient) PendingNonceAt(ctx context.Context, account common.Address) (uint64, error) {
	if m.pendingNonceFn != nil {
		return m.pendingNonceFn(ctx, account)
	}
	return 5, nil
}

func (m *mockEVMClient) SuggestGasPrice(ctx context.Context) (*big.Int, error) {
	if m.gasPriceFn != nil {
		return m.gasPriceFn(ctx)
	}
	return big.NewInt(3000000000), nil // 3 gwei
}

func (m *mockEVMClient) BalanceAt(ctx context.Context, account common.Address, blockNumber *big.Int) (*big.Int, error) {
	if m.balanceAtFn != nil {
		return m.balanceAtFn(ctx, account, blockNumber)
	}
	// 2.5 BNB = 2.5 * 10^18 wei
	b, _ := new(big.Int).SetString("2500000000000000000", 10)
	return b, nil
}

func (m *mockEVMClient) CallContract(ctx context.Context, msg ethereum.CallMsg, blockNumber *big.Int) ([]byte, error) {
	if m.callContractFn != nil {
		return m.callContractFn(ctx, msg, blockNumber)
	}
	// 50,000 USDT = 50,000 * 10^18 wei
	b, _ := new(big.Int).SetString("50000000000000000000000", 10)
	return common.LeftPadBytes(b.Bytes(), 32), nil
}

func (m *mockEVMClient) ChainID(ctx context.Context) (*big.Int, error) {
	if m.chainIDFn != nil {
		return m.chainIDFn(ctx)
	}
	return big.NewInt(56), nil
}

func testKeyAndAddress(t *testing.T) (string, common.Address) {
	t.Helper()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	keyBytes := crypto.FromECDSA(key)
	addr := crypto.PubkeyToAddress(key.PublicKey)
	return common.Bytes2Hex(keyBytes), addr
}

func TestBscChainClient_MathConversions(t *testing.T) {
	// 1. Decimal to BigInt
	amt := decimal.RequireFromString("123.456789")
	bi := DecimalToBigInt(amt, 18)
	expectedWei, _ := new(big.Int).SetString("123456789000000000000", 10)
	if bi.Cmp(expectedWei) != 0 {
		t.Fatalf("expected wei %s, got %s", expectedWei.String(), bi.String())
	}

	// 2. BigInt to Decimal round trip
	dec := BigIntToDecimal(bi, 18)
	if !dec.Equal(amt) {
		t.Fatalf("expected decimal %s, got %s", amt.String(), dec.String())
	}

	// 3. Nil BigInt returns zero decimal
	zeroDec := BigIntToDecimal(nil, 18)
	if !zeroDec.IsZero() {
		t.Errorf("expected zero decimal for nil big.Int")
	}
}

func TestBscChainClient_NewClientValidation(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	usdtAddr := "0x55d398326f99059fF775485246999027B3197955"

	// Missing RPC URL
	_, err := NewBscChainClient(BscConfig{RPCURL: ""}, nil)
	if err == nil {
		t.Error("expected error for empty RPC URL")
	}

	// Nil EVMClient
	_, err = NewBscChainClientWithEVM(nil, BscConfig{}, nil)
	if err == nil {
		t.Error("expected error for nil EVM client")
	}

	// Invalid private key
	_, err = NewBscChainClientWithEVM(&mockEVMClient{}, BscConfig{
		HotWalletPrivateKey: "invalid-key",
		USDTContractAddress: usdtAddr,
	}, nil)
	if err == nil {
		t.Error("expected error for invalid private key")
	}

	// Invalid USDT contract address
	_, err = NewBscChainClientWithEVM(&mockEVMClient{}, BscConfig{
		HotWalletPrivateKey: privHex,
		USDTContractAddress: "invalid-address",
	}, nil)
	if err == nil {
		t.Error("expected error for invalid USDT contract address")
	}

	// Success constructor
	client, err := NewBscChainClientWithEVM(&mockEVMClient{}, BscConfig{
		HotWalletPrivateKey: privHex,
		USDTContractAddress: usdtAddr,
		ChainID:             big.NewInt(56),
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if client.HotWalletAddress() == (common.Address{}) {
		t.Error("expected non-zero hot wallet address")
	}
}

func TestBscChainClient_SignTransfer(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	usdtAddr := "0x55d398326f99059fF775485246999027B3197955"
	evm := &mockEVMClient{}

	client, err := NewBscChainClientWithEVM(evm, BscConfig{
		HotWalletPrivateKey: privHex,
		USDTContractAddress: usdtAddr,
		ChainID:             big.NewInt(56),
	}, logger.NewNopLogger())
	if err != nil {
		t.Fatalf("create client: %v", err)
	}

	recipient := "0x70997970C51812dc3A010C7d01b50e0d17dc79C8"
	amount := decimal.RequireFromString("99.800000")

	// Invalid recipient
	_, err = client.SignTransfer(context.Background(), "invalid-addr", amount)
	if err == nil {
		t.Error("expected error on invalid recipient address")
	}

	// Zero or negative amount
	_, err = client.SignTransfer(context.Background(), recipient, decimal.Zero)
	if err == nil {
		t.Error("expected error on zero amount")
	}

	// Success sign transfer
	signed, err := client.SignTransfer(context.Background(), recipient, amount)
	if err != nil {
		t.Fatalf("SignTransfer failed: %v", err)
	}
	if signed.Hash == "" || len(signed.Raw) == 0 {
		t.Fatalf("expected signed tx hash and raw bytes")
	}

	// Unmarshal and verify transaction data
	var tx types.Transaction
	if err := tx.UnmarshalBinary(signed.Raw); err != nil {
		t.Fatalf("unmarshal binary: %v", err)
	}

	// Recipient of the EVM call must be the USDT contract
	if tx.To() == nil || *tx.To() != common.HexToAddress(usdtAddr) {
		t.Errorf("expected tx.To to be USDT contract %s, got %v", usdtAddr, tx.To())
	}

	// ABI data must begin with transferMethodID (0xa9059cbb)
	data := tx.Data()
	if len(data) != 68 {
		t.Fatalf("expected 68 bytes ABI data, got %d", len(data))
	}
	if data[0] != 0xa9 || data[1] != 0x05 || data[2] != 0x9c || data[3] != 0xbb {
		t.Errorf("invalid method selector: %x", data[0:4])
	}
	// Verify recipient in first 32 bytes slot
	toInSlot := common.BytesToAddress(data[4:36])
	if toInSlot != common.HexToAddress(recipient) {
		t.Errorf("expected recipient in slot %s, got %s", recipient, toInSlot.Hex())
	}
}

func TestBscChainClient_Broadcast(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	usdtAddr := "0x55d398326f99059fF775485246999027B3197955"
	evm := &mockEVMClient{}

	client, _ := NewBscChainClientWithEVM(evm, BscConfig{
		HotWalletPrivateKey: privHex,
		USDTContractAddress: usdtAddr,
		ChainID:             big.NewInt(56),
	}, logger.NewNopLogger())

	signed, _ := client.SignTransfer(context.Background(), "0x70997970C51812dc3A010C7d01b50e0d17dc79C8", decimal.RequireFromString("100"))

	// 1. Success broadcast
	if err := client.Broadcast(context.Background(), signed); err != nil {
		t.Fatalf("expected success, got %v", err)
	}

	// 2. Already known transaction (mempool duplicate): must succeed
	evm.sendTxFn = func(ctx context.Context, tx *types.Transaction) error {
		return errors.New("already known")
	}
	if err := client.Broadcast(context.Background(), signed); err != nil {
		t.Fatalf("already known must return nil, got %v", err)
	}

	// 3. Network rejected (revert / invalid): returns ErrRejected
	evm.sendTxFn = func(ctx context.Context, tx *types.Transaction) error {
		return errors.New("execution reverted: transfer amount exceeds balance")
	}
	err := client.Broadcast(context.Background(), signed)
	if !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected, got %v", err)
	}

	// 4. Temporary RPC error: returns original error
	evm.sendTxFn = func(ctx context.Context, tx *types.Transaction) error {
		return errors.New("rpc timeout")
	}
	err = client.Broadcast(context.Background(), signed)
	if err == nil || errors.Is(err, ErrRejected) {
		t.Fatalf("expected rpc timeout error, got %v", err)
	}
}

func TestBscChainClient_GetReceipt(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	usdtAddr := "0x55d398326f99059fF775485246999027B3197955"
	evm := &mockEVMClient{}

	client, _ := NewBscChainClientWithEVM(evm, BscConfig{
		HotWalletPrivateKey: privHex,
		USDTContractAddress: usdtAddr,
		ChainID:             big.NewInt(56),
	}, logger.NewNopLogger())

	// 1. Receipt found and successful
	receipt, err := client.GetReceipt(context.Background(), "0x1111111111111111111111111111111111111111111111111111111111111111")
	if err != nil || !receipt.Found || !receipt.Success {
		t.Fatalf("expected found & successful receipt, got %+v, err=%v", receipt, err)
	}

	// 2. Receipt found but reverted
	evm.receiptFn = func(ctx context.Context, txHash common.Hash) (*types.Receipt, error) {
		return &types.Receipt{Status: types.ReceiptStatusFailed, BlockNumber: big.NewInt(12345)}, nil
	}
	receipt, err = client.GetReceipt(context.Background(), "0x1111111111111111111111111111111111111111111111111111111111111111")
	if err != nil || !receipt.Found || receipt.Success {
		t.Fatalf("expected found & failed receipt, got %+v", receipt)
	}

	// 3. Receipt not found (still pending in mempool)
	evm.receiptFn = func(ctx context.Context, txHash common.Hash) (*types.Receipt, error) {
		return nil, ethereum.NotFound
	}
	receipt, err = client.GetReceipt(context.Background(), "0x1111111111111111111111111111111111111111111111111111111111111111")
	if err != nil || receipt.Found {
		t.Fatalf("expected not found receipt, got %+v, err=%v", receipt, err)
	}
}

func TestBscChainClient_GetHotWalletBalance(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	usdtAddr := "0x55d398326f99059fF775485246999027B3197955"
	evm := &mockEVMClient{}

	client, _ := NewBscChainClientWithEVM(evm, BscConfig{
		HotWalletPrivateKey: privHex,
		USDTContractAddress: usdtAddr,
		ChainID:             big.NewInt(56),
	}, logger.NewNopLogger())

	gas, usdt, err := client.GetHotWalletBalance(context.Background())
	if err != nil {
		t.Fatalf("get balance failed: %v", err)
	}
	if !gas.Equal(decimal.RequireFromString("2.5")) {
		t.Errorf("expected 2.5 BNB, got %s", gas.String())
	}
	if !usdt.Equal(decimal.RequireFromString("50000")) {
		t.Errorf("expected 50000 USDT, got %s", usdt.String())
	}
}
