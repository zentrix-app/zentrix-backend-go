package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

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

	commissions, err := s.commRepo.FindByTransactionID(ctx, trade.ID)
	if err != nil {
		return nil, fmt.Errorf("find commissions: %w", err)
	}

	clawbacks, err := s.txRepo.ListClawbacks(ctx, tenantID, trade.ID)
	if err != nil {
		return nil, fmt.Errorf("find clawbacks: %w", err)
	}
	recalled := decimal.Zero
	var clawbackComms []*entity.CommissionTransaction
	for _, cb := range clawbacks {
		recalled = recalled.Add(cb.RebateUsd.Abs())
		comms, err := s.commRepo.FindByTransactionID(ctx, cb.ID)
		if err != nil {
			return nil, fmt.Errorf("find clawback commissions: %w", err)
		}
		clawbackComms = append(clawbackComms, comms...)
	}

	mt5Account, _ := s.txRepo.GetTradingAccountNumber(ctx, trade.TradingAccountID)
	if mt5Account == "" && viewer.AccountNumber != "" {
		mt5Account = viewer.AccountNumber
	}

	// Permission & Scoping
	scope := "exchange"
	switch viewer.Role {
	case entity.RoleF0:
		scope = "exchange"
	case entity.RoleF1:
		scope = "branch"
		// Verify downline or commission recipient
		hasAccess := false
		for _, c := range commissions {
			if c.BeneficiaryTenantUserID == viewer.ID {
				hasAccess = true
				break
			}
		}
		if !hasAccess && trade.TenantUserID != nil {
			trader, err := s.tenantUserRepo.FindByID(ctx, *trade.TenantUserID)
			if err == nil && strings.Contains(trader.TreePath, viewer.ID.String()) {
				hasAccess = trader.ID == viewer.ID || isAdminViewer(ctx) || closedSinceLink(trade, trader)
			}
		}
		if !hasAccess {
			return nil, ErrTradeAccessDenied
		}
	case entity.RoleF2:
		scope = "own"
		if trade.TenantUserID == nil || *trade.TenantUserID != viewer.ID {
			return nil, ErrTradeAccessDenied
		}
	default:
		return nil, ErrTradeAccessDenied
	}

	// Status calculation
	tradeStatus := "settled"
	var clawbackDTO *dto.TradeClawbackDTO
	if len(clawbacks) > 0 {
		if recalled.GreaterThanOrEqual(trade.RebateUsd) {
			tradeStatus = "fullClawback"
		} else {
			tradeStatus = "partialClawback"
		}

		ratePct := decimal.Zero
		if !trade.RebateUsd.IsZero() {
			ratePct = recalled.Div(trade.RebateUsd).Mul(decimal.NewFromInt(100)).Round(2)
		}

		latest := clawbacks[len(clawbacks)-1]
		clawbackDTO = &dto.TradeClawbackDTO{
			RatePercent: ratePct,
			Amount:      recalled,
			Reference:   latest.ExternalTransactionID,
			At:          latest.CloseTime,
		}
	}

	// Rates stay nil when the trade was not split.
	var r1Rate, r2Rate *decimal.Decimal
	for _, c := range commissions {
		if c.R1Used != nil {
			r1Rate = c.R1Used
		}
		if c.R2Used != nil {
			r2Rate = c.R2Used
		}
	}

	// Build recipients list
	recipientsMap := make(map[uuid.UUID]*dto.TradeRecipientDTO)
	for _, c := range commissions {
		u, err := s.tenantUserRepo.FindByID(ctx, c.BeneficiaryTenantUserID)
		userName := "Member"
		if err == nil && u.UserName != "" {
			userName = u.UserName
		}

		shortName, initials := formatNameHelper(userName)
		avatarTone := 1
		roleStr := "agent"
		if c.BeneficiaryTenantUserID == viewer.ID {
			roleStr = "self"
		} else if c.Role == entity.RoleF2 {
			roleStr = "trader"
		}

		if c.Role == entity.RoleF1 {
			avatarTone = 2
		} else if c.Role == entity.RoleF2 {
			avatarTone = 3
		}

		sharePct := decimal.Zero
		if !trade.RebateUsd.IsZero() {
			sharePct = c.CommissionAmount.Div(trade.RebateUsd).Mul(decimal.NewFromInt(100)).Round(2)
		}

		recipientsMap[c.BeneficiaryTenantUserID] = &dto.TradeRecipientDTO{
			ID:           c.BeneficiaryTenantUserID.String(),
			Name:         userName,
			ShortName:    shortName,
			Initials:     initials,
			AvatarTone:   avatarTone,
			Level:        c.Role,
			Role:         roleStr,
			SharePercent: sharePct,
			Original:     c.CommissionAmount,
			Clawback:     decimal.Zero,
		}
	}

	// Add clawback breakdown to recipients
	for _, cc := range clawbackComms {
		if r, ok := recipientsMap[cc.BeneficiaryTenantUserID]; ok {
			r.Clawback = r.Clawback.Add(cc.CommissionAmount.Abs())
		}
	}

	// Order recipients F0 -> F1 -> F2
	var orderedRecipients []dto.TradeRecipientDTO
	for _, roleTag := range []string{entity.RoleF0, entity.RoleF1, entity.RoleF2} {
		for _, r := range recipientsMap {
			if r.Level == roleTag {
				orderedRecipients = append(orderedRecipients, *r)
			}
		}
	}

	_, brokerName, err := s.txRepo.GetBroker(ctx, trade.TenantID)
	if err != nil {
		return nil, fmt.Errorf("find broker: %w", err)
	}

	resp := &dto.TradeDetailResponse{
		Scope:       scope,
		Ticket:      trade.ExternalTransactionID,
		Symbol:      trade.Symbol,
		Volume:      trade.Lots,
		MT5Account:  mt5Account,
		Broker:      brokerName,
		Currency:    contracts.CurrencyUSD, // every amount here is already converted
		Status:      tradeStatus,
		ClosedAt:    trade.CloseTime,
		StatementAt: trade.CloseTime,
		Clawback:    clawbackDTO,
	}

	switch scope {
	case "exchange":
		resp.Commission = &trade.RebateUsd
		if r1Rate != nil {
			resp.SplitRates = &dto.SplitRatesDTO{R1: r1Rate, R2: r2Rate}
		}
		resp.Recipients = orderedRecipients
	case "branch":
		// Only F1 and F2
		var branchRecipients []dto.TradeRecipientDTO
		branchTotal := decimal.Zero
		branchClawback := decimal.Zero
		for _, r := range orderedRecipients {
			if r.Level != entity.RoleF0 {
				branchTotal = branchTotal.Add(r.Original)
				branchClawback = branchClawback.Add(r.Clawback)
				branchRecipients = append(branchRecipients, r)
			}
		}
		// A share of the gross rebate would give away the F0's cut.
		for i := range branchRecipients {
			r := &branchRecipients[i]
			r.SharePercent = decimal.Zero
			if !branchTotal.IsZero() {
				r.SharePercent = r.Original.Div(branchTotal).Mul(decimal.NewFromInt(100)).Round(2)
			}
		}
		resp.BranchAmount = &branchTotal
		resp.TraderRate = r2Rate
		resp.Recipients = branchRecipients
		if clawbackDTO != nil {
			clawbackDTO.Amount = branchClawback
		}
	case "own":
		rebate := decimal.Zero
		rebateClawback := decimal.Zero
		for _, r := range orderedRecipients {
			if r.ID == viewer.ID.String() {
				rebate = r.Original
				rebateClawback = r.Clawback
				break
			}
		}
		resp.Rebate = &rebate
		resp.RebateClawback = &rebateClawback

		availableBal, err := s.availableBalance(ctx, tenantID, viewer.ID)
		if err != nil {
			return nil, err
		}
		resp.BalanceAfterClawback = &availableBal
		if clawbackDTO != nil {
			clawbackDTO.Amount = rebateClawback
		}
		resp.Recipients = nil
	}

	return resp, nil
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
	var slices map[uuid.UUID]decimal.Decimal
	if !showGross {
		ids := make([]uuid.UUID, len(rows))
		for i, row := range rows {
			ids[i] = row.Transaction.ID
		}
		if slices, err = s.commRepo.SumSlices(ctx, ids, scope.userIDs); err != nil {
			return nil, response.Pagination{}, fmt.Errorf("sum commission slices: %w", err)
		}
	}

	items := make([]dto.TradeListItem, 0, len(rows))
	for _, row := range rows {
		tx := row.Transaction
		rebate := slices[tx.ID]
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

	// Volume and clawbacks only from the viewer's own scope (user-spec §1)
	recentTrades, err := s.listScopedTrades(ctx, tenantID, viewer.ID, scope, 100)
	if err != nil {
		return nil, fmt.Errorf("list recent trades: %w", err)
	}

	f1Count := 0
	f2Count := 0
	if viewer.Role == entity.RoleF0 {
		f1Children, err := s.tenantUserRepo.FindChildren(ctx, viewer.ID)
		if err != nil {
			return nil, fmt.Errorf("find F1s: %w", err)
		}
		f1Count = len(f1Children)
		if f1Count > 0 {
			f1IDs := make([]uuid.UUID, f1Count)
			for i, f1 := range f1Children {
				f1IDs[i] = f1.ID
			}
			f2Children, err := s.tenantUserRepo.FindChildrenByParentIDs(ctx, f1IDs)
			if err != nil {
				return nil, fmt.Errorf("find F2s: %w", err)
			}
			f2Count = len(f2Children)
		}
	} else if viewer.Role == entity.RoleF1 {
		f2Count = len(scope.children)
	}

	actualProfit := availableBal
	accumulatedCommission, err := s.commRepo.GetAccumulatedCommission(ctx, tenantID, viewer.ID)
	if err != nil {
		return nil, fmt.Errorf("sum commission: %w", err)
	}

	// 30-day period volume & profit comparisons
	now := time.Now().UTC()
	since30 := now.AddDate(0, 0, -30)
	prevSince30 := now.AddDate(0, 0, -60)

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

	metrics := dto.OverviewMetricsDTO{
		TotalVolume:           totalVol,
		TotalVolumeChangePct:  changePercent(totalVol, prevVol),
		ActualProfit:          actualProfit,
		ActualProfitChangePct: changePercent(curProfit, prevProfit),
		AccumulatedCommission: accumulatedCommission,
		F1MembersCount:        f1Count,
		F2MembersCount:        f2Count,
		AvailableBalance:      availableBal,
	}

	brokerCode, brokerName, err := s.txRepo.GetBroker(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("find broker: %w", err)
	}
	fillColor := fmt.Sprintf("var(--color-%s, var(--color-primary, #00FF7F))", strings.ToLower(brokerCode))

	profitByExchange := []dto.ExchangeMetricItem{
		{Name: brokerName, Value: decimal.NewFromInt(100), Fill: fillColor},
	}

	volumeByExchange := []dto.ExchangeMetricItem{
		{Exchange: brokerName, Volume: totalVol, Fill: fillColor},
	}

	// 8-day time-series for chart
	since := now.AddDate(0, 0, -7).Truncate(24 * time.Hour)
	dailySums, err := s.commRepo.GetDailyCommissionSums(ctx, tenantID, viewer.ID, since)
	if err != nil {
		return nil, fmt.Errorf("sum daily commission: %w", err)
	}

	sincePrev := since.AddDate(0, -1, 0)
	prevDailySums, err := s.commRepo.GetDailyCommissionSums(ctx, tenantID, viewer.ID, sincePrev)
	if err != nil {
		return nil, fmt.Errorf("sum previous daily commission: %w", err)
	}

	points := make([]dto.CommissionPointDTO, 8)
	commTotal := decimal.Zero
	prevPointsTotal := decimal.Zero
	todayTotal := decimal.Zero
	for i := 0; i < 8; i++ {
		d := since.AddDate(0, 0, i)
		dayKey := d.Format("2006-01-02")
		val := dailySums[dayKey]
		commTotal = commTotal.Add(val)
		if i == 7 {
			todayTotal = val
		}
		weekday := strings.ToLower(d.Format("Mon"))
		dateFmt := d.Format("02/01")
		prevD := d.AddDate(0, -1, 0)
		prevDateFmt := prevD.Format("02/01")
		prevDayKey := prevD.Format("2006-01-02")
		prevVal := prevDailySums[prevDayKey]
		prevPointsTotal = prevPointsTotal.Add(prevVal)

		points[i] = dto.CommissionPointDTO{
			Date:          dateFmt,
			Weekday:       weekday,
			Value:         val,
			PreviousDate:  prevDateFmt,
			PreviousValue: prevVal,
			IsToday:       i == 7,
		}
	}

	avgPerDay := commTotal.Div(decimal.NewFromInt(8)).Round(2)
	chartMax := decimal.NewFromInt(800)
	if commTotal.GreaterThan(decimal.NewFromInt(2000)) {
		chartMax = decimal.NewFromInt(1000)
	}

	commSummary := &dto.CommissionSummaryDTO{
		Total:     commTotal,
		Currency:  "USD",
		ChangePct: changePercent(commTotal, prevPointsTotal),
		Today:     todayTotal,
		AvgPerDay: avgPerDay,
		Points:    points,
		ChartMax:  &chartMax,
	}

	var topAgents []dto.TopAgentDTO
	var topTraders []dto.TopTraderDTO
	var split *dto.CommissionSplitDTO
	var actions []dto.ActionItemDTO

	if viewer.Role == entity.RoleF0 {
		topAgents, err = s.commRepo.GetTopAgents(ctx, tenantID, viewer.ID)
		if err != nil {
			return nil, fmt.Errorf("top agents: %w", err)
		}
		split, err = s.commRepo.GetCommissionSplitF0(ctx, tenantID)
		if err != nil {
			return nil, fmt.Errorf("commission split: %w", err)
		}

		unlinkedCount, err := s.commRepo.GetUnlinkedCount(ctx, tenantID)
		if err != nil {
			return nil, fmt.Errorf("count unlinked: %w", err)
		}
		keepAll := entity.Hundred
		actions = append(actions, dto.ActionItemDTO{
			ID:      "unlinked",
			Kind:    "unlinked",
			Count:   unlinkedCount,
			KeepPct: &keepAll,
		})
	} else if viewer.Role == entity.RoleF1 {
		topTraders, err = s.commRepo.GetTopTraders(ctx, tenantID, viewer.ID)
		if err != nil {
			return nil, fmt.Errorf("top traders: %w", err)
		}
		split, err = s.commRepo.GetCommissionSplitF1(ctx, tenantID, viewer.ID)
		if err != nil {
			return nil, fmt.Errorf("commission split: %w", err)
		}

		linkedNow := linkedInMonth(scope.children, now)
		refCode := ""
		if viewer.ReferralCode != nil {
			refCode = *viewer.ReferralCode
		}
		actions = append(actions, dto.ActionItemDTO{
			ID:              "invite",
			Kind:            "invite",
			Code:            refCode,
			LinkedThisMonth: &linkedNow,
		})
	}

	// Clawbacks alert in action items
	for _, t := range recentTrades {
		if t.Type == entity.TransactionTypeClawback {
			amt := t.RebateUsd
			if !scope.tenantWide {
				shares, err := s.commRepo.SumSlices(ctx, []uuid.UUID{t.ID}, scope.userIDs)
				if err != nil {
					return nil, fmt.Errorf("sum clawback shares: %w", err)
				}
				amt = shares[t.ID]
			}
			actions = append(actions, dto.ActionItemDTO{
				ID:       "clawback-" + t.ExternalTransactionID,
				Kind:     "clawback",
				Amount:   &amt,
				Currency: "USD",
				Ticket:   t.ExternalTransactionID,
			})
			break
		}
	}

	return &dto.OverviewAnalyticsResponse{
		Metrics:          metrics,
		ProfitByExchange: profitByExchange,
		VolumeByExchange: volumeByExchange,
		Commission:       commSummary,
		TopAgents:        topAgents,
		TopTraders:       topTraders,
		Split:            split,
		Actions:          actions,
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

func (s *tradeQueryService) listScopedTrades(ctx context.Context, tenantID, viewerID uuid.UUID, scope tradeScope, limit int) ([]*entity.Transaction, error) {
	switch {
	case scope.tenantWide:
		return s.txRepo.ListByTenant(ctx, tenantID, limit, 0)
	case len(scope.userIDs) == 1:
		return s.txRepo.ListByTenantUser(ctx, tenantID, scope.userIDs[0], limit, 0)
	case len(scope.userIDs) > 1:
		return s.txRepo.ListByDownlines(ctx, tenantID, viewerID, scope.userIDs, limit, 0)
	}
	return nil, nil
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

func formatNameHelper(fullName string) (shortName string, initials string) {
	parts := strings.Fields(fullName)
	if len(parts) == 0 {
		return "Member", "MB"
	}
	shortName = parts[len(parts)-1]
	if len(parts) == 1 {
		return shortName, strings.ToUpper(firstRune(parts[0]))
	}
	initials = strings.ToUpper(firstRune(parts[0]) + firstRune(parts[len(parts)-1]))
	return shortName, initials
}

// firstRune keeps letters such as "Đ" whole.
func firstRune(s string) string {
	r, _ := utf8.DecodeRuneInString(s)
	return string(r)
}
