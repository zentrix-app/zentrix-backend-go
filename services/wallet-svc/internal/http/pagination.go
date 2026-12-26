package http

import (
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
)

type parsedPagination struct {
	Page     int
	PageSize int
	Limit    int
	Offset   int
	HasPage  bool
}

// parsePaginationParams extracts page/page_size (preferred) or limit/offset from query params.
func parsePaginationParams(c echo.Context) parsedPagination {
	pStr := c.QueryParam("page")
	psStr := c.QueryParam("page_size")
	if pStr != "" || psStr != "" {
		page := 1
		if p, err := strconv.Atoi(pStr); err == nil && p > 0 {
			page = p
		}
		pageSize := 20
		if ps, err := strconv.Atoi(psStr); err == nil && ps > 0 {
			pageSize = ps
		}
		pageSize, _ = response.NormalizeLimitOffset(pageSize, 0, 20, 100)
		return parsedPagination{
			Page:     page,
			PageSize: pageSize,
			Limit:    pageSize,
			Offset:   (page - 1) * pageSize,
			HasPage:  true,
		}
	}

	limit := 20
	if lStr := c.QueryParam("limit"); lStr != "" {
		if l, err := strconv.Atoi(lStr); err == nil && l > 0 {
			limit = l
		}
	}
	offset := 0
	if oStr := c.QueryParam("offset"); oStr != "" {
		if o, err := strconv.Atoi(oStr); err == nil && o >= 0 {
			offset = o
		}
	}
	limit, offset = response.NormalizeLimitOffset(limit, offset, 20, 100)
	return parsedPagination{
		Page:     (offset / limit) + 1,
		PageSize: limit,
		Limit:    limit,
		Offset:   offset,
		HasPage:  false,
	}
}

func parseOptionalTimeParam(raw string, endOfDay bool) (*time.Time, bool) {
	if raw == "" {
		return nil, true
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		u := t.UTC()
		return &u, true
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		u := t.UTC()
		if endOfDay {
			u = u.Add(24 * time.Hour)
		}
		return &u, true
	}
	return nil, false
}

func parseOptionalUUIDParam(raw string) (*uuid.UUID, bool) {
	if raw == "" {
		return nil, true
	}
	id, err := uuid.Parse(raw)
	return &id, err == nil
}
