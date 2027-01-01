package blockchain

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

var (
	// transferMethodID is the first 4 bytes of Keccak256("transfer(address,uint256)")
	transferMethodID = []byte{0xa9, 0x05, 0x9c, 0xbb}

	// allocateAndClaimMethodID is the first 4 bytes of Keccak256("allocateAndClaim(bytes32,address,uint256,uint256,uint256,uint256,uint256)")
	allocateAndClaimMethodID = []byte{0x98, 0x9c, 0x11, 0xa7}

	// availableToAllocateMethodID is the first 4 bytes of Keccak256("availableToAllocate()")
	availableToAllocateMethodID = []byte{0x4a, 0xdf, 0x31, 0xc3}

	// decimalsMethodID is the first 4 bytes of Keccak256("decimals()")
	decimalsMethodID = []byte{0x31, 0x3c, 0xe5, 0x67}

	tokenMethodID            = methodID("token()")
	maxPayoutAmountMethodID  = methodID("maxPayoutAmount()")
	dailyPayoutLimitMethodID = methodID("dailyPayoutLimit()")

	pausedMethodID         = methodID("paused()")
	dailyRemainingMethodID = methodID("remainingDailyLimit()")
	isSanctionedMethodID   = methodID("isSanctioned(address)")

	isPaidMethodID = methodID("isPaid(bytes32)")
	paidOutTopic   = crypto.Keccak256Hash([]byte("PaidOut(bytes32,address,uint256,uint256,uint256,uint256)"))

	// minBscGasPrice is the least we pay per gas, 3 gwei, also when the node suggests less or nothing.
	minBscGasPrice = big.NewInt(3000000000)

	// minBscTestnetGasPrice is 0.1 gwei, what BSC testnet asks for: faucets give little tBNB, and the floor above spends it 30 times faster.
	minBscTestnetGasPrice = big.NewInt(100000000)
	bscTestnetChainID     = big.NewInt(97)

	// defaultMaxBscGasPrice caps suggested gas price at 50 gwei unless overridden.
	defaultMaxBscGasPrice = big.NewInt(50000000000)

	// defaultVaultGasLimit is 300,000 for allocateAndClaim execution on ZentrixRebateVault
	defaultVaultGasLimit uint64 = 300000

	// defaultPayoutDeadline applies when the caller sets no Expiry
	defaultPayoutDeadline = time.Hour
)

// startupRPCTimeout bounds the chain checks done once at startup.
const startupRPCTimeout = 10 * time.Second

func methodID(signature string) []byte {
	return crypto.Keccak256([]byte(signature))[:4]
}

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
	HeaderByNumber(ctx context.Context, number *big.Int) (*types.Header, error)
}

// BscConfig holds the connection and contract parameters for BSC.
type BscConfig struct {
	RPCURL               string
	ChainID              *big.Int
	HotWalletPrivateKey  string
	USDTContractAddress  string
	VaultContractAddress string
	// SanctionsOracleAddress is optional; empty turns address screening off.
	SanctionsOracleAddress string
	USDTDecimals           int32
	GasLimit               uint64
	MaxGasPrice            *big.Int
}

// BscChainClient implements ChainClient against real BSC nodes (EVM-compatible).
type BscChainClient struct {
	client      EVMClient
	privateKey  *ecdsa.PrivateKey
	fromAddr    common.Address
	usdtAddr    common.Address
	vaultAddr   common.Address
	oracleAddr  common.Address // zero when screening is off
	chainID     *big.Int
	decimals    int32
	gasLimit    uint64
	minGasPrice *big.Int
	maxGasPrice *big.Int
	logger      logger.Logger
	mu          sync.Mutex
}

// RedactRPCURL strips credentials, query params, and path tokens so RPC API keys are never logged.
func RedactRPCURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "[redacted-rpc-url]"
	}
	return u.Scheme + "://" + u.Host
}

var _ ChainClient = (*BscChainClient)(nil)

// NewBscChainClient creates a production BscChainClient connected to an RPC node.
func NewBscChainClient(cfg BscConfig, log logger.Logger) (*BscChainClient, error) {
	if cfg.RPCURL == "" {
		return nil, errors.New("bsc_rpc_url is required")
	}

	dialClient, err := dialRPC(cfg.RPCURL)
	if err != nil {
		return nil, fmt.Errorf("dial bsc rpc node (%s): %w", RedactRPCURL(cfg.RPCURL), err)
	}

	return NewBscChainClientWithEVM(dialClient, cfg, log)
}

