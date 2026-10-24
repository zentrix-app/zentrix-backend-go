package response

import (
	"errors"

	"github.com/gofiber/fiber/v2"
)

// ResponseModel represents the standardized API JSON envelope
type ResponseModel struct {
	StatusCode int         `json:"status_code"`
	Message    string      `json:"message"`
	Error      *string     `json:"error,omitempty"`
	Data       interface{} `json:"data,omitempty"`
}

// ResponsePaginationModel represents the standardized API JSON envelope with pagination
type ResponsePaginationModel struct {
	StatusCode int         `json:"status_code"`
	Message    string      `json:"message"`
	Error      *string     `json:"error,omitempty"`
	Pagination Pagination  `json:"pagination"`
	Data       interface{} `json:"data,omitempty"`
}

// Pagination metadata
type Pagination struct {
	Limit  int   `json:"limit"`
	Offset int   `json:"offset"`
	Total  int64 `json:"total"`
}

// Success returns a standard 2xx response
func Success(c *fiber.Ctx, statusCode int, message string, data interface{}) error {
	return c.Status(statusCode).JSON(ResponseModel{
		StatusCode: statusCode,
		Message:    message,
		Data:       data,
	})
}

// SuccessPagination returns a standard paginated response
func SuccessPagination(c *fiber.Ctx, statusCode int, message string, pagination Pagination, data interface{}) error {
	return c.Status(statusCode).JSON(ResponsePaginationModel{
		StatusCode: statusCode,
		Message:    message,
		Data:       data,
		Pagination: pagination,
	})
}

// Error returns a standardized error response
func Error(c *fiber.Ctx, statusCode int, message string, err error) error {
	var errStr *string
	if err != nil {
		s := err.Error()
		errStr = &s
	}
	return c.Status(statusCode).JSON(ResponseModel{
		StatusCode: statusCode,
		Message:    message,
		Error:      errStr,
		Data:       nil,
	})
}

// BadRequest (400)
func BadRequest(c *fiber.Ctx, message string, err ...error) error {
	var e error
	if len(err) > 0 {
		e = err[0]
	} else if message != "" {
		e = errors.New(message)
	}
	return Error(c, fiber.StatusBadRequest, message, e)
}

// Unauthorized (401)
func Unauthorized(c *fiber.Ctx, message string, err ...error) error {
	var e error
	if len(err) > 0 {
		e = err[0]
	} else if message != "" {
		e = errors.New(message)
	}
	return Error(c, fiber.StatusUnauthorized, message, e)
}

// Forbidden (403)
func Forbidden(c *fiber.Ctx, message string, err ...error) error {
	var e error
	if len(err) > 0 {
		e = err[0]
	} else if message != "" {
		e = errors.New(message)
	}
	return Error(c, fiber.StatusForbidden, message, e)
}

// NotFound (404)
func NotFound(c *fiber.Ctx, message string, err ...error) error {
	var e error
	if len(err) > 0 {
		e = err[0]
	} else if message != "" {
		e = errors.New(message)
	}
	return Error(c, fiber.StatusNotFound, message, e)
}

// Conflict (409)
func Conflict(c *fiber.Ctx, message string, err ...error) error {
	var e error
	if len(err) > 0 {
		e = err[0]
	} else if message != "" {
		e = errors.New(message)
	}
	return Error(c, fiber.StatusConflict, message, e)
}

// InternalError (500)
func InternalError(c *fiber.Ctx, message string, err error) error {
	return Error(c, fiber.StatusInternalServerError, message, err)
}
