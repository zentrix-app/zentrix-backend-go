package middleware

import (
	"fmt"
	"regexp"
	"runtime/debug"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
)

const (
	// HeaderXRequestID is the HTTP header name for request correlation.
	HeaderXRequestID = fiber.HeaderXRequestID

	// RequestIDKey is the fiber.Locals key storing the request identifier.
	RequestIDKey = "request_id"
)

// validRequestID bounds client-supplied X-Request-ID values so they cannot
// inject newlines or oversized payloads into logs.
var validRequestID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// RequestID generates or extracts an X-Request-ID header and binds it to the
// request's user context for logger.WithContext.
func RequestID() fiber.Handler {
	return func(c *fiber.Ctx) error {
		reqID := c.Get(HeaderXRequestID)
		if !validRequestID.MatchString(reqID) {
			reqID = GenerateRequestID()
		}
		c.Set(HeaderXRequestID, reqID)
		c.Locals(RequestIDKey, reqID)
		c.SetUserContext(logger.ContextWithRequestID(c.UserContext(), reqID))
		return c.Next()
	}
}

// GetRequestID retrieves the request ID from fiber.Locals or the request context.
func GetRequestID(c *fiber.Ctx) string {
	if v, ok := c.Locals(RequestIDKey).(string); ok && v != "" {
		return v
	}
	if ctx := c.UserContext(); ctx != nil {
		return logger.RequestIDFromContext(ctx)
	}
	return ""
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
			logger.String("user_agent", c.Get(fiber.HeaderUserAgent)),
			logger.RequestID(GetRequestID(c)),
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
				logger.RequestID(GetRequestID(c)),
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
					logger.RequestID(GetRequestID(c)),
				)
				err = response.InternalError(c, "internal server error", fmt.Errorf("panic: %v", r))
			}
		}()
		return c.Next()
	}
}

// GenerateRequestID creates a time-ordered UUIDv7 for request correlation.
// If UUIDv7 generation fails, it falls back to UUIDv4.
func GenerateRequestID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.NewString()
	}
	return id.String()
}
