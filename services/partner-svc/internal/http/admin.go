package http

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/api"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/partner-svc/internal/repository"
)

const (
	secretBytes         = 32
	signingSecretPrefix = "whsec_"
)

func randomSecret(prefix string) (string, error) {
	b := make([]byte, secretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

// ListKeys godoc
// @Summary List a tenant's API keys (SUPER_ADMIN)
// @Description Live keys first, then revoked ones, newest first. Only the first characters of each key are shown. An unknown tenant gives an empty list.
// @Tags API Keys
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Success 200 {object} response.ResponseModel{data=[]repository.APIKey}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Router /admin/partner/{tenantId}/keys [get]
func (h *Handler) ListKeys(c echo.Context) error {
	tenant, err := api.PathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	list, err := h.repo.ListKeys(c.Request().Context(), tenant)
	return h.respond(c, http.StatusOK, list, err)
}

type createKeyBody struct {
	Name   string   `json:"name"`
	Scopes []string `json:"scopes"`
}

// CreateKey godoc
// @Summary Create an API key (SUPER_ADMIN)
// @Description The secret is in this answer only. The name has 1 to 80 characters. Scopes: trades:read, members:read, commissions:read, withdrawals:read; at least one.
// @Tags API Keys
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param request body createKeyBody true "Name and scopes"
// @Success 201 {object} response.ResponseModel{data=object{key=repository.APIKey,secret=string}}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel "Unknown tenant"
// @Failure 422 {object} response.ResponseModel "invalid_input"
// @Router /admin/partner/{tenantId}/keys [post]
func (h *Handler) CreateKey(c echo.Context) error {
	tenant, err := api.PathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	var b createKeyBody
	if err := api.Decode(c, &b, maxBodyBytes); err != nil {
		return h.fail(c, err)
	}
	in := repository.KeyInput{Name: strings.TrimSpace(b.Name)}
	if in.Name == "" || utf8.RuneCountInString(in.Name) > maxKeyName {
		return h.fail(c, invalid("name must have 1 to %d characters", maxKeyName))
	}
	if in.Scopes, err = subset("scopes", b.Scopes, scopes); err != nil {
		return h.fail(c, err)
	}
	secret, err := randomSecret(keyPrefix)
	if err != nil {
		return h.fail(c, err)
	}
	in.Prefix, in.Hash = secret[:shownKeyChars], hashKey(secret)
	key, err := h.repo.CreateKey(c.Request().Context(), adminID(c), tenant, in)
	return h.respond(c, http.StatusCreated, map[string]any{"key": key, "secret": secret}, err)
}

// RevokeKey godoc
// @Summary Revoke an API key (SUPER_ADMIN)
// @Description The key stops working at once and stays in the list as REVOKED.
// @Tags API Keys
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param id path string true "Key UUID"
// @Success 200 {object} response.ResponseModel{data=repository.APIKey}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 409 {object} response.ResponseModel "key_already_revoked"
// @Router /admin/partner/{tenantId}/keys/{id} [delete]
func (h *Handler) RevokeKey(c echo.Context) error {
	tenant, id, err := target(c)
	if err != nil {
		return h.fail(c, err)
	}
	key, err := h.repo.RevokeKey(c.Request().Context(), adminID(c), tenant, id)
	return h.respond(c, http.StatusOK, key, err)
}

// ListWebhooks godoc
// @Summary List a tenant's webhooks (SUPER_ADMIN)
// @Description Newest first. Status is ACTIVE, DISABLED, or FAILING when under 90% of the last 24 hours' tried deliveries succeeded. An unknown tenant gives an empty list.
// @Tags Webhooks
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Success 200 {object} response.ResponseModel{data=[]repository.Endpoint}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Router /admin/partner/{tenantId}/webhooks [get]
func (h *Handler) ListWebhooks(c echo.Context) error {
	tenant, err := api.PathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	list, err := h.repo.ListEndpoints(c.Request().Context(), tenant)
	return h.respond(c, http.StatusOK, list, err)
}

// webhookBody is a create or patch body; an absent field keeps its current value.
type webhookBody struct {
	URL     *string   `json:"url"`
	Events  *[]string `json:"events"`
	Enabled *bool     `json:"enabled"`
}

// validate checks the fields that are present and returns the change.
func (h *Handler) validate(c echo.Context, b webhookBody) (func(*repository.EndpointInput), error) {
	var url string
	var evs []string
	var err error
	if b.URL != nil {
		if url, err = h.checkURL(c, *b.URL); err != nil {
			return nil, err
		}
	}
	if b.Events != nil {
		if evs, err = subset("events", *b.Events, events); err != nil {
			return nil, err
		}
	}
	return func(in *repository.EndpointInput) {
		if b.URL != nil {
			in.URL = url
		}
		if b.Events != nil {
			in.Events = evs
		}
		if b.Enabled != nil {
			in.Enabled = *b.Enabled
		}
	}, nil
}

// CreateWebhook godoc
// @Summary Create a webhook (SUPER_ADMIN)
// @Description The signing secret is in this answer only. url and events are required; enabled defaults to true. The URL must be public https, at most 500 characters.
// @Description Events: trade.created, commission.settled, withdrawal.confirmed, member.linked, statement.processed.
// @Description Each delivery carries X-Zentrix-Timestamp, X-Zentrix-Event-Id and X-Zentrix-Signature: sha256=hex(HMAC-SHA256(secret, timestamp + "." + body)).
// @Tags Webhooks
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param request body webhookBody true "Webhook"
// @Success 201 {object} response.ResponseModel{data=object{endpoint=repository.Endpoint,signing_secret=string}}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel "Unknown tenant"
// @Failure 422 {object} response.ResponseModel "invalid_input"
// @Failure 503 {object} response.ResponseModel "encryption_not_configured"
// @Router /admin/partner/{tenantId}/webhooks [post]
func (h *Handler) CreateWebhook(c echo.Context) error {
	tenant, err := api.PathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	var b webhookBody
	if err := api.Decode(c, &b, maxBodyBytes); err != nil {
		return h.fail(c, err)
	}
	if b.URL == nil || b.Events == nil {
		return h.fail(c, invalid("url and events are required"))
	}
	apply, err := h.validate(c, b)
	if err != nil {
		return h.fail(c, err)
	}
	in := repository.EndpointInput{Enabled: true}
	apply(&in)
	secret, err := randomSecret(signingSecretPrefix)
	if err != nil {
		return h.fail(c, err)
	}
	e, err := h.repo.CreateEndpoint(c.Request().Context(), adminID(c), tenant, in, secret)
	return h.respond(c, http.StatusCreated, map[string]any{"endpoint": e, "signing_secret": secret}, err)
}

// UpdateWebhook godoc
// @Summary Update, enable or disable a webhook (SUPER_ADMIN)
// @Description An absent field keeps its current value. Deliveries waiting on a disabled webhook go out once it is enabled again.
// @Tags Webhooks
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param id path string true "Webhook UUID"
// @Param request body webhookBody true "Changes"
// @Success 200 {object} response.ResponseModel{data=repository.Endpoint}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 422 {object} response.ResponseModel "invalid_input"
// @Router /admin/partner/{tenantId}/webhooks/{id} [patch]
func (h *Handler) UpdateWebhook(c echo.Context) error {
	tenant, id, err := target(c)
	if err != nil {
		return h.fail(c, err)
	}
	var b webhookBody
	if err := api.Decode(c, &b, maxBodyBytes); err != nil {
		return h.fail(c, err)
	}
	apply, err := h.validate(c, b)
	if err != nil {
		return h.fail(c, err)
	}
	e, err := h.repo.UpdateEndpoint(c.Request().Context(), adminID(c), tenant, id, apply)
	return h.respond(c, http.StatusOK, e, err)
}

// DeleteWebhook godoc
// @Summary Delete a webhook (SUPER_ADMIN)
// @Description Deliveries still waiting become FAILED. The webhook's delivery history is no longer listed.
// @Tags Webhooks
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param id path string true "Webhook UUID"
// @Success 200 {object} response.ResponseModel
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Router /admin/partner/{tenantId}/webhooks/{id} [delete]
func (h *Handler) DeleteWebhook(c echo.Context) error {
	tenant, id, err := target(c)
	if err != nil {
		return h.fail(c, err)
	}
	return h.respond(c, http.StatusOK, nil, h.repo.DeleteEndpoint(c.Request().Context(), adminID(c), tenant, id))
}

// RotateWebhookSecret godoc
// @Summary Replace a webhook's signing secret (SUPER_ADMIN)
// @Description The new secret is in this answer only. Every later attempt is signed with it.
// @Tags Webhooks
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param id path string true "Webhook UUID"
// @Success 200 {object} response.ResponseModel{data=object{signing_secret=string}}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 503 {object} response.ResponseModel "encryption_not_configured"
// @Router /admin/partner/{tenantId}/webhooks/{id}/rotate-secret [post]
func (h *Handler) RotateWebhookSecret(c echo.Context) error {
	tenant, id, err := target(c)
	if err != nil {
		return h.fail(c, err)
	}
	secret, err := randomSecret(signingSecretPrefix)
	if err != nil {
		return h.fail(c, err)
	}
	err = h.repo.RotateSecret(c.Request().Context(), adminID(c), tenant, id, secret)
	return h.respond(c, http.StatusOK, map[string]any{"signing_secret": secret}, err)
}

// TestWebhook godoc
// @Summary Send a test event to a webhook (SUPER_ADMIN)
// @Description Makes one attempt with a webhook.test event, enabled or not, and answers with its result. A refused or failed delivery is still a 200, with status FAILED.
// @Tags Webhooks
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param id path string true "Webhook UUID"
// @Success 200 {object} response.ResponseModel{data=repository.Delivery}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Router /admin/partner/{tenantId}/webhooks/{id}/test [post]
func (h *Handler) TestWebhook(c echo.Context) error {
	tenant, id, err := target(c)
	if err != nil {
		return h.fail(c, err)
	}
	d, err := h.hooks.SendTest(c.Request().Context(), adminID(c), tenant, id)
	return h.respond(c, http.StatusOK, d, err)
}

// ListDeliveries godoc
// @Summary List webhook deliveries (SUPER_ADMIN)
// @Description Newest first. Status is PENDING, DELIVERED or FAILED. Deliveries of deleted webhooks are left out.
// @Tags Webhooks
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param endpoint_id query string false "Only this webhook UUID"
// @Param page query int false "Page (default 1)"
// @Param page_size query int false "Page size (default 50, max 200)"
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Delivery}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Router /admin/partner/{tenantId}/deliveries [get]
func (h *Handler) ListDeliveries(c echo.Context) error {
	tenant, err := api.PathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	var endpoint *uuid.UUID
	if v := c.QueryParam("endpoint_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return h.fail(c, api.BadRequest("endpoint_id is not a valid id"))
		}
		endpoint = &id
	}
	page, size, err := api.Paging(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.ListDeliveries(c.Request().Context(), tenant, endpoint, size, (page-1)*size)
	if err != nil {
		return h.fail(c, err)
	}
	return response.SuccessPagination(c, http.StatusOK, "ok", response.NewPagination(page, size, total), list)
}

// RetryDelivery godoc
// @Summary Send a delivery again (SUPER_ADMIN)
// @Description Makes a FAILED or waiting delivery due now and answers before it is sent. A FAILED one gets a fresh set of attempts.
// @Tags Webhooks
// @Produce json
// @Security BearerAuth
// @Param tenantId path string true "Tenant UUID"
// @Param id path string true "Delivery UUID"
// @Success 200 {object} response.ResponseModel{data=repository.Delivery}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 409 {object} response.ResponseModel "delivery_already_delivered, delivery_in_progress or webhook_disabled"
// @Router /admin/partner/{tenantId}/deliveries/{id}/retry [post]
func (h *Handler) RetryDelivery(c echo.Context) error {
	tenant, id, err := target(c)
	if err != nil {
		return h.fail(c, err)
	}
	d, err := h.repo.RetryDelivery(c.Request().Context(), adminID(c), tenant, id)
	return h.respond(c, http.StatusOK, d, err)
}
