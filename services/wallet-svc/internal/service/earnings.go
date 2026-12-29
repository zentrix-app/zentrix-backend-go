package service

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
)

// GetEarningsSummary sums the trades of the last days (0: all time, by close time) that paid the viewer.
func (s *tradeQueryService) GetEarningsSummary(ctx context.Context, tenantID, viewerTenantUserID uuid.UUID, days int) (*dto.EarningsSummaryResponse, error) {
	viewer, err := s.findViewer(ctx, tenantID, viewerTenantUserID)
	if err != nil {
		return nil, err
	}
	var since *time.Time
	if days > 0 {
		from := time.Now().UTC().AddDate(0, 0, -days)
		since = &from
	}
	flows, err := s.commRepo.ListPaidFlows(ctx, tenantID, viewer.ID, since, false)
	if err != nil {
		return nil, fmt.Errorf("sum paid trades: %w", err)
	}
	return summarize(viewer.Role, days, flows), nil
}

func summarize(role string, days int, flows []entity.PaidFlow) *dto.EarningsSummaryResponse {
	sum := entity.TradeFlow{}
	if role == entity.RoleF0 {
		sum.Master = &decimal.Zero
	}
	out := &dto.EarningsSummaryResponse{Role: role, Days: days}
	for _, f := range flows {
		sum.Add(f.TradeFlow)
		out.Mine.Earned = out.Mine.Earned.Add(f.Earned)
		out.Mine.Held = out.Mine.Held.Add(f.Held)
	}
	out.Trades, out.Lots, out.Mine.Net = sum.Trades, sum.Lots, sum.Mine
	out.Mine.Recalled, out.Mine.Released = out.Mine.Earned.Sub(sum.Mine), sum.Mine.Sub(out.Mine.Held)

	if role == entity.RoleF2 {
		// What a former upline earned from other people's lots is not his rebate per lot.
		for _, f := range flows {
			if f.Kind == entity.FlowOwn && f.Lots.IsPositive() {
				perLot := f.Mine.Div(f.Lots).Truncate(6)
				out.PerLot = &perLot
			}
		}
		return out
	}
	out.Sum, out.Groups = &sum, []dto.EarningsGroupDTO{}
	for _, kind := range []string{entity.FlowDownline, entity.FlowAgentOwn, entity.FlowOwn, entity.FlowUnsplit} {
		for _, f := range flows {
			if f.Kind == kind {
				out.Groups = append(out.Groups, dto.EarningsGroupDTO{Kind: kind, TradeFlow: f.TradeFlow})
			}
		}
	}
	return out
}

func (s *tradeQueryService) addF0Reports(ctx context.Context, f0 *entity.TenantUser, since, now time.Time, out *dto.OverviewAnalyticsResponse) (err error) {
	if out.Network, err = s.txRepo.GetNetworkReport(ctx, f0.TenantID, since, now); err != nil {
		return fmt.Errorf("network report: %w", err)
	}
	flows, err := s.commRepo.ListPaidFlows(ctx, f0.TenantID, f0.ID, nil, true)
	if err != nil {
		return fmt.Errorf("sum paid trades: %w", err)
	}
	var you, agents, traders, own decimal.Decimal
	paidAgents, paidTraders := map[uuid.UUID]bool{}, map[uuid.UUID]bool{}
	byAgent := map[string]*entity.TradeFlow{}
	for _, f := range flows {
		if f.Kind == entity.FlowOwn {
			own = own.Add(f.Mine)
			continue
		}
		you, agents, traders = you.Add(f.Mine), agents.Add(f.Agent), traders.Add(f.Trader)
		if f.AgentID != nil && f.Agent.IsPositive() {
			paidAgents[*f.AgentID] = true
		}
		if f.OwnerID != nil && f.Trader.IsPositive() {
			paidTraders[*f.OwnerID] = true
		}
		// An F1's own trades are not his traders' work.
		if f.AgentID != nil && (f.OwnerID == nil || *f.OwnerID != *f.AgentID) {
			addFlow(byAgent, *f.AgentID, f.TradeFlow)
		}
	}
	total := you.Add(agents).Add(traders)
	f1, f2 := splitPart(agents, total, len(paidAgents)), splitPart(traders, total, len(paidTraders))
	out.Split = &dto.CommissionSplitDTO{Total: total, Currency: contracts.CurrencyUSD, OwnAmount: own, You: splitPart(you, total, 0), F1: &f1, F2: &f2}
	if out.Split.SampleTicket, err = s.commRepo.GetSampleTicket(ctx, f0.TenantID, nil); err != nil {
		return fmt.Errorf("find sample trade: %w", err)
	}

	if out.TopAgents, err = s.commRepo.ListAgents(ctx, f0.TenantID, f0.ID); err != nil {
		return fmt.Errorf("list agents: %w", err)
	}
	for i := range out.TopAgents {
		agent := &out.TopAgents[i]
		if f := byAgent[agent.ID]; f != nil {
			agent.Lots, agent.KeepAmount = f.Lots, f.Mine
		}
	}
	slices.SortStableFunc(out.TopAgents, func(a, b dto.TopAgentDTO) int { return b.KeepAmount.Cmp(a.KeepAmount) })
	for i := range out.TopAgents {
		out.TopAgents[i].Tone = i%5 + 1
	}

	unlinked, err := s.commRepo.GetUnlinkedCount(ctx, f0.TenantID)
	if err != nil {
		return fmt.Errorf("count unlinked: %w", err)
	}
	keepAll := entity.Hundred
	out.Actions = append(out.Actions, dto.ActionItemDTO{ID: "unlinked", Kind: "unlinked", Count: unlinked, KeepPct: &keepAll})
	return nil
}

