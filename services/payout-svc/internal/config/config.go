package config

import (
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"gopkg.in/yaml.v3"
)

// Config holds all payout-svc configuration.
type Config struct {
	Environment string       `yaml:"environment"`
	Server      ServerConfig `yaml:"server"`
	// LedgerToken lets vault-watchdog read the service ledger; empty turns the route off. Environment only.
	LedgerToken string           `yaml:"-"`
	Logger      LoggerConfig     `yaml:"logger"`
	Database    DatabaseConfig   `yaml:"database"`
	Events      EventsConfig     `yaml:"events"`
	Blockchain  BlockchainConfig `yaml:"blockchain"`
}

type ServerConfig struct {
	Port           string `yaml:"port"`
	ReadBufferSize int    `yaml:"readBufferSize"`
}

type LoggerConfig struct {
	Level  string `yaml:"level"`
	Stdout bool   `yaml:"stdout"`
}

type DatabaseConfig struct {
	Host                   string `yaml:"host"`
	Port                   string `yaml:"port"`
	User                   string `yaml:"user"`
	Password               string `yaml:"password"`
	DBName                 string `yaml:"dbname"`
	SSLMode                string `yaml:"sslmode"`
	MaxOpenConns           int    `yaml:"max_open_conns"`
	MaxIdleConns           int    `yaml:"max_idle_conns"`
	ConnMaxLifetimeMinutes int    `yaml:"conn_max_lifetime_minute"`
}

type EventsConfig struct {
	GroupID string       `yaml:"group_id"`
	Topics  EventsTopics `yaml:"topics"`
}

type EventsTopics struct {
	Request      string `yaml:"request"`
	Status       string `yaml:"status"`
	Notification string `yaml:"notification"`
}

type BlockchainConfig struct {
	Mode                  string `yaml:"mode"` // "mock" or "bsc"
	BSCRPCURL             string `yaml:"bsc_rpc_url"`
	HotWalletPrivateKey   string `yaml:"hot_wallet_private_key"`
	USDTContractAddress   string `yaml:"usdt_contract_address"`
	VaultContractAddress  string `yaml:"vault_contract_address"`
	USDTDecimals          int32  `yaml:"usdt_decimals"`
	RequiredConfirmations int64  `yaml:"required_confirmations"`
	TimeoutMinutes        int    `yaml:"timeout_minute"`
	// ChainID 0 means use whatever the RPC reports; a non-zero value must match it.
	ChainID int64 `yaml:"chain_id"`
	// MaxPayoutAmount and DailyPayoutLimit mirror the vault's maxPayoutAmount / dailyPayoutLimit (gross USDT).
	MaxPayoutAmount  string `yaml:"max_payout_amount"`
	DailyPayoutLimit string `yaml:"daily_payout_limit"`
	// MaxGasPriceGwei caps suggested gas price to protect the hot wallet from RPC anomalies.
	MaxGasPriceGwei int64 `yaml:"max_gas_price_gwei"`
	// SanctionsOracleAddress is a contract with isSanctioned(address) on the same chain; empty turns screening off.
	SanctionsOracleAddress string `yaml:"sanctions_oracle_address"`
	// TreasuryAddress is where brokers pay USDT; empty turns reading their transfers off.
	TreasuryAddress string `yaml:"settlement_treasury_address"`
	// SettlementRPCURL reads those transfers; it must serve eth_getLogs, which Binance's public nodes refuse.
	SettlementRPCURL string `yaml:"settlement_rpc_url"`
	// SettlementScanBlocks is the widest eth_getLogs range that node accepts.
	SettlementScanBlocks int64 `yaml:"settlement_scan_blocks"`
}

// Defaults match the deployed testnet vault (zentrix-contract/docs/testnet.md).
const (
	defaultMaxPayoutAmount  = "1000"
	defaultDailyPayoutLimit = "5000"
	defaultMaxGasPriceGwei  = int64(50)
)

// MaxPayout returns the per-payout gross cap.
func (c *BlockchainConfig) MaxPayout() decimal.Decimal {
	return mustPositiveDecimal(c.MaxPayoutAmount, defaultMaxPayoutAmount)
}

// DailyLimit returns the per-UTC-day gross cap across all payouts.
func (c *BlockchainConfig) DailyLimit() decimal.Decimal {
	return mustPositiveDecimal(c.DailyPayoutLimit, defaultDailyPayoutLimit)
}

