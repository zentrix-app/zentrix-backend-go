package config

import (
	"os"
	"strings"
)

type Config struct {
	Port          string
	DBHost        string
	DBPort        string
	DBUser        string
	DBPassword    string
	DBName        string
	DBSSLMode     string
	KafkaBrokers  []string
	TradeTopic    string
	ClawbackTopic string
}

func Load() *Config {
	brokersStr := getEnv("KAFKA_BROKERS", "localhost:9094")
	var brokers []string
	for _, b := range strings.Split(brokersStr, ",") {
		if tr := strings.TrimSpace(b); tr != "" {
			brokers = append(brokers, tr)
		}
	}

	return &Config{
		Port:          getEnv("PORT", "8082"),
		DBHost:        getEnv("DB_HOST", "127.0.0.1"),
		DBPort:        getEnv("DB_PORT", "5433"),
		DBUser:        getEnv("DB_USER", "admin"),
		DBPassword:    getEnv("DB_PASSWORD", "admin123"),
		DBName:        getEnv("DB_NAME", "auth-service"),
		DBSSLMode:     getEnv("DB_SSLMODE", "disable"),
		KafkaBrokers:  brokers,
		TradeTopic:    getEnv("KAFKA_TRADE_TOPIC", "trades-ingestion"),
		ClawbackTopic: getEnv("KAFKA_CLAWBACK_TOPIC", "trades-clawback"),
	}
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}
