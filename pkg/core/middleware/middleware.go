package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"runtime/debug"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
)

// validRequestID bounds client-supplied X-Request-ID values so they cannot
// inject newlines or oversized payloads into logs.
var validRequestID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// RequestID generates or extracts an X-Request-ID header and binds it to the
// request's user context for logger.WithContext.
func RequestID() fiber.Handler {
	return func(c *fiber.Ctx) error {
		reqID := c.Get("X-Request-ID")
		if !validRequestID.MatchString(reqID) {
			reqID = generateID()
		}
		c.Set("X-Request-ID", reqID)
		c.Locals("request_id", reqID)
		c.SetUserContext(logger.ContextWithRequestID(c.UserContext(), reqID))
		return c.Next()
	}
}

// Logger logs every request with its final status code.
func Logger(log logger.Logger) fiber.Handler {
	return func(c *fiber.Ctx) error {
		start := time.Now()
		err := c.Next()
		duration := time.Since(start)

		log.Info("HTTP Request",
			logger.Method(c.Method()),
			logger.Path(c.Path()),
			logger.StatusCode(response.StatusFor(c, err)),
			logger.Duration(duration),
			logger.String("ip", c.IP()),
			logger.String("user_agent", c.Get("User-Agent")),
			logger.RequestID(fmt.Sprint(c.Locals("request_id"))),
		)
		return err
	}
}

// ErrorLogger logs errors returned by handlers, and 5xx responses whose error
// was recorded by the response package (and hidden from the client).
func ErrorLogger(log logger.Logger) fiber.Handler {
	return func(c *fiber.Ctx) error {
		err := c.Next()
		status := response.StatusFor(c, err)

		logged := err
		if logged == nil && status >= fiber.StatusInternalServerError {
			logged, _ = c.Locals(response.ErrorLocalsKey).(error)
		}
		if logged != nil {
			log.Error("HTTP Error",
				logger.Method(c.Method()),
				logger.Path(c.Path()),
				logger.StatusCode(status),
				logger.Error(logged),
				logger.String("ip", c.IP()),
				logger.RequestID(fmt.Sprint(c.Locals("request_id"))),
			)
		}
		return err
	}
}

// Recover turns a panic in a downstream handler into a 500 response instead of
// crashing the process. Register it after Logger/ErrorLogger so the failure is
// logged with the request.
func Recover(log logger.Logger) fiber.Handler {
	return func(c *fiber.Ctx) (err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Error("panic recovered",
					logger.Any("panic", r),
					logger.String("stack", string(debug.Stack())),
					logger.Method(c.Method()),
					logger.Path(c.Path()),
					logger.RequestID(fmt.Sprint(c.Locals("request_id"))),
				)
				err = response.InternalError(c, "internal server error", fmt.Errorf("panic: %v", r))
			}
		}()
		return c.Next()
	}
}

func generateID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s-%s", time.Now().UTC().Format("20060102150405"), hex.EncodeToString(b))
}
