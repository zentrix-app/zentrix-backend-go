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

// ListKeys handles GET /api/v1/admin/partner/:tenantId/keys
func (h *Handler) ListKeys(c echo.Context) error {
	tenant, err := api.PathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	list, err := h.repo.ListKeys(c.Request().Context(), tenant)
	return h.respond(c, http.StatusOK, list, err)
}

// CreateKey handles POST /api/v1/admin/partner/:tenantId/keys; the secret is in this answer only.
func (h *Handler) CreateKey(c echo.Context) error {
	tenant, err := api.PathID(c, "tenantId")
	if err != nil {
		return h.fail(c, err)
	}
	var b struct {
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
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

// RevokeKey handles DELETE /api/v1/admin/partner/:tenantId/keys/:id
func (h *Handler) RevokeKey(c echo.Context) error {
	tenant, id, err := target(c)
	if err != nil {
		return h.fail(c, err)
	}
	key, err := h.repo.RevokeKey(c.Request().Context(), adminID(c), tenant, id)
	return h.respond(c, http.StatusOK, key, err)
}

// ListWebhooks handles GET /api/v1/admin/partner/:tenantId/webhooks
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

// CreateWebhook handles POST /api/v1/admin/partner/:tenantId/webhooks; the signing secret is in this answer only.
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

// UpdateWebhook handles PATCH /api/v1/admin/partner/:tenantId/webhooks/:id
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

// DeleteWebhook handles DELETE /api/v1/admin/partner/:tenantId/webhooks/:id
func (h *Handler) DeleteWebhook(c echo.Context) error {
	tenant, id, err := target(c)
	if err != nil {
		return h.fail(c, err)
	}
	return h.respond(c, http.StatusOK, nil, h.repo.DeleteEndpoint(c.Request().Context(), adminID(c), tenant, id))
}

// RotateWebhookSecret handles POST /api/v1/admin/partner/:tenantId/webhooks/:id/rotate-secret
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

// TestWebhook handles POST /api/v1/admin/partner/:tenantId/webhooks/:id/test: one attempt, answered with its result.
func (h *Handler) TestWebhook(c echo.Context) error {
	tenant, id, err := target(c)
	if err != nil {
		return h.fail(c, err)
	}
	d, err := h.hooks.SendTest(c.Request().Context(), adminID(c), tenant, id)
	return h.respond(c, http.StatusOK, d, err)
}

// ListDeliveries handles GET /api/v1/admin/partner/:tenantId/deliveries?endpoint_id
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

// RetryDelivery handles POST /api/v1/admin/partner/:tenantId/deliveries/:id/retry
func (h *Handler) RetryDelivery(c echo.Context) error {
	tenant, id, err := target(c)
	if err != nil {
		return h.fail(c, err)
	}
	d, err := h.repo.RetryDelivery(c.Request().Context(), adminID(c), tenant, id)
	return h.respond(c, http.StatusOK, d, err)
}