// dialRPC keeps the API key in raw out of logs and stored errors. HTTP errors quote the URL that was called, so the
// client only knows the redacted one and its transport calls the real one.
func dialRPC(raw string) (*ethclient.Client, error) {
	endpoint, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("not a valid URL") // err quotes raw
	}
	if endpoint.Scheme != "http" && endpoint.Scheme != "https" {
		return ethclient.Dial(raw)
	}
	client, err := rpc.DialOptions(context.Background(), RedactRPCURL(raw), rpc.WithHTTPClient(&http.Client{Transport: rpcTransport{endpoint}}))
	if err != nil {
		return nil, err
	}
	return ethclient.NewClient(client), nil
}

type rpcTransport struct{ endpoint *url.URL }

func (t rpcTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Response == nil { // a redirect goes where the node sent it
		req = req.Clone(req.Context())
		req.URL = t.endpoint
		if u := t.endpoint.User; u != nil {
			password, _ := u.Password()
			req.SetBasicAuth(u.Username(), password)
		}
	}
	return http.DefaultTransport.RoundTrip(req)
}

// NewBscChainClientWithEVM creates a BscChainClient using an existing EVMClient (for testing or custom wrappers).
func NewBscChainClientWithEVM(client EVMClient, cfg BscConfig, log logger.Logger) (*BscChainClient, error) {
	if client == nil {
		return nil, errors.New("evm client is nil")
	}
	if log == nil {
		log = logger.NewNopLogger()
	}

	cleanKey := strings.TrimPrefix(strings.TrimSpace(cfg.HotWalletPrivateKey), "0x")
	if cleanKey == "" {
		return nil, errors.New("hot_wallet_private_key is required for bsc chain client")
	}
	privKey, err := crypto.HexToECDSA(cleanKey)
	if err != nil {
		return nil, fmt.Errorf("invalid hot wallet private key: %w", err)
	}
	fromAddr := crypto.PubkeyToAddress(privKey.PublicKey)

	if !common.IsHexAddress(cfg.USDTContractAddress) {
		return nil, fmt.Errorf("invalid usdt contract address: %s", cfg.USDTContractAddress)
	}
	usdtAddr := common.HexToAddress(cfg.USDTContractAddress)

	if cfg.VaultContractAddress == "" {
		return nil, errors.New("VAULT_CONTRACT_ADDRESS is required in bsc mode")
	}
	if !common.IsHexAddress(cfg.VaultContractAddress) {
		return nil, fmt.Errorf("invalid vault contract address: %s", cfg.VaultContractAddress)
	}
	vaultAddr := common.HexToAddress(cfg.VaultContractAddress)
	if vaultAddr == (common.Address{}) {
		return nil, errors.New("VAULT_CONTRACT_ADDRESS must not be the zero address")
	}

	ctx, cancel := context.WithTimeout(context.Background(), startupRPCTimeout)
	defer cancel()

	chainID, err := resolveChainID(ctx, client, cfg.ChainID)
	if err != nil {
		return nil, err
	}

	tokenAddr, err := callAddress(ctx, client, vaultAddr, tokenMethodID)
	if err != nil {
		return nil, fmt.Errorf("read vault token(): %w", err)
	}
	if tokenAddr != usdtAddr {
		log.WithContext(ctx).Warn("configured usdt contract differs from the vault token, using the vault token",
			logger.String("configured", usdtAddr.Hex()), logger.String("vault_token", tokenAddr.Hex()))
	}

	decimals, err := resolveDecimals(ctx, client, tokenAddr, cfg.USDTDecimals)
	if err != nil {
		return nil, err
	}

	var oracleAddr common.Address
	if cfg.SanctionsOracleAddress != "" {
		if !common.IsHexAddress(cfg.SanctionsOracleAddress) {
			return nil, fmt.Errorf("invalid SANCTIONS_ORACLE_ADDRESS: %s", cfg.SanctionsOracleAddress)
		}
		oracleAddr = common.HexToAddress(cfg.SanctionsOracleAddress)
		// An address without the oracle on this chain would hold every payout, so refuse to start.
		if _, err := callSanctioned(ctx, client, oracleAddr, fromAddr); err != nil {
			return nil, fmt.Errorf("SANCTIONS_ORACLE_ADDRESS: %w", err)
		}
	}

	gasLimit := cfg.GasLimit
	if gasLimit == 0 {
		gasLimit = defaultVaultGasLimit
	}

	minGasPrice := minBscGasPrice
	if chainID.Cmp(bscTestnetChainID) == 0 {
		minGasPrice = minBscTestnetGasPrice
	}
	maxGasPrice := cfg.MaxGasPrice
	if maxGasPrice == nil || maxGasPrice.Sign() <= 0 {
		maxGasPrice = new(big.Int).Set(defaultMaxBscGasPrice)
	}

	log.WithContext(ctx).Info("initialized BSC Chain Client",
		logger.String("from_address", fromAddr.Hex()),
		logger.String("usdt_contract", tokenAddr.Hex()),
		logger.String("vault_contract", vaultAddr.Hex()),
		logger.String("chain_id", chainID.String()),
		logger.Int("decimals", int(decimals)),
	)

	return &BscChainClient{
		client:      client,
		privateKey:  privKey,
		fromAddr:    fromAddr,
		usdtAddr:    tokenAddr,
		vaultAddr:   vaultAddr,
		oracleAddr:  oracleAddr,
		chainID:     chainID,
		decimals:    decimals,
		gasLimit:    gasLimit,
		minGasPrice: minGasPrice,
		maxGasPrice: maxGasPrice,
		logger:      log,
	}, nil
}

