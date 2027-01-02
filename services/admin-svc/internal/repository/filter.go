package repository

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

// ReportTimeZone buckets daily figures by the operators' calendar day.
const ReportTimeZone = "Asia/Ho_Chi_Minh"

// monthStart is midnight of the 1st of the current month in ReportTimeZone.
const monthStart = `(date_trunc('month', now() AT TIME ZONE '` + ReportTimeZone + `') AT TIME ZONE '` + ReportTimeZone + `')`

// Filter narrows an admin list; zero fields mean "no filter".
type Filter struct {
	TenantID *uuid.UUID
	// Tenants is the caller's allow list; nil means every tenant, empty means none
	Tenants []uuid.UUID
	From    *time.Time
	To      *time.Time // exclusive
	Status  string
	Type    string
	Role    string
	Symbol  string
	Search  string
	// Latest keeps only the newest statement receipt per tenant and day
	Latest bool
	// Issued keeps only invoices that were sent; a broker must not see a draft, not even one voided later
	Issued bool
	// PlatformFee fills platform_fee_usd; only a super admin may see it
	PlatformFee bool
	Limit       int
	Offset      int
}

// Scope is the tenants a query may touch: the requested one, else the allow list.
func (f Filter) Scope() []uuid.UUID {
	if f.TenantID != nil {
		return []uuid.UUID{*f.TenantID}
	}
	return f.Tenants
}

// inScope is the condition limiting col to the uuid[] in placeholder n; a NULL array matches every tenant.
func inScope(col string, n int) string {
	return fmt.Sprintf("($%[2]d::uuid[] IS NULL OR %[1]s = ANY($%[2]d::uuid[]))", col, n)
}

// memberName is the name this tenant's own identity provider gave the tenant_users row; users.name may come from another tenant.
func memberName(alias string) string {
	return fmt.Sprintf("COALESCE(NULLIF(%[1]s.display_name, ''), %[1]s.external_user_uuid)", alias)
}

// memberEmail is the address this tenant's provider reported last, else the one the person signed up with.
func memberEmail(member, user string) string {
	return fmt.Sprintf("COALESCE(NULLIF(%s.contact_email, ''), %s.email)", member, user)
}

// signedIn is false while the member still has the placeholder address of a client the broker placed.
func signedIn(user string) string {
	return user + ".email NOT LIKE '%" + contracts.UnclaimedEmailDomain + "'"
}

// where collects SQL conditions and their positional args.
type where struct {
	conds []string
	args  []any
}

func (w *where) arg(v any) string {
	w.args = append(w.args, v)
	return fmt.Sprintf("$%d", len(w.args))
}

func (w *where) add(format string, v any) {
	w.conds = append(w.conds, fmt.Sprintf(format, w.arg(v)))
}

// scope limits col to the tenants the filter allows.
func (w *where) scope(col string, f Filter) {
	if ids := f.Scope(); ids != nil {
		w.add(col+" = ANY(%s)", ids)
	}
}

// likeEscaper makes %, _ and \ in a search term match literally.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// search matches any of cols case-insensitively against one shared argument.
func (w *where) search(term string, cols ...string) {
	if term == "" {
		return
	}
	p := w.arg("%" + likeEscaper.Replace(strings.ToLower(term)) + "%")
	parts := make([]string, len(cols))
	for i, c := range cols {
		parts[i] = fmt.Sprintf(`LOWER(COALESCE(%s, '')) LIKE %s ESCAPE '\'`, c, p)
	}
	w.conds = append(w.conds, "("+strings.Join(parts, " OR ")+")")
}

func (w *where) sql() string {
	if len(w.conds) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(w.conds, " AND ")
}

// page appends LIMIT/OFFSET placeholders.
func (w *where) page(f Filter) string {
	return fmt.Sprintf("LIMIT %s OFFSET %s", w.arg(f.Limit), w.arg(f.Offset))
}
