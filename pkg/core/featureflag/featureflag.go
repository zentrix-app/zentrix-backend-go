// Package featureflag reads runtime switches stored in feature_flags.
package featureflag

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
)

const (
	Withdrawals       = "withdrawals"
	AutoWithdraw      = "auto_withdraw"
	StatementAutoPull = "statement_auto_pull"
	AICashflow        = "ai_cashflow"
	KYCRequired       = "kyc_required"
)

// Enabled reports a flag for one tenant: a globally disabled flag is off for everyone, otherwise the tenant override wins.
func Enabled(ctx context.Context, db database.DBTX, key string, tenantID uuid.UUID) (bool, error) {
	var on bool
	err := database.ResolveExecutor(ctx, db, nil).QueryRow(ctx, `
		SELECT f.enabled AND COALESCE(o.enabled, TRUE)
		FROM feature_flags f
		LEFT JOIN feature_flag_overrides o ON o.flag_key = f.key AND o.tenant_id = $2
		WHERE f.key = $1`, key, tenantID).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("unknown feature flag %q", key)
	}
	if err != nil {
		return false, fmt.Errorf("read feature flag %q: %w", key, err)
	}
	return on, nil
}
