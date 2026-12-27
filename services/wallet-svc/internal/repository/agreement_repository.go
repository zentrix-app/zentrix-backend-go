package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

const (
	queryAgreementFindEffectiveR1 = `
		SELECT id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, effective_to, created_by, created_at
		FROM commission_agreements
		WHERE tenant_id = $1 AND parent_tenant_user_id = $2 AND child_tenant_user_id = $3
		  AND effective_from <= $4 AND (effective_to IS NULL OR effective_to > $4)
		ORDER BY effective_from DESC
		LIMIT 1
	`

	queryAgreementFindEffectiveR2 = `
		SELECT id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, effective_to, created_by, created_at
		FROM commission_agreements
		WHERE tenant_id = $1 AND parent_tenant_user_id = $2 AND child_tenant_user_id IS NULL
		  AND effective_from <= $3 AND (effective_to IS NULL OR effective_to > $3)
		ORDER BY effective_from DESC
		LIMIT 1
	`

	queryAgreementCreate = `
		INSERT INTO commission_agreements (
			id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate,
			effective_from, effective_to, created_by, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING created_at
	`

	queryAgreementClose = `
		UPDATE commission_agreements
		SET effective_to = $1
		WHERE id = $2 AND effective_to IS NULL
	`

	queryAgreementFindCurrentR1 = `
		SELECT id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, effective_to, created_by, created_at
		FROM commission_agreements
		WHERE tenant_id = $1 AND parent_tenant_user_id = $2 AND child_tenant_user_id = $3 AND effective_to IS NULL
		ORDER BY effective_from DESC
		LIMIT 1
	`

	queryAgreementFindCurrentR2 = `
		SELECT id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, effective_to, created_by, created_at
		FROM commission_agreements
		WHERE tenant_id = $1 AND parent_tenant_user_id = $2 AND child_tenant_user_id IS NULL AND effective_to IS NULL
		ORDER BY effective_from DESC
		LIMIT 1
	`

	queryAgreementRatesInForce = `
		SELECT DISTINCT ON (parent_tenant_user_id, child_tenant_user_id) parent_tenant_user_id, child_tenant_user_id, rate
		FROM commission_agreements
		WHERE tenant_id = $1 AND parent_tenant_user_id = ANY($2) AND effective_from <= $3 AND (effective_to IS NULL OR effective_to > $3)
		ORDER BY parent_tenant_user_id, child_tenant_user_id, effective_from DESC
	`

	queryAgreementTransferR1 = `
		WITH closed AS (
			UPDATE commission_agreements
			SET effective_to = $4
			WHERE tenant_id = $1 AND parent_tenant_user_id = $2 AND child_tenant_user_id IS NOT NULL AND effective_to IS NULL
			RETURNING child_tenant_user_id, rate, effective_from
		)
		INSERT INTO commission_agreements (tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, created_by)
		SELECT DISTINCT ON (child_tenant_user_id) $1, $3::uuid, child_tenant_user_id, rate, $4, $3::uuid
		FROM closed
		ORDER BY child_tenant_user_id, effective_from DESC
	`

	queryAgreementListHistory = `
		SELECT id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, effective_to, created_by, created_at
		FROM commission_agreements
		WHERE tenant_id = $1 AND parent_tenant_user_id = $2
		ORDER BY effective_from DESC, id DESC
		LIMIT $3 OFFSET $4
	`
)

// Rates are the deals in force at one moment; a member without a deal is absent.
type Rates struct {
	R1 map[uuid.UUID]decimal.Decimal // by the F1 who receives it
	R2 map[uuid.UUID]decimal.Decimal // by the F1 who gives it to all his traders
}

type AgreementRepository interface {
	FindEffectiveR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error)
	FindEffectiveR2(ctx context.Context, tenantID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error)
	Create(ctx context.Context, agreement *entity.CommissionAgreement) error
	CloseAgreement(ctx context.Context, id uuid.UUID, effectiveTo time.Time) error
	FindCurrentR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID) (*entity.CommissionAgreement, error)
	FindCurrentR2(ctx context.Context, tenantID, f1ID uuid.UUID) (*entity.CommissionAgreement, error)
	// RatesInForce reads every deal these members give at once.
	RatesInForce(ctx context.Context, tenantID uuid.UUID, givers []uuid.UUID, at time.Time) (Rates, error)
	ListHistory(ctx context.Context, tenantID, parentID uuid.UUID, limit, offset int) ([]*entity.CommissionAgreement, error)
	// TransferR1 closes every current R1 of one F0 and gives another F0 the same deals from that instant on.
	TransferR1(ctx context.Context, tenantID, fromF0, toF0 uuid.UUID, at time.Time) error
}

type agreementRepository struct {
	db database.DBTX
}

func NewAgreementRepository(db database.DBTX) AgreementRepository {
	return &agreementRepository{db: db}
}

func (r *agreementRepository) FindEffectiveR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var agreement entity.CommissionAgreement
	err := executor.QueryRow(ctx, queryAgreementFindEffectiveR1, tenantID, f0ID, f1ID, closeTime).Scan(
		&agreement.ID,
		&agreement.TenantID,
		&agreement.ParentTenantUserID,
		&agreement.ChildTenantUserID,
		&agreement.Rate,
		&agreement.EffectiveFrom,
		&agreement.EffectiveTo,
		&agreement.CreatedBy,
		&agreement.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAgreementNotFound
		}
		return nil, err
	}
	return &agreement, nil
}

