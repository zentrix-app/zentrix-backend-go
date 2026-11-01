package response

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func parseResponse[T any](t *testing.T, res *http.Response) T {
	t.Helper()
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	defer res.Body.Close()

	var result T
	require.NoError(t, json.Unmarshal(body, &result))
	return result
}

func TestSuccess(t *testing.T) {
	e := echo.New()
	e.GET("/test", func(c echo.Context) error {
		return Success(c, http.StatusOK, "operation successful", map[string]string{"foo": "bar"})
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	resp := rec.Result()

	assert.Equal(t, http.StatusOK, resp.StatusCode)

	data := parseResponse[ResponseModel](t, resp)
	assert.Equal(t, http.StatusOK, data.StatusCode)
	assert.Equal(t, "operation successful", data.Message)
	assert.Nil(t, data.Error)
	assert.Equal(t, map[string]interface{}{"foo": "bar"}, data.Data)
}

func TestCreated(t *testing.T) {
	e := echo.New()
	e.POST("/create", func(c echo.Context) error {
		return Created(c, "resource created", map[string]int{"id": 42})
	})

	req := httptest.NewRequest(http.MethodPost, "/create", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	resp := rec.Result()

	assert.Equal(t, http.StatusCreated, resp.StatusCode)

	data := parseResponse[ResponseModel](t, resp)
	assert.Equal(t, http.StatusCreated, data.StatusCode)
	assert.Equal(t, "resource created", data.Message)
	assert.Nil(t, data.Error)
}

func TestNoContent(t *testing.T) {
	e := echo.New()
	e.DELETE("/item", func(c echo.Context) error {
		return NoContent(c)
	})

	req := httptest.NewRequest(http.MethodDelete, "/item", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	resp := rec.Result()

	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
}

func TestSuccessPagination(t *testing.T) {
	e := echo.New()
	e.GET("/paginated", func(c echo.Context) error {
		items := []string{"item1", "item2"}
		paging := Pagination{Limit: 10, Offset: 20, Total: 100}
		return SuccessPagination(c, http.StatusOK, "list retrieved", paging, items)
	})

	req := httptest.NewRequest(http.MethodGet, "/paginated", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	resp := rec.Result()

	assert.Equal(t, http.StatusOK, resp.StatusCode)

	data := parseResponse[ResponsePaginationModel](t, resp)
	assert.Equal(t, http.StatusOK, data.StatusCode)
	assert.Equal(t, "list retrieved", data.Message)
	assert.Nil(t, data.Error)
	assert.Equal(t, 10, data.Pagination.Limit)
	assert.Equal(t, 20, data.Pagination.Offset)
	assert.Equal(t, int64(100), data.Pagination.Total)
}

func TestClientErrors(t *testing.T) {
	tests := []struct {
		name         string
		handler      func(c echo.Context) error
		expectedCode int
		expectedMsg  string
		expectedErr  string
	}{
		{
			name: "BadRequest with explicit error",
			handler: func(c echo.Context) error {
				return BadRequest(c, "invalid payload", errors.New("missing field email"))
			},
			expectedCode: http.StatusBadRequest,
			expectedMsg:  "invalid payload",
			expectedErr:  "missing field email",
		},
		{
			name: "BadRequest without error defaults to message",
			handler: func(c echo.Context) error {
				return BadRequest(c, "bad request default")
			},
			expectedCode: http.StatusBadRequest,
			expectedMsg:  "bad request default",
			expectedErr:  "bad request default",
		},
		{
			name: "Unauthorized",
			handler: func(c echo.Context) error {
				return Unauthorized(c, "token expired")
			},
			expectedCode: http.StatusUnauthorized,
			expectedMsg:  "token expired",
			expectedErr:  "token expired",
		},
		{
			name: "Forbidden",
			handler: func(c echo.Context) error {
				return Forbidden(c, "access denied")
			},
			expectedCode: http.StatusForbidden,
			expectedMsg:  "access denied",
			expectedErr:  "access denied",
		},
		{
			name: "NotFound",
			handler: func(c echo.Context) error {
				return NotFound(c, "user not found")
			},
			expectedCode: http.StatusNotFound,
			expectedMsg:  "user not found",
			expectedErr:  "user not found",
		},
		{
			name: "Conflict",
			handler: func(c echo.Context) error {
				return Conflict(c, "email already registered")
			},
			expectedCode: http.StatusConflict,
			expectedMsg:  "email already registered",
			expectedErr:  "email already registered",
		},
		{
			name: "UnprocessableEntity",
			handler: func(c echo.Context) error {
				return UnprocessableEntity(c, "validation error", errors.New("amount must be positive"))
			},
			expectedCode: http.StatusUnprocessableEntity,
			expectedMsg:  "validation error",
			expectedErr:  "amount must be positive",
		},
		{
			name: "TooManyRequests",
			handler: func(c echo.Context) error {
				return TooManyRequests(c, "rate limit exceeded")
			},
			expectedCode: http.StatusTooManyRequests,
			expectedMsg:  "rate limit exceeded",
			expectedErr:  "rate limit exceeded",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := echo.New()
			var capturedLocalsErr error

			e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
				return func(c echo.Context) error {
					err := next(c)
					if errVal, ok := c.Get(ErrorLocalsKey).(error); ok {
						capturedLocalsErr = errVal
					}
					return err
				}
			})
			e.GET("/test", tc.handler)

			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			resp := rec.Result()

			assert.Equal(t, tc.expectedCode, resp.StatusCode)

			data := parseResponse[ResponseModel](t, resp)
			assert.Equal(t, tc.expectedCode, data.StatusCode)
			assert.Equal(t, tc.expectedMsg, data.Message)
			require.NotNil(t, data.Error)
			assert.Equal(t, tc.expectedErr, *data.Error)
			assert.NotNil(t, capturedLocalsErr)
		})
	}
}

func TestInternalError_MaskingAndLocals(t *testing.T) {
	e := echo.New()
	var capturedLocalsErr error

	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			err := next(c)
			if errVal, ok := c.Get(ErrorLocalsKey).(error); ok {
				capturedLocalsErr = errVal
			}
			return err
		}
	})

	rawDBError := errors.New("pq: connection terminated unexpectedly; secret=123")
	e.GET("/db-fail", func(c echo.Context) error {
		return InternalError(c, "database query failed", rawDBError)
	})

	req := httptest.NewRequest(http.MethodGet, "/db-fail", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	resp := rec.Result()

	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)

	data := parseResponse[ResponseModel](t, resp)
	assert.Equal(t, http.StatusInternalServerError, data.StatusCode)
	assert.Equal(t, "database query failed", data.Message)
	require.NotNil(t, data.Error)
	// Must mask raw error to "internal server error" in JSON
	assert.Equal(t, "internal server error", *data.Error)
	// Must keep raw error in locals for logging
	require.NotNil(t, capturedLocalsErr)
	assert.Equal(t, rawDBError, capturedLocalsErr)
}

func TestStatusFor(t *testing.T) {
	t.Run("nil error and nil ctx returns OK", func(t *testing.T) {
		assert.Equal(t, http.StatusOK, StatusFor(nil, nil))
	})

	t.Run("nil error with ctx returns response status", func(t *testing.T) {
		e := echo.New()
		var statusCode int
		e.GET("/status", func(c echo.Context) error {
			_ = c.NoContent(http.StatusAccepted)
			statusCode = StatusFor(c, nil)
			return nil
		})

		req := httptest.NewRequest(http.MethodGet, "/status", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusAccepted, statusCode)
	})

	t.Run("echo.HTTPError returns custom status", func(t *testing.T) {
		he := echo.NewHTTPError(http.StatusPaymentRequired, "payment needed")
		assert.Equal(t, http.StatusPaymentRequired, StatusFor(nil, he))
	})

	t.Run("generic error returns InternalServerError", func(t *testing.T) {
		assert.Equal(t, http.StatusInternalServerError, StatusFor(nil, errors.New("some error")))
	})
}