// resolveChainID reads eth_chainId and fails when it differs from a configured (non-zero) chain ID.
func resolveChainID(ctx context.Context, client EVMClient, configured *big.Int) (*big.Int, error) {
	detected, err := client.ChainID(ctx)
	if err != nil {
		return nil, fmt.Errorf("read chain id from rpc: %w", err)
	}
	if detected == nil || detected.Sign() <= 0 {
		return nil, fmt.Errorf("rpc returned invalid chain id %v", detected)
	}
	if configured != nil && configured.Sign() > 0 && configured.Cmp(detected) != 0 {
		return nil, fmt.Errorf("chain id mismatch: configured %s, rpc reports %s", configured, detected)
	}
	return detected, nil
}

// resolveDecimals reads the token's decimals() and fails when it differs from a configured (non-zero) value.
func resolveDecimals(ctx context.Context, client EVMClient, token common.Address, configured int32) (int32, error) {
	raw, err := callUint(ctx, client, token, decimalsMethodID)
	if err != nil {
		return 0, fmt.Errorf("read token decimals(): %w", err)
	}
	if !raw.IsInt64() || raw.Int64() <= 0 || raw.Int64() > 36 {
		return 0, fmt.Errorf("token %s returned invalid decimals %s", token.Hex(), raw)
	}
	detected := int32(raw.Int64())
	if configured > 0 && configured != detected {
		return 0, fmt.Errorf("token decimals mismatch: configured %d, token %s reports %d", configured, token.Hex(), detected)
	}
	return detected, nil
}

func callUint(ctx context.Context, client EVMClient, to common.Address, selector []byte) (*big.Int, error) {
	out, err := client.CallContract(ctx, ethereum.CallMsg{To: &to, Data: selector}, nil)
	if err != nil {
		return nil, err
	}
	if len(out) < 32 {
		return nil, fmt.Errorf("short return data (%d bytes) from %s", len(out), to.Hex())
	}
	return new(big.Int).SetBytes(out[:32]), nil
}

func callAddress(ctx context.Context, client EVMClient, to common.Address, selector []byte) (common.Address, error) {
	v, err := callUint(ctx, client, to, selector)
	if err != nil {
		return common.Address{}, err
	}
	if v.BitLen() > 160 || v.Sign() == 0 {
		return common.Address{}, fmt.Errorf("invalid address returned by %s", to.Hex())
	}
	return common.BigToAddress(v), nil
}

// VaultLimits reads the vault's maxPayoutAmount and dailyPayoutLimit in token units.
func (c *BscChainClient) VaultLimits(ctx context.Context) (maxPayout, daily decimal.Decimal, err error) {
	if c.vaultAddr == (common.Address{}) {
		return decimal.Zero, decimal.Zero, errors.New("vault contract is not configured")
	}
	maxRaw, err := callUint(ctx, c.client, c.vaultAddr, maxPayoutAmountMethodID)
	if err != nil {
		return decimal.Zero, decimal.Zero, fmt.Errorf("read vault maxPayoutAmount(): %w", err)
	}
	dailyRaw, err := callUint(ctx, c.client, c.vaultAddr, dailyPayoutLimitMethodID)
	if err != nil {
		return decimal.Zero, decimal.Zero, fmt.Errorf("read vault dailyPayoutLimit(): %w", err)
	}
	return BigIntToDecimal(maxRaw, c.decimals), BigIntToDecimal(dailyRaw, c.decimals), nil
}

