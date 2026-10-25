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
}

// ServerConfig holds server configuration
type ServerConfig struct {
	Address        string `yaml:"address"`
	Port           string `yaml:"port"`
	SwaggerPath    string `yaml:"swaggerPath"`
	LogLevel       string // Derived from logger config
	ReadBufferSize int    `yaml:"readBufferSize"`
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

// AuthConfig holds authentication configuration
type AuthConfig struct {
	SecretKey                string `yaml:"secretKey"`
	JwtKeyId                 string `yaml:"jwtKeyId"` // Kong credential key (iss claim), e.g. zentrix-key
	AccessTokenExpireMinute  int    `yaml:"accessTokenExpireMinute"`
	RefreshTokenExpireMinute int    `yaml:"refreshTokenExpireMinute"`
}

// LoadConfig loads configuration from YAML file with fallback to environment variables
func LoadConfig() *Config {
	var config Config
	configPath := getEnv("CONFIG_PATH", "configs/config.yaml")
	data, err := os.ReadFile(configPath)
	if err != nil {
		log.Printf("Notice: config file not loaded (%s): %v, falling back to environment variables", configPath, err)
	} else if len(data) > 0 {
		if err := yaml.Unmarshal(data, &config); err != nil {
			log.Fatalf("Failed to parse config file: %v", err)
		}
	}

	// Set derived and default values
	config.Server.LogLevel = config.Logger.Level
	if config.Server.Address == "" {
		config.Server.Address = ":8080"
	}
	if config.Server.Port == "" {
		if strings.HasPrefix(config.Server.Address, ":") {
			config.Server.Port = config.Server.Address[1:]
		} else {
			config.Server.Port = "8080"
		}
	}

	config.Environment = getEnv("APP_ENV", defaultString(config.Environment, "development"))
	config.Server.Address = getEnv("SERVER_ADDRESS", config.Server.Address)
	if rbs := os.Getenv("READ_BUFFER_SIZE"); rbs != "" {
		if val, err := strconv.Atoi(rbs); err == nil && val > 0 {
			config.Server.ReadBufferSize = val
		}
	}
	if config.Server.ReadBufferSize <= 0 {
		config.Server.ReadBufferSize = 16384
	}
	config.Database.Host = getEnv("DB_HOST", defaultString(config.Database.Host, "127.0.0.1"))
	config.Database.Port = getEnv("DB_PORT", defaultString(config.Database.Port, "5433"))
	config.Database.User = getEnv("DB_USER", defaultString(config.Database.User, "admin"))
	config.Database.Password = getEnv("DB_PASSWORD", defaultString(config.Database.Password, "admin123"))
	config.Database.DBName = getEnv("DB_NAME", defaultString(config.Database.DBName, "auth-service"))
	config.Database.SSLMode = getEnv("DB_SSLMODE", defaultString(config.Database.SSLMode, "disable"))
	config.Redis.Default.Address = getEnv("REDIS_ADDRESS", defaultString(config.Redis.Default.Address, "127.0.0.1:6379"))
	config.Redis.Default.Password = getEnv("REDIS_PASSWORD", defaultString(config.Redis.Default.Password, "redispass"))
	if brokers := os.Getenv("KAFKA_BROKERS"); brokers != "" {
		config.Kafka.Brokers = splitNonEmpty(brokers)
	}

	config.Auth.SecretKey = getEnv("AUTH_JWT_SECRET", config.Auth.SecretKey)

	if strings.EqualFold(config.Environment, "production") {
		if config.Auth.SecretKey == "" || config.Database.Password == "" {
			log.Fatal("production requires AUTH_JWT_SECRET and DB_PASSWORD")
		}
	}

	globalConfig = &config
	return &config
}

var globalConfig *Config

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
