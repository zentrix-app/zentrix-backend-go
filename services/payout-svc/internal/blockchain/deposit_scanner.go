package blockchain

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

// DefaultDepositScanBlocks is a block range that public nodes with eth_getLogs accept.
const DefaultDepositScanBlocks int64 = 1000

const (
	// depositOverlap is read again every time: behind a load balancer, the node that answers may lag the one that named the head.
	depositOverlap int64 = 30
	// depositDecimals is what the ledger stores.
	depositDecimals int32 = 6
)

var transferTopic = crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)"))

// LogClient is the part of a node the deposit scanner reads.
type LogClient interface {
	ChainID(ctx context.Context) (*big.Int, error)
	BlockNumber(ctx context.Context) (uint64, error)
	HeaderByNumber(ctx context.Context, number *big.Int) (*types.Header, error)
	FilterLogs(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error)
}

// DepositConfig says where brokers pay and how to read it.
type DepositConfig struct {
	// RPCURL must serve eth_getLogs; Binance's public nodes refuse it.
	RPCURL          string
	TreasuryAddress string
	Confirmations   int64
	// ScanBlocks is the widest range of one eth_getLogs call.
	ScanBlocks int64
}

// DepositScanner lists the vault token's transfers to the treasury.
type DepositScanner struct {
	client        LogClient
	chainID       int64
	token         common.Address
	treasury      common.Address
	vault         common.Address
	decimals      int32
	confirmations int64
	span, overlap int64
	chainChecked  bool
}

var _ contracts.DepositSource = (*DepositScanner)(nil)

// DepositScanner connects to cfg.RPCURL and reads transfers of this client's token.
func (c *BscChainClient) DepositScanner(cfg DepositConfig) (*DepositScanner, error) {
	client, err := dialRPC(cfg.RPCURL)
	if err != nil {
		return nil, fmt.Errorf("dial settlement rpc node (%s): %w", RedactRPCURL(cfg.RPCURL), err)
	}
	return c.depositScannerWith(client, cfg)
}

func (c *BscChainClient) depositScannerWith(client LogClient, cfg DepositConfig) (*DepositScanner, error) {
	if !common.IsHexAddress(cfg.TreasuryAddress) {
		return nil, fmt.Errorf("invalid SETTLEMENT_TREASURY_ADDRESS: %s", cfg.TreasuryAddress)
	}
	treasury := common.HexToAddress(cfg.TreasuryAddress)
	switch treasury {
	case common.Address{}:
		return nil, errors.New("SETTLEMENT_TREASURY_ADDRESS must not be the zero address")
	case c.vaultAddr:
		return nil, errors.New("SETTLEMENT_TREASURY_ADDRESS must not be the vault: it cannot pay out tokens that were sent to it directly")
	case c.fromAddr:
		return nil, errors.New("SETTLEMENT_TREASURY_ADDRESS must not be the hot wallet, whose key is on the server")
	}
	span := cfg.ScanBlocks
	if span <= 0 {
		span = DefaultDepositScanBlocks
	}
	return &DepositScanner{
		client: client, chainID: c.chainID.Int64(), token: c.usdtAddr, treasury: treasury, vault: c.vaultAddr, decimals: c.decimals,
		confirmations: cfg.Confirmations, span: span, overlap: min(depositOverlap, span/2),
	}, nil
}

func (s *DepositScanner) Account() contracts.DepositAccount {
	return contracts.DepositAccount{ChainID: s.chainID, Token: lowerHex(s.token), Treasury: lowerHex(s.treasury)}
}

func lowerHex(a common.Address) string { return strings.ToLower(a.Hex()) }

// Scan is not safe for concurrent use.
func (s *DepositScanner) Scan(ctx context.Context, after int64) (contracts.DepositScan, error) {
	if !s.chainChecked {
		id, err := s.client.ChainID(ctx)
		if err != nil {
			return contracts.DepositScan{}, fmt.Errorf("read chain id of the settlement rpc: %w", err)
		}
		if !id.IsInt64() || id.Int64() != s.chainID {
			return contracts.DepositScan{}, fmt.Errorf("settlement rpc serves chain %s, the vault is on %d", id, s.chainID)
		}
		s.chainChecked = true
	}
	head, err := s.client.BlockNumber(ctx)
	if err != nil {
		return contracts.DepositScan{}, fmt.Errorf("get current block number: %w", err)
	}
	safe := int64(head) - s.confirmations
	if after <= 0 {
		return contracts.DepositScan{To: max(safe, 1)}, nil
	}
	if safe <= after {
		return contracts.DepositScan{To: after}, nil
	}
	from := max(after+1-s.overlap, 1)
	to := min(from+s.span-1, safe)
	logs, err := s.client.FilterLogs(ctx, ethereum.FilterQuery{
		FromBlock: big.NewInt(from), ToBlock: big.NewInt(to), Addresses: []common.Address{s.token},
		Topics: [][]common.Hash{{transferTopic}, nil, {common.BytesToHash(s.treasury.Bytes())}},
	})
	if err != nil {
		return contracts.DepositScan{}, fmt.Errorf("read transfers to the treasury in blocks %d-%d: %w", from, to, err)
	}
	scan := contracts.DepositScan{To: to, More: to < safe}
	times := map[uint64]time.Time{}
	for _, l := range logs {
		// The filter is repeated here: a deposit releases money, so the node's word is not enough.
		if l.Removed || l.Address != s.token || len(l.Topics) != 3 || l.Topics[0] != transferTopic || len(l.Data) != 32 ||
			common.BytesToAddress(l.Topics[2].Bytes()) != s.treasury || l.BlockNumber < uint64(from) || l.BlockNumber > uint64(to) {
			continue
		}
		sender := common.BytesToAddress(l.Topics[1].Bytes())
		if sender == s.treasury || sender == s.vault { // our own money moving
			continue
		}
		amount := BigIntToDecimal(new(big.Int).SetBytes(l.Data), s.decimals).Truncate(depositDecimals)
		if !amount.IsPositive() { // anyone can make a transfer of 0 in a broker's name
			continue
		}
		at, ok := times[l.BlockNumber]
		if !ok {
			header, err := s.client.HeaderByNumber(ctx, new(big.Int).SetUint64(l.BlockNumber))
			if err != nil {
				return contracts.DepositScan{}, fmt.Errorf("get block %d: %w", l.BlockNumber, err)
			}
			at = time.Unix(int64(header.Time), 0).UTC()
			times[l.BlockNumber] = at
		}
		scan.Deposits = append(scan.Deposits, contracts.Deposit{
			TxHash: strings.ToLower(l.TxHash.Hex()), LogIndex: int(l.Index), Block: int64(l.BlockNumber), At: at, From: lowerHex(sender), Amount: amount,
		})
	}
	return scan, nil
}
