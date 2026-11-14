package blockchain

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

var (
	// transferMethodID is the first 4 bytes of Keccak256("transfer(address,uint256)")
	transferMethodID = []byte{0xa9, 0x05, 0x9c, 0xbb}

	// balanceOfMethodID is the first 4 bytes of Keccak256("balanceOf(address)")
	balanceOfMethodID = []byte{0x70, 0xa0, 0x82, 0x31}

	// minBscGasPrice is 3 gwei (standard minimum gas price on BSC)
	minBscGasPrice = big.NewInt(3000000000)

	// defaultBscGasLimit is 100,000 for standard BEP-20 transfer
	defaultBscGasLimit uint64 = 100000

	// defaultUsdtDecimals is 18 for BEP-20 USDT on BSC
	defaultUsdtDecimals int32 = 18
)

// EVMClient abstracts the underlying ethclient JSON-RPC calls for testability and DI.
type EVMClient interface {
	TransactionReceipt(ctx context.Context, txHash common.Hash) (*types.Receipt, error)
	BlockNumber(ctx context.Context) (uint64, error)
	SendTransaction(ctx context.Context, tx *types.Transaction) error
	PendingNonceAt(ctx context.Context, account common.Address) (uint64, error)
	SuggestGasPrice(ctx context.Context) (*big.Int, error)
	BalanceAt(ctx context.Context, account common.Address, blockNumber *big.Int) (*big.Int, error)
	CallContract(ctx context.Context, msg ethereum.CallMsg, blockNumber *big.Int) ([]byte, error)
	ChainID(ctx context.Context) (*big.Int, error)
}

// BscConfig holds the connection and contract parameters for BSC.
type BscConfig struct {
	RPCURL              string
	ChainID             *big.Int
	HotWalletPrivateKey string
	USDTContractAddress string
	USDTDecimals        int32
	GasLimit            uint64
}

// BscChainClient implements ChainClient against real BSC nodes (EVM-compatible).
type BscChainClient struct {
	client     EVMClient
	privateKey *ecdsa.PrivateKey
	fromAddr   common.Address
	usdtAddr   common.Address
	chainID    *big.Int
	decimals   int32
	gasLimit   uint64
	logger     logger.Logger
	mu         sync.Mutex
}

var _ ChainClient = (*BscChainClient)(nil)

// NewBscChainClient creates a production BscChainClient connected to an RPC node.
func NewBscChainClient(cfg BscConfig, log logger.Logger) (*BscChainClient, error) {
	if cfg.RPCURL == "" {
		return nil, errors.New("bsc_rpc_url is required")
	}

	dialClient, err := ethclient.Dial(cfg.RPCURL)
	if err != nil {
		return nil, fmt.Errorf("dial bsc rpc node (%s): %w", cfg.RPCURL, err)
	}

	return NewBscChainClientWithEVM(dialClient, cfg, log)
}

// NewBscChainClientWithEVM creates a BscChainClient using an existing EVMClient (for testing or custom wrappers).
func NewBscChainClientWithEVM(client EVMClient, cfg BscConfig, log logger.Logger) (*BscChainClient, error) {
	if client == nil {
		return nil, errors.New("evm client is nil")
	}
	if log == nil {
		log = logger.NewNopLogger()
	}

	// 1. Parse Private Key
	cleanKey := strings.TrimPrefix(strings.TrimSpace(cfg.HotWalletPrivateKey), "0x")
	if cleanKey == "" {
		return nil, errors.New("hot_wallet_private_key is required for bsc chain client")
	}
	privKey, err := crypto.HexToECDSA(cleanKey)
	if err != nil {
		return nil, fmt.Errorf("invalid hot wallet private key: %w", err)
	}
	fromAddr := crypto.PubkeyToAddress(privKey.PublicKey)

	// 2. Parse Contract Address
	if !common.IsHexAddress(cfg.USDTContractAddress) {
		return nil, fmt.Errorf("invalid usdt contract address: %s", cfg.USDTContractAddress)
	}
	usdtAddr := common.HexToAddress(cfg.USDTContractAddress)

	// 3. Resolve Chain ID
	chainID := cfg.ChainID
	if chainID == nil || chainID.Sign() <= 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		detected, err := client.ChainID(ctx)
		cancel()
		if err != nil {
			// Fallback to BSC Mainnet 56
			log.Warn("could not auto-detect chain ID from RPC, using default BSC Mainnet 56", logger.Error(err))
			chainID = big.NewInt(56)
		} else {
			chainID = detected
		}
	}

	decimals := cfg.USDTDecimals
	if decimals <= 0 {
		decimals = defaultUsdtDecimals
	}

	gasLimit := cfg.GasLimit
	if gasLimit == 0 {
		gasLimit = defaultBscGasLimit
	}

	log.Info("initialized BSC Chain Client",
		logger.String("from_address", fromAddr.Hex()),
		logger.String("usdt_contract", usdtAddr.Hex()),
		logger.String("chain_id", chainID.String()),
	)

	return &BscChainClient{
		client:     client,
		privateKey: privKey,
		fromAddr:   fromAddr,
		usdtAddr:   usdtAddr,
		chainID:    chainID,
		decimals:   decimals,
		gasLimit:   gasLimit,
		logger:     log,
	}, nil
}

