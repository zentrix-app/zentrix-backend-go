package repository

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type MemberCounts struct {
	F0    int `json:"f0"`
	F1    int `json:"f1"`
	F2    int `json:"f2"`
	Total int `json:"total"`
	// Unlinked counts F2 rows with no parent yet (first SSO login, no referral code).
	Unlinked int `json:"unlinked"`
}

type TenantF0 struct {
	TenantUserID uuid.UUID `json:"tenant_user_id"`
	ClientID     string    `json:"client_id"`
	Name         string    `json:"name"`
	Email        string    `json:"email"`
	ReferralCode *string   `json:"referral_code"`
	Since        time.Time `json:"since"`
}

// TenantWindow sums trade data over the last Days days.
type TenantWindow struct {
	Days          int             `json:"days"`
	Trades        int64           `json:"trades"`
	Lots          decimal.Decimal `json:"lots"`
	RebateUSD     decimal.Decimal `json:"rebate_usd"`
	ClawbackUSD   decimal.Decimal `json:"clawback_usd"`
	CommissionUSD decimal.Decimal `json:"commission_usd"`
	// MonthCommissionUSD is net commission since the 1st of this month in ReportTimeZone.
	MonthCommissionUSD decimal.Decimal `json:"month_commission_usd"`
}

type StatementBrief struct {
	Date       string    `json:"date"`
	Status     string    `json:"status"`
	Source     string    `json:"source"`
	ReceivedAt time.Time `json:"received_at"`
}

// Tenant is a broker tenant with the health of its data feeds.
type Tenant struct {
	ID                  uuid.UUID       `json:"id"`
	Code                string          `json:"code"`
	Name                string          `json:"name"`
	Status              string          `json:"status"`
	BillingEmail        string          `json:"billing_email"`
	CreatedAt           time.Time       `json:"created_at"`
	SSOConfigured       bool            `json:"sso_configured"`
	Members             MemberCounts    `json:"members"`
	TradingAccounts     int             `json:"trading_accounts"`
	UnownedAccounts     int             `json:"unowned_accounts"`
	PartnerClients      int             `json:"partner_clients"`
	F0                  *TenantF0       `json:"f0"`
	LastTradeReceivedAt *time.Time      `json:"last_trade_received_at"`
	LastStatement       *StatementBrief `json:"last_statement"`
	Window              TenantWindow    `json:"window"`
	WithdrawalsInReview int             `json:"withdrawals_in_review"`
	// WithdrawalsPendingApproval counts held withdrawals an admin must approve or reject.
	WithdrawalsPendingApproval int `json:"withdrawals_pending_approval"`
	WithdrawalsInProgress      int `json:"withdrawals_in_progress"`
	// WithdrawalsInProgressAmount sums PENDING and BROADCAST withdrawals.
	WithdrawalsInProgressAmount decimal.Decimal `json:"withdrawals_in_progress_amount"`
}

// Member is one tenant user with its MT accounts, earnings and wallet.
type Member struct {
	TenantUserID       uuid.UUID       `json:"tenant_user_id"`
	TenantID           uuid.UUID       `json:"tenant_id"`
	TenantCode         string          `json:"tenant_code"`
	UserID             int64           `json:"user_id"`
	Name               string          `json:"name"`
	Email              string          `json:"email"`
	Role               string          `json:"role"`
	Status             string          `json:"status"`
	ReferralCode       *string         `json:"referral_code"`
	ParentTenantUserID *uuid.UUID      `json:"parent_tenant_user_id"`
	ParentName         *string         `json:"parent_name"`
	LinkedAt           *time.Time      `json:"linked_at"`
	CreatedAt          time.Time       `json:"created_at"`
	Accounts           []string        `json:"accounts"`
	Trades             int64           `json:"trades"`
	Lots               decimal.Decimal `json:"lots"`
	MonthLots          decimal.Decimal `json:"month_lots"`
	RebateUSD          decimal.Decimal `json:"rebate_usd"`
	CommissionUSD      decimal.Decimal `json:"commission_usd"`
	AvailableBalance   decimal.Decimal `json:"available_balance"`
	PendingBalance     decimal.Decimal `json:"pending_balance"`
	TotalWithdrawn     decimal.Decimal `json:"total_withdrawn"`
	LastTradeAt        *time.Time      `json:"last_trade_at"`
	// WalletStatus is ACTIVE or FROZEN, nil while the member has no wallet yet.
	WalletStatus *string `json:"wallet_status"`
	FrozenReason *string `json:"frozen_reason"`
	// HeldBalance is commission waiting for the broker's payment.
	HeldBalance  decimal.Decimal `json:"held_balance"`
	StatusReason *string         `json:"status_reason"`
}

