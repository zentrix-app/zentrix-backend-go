package blockchain

import (
	"bytes"
	"context"
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/shopspring/decimal"
)

const (
	startupUSDT  = "0x55d398326f99059fF775485246999027B3197955"
	startupVault = "0xe7f1725E7734CE288F8367e1Bb143E90bb3F0512"
)

func chainIDIs(id int64) func(context.Context) (*big.Int, error) {
	return func(context.Context) (*big.Int, error) { return big.NewInt(id), nil }
}

func TestNewClient_ChainID(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	cfg := func(id *big.Int) BscConfig {
		return BscConfig{HotWalletPrivateKey: privHex, USDTContractAddress: startupUSDT, VaultContractAddress: startupVault, ChainID: id}
	}

	c, err := NewBscChainClientWithEVM(&mockEVMClient{chainIDFn: chainIDIs(97)}, cfg(nil), nil)
	if err != nil {
		t.Fatalf("auto-detect: %v", err)
	}
	if c.chainID.Int64() != 97 {
		t.Fatalf("chain id = %s, want 97 from rpc", c.chainID)
	}

	if _, err := NewBscChainClientWithEVM(&mockEVMClient{chainIDFn: chainIDIs(97)}, cfg(big.NewInt(0)), nil); err != nil {
		t.Fatalf("zero means auto-detect: %v", err)
	}

	_, err = NewBscChainClientWithEVM(&mockEVMClient{chainIDFn: chainIDIs(97)}, cfg(big.NewInt(56)), nil)
	if err == nil || !strings.Contains(err.Error(), "chain id mismatch") {
		t.Fatalf("want chain id mismatch, got %v", err)
	}

	rpcDown := func(context.Context) (*big.Int, error) { return nil, errors.New("rpc down") }
	if _, err := NewBscChainClientWithEVM(&mockEVMClient{chainIDFn: rpcDown}, cfg(big.NewInt(56)), nil); err == nil {
		t.Fatal("want startup failure when chain id cannot be read")
	}
}

func TestNewClient_Decimals(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	cfg := func(dec int32) BscConfig {
		return BscConfig{HotWalletPrivateKey: privHex, USDTContractAddress: startupUSDT, VaultContractAddress: startupVault, USDTDecimals: dec}
	}

	c, err := NewBscChainClientWithEVM(&mockEVMClient{decimals: 6}, cfg(0), nil)
	if err != nil {
		t.Fatalf("detect decimals: %v", err)
	}
	if c.decimals != 6 {
		t.Fatalf("decimals = %d, want 6 from token", c.decimals)
	}

	_, err = NewBscChainClientWithEVM(&mockEVMClient{decimals: 6}, cfg(18), nil)
	if err == nil || !strings.Contains(err.Error(), "decimals mismatch") {
		t.Fatalf("want decimals mismatch, got %v", err)
	}

	failing := &mockEVMClient{callContractFn: func(context.Context, ethereum.CallMsg, *big.Int) ([]byte, error) {
		return nil, errors.New("execution reverted")
	}}
	if _, err := NewBscChainClientWithEVM(failing, cfg(18), nil); err == nil {
		t.Fatal("want startup failure when decimals cannot be read")
	}
}