// HotWalletAddress returns the derived public address of the configured private key.
func (c *BscChainClient) HotWalletAddress() common.Address {
	return c.fromAddr
}

// SignTransfer encodes the BEP-20 transfer and signs it locally with the hot wallet key.
func (c *BscChainClient) SignTransfer(ctx context.Context, toAddress string, amount decimal.Decimal) (*SignedTx, error) {
	if !common.IsHexAddress(toAddress) {
		return nil, fmt.Errorf("invalid recipient BSC address: %s", toAddress)
	}
	if amount.Sign() <= 0 {
		return nil, fmt.Errorf("invalid transfer amount: %s", amount.String())
	}
	toAddr := common.HexToAddress(toAddress)

	// 1. Encode ABI data for transfer(address,uint256)
	amountWei := DecimalToBigInt(amount, c.decimals)
	data := make([]byte, 68)
	copy(data[0:4], transferMethodID)
	copy(data[4+12:36], toAddr.Bytes()) // Pad 20 bytes to 32 bytes

	amountBytes := amountWei.Bytes()
	copy(data[36+32-len(amountBytes):68], amountBytes) // Pad uint256 to 32 bytes

	// 2. Fetch pending nonce
	c.mu.Lock()
	defer c.mu.Unlock()

	nonce, err := c.client.PendingNonceAt(ctx, c.fromAddr)
	if err != nil {
		return nil, fmt.Errorf("get pending nonce: %w", err)
	}

	// 3. Resolve gas price (enforce BSC minimum 3 gwei)
	gasPrice, err := c.client.SuggestGasPrice(ctx)
	if err != nil {
		c.logger.Warn("suggest gas price failed, using min 3 gwei", logger.Error(err))
		gasPrice = minBscGasPrice
	} else if gasPrice == nil || gasPrice.Cmp(minBscGasPrice) < 0 {
		gasPrice = minBscGasPrice
	}

	// 4. Construct EVM transaction to USDT Contract
	tx := types.NewTx(&types.LegacyTx{
		Nonce:    nonce,
		To:       &c.usdtAddr,
		Value:    big.NewInt(0),
		Gas:      c.gasLimit,
		GasPrice: gasPrice,
		Data:     data,
	})

	// 5. Sign with EIP-155 signer
	signer := types.NewEIP155Signer(c.chainID)
	signedTx, err := types.SignTx(tx, signer, c.privateKey)
	if err != nil {
		return nil, fmt.Errorf("sign transaction: %w", err)
	}

	raw, err := signedTx.MarshalBinary()
	if err != nil {
		return nil, fmt.Errorf("marshal signed transaction: %w", err)
	}

	return &SignedTx{
		Hash: signedTx.Hash().Hex(),
		Raw:  raw,
	}, nil
}

