package response

import (
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"
)

const (
	ErrorLocalsKey       = "response_error"
	internalErrorMessage = "internal server error"
)

type ResponseModel struct {
	StatusCode int     `json:"status_code"`
	Message    string  `json:"message"`
	Error      *string `json:"error,omitempty"`
	Data       any     `json:"data,omitempty"`
}

type ResponsePaginationModel struct {
	StatusCode int        `json:"status_code"`
	Message    string     `json:"message"`
	Error      *string    `json:"error,omitempty"`
	Pagination Pagination `json:"pagination"`
	Data       any        `json:"data,omitempty"`
}

type Pagination struct {
	Limit  int   `json:"limit"`
	Offset int   `json:"offset"`
	Total  int64 `json:"total"`
}

func Success(c echo.Context, statusCode int, message string, data any) error {
	return c.JSON(statusCode, ResponseModel{
		StatusCode: statusCode,
		Message:    message,
		Data:       data,
	})
}

func SuccessPagination(c echo.Context, statusCode int, message string, pagination Pagination, data any) error {
	return c.JSON(statusCode, ResponsePaginationModel{
		StatusCode: statusCode,
		Message:    message,
		Data:       data,
		Pagination: pagination,
	})
}

func Created(c echo.Context, message string, data any) error {
	return Success(c, http.StatusCreated, message, data)
}

func NoContent(c echo.Context) error {
	return c.NoContent(http.StatusNoContent)
}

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

func clientError(c echo.Context, statusCode int, message string, err []error) error {
	var e error
	if len(err) > 0 {
		e = err[0]
	} else if message != "" {
		e = errors.New(message)
	}
	return Error(c, statusCode, message, e)
}

func BadRequest(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusBadRequest, message, err)
}

func Unauthorized(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusUnauthorized, message, err)
}

func Forbidden(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusForbidden, message, err)
}

func NotFound(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusNotFound, message, err)
}

func Conflict(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusConflict, message, err)
}

func UnprocessableEntity(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusUnprocessableEntity, message, err)
}

func TooManyRequests(c echo.Context, message string, err ...error) error {
	return clientError(c, http.StatusTooManyRequests, message, err)
}

func InternalError(c echo.Context, message string, err error) error {
	return Error(c, http.StatusInternalServerError, message, err)
}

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
