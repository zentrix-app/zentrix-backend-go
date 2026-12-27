package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrTradeNotFound     = errors.New("trade not found")
	ErrTradeAccessDenied = errors.New("access denied: trade does not belong to your scope")
	ErrViewerNotFound    = errors.New("viewer not found")
)

type TradeQueryService interface {
	GetTradeDetail(ctx context.Context, tenantID, viewerTenantUserID uuid.UUID, ticket string) (*dto.TradeDetailResponse, error)
	ListTrades(ctx context.Context, tenantID, viewerTenantUserID uuid.UUID, query dto.TradeListQuery) ([]dto.TradeListItem, response.Pagination, error)
	GetOverviewAnalytics(ctx context.Context, tenantID, viewerTenantUserID uuid.UUID) (*dto.OverviewAnalyticsResponse, error)
}

type adminViewerKey struct{}

// WithAdminViewer marks a read an admin makes through a member's scope: list rebates stay gross and an inactive member is still readable.
func WithAdminViewer(ctx context.Context) context.Context {
	return context.WithValue(ctx, adminViewerKey{}, true)
}

func isAdminViewer(ctx context.Context) bool {
	admin, _ := ctx.Value(adminViewerKey{}).(bool)
	return admin
}

type tradeQueryService struct {
	txRepo         repository.TransactionRepository
	commRepo       repository.CommissionRepository
	tenantUserRepo repository.TenantUserRepository
	agreementRepo  repository.AgreementRepository
	walletRepo     repository.WalletRepository
}

func NewTradeQueryService(
	txRepo repository.TransactionRepository,
	commRepo repository.CommissionRepository,
	tenantUserRepo repository.TenantUserRepository,
	agreementRepo repository.AgreementRepository,
	walletRepo repository.WalletRepository,
) TradeQueryService {
	return &tradeQueryService{
		txRepo:         txRepo,
		commRepo:       commRepo,
		tenantUserRepo: tenantUserRepo,
		agreementRepo:  agreementRepo,
		walletRepo:     walletRepo,
	}
}

func (s *tradeQueryService) GetTradeDetail(ctx context.Context, tenantID, viewerTenantUserID uuid.UUID, ticket string) (*dto.TradeDetailResponse, error) {
	viewer, err := s.findViewer(ctx, tenantID, viewerTenantUserID)
	if err != nil {
		return nil, err
	}

	trade, err := s.txRepo.FindByExternalID(ctx, tenantID, ticket)
	if err != nil {
		return nil, ErrTradeNotFound
	}

	commissions, err := s.commRepo.FindByTransactionID(ctx, trade.ID)
	if err != nil {
		return nil, fmt.Errorf("find commissions: %w", err)
	}
	if !s.mayOpenTrade(ctx, viewer, trade, commissions) {
		return nil, ErrTradeAccessDenied
	}

	clawbacks, err := s.txRepo.ListClawbacks(ctx, tenantID, trade.ID)
	if err != nil {
		return nil, fmt.Errorf("find clawbacks: %w", err)
	}
	recalledFrom := make(map[uuid.UUID]decimal.Decimal, len(commissions))
	for _, cb := range clawbacks {
		comms, err := s.commRepo.FindByTransactionID(ctx, cb.ID)
		if err != nil {
			return nil, fmt.Errorf("find clawback commissions: %w", err)
		}
		for _, c := range comms {
			recalledFrom[c.BeneficiaryTenantUserID] = recalledFrom[c.BeneficiaryTenantUserID].Add(c.CommissionAmount.Abs())
		}
	}

	mt5Account, _ := s.txRepo.GetTradingAccountNumber(ctx, trade.TradingAccountID)
	if mt5Account == "" {
		mt5Account = viewer.AccountNumber
	}
	_, brokerName, err := s.txRepo.GetBroker(ctx, trade.TenantID)
	if err != nil {
		return nil, fmt.Errorf("find broker: %w", err)
	}

	resp := &dto.TradeDetailResponse{
		Ticket:      trade.ExternalTransactionID,
		Symbol:      trade.Symbol,
		Volume:      trade.Lots,
		MT5Account:  mt5Account,
		Broker:      brokerName,
		Currency:    contracts.CurrencyUSD, // every amount here is already converted
		ClosedAt:    trade.CloseTime,
		StatementAt: trade.CloseTime,
	}
	resp.Status, resp.Clawback = clawbackSummary(trade, clawbacks)
	recipients := s.tradeRecipients(ctx, viewer.ID, trade, commissions, recalledFrom)

	switch viewer.Role {
	case entity.RoleF0:
		showExchange(resp, trade, commissions, recipients)
	case entity.RoleF1:
		showBranch(resp, commissions, recipients)
	case entity.RoleF2:
		balance, err := s.availableBalance(ctx, tenantID, viewer.ID)
		if err != nil {
			return nil, err
		}
		showOwn(resp, viewer.ID, recipients, balance)
	}
	return resp, nil
}