func (r *agreementRepository) FindEffectiveR2(ctx context.Context, tenantID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var agreement entity.CommissionAgreement
	err := executor.QueryRow(ctx, queryAgreementFindEffectiveR2, tenantID, f1ID, closeTime).Scan(
		&agreement.ID,
		&agreement.TenantID,
		&agreement.ParentTenantUserID,
		&agreement.ChildTenantUserID,
		&agreement.Rate,
		&agreement.EffectiveFrom,
		&agreement.EffectiveTo,
		&agreement.CreatedBy,
		&agreement.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAgreementNotFound
		}
		return nil, err
	}
	return &agreement, nil
}

func (r *agreementRepository) Create(ctx context.Context, agreement *entity.CommissionAgreement) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if agreement.ID == uuid.Nil {
		agreement.ID = uuid.New()
	}
	now := time.Now().UTC()
	if agreement.CreatedAt.IsZero() {
		agreement.CreatedAt = now
	}

	return executor.QueryRow(ctx, queryAgreementCreate,
		agreement.ID,
		agreement.TenantID,
		agreement.ParentTenantUserID,
		agreement.ChildTenantUserID,
		agreement.Rate,
		agreement.EffectiveFrom,
		agreement.EffectiveTo,
		agreement.CreatedBy,
		agreement.CreatedAt,
	).Scan(&agreement.CreatedAt)
}

func (r *agreementRepository) CloseAgreement(ctx context.Context, id uuid.UUID, effectiveTo time.Time) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	_, err := executor.Exec(ctx, queryAgreementClose, effectiveTo, id)
	return err
}

func (r *agreementRepository) TransferR1(ctx context.Context, tenantID, fromF0, toF0 uuid.UUID, at time.Time) error {
	_, err := database.ResolveExecutor(ctx, r.db, nil).Exec(ctx, queryAgreementTransferR1, tenantID, fromF0, toF0, at)
	return err
}

func (r *agreementRepository) FindCurrentR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID) (*entity.CommissionAgreement, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var agreement entity.CommissionAgreement
	err := executor.QueryRow(ctx, queryAgreementFindCurrentR1, tenantID, f0ID, f1ID).Scan(
		&agreement.ID,
		&agreement.TenantID,
		&agreement.ParentTenantUserID,
		&agreement.ChildTenantUserID,
		&agreement.Rate,
		&agreement.EffectiveFrom,
		&agreement.EffectiveTo,
		&agreement.CreatedBy,
		&agreement.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAgreementNotFound
		}
		return nil, err
	}
	return &agreement, nil
}

func (r *agreementRepository) FindCurrentR2(ctx context.Context, tenantID, f1ID uuid.UUID) (*entity.CommissionAgreement, error) {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	var agreement entity.CommissionAgreement
	err := executor.QueryRow(ctx, queryAgreementFindCurrentR2, tenantID, f1ID).Scan(
		&agreement.ID,
		&agreement.TenantID,
		&agreement.ParentTenantUserID,
		&agreement.ChildTenantUserID,
		&agreement.Rate,
		&agreement.EffectiveFrom,
		&agreement.EffectiveTo,
		&agreement.CreatedBy,
		&agreement.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAgreementNotFound
		}
		return nil, err
	}
	return &agreement, nil
}

func (r *agreementRepository) RatesInForce(ctx context.Context, tenantID uuid.UUID, givers []uuid.UUID, at time.Time) (Rates, error) {
	rates := Rates{R1: map[uuid.UUID]decimal.Decimal{}, R2: map[uuid.UUID]decimal.Decimal{}}
	if len(givers) == 0 {
		return rates, nil
	}
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx, queryAgreementRatesInForce, tenantID, givers, at)
	if err != nil {
		return Rates{}, err
	}
	var giver uuid.UUID
	var receiver *uuid.UUID
	var rate decimal.Decimal
	if _, err := pgx.ForEachRow(rows, []any{&giver, &receiver, &rate}, func() error {
		if receiver == nil {
			rates.R2[giver] = rate
		} else {
			rates.R1[*receiver] = rate
		}
		return nil
	}); err != nil {
		return Rates{}, err
	}
	return rates, nil
}

func (r *agreementRepository) ListHistory(ctx context.Context, tenantID, parentID uuid.UUID, limit, offset int) ([]*entity.CommissionAgreement, error) {
	if limit <= 0 {
		limit = 50
	} else if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	executor := database.ResolveExecutor(ctx, r.db, nil)
	rows, err := executor.Query(ctx, queryAgreementListHistory, tenantID, parentID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []*entity.CommissionAgreement
	for rows.Next() {
		var a entity.CommissionAgreement
		if err := rows.Scan(
			&a.ID,
			&a.TenantID,
			&a.ParentTenantUserID,
			&a.ChildTenantUserID,
			&a.Rate,
			&a.EffectiveFrom,
			&a.EffectiveTo,
			&a.CreatedBy,
			&a.CreatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &a)
	}
	return list, rows.Err()
}
