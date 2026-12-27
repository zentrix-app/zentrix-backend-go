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

var categories = []string{"WITHDRAWAL", "COMMISSION", "ACCOUNT", repository.CategoryFeedback, "OTHER"}

func memberActor(c echo.Context) repository.Actor {
	return repository.Actor{Member: caller(c).TenantUserID}
}

func adminActor(c echo.Context) repository.Actor {
	a := adminaccess.From(c)
	return repository.Actor{Admin: a.AdminID, Tenants: a.TenantFilter()}
}

// MyTickets godoc
// @Summary List my support tickets
// @Description Last updated first, without messages.
// @Tags Support
// @Produce json
// @Security BearerAuth
// @Param page query int false "Page (default 1)"
// @Param page_size query int false "Page size (default 50, max 200)"
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Ticket}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Router /support/tickets [get]
func (h *Handler) MyTickets(c echo.Context) error {
	page, size, err := api.Paging(c)
	if err != nil {
		return h.fail(c, err)
	}
	list, total, err := h.repo.MemberTickets(c.Request().Context(), caller(c).TenantUserID, size, (page-1)*size)
	return paged(h, c, page, size, list, total, err)
}

type createTicketBody struct {
	Category  string `json:"category"`
	Subject   string `json:"subject"`
	Body      string `json:"body"`
	Reference string `json:"reference"`
}

// CreateTicket godoc
// @Summary Open a support ticket
// @Description category is WITHDRAWAL, COMMISSION, ACCOUNT, FEEDBACK or OTHER; subject has 1 to 150 characters, body 1 to 4000, the optional reference at most 120. A member may have at most 5 OPEN tickets. FEEDBACK does not count towards them; its own limit is 20 in 24 hours.
// @Tags Support
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body createTicketBody true "Ticket"
// @Success 201 {object} response.ResponseModel{data=repository.Ticket}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 409 {object} response.ResponseModel "too_many_open_tickets"
// @Failure 422 {object} response.ResponseModel "Invalid field, the code names it"
// @Failure 429 {object} response.ResponseModel "too_much_feedback"
// @Router /support/tickets [post]
func (h *Handler) CreateTicket(c echo.Context) error {
	var b createTicketBody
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

type messageBody struct {
	Body string `json:"body"`
}

func (h *Handler) add(c echo.Context, a repository.Actor) error {
	id, err := api.PathID(c, "id")
	if err != nil {
		return h.fail(c, err)
	}
	var b messageBody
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

// MyTicket godoc
// @Summary Get my support ticket
// @Description Includes the messages, oldest first. Admin messages are signed Zentrix, never with the admin's name.
// @Tags Support
// @Produce json
// @Security BearerAuth
// @Param id path string true "Ticket UUID"
// @Success 200 {object} response.ResponseModel{data=repository.Ticket}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Router /support/tickets/{id} [get]
func (h *Handler) MyTicket(c echo.Context) error { return h.get(c, memberActor(c)) }

// AddMessage godoc
// @Summary Add a message to my support ticket
// @Description It reopens an ANSWERED ticket. body has 1 to 4000 characters.
// @Tags Support
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Ticket UUID"
// @Param request body messageBody true "Message"
// @Success 201 {object} response.ResponseModel{data=repository.Ticket}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 409 {object} response.ResponseModel "ticket_closed"
// @Failure 422 {object} response.ResponseModel "invalid_body"
// @Router /support/tickets/{id}/messages [post]
func (h *Handler) AddMessage(c echo.Context) error { return h.add(c, memberActor(c)) }

// CloseTicket godoc
// @Summary Close my support ticket
// @Description A closed ticket cannot be reopened.
// @Tags Support
// @Produce json
// @Security BearerAuth
// @Param id path string true "Ticket UUID"
// @Success 200 {object} response.ResponseModel{data=repository.Ticket}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 409 {object} response.ResponseModel "ticket_closed"
// @Router /support/tickets/{id}/close [post]
func (h *Handler) CloseTicket(c echo.Context) error { return h.close(c, memberActor(c)) }

// ListTickets godoc
// @Summary List support tickets
// @Description OPEN tickets first: WITHDRAWAL and COMMISSION, then the other categories, each with the longest wait on top. The rest follows, last updated first. Only the admin's tenants; without messages.
// @Tags Support
// @Produce json
// @Security BearerAuth
// @Param status query string false "Status" Enums(OPEN, ANSWERED, CLOSED)
// @Param category query string false "Category" Enums(WITHDRAWAL, COMMISSION, ACCOUNT, FEEDBACK, OTHER)
// @Param tenant_id query string false "Only this tenant UUID"
// @Param page query int false "Page (default 1)"
// @Param page_size query int false "Page size (default 50, max 200)"
// @Success 200 {object} response.ResponsePaginationModel{data=[]repository.Ticket}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Router /admin/support/tickets [get]
func (h *Handler) ListTickets(c echo.Context) error {
	f, page, err := adminFilter(c, repository.TicketOpen, repository.TicketAnswered, repository.TicketClosed)
	if err != nil {
		return h.fail(c, err)
	}
	f.Category = strings.ToUpper(c.QueryParam("category"))
	if f.Category != "" && !slices.Contains(categories, f.Category) {
		return h.fail(c, api.BadRequest("category must be one of %s", strings.Join(categories, ", ")))
	}
	list, total, err := h.repo.AdminTickets(c.Request().Context(), f)
	return paged(h, c, page, f.Limit, list, total, err)
}

// GetTicket godoc
// @Summary Get a support ticket
// @Description Includes the messages, oldest first. A ticket outside the admin's tenants is a 404.
// @Tags Support
// @Produce json
// @Security BearerAuth
// @Param id path string true "Ticket UUID"
// @Success 200 {object} response.ResponseModel{data=repository.Ticket}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Router /admin/support/tickets/{id} [get]
func (h *Handler) GetTicket(c echo.Context) error { return h.get(c, adminActor(c)) }

// Reply godoc
// @Summary Reply to a support ticket
// @Description The ticket becomes ANSWERED and the member is notified. body has 1 to 4000 characters.
// @Tags Support
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path string true "Ticket UUID"
// @Param request body messageBody true "Message"
// @Success 201 {object} response.ResponseModel{data=repository.Ticket}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 409 {object} response.ResponseModel "ticket_closed"
// @Failure 422 {object} response.ResponseModel "invalid_body"
// @Router /admin/support/tickets/{id}/messages [post]
func (h *Handler) Reply(c echo.Context) error { return h.add(c, adminActor(c)) }

// AdminCloseTicket godoc
// @Summary Close a support ticket
// @Description A closed ticket cannot be reopened. The member is not notified.
// @Tags Support
// @Produce json
// @Security BearerAuth
// @Param id path string true "Ticket UUID"
// @Success 200 {object} response.ResponseModel{data=repository.Ticket}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel
// @Failure 404 {object} response.ResponseModel
// @Failure 409 {object} response.ResponseModel "ticket_closed"
// @Router /admin/support/tickets/{id}/close [post]
func (h *Handler) AdminCloseTicket(c echo.Context) error { return h.close(c, adminActor(c)) }