// mayOpenTrade applies user-spec §1: F0 any trade, F1 one that paid him or that his branch closed since linking, F2 his own.
func (s *tradeQueryService) mayOpenTrade(ctx context.Context, viewer *entity.TenantUser, trade *entity.Transaction, commissions []*entity.CommissionTransaction) bool {
	switch viewer.Role {
	case entity.RoleF0:
		return true
	case entity.RoleF1:
		if slices.ContainsFunc(commissions, func(c *entity.CommissionTransaction) bool { return c.BeneficiaryTenantUserID == viewer.ID }) {
			return true
		}
		if trade.TenantUserID == nil {
			return false
		}
		trader, err := s.tenantUserRepo.FindByID(ctx, *trade.TenantUserID)
		return err == nil && strings.Contains(trader.TreePath, viewer.ID.String()) &&
			(trader.ID == viewer.ID || isAdminViewer(ctx) || closedSinceLink(trade, trader))
	case entity.RoleF2:
		return trade.TenantUserID != nil && *trade.TenantUserID == viewer.ID
	}
	return false
}

// clawbackSummary sums up every recall of a trade; clawbacks come oldest first.
func clawbackSummary(trade *entity.Transaction, clawbacks []*entity.Transaction) (status string, summary *dto.TradeClawbackDTO) {
	if len(clawbacks) == 0 {
		return "settled", nil
	}
	recalled := decimal.Zero
	for _, cb := range clawbacks {
		recalled = recalled.Add(cb.RebateUsd.Abs())
	}
	latest := clawbacks[len(clawbacks)-1]
	summary = &dto.TradeClawbackDTO{
		RatePercent: percentOf(recalled, trade.RebateUsd),
		Amount:      recalled,
		Reference:   latest.ExternalTransactionID,
		At:          latest.CloseTime,
	}
	if latest.ClawbackReason != nil {
		summary.Reason = *latest.ClawbackReason
	}
	if recalled.GreaterThanOrEqual(trade.RebateUsd) {
		return "fullClawback", summary
	}
	return "partialClawback", summary
}

// tradeRecipients lists who the trade paid, F0 first.
func (s *tradeQueryService) tradeRecipients(
	ctx context.Context,
	viewerID uuid.UUID,
	trade *entity.Transaction,
	commissions []*entity.CommissionTransaction,
	recalledFrom map[uuid.UUID]decimal.Decimal,
) []dto.TradeRecipientDTO {
	recipients := make([]dto.TradeRecipientDTO, 0, len(commissions))
	for i, level := range []string{entity.RoleF0, entity.RoleF1, entity.RoleF2} {
		for _, c := range commissions {
			if c.Role != level {
				continue
			}
			name := "Member"
			if u, err := s.tenantUserRepo.FindByID(ctx, c.BeneficiaryTenantUserID); err == nil && u.UserName != "" {
				name = u.UserName
			}
			role := "agent"
			if c.BeneficiaryTenantUserID == viewerID {
				role = "self"
			} else if level == entity.RoleF2 {
				role = "trader"
			}
			recipients = append(recipients, dto.TradeRecipientDTO{
				ID:           c.BeneficiaryTenantUserID.String(),
				Name:         name,
				ShortName:    shortName(name),
				Initials:     dto.Initials(name),
				AvatarTone:   i + 1,
				Level:        level,
				Role:         role,
				SharePercent: percentOf(c.CommissionAmount, trade.RebateUsd),
				Original:     c.CommissionAmount,
				Clawback:     recalledFrom[c.BeneficiaryTenantUserID],
			})
		}
	}
	return recipients
}

