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

	// Every deal that covers a time from $4 on is copied, ended ones too: a trade closed then may still arrive. A deal must
	// last, so one made after $4 keeps its first microsecond.
	queryAgreementTransferR1 = `
		WITH taken AS (
			SELECT id, child_tenant_user_id, rate, effective_from, effective_to
			FROM commission_agreements
			WHERE tenant_id = $1 AND parent_tenant_user_id = $2 AND child_tenant_user_id IS NOT NULL AND (effective_to IS NULL OR effective_to > $4)
		), closed AS (
			UPDATE commission_agreements a
			SET effective_to = GREATEST($4, a.effective_from + INTERVAL '1 microsecond')
			FROM taken WHERE a.id = taken.id
		)
		INSERT INTO commission_agreements (tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, effective_to, created_by)
		SELECT $1, $3::uuid, child_tenant_user_id, rate, GREATEST(effective_from, $4), effective_to, $3::uuid
		FROM taken
	`

	queryAgreementEndAll = `
		UPDATE commission_agreements a
		SET effective_to = GREATEST(v.at, a.effective_from + INTERVAL '1 microsecond')
		FROM unnest($2::uuid[], $3::timestamptz[]) v(member_id, at)
		WHERE a.tenant_id = $1 AND (a.parent_tenant_user_id = v.member_id OR a.child_tenant_user_id = v.member_id)
		  AND (a.effective_to IS NULL OR a.effective_to > v.at)
	`

	queryAgreementTraderRates = `
		SELECT f1.id, r1.rate * r2.rate / 100
		FROM tenant_users f1
		CROSS JOIN LATERAL (
			SELECT rate FROM commission_agreements
			WHERE tenant_id = f1.tenant_id AND parent_tenant_user_id = f1.parent_tenant_user_id AND child_tenant_user_id = f1.id AND effective_to IS NULL
			ORDER BY effective_from DESC LIMIT 1
		) r1
		CROSS JOIN LATERAL (
			SELECT rate FROM commission_agreements
			WHERE tenant_id = f1.tenant_id AND parent_tenant_user_id = f1.id AND child_tenant_user_id IS NULL AND effective_to IS NULL
			ORDER BY effective_from DESC LIMIT 1
		) r2
		WHERE f1.id = ANY($1)
	`

	// A clawback keeps the close time of its trade and its own lots do not count.
	queryAgreementNetPerLot = `
		SELECT TRUNC(SUM(ct.commission_amount) / NULLIF(SUM(t.lots) FILTER (WHERE t.type = 'TRADE'), 0), 6)
		FROM commission_transactions ct
		JOIN transactions t ON t.id = ct.transaction_id
		WHERE ct.beneficiary_tenant_user_id = $1 AND ct.role = 'F2' AND ct.status = 'POSTED' AND t.close_time >= $2
	`

	queryAgreementListHistory = `
		SELECT id, tenant_id, parent_tenant_user_id, child_tenant_user_id, rate, effective_from, effective_to, created_by, created_at
		FROM commission_agreements
		WHERE tenant_id = $1 AND parent_tenant_user_id = $2
		ORDER BY effective_from DESC, id DESC
		LIMIT $3 OFFSET $4
	`
)

type AgreementRepository interface {
	FindEffectiveR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error)
	FindEffectiveR2(ctx context.Context, tenantID, f1ID uuid.UUID, closeTime time.Time) (*entity.CommissionAgreement, error)
	Create(ctx context.Context, agreement *entity.CommissionAgreement) error
	CloseAgreement(ctx context.Context, id uuid.UUID, effectiveTo time.Time) error
	FindCurrentR1(ctx context.Context, tenantID, f0ID, f1ID uuid.UUID) (*entity.CommissionAgreement, error)
	FindCurrentR2(ctx context.Context, tenantID, f1ID uuid.UUID) (*entity.CommissionAgreement, error)
	ListHistory(ctx context.Context, tenantID, parentID uuid.UUID, limit, offset int) ([]*entity.CommissionAgreement, error)
	// TransferR1 ends every R1 of one F0 at the given time and gives another F0 the same deals from then on.
	TransferR1(ctx context.Context, tenantID, fromF0, toF0 uuid.UUID, at time.Time) error
	// EndAll ends every deal of the members, given and received, each at his own time.
	EndAll(ctx context.Context, tenantID uuid.UUID, members []uuid.UUID, at []time.Time) error
	// TraderRates is what the F2s of each F1 get now of 100 paid by the broker; an F1 without both deals is missing (0).
	TraderRates(ctx context.Context, f1IDs []uuid.UUID) (map[uuid.UUID]decimal.Decimal, error)
	// NetPerLot is what the trades closed since then paid the member per lot, net of clawbacks; nil without lots.
	NetPerLot(ctx context.Context, tenantUserID uuid.UUID, since time.Time) (*decimal.Decimal, error)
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

func (r *agreementRepository) EndAll(ctx context.Context, tenantID uuid.UUID, members []uuid.UUID, at []time.Time) error {
	_, err := database.ResolveExecutor(ctx, r.db, nil).Exec(ctx, queryAgreementEndAll, tenantID, members, at)
	return err
}

func (r *agreementRepository) TraderRates(ctx context.Context, f1IDs []uuid.UUID) (map[uuid.UUID]decimal.Decimal, error) {
	rows, err := database.ResolveExecutor(ctx, r.db, nil).Query(ctx, queryAgreementTraderRates, f1IDs)
	if err != nil {
		return nil, err
	}
	rates := make(map[uuid.UUID]decimal.Decimal, len(f1IDs))
	var id uuid.UUID
	var rate decimal.Decimal
	_, err = pgx.ForEachRow(rows, []any{&id, &rate}, func() error {
		rates[id] = rate
		return nil
	})
	return rates, err
}

func (r *agreementRepository) NetPerLot(ctx context.Context, tenantUserID uuid.UUID, since time.Time) (*decimal.Decimal, error) {
	var perLot *decimal.Decimal
	err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx, queryAgreementNetPerLot, tenantUserID, since).Scan(&perLot)
	return perLot, err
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