// UnownedAccount is an MT account the broker reported that no member has claimed.
type UnownedAccount struct {
	ID               uuid.UUID       `json:"id"`
	TenantID         uuid.UUID       `json:"tenant_id"`
	TenantCode       string          `json:"tenant_code"`
	AccountNumber    string          `json:"account_number"`
	ExternalClientID *string         `json:"external_client_id"`
	Platform         *string         `json:"platform"`
	AccountType      string          `json:"account_type"`
	Currency         string          `json:"currency"`
	CreatedAt        time.Time       `json:"created_at"`
	Trades           int64           `json:"trades"`
	RebateUSD        decimal.Decimal `json:"rebate_usd"`
	LastTradeAt      *time.Time      `json:"last_trade_at"`
	MonthLots        decimal.Decimal `json:"month_lots"`
}

// Trade is a TRADE or CLAWBACK row as the broker reported it, plus who earned from it.
type Trade struct {
	ID             uuid.UUID       `json:"id"`
	TenantID       uuid.UUID       `json:"tenant_id"`
	TenantCode     string          `json:"tenant_code"`
	Ticket         string          `json:"ticket"`
	Type           string          `json:"type"`
	Symbol         string          `json:"symbol"`
	Lots           decimal.Decimal `json:"lots"`
	OpenTime       *time.Time      `json:"open_time"`
	CloseTime      time.Time       `json:"close_time"`
	RebateAmount   decimal.Decimal `json:"rebate_amount"`
	RebateCurrency string          `json:"rebate_currency"`
	RebateUSD      decimal.Decimal `json:"rebate_usd"`
	CommissionUSD  decimal.Decimal `json:"commission_usd"`
	Status         string          `json:"status"`
	ReceivedAt     time.Time       `json:"received_at"`
	AccountNumber  string          `json:"account_number"`
	TenantUserID   *uuid.UUID      `json:"tenant_user_id"`
	UserName       *string         `json:"user_name"`
	UserEmail      *string         `json:"user_email"`
	Role           *string         `json:"role"`
}

type PayoutState struct {
	Status         string     `json:"status"`
	TxHash         string     `json:"tx_hash"`
	ConfirmedBlock *int64     `json:"confirmed_block"`
	FailureReason  *string    `json:"failure_reason"`
	BroadcastAt    time.Time  `json:"broadcast_at"`
	UpdatedAt      *time.Time `json:"updated_at"`
	// QueueReason and NextAttemptAt are set only while Status is QUEUED.
	QueueReason   *string    `json:"queue_reason"`
	NextAttemptAt *time.Time `json:"next_attempt_at"`
}

// Withdrawal is a withdrawal request with its member and on-chain payout state.
type Withdrawal struct {
	ID             uuid.UUID       `json:"id"`
	TenantID       uuid.UUID       `json:"tenant_id"`
	TenantCode     string          `json:"tenant_code"`
	TenantUserID   uuid.UUID       `json:"tenant_user_id"`
	UserName       string          `json:"user_name"`
	UserEmail      string          `json:"user_email"`
	Role           string          `json:"role"`
	Amount         decimal.Decimal `json:"amount"`
	Fee            decimal.Decimal `json:"fee"`
	ReceiveAmount  decimal.Decimal `json:"receive_amount"`
	Network        string          `json:"network"`
	WalletAddress  string          `json:"wallet_address"`
	Status         string          `json:"status"`
	TxHash         *string         `json:"tx_hash"`
	RequestedAt    time.Time       `json:"requested_at"`
	BroadcastAt    *time.Time      `json:"broadcast_at"`
	ConfirmedBlock *int64          `json:"confirmed_block"`
	CompletedAt    *time.Time      `json:"completed_at"`
	FailureReason  *string         `json:"failure_reason"`
	ReviewedBy     *uuid.UUID      `json:"reviewed_by"`
	Source         string          `json:"source"`
	ApprovedBy     *uuid.UUID      `json:"approved_by"`
	ApprovedAt     *time.Time      `json:"approved_at"`
	Payout         *PayoutState    `json:"payout"`
}

type WithdrawalStatusCount struct {
	Status string          `json:"status"`
	Count  int64           `json:"count"`
	Amount decimal.Decimal `json:"amount"`
}

// Statement is one daily statement the broker sent (pulled or uploaded).
type Statement struct {
	ID            uuid.UUID `json:"id"`
	TenantID      uuid.UUID `json:"tenant_id"`
	TenantCode    string    `json:"tenant_code"`
	TenantName    string    `json:"tenant_name"`
	Date          string    `json:"date"`
	Source        string    `json:"source"`
	Status        string    `json:"status"`
	LinesTotal    int       `json:"lines_total"`
	LinesAccepted int       `json:"lines_accepted"`
	LinesRejected int       `json:"lines_rejected"`
	Error         *string   `json:"error"`
	ReceivedAt    time.Time `json:"received_at"`
}
