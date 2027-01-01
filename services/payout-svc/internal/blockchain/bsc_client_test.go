package blockchain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/google/uuid"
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
	decimals       uint8          // token decimals() answer, 18 when zero
	vaultToken     common.Address // vault token() answer, startupUSDT when zero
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
	switch {
	case bytes.Equal(msg.Data, decimalsMethodID):
		d := m.decimals
		if d == 0 {
			d = 18
		}
		return common.LeftPadBytes([]byte{d}, 32), nil
	case bytes.Equal(msg.Data, tokenMethodID):
		token := m.vaultToken
		if token == (common.Address{}) {
			token = common.HexToAddress(startupUSDT)
		}
		return common.LeftPadBytes(token.Bytes(), 32), nil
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

func (m *mockEVMClient) HeaderByNumber(_ context.Context, number *big.Int) (*types.Header, error) {
	return &types.Header{Number: number, Time: 1_700_000_000}, nil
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
	amt := decimal.RequireFromString("123.456789")
	bi := DecimalToBigInt(amt, 18)
	expectedWei, _ := new(big.Int).SetString("123456789000000000000", 10)
	if bi.Cmp(expectedWei) != 0 {
		t.Fatalf("expected wei %s, got %s", expectedWei.String(), bi.String())
	}

	dec := BigIntToDecimal(bi, 18)
	if !dec.Equal(amt) {
		t.Fatalf("expected decimal %s, got %s", amt.String(), dec.String())
	}

	zeroDec := BigIntToDecimal(nil, 18)
	if !zeroDec.IsZero() {
		t.Errorf("expected zero decimal for nil big.Int")
	}
}

func TestBscChainClient_NewClientValidation(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	usdtAddr := "0x55d398326f99059fF775485246999027B3197955"

	_, err := NewBscChainClient(BscConfig{RPCURL: ""}, nil)
	if err == nil {
		t.Error("expected error for empty RPC URL")
	}

	_, err = NewBscChainClientWithEVM(nil, BscConfig{}, nil)
	if err == nil {
		t.Error("expected error for nil EVM client")
	}

	_, err = NewBscChainClientWithEVM(&mockEVMClient{}, BscConfig{
		HotWalletPrivateKey:  "invalid-key",
		USDTContractAddress:  usdtAddr,
		VaultContractAddress: startupVault,
	}, nil)
	if err == nil {
		t.Error("expected error for invalid private key")
	}

	_, err = NewBscChainClientWithEVM(&mockEVMClient{}, BscConfig{
		HotWalletPrivateKey: privHex,
		USDTContractAddress: "invalid-address",
	}, nil)
	if err == nil {
		t.Error("expected error for invalid USDT contract address")
	}

	client, err := NewBscChainClientWithEVM(&mockEVMClient{}, BscConfig{
		HotWalletPrivateKey:  privHex,
		USDTContractAddress:  usdtAddr,
		VaultContractAddress: startupVault,
		ChainID:              big.NewInt(56),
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
		HotWalletPrivateKey:  privHex,
		USDTContractAddress:  usdtAddr,
		VaultContractAddress: startupVault,
		ChainID:              big.NewInt(56),
	}, logger.NewNopLogger())
	if err != nil {
		t.Fatalf("create client: %v", err)
	}

	recipient := "0x70997970C51812dc3A010C7d01b50e0d17dc79C8"
	amount := decimal.RequireFromString("99.800000")

	_, err = client.SignTransfer(context.Background(), "invalid-addr", amount)
	if err == nil {
		t.Error("expected error on invalid recipient address")
	}

	_, err = client.SignTransfer(context.Background(), recipient, decimal.Zero)
	if err == nil {
		t.Error("expected error on zero amount")
	}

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
		HotWalletPrivateKey:  privHex,
		USDTContractAddress:  usdtAddr,
		VaultContractAddress: startupVault,
		ChainID:              big.NewInt(56),
	}, logger.NewNopLogger())

	payout := PayoutRequest{WithdrawalID: uuid.New(), ToAddress: "0x70997970C51812dc3A010C7d01b50e0d17dc79C8", GrossAmount: decimal.RequireFromString("100"), NetAmount: decimal.RequireFromString("99.8")}
	signed, err := client.SignPayout(context.Background(), payout)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Vault{ChainID: 56, Address: common.HexToAddress(startupVault)}); signed.Vault != want {
		t.Fatalf("signed for %+v, want %+v", signed.Vault, want)
	}
	for name, other := range map[string]*BscChainClient{
		"vault": {client: evm, vaultAddr: common.HexToAddress(usdtAddr), chainID: big.NewInt(56), logger: logger.NewNopLogger()},
		"chain": {client: evm, vaultAddr: common.HexToAddress(startupVault), chainID: big.NewInt(97), logger: logger.NewNopLogger()},
	} {
		evm.sendTxFn = func(context.Context, *types.Transaction) error {
			t.Errorf("sent a transaction signed for another %s", name)
			return nil
		}
		if err := other.Broadcast(context.Background(), signed); err == nil {
			t.Errorf("another %s must refuse the transaction", name)
		}
	}
	evm.sendTxFn = nil

	if err := client.Broadcast(context.Background(), signed); err != nil {
		t.Fatalf("expected success, got %v", err)
	}

	evm.sendTxFn = func(ctx context.Context, tx *types.Transaction) error {
		return errors.New("already known")
	}
	if err := client.Broadcast(context.Background(), signed); err != nil {
		t.Fatalf("already known must return nil, got %v", err)
	}

	evm.sendTxFn = func(ctx context.Context, tx *types.Transaction) error {
		return errors.New("execution reverted: transfer amount exceeds balance")
	}
	if err := client.Broadcast(context.Background(), signed); err == nil {
		t.Fatal("a refused broadcast must be reported")
	}

	evm.sendTxFn = func(ctx context.Context, tx *types.Transaction) error {
		return errors.New("rpc timeout")
	}
	if err := client.Broadcast(context.Background(), signed); err == nil {
		t.Fatal("expected rpc timeout error")
	}
}

