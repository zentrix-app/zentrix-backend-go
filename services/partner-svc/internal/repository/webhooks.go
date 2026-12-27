package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

// Endpoint statuses.
const (
	EndpointActive   = "ACTIVE"
	EndpointFailing  = "FAILING"
	EndpointDisabled = "DISABLED"

	// failingBelow is the 24h success rate under which an endpoint is shown as FAILING.
	failingBelow = 0.9
)

// Delivery statuses.
const (
	DeliveryPending   = "PENDING"
	DeliveryDelivered = "DELIVERED"
	DeliveryFailed    = "FAILED"
)

type Endpoint struct {
	ID     uuid.UUID `json:"id"`
	URL    string    `json:"url"`
	Events []string  `json:"events"`
	Status string    `json:"status"`
	// SuccessRate24h is 0..1 over the deliveries tried in the last 24 hours, nil when there were none.
	SuccessRate24h  *float64  `json:"success_rate_24h"`
	CreatedAt       time.Time `json:"created_at"`
	SecretRotatedAt time.Time `json:"secret_rotated_at"`
	enabled         bool
}

func (e *Endpoint) input() EndpointInput {
	return EndpointInput{URL: e.URL, Events: e.Events, Enabled: e.enabled}
}

// EndpointInput is the editable part of an endpoint.
type EndpointInput struct {
	URL     string
	Events  []string
	Enabled bool
}

func (in EndpointInput) auditValue() map[string]any {
	return map[string]any{"host": auditURL(in.URL), "events": in.Events, "enabled": in.Enabled}
}

const queryEndpoints = `
SELECT e.id, e.url, e.events, e.enabled, e.created_at, e.secret_rotated_at,
       (SELECT AVG((d.status = 'DELIVERED')::int)::float8 FROM partner_webhook_deliveries d
        WHERE d.endpoint_id = e.id AND d.created_at > NOW() - INTERVAL '24 hours' AND (d.status <> 'PENDING' OR d.error <> ''))
FROM partner_webhook_endpoints e WHERE e.tenant_id = $1 AND e.deleted_at IS NULL`

func scanEndpoint(row pgx.CollectableRow) (Endpoint, error) {
	var e Endpoint
	err := row.Scan(&e.ID, &e.URL, &e.Events, &e.enabled, &e.CreatedAt, &e.SecretRotatedAt, &e.SuccessRate24h)
	switch {
	case !e.enabled:
		e.Status = EndpointDisabled
	case e.SuccessRate24h != nil && *e.SuccessRate24h < failingBelow:
		e.Status = EndpointFailing
	default:
		e.Status = EndpointActive
	}
	return e, err
}

func (r *Repository) ListEndpoints(ctx context.Context, tenant uuid.UUID) ([]Endpoint, error) {
	return collect(ctx, r, queryEndpoints+" ORDER BY e.created_at DESC, e.id", []any{tenant}, scanEndpoint)
}

func (r *Repository) getEndpoint(ctx context.Context, tenant, id uuid.UUID) (*Endpoint, error) {
	return one(ctx, r, queryEndpoints+" AND e.id = $2", []any{tenant, id}, scanEndpoint)
}

// lockEndpoint serializes changes to one endpoint and hides other tenants' and deleted ones.
func (r *Repository) lockEndpoint(ctx context.Context, tenant, id uuid.UUID) (*Endpoint, error) {
	return one(ctx, r, queryEndpoints+" AND e.id = $2 FOR UPDATE OF e", []any{tenant, id}, scanEndpoint)
}

func secretAAD(endpoint uuid.UUID) []byte {
	return []byte("partner-webhook-secret:" + endpoint.String())
}

func (r *Repository) sealSecret(endpoint uuid.UUID, secret string) (string, error) {
	if r.cipher == nil {
		return "", errNoCipher
	}
	return r.cipher.EncryptWithAAD([]byte(secret), secretAAD(endpoint))
}

func (r *Repository) openSecret(endpoint uuid.UUID, enc string) (string, error) {
	if r.cipher == nil {
		return "", errNoCipher
	}
	secret, err := r.cipher.DecryptWithAAD(enc, secretAAD(endpoint))
	return string(secret), err
}

