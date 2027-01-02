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
	GetEarningsSummary(ctx context.Context, tenantID, viewerTenantUserID uuid.UUID, days int) (*dto.EarningsSummaryResponse, error)
}

type adminViewerKey struct{}

// WithAdminViewer marks a read an admin makes through a member's scope: list rebates stay whole and an inactive member is still readable.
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
	walletRepo     repository.WalletRepository
}

func NewTradeQueryService(
	txRepo repository.TransactionRepository,
	commRepo repository.CommissionRepository,
	tenantUserRepo repository.TenantUserRepository,
	walletRepo repository.WalletRepository,
) TradeQueryService {
	return &tradeQueryService{
		txRepo:         txRepo,
		commRepo:       commRepo,
		tenantUserRepo: tenantUserRepo,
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

	if trade.OriginalTransactionID != nil { // a clawback opens the trade it belongs to
		if trade, err = s.txRepo.FindByID(ctx, *trade.OriginalTransactionID); err != nil {
			return nil, fmt.Errorf("find original trade: %w", err)
		}
	}

	found, err := s.commRepo.FindTradeSlices(ctx, []uuid.UUID{trade.ID})
	if err != nil {
		return nil, fmt.Errorf("find commissions: %w", err)
	}
	paid := found[trade.ID]
	if !s.mayOpenTrade(ctx, viewer, trade, paid) {
		return nil, ErrTradeAccessDenied
	}
	view := viewTrade(viewer, trade, paid)

	clawbacks, err := s.txRepo.ListClawbacks(ctx, tenantID, trade.ID)
	if err != nil {
		return nil, fmt.Errorf("find clawbacks: %w", err)
	}

	mt5Account, _ := s.txRepo.GetTradingAccountNumber(ctx, trade.TradingAccountID)
	_, brokerName, err := s.txRepo.GetBroker(ctx, trade.TenantID)
	if err != nil {
		return nil, fmt.Errorf("find broker: %w", err)
	}

	resp := &dto.TradeDetailResponse{
		TradeViewDTO: view.TradeViewDTO,
		Mine:         dto.TradeDetailMineDTO{TradeMineDTO: view.mine},
		Ticket:       trade.ExternalTransactionID,
		Symbol:       trade.Symbol,
		Volume:       trade.Lots,
		MT5Account:   mt5Account,
		Broker:       brokerName,
		Currency:     contracts.CurrencyUSD, // every amount here is already converted
		ClosedAt:     trade.CloseTime,
		StatementAt:  trade.CreatedAt,
	}
	if own := paidTo(paid.Paid, viewer.ID); own != nil && !own.Held && trade.SettlementID != nil {
		if resp.Mine.ReleasedAt, err = s.txRepo.SettlementReleasedAt(ctx, *trade.SettlementID); err != nil {
			return nil, fmt.Errorf("find release time: %w", err)
		}
	}
	resp.Status, resp.Clawback = clawbackSummary(trade, clawbacks)
	recipients := s.tradeRecipients(ctx, viewer.ID, trade, paid)

	switch view.ViewerRole {
	case entity.RoleF0:
		showExchange(resp, trade, paid.Paid, recipients)
	case entity.RoleF1:
		showBranch(resp, paid.Paid, recipients)
	case entity.RoleF2:
		balance, err := s.availableBalance(ctx, tenantID, viewer.ID)
		if err != nil {
			return nil, err
		}
		showOwn(resp, viewer.ID, recipients, balance)
	}
	return resp, nil
}

// mayOpenTrade applies the rule of the list (user-spec §1): a trade that paid the viewer or his own, for an F0 also any split
// under him, for an F1 also one split under him or, without any F1, paid to his F0 and closed by his current branch since linking.
func (s *tradeQueryService) mayOpenTrade(ctx context.Context, viewer *entity.TenantUser, trade *entity.Transaction, paid *repository.TradeSlices) bool {
	if trade.F0TenantUserID != nil && *trade.F0TenantUserID == viewer.ID || paidTo(paid.Paid, viewer.ID) != nil {
		return true
	}
	owner := trade.TenantUserID
	if owner == nil {
		owner = paid.OwnerID
	}
	if owner == nil {
		return false
	}
	if *owner == viewer.ID || viewer.Role != entity.RoleF1 {
		return *owner == viewer.ID
	}
	if trade.F1TenantUserID != nil && *trade.F1TenantUserID == viewer.ID {
		return true
	}
	trader, err := s.tenantUserRepo.FindByID(ctx, *owner)
	return err == nil && trader.ParentTenantUserID != nil && *trader.ParentTenantUserID == viewer.ID &&
		(isAdminViewer(ctx) || trade.F1TenantUserID == nil && closedSinceLink(trade, trader) &&
			trade.F0TenantUserID != nil && viewer.ParentTenantUserID != nil && *trade.F0TenantUserID == *viewer.ParentTenantUserID)
}

// clawbackSummary sums up what every recall took from the members; clawbacks come oldest first. One that took nothing from
// them is left out, as in the list.
func clawbackSummary(trade *entity.Transaction, clawbacks []*entity.Transaction) (status string, summary *dto.TradeClawbackDTO) {
	clawbacks = slices.DeleteFunc(slices.Clone(clawbacks), func(cb *entity.Transaction) bool {
		return !cb.PlatformFeeUsd.IsZero() && cb.NetUsd().IsZero()
	})
	if len(clawbacks) == 0 {
		return "settled", nil
	}
	recalled := decimal.Zero
	for _, cb := range clawbacks {
		recalled = recalled.Add(cb.NetUsd().Abs())
	}
	latest := clawbacks[len(clawbacks)-1]
	summary = &dto.TradeClawbackDTO{
		RatePercent: percentOf(recalled, trade.NetUsd()),
		Amount:      recalled,
		Reference:   latest.ExternalTransactionID,
		At:          latest.CreatedAt,
	}
	if latest.ClawbackReason != nil {
		summary.Reason = *latest.ClawbackReason
	}
	if recalled.GreaterThanOrEqual(trade.NetUsd()) {
		return "fullClawback", summary
	}
	return "partialClawback", summary
}

// tradeRecipients lists who the trade paid, F0 first.
func (s *tradeQueryService) tradeRecipients(
	ctx context.Context,
	viewerID uuid.UUID,
	trade *entity.Transaction,
	paid *repository.TradeSlices,
) []dto.TradeRecipientDTO {
	recipients := make([]dto.TradeRecipientDTO, 0, len(paid.Paid))
	for i, level := range []string{entity.RoleF0, entity.RoleF1, entity.RoleF2} {
		for _, c := range paid.Paid {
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
				SharePercent: percentOf(c.CommissionAmount, trade.NetUsd()),
				Original:     c.CommissionAmount,
				Clawback:     paid.Recalled[c.BeneficiaryTenantUserID],
			})
		}
	}
	return recipients
}

