package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

// RequestID generates or extracts an X-Request-ID header
func RequestID() fiber.Handler {
	return func(c *fiber.Ctx) error {
		reqID := c.Get("X-Request-ID")
		if reqID == "" {
			reqID = generateID()
			c.Set("X-Request-ID", reqID)
		}
		c.Locals("request_id", reqID)
		return c.Next()
	}
}

// Logger logs incoming requests using structured logger
func Logger(log logger.Logger) fiber.Handler {
	return func(c *fiber.Ctx) error {
		start := time.Now()
		err := c.Next()
		duration := time.Since(start)

		log.Info("HTTP Request",
			logger.Method(c.Method()),
			logger.Path(c.Path()),
			logger.StatusCode(c.Response().StatusCode()),
			logger.Duration(duration),
			logger.String("ip", c.IP()),
			logger.String("user_agent", c.Get("User-Agent")),
			logger.RequestID(fmt.Sprint(c.Locals("request_id"))),
		)
		return err
	}
}

// ErrorLogger logs 4xx/5xx errors
func ErrorLogger(log logger.Logger) fiber.Handler {
	return func(c *fiber.Ctx) error {
		err := c.Next()
		if err != nil {
			log.Error("HTTP Error",
				logger.Method(c.Method()),
				logger.Path(c.Path()),
				logger.StatusCode(c.Response().StatusCode()),
				logger.Error(err),
				logger.String("ip", c.IP()),
				logger.RequestID(fmt.Sprint(c.Locals("request_id"))),
			)
		}
		return err
	}
}

func generateID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s-%s", time.Now().Format("20060102150405"), hex.EncodeToString(b))
}
