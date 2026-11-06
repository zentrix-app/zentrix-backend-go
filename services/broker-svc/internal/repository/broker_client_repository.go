package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

// SQL query constants for broker clients.
const (
	queryBrokerClientUpsert = `
		INSERT INTO broker_clients (
			tenant_id, external_client_id, is_partner, partner_code, reported_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (tenant_id, external_client_id) DO UPDATE SET
			is_partner = CASE WHEN EXCLUDED.reported_at >= broker_clients.reported_at THEN EXCLUDED.is_partner ELSE broker_clients.is_partner END,
			partner_code = CASE WHEN EXCLUDED.reported_at >= broker_clients.reported_at THEN EXCLUDED.partner_code ELSE broker_clients.partner_code END,
			reported_at = GREATEST(EXCLUDED.reported_at, broker_clients.reported_at),
			updated_at = $7
	`

	queryBrokerClientFindByClientID = `
		SELECT tenant_id, external_client_id, is_partner, partner_code, reported_at, created_at, updated_at
		FROM broker_clients
		WHERE tenant_id = $1 AND external_client_id = $2
		LIMIT 1
	`

	queryBrokerClientFindByClientIDForUpdate = `
		SELECT tenant_id, external_client_id, is_partner, partner_code, reported_at, created_at, updated_at
		FROM broker_clients
		WHERE tenant_id = $1 AND external_client_id = $2
		FOR UPDATE
		LIMIT 1
	`

	queryBrokerClientListPartners = `
		SELECT bc.external_client_id AS client_id,
		       bc.partner_code,
		       bc.reported_at,
		       tu.id AS tenant_user_id,
		       tu.user_id,
		       tu.role,
		       (tu.linked_at IS NOT NULL OR tu.parent_tenant_user_id IS NOT NULL) AS linked
		FROM broker_clients bc
		LEFT JOIN tenant_users tu ON tu.tenant_id = bc.tenant_id AND tu.external_user_uuid = bc.external_client_id
		WHERE bc.tenant_id = $1 AND bc.is_partner = true
		ORDER BY bc.reported_at DESC
	`
)

// BrokerClientRepository manages broker-reported client metadata and partner listings.
type BrokerClientRepository interface {
	UpsertClient(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) error
	FindByClientID(ctx context.Context, tenantID uuid.UUID, clientID string) (*entity.BrokerClient, error)
	FindByClientIDForUpdate(ctx context.Context, tenantID uuid.UUID, clientID string) (*entity.BrokerClient, error)
	ListPartners(ctx context.Context, tenantID uuid.UUID) ([]entity.PartnerView, error)
}

type brokerClientRepository struct {
	db database.DBTX
}

// NewBrokerClientRepository creates a new BrokerClientRepository instance.
func NewBrokerClientRepository(db database.DBTX) BrokerClientRepository {
	return &brokerClientRepository{db: db}
}

func (r *brokerClientRepository) UpsertClient(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var code *string
	if c.PartnerCode != "" {
		code = &c.PartnerCode
	}
	now := time.Now().UTC()

	_, err := executor.Exec(ctx, queryBrokerClientUpsert,
		tenantID,
		c.ClientID,
		c.IsPartner,
		code,
		reportedAt,
		now,
		now,
	)
	return err
}

func (r *brokerClientRepository) FindByClientID(ctx context.Context, tenantID uuid.UUID, clientID string) (*entity.BrokerClient, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanBrokerClient(executor.QueryRow(ctx, queryBrokerClientFindByClientID, tenantID, clientID))
}

func (r *brokerClientRepository) FindByClientIDForUpdate(ctx context.Context, tenantID uuid.UUID, clientID string) (*entity.BrokerClient, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	return scanBrokerClient(executor.QueryRow(ctx, queryBrokerClientFindByClientIDForUpdate, tenantID, clientID))
}

func (r *brokerClientRepository) ListPartners(ctx context.Context, tenantID uuid.UUID) ([]entity.PartnerView, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryBrokerClientListPartners, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []entity.PartnerView
	for rows.Next() {
		p, err := scanPartnerView(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		out = []entity.PartnerView{}
	}
	return out, nil
}