// VaultPaused reads the vault's paused().
func (c *BscChainClient) VaultPaused(ctx context.Context) (bool, error) {
	v, err := callUint(ctx, c.client, c.vaultAddr, pausedMethodID)
	if err != nil {
		return false, fmt.Errorf("read vault paused(): %w", err)
	}
	return v.Sign() != 0, nil
}

// VaultAvailable reads the vault's availableToAllocate() in token units.
func (c *BscChainClient) VaultAvailable(ctx context.Context) (decimal.Decimal, error) {
	v, err := callUint(ctx, c.client, c.vaultAddr, availableToAllocateMethodID)
	if err != nil {
		return decimal.Zero, fmt.Errorf("read vault availableToAllocate(): %w", err)
	}
	return BigIntToDecimal(v, c.decimals), nil
}

// VaultDailyRemaining reads the vault's remainingDailyLimit() in token units.
func (c *BscChainClient) VaultDailyRemaining(ctx context.Context) (decimal.Decimal, error) {
	v, err := callUint(ctx, c.client, c.vaultAddr, dailyRemainingMethodID)
	if err != nil {
		return decimal.Zero, fmt.Errorf("read vault remainingDailyLimit(): %w", err)
	}
	return BigIntToDecimal(v, c.decimals), nil
}

// IsSanctioned asks the configured oracle about address.
func (c *BscChainClient) IsSanctioned(ctx context.Context, address common.Address) (bool, error) {
	if c.oracleAddr == (common.Address{}) {
		return false, nil
	}
	return callSanctioned(ctx, c.client, c.oracleAddr, address)
}

func callSanctioned(ctx context.Context, client EVMClient, oracle, address common.Address) (bool, error) {
	v, err := callUint(ctx, client, oracle, append(slices.Clone(isSanctionedMethodID), common.LeftPadBytes(address.Bytes(), 32)...))
	if err != nil {
		return false, fmt.Errorf("read isSanctioned(): %w", err)
	}
	return v.Sign() != 0, nil
}

// HotWalletAddress returns the derived public address of the configured private key.
func (c *BscChainClient) HotWalletAddress() common.Address {
	return c.fromAddr
}

// VaultAddress returns the configured ZentrixRebateVault contract address.
func (c *BscChainClient) VaultAddress() common.Address {
	return c.vaultAddr
}

// Vault identifies the configured vault on the chain the RPC node serves.
func (c *BscChainClient) Vault() Vault {
	return Vault{ChainID: c.chainID.Int64(), Address: c.vaultAddr}
}