func mustPositiveDecimal(raw, fallback string) decimal.Decimal {
	if raw == "" {
		raw = fallback
	}
	d, err := decimal.NewFromString(raw)
	if err != nil || !d.IsPositive() {
		return decimal.RequireFromString(fallback)
	}
	return d
}

func (c *BlockchainConfig) TimeoutDuration() time.Duration {
	if c.TimeoutMinutes <= 0 {
		return 2 * time.Hour
	}
	return time.Duration(c.TimeoutMinutes) * time.Minute
}

// LoadConfig loads configuration from YAML file with fallback to environment variables.
func LoadConfig() *Config {
	var config Config
	configPath := getEnv("CONFIG_PATH", "configs/config.yaml")

	data, err := tryReadFile(
		configPath,
		"../"+configPath,
		"../../"+configPath,
		"services/payout-svc/"+configPath,
	)
	if err != nil {
		log.Printf("Notice: payout-svc config file not loaded: %v, falling back to environment variables", err)
	} else if len(data) > 0 {
		if err := yaml.Unmarshal(data, &config); err != nil {
			log.Fatalf("Failed to parse payout-svc config file: %v", err)
		}
	}

	// Environment variable overrides (12-Factor App)
	config.Environment = getEnv("APP_ENV", defaultString(config.Environment, "development"))
	config.Server.Port = getEnv("PORT", defaultString(config.Server.Port, "8083"))
	if rbs := os.Getenv("READ_BUFFER_SIZE"); rbs != "" {
		if val, err := strconv.Atoi(rbs); err == nil && val > 0 {
			config.Server.ReadBufferSize = val
		}
	}
	if config.Server.ReadBufferSize <= 0 {
		config.Server.ReadBufferSize = 16384
	}

	config.LedgerToken = strings.TrimSpace(os.Getenv("PAYOUT_LEDGER_TOKEN"))

	config.Logger.Level = getEnv("LOG_LEVEL", defaultString(config.Logger.Level, "info"))

	config.Database.Host = getEnv("DB_HOST", defaultString(config.Database.Host, "127.0.0.1"))
	config.Database.Port = getEnv("DB_PORT", defaultString(config.Database.Port, "5433"))
	config.Database.User = getEnv("DB_USER", defaultString(config.Database.User, "admin"))
	config.Database.Password = getEnv("DB_PASSWORD", defaultString(config.Database.Password, "admin123"))
	config.Database.DBName = getEnv("DB_NAME", defaultString(config.Database.DBName, "zentrix"))
	config.Database.SSLMode = getEnv("DB_SSLMODE", defaultString(config.Database.SSLMode, "disable"))

	if moc := os.Getenv("DB_MAX_OPEN_CONNS"); moc != "" {
		if val, err := strconv.Atoi(moc); err == nil && val > 0 {
			config.Database.MaxOpenConns = val
		}
	}
	if config.Database.MaxOpenConns <= 0 {
		config.Database.MaxOpenConns = 20
	}

	if mic := os.Getenv("DB_MAX_IDLE_CONNS"); mic != "" {
		if val, err := strconv.Atoi(mic); err == nil && val > 0 {
			config.Database.MaxIdleConns = val
		}
	}
	if config.Database.MaxIdleConns <= 0 {
		config.Database.MaxIdleConns = 5
	}

	if ltm := os.Getenv("DB_CONN_MAX_LIFETIME"); ltm != "" {
		if val, err := strconv.Atoi(ltm); err == nil && val > 0 {
			config.Database.ConnMaxLifetimeMinutes = val
		}
	}
	if config.Database.ConnMaxLifetimeMinutes <= 0 {
		config.Database.ConnMaxLifetimeMinutes = 15
	}

	config.Events.GroupID = getEnv("PAYOUT_EVENTS_GROUP", defaultString(config.Events.GroupID, "payout-service-group"))
	config.Events.Topics.Request = getEnv("WITHDRAWAL_REQUEST_TOPIC", defaultString(config.Events.Topics.Request, contracts.TopicWithdrawalsRequested))
	config.Events.Topics.Status = getEnv("WITHDRAWAL_STATUS_TOPIC", defaultString(config.Events.Topics.Status, contracts.TopicWithdrawalsStatusUpdated))
	config.Events.Topics.Notification = getEnv("NOTIFICATION_TOPIC", defaultString(config.Events.Topics.Notification, contracts.TopicNotificationEvents))

	config.Blockchain.Mode = getEnv("CHAIN_MODE", defaultString(config.Blockchain.Mode, "mock"))
	config.Blockchain.BSCRPCURL = getEnv("BSC_RPC_URL", defaultString(config.Blockchain.BSCRPCURL, "https://data-seed-prebsc-1-s1.binance.org:8545/"))
	config.Blockchain.HotWalletPrivateKey = getEnv("HOT_WALLET_PRIVATE_KEY", config.Blockchain.HotWalletPrivateKey)
	config.Blockchain.USDTContractAddress = getEnv("USDT_CONTRACT_ADDRESS", defaultString(config.Blockchain.USDTContractAddress, "0x337610d27c682E347C9cD60BD4b3b107C9d34dDd"))
	config.Blockchain.VaultContractAddress = getEnv("VAULT_CONTRACT_ADDRESS", config.Blockchain.VaultContractAddress)
	config.Blockchain.SanctionsOracleAddress = strings.TrimSpace(getEnv("SANCTIONS_ORACLE_ADDRESS", config.Blockchain.SanctionsOracleAddress))
	config.Blockchain.TreasuryAddress = strings.TrimSpace(getEnv("SETTLEMENT_TREASURY_ADDRESS", config.Blockchain.TreasuryAddress))
	config.Blockchain.SettlementRPCURL = getEnv("SETTLEMENT_RPC_URL", defaultString(config.Blockchain.SettlementRPCURL, config.Blockchain.BSCRPCURL))
	if raw := os.Getenv("SETTLEMENT_SCAN_BLOCKS"); raw != "" {
		val, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || val <= 0 {
			log.Fatalf("payout-svc: SETTLEMENT_SCAN_BLOCKS must be a positive number, got %q", raw)
		}
		config.Blockchain.SettlementScanBlocks = val
	}

	if dec := os.Getenv("USDT_DECIMALS"); dec != "" {
		if val, err := strconv.Atoi(dec); err == nil && val > 0 {
			config.Blockchain.USDTDecimals = int32(val)
		}
	}

	if cid := os.Getenv("CHAIN_ID"); cid != "" {
		if val, err := strconv.ParseInt(cid, 10, 64); err == nil && val > 0 {
			config.Blockchain.ChainID = val
		}
	}
	if config.Blockchain.ChainID < 0 {
		config.Blockchain.ChainID = 0
	}

	config.Blockchain.MaxPayoutAmount = getEnv("PAYOUT_MAX_AMOUNT", defaultString(config.Blockchain.MaxPayoutAmount, defaultMaxPayoutAmount))
	config.Blockchain.DailyPayoutLimit = getEnv("PAYOUT_DAILY_LIMIT", defaultString(config.Blockchain.DailyPayoutLimit, defaultDailyPayoutLimit))
	for name, raw := range map[string]string{"PAYOUT_MAX_AMOUNT": config.Blockchain.MaxPayoutAmount, "PAYOUT_DAILY_LIMIT": config.Blockchain.DailyPayoutLimit} {
		if d, err := decimal.NewFromString(raw); err != nil || !d.IsPositive() {
			log.Fatalf("payout-svc: %s must be a positive decimal, got %q", name, raw)
		}
	}

	if rc := os.Getenv("REQUIRED_CONFIRMATIONS"); rc != "" {
		if val, err := strconv.ParseInt(rc, 10, 64); err == nil && val > 0 {
			config.Blockchain.RequiredConfirmations = val
		}
	}
	if config.Blockchain.RequiredConfirmations <= 0 {
		config.Blockchain.RequiredConfirmations = blockchain.DefaultRequiredConfirmations
	}

	if to := os.Getenv("PAYOUT_TIMEOUT_MINUTES"); to != "" {
		if val, err := strconv.Atoi(to); err == nil && val > 0 {
			config.Blockchain.TimeoutMinutes = val
		}
	}
	if config.Blockchain.TimeoutMinutes <= 0 {
		config.Blockchain.TimeoutMinutes = 120
	}

	if mg := os.Getenv("BSC_MAX_GAS_PRICE_GWEI"); mg != "" {
		if val, err := strconv.ParseInt(mg, 10, 64); err == nil && val > 0 {
			config.Blockchain.MaxGasPriceGwei = val
		}
	}
	if config.Blockchain.MaxGasPriceGwei <= 0 {
		config.Blockchain.MaxGasPriceGwei = defaultMaxGasPriceGwei
	}

	return &config
}

func tryReadFile(paths ...string) ([]byte, error) {
	var lastErr error
	for _, p := range paths {
		if data, err := os.ReadFile(p); err == nil {
			return data, nil
		} else {
			lastErr = err
		}
	}
	return nil, lastErr
}

func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

func defaultString(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}