func TestBscChainClient_GetReceipt(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	usdtAddr := "0x55d398326f99059fF775485246999027B3197955"
	evm := &mockEVMClient{}

	client, _ := NewBscChainClientWithEVM(evm, BscConfig{
		HotWalletPrivateKey:  privHex,
		USDTContractAddress:  usdtAddr,
		VaultContractAddress: startupVault,
		ChainID:              big.NewInt(56),
	}, logger.NewNopLogger())

	receipt, err := client.GetReceipt(context.Background(), "0x1111111111111111111111111111111111111111111111111111111111111111")
	if err != nil || !receipt.Found || !receipt.Success {
		t.Fatalf("expected found & successful receipt, got %+v, err=%v", receipt, err)
	}

	evm.receiptFn = func(ctx context.Context, txHash common.Hash) (*types.Receipt, error) {
		return &types.Receipt{Status: types.ReceiptStatusFailed, BlockNumber: big.NewInt(12345)}, nil
	}
	receipt, err = client.GetReceipt(context.Background(), "0x1111111111111111111111111111111111111111111111111111111111111111")
	if err != nil || !receipt.Found || receipt.Success {
		t.Fatalf("expected found & failed receipt, got %+v", receipt)
	}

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
		HotWalletPrivateKey:  privHex,
		USDTContractAddress:  usdtAddr,
		VaultContractAddress: startupVault,
		ChainID:              big.NewInt(56),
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

func TestBscChainClient_GetHotWalletBalance_VaultReadFailure(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	evm := &mockEVMClient{}
	client, err := NewBscChainClientWithEVM(evm, BscConfig{
		HotWalletPrivateKey:  privHex,
		USDTContractAddress:  "0x55d398326f99059fF775485246999027B3197955",
		VaultContractAddress: startupVault,
		ChainID:              big.NewInt(56),
	}, logger.NewNopLogger())
	if err != nil {
		t.Fatal(err)
	}
	var out []byte
	var callErr error
	evm.callContractFn = func(context.Context, ethereum.CallMsg, *big.Int) ([]byte, error) { return out, callErr }
	for name, e := range map[string]error{"rpc error": errors.New("rpc down"), "empty answer": nil} {
		callErr = e
		if _, usdt, err := client.GetHotWalletBalance(context.Background()); err == nil {
			t.Errorf("%s: got balance %s, want an error", name, usdt)
		}
	}
	out, callErr = make([]byte, 32), nil
	if _, usdt, err := client.GetHotWalletBalance(context.Background()); err != nil || !usdt.IsZero() {
		t.Errorf("empty vault: got %s, %v, want a real zero", usdt, err)
	}
}

func TestBscChainClient_SignPayout_Vault(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	usdtAddr := "0x5FbDB2315678afecb367f032d93F642f64180aa3"
	vaultAddr := "0xe7f1725E7734CE288F8367e1Bb143E90bb3F0512"
	evm := &mockEVMClient{
		decimals:   6,
		vaultToken: common.HexToAddress(usdtAddr),
		chainIDFn:  func(context.Context) (*big.Int, error) { return big.NewInt(97), nil },
	}

	client, err := NewBscChainClientWithEVM(evm, BscConfig{
		HotWalletPrivateKey:  privHex,
		USDTContractAddress:  usdtAddr,
		VaultContractAddress: vaultAddr,
		USDTDecimals:         6,
		ChainID:              big.NewInt(97),
	}, logger.NewNopLogger())
	if err != nil {
		t.Fatalf("create client: %v", err)
	}

	withdrawalID := [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	recipient := "0x70997970C51812dc3A010C7d01b50e0d17dc79C8"
	gross := decimal.RequireFromString("100.000000")
	net := decimal.RequireFromString("99.800000")
	fee := decimal.RequireFromString("0.200000")

	// Test invalid split mismatch
	_, err = client.SignPayout(context.Background(), PayoutRequest{
		WithdrawalID: withdrawalID,
		ToAddress:    recipient,
		GrossAmount:  decimal.RequireFromString("100.000000"),
		NetAmount:    decimal.RequireFromString("98.000000"), // split != gross
		Fee:          fee,
	})
	if !errors.Is(err, ErrUnpayable) {
		t.Errorf("split total mismatch = %v, want ErrUnpayable", err)
	}

	// The RPC failing says nothing about the payout itself.
	good := PayoutRequest{WithdrawalID: withdrawalID, ToAddress: recipient, GrossAmount: gross, NetAmount: net, Fee: fee}
	evm.pendingNonceFn = func(context.Context, common.Address) (uint64, error) { return 0, errors.New("429 Too Many Requests") }
	if _, err := client.SignPayout(context.Background(), good); err == nil || errors.Is(err, ErrUnpayable) {
		t.Errorf("nonce error = %v, want a retryable one", err)
	}
	evm.pendingNonceFn = nil
	evm.gasPriceFn = func(context.Context) (*big.Int, error) { return big.NewInt(1e15), nil }
	if _, err := client.SignPayout(context.Background(), good); err == nil || errors.Is(err, ErrUnpayable) {
		t.Errorf("gas price spike = %v, want a retryable one", err)
	}
	evm.gasPriceFn = nil

	// Test successful signing with Vault allocateAndClaim
	signed, err := client.SignPayout(context.Background(), PayoutRequest{
		WithdrawalID: withdrawalID,
		ToAddress:    recipient,
		GrossAmount:  gross,
		NetAmount:    net,
		Fee:          fee,
		Expiry:       big.NewInt(1795366544),
	})
	if err != nil {
		t.Fatalf("SignPayout failed: %v", err)
	}

	var tx types.Transaction
	if err := tx.UnmarshalBinary(signed.Raw); err != nil {
		t.Fatalf("unmarshal binary: %v", err)
	}

	// Target must be the Vault contract, NOT the USDT contract directly
	if tx.To() == nil || *tx.To() != common.HexToAddress(vaultAddr) {
		t.Errorf("expected tx.To to be Vault contract %s, got %v", vaultAddr, tx.To())
	}

	// Gas limit must be at least defaultVaultGasLimit (300,000)
	if tx.Gas() < defaultVaultGasLimit {
		t.Errorf("expected gas limit >= %d, got %d", defaultVaultGasLimit, tx.Gas())
	}

	// Calldata check: 4-byte selector (0x989c11a7) + 7 * 32 bytes = 228 bytes
	data := tx.Data()
	if len(data) != 228 {
		t.Fatalf("expected 228 bytes calldata for allocateAndClaim, got %d", len(data))
	}
	if data[0] != 0x98 || data[1] != 0x9c || data[2] != 0x11 || data[3] != 0xa7 {
		t.Errorf("invalid method selector: %x, expected 0x989c11a7", data[0:4])
	}

	// Check recipient in calldata slot 2 (bytes 36..68)
	decodedRecipient := common.BytesToAddress(data[36:68])
	if decodedRecipient != common.HexToAddress(recipient) {
		t.Errorf("expected recipient %s in calldata, got %s", recipient, decodedRecipient.Hex())
	}

	// Check gross amount in calldata slot 3 (bytes 68..100) -> 100 * 10^6 = 100,000,000
	decodedGross := new(big.Int).SetBytes(data[68:100])
	if decodedGross.Cmp(big.NewInt(100000000)) != 0 {
		t.Errorf("expected gross amount 100000000, got %s", decodedGross.String())
	}

	// Check net amount in calldata slot 4 (bytes 100..132) -> 99.8 * 10^6 = 99,800,000
	decodedNet := new(big.Int).SetBytes(data[100:132])
	if decodedNet.Cmp(big.NewInt(99800000)) != 0 {
		t.Errorf("expected net amount 99800000, got %s", decodedNet.String())
	}

	// Check relayerFee in calldata slot 5 (bytes 132..164) -> 50,000
	decodedRelayerFee := new(big.Int).SetBytes(data[132:164])
	if decodedRelayerFee.Cmp(big.NewInt(50000)) != 0 {
		t.Errorf("expected relayer fee 50000, got %s", decodedRelayerFee.String())
	}

	// Check devFee in calldata slot 6 (bytes 164..196) -> 150,000
	decodedDevFee := new(big.Int).SetBytes(data[164:196])
	if decodedDevFee.Cmp(big.NewInt(150000)) != 0 {
		t.Errorf("expected dev fee 150000, got %s", decodedDevFee.String())
	}
}

func TestBscChainClient_LiveAnvil_AllocateAndClaim(t *testing.T) {
	cfg := BscConfig{
		RPCURL:               "http://127.0.0.1:8545",
		HotWalletPrivateKey:  "0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80",
		USDTContractAddress:  "0x5FbDB2315678afecb367f032d93F642f64180aa3",
		VaultContractAddress: "0xe7f1725E7734CE288F8367e1Bb143E90bb3F0512",
		USDTDecimals:         6,
		ChainID:              big.NewInt(97),
	}

	client, err := NewBscChainClient(cfg, logger.NewNopLogger())
	if err != nil {
		t.Skipf("skipping live test: cannot connect to Anvil (%v)", err)
		return
	}

	gas, usdt, err := client.GetHotWalletBalance(context.Background())
	if err != nil {
		t.Skipf("skipping live test: failed to get balance (%v)", err)
		return
	}
	if usdt.Sign() <= 0 {
		t.Skip("skipping live test: vault available balance is zero")
		return
	}
	t.Logf("Anvil Hot Wallet Native Gas: %s BNB, Vault Available: %s USDT", gas.String(), usdt.String())

	recipient := "0x70997970C51812dc3A010C7d01b50e0d17dc79C8"
	var withdrawalID [16]byte
	newUUID := crypto.Keccak256([]byte(fmt.Sprintf("%d", time.Now().UnixNano())))
	copy(withdrawalID[:], newUUID[:16])
	gross := decimal.RequireFromString("50.000000")
	net := decimal.RequireFromString("49.800000")
	fee := decimal.RequireFromString("0.200000")

	signed, err := client.SignPayout(context.Background(), PayoutRequest{
		WithdrawalID: withdrawalID,
		ToAddress:    recipient,
		GrossAmount:  gross,
		NetAmount:    net,
		Fee:          fee,
	})
	if err != nil {
		t.Fatalf("SignPayout failed: %v", err)
	}
	t.Logf("Signed tx hash: %s", signed.Hash)

	if err := client.Broadcast(context.Background(), signed); err != nil {
		t.Fatalf("Broadcast failed: %v", err)
	}

	// Poll until mined (Anvil block-time is 1s)
	var receipt Receipt
	for i := 0; i < 10; i++ {
		time.Sleep(500 * time.Millisecond)
		receipt, err = client.GetReceipt(context.Background(), signed.Hash)
		if err == nil && receipt.Found {
			break
		}
	}

	if !receipt.Found || !receipt.Success {
		t.Fatalf("tx not mined or failed: %+v, err=%v", receipt, err)
	}
	t.Logf("Transaction confirmed in block %d! Current block: %d", receipt.BlockNumber, receipt.CurrentBlock)
}

func TestRedactRPCURL(t *testing.T) {
	if got := RedactRPCURL("https://user:pass@bsc.example.com/v2/secret-api-key?token=abc"); got != "https://bsc.example.com" {
		t.Fatalf("RedactRPCURL = %q, want https://bsc.example.com", got)
	}
	if got := RedactRPCURL("not-a-url"); got != "[redacted-rpc-url]" {
		t.Fatalf("RedactRPCURL(invalid) = %q", got)
	}
}

func TestDialRPC_ErrorsNeverQuoteTheAPIKey(t *testing.T) {
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, pass, _ := r.BasicAuth(); r.URL.Path != "/v1/secret-key" || user != "user" || pass != "secret-pass" {
			http.Error(w, "wrong endpoint", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":"0x61"}`, req.ID)
	}))
	defer node.Close()
	client, err := dialRPC(strings.Replace(node.URL, "://", "://user:secret-pass@", 1) + "/v1/secret-key")
	if err != nil {
		t.Fatal(err)
	}
	if id, err := client.ChainID(context.Background()); err != nil || id.Int64() != 0x61 {
		t.Fatalf("chain id = %v, %v", id, err)
	}
	node.Close()
	if _, err = client.ChainID(context.Background()); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("error of an unreachable node = %v", err)
	}
	if _, err = dialRPC("https://bsc.example.com:port/secret"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("error of a broken URL = %v", err)
	}
}