func showExchange(resp *dto.TradeDetailResponse, trade *entity.Transaction, commissions []*entity.CommissionTransaction, recipients []dto.TradeRecipientDTO) {
	resp.Scope = "exchange"
	total := trade.NetUsd()
	resp.Commission = &total
	resp.Recipients = recipients
	if r1, r2 := usedRates(commissions); r1 != nil {
		resp.SplitRates = &dto.SplitRatesDTO{R1: r1, R2: r2}
	}
}

// showBranch leaves out the F0. Percentages are of the branch amount.
func showBranch(resp *dto.TradeDetailResponse, commissions []*entity.CommissionTransaction, recipients []dto.TradeRecipientDTO) {
	branch := slices.DeleteFunc(recipients, func(r dto.TradeRecipientDTO) bool { return r.Level == entity.RoleF0 })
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
		resp.Clawback.RatePercent = decimal.Zero // an F2 never sees a percentage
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
	admin := isAdminViewer(ctx)
	scope := repository.TradeScope{Viewer: viewer.ID, Role: viewer.Role, BeforeLink: admin}

	rows, totalItems, err := s.txRepo.ListTradesFiltered(ctx, tenantID, scope, filter, limit, offset)
	if err != nil {
		return nil, response.Pagination{}, err
	}

	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.Transaction.ID
	}
	paid, err := s.commRepo.FindTradeSlices(ctx, ids)
	if err != nil {
		return nil, response.Pagination{}, fmt.Errorf("find commissions: %w", err)
	}

	items := make([]dto.TradeListItem, 0, len(rows))
	for _, row := range rows {
		tx := row.Transaction
		view := viewTrade(viewer, tx, paid[tx.ID])
		if admin {
			view.rebate = tx.NetUsd()
		}
		items = append(items, dto.TradeListItem{
			TradeViewDTO:         view.TradeViewDTO,
			Mine:                 view.mine,
			Ticket:               tx.ExternalTransactionID,
			Symbol:               tx.Symbol,
			Lots:                 tx.Lots,
			Type:                 tx.Type,
			RebateUSD:            view.rebate,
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

	f1Count, f2Count, err := s.countDownline(ctx, viewer, scope)
	if err != nil {
		return nil, err
	}

	accumulatedCommission, err := s.commRepo.GetAccumulatedCommission(ctx, tenantID, viewer.ID)
	if err != nil {
		return nil, fmt.Errorf("sum commission: %w", err)
	}

	// 30-day period volume & profit comparisons, volume only from the viewer's own scope (user-spec §1)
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
			F1MembersCount:        f1Count,
			F2MembersCount:        f2Count,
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
		err = s.addF0Reports(ctx, viewer, since30, now, out)
	case entity.RoleF1:
		err = s.addF1Reports(ctx, viewer, out)
	}
	if err != nil {
		return nil, err
	}
	if err := s.addClawbackAction(ctx, tenantID, viewer.ID, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *tradeQueryService) countDownline(ctx context.Context, viewer *entity.TenantUser, scope tradeScope) (f1s, f2s int, err error) {
	if viewer.Role != entity.RoleF0 {
		return 0, len(scope.children), nil
	}
	f1Children, err := s.tenantUserRepo.FindChildren(ctx, viewer.ID)
	if err != nil {
		return 0, 0, fmt.Errorf("find F1s: %w", err)
	}
	f1IDs := make([]uuid.UUID, 0, len(f1Children))
	for _, child := range f1Children {
		if child.Role == entity.RoleF1 {
			f1IDs = append(f1IDs, child.ID)
		}
	}
	direct := len(f1Children) - len(f1IDs)
	if len(f1IDs) == 0 {
		return 0, direct, nil
	}
	f2Children, err := s.tenantUserRepo.FindChildrenByParentIDs(ctx, f1IDs)
	if err != nil {
		return 0, 0, fmt.Errorf("find F2s: %w", err)
	}
	return len(f1IDs), direct + len(f2Children), nil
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

	return &dto.CommissionSummaryDTO{
		Total:     total,
		Currency:  contracts.CurrencyUSD,
		ChangePct: changePercent(total, previousTotal),
		Today:     points[days-1].Value,
		AvgPerDay: total.Div(decimal.NewFromInt(days)).Round(2),
		Points:    points,
	}, nil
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

// tradeScope is whose trades a viewer may aggregate: all split under him (F0) or those of the listed users.
type tradeScope struct {
	master   bool
	userIDs  []uuid.UUID
	children []*entity.TenantUser // an F1's own F2s
}

// resolveTradeScope applies user-spec §1: F0 whole tree, F1 self + own F2s, F2 own trades.
func (s *tradeQueryService) resolveTradeScope(ctx context.Context, viewer *entity.TenantUser) (tradeScope, error) {
	switch viewer.Role {
	case entity.RoleF0:
		return tradeScope{master: true}, nil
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

func (s *tradeQueryService) scopedVolumeSum(ctx context.Context, tenantID, viewerID uuid.UUID, scope tradeScope, from, to time.Time) (decimal.Decimal, error) {
	if scope.master {
		return s.txRepo.GetPeriodVolumeSum(ctx, viewerID, from, to)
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
		return ""
	}
	return parts[len(parts)-1]
}
