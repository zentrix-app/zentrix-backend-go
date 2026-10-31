package response

import (
	"errors"

	"github.com/gofiber/fiber/v2"
)

// ErrorLocalsKey is the fiber.Ctx Locals key under which Error stores the
// underlying error, so request logging can record it even when it is hidden
// from the client.
const ErrorLocalsKey = "response_error"

// internalErrorMessage replaces the error detail of 5xx responses so database
// and infrastructure errors are never leaked to clients.
const internalErrorMessage = "internal server error"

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

// Created returns a standard 201 Created response
func Created(c *fiber.Ctx, message string, data interface{}) error {
	return Success(c, fiber.StatusCreated, message, data)
}

// NoContent returns a standard 204 No Content response
func NoContent(c *fiber.Ctx) error {
	return c.SendStatus(fiber.StatusNoContent)
}

// Error returns a standardized error response. For 5xx statuses the error
// detail is replaced with a generic message; the real error is kept in
// c.Locals(ErrorLocalsKey) for logging.
func Error(c *fiber.Ctx, statusCode int, message string, err error) error {
	var errStr *string
	if err != nil {
		c.Locals(ErrorLocalsKey, err)
		s := err.Error()
		if statusCode >= fiber.StatusInternalServerError {
			s = internalErrorMessage
		}
		errStr = &s
	}
	return c.Status(statusCode).JSON(ResponseModel{
		StatusCode: statusCode,
		Message:    message,
		Error:      errStr,
		Data:       nil,
	})
}

// clientError builds a 4xx response whose error defaults to the message.
func clientError(c *fiber.Ctx, statusCode int, message string, err []error) error {
	var e error
	if len(err) > 0 {
		e = err[0]
	} else if message != "" {
		e = errors.New(message)
	}
	return Error(c, statusCode, message, e)
}

// BadRequest (400)
func BadRequest(c *fiber.Ctx, message string, err ...error) error {
	return clientError(c, fiber.StatusBadRequest, message, err)
}

// Unauthorized (401)
func Unauthorized(c *fiber.Ctx, message string, err ...error) error {
	return clientError(c, fiber.StatusUnauthorized, message, err)
}

// Forbidden (403)
func Forbidden(c *fiber.Ctx, message string, err ...error) error {
	return clientError(c, fiber.StatusForbidden, message, err)
}

// NotFound (404)
func NotFound(c *fiber.Ctx, message string, err ...error) error {
	return clientError(c, fiber.StatusNotFound, message, err)
}

// Conflict (409)
func Conflict(c *fiber.Ctx, message string, err ...error) error {
	return clientError(c, fiber.StatusConflict, message, err)
}

// UnprocessableEntity (422)
func UnprocessableEntity(c *fiber.Ctx, message string, err ...error) error {
	return clientError(c, fiber.StatusUnprocessableEntity, message, err)
}

// TooManyRequests (429)
func TooManyRequests(c *fiber.Ctx, message string, err ...error) error {
	return clientError(c, fiber.StatusTooManyRequests, message, err)
}

// InternalError (500)
func InternalError(c *fiber.Ctx, message string, err error) error {
	return Error(c, fiber.StatusInternalServerError, message, err)
}

// StatusFor returns the HTTP status a request will end with once Fiber's error
// handler has run: the code of a returned *fiber.Error, 500 for any other
// returned error, otherwise the status already written to the response.
func StatusFor(c *fiber.Ctx, err error) int {
	if err == nil {
		if c == nil {
			return fiber.StatusOK
		}
		return c.Response().StatusCode()
	}
	var fe *fiber.Error
	if errors.As(err, &fe) {
		return fe.Code
	}
	return fiber.StatusInternalServerError
}
