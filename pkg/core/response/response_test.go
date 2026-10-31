package response

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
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
	app := fiber.New()
	app.Get("/test", func(c *fiber.Ctx) error {
		return Success(c, fiber.StatusOK, "operation successful", map[string]string{"foo": "bar"})
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	data := parseResponse[ResponseModel](t, resp)
	assert.Equal(t, fiber.StatusOK, data.StatusCode)
	assert.Equal(t, "operation successful", data.Message)
	assert.Nil(t, data.Error)
	assert.Equal(t, map[string]interface{}{"foo": "bar"}, data.Data)
}

func TestCreated(t *testing.T) {
	app := fiber.New()
	app.Post("/create", func(c *fiber.Ctx) error {
		return Created(c, "resource created", map[string]int{"id": 42})
	})

	req := httptest.NewRequest(http.MethodPost, "/create", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusCreated, resp.StatusCode)

	data := parseResponse[ResponseModel](t, resp)
	assert.Equal(t, fiber.StatusCreated, data.StatusCode)
	assert.Equal(t, "resource created", data.Message)
	assert.Nil(t, data.Error)
}

func TestNoContent(t *testing.T) {
	app := fiber.New()
	app.Delete("/item", func(c *fiber.Ctx) error {
		return NoContent(c)
	})

	req := httptest.NewRequest(http.MethodDelete, "/item", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusNoContent, resp.StatusCode)
}

func TestSuccessPagination(t *testing.T) {
	app := fiber.New()
	app.Get("/paginated", func(c *fiber.Ctx) error {
		items := []string{"item1", "item2"}
		paging := Pagination{Limit: 10, Offset: 20, Total: 100}
		return SuccessPagination(c, fiber.StatusOK, "list retrieved", paging, items)
	})

	req := httptest.NewRequest(http.MethodGet, "/paginated", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	data := parseResponse[ResponsePaginationModel](t, resp)
	assert.Equal(t, fiber.StatusOK, data.StatusCode)
	assert.Equal(t, "list retrieved", data.Message)
	assert.Nil(t, data.Error)
	assert.Equal(t, 10, data.Pagination.Limit)
	assert.Equal(t, 20, data.Pagination.Offset)
	assert.Equal(t, int64(100), data.Pagination.Total)
}

func TestClientErrors(t *testing.T) {
	tests := []struct {
		name         string
		handler      func(c *fiber.Ctx) error
		expectedCode int
		expectedMsg  string
		expectedErr  string
	}{
		{
			name: "BadRequest with explicit error",
			handler: func(c *fiber.Ctx) error {
				return BadRequest(c, "invalid payload", errors.New("missing field email"))
			},
			expectedCode: fiber.StatusBadRequest,
			expectedMsg:  "invalid payload",
			expectedErr:  "missing field email",
		},
		{
			name: "BadRequest without error defaults to message",
			handler: func(c *fiber.Ctx) error {
				return BadRequest(c, "bad request default")
			},
			expectedCode: fiber.StatusBadRequest,
			expectedMsg:  "bad request default",
			expectedErr:  "bad request default",
		},
		{
			name: "Unauthorized",
			handler: func(c *fiber.Ctx) error {
				return Unauthorized(c, "token expired")
			},
			expectedCode: fiber.StatusUnauthorized,
			expectedMsg:  "token expired",
			expectedErr:  "token expired",
		},
		{
			name: "Forbidden",
			handler: func(c *fiber.Ctx) error {
				return Forbidden(c, "access denied")
			},
			expectedCode: fiber.StatusForbidden,
			expectedMsg:  "access denied",
			expectedErr:  "access denied",
		},
		{
			name: "NotFound",
			handler: func(c *fiber.Ctx) error {
				return NotFound(c, "user not found")
			},
			expectedCode: fiber.StatusNotFound,
			expectedMsg:  "user not found",
			expectedErr:  "user not found",
		},
		{
			name: "Conflict",
			handler: func(c *fiber.Ctx) error {
				return Conflict(c, "email already registered")
			},
			expectedCode: fiber.StatusConflict,
			expectedMsg:  "email already registered",
			expectedErr:  "email already registered",
		},
		{
			name: "UnprocessableEntity",
			handler: func(c *fiber.Ctx) error {
				return UnprocessableEntity(c, "validation error", errors.New("amount must be positive"))
			},
			expectedCode: fiber.StatusUnprocessableEntity,
			expectedMsg:  "validation error",
			expectedErr:  "amount must be positive",
		},
		{
			name: "TooManyRequests",
			handler: func(c *fiber.Ctx) error {
				return TooManyRequests(c, "rate limit exceeded")
			},
			expectedCode: fiber.StatusTooManyRequests,
			expectedMsg:  "rate limit exceeded",
			expectedErr:  "rate limit exceeded",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New()
			var capturedLocalsErr error

			app.Use(func(c *fiber.Ctx) error {
				err := c.Next()
				if e, ok := c.Locals(ErrorLocalsKey).(error); ok {
					capturedLocalsErr = e
				}
				return err
			})
			app.Get("/test", tc.handler)

			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			resp, err := app.Test(req)
			require.NoError(t, err)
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
	app := fiber.New()
	var capturedLocalsErr error

	app.Use(func(c *fiber.Ctx) error {
		err := c.Next()
		if e, ok := c.Locals(ErrorLocalsKey).(error); ok {
			capturedLocalsErr = e
		}
		return err
	})

	rawDBError := errors.New("pq: connection terminated unexpectedly; secret=123")
	app.Get("/db-fail", func(c *fiber.Ctx) error {
		return InternalError(c, "database query failed", rawDBError)
	})

	req := httptest.NewRequest(http.MethodGet, "/db-fail", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusInternalServerError, resp.StatusCode)

	data := parseResponse[ResponseModel](t, resp)
	assert.Equal(t, fiber.StatusInternalServerError, data.StatusCode)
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
		assert.Equal(t, fiber.StatusOK, StatusFor(nil, nil))
	})

	t.Run("nil error with ctx returns response status", func(t *testing.T) {
		app := fiber.New()
		var statusCode int
		app.Get("/status", func(c *fiber.Ctx) error {
			c.Status(fiber.StatusAccepted)
			statusCode = StatusFor(c, nil)
			return c.SendStatus(fiber.StatusAccepted)
		})

		req := httptest.NewRequest(http.MethodGet, "/status", nil)
		_, err := app.Test(req)
		require.NoError(t, err)
		assert.Equal(t, fiber.StatusAccepted, statusCode)
	})

	t.Run("fiber.Error returns custom status", func(t *testing.T) {
		fe := fiber.NewError(fiber.StatusPaymentRequired, "payment needed")
		assert.Equal(t, fiber.StatusPaymentRequired, StatusFor(nil, fe))
	})

	t.Run("generic error returns InternalServerError", func(t *testing.T) {
		assert.Equal(t, fiber.StatusInternalServerError, StatusFor(nil, errors.New("some error")))
	})
}
