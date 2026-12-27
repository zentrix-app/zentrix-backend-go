package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
)

// Ticket statuses.
const (
	TicketOpen     = "OPEN"
	TicketAnswered = "ANSWERED"
	TicketClosed   = "CLOSED"

	// CategoryFeedback holds ideas and bug reports, which nobody has to answer before the member sends more.
	CategoryFeedback = "FEEDBACK"

	// maxOpenTickets is how many tickets of one member may wait for an answer at once, feedback aside.
	maxOpenTickets = 5
	// maxDailyFeedback stops spam: feedback one member may send in 24 hours, answered or not.
	maxDailyFeedback = 20

	FromMember = "MEMBER"
	FromAdmin  = "ADMIN"
	// teamName hides which admin wrote to a member.
	teamName = "Zentrix"
)

type Message struct {
	ID         uuid.UUID `json:"id"`
	From       string    `json:"from"`
	AuthorName string    `json:"author_name"`
	Body       string    `json:"body"`
	CreatedAt  time.Time `json:"created_at"`
}

type Ticket struct {
	ID           uuid.UUID `json:"id"`
	TenantID     uuid.UUID `json:"tenant_id"`
	TenantCode   string    `json:"tenant_code"`
	TenantUserID uuid.UUID `json:"tenant_user_id"`
	MemberName   string    `json:"member_name"`
	Category     string    `json:"category"`
	Subject      string    `json:"subject"`
	Status       string    `json:"status"`
	Reference    string    `json:"reference"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	// Messages is absent from lists.
	Messages []Message `json:"messages,omitempty"`
}

const queryTickets = `
SELECT s.id, s.tenant_id, t.code, s.tenant_user_id, ` + memberName + `, s.category, s.subject, s.status, s.reference, s.created_at, s.updated_at
FROM support_tickets s JOIN tenants t ON t.id = s.tenant_id JOIN tenant_users tu ON tu.id = s.tenant_user_id`

func scanTicket(row pgx.CollectableRow) (Ticket, error) {
	var t Ticket
	err := row.Scan(&t.ID, &t.TenantID, &t.TenantCode, &t.TenantUserID, &t.MemberName, &t.Category, &t.Subject, &t.Status, &t.Reference, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

// Actor is who acts on a ticket: the member who owns it, or an admin limited to Tenants (nil means every tenant).
type Actor struct {
	Member  uuid.UUID
	Admin   uuid.UUID
	Tenants []uuid.UUID
}

func (a Actor) isAdmin() bool { return a.Admin != uuid.Nil }

// ticket loads one the actor may see; anyone else's looks like it does not exist.
func (r *Repository) ticket(ctx context.Context, a Actor, id uuid.UUID, lock string) (*Ticket, error) {
	if a.isAdmin() {
		return one(ctx, r, queryTickets+` WHERE s.id = $1 AND ($2::uuid[] IS NULL OR s.tenant_id = ANY($2::uuid[]))`+lock, []any{id, a.Tenants}, scanTicket)
	}
	return one(ctx, r, queryTickets+` WHERE s.id = $1 AND s.tenant_user_id = $2`+lock, []any{id, a.Member}, scanTicket)
}

// GetTicket returns the ticket with its messages, oldest first.
func (r *Repository) GetTicket(ctx context.Context, a Actor, id uuid.UUID) (*Ticket, error) {
	t, err := r.ticket(ctx, a, id, "")
	if err != nil {
		return nil, err
	}
	t.Messages, err = collect(ctx, r, `SELECT m.id, m.admin_id IS NOT NULL, COALESCE(NULLIF(ad.name, ''), ad.email, ''), m.body, m.created_at
		FROM support_messages m LEFT JOIN admins ad ON ad.id = m.admin_id WHERE m.ticket_id = $1 ORDER BY m.created_at, m.id`, []any{id},
		func(row pgx.CollectableRow) (Message, error) {
			var m Message
			var byAdmin bool
			err := row.Scan(&m.ID, &byAdmin, &m.AuthorName, &m.Body, &m.CreatedAt)
			switch {
			case !byAdmin:
				m.From, m.AuthorName = FromMember, t.MemberName
			case a.isAdmin():
				m.From = FromAdmin
			default:
				m.From, m.AuthorName = FromAdmin, teamName
			}
			return m, err
		})
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (r *Repository) tickets(ctx context.Context, where, order string, args []any, limit, offset int) ([]Ticket, int64, error) {
	n := len(args)
	list, err := collect(ctx, r, queryTickets+where+order+fmt.Sprintf(" LIMIT $%d OFFSET $%d", n+1, n+2), append(args[:n:n], limit, offset), scanTicket)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	err = r.db.QueryRow(ctx, `SELECT COUNT(*) FROM support_tickets s`+where, args...).Scan(&total)
	return list, total, err
}

func (r *Repository) MemberTickets(ctx context.Context, member uuid.UUID, limit, offset int) ([]Ticket, int64, error) {
	return r.tickets(ctx, ` WHERE s.tenant_user_id = $1`, ` ORDER BY s.updated_at DESC, s.id`, []any{member}, limit, offset)
}

// AdminTickets puts tickets waiting for an answer first: those about money, then the rest, each with the longest wait on top.
func (r *Repository) AdminTickets(ctx context.Context, f Filter) ([]Ticket, int64, error) {
	return r.tickets(ctx, ` WHERE ($1::uuid[] IS NULL OR s.tenant_id = ANY($1::uuid[])) AND ($2 = '' OR s.status = $2) AND ($3 = '' OR s.category = $3)`,
		` ORDER BY s.status <> 'OPEN', s.status = 'OPEN' AND s.category NOT IN ('WITHDRAWAL', 'COMMISSION'),
			CASE WHEN s.status = 'OPEN' THEN s.updated_at END, s.updated_at DESC, s.id`,
		[]any{f.Tenants, f.Status, f.Category}, f.Limit, f.Offset)
}

// TicketInput is a new ticket.
type TicketInput struct {
	Category  string
	Subject   string
	Body      string
	Reference string
}

func (r *Repository) CreateTicket(ctx context.Context, tenant, member uuid.UUID, in TicketInput) (*Ticket, error) {
	var out *Ticket
	err := r.inTx(ctx, func(ctx context.Context) error {
		// Without the lock, requests sent together would each count the same open tickets.
		if _, err := r.q(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('support-ticket:' || $1::text, 0))`, member.String()); err != nil {
			return err
		}
		var open, feedback int
		if err := r.q(ctx).QueryRow(ctx, `SELECT COUNT(*) FILTER (WHERE status = 'OPEN' AND category <> $2),
			COUNT(*) FILTER (WHERE category = $2 AND created_at > NOW() - INTERVAL '24 hours')
			FROM support_tickets WHERE tenant_user_id = $1`, member, CategoryFeedback).Scan(&open, &feedback); err != nil {
			return err
		}
		if in.Category == CategoryFeedback {
			if feedback >= maxDailyFeedback {
				return errFeedbackCap
			}
		} else if open >= maxOpenTickets {
			return errTooManyOpen
		}
		id := uuid.New()
		if _, err := r.q(ctx).Exec(ctx, `INSERT INTO support_tickets (id, tenant_id, tenant_user_id, category, subject, reference) VALUES ($1, $2, $3, $4, $5, $6)`,
			id, tenant, member, in.Category, in.Subject, in.Reference); err != nil {
			return err
		}
		if err := r.insertMessage(ctx, id, nil, in.Body); err != nil {
			return err
		}
		var err error
		out, err = r.GetTicket(ctx, Actor{Member: member}, id)
		return err
	})
	return out, err
}

