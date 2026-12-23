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
	assert.True(t, data.Success)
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
	assert.True(t, data.Success)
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
	assert.True(t, data.Success)
	assert.Equal(t, http.StatusOK, data.StatusCode)
	assert.Equal(t, "list retrieved", data.Message)
	assert.Nil(t, data.Error)
	assert.Equal(t, 10, data.Pagination.Limit)
	assert.Equal(t, 20, data.Pagination.Offset)
	assert.Equal(t, int64(100), data.Pagination.Total)
	// Normalized page fields
	assert.Equal(t, 3, data.Pagination.Page)
	assert.Equal(t, 10, data.Pagination.PageSize)
	assert.Equal(t, int64(100), data.Pagination.TotalItems)
	assert.Equal(t, 10, data.Pagination.TotalPages)
}

func TestNewPagination(t *testing.T) {
	p := NewPagination(2, 15, 45)
	assert.Equal(t, 2, p.Page)
	assert.Equal(t, 15, p.PageSize)
	assert.Equal(t, int64(45), p.TotalItems)
	assert.Equal(t, 3, p.TotalPages)
	assert.Equal(t, 15, p.Limit)
	assert.Equal(t, 15, p.Offset)
	assert.Equal(t, int64(45), p.Total)

	// Defaults for zero or negative values
	pDefault := NewPagination(0, 0, 0)
	assert.Equal(t, 1, pDefault.Page)
	assert.Equal(t, 20, pDefault.PageSize)
	assert.Equal(t, int64(0), pDefault.TotalItems)
	assert.Equal(t, 0, pDefault.TotalPages)
}

func TestValidationError(t *testing.T) {
	e := echo.New()
	e.POST("/validate", func(c echo.Context) error {
		return ValidationError(c, "validation failed",
			FieldError{Field: "email", Message: "invalid email format"},
			FieldError{Field: "amount", Message: "must be positive"},
		)
	})

	req := httptest.NewRequest(http.MethodPost, "/validate", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	resp := rec.Result()

	assert.Equal(t, http.StatusUnprocessableEntity, resp.StatusCode)

	data := parseResponse[ResponseModel](t, resp)
	assert.False(t, data.Success)
	assert.Equal(t, http.StatusUnprocessableEntity, data.StatusCode)
	assert.Equal(t, "validation failed", data.Message)
	require.NotNil(t, data.Error)
	assert.Equal(t, "validation failed", *data.Error)
	require.Len(t, data.Errors, 2)
	assert.Equal(t, "email", data.Errors[0].Field)
	assert.Equal(t, "invalid email format", data.Errors[0].Message)
	assert.Equal(t, "amount", data.Errors[1].Field)
	assert.Equal(t, "must be positive", data.Errors[1].Message)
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
			assert.False(t, data.Success)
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
	assert.False(t, data.Success)
	assert.Equal(t, http.StatusInternalServerError, data.StatusCode)
	assert.Equal(t, "database query failed", data.Message)
	require.NotNil(t, data.Error)
	// Must mask raw error to "internal server error" in JSON
	assert.Equal(t, "internal server error", *data.Error)
	// Must keep raw error in locals for logging
	require.NotNil(t, capturedLocalsErr)
	assert.Equal(t, rawDBError, capturedLocalsErr)
}

func TestCustomHTTPErrorHandler(t *testing.T) {
	e := echo.New()
	e.HTTPErrorHandler = CustomHTTPErrorHandler

	// 1. 404 Route Not Found
	req404 := httptest.NewRequest(http.MethodGet, "/non-existent", nil)
	rec404 := httptest.NewRecorder()
	e.ServeHTTP(rec404, req404)
	resp404 := rec404.Result()

	assert.Equal(t, http.StatusNotFound, resp404.StatusCode)
	data404 := parseResponse[ResponseModel](t, resp404)
	assert.False(t, data404.Success)
	assert.Equal(t, http.StatusNotFound, data404.StatusCode)
	assert.Equal(t, "Not Found", data404.Message)
	require.NotNil(t, data404.Error)
	assert.Equal(t, "Not Found", *data404.Error)

	// 2. Unhandled handler error returning echo.HTTPError
	e.GET("/echo-error", func(c echo.Context) error {
		return echo.NewHTTPError(http.StatusMethodNotAllowed, "method not allowed on resource")
	})
	req405 := httptest.NewRequest(http.MethodGet, "/echo-error", nil)
	rec405 := httptest.NewRecorder()
	e.ServeHTTP(rec405, req405)
	resp405 := rec405.Result()

	assert.Equal(t, http.StatusMethodNotAllowed, resp405.StatusCode)
	data405 := parseResponse[ResponseModel](t, resp405)
	assert.False(t, data405.Success)
	assert.Equal(t, http.StatusMethodNotAllowed, data405.StatusCode)
	assert.Equal(t, "method not allowed on resource", data405.Message)

	// 3. Unhandled generic error returns 500 masked
	e.GET("/generic-err", func(c echo.Context) error {
		return errors.New("raw secret error")
	})
	req500 := httptest.NewRequest(http.MethodGet, "/generic-err", nil)
	rec500 := httptest.NewRecorder()
	e.ServeHTTP(rec500, req500)
	resp500 := rec500.Result()

	assert.Equal(t, http.StatusInternalServerError, resp500.StatusCode)
	data500 := parseResponse[ResponseModel](t, resp500)
	assert.False(t, data500.Success)
	assert.Equal(t, http.StatusInternalServerError, data500.StatusCode)
	require.NotNil(t, data500.Error)
	assert.Equal(t, "internal server error", *data500.Error)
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

func TestErrorWithCode(t *testing.T) {
	e := echo.New()
	e.GET("/coded", func(c echo.Context) error {
		return ErrorWithCode(c, http.StatusConflict, "transfer_paid", "already paid", nil)
	})
	e.GET("/plain", func(c echo.Context) error { return Error(c, http.StatusConflict, "conflict", nil) })
	get := func(path string) string {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusConflict, rec.Code)
		return rec.Body.String()
	}
	assert.Contains(t, get("/coded"), `"code":"transfer_paid"`)
	assert.NotContains(t, get("/plain"), `"code"`)
}
