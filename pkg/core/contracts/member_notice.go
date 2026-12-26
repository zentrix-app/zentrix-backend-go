package contracts

import (
	"time"

	"github.com/google/uuid"
)

// ChannelMember saves a notice to the member's inbox and emails it unless the member turned emails off.
const ChannelMember Channel = "MEMBER"

// TemplateMemberNotice is the shared email layout of member notices.
const TemplateMemberNotice TemplateID = "MEMBER_NOTICE"

// NoticeKind tells the app what a notice is about; it picks the icon, the filter and the page it opens.
type NoticeKind string

const (
	NoticeCommissionReleased NoticeKind = "COMMISSION_RELEASED"
	NoticeClawback           NoticeKind = "CLAWBACK"
	NoticeRateChanged        NoticeKind = "RATE_CHANGED"
	NoticeMemberLinked       NoticeKind = "MEMBER_LINKED"
	NoticeBranchMoved        NoticeKind = "BRANCH_MOVED"
	NoticeWithdrawalRejected NoticeKind = "WITHDRAWAL_REJECTED"
	NoticeWithdrawalFailed   NoticeKind = "WITHDRAWAL_FAILED"
	NoticeWithdrawalQueued   NoticeKind = "WITHDRAWAL_QUEUED"
	NoticeWalletFrozen       NoticeKind = "WALLET_FROZEN"
	NoticeWalletUnfrozen     NoticeKind = "WALLET_UNFROZEN"
	NoticeBalanceAdjusted    NoticeKind = "BALANCE_ADJUSTED"
	NoticePayoutWallet       NoticeKind = "PAYOUT_WALLET_CHANGED"
	NoticeContactEmail       NoticeKind = "CONTACT_EMAIL_CHANGED"
	NoticeMemberSuspended    NoticeKind = "MEMBER_SUSPENDED"
	NoticeMemberReactivated  NoticeKind = "MEMBER_REACTIVATED"
	NoticeKYC                NoticeKind = "KYC_REVIEWED"
	NoticeSupportReply       NoticeKind = "SUPPORT_REPLY"
)

// securityNotices are emailed even when the member turned emails off.
var securityNotices = map[NoticeKind]bool{
	NoticePayoutWallet: true, NoticeContactEmail: true, NoticeWalletFrozen: true, NoticeMemberSuspended: true,
}

// Security reports whether the notice protects the account, so preferences cannot silence it.
func (k NoticeKind) Security() bool { return securityNotices[k] }

// MemberNotice is one message to one member. Title and Message are shown as they are and never name an upline.
type MemberNotice struct {
	TenantID     uuid.UUID
	TenantUserID uuid.UUID
	Kind         NoticeKind
	Title        string
	Message      string
	// Ref is what the notice is about: a ticket, withdrawal id or support ticket id. Optional.
	Ref string
	// Email overrides the member's address, for a notice that must reach the previous one. Optional.
	Email string
}

// Event wraps the notice for TopicNotificationEvents.
func (n MemberNotice) Event(now time.Time) NotificationEvent {
	return NotificationEvent{
		ID:        uuid.NewString(),
		Channel:   ChannelMember,
		Template:  TemplateMemberNotice,
		Recipient: n.Email,
		Subject:   n.Title,
		Data: map[string]interface{}{
			"tenant_id":      n.TenantID.String(),
			"tenant_user_id": n.TenantUserID.String(),
			"kind":           string(n.Kind),
			"title":          n.Title,
			"message":        n.Message,
			"ref":            n.Ref,
		},
		CreatedAt: now.UTC().Format(time.RFC3339),
	}
}
