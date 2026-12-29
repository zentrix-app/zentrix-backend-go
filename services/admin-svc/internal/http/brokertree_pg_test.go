//go:build pgintegration

package http

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

func TestPG_BrokerTree(t *testing.T) {
	v := newEnv(t)
	n, other := v.tenant(), v.tenant()
	path := "/tenants/" + n.id.String() + "/broker-tree"
	check := func(r reply, total, in, unsigned, problems int) obj {
		t.Helper()
		d := r.obj()
		if d["clients_total"] != float64(total) || d["in_tree"] != float64(in) || d["not_signed_in"] != float64(unsigned) || len(d["problems"].([]any)) != problems {
			t.Fatalf("tree = %s, want %d clients, %d in the tree, %d not signed in, %d problems", r.raw, total, in, unsigned, problems)
		}
		return d
	}

	// A broker that does not send the tree yet; its members come from somewhere else.
	v.exec(`INSERT INTO broker_clients (tenant_id, external_client_id, is_partner, reported_at) VALUES ($1, $2, TRUE, NOW())`, n.id, n.code)
	if d := check(v.want(200, v.super, "GET", path, nil), 0, 0, 0, 0); d["last_reported_at"] != nil {
		t.Fatalf("last_reported_at = %v", d["last_reported_at"])
	}

	day := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	report := func(client, tier string, parent, problem any, pending bool, at time.Time) {
		t.Helper()
		v.exec(`INSERT INTO broker_clients (tenant_id, external_client_id, reported_at, display_name, tier, parent_client_id, tier_since, tier_reported_at, tier_pending, tier_problem)
			VALUES ($1, $2::varchar, $6, 'Name of ' || $2::varchar, $3, $4, $6, $6, $7, $5)
			ON CONFLICT (tenant_id, external_client_id) DO UPDATE SET tier = $3, parent_client_id = $4, tier_since = $6, tier_reported_at = $6`, n.id, client, tier, parent, problem, at, pending)
	}
	unclaimed := uuid.New()
	var user int64
	if err := v.pool.QueryRow(context.Background(), `INSERT INTO users (email) VALUES ($1) RETURNING id`, contracts.UnclaimedEmail(unclaimed)).Scan(&user); err != nil {
		t.Fatal(err)
	}
	v.exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role) VALUES ($1, $2, $3, 'exn-new', 'F2')`, unclaimed, n.id, user)
	report(n.code, "F1", "exn-f0", nil, false, day)
	report("exn-new", "F2", n.code, nil, false, day)
	report("exn-waiting", "F2", n.code, nil, true, day.Add(3*time.Hour)) // stored, not looked at yet
	report("exn-lost", "F2", "exn-nobody", "parent_unknown", true, day.Add(2*time.Hour))
	report("exn-older", "F1", "exn-new", "parent_not_f0", true, day.Add(time.Hour))

	d := check(v.want(200, v.super, "GET", path, nil), 5, 2, 1, 2)
	if got, err := time.Parse(time.RFC3339, fmt.Sprint(d["last_reported_at"])); err != nil || !got.Equal(day.Add(3*time.Hour)) {
		t.Errorf("last_reported_at = %v", d["last_reported_at"])
	}
	first, second := d["problems"].([]any)[0].(obj), d["problems"].([]any)[1].(obj)
	if first["client_id"] != "exn-lost" || first["name"] != "Name of exn-lost" || first["tier"] != "F2" || first["parent_client_id"] != "exn-nobody" ||
		first["problem"] != "parent_unknown" || first["reported_at"] == nil || second["client_id"] != "exn-older" {
		t.Errorf("problems = %v", d["problems"])
	}

	members := v.want(200, v.super, "GET", "/members?tenant_id="+n.id.String(), nil).data
	if m := find(members, "client_id", "exn-new"); m == nil || m["signed_in"] != false {
		t.Errorf("client the broker placed = %v", m)
	}
	if m := find(members, "client_id", n.code); m == nil || m["signed_in"] != true {
		t.Errorf("member with an address = %v", m)
	}
	if l := v.want(200, v.super, "GET", "/members?search=EXN-new&tenant_id="+n.id.String(), nil).list(); len(l) != 1 {
		t.Errorf("search by client id finds %d members", len(l))
	}

	v.exec(`INSERT INTO broker_clients (tenant_id, external_client_id, reported_at, tier, tier_reported_at, tier_pending, tier_problem)
		SELECT $1, 'exn-many-' || i, NOW(), 'F2', $2, TRUE, 'parent_unknown' FROM generate_series(1, 120) i`, n.id, day)
	check(v.want(200, v.super, "GET", path, nil), 125, 2, 1, 100)

	// The same access as the tenant itself
	for _, role := range []string{"OPERATOR", "TENANT"} {
		v.want(200, v.admin(role, false, n.id), "GET", path, nil)
		v.want(403, v.admin(role, false, other.id), "GET", path, nil)
	}
	v.want(403, v.keys.UserToken(t), "GET", path, nil)
	check(v.want(200, v.super, "GET", "/tenants/"+other.id.String()+"/broker-tree", nil), 0, 0, 0, 0)
	v.want(404, v.super, "GET", "/tenants/"+uuid.NewString()+"/broker-tree", nil)
	v.want(400, v.super, "GET", "/tenants/nope/broker-tree", nil)
}
