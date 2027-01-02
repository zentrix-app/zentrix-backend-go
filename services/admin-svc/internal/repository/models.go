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
	// Unlinked counts F2 rows with no agent: the broker reported none.
	Unlinked int `json:"unlinked"`
}

type TenantF0 struct {
	TenantUserID uuid.UUID `json:"tenant_user_id"`
	ClientID     string    `json:"client_id"`
	Name         string    `json:"name"`
	Email        string    `json:"email"`
	Since        time.Time `json:"since"`
}

// RoleShares is an amount of commission, net of clawbacks, by the role each beneficiary had in the trade.
type RoleShares struct {
	F0USD decimal.Decimal `json:"f0_usd"`
	F1USD decimal.Decimal `json:"f1_usd"`
	F2USD decimal.Decimal `json:"f2_usd"`
}

// roleShares selects the RoleShares columns f0, f1 and f2 from commission_transactions ct.
const roleShares = `COALESCE(SUM(ct.commission_amount) FILTER (WHERE ct.role = 'F0'), 0) AS f0,
         COALESCE(SUM(ct.commission_amount) FILTER (WHERE ct.role = 'F1'), 0) AS f1,
         COALESCE(SUM(ct.commission_amount) FILTER (WHERE ct.role = 'F2'), 0) AS f2`

// TenantWindow sums trade data over the last Days days.
type TenantWindow struct {
	Days        int             `json:"days"`
	Trades      int64           `json:"trades"`
	Lots        decimal.Decimal `json:"lots"`
	RebateUSD   decimal.Decimal `json:"rebate_usd"`
	ClawbackUSD decimal.Decimal `json:"clawback_usd"`
	// CommissionUSD is what members got, net of CommissionRecalledUSD.
	CommissionUSD         decimal.Decimal `json:"commission_usd"`
	CommissionRecalledUSD decimal.Decimal `json:"commission_recalled_usd"`
	// Shares says who gets CommissionUSD; the parts add up to it.
	Shares RoleShares `json:"shares"`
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
	F0Names             []string        `json:"f0_names"`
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
	TenantUserID uuid.UUID `json:"tenant_user_id"`
	TenantID     uuid.UUID `json:"tenant_id"`
	TenantCode   string    `json:"tenant_code"`
	UserID       int64     `json:"user_id"`
	// ClientID is the broker's own id of the member.
	ClientID string `json:"client_id"`
	// SignedIn is false for a client the broker placed in the tree who never opened Zentrix.
	SignedIn           bool            `json:"signed_in"`
	Name               string          `json:"name"`
	Email              string          `json:"email"`
	Role               string          `json:"role"`
	Status             string          `json:"status"`
	ParentTenantUserID *uuid.UUID      `json:"parent_tenant_user_id"`
	ParentName         *string         `json:"parent_name"`
	LinkedAt           *time.Time      `json:"linked_at"`
	CreatedAt          time.Time       `json:"created_at"`
	Accounts           []string        `json:"accounts"`
	Trades             int64           `json:"trades"`
	Lots               decimal.Decimal `json:"lots"`
	MonthLots          decimal.Decimal `json:"month_lots"`
	RebateUSD          decimal.Decimal `json:"rebate_usd"`
	// CommissionUSD is net of CommissionRecalledUSD and includes HeldBalance.
	CommissionUSD         decimal.Decimal `json:"commission_usd"`
	CommissionRecalledUSD decimal.Decimal `json:"commission_recalled_usd"`
	AvailableBalance      decimal.Decimal `json:"available_balance"`
	PendingBalance        decimal.Decimal `json:"pending_balance"`
	TotalWithdrawn        decimal.Decimal `json:"total_withdrawn"`
	LastTradeAt           *time.Time      `json:"last_trade_at"`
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
	// RebateUSD is what the broker pays.
	RebateUSD decimal.Decimal `json:"rebate_usd"`
	// PlatformFeeUSD is Zentrix's part of RebateUSD, negative on a CLAWBACK row; present only for SUPER_ADMIN.
	PlatformFeeUSD *decimal.Decimal `json:"platform_fee_usd,omitempty"`
	CommissionUSD  decimal.Decimal  `json:"commission_usd"`
	Status         string           `json:"status"`
	ReceivedAt     time.Time        `json:"received_at"`
	AccountNumber  string           `json:"account_number"`
	TenantUserID   *uuid.UUID       `json:"tenant_user_id"`
	UserName       *string          `json:"user_name"`
	UserEmail      *string          `json:"user_email"`
	Role           *string          `json:"role"`
	// F1Name is the agent whose branch the trade was split in, null without one.
	F1Name *string `json:"f1_name"`
	// Shares is who was paid, F0 first; empty while the trade waits for its trader's place in the tree.
	Shares []TradeShare `json:"shares"`
}

// TradeShare is one member's part of a trade, at the rates of its close time; R1 and R2 are null when no deal applied.
type TradeShare struct {
	TenantUserID uuid.UUID        `json:"tenant_user_id"`
	Name         string           `json:"name"`
	Role         string           `json:"role"`
	R1           *decimal.Decimal `json:"r1"`
	R2           *decimal.Decimal `json:"r2"`
	// AmountUSD is negative on a CLAWBACK row.
	AmountUSD decimal.Decimal `json:"amount_usd"`
	// RecalledUSD is what later clawbacks took back, positive.
	RecalledUSD decimal.Decimal `json:"recalled_usd"`
	// Held is true until the settlement of the trade is released.
	Held bool `json:"held"`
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
	// ChainID is the chain the transfer was signed for; null when unsigned or signed before it was recorded.
	ChainID *int64 `json:"chain_id"`
	// SendError is set when the node did not accept the transfer. It is refunded after its deadline unless it was mined after all.
	SendError *string `json:"send_error" enums:"NO_GAS,REJECTED,UNKNOWN"`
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
