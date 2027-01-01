package blockchain

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

type fakeLogNode struct {
	chain, head int64
	logs        []types.Log
	queries     []ethereum.FilterQuery
}

func (f *fakeLogNode) ChainID(context.Context) (*big.Int, error)   { return big.NewInt(f.chain), nil }
func (f *fakeLogNode) BlockNumber(context.Context) (uint64, error) { return uint64(f.head), nil }
func (f *fakeLogNode) HeaderByNumber(_ context.Context, n *big.Int) (*types.Header, error) {
	return &types.Header{Time: n.Uint64() * 10}, nil
}

func (f *fakeLogNode) FilterLogs(_ context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	f.queries = append(f.queries, q)
	return f.logs, nil
}

var (
	testToken    = common.HexToAddress("0x1000000000000000000000000000000000000001")
	testVault    = common.HexToAddress("0x2000000000000000000000000000000000000002")
	testHot      = common.HexToAddress("0x3000000000000000000000000000000000000003")
	testTreasury = common.HexToAddress("0xABcdEFABcdEFabcdEfAbCdefabcdeFABcDEFabCD")
	testBroker   = common.HexToAddress("0xBBbBBBBbbBBBbbbBbbBbbbbBBbBbbbbBbBbbBBbB")
)

func testScanner(t *testing.T, node *fakeLogNode, span int64) *DepositScanner {
	t.Helper()
	c := &BscChainClient{chainID: big.NewInt(56), usdtAddr: testToken, vaultAddr: testVault, fromAddr: testHot, decimals: 18}
	s, err := c.depositScannerWith(node, DepositConfig{TreasuryAddress: testTreasury.Hex(), Confirmations: 15, ScanBlocks: span})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func transferLog(token, from, to common.Address, wei string, block uint64) types.Log {
	amount, _ := new(big.Int).SetString(wei, 10)
	return types.Log{Address: token, BlockNumber: block, TxHash: common.HexToHash("0xAB"), Index: 7, Data: common.LeftPadBytes(amount.Bytes(), 32),
		Topics: []common.Hash{transferTopic, common.BytesToHash(from.Bytes()), common.BytesToHash(to.Bytes())}}
}

func TestDepositScannerKeepsOnlyRealBrokerTransfers(t *testing.T) {
	const usdt = "1000000000000000000"
	removed := transferLog(testToken, testBroker, testTreasury, usdt, 1005)
	removed.Removed = true
	node := &fakeLogNode{chain: 56, head: 1100, logs: []types.Log{
		transferLog(testToken, testBroker, testTreasury, "1500123456999999999999", 1005),
		transferLog(testVault, testBroker, testTreasury, usdt, 1005),   // another token
		transferLog(testToken, testBroker, testBroker, usdt, 1005),     // another recipient
		transferLog(testToken, testVault, testTreasury, usdt, 1005),    // our own vault
		transferLog(testToken, testTreasury, testTreasury, usdt, 1005), // ourselves
		transferLog(testToken, testBroker, testTreasury, "0", 1005),    // spoofed
		transferLog(testToken, testBroker, testTreasury, "999", 1005),  // below the ledger's precision
		transferLog(testToken, testBroker, testTreasury, usdt, 1090),   // not confirmed
		removed,
	}}
	scan, err := testScanner(t, node, 1000).Scan(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if scan.To != 1085 || scan.More || len(scan.Deposits) != 1 {
		t.Fatalf("scan = %+v", scan)
	}
	d := scan.Deposits[0]
	if d.Amount.String() != "1500.123456" || d.From != "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" || d.LogIndex != 7 || d.Block != 1005 || !d.At.Equal(time.Unix(10050, 0)) {
		t.Errorf("deposit = %+v", d)
	}
}

func TestDepositScannerCoversEveryBlockWithinTheRange(t *testing.T) {
	for _, span := range []int64{1, 2, 10, 1000} {
		node := &fakeLogNode{chain: 56, head: 1100}
		s := testScanner(t, node, span)
		start, err := s.Scan(context.Background(), 0)
		if err != nil || start.To != 1085 || len(node.queries) != 0 {
			t.Fatalf("first scan = %+v, %v", start, err)
		}
		after, steps := int64(1000), 0
		for more := true; more; steps++ {
			scan, err := s.Scan(context.Background(), after)
			if err != nil || scan.To <= after || steps > 200 {
				t.Fatalf("span %d stuck at %d: %+v %v", span, after, scan, err)
			}
			q := node.queries[len(node.queries)-1]
			from, to := q.FromBlock.Int64(), q.ToBlock.Int64()
			if from > after+1 || to-from+1 > span || to != scan.To {
				t.Fatalf("span %d read %d-%d after %d", span, from, to, after)
			}
			after, more = scan.To, scan.More
		}
		if after != 1085 {
			t.Errorf("span %d ended at %d", span, after)
		}
		if scan, err := s.Scan(context.Background(), 2000); err != nil || scan.To != 2000 {
			t.Errorf("a node behind the cursor moved it: %+v %v", scan, err)
		}
	}
}

func TestDepositScannerRefusesWrongSetup(t *testing.T) {
	if _, err := testScanner(t, &fakeLogNode{chain: 97, head: 100}, 10).Scan(context.Background(), 1); err == nil {
		t.Error("another chain was read")
	}
	c := &BscChainClient{chainID: big.NewInt(56), usdtAddr: testToken, vaultAddr: testVault, fromAddr: testHot, decimals: 18}
	for _, address := range []string{"", "0x12", common.Address{}.Hex(), testVault.Hex(), testHot.Hex()} {
		if _, err := c.depositScannerWith(&fakeLogNode{}, DepositConfig{TreasuryAddress: address}); err == nil {
			t.Errorf("treasury %q was accepted", address)
		}
	}
}
