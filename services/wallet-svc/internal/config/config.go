package config

import (
	"log"
	"os"
	"strconv"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"gopkg.in/yaml.v3"
)

// Config holds all wallet-svc configuration.
type Config struct {
	Environment string           `yaml:"environment"`
	Server      ServerConfig     `yaml:"server"`
	Logger      LoggerConfig     `yaml:"logger"`
	Database    DatabaseConfig   `yaml:"database"`
	Auth        AuthConfig       `yaml:"auth"`
	Withdrawal  WithdrawalConfig `yaml:"withdrawal"`
	// PayoutWalletCooldown is how long a payout address added after the member's first one waits before money may go to it.
	PayoutWalletCooldown time.Duration `yaml:"-"`
}

const (
	defaultMaxWithdrawal     = "1000"
	defaultApprovalThreshold = "100"
	defaultOperatorMax       = "500"

	defaultPayoutWalletCooldown = "24h"
)

type WithdrawalConfig struct {
	// MaxAmount caps one withdrawal (gross USDT); the vault's live maxPayoutAmount lowers it further.
	MaxAmount string `yaml:"max_amount"`
	// ApprovalThreshold: a larger withdrawal waits for an admin; "0" disables manual approval.
	ApprovalThreshold string `yaml:"approval_threshold"`
	// OperatorApprovalMax: only a super admin approves a larger withdrawal.
	OperatorApprovalMax string `yaml:"operator_approval_max"`
}

// Max returns the parsed per-withdrawal cap, falling back to the default when unset or invalid.
func (c WithdrawalConfig) Max() decimal.Decimal {
	d, err := parsePositiveDecimal(c.MaxAmount)
	if err != nil {
		return decimal.RequireFromString(defaultMaxWithdrawal)
	}
	return d
}

// Threshold returns the parsed approval threshold, falling back to the default when unset or invalid.
func (c WithdrawalConfig) Threshold() decimal.Decimal {
	d, err := parseNonNegativeDecimal(c.ApprovalThreshold)
	if err != nil {
		return decimal.RequireFromString(defaultApprovalThreshold)
	}
	return d
}

// OperatorMax returns the parsed operator limit, falling back to the default when unset or invalid.
func (c WithdrawalConfig) OperatorMax() decimal.Decimal {
	d, err := parseNonNegativeDecimal(c.OperatorApprovalMax)
	if err != nil {
		return decimal.RequireFromString(defaultOperatorMax)
	}
	return d
}

func parseNonNegativeDecimal(raw string) (decimal.Decimal, error) {
	d, err := decimal.NewFromString(raw)
	if err == nil && d.IsNegative() {
		err = strconv.ErrRange
	}
	return d, err
}

func parsePositiveDecimal(raw string) (decimal.Decimal, error) {
	d, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Zero, err
	}
	if !d.IsPositive() {
		return decimal.Zero, strconv.ErrRange
	}
	return d, nil
}

type ServerConfig struct {
	Port           string `yaml:"port"`
	SwaggerPath    string `yaml:"swaggerPath"`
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
	config.Database.DBName = getEnv("DB_NAME", defaultString(config.Database.DBName, "zentrix"))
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

	config.Withdrawal.MaxAmount = getEnv("WITHDRAWAL_MAX_AMOUNT", defaultString(config.Withdrawal.MaxAmount, defaultMaxWithdrawal))
	if _, err := parsePositiveDecimal(config.Withdrawal.MaxAmount); err != nil {
		log.Fatalf("WITHDRAWAL_MAX_AMOUNT must be a positive decimal, got %q", config.Withdrawal.MaxAmount)
	}

	config.Withdrawal.ApprovalThreshold = getEnv("WITHDRAWAL_APPROVAL_THRESHOLD", defaultString(config.Withdrawal.ApprovalThreshold, defaultApprovalThreshold))
	if _, err := parseNonNegativeDecimal(config.Withdrawal.ApprovalThreshold); err != nil {
		log.Fatalf("WITHDRAWAL_APPROVAL_THRESHOLD must be a decimal of at least 0, got %q", config.Withdrawal.ApprovalThreshold)
	}

	config.Withdrawal.OperatorApprovalMax = getEnv("OPERATOR_APPROVAL_MAX", defaultString(config.Withdrawal.OperatorApprovalMax, defaultOperatorMax))
	if _, err := parseNonNegativeDecimal(config.Withdrawal.OperatorApprovalMax); err != nil {
		log.Fatalf("OPERATOR_APPROVAL_MAX must be a decimal of at least 0, got %q", config.Withdrawal.OperatorApprovalMax)
	}

	cooldown := getEnv("PAYOUT_WALLET_COOLDOWN", defaultPayoutWalletCooldown)
	if config.PayoutWalletCooldown, err = time.ParseDuration(cooldown); err != nil || config.PayoutWalletCooldown < 0 {
		log.Fatalf("PAYOUT_WALLET_COOLDOWN must be a duration like 24h, or 0 to turn it off, got %q", cooldown)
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
