// Package http serves the AI cashflow briefing and chat.
package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/featureflag"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/swaggerdocs"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/useraccess"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/docs"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/insight"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/narrator"
	"github.com/zentrix-app/zentrix-backend-go/services/ai-svc/internal/repository"
)

const (
	defaultPeriod   = "30d"
	maxBodyBytes    = 64 << 10
	maxMessageRunes = 1000
	maxHistoryTurns = 8
	maxHistoryRunes = 500

	DefaultRequestsPerMinute = 20
	DefaultModelCallsPerHour = 30
)

// Narrator phrases computed answers; nil means rule-based text only.
type Narrator interface {
	Briefing(ctx context.Context, language string, facts any, draft narrator.BriefingDraft) (narrator.BriefingDraft, error)
	Chat(ctx context.Context, language string, facts any, draft, question string, history []narrator.Turn) (string, error)
}

type Handler struct {
	db         database.DBTX
	repo       *repository.Repository
	narrator   Narrator
	log        logger.Logger
	requests   *limiter
	modelCalls *limiter
	briefings  *briefingCache
	now        func() time.Time
}

func NewHandler(db database.DBTX, n Narrator, log logger.Logger, perMinute, modelPerHour int) *Handler {
	return &Handler{
		db: db, repo: repository.New(db), narrator: n, log: log, now: time.Now,
		requests: newLimiter(perMinute, time.Minute), modelCalls: newLimiter(modelPerHour, time.Hour),
		briefings: newBriefingCache(),
	}
}

func SetupRoutes(e *echo.Echo, h *Handler, jwtManager *security.JWTManager) {
	swaggerdocs.Mount(e, "ai", docs.Flows)

	g := e.Group("/api/v1/ai/cashflow", middleware.RequireAuth(jwtManager), useraccess.Middleware(h.db))
	g.POST("/briefing", h.Briefing)
	g.POST("/chat", h.Chat)
}

// request ignores the tenant and role fields the frontend also sends: identity comes from the token.
type request struct {
	Period   string          `json:"period"`
	Locale   string          `json:"locale"`
	Message  string          `json:"message"`
	BranchID string          `json:"branch_id"`
	History  []narrator.Turn `json:"history"`
}

// session is one authorized call with its numbers loaded.
type session struct {
	member   uuid.UUID
	req      request
	input    insight.Input
	report   *insight.Report
	language string
}

// Briefing godoc
// @Summary Summarize my cashflow
// @Description Covers the caller and their downline only. Uses period (7d, 30d or 90d, default 30d) and locale (en... for English, otherwise Vietnamese); the other fields are for chat. The backend computes every number; a language model may only rephrase the headline and playbook summaries. product_analysis is null for an F2.
// @Tags Cashflow AI
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body request true "Period and locale"
// @Success 200 {object} response.ResponseModel{data=insight.Briefing}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel "Not an active member account, or the feature is turned off"
// @Failure 429 {object} response.ResponseModel "Too many requests in a minute"
// @Router /ai/cashflow/briefing [post]
func (h *Handler) Briefing(c echo.Context) error {
	s, err := h.open(c)
	if s == nil {
		return err
	}
	b := s.report.Briefing
	h.phraseBriefing(c.Request().Context(), s, &b)
	return response.Success(c, http.StatusOK, "Cashflow briefing", b)
}

