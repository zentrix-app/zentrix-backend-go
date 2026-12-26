package http

import (
	"net/http"
	"slices"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/api"
	"github.com/zentrix-app/zentrix-backend-go/services/compliance-svc/internal/repository"
)

const (
	maxSubject   = 150
	maxMessage   = 4000
	maxReference = 120
)

var categories = []string{"WITHDRAWAL", "COMMISSION", "ACCOUNT", "OTHER"}

func memberActor(c echo.Context) repository.Actor {
	return repository.Actor{Member: caller(c).TenantUserID}
}

func adminActor(c echo.Context) repository.Actor {
	a := adminaccess.From(c)
	return repository.Actor{Admin: a.AdminID, Tenants: a.TenantFilter()}
}

// MyTickets handles GET /api/v1/support/tickets
func (h *Handler) MyTickets(c echo.Context) error {
	page, size, err := api.Paging(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.MemberTickets(c.Request().Context(), caller(c).TenantUserID, size, (page-1)*size)
	return paged(h, c, page, size, list, total, err)
}

// CreateTicket handles POST /api/v1/support/tickets
func (h *Handler) CreateTicket(c echo.Context) error {
	var b struct {
		Category  string `json:"category"`
		Subject   string `json:"subject"`
		Body      string `json:"body"`
		Reference string `json:"reference"`
	}
	if err := api.Decode(c, &b, maxBodyBytes); err != nil {
		return h.fail(c, err)
	}
	in := repository.TicketInput{Category: strings.ToUpper(b.Category)}
	if !slices.Contains(categories, in.Category) {
		return h.fail(c, api.Invalid("invalid_category", "category must be one of %s", strings.Join(categories, ", ")))
	}
	var err error
	// The subject is one line: it is repeated in a notice.
	if in.Subject, err = text("subject", strings.Join(strings.Fields(b.Subject), " "), 1, maxSubject); err != nil {
		return h.fail(c, err)
	}
	if in.Body, err = text("body", b.Body, 1, maxMessage); err != nil {
		return h.fail(c, err)
	}
	if in.Reference, err = text("reference", b.Reference, 0, maxReference); err != nil {
		return h.fail(c, err)
	}
	t, err := h.repo.CreateTicket(c.Request().Context(), caller(c).TenantID, caller(c).TenantUserID, in)
	return h.respond(c, http.StatusCreated, t, err)
}

func (h *Handler) get(c echo.Context, a repository.Actor) error {
	id, err := api.PathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	t, err := h.repo.GetTicket(c.Request().Context(), a, id)
	return h.respond(c, http.StatusOK, t, err)
}

func (h *Handler) add(c echo.Context, a repository.Actor) error {
	id, err := api.PathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	var b struct {
		Body string `json:"body"`
	}
	if err := api.Decode(c, &b, maxBodyBytes); err != nil {
		return h.fail(c, err)
	}
	body, err := text("body", b.Body, 1, maxMessage)
	if err != nil {
		return h.fail(c, err)
	}
	t, err := h.repo.AddMessage(c.Request().Context(), a, id, body)
	return h.respond(c, http.StatusCreated, t, err)
}

func (h *Handler) close(c echo.Context, a repository.Actor) error {
	id, err := api.PathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	t, err := h.repo.CloseTicket(c.Request().Context(), a, id)
	return h.respond(c, http.StatusOK, t, err)
}

// MyTicket handles GET /api/v1/support/tickets/:id
func (h *Handler) MyTicket(c echo.Context) error { return h.get(c, memberActor(c)) }

// AddMessage handles POST /api/v1/support/tickets/:id/messages; it reopens an answered ticket.
func (h *Handler) AddMessage(c echo.Context) error { return h.add(c, memberActor(c)) }

// CloseTicket handles POST /api/v1/support/tickets/:id/close
func (h *Handler) CloseTicket(c echo.Context) error { return h.close(c, memberActor(c)) }

// ListTickets handles GET /api/v1/admin/support/tickets?status&tenant_id
func (h *Handler) ListTickets(c echo.Context) error {
	f, page, err := adminFilter(c, repository.TicketOpen, repository.TicketAnswered, repository.TicketClosed)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.AdminTickets(c.Request().Context(), f)
	return paged(h, c, page, f.Limit, list, total, err)
}

// GetTicket handles GET /api/v1/admin/support/tickets/:id
func (h *Handler) GetTicket(c echo.Context) error { return h.get(c, adminActor(c)) }

// Reply handles POST /api/v1/admin/support/tickets/:id/messages
func (h *Handler) Reply(c echo.Context) error { return h.add(c, adminActor(c)) }

// AdminCloseTicket handles POST /api/v1/admin/support/tickets/:id/close
func (h *Handler) AdminCloseTicket(c echo.Context) error { return h.close(c, adminActor(c)) }