// SignPayout signs a call to allocateAndClaim on the ZentrixRebateVault contract (Option 1A Automated Push).
func (c *BscChainClient) SignPayout(ctx context.Context, req PayoutRequest) (*SignedTx, error) {
	if c.vaultAddr == (common.Address{}) {
		return nil, errors.New("vault contract is not configured")
	}

	if !common.IsHexAddress(req.ToAddress) {
		return nil, fmt.Errorf("%w: invalid recipient BSC address: %s", ErrUnpayable, req.ToAddress)
	}
	if req.GrossAmount.Sign() <= 0 || req.NetAmount.Sign() <= 0 {
		return nil, fmt.Errorf("%w: invalid payout amounts: gross=%s, net=%s", ErrUnpayable, req.GrossAmount.String(), req.NetAmount.String())
	}

	recipient := common.HexToAddress(req.ToAddress)
	payoutID := PayoutID(req.WithdrawalID)

	// Calculate standard fee units based on token decimals: feeUnit = 10^decimals / 20 ($0.05)
	feeUnit := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(c.decimals)), nil)
	feeUnit = feeUnit.Div(feeUnit, big.NewInt(20))
	relayerFee := new(big.Int).Set(feeUnit)            // 50,000 for 6 dec ($0.05)
	devFee := new(big.Int).Mul(feeUnit, big.NewInt(3)) // 150,000 for 6 dec ($0.15)

	grossAmountWei := DecimalToBigInt(req.GrossAmount, c.decimals)
	netAmountWei := DecimalToBigInt(req.NetAmount, c.decimals)

	// Invariant check required by ZentrixRebateVault: grossAmount == netAmount + relayerFee + devFee
	splitTotal := new(big.Int).Add(netAmountWei, relayerFee)
	splitTotal.Add(splitTotal, devFee)
	if grossAmountWei.Cmp(splitTotal) != 0 {
		return nil, fmt.Errorf("%w: gross amount %s does not match split total %s (net: %s + relayerFee: %s + devFee: %s)", ErrUnpayable,
			grossAmountWei.String(), splitTotal.String(), netAmountWei.String(), relayerFee.String(), devFee.String())
	}

	expiry := req.Expiry
	if expiry == nil || expiry.Sign() <= 0 {
		// Short default so a stuck tx expires long before anyone reviews it.
		expiry = big.NewInt(time.Now().Add(defaultPayoutDeadline).Unix())
	}

	data := packAllocateAndClaim(payoutID, recipient, grossAmountWei, netAmountWei, relayerFee, devFee, expiry)

	c.mu.Lock()
	defer c.mu.Unlock()

	nonce, err := c.client.PendingNonceAt(ctx, c.fromAddr)
	if err != nil {
		return nil, fmt.Errorf("get pending nonce: %w", err)
	}

	gasPrice, err := c.suggestSafeGasPrice(ctx)
	if err != nil {
		return nil, err
	}

	gasLimit := c.gasLimit
	if gasLimit < defaultVaultGasLimit {
		gasLimit = defaultVaultGasLimit
	}

	tx := types.NewTx(&types.LegacyTx{
		Nonce:    nonce,
		To:       &c.vaultAddr,
		Value:    big.NewInt(0),
		Gas:      gasLimit,
		GasPrice: gasPrice,
		Data:     data,
	})

	signer := types.NewEIP155Signer(c.chainID)
	signedTx, err := types.SignTx(tx, signer, c.privateKey)
	if err != nil {
		return nil, fmt.Errorf("sign vault transaction: %w", err)
	}

	raw, err := signedTx.MarshalBinary()
	if err != nil {
		return nil, fmt.Errorf("marshal signed transaction: %w", err)
	}

	return &SignedTx{
		Hash:  signedTx.Hash().Hex(),
		Raw:   raw,
		Vault: c.Vault(),
	}, nil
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

	amountWei := DecimalToBigInt(amount, c.decimals)
	data := make([]byte, 68)
	copy(data[0:4], transferMethodID)
	copy(data[4+12:36], toAddr.Bytes())

	amountBytes := amountWei.Bytes()
	copy(data[36+32-len(amountBytes):68], amountBytes)

	c.mu.Lock()
	defer c.mu.Unlock()

	nonce, err := c.client.PendingNonceAt(ctx, c.fromAddr)
	if err != nil {
		return nil, fmt.Errorf("get pending nonce: %w", err)
	}

	gasPrice, err := c.suggestSafeGasPrice(ctx)
	if err != nil {
		return nil, err
	}

	tx := types.NewTx(&types.LegacyTx{
		Nonce:    nonce,
		To:       &c.usdtAddr,
		Value:    big.NewInt(0),
		Gas:      c.gasLimit,
		GasPrice: gasPrice,
		Data:     data,
	})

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

func (c *BscChainClient) suggestSafeGasPrice(ctx context.Context) (*big.Int, error) {
	gasPrice, err := c.client.SuggestGasPrice(ctx)
	if err != nil {
		c.logger.WithContext(ctx).Warn("suggest gas price failed, using the minimum", logger.String("min_wei", c.minGasPrice.String()), logger.Error(err))
		return new(big.Int).Set(c.minGasPrice), nil
	}
	if gasPrice == nil || gasPrice.Cmp(c.minGasPrice) < 0 {
		return new(big.Int).Set(c.minGasPrice), nil
	}
	if c.maxGasPrice != nil && c.maxGasPrice.Sign() > 0 && gasPrice.Cmp(c.maxGasPrice) > 0 {
		return nil, fmt.Errorf("suggested gas price %s exceeds max allowed %s", gasPrice.String(), c.maxGasPrice.String())
	}
	return gasPrice, nil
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
	if to := signedTx.To(); to == nil || *to != c.vaultAddr || signedTx.ChainId().Cmp(c.chainID) != 0 {
		return errors.New("transaction was signed for another vault or chain")
	}

	err := c.client.SendTransaction(ctx, &signedTx)
	if err != nil {
		errLower := strings.ToLower(err.Error())
		if strings.Contains(errLower, "already known") ||
			strings.Contains(errLower, "known transaction") ||
			strings.Contains(errLower, "transaction already in pool") {
			c.logger.WithContext(ctx).Info("transaction already known in pool", logger.String("tx_hash", tx.Hash))
			return nil
		}

		return err
	}

	c.logger.WithContext(ctx).Info("broadcast payout transaction to BSC", logger.String("tx_hash", tx.Hash))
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
		Payouts:      c.paidOut(receipt.Logs),
	}, nil
}

