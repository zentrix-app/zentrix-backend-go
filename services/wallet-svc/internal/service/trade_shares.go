package service

import (
	"slices"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

// tradeView is one transaction as one member may see it.
type tradeView struct {
	dto.TradeViewDTO
	mine dto.TradeMineDTO
	// rebate is what the list always showed: the whole commission to split for an F0, the branch's part for an F1, an F2's own share.
	rebate decimal.Decimal
}

// viewTrade shows a transaction in the role the viewer had in it, whatever he is now: a former upline keeps seeing his trades as
// they were split then, and one who rose learns nothing about his uplines of that time.
func viewTrade(viewer *entity.TenantUser, tx *entity.Transaction, trade *repository.TradeSlices) tradeView {
	own := paidTo(trade.Paid, viewer.ID)
	view := tradeView{TradeViewDTO: dto.TradeViewDTO{ViewerRole: roleInTrade(viewer, own, tx, trade)}}
	view.mine = viewerShare(view.ViewerRole, own, trade)
	if tx.Status == entity.TransactionStatusPending {
		waiting := dto.ZeroWaiting
		view.mine.ZeroReason = &waiting
	}

	if view.ViewerRole == entity.RoleF2 {
		view.rebate = view.mine.Amount
		if tx.Lots.IsPositive() {
			perLot := view.mine.Net.Div(tx.Lots).Truncate(6)
			view.PerLot = &perLot
		}
		return view
	}
	view.Split = splitOf(tx, trade.Paid)
	if view.ViewerRole == entity.RoleF0 {
		view.rebate = tx.NetUsd()
	} else {
		view.rebate = view.Split.Branch
		view.Split.Master = nil
	}
	return view
}

func roleInTrade(viewer *entity.TenantUser, own *entity.CommissionTransaction, tx *entity.Transaction, trade *repository.TradeSlices) string {
	is := func(id *uuid.UUID) bool { return id != nil && *id == viewer.ID }
	switch {
	case own != nil:
		return own.Role
	case is(tx.F0TenantUserID):
		return entity.RoleF0
	case is(tx.F1TenantUserID):
		return entity.RoleF1
	case is(trade.OwnerID) || is(tx.TenantUserID):
		return entity.RoleF2
	}
	return viewer.Role
}

func paidTo(paid []*entity.CommissionTransaction, member uuid.UUID) *entity.CommissionTransaction {
	if i := slices.IndexFunc(paid, func(c *entity.CommissionTransaction) bool { return c.BeneficiaryTenantUserID == member }); i >= 0 {
		return paid[i]
	}
	return nil
}

func viewerShare(role string, own *entity.CommissionTransaction, trade *repository.TradeSlices) dto.TradeMineDTO {
	if own == nil {
		reason := zeroReason(role, trade)
		return dto.TradeMineDTO{State: dto.ShareNone, ZeroReason: &reason}
	}
	recalled := trade.Recalled[own.BeneficiaryTenantUserID]
	mine := dto.TradeMineDTO{Amount: own.CommissionAmount, Recalled: recalled, Net: own.CommissionAmount.Sub(recalled)}
	switch {
	case mine.Net.IsZero():
		mine.State = dto.ShareRecalled
	case own.Held:
		mine.State = dto.ShareHeld
	default:
		mine.State = dto.ShareReleased
	}
	return mine
}

// zeroReason tells why the viewer has no share. An F2 is not told which deal is missing: that is between his uplines.
func zeroReason(role string, trade *repository.TradeSlices) string {
	r1, _ := usedRates(trade.Paid)
	switch {
	case len(trade.Paid) == 0:
		return dto.ZeroNoRebate
	case slices.ContainsFunc(trade.Paid, func(c *entity.CommissionTransaction) bool { return c.Role == role }):
		return dto.ZeroEarlierUpline
	case !trade.Linked:
		return dto.ZeroNotLinked
	case role == entity.RoleF2:
		return dto.ZeroNoRebate
	case r1 == nil:
		return dto.ZeroNoDealR1
	}
	return dto.ZeroRate
}

// splitOf leaves R2 out when there was no R1: the branch then had nothing to share.
func splitOf(tx *entity.Transaction, paid []*entity.CommissionTransaction) *dto.TradeSplitDTO {
	split := &dto.TradeSplitDTO{Total: tx.NetUsd()}
	var master decimal.Decimal
	for _, c := range paid {
		switch c.Role {
		case entity.RoleF0:
			master = c.CommissionAmount
		case entity.RoleF1:
			split.Agent = c.CommissionAmount
		case entity.RoleF2:
			split.Trader = c.CommissionAmount
		}
	}
	split.Master, split.Branch = &master, split.Agent.Add(split.Trader)
	if split.R1, split.R2 = usedRates(paid); split.R1 == nil {
		split.R2 = nil
	}
	return split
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