func (r *Repository) insertMessage(ctx context.Context, ticket uuid.UUID, admin *uuid.UUID, body string) error {
	_, err := r.q(ctx).Exec(ctx, `INSERT INTO support_messages (ticket_id, admin_id, body) VALUES ($1, $2, $3)`, ticket, admin, body)
	return err
}

// change locks a ticket that is not closed, runs fn and moves it to status.
func (r *Repository) change(ctx context.Context, a Actor, id uuid.UUID, status string, fn func(ctx context.Context, t *Ticket) error) (*Ticket, error) {
	var out *Ticket
	err := r.inTx(ctx, func(ctx context.Context) error {
		t, err := r.ticket(ctx, a, id, " FOR UPDATE OF s")
		if err != nil {
			return err
		}
		if t.Status == TicketClosed {
			return errTicketClosed
		}
		if err := fn(ctx, t); err != nil {
			return err
		}
		if _, err := r.q(ctx).Exec(ctx, `UPDATE support_tickets SET status = $2::varchar, updated_at = NOW(),
			closed_at = CASE WHEN $2::varchar = 'CLOSED' THEN NOW() END WHERE id = $1`, id, status); err != nil {
			return err
		}
		out, err = r.GetTicket(ctx, a, id)
		return err
	})
	return out, err
}

// AddMessage appends to a ticket: a member's message reopens it, an admin's answers it and tells the member.
func (r *Repository) AddMessage(ctx context.Context, a Actor, id uuid.UUID, body string) (*Ticket, error) {
	if !a.isAdmin() {
		return r.change(ctx, a, id, TicketOpen, func(ctx context.Context, _ *Ticket) error { return r.insertMessage(ctx, id, nil, body) })
	}
	return r.change(ctx, a, id, TicketAnswered, func(ctx context.Context, t *Ticket) error {
		if err := r.insertMessage(ctx, id, &a.Admin, body); err != nil {
			return err
		}
		if err := r.notify(ctx, contracts.MemberNotice{TenantID: t.TenantID, TenantUserID: t.TenantUserID, Kind: contracts.NoticeSupportReply,
			Title: "Yêu cầu hỗ trợ có câu trả lời", Message: "Zentrix đã trả lời yêu cầu \"" + t.Subject + "\" của bạn.", Ref: id.String()}); err != nil {
			return err
		}
		return r.auditTicket(ctx, a, "support.reply", t, TicketAnswered)
	})
}

func (r *Repository) CloseTicket(ctx context.Context, a Actor, id uuid.UUID) (*Ticket, error) {
	return r.change(ctx, a, id, TicketClosed, func(ctx context.Context, t *Ticket) error {
		if !a.isAdmin() {
			return nil
		}
		return r.auditTicket(ctx, a, "support.close", t, TicketClosed)
	})
}

func (r *Repository) auditTicket(ctx context.Context, a Actor, action string, t *Ticket, status string) error {
	return r.audit(ctx, a.Admin, t.TenantID, action, adminaccess.CategorySupport, "SUPPORT_TICKET", t.ID,
		map[string]any{"status": t.Status}, map[string]any{"status": status})
}
