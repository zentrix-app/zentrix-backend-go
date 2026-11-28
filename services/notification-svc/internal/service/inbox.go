package service

import (
	"strings"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

// inboxExcludedTemplates never reach a user inbox: OTPs are secrets and admin alerts are not user-facing.
var inboxExcludedTemplates = map[contracts.TemplateID]struct{}{
	contracts.TemplateWalletOtp:  {},
	contracts.TemplateAdminAlert: {},
}

// inboxSecretKeys are stripped from stored metadata as defense in depth.
var inboxSecretKeys = map[string]struct{}{
	"otp":           {},
	"otp_code":      {},
	"otp_hash":      {},
	"code":          {},
	"secret":        {},
	"token":         {},
	"password":      {},
	"access_token":  {},
	"refresh_token": {},
}

// inboxRecipient reads the inbox owner from event data; both ids are required.
func inboxRecipient(data map[string]any) (uuid.UUID, uuid.UUID, bool) {
	rawT, _ := data["tenant_id"].(string)
	rawU, _ := data["tenant_user_id"].(string)
	tenantID, errT := uuid.Parse(rawT)
	tenantUserID, errU := uuid.Parse(rawU)
	if errT != nil || errU != nil || tenantID == uuid.Nil || tenantUserID == uuid.Nil {
		return uuid.Nil, uuid.Nil, false
	}
	return tenantID, tenantUserID, true
}

func inboxMetadata(data map[string]any) map[string]any {
	out := make(map[string]any, len(data))
	for k, v := range data {
		if _, secret := inboxSecretKeys[strings.ToLower(k)]; secret {
			continue
		}
		out[k] = v
	}
	return out
}
