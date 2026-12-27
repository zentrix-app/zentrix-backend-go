package http

import (
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

// IngestFailureHandler lets admins settle broker data that was refused; admin-svc serves the list.
type IngestFailureHandler struct {
	logger logger.Logger
	svc    *service.IngestFailureService
}

func NewIngestFailureHandler(log logger.Logger, svc *service.IngestFailureService) *IngestFailureHandler {
	return &IngestFailureHandler{logger: log, svc: svc}
}

// RetryIngestFailure godoc
// @Summary Retry Refused Broker Event (Admin)
// @Description Runs an event the commission engine refused again. Lines refused by broker-svc are retried there. No body, but Content-Type must be application/json.
// @Tags Ingest Failures
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Ingest failure UUID"
// @Success 200 {object} response.ResponseModel{data=entity.IngestFailure} "Accepted, the failure is RESOLVED"
// @Failure 400 {object} response.ResponseModel "Invalid id"
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "ingest_failure_not_found"
// @Failure 409 {object} response.ResponseModel "ingest_failure_not_open"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Failure 422 {object} response.ResponseModel "still_refused with the reason, or ingest_failure_source"
// @Router /ingest-failures/{id}/retry [post]
func (h *IngestFailureHandler) RetryIngestFailure(ctx echo.Context) error {
	id, adminID, handled, err := h.target(ctx)
	if handled {
		return err
	}
	failure, err := h.svc.Retry(ctx.Request().Context(), id, adminID)
	if err != nil {
		return adminActionError(ctx, err, "failed to retry the event")
	}
	if failure.Kind == string(contracts.RebateEventTrade) {
		applyRecalls(ctx, h.logger, h.svc, failure.TenantID, failure.Ref)
	}
	return response.Success(ctx, http.StatusOK, "event accepted", failure)
}

// IgnoreIngestFailure godoc
// @Summary Ignore Refused Broker Data (Admin)
// @Description Closes a failure of any source without processing it.
// @Tags Ingest Failures
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Ingest failure UUID"
// @Param request body dto.AdminReasonRequest true "Reason"
// @Success 200 {object} response.ResponseModel{data=entity.IngestFailure} "Failure ignored"
// @Failure 400 {object} response.ResponseModel "Bad request or invalid_reason"
// @Failure 403 {object} response.ResponseModel "Tenant outside the admin's scope"
// @Failure 404 {object} response.ResponseModel "ingest_failure_not_found"
// @Failure 409 {object} response.ResponseModel "ingest_failure_not_open"
// @Failure 415 {object} response.ResponseModel "Content-Type is not application/json"
// @Router /ingest-failures/{id}/ignore [post]
func (h *IngestFailureHandler) IgnoreIngestFailure(ctx echo.Context) error {
	id, adminID, handled, err := h.target(ctx)
	if handled {
		return err
	}
	var body dto.AdminReasonRequest
	if err := ctx.Bind(&body); err != nil {
		return response.BadRequest(ctx, "invalid request body")
	}
	failure, err := h.svc.Ignore(ctx.Request().Context(), id, body.Reason, adminID)
	if err != nil {
		return adminActionError(ctx, err, "failed to ignore the line")
	}
	return response.Success(ctx, http.StatusOK, "line ignored", failure)
}

// target also checks the tenant the failure belongs to.
func (h *IngestFailureHandler) target(ctx echo.Context) (id, adminID uuid.UUID, handled bool, err error) {
	id, adminID, handled, err = adminTarget(ctx)
	if handled {
		return id, adminID, true, err
	}
	failure, err := h.svc.Get(ctx.Request().Context(), id)
	if err != nil {
		return id, adminID, true, adminActionError(ctx, err, "failed to read the ingest failure")
	}
	handled, err = denyOutOfScope(ctx, failure.TenantID)
	return id, adminID, handled, err
}