// paidOut reads every PaidOut event with its emitter; anyone can emit one, so the emitter decides what it proves.
func (c *BscChainClient) paidOut(logs []*types.Log) []PaidOut {
	var out []PaidOut
	for _, l := range logs {
		if l == nil || l.Removed || len(l.Topics) != 3 || l.Topics[0] != paidOutTopic || len(l.Data) < 64 {
			continue
		}
		out = append(out, PaidOut{
			Vault:       Vault{ChainID: c.chainID.Int64(), Address: l.Address},
			PayoutID:    l.Topics[1],
			Recipient:   common.BytesToAddress(l.Topics[2].Bytes()),
			GrossAmount: BigIntToDecimal(new(big.Int).SetBytes(l.Data[:32]), c.decimals),
			NetAmount:   BigIntToDecimal(new(big.Int).SetBytes(l.Data[32:64]), c.decimals),
		})
	}
	return out
}

// VaultPaid reads isPaid at one fixed block, so a lagging node fails instead of answering for an older state.
func (c *BscChainClient) VaultPaid(ctx context.Context, vault Vault, withdrawalID uuid.UUID, confirmations int64) (bool, time.Time, error) {
	if vault.Address == (common.Address{}) || vault.ChainID != c.chainID.Int64() {
		return false, time.Time{}, fmt.Errorf("vault %s on chain %d cannot be read from chain %s", vault.Address.Hex(), vault.ChainID, c.chainID)
	}
	head, err := c.client.BlockNumber(ctx)
	if err != nil {
		return false, time.Time{}, fmt.Errorf("get current block number: %w", err)
	}
	number := new(big.Int).Sub(new(big.Int).SetUint64(head), big.NewInt(confirmations))
	header, err := c.client.HeaderByNumber(ctx, number)
	if err != nil {
		return false, time.Time{}, fmt.Errorf("get block %s: %w", number, err)
	}
	payoutID := PayoutID(withdrawalID)
	out, err := c.client.CallContract(ctx, ethereum.CallMsg{To: &vault.Address, Data: append(slices.Clone(isPaidMethodID), payoutID[:]...)}, number)
	if err != nil {
		return false, time.Time{}, fmt.Errorf("read vault isPaid() at block %s: %w", number, err)
	}
	if len(out) != 32 {
		return false, time.Time{}, fmt.Errorf("vault isPaid() returned %d bytes", len(out))
	}
	return new(big.Int).SetBytes(out).Sign() != 0, time.Unix(int64(header.Time), 0).UTC(), nil
}

// GetHotWalletBalance returns the relayer's native gas and the USDT the vault can still pay; a failed vault read is an error, never zero.
func (c *BscChainClient) GetHotWalletBalance(ctx context.Context) (decimal.Decimal, decimal.Decimal, error) {
	bnbWei, err := c.client.BalanceAt(ctx, c.fromAddr, nil)
	if err != nil {
		return decimal.Zero, decimal.Zero, fmt.Errorf("get BNB native balance: %w", err)
	}
	available, err := c.VaultAvailable(ctx)
	if err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	return BigIntToDecimal(bnbWei, 18), available, nil
}

// packAllocateAndClaim encodes arguments for allocateAndClaim(bytes32,address,uint256,uint256,uint256,uint256,uint256)
func packAllocateAndClaim(
	payoutID [32]byte,
	recipient common.Address,
	grossAmount *big.Int,
	netAmount *big.Int,
	relayerFee *big.Int,
	devFee *big.Int,
	expiry *big.Int,
) []byte {
	data := make([]byte, 4+7*32)
	copy(data[0:4], allocateAndClaimMethodID)
	copy(data[4:36], payoutID[:])
	copy(data[36+12:68], recipient.Bytes())
	putBigInt(data[68:100], grossAmount)
	putBigInt(data[100:132], netAmount)
	putBigInt(data[132:164], relayerFee)
	putBigInt(data[164:196], devFee)
	putBigInt(data[196:228], expiry)
	return data
}

func putBigInt(dst []byte, n *big.Int) {
	if n == nil {
		return
	}
	bytes := n.Bytes()
	if len(bytes) > 32 {
		bytes = bytes[len(bytes)-32:]
	}
	copy(dst[32-len(bytes):32], bytes)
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
