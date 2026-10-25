package config

import (
	"log"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config holds all notification-svc configuration.
type Config struct {
	Environment string         `yaml:"environment"`
	Server      ServerConfig   `yaml:"server"`
	Logger      LoggerConfig   `yaml:"logger"`
	Kafka       KafkaConfig    `yaml:"kafka"`
	Email       EmailConfig    `yaml:"email"`
	Telegram    TelegramConfig `yaml:"telegram"`
}

type ServerConfig struct {
	Port           string `yaml:"port"`
	ReadBufferSize int    `yaml:"readBufferSize"`
}

type LoggerConfig struct {
	Level  string `yaml:"level"`
	Stdout bool   `yaml:"stdout"`
}

type KafkaConfig struct {
	Brokers []string `yaml:"brokers"`
	Topic   string   `yaml:"topic"`
	GroupID string   `yaml:"group_id"`
}

type EmailConfig struct {
	Provider string          `yaml:"provider"` // "mock" or "smtp"
	From     EmailFromConfig `yaml:"from"`
	SMTP     SMTPConfig      `yaml:"smtp"`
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
	AdminChatID string `yaml:"admin_chat_ID"`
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

	if brokers := os.Getenv("KAFKA_BROKERS"); brokers != "" {
		config.Kafka.Brokers = splitNonEmpty(brokers)
	}
	if len(config.Kafka.Brokers) == 0 {
		config.Kafka.Brokers = []string{"localhost:9094"}
	}

	config.Kafka.Topic = getEnv("KAFKA_NOTIFICATION_TOPIC", defaultString(config.Kafka.Topic, "notification-events"))
	config.Kafka.GroupID = getEnv("KAFKA_NOTIFICATION_GROUP", defaultString(config.Kafka.GroupID, "notification-service-group"))

	config.Email.Provider = getEnv("EMAIL_PROVIDER", defaultString(config.Email.Provider, "mock"))
	config.Email.From.Email = getEnv("FROM_EMAIL", defaultString(config.Email.From.Email, "no-reply@zentrix.io"))
	config.Email.From.Name = getEnv("FROM_NAME", defaultString(config.Email.From.Name, "Zentrix Official"))

	config.Email.SMTP.Host = getEnv("SMTP_HOST", defaultString(config.Email.SMTP.Host, "in-v3.mailjet.com"))
	config.Email.SMTP.Port = getEnv("SMTP_PORT", defaultString(config.Email.SMTP.Port, "587"))

	smtpUser := getEnv("SMTP_USER", os.Getenv("MAILJET_API_KEY"))
	config.Email.SMTP.User = defaultString(smtpUser, config.Email.SMTP.User)

	smtpPass := getEnv("SMTP_PASSWORD", os.Getenv("MAILJET_SECRET_KEY"))
	config.Email.SMTP.Password = defaultString(smtpPass, config.Email.SMTP.Password)

	config.Telegram.BotToken = getEnv("TELEGRAM_BOT_TOKEN", config.Telegram.BotToken)
	config.Telegram.AdminChatID = getEnv("TELEGRAM_ADMIN_CHAT_ID", config.Telegram.AdminChatID)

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