func TestSuggestSafeGasPrice_CapsExcessiveRPCPrice(t *testing.T) {
	gasPrice := big.NewInt(100_000_000_000) // 100 gwei
	mock := &mockEVMClient{
		chainIDFn:  func(context.Context) (*big.Int, error) { return big.NewInt(97), nil },
		gasPriceFn: func(context.Context) (*big.Int, error) { return gasPrice, nil },
	}
	client, err := NewBscChainClientWithEVM(mock, BscConfig{
		ChainID:              big.NewInt(97),
		HotWalletPrivateKey:  "ac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80",
		USDTContractAddress:  "0x5fbdb2315678afecb367f032d93f642f64180aa3",
		VaultContractAddress: startupVault,
		MaxGasPrice:          big.NewInt(50_000_000_000), // 50 gwei
	}, logger.NewNopLogger())
	if err != nil {
		t.Fatalf("NewBscChainClientWithEVM: %v", err)
	}

	if _, err := client.suggestSafeGasPrice(context.Background()); err == nil {
		t.Fatal("expected error when suggested gas price exceeds MaxGasPrice")
	}
}

func TestSuggestSafeGasPrice_FloorDependsOnTheChain(t *testing.T) {
	for _, tc := range []struct {
		name      string
		chain     int64
		suggested *big.Int
		err       error
		want      int64
	}{
		{"mainnet below the floor", 56, big.NewInt(50_000_000), nil, 3_000_000_000},
		{"mainnet above the floor", 56, big.NewInt(5_000_000_000), nil, 5_000_000_000},
		{"mainnet without an answer", 56, nil, errors.New("rpc down"), 3_000_000_000},
		{"testnet at the floor", 97, big.NewInt(100_000_000), nil, 100_000_000},
		{"testnet below the floor", 97, big.NewInt(1), nil, 100_000_000},
		{"testnet above the floor", 97, big.NewInt(1_000_000_000), nil, 1_000_000_000},
		{"testnet without an answer", 97, nil, errors.New("rpc down"), 100_000_000},
		{"another chain", 31337, big.NewInt(1), nil, 3_000_000_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewBscChainClientWithEVM(&mockEVMClient{
				chainIDFn:  func(context.Context) (*big.Int, error) { return big.NewInt(tc.chain), nil },
				gasPriceFn: func(context.Context) (*big.Int, error) { return tc.suggested, tc.err },
			}, BscConfig{
				HotWalletPrivateKey:  "ac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80",
				USDTContractAddress:  "0x5fbdb2315678afecb367f032d93f642f64180aa3",
				VaultContractAddress: startupVault,
			}, logger.NewNopLogger())
			if err != nil {
				t.Fatal(err)
			}
			if got, err := client.suggestSafeGasPrice(context.Background()); err != nil || got.Int64() != tc.want {
				t.Fatalf("gas price = %v, %v; want %d", got, err, tc.want)
			}
		})
	}
}

