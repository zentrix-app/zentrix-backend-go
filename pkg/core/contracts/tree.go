package contracts

import "github.com/google/uuid"

// TopicTreeEvents tells wallet-svc that a broker reported changes of its F0/F1/F2 tree, keyed by tenant id.
const TopicTreeEvents = "broker.tree-events"

// TreeChanged is the message on TopicTreeEvents. The changes themselves are the broker_clients rows with tier_pending.
type TreeChanged struct {
	SchemaVersion int       `json:"schema_version"`
	TenantID      uuid.UUID `json:"tenant_id"`
}

// Values of broker_clients.tier_problem: why a reported position could not be applied yet.
const (
	TreeProblemParentUnknown = "parent_unknown" // the broker has not placed the parent yet
	TreeProblemParentNotF1   = "parent_not_f1"
	TreeProblemParentNotF0   = "parent_not_f0"
	TreeProblemNoF0          = "no_f0"      // the tenant would have no F0
	TreeProblemAnotherF0     = "another_f0" // two clients were reported as F0 at the same time
)
