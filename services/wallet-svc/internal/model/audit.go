package model

import (
	"strconv"

	"github.com/gofiber/fiber/v2"
	_const "github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/const"
)

type ExportRequest struct {
	UserId    uint32 `json:"user_id"`
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
	Action    string `json:"action"`
	Service   string `json:"service"`
	Format    string `json:"format"`
}

// FilterParams holds audit log filter query params.
// Replace with protobuf type when common-svc is available.
type FilterParams struct {
	Page      int32  `json:"page"`
	PageSize  int32  `json:"page_size"`
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
	Action    string `json:"action"`
	Service   string `json:"service"`
}

func ParseFilterParams(ctx *fiber.Ctx) *FilterParams {
	page, _ := strconv.Atoi(ctx.Query("page", "1"))
	pageSize, _ := strconv.Atoi(ctx.Query("page_size", "20"))

	if page < 1 {
		page = _const.DefaultPage
	}
	if pageSize < 1 {
		pageSize = _const.DefaultPageSize
	} else if pageSize > _const.MaxPageSize {
		pageSize = _const.MaxPageSize
	}

	return &FilterParams{
		Page:      int32(page),
		PageSize:  int32(pageSize),
		StartDate: ctx.Query("start_date", _const.DefaultStartDate),
		EndDate:   ctx.Query("end_date", _const.DefaultEndDate),
		Action:    ctx.Query("action", _const.DefaultAction),
		Service:   ctx.Query("service", _const.DefaultService),
	}
}