// Broadcast broadcasts the raw signed transaction to the BSC RPC node.
func (c *BscChainClient) Broadcast(ctx context.Context, tx *SignedTx) error {
	if tx == nil || len(tx.Raw) == 0 {
		return errors.New("empty transaction payload")
	}

	var signedTx types.Transaction
	if err := signedTx.UnmarshalBinary(tx.Raw); err != nil {
		return fmt.Errorf("unmarshal transaction binary: %w", err)
	}

	err := c.client.SendTransaction(ctx, &signedTx)
	if err != nil {
		errLower := strings.ToLower(err.Error())
		// If already in the pool / mempool, treat as successful broadcast
		if strings.Contains(errLower, "already known") ||
			strings.Contains(errLower, "known transaction") ||
			strings.Contains(errLower, "transaction already in pool") {
			c.logger.Info("transaction already known in pool", logger.String("tx_hash", tx.Hash))
			return nil
		}

		// Permanent network rejections trigger a refund
		if strings.Contains(errLower, "execution reverted") ||
			strings.Contains(errLower, "invalid sender") ||
			strings.Contains(errLower, "insufficient funds for gas") ||
			strings.Contains(errLower, "gas limit exceeded") {
			c.logger.Error("transaction rejected by network", logger.String("tx_hash", tx.Hash), logger.Error(err))
			return ErrRejected
		}

		return err
	}

	c.logger.Info("broadcast payout transaction to BSC", logger.String("tx_hash", tx.Hash))
	return nil
}

// GetReceipt queries the transaction receipt and current block number from BSC.
func (c *BscChainClient) GetReceipt(ctx context.Context, txHash string) (Receipt, error) {
	currentBlock, err := c.client.BlockNumber(ctx)
	if err != nil {
		return Receipt{}, fmt.Errorf("get current block number: %w", err)
	}

	hash := common.HexToHash(txHash)
	receipt, err := c.client.TransactionReceipt(ctx, hash)
	if err != nil {
		if errors.Is(err, ethereum.NotFound) || strings.Contains(strings.ToLower(err.Error()), "not found") {
			return Receipt{
				Found:        false,
				CurrentBlock: int64(currentBlock),
			}, nil
		}
		return Receipt{}, err
	}

	return Receipt{
		Found:        true,
		Success:      receipt.Status == types.ReceiptStatusSuccessful,
		BlockNumber:  receipt.BlockNumber.Int64(),
		CurrentBlock: int64(currentBlock),
	}, nil
}

// GetHotWalletBalance queries both native gas (BNB) and BEP-20 USDT contract balances.
func (c *BscChainClient) GetHotWalletBalance(ctx context.Context) (decimal.Decimal, decimal.Decimal, error) {
	// 1. Native BNB balance
	bnbWei, err := c.client.BalanceAt(ctx, c.fromAddr, nil)
	if err != nil {
		return decimal.Zero, decimal.Zero, fmt.Errorf("get BNB native balance: %w", err)
	}
	nativeGas := BigIntToDecimal(bnbWei, 18)

	// 2. BEP-20 USDT token balance via balanceOf(c.fromAddr)
	data := make([]byte, 36)
	copy(data[0:4], balanceOfMethodID)
	copy(data[4+12:36], c.fromAddr.Bytes())

	msg := ethereum.CallMsg{
		To:   &c.usdtAddr,
		Data: data,
	}

	result, err := c.client.CallContract(ctx, msg, nil)
	if err != nil {
		return nativeGas, decimal.Zero, fmt.Errorf("query USDT balance: %w", err)
	}

	usdtWei := new(big.Int).SetBytes(result)
	usdtBalance := BigIntToDecimal(usdtWei, c.decimals)

	return nativeGas, usdtBalance, nil
}

// DecimalToBigInt converts a decimal amount (e.g. 100.5) to a scaled integer *big.Int using the given decimal places.
func DecimalToBigInt(amount decimal.Decimal, decimals int32) *big.Int {
	scaled := amount.Mul(decimal.New(1, decimals))
	bi, ok := new(big.Int).SetString(scaled.Floor().String(), 10)
	if !ok {
		return big.NewInt(0)
	}
	return bi
}

// BigIntToDecimal converts a *big.Int with given decimal places back into decimal.Decimal.
func BigIntToDecimal(val *big.Int, decimals int32) decimal.Decimal {
	if val == nil {
		return decimal.Zero
	}
	return decimal.NewFromBigInt(val, -decimals)
}