// usedRates are the rates of a trade; they stay nil when it was not split.
func usedRates(commissions []*entity.CommissionTransaction) (r1, r2 *decimal.Decimal) {
	for _, c := range commissions {
		if c.R1Used != nil {
			r1 = c.R1Used
		}
		if c.R2Used != nil {
			r2 = c.R2Used
		}
	}
	return r1, r2
}

func showExchange(resp *dto.TradeDetailResponse, trade *entity.Transaction, commissions []*entity.CommissionTransaction, recipients []dto.TradeRecipientDTO) {
	resp.Scope = "exchange"
	resp.Commission = &trade.RebateUsd
	resp.Recipients = recipients
	if r1, r2 := usedRates(commissions); r1 != nil {
		resp.SplitRates = &dto.SplitRatesDTO{R1: r1, R2: r2}
	}
}

// showBranch leaves out the F0, unless the viewer was the F0 himself then. Percentages are of the branch amount: a share of
// the gross rebate would give away the F0's cut.
func showBranch(resp *dto.TradeDetailResponse, commissions []*entity.CommissionTransaction, recipients []dto.TradeRecipientDTO) {
	branch := slices.DeleteFunc(recipients, func(r dto.TradeRecipientDTO) bool { return r.Level == entity.RoleF0 && r.Role != "self" })
	total, recalled := decimal.Zero, decimal.Zero
	for _, r := range branch {
		total, recalled = total.Add(r.Original), recalled.Add(r.Clawback)
	}
	for i := range branch {
		branch[i].SharePercent = percentOf(branch[i].Original, total)
	}
	resp.Scope = "branch"
	resp.BranchAmount = &total
	_, resp.TraderRate = usedRates(commissions)
	resp.Recipients = branch
	if resp.Clawback != nil {
		resp.Clawback.Amount = recalled
	}
}

func showOwn(resp *dto.TradeDetailResponse, viewerID uuid.UUID, recipients []dto.TradeRecipientDTO, balance decimal.Decimal) {
	var own dto.TradeRecipientDTO
	if i := slices.IndexFunc(recipients, func(r dto.TradeRecipientDTO) bool { return r.ID == viewerID.String() }); i >= 0 {
		own = recipients[i]
	}
	resp.Scope = "own"
	resp.Rebate, resp.RebateClawback = &own.Original, &own.Clawback
	resp.BalanceAfterClawback = &balance
	if resp.Clawback != nil {
		resp.Clawback.Amount = own.Clawback
	}
}

// percentOf is zero when there is no whole.
func percentOf(part, whole decimal.Decimal) decimal.Decimal {
	if whole.IsZero() {
		return decimal.Zero
	}
	return part.Div(whole).Mul(entity.Hundred).Round(2)
}

func (s *tradeQueryService) ListTrades(ctx context.Context, tenantID, viewerTenantUserID uuid.UUID, query dto.TradeListQuery) ([]dto.TradeListItem, response.Pagination, error) {
	limit, offset, page, pageSize := resolveQueryPagination(query.Page, query.PageSize, query.Limit, query.Offset, query.HasPage)

	viewer, err := s.findViewer(ctx, tenantID, viewerTenantUserID)
	if err != nil {
		return nil, response.Pagination{}, err
	}

	scope, err := s.resolveTradeScope(ctx, viewer)
	if err != nil {
		return nil, response.Pagination{}, err
	}

	filter := repository.TransactionListFilter{
		Type:     query.Type,
		Status:   query.Status,
		Symbol:   query.Symbol,
		Search:   query.Search,
		TraderID: query.TraderID,
		AgentID:  query.AgentID,
		Account:  query.Account,
		From:     query.From,
		To:       query.To,
	}
	if viewer.Role == entity.RoleF1 && !isAdminViewer(ctx) {
		filter.BranchViewer = &viewer.ID
	}

	rows, totalItems, err := s.txRepo.ListTradesFiltered(ctx, tenantID, scope.userIDs, scope.tenantWide, filter, limit, offset)
	if err != nil {
		return nil, response.Pagination{}, err
	}

	// Below F0 a viewer gets their branch's slices, and 0 while a trade has none; never the gross rebate.
	showGross := scope.tenantWide || isAdminViewer(ctx)
	var shares map[uuid.UUID]decimal.Decimal
	if !showGross {
		ids := make([]uuid.UUID, len(rows))
		for i, row := range rows {
			ids[i] = row.Transaction.ID
		}
		if shares, err = s.commRepo.SumSlices(ctx, viewer.ID, ids, scope.userIDs); err != nil {
			return nil, response.Pagination{}, fmt.Errorf("sum commission slices: %w", err)
		}
	}

	items := make([]dto.TradeListItem, 0, len(rows))
	for _, row := range rows {
		tx := row.Transaction
		rebate := shares[tx.ID]
		if showGross {
			rebate = tx.RebateUsd
		}
		items = append(items, dto.TradeListItem{
			Ticket:               tx.ExternalTransactionID,
			Symbol:               tx.Symbol,
			Lots:                 tx.Lots,
			Type:                 tx.Type,
			RebateUSD:            rebate,
			Status:               tx.Status,
			CloseTime:            tx.CloseTime,
			TradingAccountNumber: row.TradingAccountNumber,
			TenantUserID:         tx.TenantUserID,
		})
	}

	pagination := response.NewPagination(page, pageSize, totalItems)
	pagination.Offset = offset
	return items, pagination, nil
}

