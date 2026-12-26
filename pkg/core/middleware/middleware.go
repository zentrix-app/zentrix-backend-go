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
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
)

const (
	HeaderXRequestID = echo.HeaderXRequestID
	RequestIDKey     = "request_id"
)

var validRequestID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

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

// Logger logs every request; a probe only when it fails.
func Logger(log logger.Logger) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			start := time.Now()
			err := next(c)
			duration := time.Since(start)
			status := response.StatusFor(c, err)
			if status < http.StatusBadRequest && telemetry.IsProbe(c) {
				return err
			}

			log.Info("HTTP Request",
				logger.Method(c.Request().Method),
				logger.Path(requestPath(c)),
				logger.StatusCode(status),
				logger.Duration(duration),
				logger.String("ip", c.RealIP()),
				logger.String("user_agent", c.Request().UserAgent()),
				logger.RequestID(GetRequestID(c)),
			)
			return err
		}
	}
}

// ErrorLogger logs the cause of a failed request: ours (5xx) as an error, the client's (4xx) as information.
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
				write := log.Info
				if status >= http.StatusInternalServerError {
					write = log.Error
				}
				write("HTTP Error",
					logger.Method(c.Request().Method),
					logger.Path(requestPath(c)),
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

func Recover(log logger.Logger) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) (err error) {
			defer func() {
				if r := recover(); r != nil {
					log.Error("panic recovered",
						logger.Any("panic", r),
						logger.String("stack", string(debug.Stack())),
						logger.Method(c.Request().Method),
						logger.Path(requestPath(c)),
						logger.RequestID(GetRequestID(c)),
					)
					err = response.InternalError(c, "internal server error", fmt.Errorf("panic: %v", r))
				}
			}()
			return next(c)
		}
	}
}

func GenerateRequestID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.NewString()
	}
	return id.String()
}

func requestPath(c echo.Context) string {
	if path := c.Path(); path != "" {
		return path
	}
	if req := c.Request(); req != nil && req.URL != nil {
		return req.URL.Path
	}
	return ""
}
