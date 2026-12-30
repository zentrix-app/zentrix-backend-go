package entity

import (
	"time"

	"github.com/google/uuid"
)

// TreeReport is what the broker said last about a client's place in the tree.
type TreeReport struct {
	ClientID       string
	Name           string
	Tier           string
	ParentClientID string
	Since          time.Time
	Pending        bool
	Problem        string // one of contracts.TreeProblem*, empty without one
}

// TreeMember is a membership as the sync sees it.
type TreeMember struct {
	ID       uuid.UUID
	ClientID string
	Role     string
	ParentID *uuid.UUID
	LinkedAt *time.Time
	// Start is when the current position began, nil for a member who never had a place in the tree.
	Start *time.Time
	// Tier is what the broker reported, nil when it never placed him.
	Tier *string
	// LastAgentLeft is when an F0 last lost an F1, nil when he never did.
	LastAgentLeft *time.Time
	// AgentSince is when an F1 became one, whichever F0s he stood under since.
	AgentSince *time.Time
}

// TreeMove gives a member a new position from At on; an F2 without a parent has no place in the tree.
type TreeMove struct {
	MemberID uuid.UUID
	Role     string
	ParentID *uuid.UUID
	At       time.Time
}
