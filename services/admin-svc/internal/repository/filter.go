package repository

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ReportTimeZone buckets daily figures by the operators' calendar day.
const ReportTimeZone = "Asia/Ho_Chi_Minh"

// monthStart is midnight of the 1st of the current month in ReportTimeZone.
const monthStart = `(date_trunc('month', now() AT TIME ZONE '` + ReportTimeZone + `') AT TIME ZONE '` + ReportTimeZone + `')`

// Filter narrows an admin list; zero fields mean "no filter".
type Filter struct {
	TenantID *uuid.UUID
	From     *time.Time
	To       *time.Time // exclusive
	Status   string
	Type     string
	Role     string
	Symbol   string
	Search   string
	// Latest keeps only the newest statement receipt per tenant and day
	Latest bool
	Limit  int
	Offset int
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