func TestNewClient_VaultTokenDrivesDecimals(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	vaultToken := common.HexToAddress("0x5FbDB2315678afecb367f032d93F642f64180aa3")
	var decimalsTarget common.Address
	evm := &mockEVMClient{}
	evm.callContractFn = func(_ context.Context, msg ethereum.CallMsg, _ *big.Int) ([]byte, error) {
		switch {
		case bytes.Equal(msg.Data, tokenMethodID):
			return common.LeftPadBytes(vaultToken.Bytes(), 32), nil
		case bytes.Equal(msg.Data, decimalsMethodID):
			decimalsTarget = *msg.To
			return common.LeftPadBytes([]byte{6}, 32), nil
		}
		return nil, errors.New("unexpected call")
	}

	c, err := NewBscChainClientWithEVM(evm, BscConfig{
		HotWalletPrivateKey: privHex, USDTContractAddress: startupUSDT, VaultContractAddress: startupVault,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if decimalsTarget != vaultToken || c.usdtAddr != vaultToken {
		t.Fatalf("decimals read from %s, token %s; want vault token %s", decimalsTarget.Hex(), c.usdtAddr.Hex(), vaultToken.Hex())
	}
}

func TestNewClient_RefusesToStartWithoutVault(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	for _, vault := range []string{"", "0x0000000000000000000000000000000000000000", "not-an-address"} {
		_, err := NewBscChainClientWithEVM(&mockEVMClient{}, BscConfig{
			HotWalletPrivateKey: privHex, USDTContractAddress: startupUSDT, VaultContractAddress: vault,
		}, nil)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "vault") {
			t.Fatalf("vault %q: err = %v", vault, err)
		}
	}
	// Even a client built some other way never falls back to a plain transfer.
	if tx, err := (&BscChainClient{}).SignPayout(context.Background(), PayoutRequest{ToAddress: startupUSDT, NetAmount: decimal.NewFromInt(1)}); err == nil {
		t.Fatalf("signed %+v without a vault", tx)
	}
}

func TestVaultLimits(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	evm := &mockEVMClient{decimals: 6, vaultToken: common.HexToAddress(startupUSDT)}
	c, err := NewBscChainClientWithEVM(evm, BscConfig{
		HotWalletPrivateKey: privHex, USDTContractAddress: startupUSDT, VaultContractAddress: startupVault,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	evm.callContractFn = func(_ context.Context, msg ethereum.CallMsg, _ *big.Int) ([]byte, error) {
		switch {
		case bytes.Equal(msg.Data, maxPayoutAmountMethodID):
			return common.LeftPadBytes(big.NewInt(1_000_000_000).Bytes(), 32), nil
		case bytes.Equal(msg.Data, dailyPayoutLimitMethodID):
			return common.LeftPadBytes(big.NewInt(5_000_000_000).Bytes(), 32), nil
		}
		return nil, errors.New("unexpected call")
	}
	maxPayout, daily, err := c.VaultLimits(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !maxPayout.Equal(decimal.NewFromInt(1000)) || !daily.Equal(decimal.NewFromInt(5000)) {
		t.Fatalf("limits = %s / %s, want 1000 / 5000", maxPayout, daily)
	}
}

func TestMethodIDs_MatchKnownSelectors(t *testing.T) {
	if !bytes.Equal(methodID("decimals()"), decimalsMethodID) {
		t.Fatal("methodID helper disagrees with the decimals() selector")
	}
	if !bytes.Equal(methodID("allocateAndClaim(bytes32,address,uint256,uint256,uint256,uint256,uint256)"), allocateAndClaimMethodID) {
		t.Fatal("methodID helper disagrees with the allocateAndClaim selector")
	}
}

func TestSanctionsOracle(t *testing.T) {
	privHex, _ := testKeyAndAddress(t)
	oracle := common.HexToAddress("0x40C57923924B5c5c5455c48D93317139ADDaC8fb")
	listed := common.HexToAddress("0x098B716B8Aaf21512996dC57EB0615e2383E2f96")
	// df592f7d is isSanctioned(address) in the bytecode of the deployed oracle.
	listedCall := append(common.FromHex("0xdf592f7d"), common.LeftPadBytes(listed.Bytes(), 32)...)
	base := &mockEVMClient{}
	asked, deployed := 0, true
	evm := &mockEVMClient{}
	evm.callContractFn = func(ctx context.Context, msg ethereum.CallMsg, block *big.Int) ([]byte, error) {
		if *msg.To != oracle {
			return base.CallContract(ctx, msg, block)
		}
		asked++
		if !deployed {
			return nil, nil // an account without code answers with nothing
		}
		if bytes.Equal(msg.Data, listedCall) {
			return common.LeftPadBytes([]byte{1}, 32), nil
		}
		return make([]byte, 32), nil
	}
	start := func(address string) (*BscChainClient, error) {
		return NewBscChainClientWithEVM(evm, BscConfig{HotWalletPrivateKey: privHex, USDTContractAddress: startupUSDT,
			VaultContractAddress: startupVault, SanctionsOracleAddress: address}, nil)
	}

	off, err := start("")
	if err != nil {
		t.Fatal(err)
	}
	if hit, err := off.IsSanctioned(context.Background(), listed); hit || err != nil || asked != 0 {
		t.Fatalf("screening is off: hit=%v err=%v asked=%d", hit, err, asked)
	}
	on, err := start(oracle.Hex())
	if err != nil {
		t.Fatal(err)
	}
	for address, want := range map[common.Address]bool{listed: true, common.HexToAddress(startupUSDT): false} {
		if hit, err := on.IsSanctioned(context.Background(), address); hit != want || err != nil {
			t.Fatalf("%s: hit=%v err=%v", address, hit, err)
		}
	}
	deployed = false
	if hit, err := on.IsSanctioned(context.Background(), listed); err == nil {
		t.Fatalf("no answer must not mean clean: hit=%v", hit)
	}
	for _, address := range []string{"nope", oracle.Hex()} {
		if _, err := start(address); err == nil {
			t.Fatalf("started with an unusable oracle %q", address)
		}
	}
}
