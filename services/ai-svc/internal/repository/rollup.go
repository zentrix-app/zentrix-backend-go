package repository

import "github.com/google/uuid"

// SumSymbols gives an F0 or F1 what SymbolFlows reads, out of rows already loaded; flows are ordered by symbol.
// Symbols seen only in the previous period have nothing to add and are left out.
func SumSymbols(flows []ProductFlow) []SymbolFlow {
	var out []SymbolFlow
	for _, p := range flows {
		if p.Gross.IsZero() && p.Clawback.IsZero() && p.Recent7d.IsZero() && p.Prior7d.IsZero() {
			continue
		}
		if len(out) == 0 || out[len(out)-1].Symbol != p.Symbol {
			out = append(out, SymbolFlow{Symbol: p.Symbol})
		}
		s := &out[len(out)-1]
		s.Gross, s.Clawback = s.Gross.Add(p.Gross), s.Clawback.Add(p.Clawback)
		s.Recent7d, s.Prior7d = s.Recent7d.Add(p.Recent7d), s.Prior7d.Add(p.Prior7d)
		s.Clawbacks += p.Clawbacks
	}
	return out
}

// AddViewerFlows fills the Viewer* fields of every branch.
func AddViewerFlows(branches []Branch, flows []ProductFlow) {
	byID := make(map[uuid.UUID]*Branch, len(branches))
	for i := range branches {
		byID[branches[i].ID] = &branches[i]
	}
	for _, p := range flows {
		if p.BranchID == nil {
			continue
		}
		b := byID[*p.BranchID]
		if b == nil {
			continue
		}
		b.ViewerRecent7d, b.ViewerPrior7d = b.ViewerRecent7d.Add(p.Recent7d), b.ViewerPrior7d.Add(p.Prior7d)
		b.ViewerCommission = b.ViewerCommission.Add(p.Gross).Sub(p.Clawback)
		b.ViewerClawback = b.ViewerClawback.Add(p.Clawback)
		b.ViewerClawbacks += p.Clawbacks
	}
}