func resolveQueryPagination(page, pageSize, limit, offset int, hasPage bool) (outLimit, outOffset, outPage, outPageSize int) {
	if hasPage {
		if page < 1 {
			page = 1
		}
		pageSize, _ = response.NormalizeLimitOffset(pageSize, 0, 20, 100)
		return pageSize, (page - 1) * pageSize, page, pageSize
	}
	limit, offset = response.NormalizeLimitOffset(limit, offset, 20, 100)
	page = (offset / limit) + 1
	return limit, offset, page, limit
}

func (s *tradeQueryService) GetOverviewAnalytics(ctx context.Context, tenantID, viewerTenantUserID uuid.UUID) (*dto.OverviewAnalyticsResponse, error) {
	viewer, err := s.findViewer(ctx, tenantID, viewerTenantUserID)
	if err != nil {
		return nil, err
	}
	scope, err := s.resolveTradeScope(ctx, viewer)
	if err != nil {
		return nil, err
	}

	// Available balance
	availableBal, err := s.availableBalance(ctx, tenantID, viewer.ID)
	if err != nil {
		return nil, err
	}

	f1s, f2s, err := s.downline(ctx, viewer, scope)
	if err != nil {
		return nil, err
	}

	accumulatedCommission, err := s.commRepo.GetAccumulatedCommission(ctx, tenantID, viewer.ID)
	if err != nil {
		return nil, fmt.Errorf("sum commission: %w", err)
	}

	// 30-day period volume & profit comparisons
	now := time.Now().UTC()
	since30 := now.AddDate(0, 0, -30)
	prevSince30 := now.AddDate(0, 0, -60)

	// Volume and clawbacks only from the viewer's own scope (user-spec §1)
	totalVol, err := s.scopedVolumeSum(ctx, tenantID, viewer.ID, scope, since30, now)
	if err != nil {
		return nil, fmt.Errorf("sum volume: %w", err)
	}
	prevVol, err := s.scopedVolumeSum(ctx, tenantID, viewer.ID, scope, prevSince30, since30)
	if err != nil {
		return nil, fmt.Errorf("sum previous volume: %w", err)
	}
	curProfit, err := s.commRepo.GetPeriodCommissionSum(ctx, tenantID, viewer.ID, since30, now)
	if err != nil {
		return nil, fmt.Errorf("sum period commission: %w", err)
	}
	prevProfit, err := s.commRepo.GetPeriodCommissionSum(ctx, tenantID, viewer.ID, prevSince30, since30)
	if err != nil {
		return nil, fmt.Errorf("sum previous commission: %w", err)
	}

	brokerCode, brokerName, err := s.txRepo.GetBroker(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("find broker: %w", err)
	}
	fillColor := fmt.Sprintf("var(--color-%s, var(--color-primary, #00FF7F))", strings.ToLower(brokerCode))

	out := &dto.OverviewAnalyticsResponse{
		Metrics: dto.OverviewMetricsDTO{
			TotalVolume:           totalVol,
			TotalVolumeChangePct:  changePercent(totalVol, prevVol),
			ActualProfit:          curProfit,
			ActualProfitChangePct: changePercent(curProfit, prevProfit),
			AccumulatedCommission: accumulatedCommission,
			F1MembersCount:        len(f1s),
			F2MembersCount:        len(f2s),
			AvailableBalance:      availableBal,
		},
		ProfitByExchange: []dto.ExchangeMetricItem{{Name: brokerName, Value: decimal.NewFromInt(100), Fill: fillColor}},
		VolumeByExchange: []dto.ExchangeMetricItem{{Exchange: brokerName, Volume: totalVol, Fill: fillColor}},
	}
	if out.Commission, err = s.commissionSummary(ctx, tenantID, viewer.ID, now); err != nil {
		return nil, err
	}
	switch viewer.Role {
	case entity.RoleF0:
		err = s.addF0Reports(ctx, viewer, f1s, f2s, since30, now, out)
	case entity.RoleF1:
		err = s.addF1Reports(ctx, viewer, f2s, now, out)
	}
	if err != nil {
		return nil, err
	}
	if err := s.addClawbackAction(ctx, viewer, scope, out); err != nil {
		return nil, err
	}
	return out, nil
}