func TestGetReceipt_NamesTheVaultOfEachPayout(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	id, to := uuid.New(), common.HexToAddress("0x2222222222222222222222222222222222222222")
	event := func(from common.Address, topic common.Hash) *types.Log {
		data := make([]byte, 128)
		putBigInt(data[:32], DecimalToBigInt(decimal.RequireFromString("60"), 18))
		putBigInt(data[32:64], DecimalToBigInt(decimal.RequireFromString("59.8"), 18))
		return &types.Log{Address: from, Topics: []common.Hash{topic, PayoutID(id), common.BytesToHash(to.Bytes())}, Data: data}
	}
	vault := common.HexToAddress(startupVault)
	short := event(vault, paidOutTopic)
	short.Data = nil
	evm := &mockEVMClient{receiptFn: func(context.Context, common.Hash) (*types.Receipt, error) {
		return &types.Receipt{Status: types.ReceiptStatusSuccessful, BlockNumber: big.NewInt(1), Logs: []*types.Log{
			event(to, paidOutTopic), event(vault, common.Hash{1}), short, {Address: vault}, event(vault, paidOutTopic),
		}}, nil
	}}
	client, err := NewBscChainClientWithEVM(evm, BscConfig{HotWalletPrivateKey: privHex, USDTContractAddress: "0x55d398326f99059fF775485246999027B3197955", VaultContractAddress: startupVault}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := client.GetReceipt(context.Background(), "0x01")
	if err != nil || len(r.Payouts) != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	if from := r.Payouts[0].Vault; from.Address != to {
		t.Fatalf("emitter = %+v", from)
	}
	p := r.Payouts[1]
	if p.Vault != client.Vault() || p.PayoutID != PayoutID(id) || p.Recipient != to || p.GrossAmount.String() != "60" || p.NetAmount.String() != "59.8" {
		t.Fatalf("%+v", p)
	}
	// Topic of the deployed contract's event, found in its compiled bytecode.
	if want := "0xc854080e95d7c85c035cc175a665cdc361f05da9e601a54cc5287e8597d0ace0"; paidOutTopic.Hex() != want {
		t.Fatalf("topic %s, want %s", paidOutTopic.Hex(), want)
	}
}

func TestVaultPaid_AsksTheVaultAtAFinalBlock(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	evm := &mockEVMClient{}
	client, err := NewBscChainClientWithEVM(evm, BscConfig{HotWalletPrivateKey: privHex, USDTContractAddress: startupUSDT, VaultContractAddress: startupVault}, nil)
	if err != nil {
		t.Fatal(err)
	}
	head, _ := evm.BlockNumber(context.Background())
	id := uuid.New()
	payoutID := PayoutID(id)
	// feef6640 is isPaid(bytes32) in the method list of the deployed contract's build.
	want := append(common.FromHex("0xfeef6640"), payoutID[:]...)
	// The stored vault is asked, not the configured one.
	asked := Vault{ChainID: client.Vault().ChainID, Address: common.HexToAddress("0x3333333333333333333333333333333333333333")}
	for _, wrong := range []Vault{{}, {ChainID: asked.ChainID + 1, Address: asked.Address}} {
		if _, _, err := client.VaultPaid(context.Background(), wrong, id, 15); err == nil {
			t.Fatalf("%+v cannot be read from this chain", wrong)
		}
	}
	for _, tc := range []struct {
		out        []byte
		err        error
		paid, fail bool
	}{
		{out: common.LeftPadBytes([]byte{1}, 32), paid: true},
		{out: make([]byte, 32)},
		{out: nil, fail: true}, // no such method, or no contract at this block
		{err: errors.New("missing trie node"), fail: true},
	} {
		evm.callContractFn = func(_ context.Context, msg ethereum.CallMsg, block *big.Int) ([]byte, error) {
			if *msg.To != asked.Address || !bytes.Equal(msg.Data, want) || block == nil || block.Uint64() != head-15 {
				t.Fatalf("call %x to %s at %v", msg.Data, msg.To, block)
			}
			return tc.out, tc.err
		}
		paid, asOf, err := client.VaultPaid(context.Background(), asked, id, 15)
		if paid != tc.paid || (err != nil) != tc.fail || (err == nil && asOf.Unix() != 1_700_000_000) {
			t.Fatalf("%+v: paid=%v asOf=%v err=%v", tc, paid, asOf, err)
		}
	}
}