// Chat godoc
// @Summary Ask about my cashflow
// @Description message has 1 to 1000 characters; branch_id, when sent, must be a direct branch of the caller. Of history, only the last 8 user and assistant turns are used. period and locale work as in the briefing. The backend computes every number; a language model may only rephrase the answer.
// @Tags Cashflow AI
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body request true "Question and context"
// @Success 200 {object} response.ResponseModel{data=insight.ChatReply}
// @Failure 400 {object} response.ResponseModel
// @Failure 401 {object} response.ResponseModel
// @Failure 403 {object} response.ResponseModel "Not an active member account, or the feature is turned off"
// @Failure 429 {object} response.ResponseModel "Too many requests in a minute"
// @Router /ai/cashflow/chat [post]
func (h *Handler) Chat(c echo.Context) error {
	s, err := h.open(c)
	if s == nil {
		return err
	}
	message := strings.TrimSpace(s.req.Message)
	if message == "" || utf8.RuneCountInString(message) > maxMessageRunes {
		return response.BadRequest(c, "message must have 1 to 1000 characters")
	}
	branch := s.report.FindBranch(s.req.BranchID, message)
	if s.req.BranchID != "" && (branch == nil || branch.ID != s.req.BranchID) {
		return response.BadRequest(c, "branch is not in your network")
	}
	reply := s.report.Reply(message, branch, h.now())
	h.phraseChat(c.Request().Context(), s, message, branch, &reply)
	return response.Success(c, http.StatusOK, "Cashflow answer", reply)
}

// open authorizes the call and loads the viewer's numbers; a nil session means the response is already written.
func (h *Handler) open(c echo.Context) (*session, error) {
	caller, ok := c.Get(middleware.LocalsCaller).(*security.CallerClaims)
	if !ok || caller == nil || caller.IsAdmin || caller.TenantID == uuid.Nil || caller.TenantUserID == uuid.Nil {
		return nil, response.Forbidden(c, "a tenant member account is required")
	}
	if !h.requests.allow(caller.TenantUserID, h.now()) {
		return nil, response.TooManyRequests(c, "too many AI requests, try again in a minute")
	}
	s := &session{member: caller.TenantUserID}
	if err := json.NewDecoder(io.LimitReader(c.Request().Body, maxBodyBytes)).Decode(&s.req); err != nil {
		return nil, response.BadRequest(c, "invalid request body")
	}
	if s.req.Period == "" {
		s.req.Period = defaultPeriod
	}
	if insight.PeriodDays(s.req.Period) == 0 {
		return nil, response.BadRequest(c, "period must be 7d, 30d or 90d")
	}

	ctx := c.Request().Context()
	enabled, err := featureflag.Enabled(ctx, h.db, featureflag.AICashflow, caller.TenantID)
	if err != nil {
		return nil, response.InternalError(c, "could not load cashflow data", err)
	}
	if !enabled {
		return nil, response.Forbidden(c, "AI cashflow is turned off")
	}
	if err := h.load(ctx, caller, s); errors.Is(err, repository.ErrNoMembership) {
		return nil, response.Forbidden(c, "active account not found")
	} else if err != nil {
		return nil, response.InternalError(c, "could not load cashflow data", err)
	}
	return s, nil
}

func (h *Handler) load(ctx context.Context, caller *security.CallerClaims, s *session) error {
	now := h.now().UTC()
	in := insight.Input{Period: s.req.Period, Now: now, English: strings.HasPrefix(strings.ToLower(s.req.Locale), "en")}
	s.language = "Vietnamese"
	if in.English {
		s.language = "English"
	}
	w := repository.Window{
		Previous: insight.PreviousStart(in.Period, now), From: now.AddDate(0, 0, -insight.PeriodDays(in.Period)), Prior: now.AddDate(0, 0, -14), Recent: now.AddDate(0, 0, -7), To: now,
	}
	var err error
	if in.Viewer, err = h.repo.Viewer(ctx, caller.TenantID, caller.TenantUserID, now); err != nil {
		return err
	}
	if in.Balance, err = h.repo.Balance(ctx, in.Viewer); err != nil {
		return err
	}
	if err = h.loadFlows(ctx, &in, w); err != nil {
		return err
	}
	if in.Volumes, err = h.repo.SymbolVolumes(ctx, in.Viewer, w); err != nil {
		return err
	}
	if in.Unlinked, err = h.repo.UnlinkedCount(ctx, in.Viewer); err != nil {
		return err
	}
	if in.FirstCommission, err = h.repo.FirstCommission(ctx, in.Viewer); err != nil {
		return err
	}
	s.input, s.report = in, insight.Build(in)
	return nil
}