// downline lists the F1s of an F0 and the F2s below the viewer.
func (s *tradeQueryService) downline(ctx context.Context, viewer *entity.TenantUser, scope tradeScope) (f1s, f2s []*entity.TenantUser, err error) {
	if viewer.Role != entity.RoleF0 {
		return nil, scope.children, nil
	}
	if f1s, err = s.tenantUserRepo.FindChildren(ctx, viewer.ID); err != nil {
		return nil, nil, fmt.Errorf("find F1s: %w", err)
	}
	if len(f1s) == 0 {
		return nil, nil, nil
	}
	if f2s, err = s.tenantUserRepo.FindChildrenByParentIDs(ctx, memberIDs(f1s)); err != nil {
		return nil, nil, fmt.Errorf("find F2s: %w", err)
	}
	return f1s, f2s, nil
}

func memberIDs(members []*entity.TenantUser) []uuid.UUID {
	ids := make([]uuid.UUID, len(members))
	for i, m := range members {
		ids[i] = m.ID
	}
	return ids
}

// commissionSummary compares each of the last 8 days with the same date one month before.
func (s *tradeQueryService) commissionSummary(ctx context.Context, tenantID, viewerID uuid.UUID, now time.Time) (*dto.CommissionSummaryDTO, error) {
	const days = 8
	since := now.AddDate(0, 0, 1-days).Truncate(24 * time.Hour)
	// One month before a date is never more than 31 days back.
	sums, err := s.commRepo.GetDailyCommissionSums(ctx, tenantID, viewerID, since.AddDate(0, 0, -31))
	if err != nil {
		return nil, fmt.Errorf("sum daily commission: %w", err)
	}

	points := make([]dto.CommissionPointDTO, days)
	total, previousTotal := decimal.Zero, decimal.Zero
	for i := range points {
		day := since.AddDate(0, 0, i)
		previousDay := day.AddDate(0, -1, 0)
		points[i] = dto.CommissionPointDTO{
			Date:          day.Format("02/01"),
			Weekday:       strings.ToLower(day.Format("Mon")),
			Value:         sums[day.Format(time.DateOnly)],
			PreviousDate:  previousDay.Format("02/01"),
			PreviousValue: sums[previousDay.Format(time.DateOnly)],
			IsToday:       i == days-1,
		}
		total, previousTotal = total.Add(points[i].Value), previousTotal.Add(points[i].PreviousValue)
	}

	chartMax := decimal.NewFromInt(800)
	if total.GreaterThan(decimal.NewFromInt(2000)) {
		chartMax = decimal.NewFromInt(1000)
	}
	return &dto.CommissionSummaryDTO{
		Total:     total,
		Currency:  contracts.CurrencyUSD,
		ChangePct: changePercent(total, previousTotal),
		Today:     points[days-1].Value,
		AvgPerDay: total.Div(decimal.NewFromInt(days)).Round(2),
		Points:    points,
		ChartMax:  &chartMax,
	}, nil
}

