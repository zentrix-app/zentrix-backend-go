package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port                  string
	DBHost                string
	DBPort                string
	DBUser                string
	DBPassword            string
	DBName                string
	DBSSLMode             string
	KafkaBrokers          []string
	RequestTopic          string
	StatusTopic           string
	NotificationTopic     string
	GroupID               string
	ChainMode             string // "mock" or "bsc"
	BSCRPCURL             string
	HotWalletPrivateKey   string
	USDTContractAddress   string
	RequiredConfirmations int64
	TimeoutDuration       time.Duration
}

func Load() *Config {
	brokersStr := getEnv("KAFKA_BROKERS", "localhost:9094")
	var brokers []string
	for _, b := range strings.Split(brokersStr, ",") {
		if tr := strings.TrimSpace(b); tr != "" {
			brokers = append(brokers, tr)
		}
	}

	confs, _ := strconv.ParseInt(getEnv("REQUIRED_CONFIRMATIONS", "15"), 10, 64)
	if confs <= 0 {
		confs = 15
	}

	return &Config{
		Port:                  getEnv("PORT", "8083"),
		DBHost:                getEnv("DB_HOST", "127.0.0.1"),
		DBPort:                getEnv("DB_PORT", "5433"),
		DBUser:                getEnv("DB_USER", "admin"),
		DBPassword:            getEnv("DB_PASSWORD", "admin123"),
		DBName:                getEnv("DB_NAME", "auth-service"),
		DBSSLMode:             getEnv("DB_SSLMODE", "disable"),
		KafkaBrokers:          brokers,
		RequestTopic:          getEnv("KAFKA_WITHDRAWAL_REQUEST_TOPIC", "withdrawals-requested"),
		StatusTopic:           getEnv("KAFKA_WITHDRAWAL_STATUS_TOPIC", "withdrawals-status-updated"),
		NotificationTopic:     getEnv("KAFKA_NOTIFICATION_TOPIC", "notification-events"),
		GroupID:               getEnv("KAFKA_PAYOUT_GROUP", "payout-service-group"),
		ChainMode:             getEnv("CHAIN_MODE", "mock"),
		BSCRPCURL:             getEnv("BSC_RPC_URL", "https://data-seed-prebsc-1-s1.binance.org:8545/"),
		HotWalletPrivateKey:   os.Getenv("HOT_WALLET_PRIVATE_KEY"),
		USDTContractAddress:   getEnv("USDT_CONTRACT_ADDRESS", "0x337610d27c682E347C9cD60BD4b3b107C9d34dDd"),
		RequiredConfirmations: confs,
		TimeoutDuration:       2 * time.Hour,
	}
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}
