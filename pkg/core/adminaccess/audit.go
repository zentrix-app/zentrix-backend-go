package adminaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
)

// Audit categories shown as filters in the admin UI.
const (
	CategoryWithdrawal = "WITHDRAWAL"
	CategoryWallet     = "WALLET"
	CategoryStatement  = "STATEMENT"
	CategoryTenant     = "TENANT"
	CategoryConnection = "CONNECTION"
	CategoryTeam       = "TEAM"
	CategoryBilling    = "BILLING"
	CategoryFlag       = "FLAG"
	CategoryEmail      = "EMAIL"
	CategorySettlement = "SETTLEMENT"
	CategoryMember     = "MEMBER"
	CategoryPartner    = "PARTNER"
	CategoryKYC        = "KYC"
	CategorySupport    = "SUPPORT"
)

const maxUserAgent = 500

// Entry is one admin action. Never put secrets, passwords or TOTP values in OldValue/NewValue.
type Entry struct {
	AdminID    uuid.UUID
	Action     string
	Category   string
	TenantID   *uuid.UUID
	TargetType string
	TargetID   string
	OldValue   any
	NewValue   any
}

// Record writes the entry on the transaction in ctx when there is one, so the action and its log commit together.
func Record(ctx context.Context, db database.DBTX, e Entry) error {
	if e.AdminID == uuid.Nil || e.Action == "" || e.Category == "" || e.TargetType == "" || e.TargetID == "" {
		return errors.New("audit entry needs admin, action, category and target")
	}
	oldJSON, err := marshalValue(e.OldValue)
	if err != nil {
		return err
	}
	newJSON, err := marshalValue(e.NewValue)
	if err != nil {
		return err
	}
	ip, _ := ctx.Value(middleware.IPAddressKey).(string)
	ua, _ := ctx.Value(middleware.UserAgentKey).(string)
	if r := []rune(ua); len(r) > maxUserAgent {
		ua = string(r[:maxUserAgent])
	}
	_, err = database.ResolveExecutor(ctx, db, nil).Exec(ctx, `
		INSERT INTO admin_audit_logs
			(admin_id, action, category, tenant_id, target_type, target_id, old_value, new_value, ip_address, user_agent)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, ''), NULLIF($10, ''))`,
		e.AdminID, e.Action, e.Category, e.TenantID, e.TargetType, e.TargetID, oldJSON, newJSON, ip, ua)
	if err != nil {
		return fmt.Errorf("record admin audit log: %w", err)
	}
	return nil
}

func marshalValue(v any) (*string, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal audit value: %w", err)
	}
	s := string(b)
	return &s, nil
}
