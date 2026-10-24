package config

import (
	"os"
	"strings"
)

type Config struct {
	Port                string
	KafkaBrokers        []string
	KafkaTopic          string
	KafkaGroupID        string
	EmailProvider       string // "mock" or "smtp"
	SMTPHost            string
	SMTPPort            string
	SMTPUser            string
	SMTPPassword        string
	FromEmail           string
	FromName            string
	TelegramBotToken    string
	TelegramAdminChatID string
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
		Port:                getEnv("PORT", "8084"),
		KafkaBrokers:        brokers,
		KafkaTopic:          getEnv("KAFKA_NOTIFICATION_TOPIC", "notification-events"),
		KafkaGroupID:        getEnv("KAFKA_NOTIFICATION_GROUP", "notification-service-group"),
		EmailProvider:       getEnv("EMAIL_PROVIDER", "mock"),
		SMTPHost:            getEnv("SMTP_HOST", "in-v3.mailjet.com"),
		SMTPPort:            getEnv("SMTP_PORT", "587"),
		SMTPUser:            getEnv("SMTP_USER", os.Getenv("MAILJET_API_KEY")),
		SMTPPassword:        getEnv("SMTP_PASSWORD", os.Getenv("MAILJET_SECRET_KEY")),
		FromEmail:           getEnv("FROM_EMAIL", "no-reply@zentrix.io"),
		FromName:            getEnv("FROM_NAME", "Zentrix Official"),
		TelegramBotToken:    os.Getenv("TELEGRAM_BOT_TOKEN"),
		TelegramAdminChatID: os.Getenv("TELEGRAM_ADMIN_CHAT_ID"),
	}
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}