func (s *tradeQueryService) addF0Reports(ctx context.Context, f0 *entity.TenantUser, f1s, f2s []*entity.TenantUser, since, now time.Time, out *dto.OverviewAnalyticsResponse) (err error) {
	if out.Network, err = s.txRepo.GetNetworkReport(ctx, f0.TenantID, since, now); err != nil {
		return fmt.Errorf("network report: %w", err)
	}
	if out.TopAgents, err = s.topAgents(ctx, f0, f1s, f2s, now); err != nil {
		return fmt.Errorf("top agents: %w", err)
	}
	if out.Split, err = s.commRepo.GetCommissionSplitF0(ctx, f0.TenantID, f0.ID); err != nil {
		return fmt.Errorf("commission split: %w", err)
	}
	unlinked, err := s.commRepo.GetUnlinkedCount(ctx, f0.TenantID)
	if err != nil {
		return fmt.Errorf("count unlinked: %w", err)
	}
	keepAll := entity.Hundred
	out.Actions = append(out.Actions, dto.ActionItemDTO{ID: "unlinked", Kind: "unlinked", Count: unlinked, KeepPct: &keepAll})
	return nil
}

// topAgents ranks the F1s by what the F0 earned from their traders since those linked; an F1's own trades are left out.
func (s *tradeQueryService) topAgents(ctx context.Context, f0 *entity.TenantUser, f1s, f2s []*entity.TenantUser, now time.Time) ([]dto.TopAgentDTO, error) {
	incomes, err := s.tenantUserRepo.IncomeFrom(ctx, f0, f2s)
	if err != nil {
		return nil, err
	}
	rates, err := s.agreementRepo.RatesInForce(ctx, f0.TenantID, []uuid.UUID{f0.ID}, now)
	if err != nil {
		return nil, err
	}
	branches := make(map[uuid.UUID]repository.TradeIncome, len(f1s))
	for _, f2 := range f2s {
		branch, in := branches[*f2.ParentTenantUserID], incomes[f2.ID]
		branch.Lots, branch.Commission = branch.Lots.Add(in.Lots), branch.Commission.Add(in.Commission)
		branches[*f2.ParentTenantUserID] = branch
	}
	agents := make([]dto.TopAgentDTO, len(f1s))
	for i, f1 := range f1s {
		agents[i] = dto.TopAgentDTO{ID: f1.ID.String(), Name: f1.UserName, Initials: dto.Initials(f1.UserName), Lots: branches[f1.ID].Lots, KeepAmount: branches[f1.ID].Commission}
		if rate, ok := rates.R1[f1.ID]; ok {
			agents[i].R1Rate = &rate
		}
	}
	slices.SortStableFunc(agents, func(a, b dto.TopAgentDTO) int { return b.KeepAmount.Cmp(a.KeepAmount) })
	for i := range agents {
		agents[i].Tone = i%5 + 1
	}
	return agents, nil
}

// topTraders ranks an F1's traders by their lots since they linked.
func (s *tradeQueryService) topTraders(ctx context.Context, f1 *entity.TenantUser, f2s []*entity.TenantUser, earned map[uuid.UUID]decimal.Decimal, now time.Time) ([]dto.TopTraderDTO, error) {
	incomes, err := s.tenantUserRepo.IncomeFrom(ctx, f1, f2s)
	if err != nil {
		return nil, err
	}
	traders := make([]dto.TopTraderDTO, len(f2s))
	for i, f2 := range f2s {
		traders[i] = dto.TopTraderDTO{
			ID: f2.ID.String(), Name: f2.UserName, Initials: dto.Initials(f2.UserName),
			Lots: incomes[f2.ID].Lots, TraderAmount: earned[f2.ID], KeepAmount: incomes[f2.ID].Commission,
			IsNew: !f2.CreatedAt.Before(now.AddDate(0, 0, -30)),
		}
	}
	slices.SortStableFunc(traders, func(a, b dto.TopTraderDTO) int { return b.Lots.Cmp(a.Lots) })
	for i := range traders {
		traders[i].Tone = i%5 + 1
	}
	return traders, nil
}

