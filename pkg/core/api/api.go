// Package api reads request input and answers refusals the same way in every service that uses it.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
)

const (
	defaultPageSize = 50
	maxPageSize     = 200
	maxPage         = 1 << 20
)

// Refusal is an answer the API gives as it is: HTTP status, stable code and message.
type Refusal struct {
	Status  int
	Code    string
	Message string
}

func (e *Refusal) Error() string { return e.Message }

var ErrNotFound = Refuse(http.StatusNotFound, "not_found", "not found")

func Refuse(status int, code, message string) *Refusal {
	return &Refusal{Status: status, Code: code, Message: message}
}

func BadRequest(format string, a ...any) error {
	return Refuse(http.StatusBadRequest, "bad_request", fmt.Sprintf(format, a...))
}

func Invalid(code, format string, a ...any) error {
	return Refuse(http.StatusUnprocessableEntity, code, fmt.Sprintf(format, a...))
}

// Fail answers a Refusal as it is; any other error is logged and answered as a 500 that says only message.
func Fail(c echo.Context, log logger.Logger, message string, err error) error {
	var r *Refusal
	if errors.As(err, &r) {
		return response.ErrorWithCode(c, r.Status, r.Code, r.Message, nil)
	}
	log.WithContext(c.Request().Context()).Error(message, logger.String("path", c.Path()), logger.Error(err))
	return response.Error(c, http.StatusInternalServerError, message, nil)
}

// Decode reads a JSON body of at most maxBytes into dst.
func Decode(c echo.Context, dst any, maxBytes int64) error {
	if err := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, maxBytes)).Decode(dst); err != nil {
		return BadRequest("bad request body")
	}
	return nil
}

func PathID(c echo.Context, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		return id, BadRequest("%s is not a valid id", name)
	}
	return id, nil
}

// Paging reads page and page_size; values above the maximum are lowered to it.
func Paging(c echo.Context) (page, size int, err error) {
	if page, err = positiveParam(c, "page", 1, maxPage); err == nil {
		size, err = positiveParam(c, "page_size", defaultPageSize, maxPageSize)
	}
	return page, size, err
}

func positiveParam(c echo.Context, name string, def, hi int) (int, error) {
	v := c.QueryParam(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, BadRequest("%s must be a whole number from 1", name)
	}
	return min(n, hi), nil
}