func (r *Repository) CreateEndpoint(ctx context.Context, admin, tenant uuid.UUID, in EndpointInput, secret string) (*Endpoint, error) {
	id := uuid.New()
	enc, err := r.sealSecret(id, secret)
	if err != nil {
		return nil, err
	}
	var out *Endpoint
	err = r.inTx(ctx, func(ctx context.Context) error {
		if err := r.requireTenant(ctx, tenant); err != nil {
			return err
		}
		if _, err := r.q(ctx).Exec(ctx, `INSERT INTO partner_webhook_endpoints (id, tenant_id, url, events, enabled, secret_enc, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, tenant, in.URL, in.Events, in.Enabled, enc, admin); err != nil {
			return err
		}
		if out, err = r.getEndpoint(ctx, tenant, id); err != nil {
			return err
		}
		return r.audit(ctx, admin, tenant, "partner.webhook.create", "PARTNER_WEBHOOK", id, nil, in.auditValue())
	})
	return out, err
}

// UpdateEndpoint applies patch to a live endpoint. Deliveries waiting on a disabled endpoint go out once it is enabled again.
func (r *Repository) UpdateEndpoint(ctx context.Context, admin, tenant, id uuid.UUID, patch func(*EndpointInput)) (*Endpoint, error) {
	var out *Endpoint
	err := r.inTx(ctx, func(ctx context.Context) error {
		cur, err := r.lockEndpoint(ctx, tenant, id)
		if err != nil {
			return err
		}
		before := cur.input()
		next := before
		patch(&next)
		if _, err := r.q(ctx).Exec(ctx, `UPDATE partner_webhook_endpoints SET url = $2, events = $3, enabled = $4, updated_at = NOW() WHERE id = $1`,
			id, next.URL, next.Events, next.Enabled); err != nil {
			return err
		}
		if out, err = r.getEndpoint(ctx, tenant, id); err != nil {
			return err
		}
		return r.audit(ctx, admin, tenant, "partner.webhook.update", "PARTNER_WEBHOOK", id, before.auditValue(), next.auditValue())
	})
	return out, err
}

// DeleteEndpoint hides the endpoint and gives up on what it had not received yet.
func (r *Repository) DeleteEndpoint(ctx context.Context, admin, tenant, id uuid.UUID) error {
	return r.inTx(ctx, func(ctx context.Context) error {
		cur, err := r.lockEndpoint(ctx, tenant, id)
		if err != nil {
			return err
		}
		if _, err := r.q(ctx).Exec(ctx, `UPDATE partner_webhook_endpoints SET deleted_at = NOW(), enabled = FALSE, updated_at = NOW() WHERE id = $1`, id); err != nil {
			return err
		}
		if _, err := r.q(ctx).Exec(ctx, `UPDATE partner_webhook_deliveries SET status = 'FAILED', error = 'Webhook đã bị xóa' WHERE endpoint_id = $1 AND status = 'PENDING'`, id); err != nil {
			return err
		}
		return r.audit(ctx, admin, tenant, "partner.webhook.delete", "PARTNER_WEBHOOK", id, cur.input().auditValue(), nil)
	})
}

// RotateSecret replaces the signing secret at once; every later attempt is signed with the new one.
func (r *Repository) RotateSecret(ctx context.Context, admin, tenant, id uuid.UUID, secret string) error {
	enc, err := r.sealSecret(id, secret)
	if err != nil {
		return err
	}
	return r.inTx(ctx, func(ctx context.Context) error {
		if _, err := r.lockEndpoint(ctx, tenant, id); err != nil {
			return err
		}
		if _, err := r.q(ctx).Exec(ctx, `UPDATE partner_webhook_endpoints SET secret_enc = $2, secret_rotated_at = NOW(), updated_at = NOW() WHERE id = $1`, id, enc); err != nil {
			return err
		}
		return r.audit(ctx, admin, tenant, "partner.webhook.rotate_secret", "PARTNER_WEBHOOK", id, nil, nil)
	})
}

type Delivery struct {
	ID          uuid.UUID  `json:"id"`
	EndpointID  uuid.UUID  `json:"endpoint_id"`
	Event       string     `json:"event"`
	Status      string     `json:"status"`
	HTTPStatus  *int       `json:"http_status"`
	LatencyMS   *int       `json:"latency_ms"`
	Attempts    int        `json:"attempts"`
	Error       string     `json:"error"`
	CreatedAt   time.Time  `json:"created_at"`
	DeliveredAt *time.Time `json:"delivered_at"`
}

const (
	tenantDeliveries = ` FROM partner_webhook_deliveries d JOIN partner_webhook_endpoints e ON e.id = d.endpoint_id
WHERE e.tenant_id = $1 AND e.deleted_at IS NULL`
	queryDeliveries = `
SELECT d.id, d.endpoint_id, d.event_type, d.status, d.http_status, d.latency_ms, d.attempts, d.error, d.created_at, d.delivered_at` + tenantDeliveries
)

func scanDelivery(row pgx.CollectableRow) (Delivery, error) {
	var d Delivery
	err := row.Scan(&d.ID, &d.EndpointID, &d.Event, &d.Status, &d.HTTPStatus, &d.LatencyMS, &d.Attempts, &d.Error, &d.CreatedAt, &d.DeliveredAt)
	return d, err
}

func (r *Repository) ListDeliveries(ctx context.Context, tenant uuid.UUID, endpoint *uuid.UUID, limit, offset int) ([]Delivery, int64, error) {
	const byEndpoint = ` AND ($2::uuid IS NULL OR d.endpoint_id = $2)`
	list, err := collect(ctx, r, queryDeliveries+byEndpoint+` ORDER BY d.created_at DESC, d.id LIMIT $3 OFFSET $4`,
		[]any{tenant, endpoint, limit, offset}, scanDelivery)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	err = r.db.QueryRow(ctx, `SELECT COUNT(*)`+tenantDeliveries+byEndpoint, tenant, endpoint).Scan(&total)
	return list, total, err
}

func (r *Repository) GetDelivery(ctx context.Context, tenant, id uuid.UUID) (*Delivery, error) {
	return one(ctx, r, queryDeliveries+" AND d.id = $2", []any{tenant, id}, scanDelivery)
}

// RetryDelivery makes a failed or waiting delivery due now. One being sent is refused, or two workers could hold it at once:
// Claim clears error, so a tried PENDING row without an error is in a worker's hands.
func (r *Repository) RetryDelivery(ctx context.Context, admin, tenant, id uuid.UUID) (*Delivery, error) {
	var out *Delivery
	err := r.inTx(ctx, func(ctx context.Context) error {
		cur, err := one(ctx, r, queryDeliveries+" AND d.id = $2 FOR UPDATE OF d", []any{tenant, id}, scanDelivery)
		if err != nil {
			return err
		}
		ep, err := r.getEndpoint(ctx, tenant, cur.EndpointID)
		if err != nil {
			return err
		}
		switch {
		case cur.Status == DeliveryDelivered:
			return errDelivered
		case cur.Status == DeliveryPending && cur.Error == "":
			return errSending
		case !ep.enabled:
			return errDisabled
		}
		if _, err := r.q(ctx).Exec(ctx, `UPDATE partner_webhook_deliveries SET next_attempt_at = NOW(),
			attempts = CASE WHEN status = 'FAILED' THEN 0 ELSE attempts END, status = 'PENDING' WHERE id = $1`, id); err != nil {
			return err
		}
		if out, err = r.GetDelivery(ctx, tenant, id); err != nil {
			return err
		}
		return r.audit(ctx, admin, tenant, "partner.delivery.retry", "PARTNER_DELIVERY", id, nil, map[string]any{"event": cur.Event})
	})
	return out, err
}

// Enqueue creates one delivery per subscribed endpoint of the event's tenant; a repeated event id adds nothing.
func (r *Repository) Enqueue(ctx context.Context, ev contracts.PartnerEvent, payload []byte) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO partner_webhook_deliveries (endpoint_id, event_id, event_type, payload, request_id)
		SELECT e.id, $2, $3::varchar, $4::jsonb, NULLIF($5, '') FROM partner_webhook_endpoints e
		WHERE e.tenant_id = $1 AND e.enabled AND e.deleted_at IS NULL AND $3::text = ANY(e.events)
		ON CONFLICT (endpoint_id, event_id) DO NOTHING`, ev.TenantID, ev.ID, string(ev.Type), string(payload), logger.RequestIDFromContext(ctx))
	if err != nil {
		return fmt.Errorf("create webhook deliveries: %w", err)
	}
	return nil
}

// DeleteOldDeliveries removes up to limit deliveries created and last tried before the given time. A waiting one is kept
// unless its endpoint is deleted, because then nobody sends it any more.
func (r *Repository) DeleteOldDeliveries(ctx context.Context, before time.Time, limit int) (int64, error) {
	// Per endpoint, so ix_partner_webhook_deliveries_endpoint finds the rows. The outer status check sees a retry made meanwhile.
	tag, err := r.db.Exec(ctx, `
		DELETE FROM partner_webhook_deliveries d USING partner_webhook_endpoints e
		WHERE e.id = d.endpoint_id AND (d.status <> 'PENDING' OR e.deleted_at IS NOT NULL) AND d.id = ANY(ARRAY(
			SELECT o.id FROM partner_webhook_endpoints p CROSS JOIN LATERAL (
				SELECT id FROM partner_webhook_deliveries
				WHERE endpoint_id = p.id AND created_at < $1 AND next_attempt_at < $1 AND (status <> 'PENDING' OR p.deleted_at IS NOT NULL)
				ORDER BY created_at LIMIT $2) o
			LIMIT $2))`, before, limit)
	if err != nil {
		return 0, fmt.Errorf("delete old webhook deliveries: %w", err)
	}
	return tag.RowsAffected(), nil
}

// Job is a claimed delivery. Attempt also fences the result: only the latest claim may record one.
type Job struct {
	ID         uuid.UUID
	EndpointID uuid.UUID
	EventID    uuid.UUID
	Attempt    int
	Payload    []byte
	URL        string
	// RequestID is the request that caused the event; empty when none did.
	RequestID string
	secretEnc string
}

// Secret decrypts the endpoint's signing secret.
func (r *Repository) Secret(j *Job) (string, error) { return r.openSecret(j.EndpointID, j.secretEnc) }

const jobColumns = `d.id, d.endpoint_id, d.event_id, d.attempts, d.payload::text, e.url, e.secret_enc, COALESCE(d.request_id, '')`

func scanJob(row pgx.CollectableRow) (Job, error) {
	var j Job
	var payload string
	err := row.Scan(&j.ID, &j.EndpointID, &j.EventID, &j.Attempt, &payload, &j.URL, &j.secretEnc, &j.RequestID)
	j.Payload = []byte(payload)
	return j, err
}

// Claim takes the oldest due delivery outside the skipped endpoints, or returns nil. Moving next_attempt_at past the lease
// hides it from other workers while it is sent, and brings it back if this process dies.
func (r *Repository) Claim(ctx context.Context, lease time.Duration, skip []uuid.UUID) (*Job, error) {
	list, err := collect(ctx, r, `
		WITH due AS (
			SELECT d.id FROM partner_webhook_deliveries d
			JOIN partner_webhook_endpoints e ON e.id = d.endpoint_id
			JOIN tenants t ON t.id = e.tenant_id
			WHERE d.status = 'PENDING' AND d.next_attempt_at <= NOW() AND e.enabled AND e.deleted_at IS NULL AND t.status = 'ACTIVE'
			  AND d.endpoint_id <> ALL(COALESCE($2::uuid[], '{}'))
			ORDER BY d.next_attempt_at, d.id LIMIT 1
			FOR UPDATE OF d SKIP LOCKED
		)
		UPDATE partner_webhook_deliveries d
		SET attempts = d.attempts + 1, next_attempt_at = NOW() + make_interval(secs => $1), error = '', http_status = NULL, latency_ms = NULL
		FROM due, partner_webhook_endpoints e
		WHERE d.id = due.id AND e.id = d.endpoint_id
		RETURNING `+jobColumns, []any{lease.Seconds(), skip}, scanJob)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// CreateTest stores an already claimed delivery for one endpoint, enabled or not.
func (r *Repository) CreateTest(ctx context.Context, admin, tenant, endpoint uuid.UUID, ev contracts.PartnerEvent, payload []byte, lease time.Duration) (*Job, error) {
	var out *Job
	err := r.inTx(ctx, func(ctx context.Context) error {
		if _, err := r.lockEndpoint(ctx, tenant, endpoint); err != nil {
			return err
		}
		id := uuid.New()
		if _, err := r.q(ctx).Exec(ctx, `INSERT INTO partner_webhook_deliveries (id, endpoint_id, event_id, event_type, payload, attempts, next_attempt_at, request_id)
			VALUES ($1, $2, $3, $4, $5::jsonb, 1, NOW() + make_interval(secs => $6), NULLIF($7, ''))`,
			id, endpoint, ev.ID, string(ev.Type), string(payload), lease.Seconds(), logger.RequestIDFromContext(ctx)); err != nil {
			return err
		}
		var err error
		if out, err = one(ctx, r, `SELECT `+jobColumns+` FROM partner_webhook_deliveries d JOIN partner_webhook_endpoints e ON e.id = d.endpoint_id
			WHERE d.id = $1`, []any{id}, scanJob); err != nil {
			return err
		}
		return r.audit(ctx, admin, tenant, "partner.webhook.test", "PARTNER_WEBHOOK", endpoint, nil, nil)
	})
	return out, err
}

// Result is the outcome of one attempt. RetryIn is set only for PENDING.
type Result struct {
	Status     string
	HTTPStatus *int
	LatencyMS  *int
	Error      string
	RetryIn    time.Duration
}

// Finish records the attempt unless the delivery was claimed again or closed meanwhile.
func (r *Repository) Finish(ctx context.Context, j *Job, res Result) error {
	_, err := r.db.Exec(ctx, `
		UPDATE partner_webhook_deliveries
		SET status = $3::varchar, http_status = $4, latency_ms = $5, error = $6, next_attempt_at = NOW() + make_interval(secs => $7),
		    delivered_at = CASE WHEN $3::varchar = 'DELIVERED' THEN NOW() END
		WHERE id = $1 AND attempts = $2 AND status = 'PENDING'`,
		j.ID, j.Attempt, res.Status, res.HTTPStatus, res.LatencyMS, res.Error, res.RetryIn.Seconds())
	if err != nil {
		return fmt.Errorf("record webhook delivery: %w", err)
	}
	return nil
}
