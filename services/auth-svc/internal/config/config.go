package config

import (
	"errors"
	"fmt"
	"log"
	"net/mail"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"gopkg.in/yaml.v3"
)

// Config holds all application configuration
type Config struct {
	Environment string         `yaml:"environment"`
	Server      ServerConfig   `yaml:"server"`
	Logger      LoggerConfig   `yaml:"logger"`
	Database    DatabaseConfig `yaml:"database"`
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

// AuthConfig holds authentication configuration
type AuthConfig struct {
	// JwtPrivateKeyPEM is the RS256 signing key, from AUTH_JWT_PRIVATE_KEY (PEM,
	// "\n" allowed) or the file at AUTH_JWT_PRIVATE_KEY_FILE. Never from YAML.
	JwtPrivateKeyPEM         string `yaml:"-"`
	JwtKeyId                 string `yaml:"jwtKeyId"` // Credential key (iss claim), e.g. zentrix-key
	AccessTokenExpireMinute  int    `yaml:"accessTokenExpireMinute"`
	RefreshTokenExpireMinute int    `yaml:"refreshTokenExpireMinute"`
	// DataEncryptionKey is a base64 32-byte AES key. It decrypts Tenant.SsoClientSecretEnc
	// and seals SSO login tickets. Only from env DATA_ENCRYPTION_KEY, never from YAML.
	DataEncryptionKey string `yaml:"-"`
	// AdminLoginEmails, from ADMIN_LOGIN_EMAILS, are the only admins when set; they sign in with an emailed code.
	AdminLoginEmails []string  `yaml:"-"`
	SSO              SSOConfig `yaml:"sso"`
}

// SSOConfig holds broker OIDC login configuration
type SSOConfig struct {
	// AllowedRedirectURIs is the exact-match allowlist of frontend SSO callback URLs; "code=url" reserves one for a tenant.
	AllowedRedirectURIs []string `yaml:"allowedRedirectURIs"`
	// TenantRedirectURI, from AUTH_SSO_TENANT_REDIRECT_URI, gives each tenant without its own entry a callback on its own host.
	TenantRedirectURI string `yaml:"-"`
	// DefaultTenant, from AUTH_SSO_DEFAULT_TENANT, owns the entries without a code while TenantRedirectURI is set.
	DefaultTenant     string `yaml:"-"`
	TicketTTLMinute   int    `yaml:"ticketTTLMinute"`
	HTTPTimeoutSecond int    `yaml:"httpTimeoutSecond"`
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
	config.Database.Password = getEnv("DB_PASSWORD", config.Database.Password)
	config.Database.DBName = getEnv("DB_NAME", defaultString(config.Database.DBName, "zentrix"))
	config.Database.SSLMode = getEnv("DB_SSLMODE", defaultString(config.Database.SSLMode, "disable"))
	config.Redis.Default.Address = getEnv("REDIS_ADDRESS", defaultString(config.Redis.Default.Address, "127.0.0.1:6379"))
	config.Redis.Default.Password = getEnv("REDIS_PASSWORD", config.Redis.Default.Password)
	if v, err := strconv.Atoi(os.Getenv("REDIS_DB")); err == nil && v >= 0 {
		config.Redis.Default.DB = v
	}
	if !config.IsProduction() {
		config.Database.Password = defaultString(config.Database.Password, DevDBPassword)
		config.Redis.Default.Password = defaultString(config.Redis.Default.Password, DevRedisPassword)
	}

	privateKey, err := security.LoadPEM(os.Getenv("AUTH_JWT_PRIVATE_KEY"), os.Getenv("AUTH_JWT_PRIVATE_KEY_FILE"))
	if err != nil {
		log.Fatalf("AUTH_JWT_PRIVATE_KEY_FILE: %v", err)
	}
	config.Auth.JwtPrivateKeyPEM = privateKey
	config.Auth.JwtKeyId = getEnv("AUTH_JWT_KEY_ID", defaultString(config.Auth.JwtKeyId, security.DefaultKeyID))
	config.Auth.DataEncryptionKey = os.Getenv("DATA_ENCRYPTION_KEY")
	if config.Auth.AdminLoginEmails, err = parseAdminEmails(os.Getenv("ADMIN_LOGIN_EMAILS")); err != nil {
		log.Fatal(err)
	}
	if uris := os.Getenv("AUTH_SSO_REDIRECT_URIS"); uris != "" {
		config.Auth.SSO.AllowedRedirectURIs = splitNonEmpty(uris)
	}
	config.Auth.SSO.TenantRedirectURI = os.Getenv("AUTH_SSO_TENANT_REDIRECT_URI")
	config.Auth.SSO.DefaultTenant = os.Getenv("AUTH_SSO_DEFAULT_TENANT")
	if len(config.Auth.SSO.AllowedRedirectURIs) == 0 {
		config.Auth.SSO.AllowedRedirectURIs = []string{
			"http://localhost:3000/auth/sso/callback",
			"http://127.0.0.1:3000/auth/sso/callback",
		}
	}

	if config.Auth.JwtPrivateKeyPEM == "" {
		log.Fatal("AUTH_JWT_PRIVATE_KEY_FILE (or AUTH_JWT_PRIVATE_KEY) is required, see `make jwt-keys`")
	}
	if err := config.validateProductionSecrets(); err != nil {
		log.Fatal(err)
	}

	globalConfig = &config
	return &config
}

// parseAdminEmails refuses a list with a mistake, because it decides who can release money.
func parseAdminEmails(value string) ([]string, error) {
	emails := splitNonEmpty(strings.ToLower(value))
	if strings.TrimSpace(value) != "" && len(emails) == 0 {
		return nil, errors.New("ADMIN_LOGIN_EMAILS has no address")
	}
	for i, email := range emails {
		if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email {
			return nil, fmt.Errorf("ADMIN_LOGIN_EMAILS: entry %d is not a valid email", i+1)
		}
	}
	slices.Sort(emails)
	return slices.Compact(emails), nil
}

var globalConfig *Config

// Development-only credentials; production refuses to start with them.
const (
	DevDBPassword    = "admin123"
	DevRedisPassword = "redispass"
)

// IsProduction reports whether APP_ENV is production.
func (c *Config) IsProduction() bool {
	return strings.EqualFold(c.Environment, "production")
}

// IsLocal reports whether APP_ENV is a developer machine (local or development).
func (c *Config) IsLocal() bool {
	return strings.EqualFold(c.Environment, "local") || strings.EqualFold(c.Environment, "development")
}

func (c *Config) validateProductionSecrets() error {
	if !c.IsProduction() {
		return nil
	}
	if c.Database.Password == "" || c.Database.Password == DevDBPassword {
		return errors.New("production requires a non-default DB_PASSWORD")
	}
	if c.Redis.Default.Password == DevRedisPassword {
		return errors.New("production requires a non-default REDIS_PASSWORD")
	}
	if c.Auth.DataEncryptionKey == "" {
		return errors.New("production requires DATA_ENCRYPTION_KEY")
	}
	return nil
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
