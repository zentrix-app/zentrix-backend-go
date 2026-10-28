// Package repository implements service.Store on the shared PostgreSQL database.
package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/domain"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Store struct {
	db *gorm.DB
}

func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

func (s *Store) UpsertClient(ctx context.Context, tenantID uuid.UUID, c domain.ClientUpsert, reportedAt time.Time) error {
	var code *string
	if c.PartnerCode != "" {
		code = &c.PartnerCode
	}
	now := time.Now().UTC()
	row := domain.BrokerClient{
		TenantID: tenantID, ExternalClientID: c.ClientID, IsPartner: c.IsPartner,
		PartnerCode: code, ReportedAt: reportedAt, CreatedAt: now, UpdatedAt: now,
	}
	// An older report (e.g. a late statement) must not overwrite a newer one.
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}, {Name: "external_client_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"is_partner":   gorm.Expr("CASE WHEN excluded.reported_at >= broker_clients.reported_at THEN excluded.is_partner ELSE broker_clients.is_partner END"),
			"partner_code": gorm.Expr("CASE WHEN excluded.reported_at >= broker_clients.reported_at THEN excluded.partner_code ELSE broker_clients.partner_code END"),
			"reported_at":  gorm.Expr("GREATEST(excluded.reported_at, broker_clients.reported_at)"),
			"updated_at":   now,
		}),
	}).Create(&row).Error
}

func (s *Store) FindAccount(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*domain.TradingAccount, error) {
	var acc domain.TradingAccount
	err := s.db.WithContext(ctx).Where("tenant_id = ? AND account_number = ?", tenantID, accountNumber).First(&acc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &acc, nil
}

func (s *Store) CreateAccountIfAbsent(ctx context.Context, acc *domain.TradingAccount) (*domain.TradingAccount, error) {
	now := time.Now().UTC()
	acc.CreatedAt, acc.UpdatedAt = now, now
	err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "account_number"}},
		DoNothing: true,
	}).Create(acc).Error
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

func (s *Store) SaveAccount(ctx context.Context, acc *domain.TradingAccount) error {
	acc.UpdatedAt = time.Now().UTC()
	return s.db.WithContext(ctx).Model(&domain.TradingAccount{}).Where("id = ?", acc.ID).Updates(map[string]any{
		"tenant_user_id":     acc.TenantUserID,
		"external_client_id": acc.ExternalClientID,
		"platform":           acc.Platform,
		"status":             acc.Status,
		"updated_at":         acc.UpdatedAt,
	}).Error
}

func (s *Store) FindMembershipByClient(ctx context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error) {
	var ids []uuid.UUID
	err := s.db.WithContext(ctx).Table("tenant_users").
		Where("tenant_id = ? AND external_user_uuid = ?", tenantID, clientID).
		Limit(1).Pluck("id", &ids).Error
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	return &ids[0], nil
}

func (s *Store) RecordStatement(ctx context.Context, rec *domain.StatementRecord) error {
	return s.db.WithContext(ctx).Create(rec).Error
}

func (s *Store) ListPartners(ctx context.Context, tenantID uuid.UUID) ([]domain.PartnerView, error) {
	var rows []struct {
		ClientID     string
		PartnerCode  *string
		ReportedAt   time.Time
		TenantUserID *uuid.UUID
		UserID       *uint64
		Role         *string
		LinkedAt     *time.Time
		ParentID     *uuid.UUID
	}
	err := s.db.WithContext(ctx).Table("broker_clients bc").
		Select(`bc.external_client_id AS client_id, bc.partner_code, bc.reported_at,
			tu.id AS tenant_user_id, tu.user_id, tu.role, tu.linked_at, tu.parent_tenant_user_id AS parent_id`).
		Joins("LEFT JOIN tenant_users tu ON tu.tenant_id = bc.tenant_id AND tu.external_user_uuid = bc.external_client_id").
		Where("bc.tenant_id = ? AND bc.is_partner", tenantID).
		Order("bc.reported_at DESC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]domain.PartnerView, 0, len(rows))
	for _, r := range rows {
		out = append(out, domain.PartnerView{
			ClientID: r.ClientID, PartnerCode: r.PartnerCode, ReportedAt: r.ReportedAt,
			TenantUserID: r.TenantUserID, UserID: r.UserID, Role: r.Role,
			Linked: r.LinkedAt != nil || r.ParentID != nil,
		})
	}
	return out, nil
}
