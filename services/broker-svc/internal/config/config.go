package config

import (
	"log"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config holds all broker-svc configuration.
type Config struct {
	Environment string         `yaml:"environment"`
	Server      ServerConfig   `yaml:"server"`
	Logger      LoggerConfig   `yaml:"logger"`
	Database    DatabaseConfig `yaml:"database"`
	Kafka       KafkaConfig    `yaml:"kafka"`
}

type ServerConfig struct {
	Port           string `yaml:"port"`
	ReadBufferSize int    `yaml:"readBufferSize"`
	BodyLimit      int    `yaml:"bodyLimit"`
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
	Topics  KafkaTopics `yaml:"topics"`
}

type KafkaTopics struct {
	Trade    string `yaml:"trade"`
	Clawback string `yaml:"clawback"`
}

// LoadConfig loads configuration from YAML file with fallback to environment variables.
func LoadConfig() *Config {
	var config Config
	configPath := getEnv("CONFIG_PATH", "configs/config.yaml")

	data, err := tryReadFile(configPath, "../"+configPath, "../../"+configPath, "services/broker-svc/"+configPath)
	if err != nil {
		log.Printf("Notice: broker-svc config file not loaded: %v, falling back to environment variables", err)
	} else if len(data) > 0 {
		if err := yaml.Unmarshal(data, &config); err != nil {
			log.Fatalf("Failed to parse broker-svc config file: %v", err)
		}
	}

	// Environment variable overrides (12-Factor App)
	config.Environment = getEnv("APP_ENV", defaultString(config.Environment, "development"))
	config.Server.Port = getEnv("PORT", defaultString(config.Server.Port, "8082"))
	if rbs := os.Getenv("READ_BUFFER_SIZE"); rbs != "" {
		if val, err := strconv.Atoi(rbs); err == nil && val > 0 {
			config.Server.ReadBufferSize = val
		}
	}
	if config.Server.ReadBufferSize <= 0 {
		config.Server.ReadBufferSize = 16384
	}

	if bl := os.Getenv("BODY_LIMIT"); bl != "" {
		if val, err := strconv.Atoi(bl); err == nil && val > 0 {
			config.Server.BodyLimit = val
		}
	}
	if config.Server.BodyLimit <= 0 {
		config.Server.BodyLimit = 10 * 1024 * 1024 // 10MB
	}

	config.Logger.Level = getEnv("LOG_LEVEL", defaultString(config.Logger.Level, "info"))

	config.Database.Host = getEnv("DB_HOST", defaultString(config.Database.Host, "127.0.0.1"))
	config.Database.Port = getEnv("DB_PORT", defaultString(config.Database.Port, "5433"))
	config.Database.User = getEnv("DB_USER", defaultString(config.Database.User, "admin"))
	config.Database.Password = getEnv("DB_PASSWORD", defaultString(config.Database.Password, "admin123"))
	config.Database.DBName = getEnv("DB_NAME", defaultString(config.Database.DBName, "auth-service"))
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
		config.Database.ConnMaxLifetimeMinutes = 60
	}

	if brokers := os.Getenv("KAFKA_BROKERS"); brokers != "" {
		config.Kafka.Brokers = splitNonEmpty(brokers)
	}
	if len(config.Kafka.Brokers) == 0 {
		config.Kafka.Brokers = []string{"localhost:9094"}
	}

	config.Kafka.Topics.Trade = getEnv("KAFKA_TRADE_TOPIC", defaultString(config.Kafka.Topics.Trade, "trades-ingestion"))
	config.Kafka.Topics.Clawback = getEnv("KAFKA_CLAWBACK_TOPIC", defaultString(config.Kafka.Topics.Clawback, "trades-clawback"))

	return &config
}

// Load is an alias to LoadConfig for backward compatibility.
func Load() *Config {
	return LoadConfig()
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
