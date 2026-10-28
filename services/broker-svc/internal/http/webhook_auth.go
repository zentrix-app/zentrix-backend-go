package http

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts/brokerv1"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/config"
)

// The signature scheme is part of the contract (brokerv1.Sign / Verify).
const (
	HeaderWebhookTimestamp = brokerv1.HeaderTimestamp
	HeaderWebhookSignature = brokerv1.HeaderSignature
	localsWebhookTenant    = "webhook_tenant_id"
)

// SignWebhook computes the signature header value (used by tests).
var SignWebhook = brokerv1.Sign

// VerifyWebhookSignature authenticates /webhooks/:broker. A broker without a
// configured secret is rejected, so an unconfigured broker fails closed. On
// success the broker's tenant is stored for the handler.
func VerifyWebhookSignature(sources map[string]config.WebhookSource, now func() time.Time) fiber.Handler {
	return func(c *fiber.Ctx) error {
		src, ok := sources[strings.ToLower(c.Params("broker"))]
		if !ok {
			return response.Unauthorized(c, "unknown broker")
		}

		if err := brokerv1.Verify(src.Secret, c.Get(HeaderWebhookTimestamp), c.Get(HeaderWebhookSignature), c.Body(), now()); err != nil {
			return response.Unauthorized(c, err.Error())
		}

		c.Locals(localsWebhookTenant, src.TenantID)
		return c.Next()
	}
}

func webhookTenant(c *fiber.Ctx) (uuid.UUID, bool) {
	id, ok := c.Locals(localsWebhookTenant).(uuid.UUID)
	return id, ok && id != uuid.Nil
}
