package response

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
)

// ErrorLocalsKey is the echo.Context key under which Error stores the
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
func Success(c echo.Context, statusCode int, message string, data interface{}) error {
	return c.JSON(statusCode, ResponseModel{
		StatusCode: statusCode,
		Message:    message,
		Data:       data,
	})
}

// SuccessPagination returns a standard paginated response
func SuccessPagination(c echo.Context, statusCode int, message string, pagination Pagination, data interface{}) error {
	return c.JSON(statusCode, ResponsePaginationModel{
		StatusCode: statusCode,
		Message:    message,
		Data:       data,
		Pagination: pagination,
	})
}

// Created returns a standard 201 Created response
func Created(c echo.Context, message string, data interface{}) error {
	return Success(c, http.StatusCreated, message, data)
}

// NoContent returns a standard 204 No Content response
func NoContent(c echo.Context) error {
	return c.NoContent(http.StatusNoContent)
}

// Error returns a standardized error response. For 5xx statuses the error
// detail is replaced with a generic message; the real error is kept in
// c.Set(ErrorLocalsKey, err) for logging.
func Error(c echo.Context, statusCode int, message string, err error) error {
	var errStr *string
	if err != nil {
		c.Set(ErrorLocalsKey, err)
		s := err.Error()
		if statusCode >= http.StatusInternalServerError {
			s = internalErrorMessage
		}
		errStr = &s
	}
	return c.JSON(statusCode, ResponseModel{
		StatusCode: statusCode,
		Message:    message,
		Error:      errStr,
		Data:       nil,
	})
}

// clientError builds a 4xx response whose error defaults to the message.
func clientError(c echo.Context, statusCode int, message string, err []error) error {
	var e error
	if len(err) > 0 {
		e = err[0]
	} else if message != "" {
		e = errors.New(message)
	}
	return Error(c, statusCode, message, e)
}

// BadRequest (400)
func BadRequest(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusBadRequest, message, err)
}

// Unauthorized (401)
func Unauthorized(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusUnauthorized, message, err)
}

// Forbidden (403)
func Forbidden(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusForbidden, message, err)
}

// NotFound (404)
func NotFound(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusNotFound, message, err)
}

// Conflict (409)
func Conflict(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusConflict, message, err)
}

// UnprocessableEntity (422)
func UnprocessableEntity(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusUnprocessableEntity, message, err)
}

// TooManyRequests (429)
func TooManyRequests(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusTooManyRequests, message, err)
}

// InternalError (500)
func InternalError(c echo.Context, message string, err error) error {
	return Error(c, http.StatusInternalServerError, message, err)
}

// StatusFor returns the HTTP status a request will end with once Echo's error
// handler has run: the code of a returned *echo.HTTPError, 500 for any other
// returned error, otherwise the status already written to the response.
func StatusFor(c echo.Context, err error) int {
	if err == nil {
		if c == nil || c.Response() == nil {
			return http.StatusOK
		}
		status := c.Response().Status
		if status == 0 {
			return http.StatusOK
		}
		return status
	}
	var he *echo.HTTPError
	if errors.As(err, &he) {
		return he.Code
	}
	return http.StatusInternalServerError
}
