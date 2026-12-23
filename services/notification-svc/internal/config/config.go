package config

import (
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config holds all notification-svc configuration.
type Config struct {
	Environment  string             `yaml:"environment"`
	Server       ServerConfig       `yaml:"server"`
	Logger       LoggerConfig       `yaml:"logger"`
	Events       EventsConfig       `yaml:"events"`
	Redis        RedisConfig        `yaml:"redis"`
	Idempotency  IdempotencyConfig  `yaml:"idempotency"`
	Email        EmailConfig        `yaml:"email"`
	Telegram     TelegramConfig     `yaml:"telegram"`
	AlertWebhook AlertWebhookConfig `yaml:"alert_webhook"`
}

type ServerConfig struct {
	Port           string `yaml:"port"`
	ReadBufferSize int    `yaml:"readBufferSize"`
}

type LoggerConfig struct {
	Level  string `yaml:"level"`
	Stdout bool   `yaml:"stdout"`
}

type EventsConfig struct {
	Topic   string `yaml:"topic"`
	GroupID string `yaml:"group_id"`
}

type RedisConfig struct {
	Enabled  bool   `yaml:"enabled"`
	Host     string `yaml:"host"`
	Port     string `yaml:"port"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
}

// Addr returns host:port formatted for redis.Options.
func (r *RedisConfig) Addr() string {
	return net.JoinHostPort(r.Host, r.Port)
}

type IdempotencyConfig struct {
	TTL    time.Duration `yaml:"ttl"`
	Prefix string        `yaml:"prefix"`
}

type EmailConfig struct {
	Provider string          `yaml:"provider"` // "mock" or "smtp"
	From     EmailFromConfig `yaml:"from"`
	SMTP     SMTPConfig      `yaml:"smtp"`
	// ServiceToken lets the broker read its login email text and report what it sent; env only.
	ServiceToken string `yaml:"-"`
}

type EmailFromConfig struct {
	Email string `yaml:"email"`
	Name  string `yaml:"name"`
}

type SMTPConfig struct {
	Host     string `yaml:"host"`
	Port     string `yaml:"port"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
}

type TelegramConfig struct {
	BotToken    string `yaml:"bot_token"`
	AdminChatID string `yaml:"admin_chat_id"` // Corrected: was admin_chat_ID
}

type AlertWebhookConfig struct {
	DiscordWebhookURL string `yaml:"discord_webhook_url"`
	WebhookURL        string `yaml:"webhook_url"`
	WebhookFormat     string `yaml:"webhook_format"`
	FallbackEmail     string `yaml:"fallback_email"`
}

// EffectiveWebhookURL returns the configured Discord webhook URL or generic webhook URL.
func (a AlertWebhookConfig) EffectiveWebhookURL() string {
	if u := strings.TrimSpace(a.DiscordWebhookURL); u != "" {
		return u
	}
	return strings.TrimSpace(a.WebhookURL)
}

// LoadConfig loads configuration from YAML file with fallback to environment variables.
func LoadConfig() *Config {
	var config Config
	configPath := getEnv("CONFIG_PATH", "configs/config.yaml")

	data, err := tryReadFile(
		configPath,
		"../"+configPath,
		"../../"+configPath,
		"services/notification-svc/"+configPath,
	)
	if err != nil {
		log.Printf("Notice: notification-svc config file not loaded: %v, falling back to environment variables", err)
	} else if len(data) > 0 {
		if err := yaml.Unmarshal(data, &config); err != nil {
			log.Fatalf("Failed to parse notification-svc config file: %v", err)
		}
	}

	// Environment variable overrides (12-Factor App)
	config.Environment = getEnv("APP_ENV", defaultString(config.Environment, "development"))
	config.Server.Port = getEnv("PORT", defaultString(config.Server.Port, "8084"))
	if rbs := os.Getenv("READ_BUFFER_SIZE"); rbs != "" {
		if val, err := strconv.Atoi(rbs); err == nil && val > 0 {
			config.Server.ReadBufferSize = val
		}
	}
	if config.Server.ReadBufferSize <= 0 {
		config.Server.ReadBufferSize = 16384
	}

	config.Logger.Level = getEnv("LOG_LEVEL", defaultString(config.Logger.Level, "info"))

	config.Events.Topic = getEnv("NOTIFICATION_TOPIC", getEnv("KAFKA_NOTIFICATION_TOPIC", defaultString(config.Events.Topic, "notification-events")))
	config.Events.GroupID = getEnv("NOTIFICATION_GROUP", getEnv("KAFKA_NOTIFICATION_GROUP", defaultString(config.Events.GroupID, "notification-service-group")))

	// Redis overrides
	if re := os.Getenv("REDIS_ENABLED"); re != "" {
		config.Redis.Enabled = strings.ToLower(re) == "true" || re == "1"
	}
	config.Redis.Host = getEnv("REDIS_HOST", defaultString(config.Redis.Host, "localhost"))
	config.Redis.Port = getEnv("REDIS_PORT", defaultString(config.Redis.Port, "6379"))
	config.Redis.Password = getEnv("REDIS_PASSWORD", config.Redis.Password)
	if rdb := os.Getenv("REDIS_DB"); rdb != "" {
		if val, err := strconv.Atoi(rdb); err == nil && val >= 0 {
			config.Redis.DB = val
		}
	}

	// Idempotency overrides
	if ittl := os.Getenv("IDEMPOTENCY_TTL"); ittl != "" {
		if d, err := time.ParseDuration(ittl); err == nil && d > 0 {
			config.Idempotency.TTL = d
		} else if sec, err := strconv.Atoi(ittl); err == nil && sec > 0 {
			config.Idempotency.TTL = time.Duration(sec) * time.Second
		}
	}
	if config.Idempotency.TTL <= 0 {
		config.Idempotency.TTL = 24 * time.Hour
	}

	config.Idempotency.Prefix = getEnv("IDEMPOTENCY_PREFIX", defaultString(config.Idempotency.Prefix, "notif:event:"))

	// Email overrides
	config.Email.Provider = getEnv("EMAIL_PROVIDER", defaultString(config.Email.Provider, "mock"))
	config.Email.From.Email = getEnv("FROM_EMAIL", defaultString(config.Email.From.Email, "no-reply@zentrix.io"))
	config.Email.From.Name = getEnv("FROM_NAME", defaultString(config.Email.From.Name, "Zentrix Official"))

	config.Email.ServiceToken = strings.TrimSpace(os.Getenv("EMAIL_SERVICE_TOKEN"))
	config.Email.SMTP.Host = getEnv("SMTP_HOST", defaultString(config.Email.SMTP.Host, "in-v3.mailjet.com"))
	config.Email.SMTP.Port = getEnv("SMTP_PORT", defaultString(config.Email.SMTP.Port, "587"))

	smtpUser := getEnv("SMTP_USER", os.Getenv("MAILJET_API_KEY"))
	config.Email.SMTP.User = defaultString(smtpUser, config.Email.SMTP.User)

	smtpPass := getEnv("SMTP_PASSWORD", os.Getenv("MAILJET_SECRET_KEY"))
	config.Email.SMTP.Password = defaultString(smtpPass, config.Email.SMTP.Password)

	// Telegram overrides
	config.Telegram.BotToken = getEnv("TELEGRAM_BOT_TOKEN", config.Telegram.BotToken)
	config.Telegram.AdminChatID = getEnv("TELEGRAM_ADMIN_CHAT_ID", config.Telegram.AdminChatID)

	// Alert webhook & email fallback overrides
	config.AlertWebhook.DiscordWebhookURL = getEnv("ALERT_DISCORD_WEBHOOK_URL", config.AlertWebhook.DiscordWebhookURL)
	config.AlertWebhook.WebhookURL = getEnv("ALERT_WEBHOOK_URL", config.AlertWebhook.WebhookURL)
	config.AlertWebhook.WebhookFormat = getEnv("ALERT_WEBHOOK_FORMAT", defaultString(config.AlertWebhook.WebhookFormat, "discord"))
	config.AlertWebhook.FallbackEmail = getEnv("ALERT_FALLBACK_EMAIL", config.AlertWebhook.FallbackEmail)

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
