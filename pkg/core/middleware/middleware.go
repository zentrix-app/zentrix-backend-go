package middleware

import (
	"fmt"
	"net/http"
	"regexp"
	"runtime/debug"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
)

const (
	// HeaderXRequestID is the HTTP header name for request correlation.
	HeaderXRequestID = echo.HeaderXRequestID

	// RequestIDKey is the echo.Context key storing the request identifier.
	RequestIDKey = "request_id"
)

// validRequestID bounds client-supplied X-Request-ID values so they cannot
// inject newlines or oversized payloads into logs.
var validRequestID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// RequestID generates or extracts an X-Request-ID header and binds it to the
// request's context for logger.WithContext.
func RequestID() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			reqID := c.Request().Header.Get(HeaderXRequestID)
			if !validRequestID.MatchString(reqID) {
				reqID = GenerateRequestID()
			}
			c.Response().Header().Set(HeaderXRequestID, reqID)
			c.Set(RequestIDKey, reqID)
			ctx := logger.ContextWithRequestID(c.Request().Context(), reqID)
			c.SetRequest(c.Request().WithContext(ctx))
			return next(c)
		}
	}
}

// GetRequestID retrieves the request ID from echo.Context or the request context.
func GetRequestID(c echo.Context) string {
	if c == nil {
		return ""
	}
	if v, ok := c.Get(RequestIDKey).(string); ok && v != "" {
		return v
	}
	if c.Request() != nil && c.Request().Context() != nil {
		return logger.RequestIDFromContext(c.Request().Context())
	}
	return ""
}

// Logger logs every request with its final status code.
func Logger(log logger.Logger) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			start := time.Now()
			err := next(c)
			duration := time.Since(start)

			reqPath := c.Path()
			if reqPath == "" && c.Request() != nil && c.Request().URL != nil {
				reqPath = c.Request().URL.Path
			}

			log.Info("HTTP Request",
				logger.Method(c.Request().Method),
				logger.Path(reqPath),
				logger.StatusCode(response.StatusFor(c, err)),
				logger.Duration(duration),
				logger.String("ip", c.RealIP()),
				logger.String("user_agent", c.Request().UserAgent()),
				logger.RequestID(GetRequestID(c)),
			)
			return err
		}
	}
}

// ErrorLogger logs errors returned by handlers, and 5xx responses whose error
// was recorded by the response package (and hidden from the client).
func ErrorLogger(log logger.Logger) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			err := next(c)
			status := response.StatusFor(c, err)

			logged := err
			if logged == nil && status >= http.StatusInternalServerError {
				logged, _ = c.Get(response.ErrorLocalsKey).(error)
			}
			if logged != nil {
				reqPath := c.Path()
				if reqPath == "" && c.Request() != nil && c.Request().URL != nil {
					reqPath = c.Request().URL.Path
				}

				log.Error("HTTP Error",
					logger.Method(c.Request().Method),
					logger.Path(reqPath),
					logger.StatusCode(status),
					logger.Error(logged),
					logger.String("ip", c.RealIP()),
					logger.RequestID(GetRequestID(c)),
				)
			}
			return err
		}
	}
}

// Recover turns a panic in a downstream handler into a 500 response instead of
// crashing the process. Register it after Logger/ErrorLogger so the failure is
// logged with the request.
func Recover(log logger.Logger) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) (err error) {
			defer func() {
				if r := recover(); r != nil {
					reqPath := c.Path()
					if reqPath == "" && c.Request() != nil && c.Request().URL != nil {
						reqPath = c.Request().URL.Path
					}

					log.Error("panic recovered",
						logger.Any("panic", r),
						logger.String("stack", string(debug.Stack())),
						logger.Method(c.Request().Method),
						logger.Path(reqPath),
						logger.RequestID(GetRequestID(c)),
					)
					err = response.InternalError(c, "internal server error", fmt.Errorf("panic: %v", r))
				}
			}()
			return next(c)
		}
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
