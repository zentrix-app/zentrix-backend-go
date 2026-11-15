package config

import (
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/payout-svc/internal/blockchain"
	"gopkg.in/yaml.v3"
)

// Config holds all payout-svc configuration.
type Config struct {
	Environment string           `yaml:"environment"`
	Server      ServerConfig     `yaml:"server"`
	Logger      LoggerConfig     `yaml:"logger"`
	Database    DatabaseConfig   `yaml:"database"`
	Kafka       KafkaConfig      `yaml:"kafka"`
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

type KafkaConfig struct {
	Brokers []string    `yaml:"brokers"`
	GroupID string      `yaml:"group_id"`
	Topics  KafkaTopics `yaml:"topics"`
}

type KafkaTopics struct {
	Request      string `yaml:"request"`
	Status       string `yaml:"status"`
	Notification string `yaml:"notification"`
}

type BlockchainConfig struct {
	Mode                  string `yaml:"mode"` // "mock" or "bsc"
	BSCRPCURL             string `yaml:"bsc_rpc_url"`
	HotWalletPrivateKey   string `yaml:"hot_wallet_private_key"`
	USDTContractAddress   string `yaml:"usdt_contract_address"`
	RequiredConfirmations int64  `yaml:"required_confirmations"`
	TimeoutMinutes        int    `yaml:"timeout_minute"`
	ChainID               int64  `yaml:"chain_id"`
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

	if brokers := os.Getenv("KAFKA_BROKERS"); brokers != "" {
		config.Kafka.Brokers = splitNonEmpty(brokers)
	}
	if len(config.Kafka.Brokers) == 0 {
		config.Kafka.Brokers = []string{"localhost:9094"}
	}

	config.Kafka.GroupID = getEnv("KAFKA_PAYOUT_GROUP", defaultString(config.Kafka.GroupID, "payout-service-group"))
	config.Kafka.Topics.Request = getEnv("KAFKA_WITHDRAWAL_REQUEST_TOPIC", defaultString(config.Kafka.Topics.Request, contracts.TopicWithdrawalsRequested))
	config.Kafka.Topics.Status = getEnv("KAFKA_WITHDRAWAL_STATUS_TOPIC", defaultString(config.Kafka.Topics.Status, contracts.TopicWithdrawalsStatusUpdated))
	config.Kafka.Topics.Notification = getEnv("KAFKA_NOTIFICATION_TOPIC", defaultString(config.Kafka.Topics.Notification, contracts.TopicNotificationEvents))

	config.Blockchain.Mode = getEnv("CHAIN_MODE", defaultString(config.Blockchain.Mode, "mock"))
	config.Blockchain.BSCRPCURL = getEnv("BSC_RPC_URL", defaultString(config.Blockchain.BSCRPCURL, "https://data-seed-prebsc-1-s1.binance.org:8545/"))
	config.Blockchain.HotWalletPrivateKey = getEnv("HOT_WALLET_PRIVATE_KEY", config.Blockchain.HotWalletPrivateKey)
	config.Blockchain.USDTContractAddress = getEnv("USDT_CONTRACT_ADDRESS", defaultString(config.Blockchain.USDTContractAddress, "0x337610d27c682E347C9cD60BD4b3b107C9d34dDd"))

	if cid := os.Getenv("CHAIN_ID"); cid != "" {
		if val, err := strconv.ParseInt(cid, 10, 64); err == nil && val > 0 {
			config.Blockchain.ChainID = val
		}
	}
	if config.Blockchain.ChainID <= 0 {
		config.Blockchain.ChainID = 56 // Default BSC Mainnet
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

func splitNonEmpty(value string) []string {
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}
