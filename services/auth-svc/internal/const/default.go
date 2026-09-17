package _const

const (
	DefaultPage     = 1
	DefaultPageSize = 20
	MaxPageSize     = 100

	LIMIT  int = 10
	OFFSET int = 0
)

const (
	DefaultAction    = ""
	DefaultService   = ""
	DefaultStartDate = ""
	DefaultEndDate   = ""
)

type InvitationStatus string

const (
	Pending   InvitationStatus = "pending"
	Accepting InvitationStatus = "accepting"
	Accepted  InvitationStatus = "accepted"
	Rejected  InvitationStatus = "rejected"
	Expired   InvitationStatus = "expired"
)

type contextKey string

const TxKey contextKey = "tx"
