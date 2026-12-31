package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// maxTreeProblems caps BrokerTree.Problems.
const maxTreeProblems = 100

// BrokerTree says how far the tree follows what the broker reports about F0, F1 and F2.
type BrokerTree struct {
	// LastReportedAt is nil while the broker has never sent a tier.
	LastReportedAt *time.Time `json:"last_reported_at"`
	// ClientsTotal counts clients reported with a tier; InTree those already applied, NotSignedIn the ones among them who never signed in.
	ClientsTotal int64 `json:"clients_total"`
	InTree       int64 `json:"in_tree"`
	NotSignedIn  int64 `json:"not_signed_in"`
	// Problems lists the newest reports that cannot be applied yet.
	Problems []TreeProblem `json:"problems"`
}

type TreeProblem struct {
	ClientID       string    `json:"client_id"`
	Name           string    `json:"name"`
	Tier           string    `json:"tier"`
	ParentClientID *string   `json:"parent_client_id"`
	Problem        string    `json:"problem"`
	ReportedAt     time.Time `json:"reported_at"`
}

var queryBrokerTree = `
SELECT MAX(bc.tier_reported_at), COUNT(bc.external_client_id), COUNT(tu.id) FILTER (WHERE NOT bc.tier_pending),
       COUNT(tu.id) FILTER (WHERE NOT bc.tier_pending AND NOT (` + signedIn("u") + `))
FROM tenants t
LEFT JOIN broker_clients bc ON bc.tenant_id = t.id AND bc.tier IS NOT NULL
LEFT JOIN tenant_users tu ON tu.tenant_id = t.id AND tu.external_user_uuid = bc.external_client_id
LEFT JOIN users u ON u.id = tu.user_id
WHERE t.id = $1
GROUP BY t.id`

// BrokerTree returns ErrNotFound for an unknown tenant.
func (r *Repository) BrokerTree(ctx context.Context, tenant uuid.UUID) (*BrokerTree, error) {
	var b BrokerTree
	err := r.db.QueryRow(ctx, queryBrokerTree, tenant).Scan(&b.LastReportedAt, &b.ClientsTotal, &b.InTree, &b.NotSignedIn)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, `
		SELECT external_client_id, COALESCE(NULLIF(display_name, ''), external_client_id), tier, parent_client_id, tier_problem, tier_reported_at
		FROM broker_clients
		WHERE tenant_id = $1 AND tier_pending AND tier_problem IS NOT NULL
		ORDER BY tier_reported_at DESC, external_client_id LIMIT $2`, tenant, maxTreeProblems)
	if err != nil {
		return nil, err
	}
	b.Problems, err = pgx.CollectRows(rows, pgx.RowToStructByPos[TreeProblem])
	return &b, err
}
