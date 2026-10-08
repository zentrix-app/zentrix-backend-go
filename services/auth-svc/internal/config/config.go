package config

import (
	"log"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config holds all application configuration
type Config struct {
	Environment string         `yaml:"environment"`
	Server      ServerConfig   `yaml:"server"`
	Logger      LoggerConfig   `yaml:"logger"`
	Database    DatabaseConfig `yaml:"database"`
	Kafka       KafkaConfig    `yaml:"kafka"`
	Redis       RedisConfig    `yaml:"redis"`
	Auth        AuthConfig     `yaml:"auth"`
	Binance     BinanceConfig  `yaml:"binance"`
	Security    SecurityConfig `yaml:"security"`
	Email       EmailConfig    `yaml:"email"`
}

// ServerConfig holds server configuration
type ServerConfig struct {
	Address         string `yaml:"address"`
	Port            string `yaml:"port"`
	OpenAPIPath     string `yaml:"openapiPath"`
	SwaggerPath     string `yaml:"swaggerPath"`
	ErrorStack      bool   `yaml:"errorStack"`
	ErrorLogEnabled bool   `yaml:"errorLogEnabled"`
	ErrorLogPattern string `yaml:"errorLogPattern"`
	LogLevel        string // Derived from logger config
}

// LoggerConfig holds logger configuration
type LoggerConfig struct {
	Path                 string   `yaml:"path"`
	File                 string   `yaml:"file"`
	Prefix               string   `yaml:"prefix"`
	Level                string   `yaml:"level"`
	TimeFormat           string   `yaml:"timeFormat"`
	CtxKeys              []string `yaml:"ctxKeys"`
	Header               bool     `yaml:"header"`
	StSkip               int      `yaml:"stSkip"`
	Stdout               bool     `yaml:"stdout"`
	RotateSize           int      `yaml:"rotateSize"`
	RotateExpire         int      `yaml:"rotateExpire"`
	RotateBackupLimit    int      `yaml:"rotateBackupLimit"`
	RotateBackupExpire   int      `yaml:"rotateBackupExpire"`
	RotateBackupCompress int      `yaml:"rotateBackupCompress"`
	RotateCheckInterval  string   `yaml:"rotateCheckInterval"`
	StdoutColorDisabled  bool     `yaml:"stdoutColorDisabled"`
	WriterColorEnable    bool     `yaml:"writerColorEnable"`
	Flags                int      `yaml:"flags"`
}

// DatabaseConfig holds database configuration
type DatabaseConfig struct {
	Host            string               `yaml:"host"`
	Port            string               `yaml:"port"`
	User            string               `yaml:"user"`
	Password        string               `yaml:"password"`
	DBName          string               `yaml:"dbname"`
	SSLMode         string               `yaml:"sslmode"`
	MaxOpenConns    int                  `yaml:"max_open_conns"`
	MaxIdleConns    int                  `yaml:"max_idle_conns"`
	ConnMaxLifetime int                  `yaml:"conn_max_lifetime"`
	Logger          DatabaseLoggerConfig `yaml:"logger"`
	Debug           bool                 `yaml:"debug"`
}

type DatabaseLoggerConfig struct {
	Level  string `yaml:"level"`
	Stdout bool   `yaml:"stdout"`
}

// RedisConfig holds Redis configuration
type RedisConfig struct {
	Default RedisDefaultConfig `yaml:"default"`
}

type RedisDefaultConfig struct {
	Address         string `yaml:"address"`
	Password        string `yaml:"password"`
	DB              int    `yaml:"db"`
	IdleTimeout     string `yaml:"idleTimeout"`
	MaxConnLifetime string `yaml:"maxConnLifetime"`
	WaitTimeout     string `yaml:"waitTimeout"`
	DialTimeout     string `yaml:"dialTimeout"`
	ReadTimeout     string `yaml:"readTimeout"`
	WriteTimeout    string `yaml:"writeTimeout"`
	MaxActive       int    `yaml:"maxActive"`
}

// KafkaTopicsConfig holds Kafka topic names
type KafkaTopicsConfig struct {
	ActivityLogs string `yaml:"activity_logs"`
}

// KafkaConfig holds Kafka configuration
type KafkaConfig struct {
	Brokers      []string          `yaml:"brokers"`
	RequiredAcks int               `yaml:"required_acks"`
	MaxRetry     int               `yaml:"max_retry"`
	Topics       KafkaTopicsConfig `yaml:"topics"`
}

// BinanceConfig contains non-secret exchange settings. Credentials are only
// accepted through environment variables and encrypted at rest.
type BinanceConfig struct {
	BaseURL    string `yaml:"base_url"`
	APIKey     string `yaml:"-"`
	APISecret  string `yaml:"-"`
	RecvWindow int64  `yaml:"recv_window"`
	TimeoutSec int    `yaml:"timeout_seconds"`
}

// SecurityConfig contains key material supplied by a secret manager.
type SecurityConfig struct {
	EncryptionKey string `yaml:"-"`
}

// AuthConfig holds authentication configuration
type AuthConfig struct {
	SecretKey                string `yaml:"secretKey"`
	JwtKeyId                 string `yaml:"jwtKeyId"` // Kong credential key (iss claim), e.g. zentrix-key
	AccessTokenExpireMinute  int    `yaml:"accessTokenExpireMinute"`
	RefreshTokenExpireMinute int    `yaml:"refreshTokenExpireMinute"`
}

// LoadConfig loads configuration from YAML file
func LoadConfig() *Config {
	configPath := getEnv("CONFIG_PATH", "configs/config.yaml")
	data, err := os.ReadFile(configPath)
	if err != nil {
		log.Fatalf("Failed to read config file: %v", err)
	}

	var config Config
	if err := yaml.Unmarshal(data, &config); err != nil {
		log.Fatalf("Failed to parse config file: %v", err)
	}

	// Set derived values
	config.Server.LogLevel = config.Logger.Level
	if config.Server.Port == "" {
		// Extract port from address if not set separately
		if config.Server.Address != "" {
			config.Server.Port = config.Server.Address[1:]
		}
	}

	config.Environment = getEnv("APP_ENV", defaultString(config.Environment, "development"))
	config.Server.Address = getEnv("SERVER_ADDRESS", config.Server.Address)
	config.Database.Host = getEnv("DB_HOST", config.Database.Host)
	config.Database.Port = getEnv("DB_PORT", config.Database.Port)
	config.Database.User = getEnv("DB_USER", config.Database.User)
	config.Database.Password = getEnv("DB_PASSWORD", config.Database.Password)
	config.Database.DBName = getEnv("DB_NAME", config.Database.DBName)
	config.Database.SSLMode = getEnv("DB_SSLMODE", config.Database.SSLMode)
	config.Redis.Default.Address = getEnv("REDIS_ADDRESS", config.Redis.Default.Address)
	config.Redis.Default.Password = getEnv("REDIS_PASSWORD", config.Redis.Default.Password)
	if brokers := os.Getenv("KAFKA_BROKERS"); brokers != "" {
		config.Kafka.Brokers = splitNonEmpty(brokers)
	}

	// Secrets are overlaid from the process environment (Kubernetes Secret,
	// Vault agent or another secret manager).
	config.Email.MailjetAPIKey = getEnv("MAILJET_API_KEY", config.Email.MailjetAPIKey)
	config.Email.MailjetSecretKey = getEnv("MAILJET_SECRET_KEY", config.Email.MailjetSecretKey)
	config.Auth.SecretKey = getEnv("AUTH_JWT_SECRET", config.Auth.SecretKey)
	config.Binance.APIKey = os.Getenv("BINANCE_API_KEY")
	config.Binance.APISecret = os.Getenv("BINANCE_API_SECRET")
	config.Security.EncryptionKey = os.Getenv("DATA_ENCRYPTION_KEY")
	config.Binance.BaseURL = getEnv("BINANCE_BASE_URL", defaultString(config.Binance.BaseURL, "https://api.binance.com"))
	config.Binance.RecvWindow = getEnvInt64("BINANCE_RECV_WINDOW", config.Binance.RecvWindow, 5000)
	config.Binance.TimeoutSec = int(getEnvInt64("BINANCE_TIMEOUT_SECONDS", int64(config.Binance.TimeoutSec), 10))

	if strings.EqualFold(config.Environment, "production") {
		if config.Auth.SecretKey == "" || config.Database.Password == "" || config.Security.EncryptionKey == "" {
			log.Fatal("production requires AUTH_JWT_SECRET, DB_PASSWORD and DATA_ENCRYPTION_KEY")
		}
	}

	globalConfig = &config
	return &config
}

var globalConfig *Config

// getEnv gets environment variable with fallback default value
func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

func getEnvInt64(key string, current, fallback int64) int64 {
	value := os.Getenv(key)
	if value == "" {
		if current != 0 {
			return current
		}
		return fallback
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		log.Fatalf("invalid %s: %v", key, err)
	}
	return parsed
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

func GetSecretKey() string {
	if globalConfig != nil {
		return globalConfig.Auth.SecretKey
	}
	return ""
}

func GetJwtKeyId() string {
	if globalConfig != nil && globalConfig.Auth.JwtKeyId != "" {
		return globalConfig.Auth.JwtKeyId
	}
	return "zentrix-key"
}

func GetAccessTokenExpireMinute() int {
	if globalConfig != nil {
		return globalConfig.Auth.AccessTokenExpireMinute
	}
	return 60
}

func GetRefreshTokenExpireMinute() int {
	if globalConfig != nil {
		return globalConfig.Auth.RefreshTokenExpireMinute
	}
	return 1440
}