// loadFlows reads an agent's commission once and derives the totals per symbol and per branch from it; a trader has no branches.
func (h *Handler) loadFlows(ctx context.Context, in *insight.Input, w repository.Window) (err error) {
	if in.Viewer.Role != repository.RoleF0 && in.Viewer.Role != repository.RoleF1 {
		in.Flows, err = h.repo.SymbolFlows(ctx, in.Viewer, w)
		return err
	}
	if in.Products, err = h.repo.ProductFlows(ctx, in.Viewer, w); err != nil {
		return err
	}
	if in.Branches, err = h.repo.Branches(ctx, in.Viewer, w); err != nil {
		return err
	}
	in.Flows = repository.SumSymbols(in.Products)
	repository.AddViewerFlows(in.Branches, in.Products)
	return nil
}

// phraseBriefing replaces rule-based sentences only; every number field stays the one just computed.
func (h *Handler) phraseBriefing(ctx context.Context, s *session, b *insight.Briefing) {
	if h.narrator == nil {
		return
	}
	m := insight.NewMask(s.input.Branches, s.report.Symbols()).ForViewer(s.input)
	masked := insight.Build(m.Input(s.input))
	facts := masked.Facts(nil)
	draft := narrator.BriefingDraft{Headline: masked.Briefing.Headline, Summaries: map[string]string{}}
	for _, p := range masked.Briefing.Playbook {
		draft.Summaries[p.ID] = p.Summary
	}
	key := briefingKey{s.member, s.input.Period, s.language}
	hash, err := factsHash(facts, draft)
	if err != nil {
		h.log.WithContext(ctx).Warn("ai: briefing falls back to rule-based text", logger.Error(err))
		return
	}
	out, cached := h.briefings.get(key, hash, h.now())
	if !cached {
		if !h.modelCalls.allow(s.member, h.now()) {
			return
		}
		if out, err = h.narrator.Briefing(ctx, s.language, facts, draft); err != nil {
			h.log.WithContext(ctx).Warn("ai: briefing falls back to rule-based text", logger.Error(err))
			return
		}
		h.briefings.put(key, hash, out, h.now())
	}
	b.Headline = m.Restore(out.Headline)
	for i := range b.Playbook {
		b.Playbook[i].Summary = m.Restore(out.Summaries[b.Playbook[i].ID])
	}
}

func (h *Handler) phraseChat(ctx context.Context, s *session, message string, branch *insight.BranchNode, reply *insight.ChatReply) {
	if h.narrator == nil || !h.modelCalls.allow(s.member, h.now()) {
		return
	}
	m := insight.NewMask(s.input.Branches, s.report.Symbols()).ForViewer(s.input)
	masked := insight.Build(m.Input(s.input))
	var focus *insight.BranchNode
	if branch != nil {
		focus = masked.FindBranch(branch.ID, "")
	}
	draft := masked.Reply(message, focus, h.now()).Content
	out, err := h.narrator.Chat(ctx, s.language, masked.Facts(focus), draft, m.Text(message), history(m, s.req.History, message))
	if err != nil {
		h.log.WithContext(ctx).Warn("ai: chat falls back to rule-based text", logger.Error(err))
		return
	}
	reply.Content = m.Restore(out)
}

// history keeps the last few turns, shortened and redacted, without the current question the frontend repeats.
func history(m *insight.Mask, turns []narrator.Turn, message string) []narrator.Turn {
	if n := len(turns); n > 0 && turns[n-1].Role == "user" && strings.TrimSpace(turns[n-1].Content) == message {
		turns = turns[:n-1]
	}
	if len(turns) > maxHistoryTurns {
		turns = turns[len(turns)-maxHistoryTurns:]
	}
	out := []narrator.Turn{}
	for _, t := range turns {
		if t.Role != "user" && t.Role != "assistant" {
			continue
		}
		text := []rune(t.Content)
		if len(text) > maxHistoryRunes {
			text = text[:maxHistoryRunes]
		}
		// A name split by the cut is not a common word, so it is removed as well.
		out = append(out, narrator.Turn{Role: t.Role, Content: m.Text(string(text))})
	}
	return out
}