// splitF1 compares the F1's own commission with what his F2s earned since linking to him.
func (s *tradeQueryService) splitF1(ctx context.Context, f1 *entity.TenantUser, own decimal.Decimal, earned map[uuid.UUID]decimal.Decimal, now time.Time) (*dto.CommissionSplitDTO, error) {
	rates, err := s.agreementRepo.RatesInForce(ctx, f1.TenantID, []uuid.UUID{f1.ID}, now)
	if err != nil {
		return nil, err
	}
	ticket, err := s.txRepo.GetLatestDownlineTicket(ctx, f1.TenantID, f1.ID)
	if err != nil {
		return nil, err
	}
	traders := decimal.Zero
	for _, amount := range earned {
		traders = traders.Add(amount)
	}
	total := own.Add(traders)
	share := func(part decimal.Decimal) decimal.Decimal {
		if total.IsZero() {
			return decimal.Zero
		}
		return part.Div(total).Mul(entity.Hundred).Round(1)
	}
	split := &dto.CommissionSplitDTO{
		Total:        total,
		Currency:     contracts.CurrencyUSD,
		SampleTicket: ticket,
		You:          dto.SplitPartDTO{Amount: own, Pct: share(own)},
		Traders:      &dto.SplitPartDTO{Count: len(earned), Amount: traders, Pct: share(traders)},
	}
	if rate, ok := rates.R2[f1.ID]; ok {
		split.R2Rate = &rate
	}
	return split, nil
}

func (s *tradeQueryService) addF1Reports(ctx context.Context, f1 *entity.TenantUser, f2s []*entity.TenantUser, now time.Time, out *dto.OverviewAnalyticsResponse) error {
	earned, err := s.commRepo.GetEarnedSinceLink(ctx, memberIDs(f2s))
	if err != nil {
		return fmt.Errorf("sum trader commission: %w", err)
	}
	if out.TopTraders, err = s.topTraders(ctx, f1, f2s, earned, now); err != nil {
		return fmt.Errorf("top traders: %w", err)
	}
	if out.Split, err = s.splitF1(ctx, f1, out.Metrics.AccumulatedCommission, earned, now); err != nil {
		return fmt.Errorf("commission split: %w", err)
	}
	linkedNow := linkedInMonth(f2s, now)
	invite := dto.ActionItemDTO{ID: "invite", Kind: "invite", LinkedThisMonth: &linkedNow}
	if f1.ReferralCode != nil {
		invite.Code = *f1.ReferralCode
	}
	out.Actions = append(out.Actions, invite)
	return nil
}

// addClawbackAction points at the latest recall with what the viewer's scope lost.
func (s *tradeQueryService) addClawbackAction(ctx context.Context, viewer *entity.TenantUser, scope tradeScope, out *dto.OverviewAnalyticsResponse) error {
	clawback, err := s.latestClawback(ctx, viewer, scope)
	if errors.Is(err, repository.ErrTransactionNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find latest clawback: %w", err)
	}
	amount := clawback.RebateUsd
	if !scope.tenantWide {
		shares, err := s.commRepo.SumSlices(ctx, viewer.ID, []uuid.UUID{clawback.ID}, scope.userIDs)
		if err != nil {
			return fmt.Errorf("sum clawback shares: %w", err)
		}
		amount = shares[clawback.ID]
	}
	out.Actions = append(out.Actions, dto.ActionItemDTO{
		ID:       "clawback-" + clawback.ExternalTransactionID,
		Kind:     "clawback",
		Amount:   &amount,
		Currency: contracts.CurrencyUSD,
		Ticket:   clawback.ExternalTransactionID,
	})
	return nil
}

// availableBalance is zero for a member who has no wallet account yet.
func (s *tradeQueryService) availableBalance(ctx context.Context, tenantID, tenantUserID uuid.UUID) (decimal.Decimal, error) {
	acc, err := s.walletRepo.FindByTenantUser(ctx, tenantID, tenantUserID, "USD")
	if errors.Is(err, repository.ErrWalletNotFound) {
		return decimal.Zero, nil
	}
	if err != nil {
		return decimal.Zero, fmt.Errorf("find wallet: %w", err)
	}
	return acc.AvailableBalance, nil
}

