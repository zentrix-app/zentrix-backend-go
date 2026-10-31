// Package repository implements service.Store on the shared PostgreSQL database.
package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

type Store struct {
	db database.DBTX
}

func NewStore(db database.DBTX) *Store {
	return &Store{db: db}
}

func (s *Store) UpsertClient(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) error {
	var code *string
	if c.PartnerCode != "" {
		code = &c.PartnerCode
	}
	now := time.Now().UTC()

	const query = `
		INSERT INTO broker_clients (
			tenant_id, external_client_id, is_partner, partner_code, reported_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (tenant_id, external_client_id) DO UPDATE SET
			is_partner = CASE WHEN EXCLUDED.reported_at >= broker_clients.reported_at THEN EXCLUDED.is_partner ELSE broker_clients.is_partner END,
			partner_code = CASE WHEN EXCLUDED.reported_at >= broker_clients.reported_at THEN EXCLUDED.partner_code ELSE broker_clients.partner_code END,
			reported_at = GREATEST(EXCLUDED.reported_at, broker_clients.reported_at),
			updated_at = $7
	`
	_, err := s.db.Exec(ctx, query, tenantID, c.ClientID, c.IsPartner, code, reportedAt, now, now)
	return err
}

func (s *Store) FindAccount(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error) {
	const query = `
		SELECT id, tenant_id, tenant_user_id, external_client_id, account_number, platform, account_type, currency, status, created_at, updated_at
		FROM trading_accounts
		WHERE tenant_id = $1 AND account_number = $2
		LIMIT 1
	`
	var acc entity.TradingAccount
	err := s.db.QueryRow(ctx, query, tenantID, accountNumber).Scan(
		&acc.ID,
		&acc.TenantID,
		&acc.TenantUserID,
		&acc.ExternalClientID,
		&acc.AccountNumber,
		&acc.Platform,
		&acc.AccountType,
		&acc.Currency,
		&acc.Status,
		&acc.CreatedAt,
		&acc.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &acc, nil
}

func (s *Store) CreateAccountIfAbsent(ctx context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error) {
	if acc.ID == uuid.Nil {
		acc.ID = uuid.New()
	}
	now := time.Now().UTC()
	acc.CreatedAt, acc.UpdatedAt = now, now

	const query = `
		INSERT INTO trading_accounts (
			id, tenant_id, tenant_user_id, external_client_id, account_number, platform, account_type, currency, status, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (tenant_id, account_number) DO NOTHING
	`
	_, err := s.db.Exec(ctx, query,
		acc.ID,
		acc.TenantID,
		acc.TenantUserID,
		acc.ExternalClientID,
		acc.AccountNumber,
		acc.Platform,
		acc.AccountType,
		acc.Currency,
		acc.Status,
		acc.CreatedAt,
		acc.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	stored, err := s.FindAccount(ctx, acc.TenantID, acc.AccountNumber)
	if err != nil {
		return nil, err
	}
	if stored == nil {
		return nil, errors.New("trading account vanished after insert")
	}
	return stored, nil
}

func (s *Store) SaveAccount(ctx context.Context, acc *entity.TradingAccount) error {
	acc.UpdatedAt = time.Now().UTC()
	const query = `
		UPDATE trading_accounts SET
			tenant_user_id = $2,
			external_client_id = $3,
			platform = $4,
			status = $5,
			updated_at = $6
		WHERE id = $1
	`
	_, err := s.db.Exec(ctx, query,
		acc.ID,
		acc.TenantUserID,
		acc.ExternalClientID,
		acc.Platform,
		acc.Status,
		acc.UpdatedAt,
	)
	return err
}

func (s *Store) FindMembershipByClient(ctx context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error) {
	const query = `
		SELECT id FROM tenant_users
		WHERE tenant_id = $1 AND external_user_uuid = $2
		LIMIT 1
	`
	var id uuid.UUID
	err := s.db.QueryRow(ctx, query, tenantID, clientID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func (s *Store) RecordStatement(ctx context.Context, rec *entity.StatementRecord) error {
	if rec.ID == uuid.Nil {
		rec.ID = uuid.New()
	}
	if rec.ReceivedAt.IsZero() {
		rec.ReceivedAt = time.Now().UTC()
	}
	const query = `
		INSERT INTO broker_statements (
			id, tenant_id, statement_date, source, status,
			lines_total, lines_accepted, lines_rejected, error, received_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`
	_, err := s.db.Exec(ctx, query,
		rec.ID,
		rec.TenantID,
		rec.StatementDate,
		rec.Source,
		rec.Status,
		rec.LinesTotal,
		rec.LinesAccepted,
		rec.LinesRejected,
		rec.Error,
		rec.ReceivedAt,
	)
	return err
}

func (s *Store) ListPartners(ctx context.Context, tenantID uuid.UUID) ([]entity.PartnerView, error) {
	const query = `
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
	rows, err := s.db.Query(ctx, query, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []entity.PartnerView
	for rows.Next() {
		var p entity.PartnerView
		if err := rows.Scan(
			&p.ClientID,
			&p.PartnerCode,
			&p.ReportedAt,
			&p.TenantUserID,
			&p.UserID,
			&p.Role,
			&p.Linked,
		); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		out = []entity.PartnerView{}
	}
	return out, nil
}