func (s *tradeQueryService) addF1Reports(ctx context.Context, f1 *entity.TenantUser, out *dto.OverviewAnalyticsResponse) error {
	flows, err := s.commRepo.ListPaidFlows(ctx, f1.TenantID, f1.ID, nil, true)
	if err != nil {
		return fmt.Errorf("sum paid trades: %w", err)
	}
	var you, traders, own decimal.Decimal
	paidTraders := 0
	byTrader := map[string]*entity.TradeFlow{}
	traderIDs := []uuid.UUID{}
	for _, f := range flows {
		switch {
		case f.Kind == entity.FlowOwn:
			own = own.Add(f.Mine)
		case f.AgentID != nil && *f.AgentID == f1.ID && f.OwnerID != nil: // not what a former F0 earned in that role
			you, traders = you.Add(f.Mine), traders.Add(f.Trader)
			if f.Trader.IsPositive() {
				paidTraders++
			}
			addFlow(byTrader, *f.OwnerID, f.TradeFlow)
			traderIDs = append(traderIDs, *f.OwnerID)
		}
	}
	total := you.Add(traders)
	part := splitPart(traders, total, paidTraders)
	out.Split = &dto.CommissionSplitDTO{Total: total, Currency: contracts.CurrencyUSD, OwnAmount: own, You: splitPart(you, total, 0), Traders: &part}
	if out.Split.R2Rate, err = s.commRepo.GetCurrentR2(ctx, f1.TenantID, f1.ID); err != nil {
		return fmt.Errorf("find current R2: %w", err)
	}
	if out.Split.SampleTicket, err = s.commRepo.GetSampleTicket(ctx, f1.TenantID, &f1.ID); err != nil {
		return fmt.Errorf("find sample trade: %w", err)
	}

	// Traders who moved away stay listed with what they brought in, so the rows add up to the split.
	if out.TopTraders, err = s.commRepo.ListTraders(ctx, f1.TenantID, f1.ID, traderIDs); err != nil {
		return fmt.Errorf("list traders: %w", err)
	}
	for i := range out.TopTraders {
		trader := &out.TopTraders[i]
		if f := byTrader[trader.ID]; f != nil {
			trader.Lots, trader.TraderAmount, trader.KeepAmount = f.Lots, f.Trader, f.Mine
		}
	}
	slices.SortStableFunc(out.TopTraders, func(a, b dto.TopTraderDTO) int {
		return cmp.Or(b.Lots.Cmp(a.Lots), b.KeepAmount.Cmp(a.KeepAmount))
	})
	for i := range out.TopTraders {
		out.TopTraders[i].Tone = i%5 + 1
	}

	return nil
}

func addFlow(sums map[string]*entity.TradeFlow, member uuid.UUID, f entity.TradeFlow) {
	id := member.String()
	if sums[id] == nil {
		sums[id] = &entity.TradeFlow{}
	}
	sums[id].Add(f)
}

func splitPart(amount, total decimal.Decimal, count int) dto.SplitPartDTO {
	part := dto.SplitPartDTO{Amount: amount, Count: count}
	if !total.IsZero() {
		part.Pct = amount.Div(total).Mul(entity.Hundred).Round(1)
	}
	return part
}

// addClawbackAction points at the latest recall that took money from the viewer, with what he lost himself.
func (s *tradeQueryService) addClawbackAction(ctx context.Context, tenantID, viewerID uuid.UUID, out *dto.OverviewAnalyticsResponse) error {
	ticket, amount, err := s.commRepo.FindLatestRecall(ctx, tenantID, viewerID)
	if err != nil {
		return fmt.Errorf("find latest clawback: %w", err)
	}
	if ticket == "" {
		return nil
	}
	out.Actions = append(out.Actions, dto.ActionItemDTO{
		ID: "clawback-" + ticket, Kind: "clawback", Amount: &amount, Currency: contracts.CurrencyUSD, Ticket: ticket,
	})
	return nil
}
