package response

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v4"
)

const (
	ErrorLocalsKey       = "response_error"
	internalErrorMessage = "internal server error"
)

type ResponseModel struct {
	Success    bool   `json:"success"`
	StatusCode int    `json:"status_code"`
	Message    string `json:"message"`
	// Code is a stable, machine-readable reason; only some refusals have one.
	Code   string       `json:"code,omitempty"`
	Error  *string      `json:"error,omitempty"`
	Errors []FieldError `json:"errors,omitempty"`
	Data   any          `json:"data,omitempty"`
}

type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

type ResponsePaginationModel struct {
	Success    bool       `json:"success"`
	StatusCode int        `json:"status_code"`
	Message    string     `json:"message"`
	Error      *string    `json:"error,omitempty"`
	Pagination Pagination `json:"pagination"`
	Data       any        `json:"data,omitempty"`
}

type Pagination struct {
	Page       int   `json:"page"`
	PageSize   int   `json:"page_size"`
	TotalItems int64 `json:"total_items"`
	TotalPages int   `json:"total_pages"`
	Limit      int   `json:"limit,omitempty"`
	Offset     int   `json:"offset,omitempty"`
	Total      int64 `json:"total,omitempty"`
}

// NewPagination constructs a Pagination struct with page, page_size, total_items and computes total_pages.
// It also populates limit, offset, total for backward compatibility.
func NewPagination(page, pageSize int, totalItems int64) Pagination {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	totalPages := 0
	if totalItems > 0 {
		totalPages = int((totalItems + int64(pageSize) - 1) / int64(pageSize))
	}
	offset := (page - 1) * pageSize
	return Pagination{
		Page:       page,
		PageSize:   pageSize,
		TotalItems: totalItems,
		TotalPages: totalPages,
		Limit:      pageSize,
		Offset:     offset,
		Total:      totalItems,
	}
}

// NormalizeLimitOffset clamps limit and offset to safe pagination bounds.
func NormalizeLimitOffset(limit, offset, defaultLimit, maxLimit int) (int, int) {
	if defaultLimit <= 0 {
		defaultLimit = 20
	}
	if maxLimit <= 0 {
		maxLimit = 100
	}
	if limit <= 0 {
		limit = defaultLimit
	} else if limit > maxLimit {
		limit = maxLimit
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

func normalizePagination(p Pagination) Pagination {
	// If caller passed legacy Limit/Offset/Total without Page:
	if p.Page == 0 && p.Limit > 0 {
		p.Page = (p.Offset / p.Limit) + 1
		p.PageSize = p.Limit
		p.TotalItems = p.Total
		if p.Total > 0 {
			p.TotalPages = int((p.Total + int64(p.Limit) - 1) / int64(p.Limit))
		}
	} else if p.Page > 0 && p.Limit == 0 && p.PageSize > 0 {
		p.Limit = p.PageSize
		p.Offset = (p.Page - 1) * p.PageSize
		p.Total = p.TotalItems
		if p.TotalItems > 0 && p.TotalPages == 0 {
			p.TotalPages = int((p.TotalItems + int64(p.PageSize) - 1) / int64(p.PageSize))
		}
	}
	return p
}

func Success(c echo.Context, statusCode int, message string, data any) error {
	return c.JSON(statusCode, ResponseModel{
		Success:    true,
		StatusCode: statusCode,
		Message:    message,
		Data:       data,
	})
}

func SuccessPagination(c echo.Context, statusCode int, message string, pagination Pagination, data any) error {
	return c.JSON(statusCode, ResponsePaginationModel{
		Success:    true,
		StatusCode: statusCode,
		Message:    message,
		Data:       data,
		Pagination: normalizePagination(pagination),
	})
}

func Created(c echo.Context, message string, data any) error {
	return Success(c, http.StatusCreated, message, data)
}

func NoContent(c echo.Context) error {
	return c.NoContent(http.StatusNoContent)
}

func Error(c echo.Context, statusCode int, message string, err error) error {
	return ErrorWithCode(c, statusCode, "", message, err)
}

// ErrorWithCode is Error with a stable code that clients can branch on instead of the message.
func ErrorWithCode(c echo.Context, statusCode int, code, message string, err error) error {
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
		Success:    false,
		StatusCode: statusCode,
		Message:    message,
		Code:       code,
		Error:      errStr,
		Data:       nil,
	})
}

func ValidationError(c echo.Context, message string, fieldErrors ...FieldError) error {
	var errStr *string
	if message != "" {
		errStr = &message
	}
	return c.JSON(http.StatusUnprocessableEntity, ResponseModel{
		Success:    false,
		StatusCode: http.StatusUnprocessableEntity,
		Message:    message,
		Error:      errStr,
		Errors:     fieldErrors,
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

// CustomHTTPErrorHandler formats uncaught errors (such as 404, 405, or unhandled middleware errors)
// into the standard ResponseModel contract.
func CustomHTTPErrorHandler(err error, c echo.Context) {
	if c.Response().Committed {
		return
	}

	code := http.StatusInternalServerError
	msg := http.StatusText(code)

	var he *echo.HTTPError
	if errors.As(err, &he) {
		code = he.Code
		if m, ok := he.Message.(string); ok {
			msg = m
		} else if he.Message != nil {
			msg = fmt.Sprintf("%v", he.Message)
		}
	}

	errStr := msg
	if code >= http.StatusInternalServerError {
		errStr = internalErrorMessage
		if msg == "" {
			msg = internalErrorMessage
		}
	}

	_ = c.JSON(code, ResponseModel{
		Success:    false,
		StatusCode: code,
		Message:    msg,
		Error:      &errStr,
		Data:       nil,
	})
}
