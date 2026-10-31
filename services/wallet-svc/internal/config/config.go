package config

import (
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"gopkg.in/yaml.v3"
)

// Config holds all wallet-svc configuration.
type Config struct {
	Environment string         `yaml:"environment"`
	Server      ServerConfig   `yaml:"server"`
	Logger      LoggerConfig   `yaml:"logger"`
	Database    DatabaseConfig `yaml:"database"`
	Kafka       KafkaConfig    `yaml:"kafka"`
	Auth        AuthConfig     `yaml:"auth"`
}

type ServerConfig struct {
	Port           string `yaml:"port"`
	SwaggerPath    string `yaml:"swaggerPath"`
	ReadBufferSize int    `yaml:"readBufferSize"`
	BaseURL        string `yaml:"baseUrl"`
	EnableSwagger  *bool  `yaml:"enableSwagger"`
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
	Brokers []string `yaml:"brokers"`
}

type AuthConfig struct {
	// JwtPublicKeyPEM verifies RS256 tokens issued by auth-svc, from
	// AUTH_JWT_PUBLIC_KEY (PEM, "\n" allowed) or AUTH_JWT_PUBLIC_KEY_FILE.
	JwtPublicKeyPEM string `yaml:"-"`
	JwtKeyId        string `yaml:"jwtKeyId"`
}

// LoadConfig loads configuration from YAML file with fallback to environment variables.
func LoadConfig() *Config {
	var config Config
	configPath := getEnv("CONFIG_PATH", "configs/config.yaml")
	data, err := os.ReadFile(configPath)
	if err != nil {
		if data2, err2 := os.ReadFile("../" + configPath); err2 == nil {
			data = data2
		} else {
			log.Printf("Notice: wallet-svc config file not loaded (%s): %v, falling back to environment variables", configPath, err)
		}
	}
	if len(data) > 0 {
		if err := yaml.Unmarshal(data, &config); err != nil {
			log.Fatalf("Failed to parse wallet config file: %v", err)
		}
	}

	// Environment variable overrides (12-Factor App)
	config.Environment = getEnv("APP_ENV", defaultString(config.Environment, "development"))
	config.Server.Port = getEnv("PORT", defaultString(config.Server.Port, "8081"))
	config.Server.SwaggerPath = getEnv("SWAGGER_PATH", defaultString(config.Server.SwaggerPath, "/swagger"))
	config.Server.BaseURL = getEnv("APP_BASE_URL", defaultString(config.Server.BaseURL, ""))
	if enableSwaggerStr := os.Getenv("ENABLE_SWAGGER"); enableSwaggerStr != "" {
		if val, err := strconv.ParseBool(enableSwaggerStr); err == nil {
			config.Server.EnableSwagger = &val
		}
	}
	if rbs := os.Getenv("READ_BUFFER_SIZE"); rbs != "" {
		if val, err := strconv.Atoi(rbs); err == nil && val > 0 {
			config.Server.ReadBufferSize = val
		}
	}
	if config.Server.ReadBufferSize <= 0 {
		config.Server.ReadBufferSize = 16384
	}

	config.Logger.Level = getEnv("LOG_LEVEL", defaultString(config.Logger.Level, "info"))
	config.Database.Host = getEnv("DB_HOST", defaultString(config.Database.Host, "localhost"))
	config.Database.Port = getEnv("DB_PORT", defaultString(config.Database.Port, "5433"))
	config.Database.User = getEnv("DB_USER", defaultString(config.Database.User, "admin"))
	config.Database.Password = getEnv("DB_PASSWORD", defaultString(config.Database.Password, "admin123"))
	config.Database.DBName = getEnv("DB_NAME", defaultString(config.Database.DBName, "auth-service"))
	config.Database.SSLMode = getEnv("DB_SSLMODE", defaultString(config.Database.SSLMode, "disable"))

	if config.Database.MaxOpenConns <= 0 {
		config.Database.MaxOpenConns = 25
	}
	if config.Database.MaxIdleConns <= 0 {
		config.Database.MaxIdleConns = 5
	}
	if config.Database.ConnMaxLifetimeMinutes <= 0 {
		config.Database.ConnMaxLifetimeMinutes = 5
	}

	if brokers := os.Getenv("KAFKA_BROKERS"); brokers != "" {
		config.Kafka.Brokers = splitNonEmpty(brokers)
	}

	publicKey, err := security.LoadPEM(os.Getenv("AUTH_JWT_PUBLIC_KEY"), os.Getenv("AUTH_JWT_PUBLIC_KEY_FILE"))
	if err != nil {
		log.Fatalf("AUTH_JWT_PUBLIC_KEY_FILE: %v", err)
	}
	if publicKey == "" {
		log.Fatal("AUTH_JWT_PUBLIC_KEY_FILE (or AUTH_JWT_PUBLIC_KEY) is required, see `make jwt-keys`")
	}
	config.Auth.JwtPublicKeyPEM = publicKey
	config.Auth.JwtKeyId = getEnv("AUTH_JWT_KEY_ID", defaultString(config.Auth.JwtKeyId, "zentrix-key"))

	return &config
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

// IsProduction reports whether the service is running in a production environment.
func (c *Config) IsProduction() bool {
	env := strings.ToLower(strings.TrimSpace(c.Environment))
	return env == "production" || env == "prod"
}

// IsSwaggerEnabled determines whether Swagger UI should be mounted and accessible.
// By default, Swagger is disabled in production environments unless explicitly enabled.
func (c *Config) IsSwaggerEnabled() bool {
	if c.Server.EnableSwagger != nil {
		return *c.Server.EnableSwagger
	}
	return !c.IsProduction()
}

// SwaggerURL builds the public Swagger documentation URL.
func (c *Config) SwaggerURL() string {
	base := strings.TrimRight(strings.TrimSpace(c.Server.BaseURL), "/")
	if base == "" {
		base = "http://localhost:" + c.Server.Port
	}

	path := strings.TrimSpace(c.Server.SwaggerPath)
	if path == "" {
		path = "/swagger"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return base + path + "/"
}