// changePercent is nil when the previous period gives nothing to compare with.
func changePercent(current, previous decimal.Decimal) *decimal.Decimal {
	if !previous.IsPositive() {
		return nil
	}
	pct := current.Sub(previous).Div(previous).Mul(entity.Hundred).Round(1)
	return &pct
}

// vietnamTime has no daylight saving, so a fixed zone needs no zone database.
var vietnamTime = time.FixedZone("Asia/Ho_Chi_Minh", 7*60*60)

func linkedInMonth(members []*entity.TenantUser, now time.Time) (n int) {
	year, month, _ := now.In(vietnamTime).Date()
	for _, m := range members {
		if m.LinkedAt == nil {
			continue
		}
		if y, mon, _ := m.LinkedAt.In(vietnamTime).Date(); y == year && mon == month {
			n++
		}
	}
	return n
}

// findViewer loads the viewer; it rejects a membership of another tenant, and an inactive one unless an admin is reading.
func (s *tradeQueryService) findViewer(ctx context.Context, tenantID, viewerTenantUserID uuid.UUID) (*entity.TenantUser, error) {
	viewer, err := s.tenantUserRepo.FindByID(ctx, viewerTenantUserID)
	if err != nil {
		return nil, ErrViewerNotFound
	}
	if viewer.TenantID != tenantID {
		return nil, ErrTradeAccessDenied
	}
	if !isAdminViewer(ctx) {
		active, err := s.tenantUserRepo.IsActive(ctx, viewer.ID)
		if err != nil {
			return nil, fmt.Errorf("check viewer status: %w", err)
		}
		if !active {
			return nil, ErrTradeAccessDenied
		}
	}
	return viewer, nil
}

// tradeScope is whose trades a viewer may aggregate: the whole tenant (F0) or the listed users.
type tradeScope struct {
	tenantWide bool
	userIDs    []uuid.UUID
	children   []*entity.TenantUser // an F1's own F2s
}

// resolveTradeScope applies user-spec §1: F0 whole tree, F1 self + own F2s, F2 own trades.
func (s *tradeQueryService) resolveTradeScope(ctx context.Context, viewer *entity.TenantUser) (tradeScope, error) {
	switch viewer.Role {
	case entity.RoleF0:
		return tradeScope{tenantWide: true}, nil
	case entity.RoleF1:
		ids := []uuid.UUID{viewer.ID}
		children, err := s.tenantUserRepo.FindChildren(ctx, viewer.ID)
		if err != nil {
			return tradeScope{}, fmt.Errorf("find F1 children: %w", err)
		}
		for _, c := range children {
			ids = append(ids, c.ID)
		}
		return tradeScope{userIDs: ids, children: children}, nil
	case entity.RoleF2:
		return tradeScope{userIDs: []uuid.UUID{viewer.ID}}, nil
	}
	return tradeScope{}, ErrTradeAccessDenied
}

func (s *tradeQueryService) latestClawback(ctx context.Context, viewer *entity.TenantUser, scope tradeScope) (*entity.Transaction, error) {
	if scope.tenantWide {
		return s.txRepo.GetLatestClawback(ctx, viewer.TenantID)
	}
	return s.txRepo.GetLatestClawbackByUsers(ctx, viewer.TenantID, viewer.ID, scope.userIDs)
}

func (s *tradeQueryService) scopedVolumeSum(ctx context.Context, tenantID, viewerID uuid.UUID, scope tradeScope, from, to time.Time) (decimal.Decimal, error) {
	if scope.tenantWide {
		return s.txRepo.GetPeriodVolumeSum(ctx, tenantID, from, to)
	}
	return s.txRepo.GetPeriodVolumeSumByUsers(ctx, tenantID, viewerID, scope.userIDs, from, to)
}

// closedSinceLink applies user-spec §2: whole seconds, as in calculateTradeSplit.
func closedSinceLink(trade *entity.Transaction, trader *entity.TenantUser) bool {
	return trader.LinkedAt != nil && !trade.CloseTime.Before(trader.LinkedAt.Truncate(time.Second))
}

func shortName(fullName string) string {
	parts := strings.Fields(fullName)
	if len(parts) == 0 {
		return "Member"
	}
	return parts[len(parts)-1]
}
