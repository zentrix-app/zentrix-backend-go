package util

import (
	"github.com/gofiber/fiber/v2"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/model"
)

// SuccessResponse returns a standardized success response
func SuccessResponse(c *fiber.Ctx, statusCode int, message string, data interface{}) error {
	return c.Status(statusCode).JSON(model.ResponseModel{
		StatusCode: statusCode,
		Message:    message,
		Error:      nil,
		Data:       data,
	})
}

func SuccessPaginationResponse(c *fiber.Ctx, statusCode int, message string, pagination model.Pagination, data interface{}) error {
	return c.Status(statusCode).JSON(model.ResponsePaginationModel{
		StatusCode: statusCode,
		Message:    message,
		Data:       data,
		Pagination: pagination,
	})
}

// ErrorResponse returns a standardized error response
func ErrorResponse(c *fiber.Ctx, statusCode int, message string, err error) error {
	errorMsg := ""
	if err != nil {
		errorMsg = err.Error()
	}

	return c.Status(statusCode).JSON(model.ResponseModel{
		StatusCode: statusCode,
		Message:    message,
		Error:      &errorMsg,
		Data:       nil,
	})
}

// ValidationErrorResponse returns a standardized validation error response
func ValidationErrorResponse(c *fiber.Ctx, message string) error {
	return ErrorResponse(c, 400, message, NewError(message))
}

// InternalErrorResponse returns a standardized internal server error response
func InternalErrorResponse(c *fiber.Ctx, message string, err error) error {
	return ErrorResponse(c, 500, message, err)
}

// NotFoundResponse returns a standardized not found error response
func NotFoundResponse(c *fiber.Ctx, message string) error {
	return ErrorResponse(c, 404, message, NewError(message))
}

// UnauthorizedResponse returns a standardized unauthorized error response
func UnauthorizedResponse(c *fiber.Ctx, message string) error {
	return ErrorResponse(c, 401, message, NewError(message))
}

// ConflictResponse returns a standardized conflict error response
func ConflictResponse(c *fiber.Ctx, message string) error {
	return ErrorResponse(c, 409, message, NewError(message))
}
