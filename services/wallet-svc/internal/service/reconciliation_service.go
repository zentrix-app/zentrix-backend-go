package service

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository"
)

var ErrInvalidReconciliationInput = errors.New("invalid reconciliation input")

type Balance struct {
	AccountID   string
	Currency    string
	AmountMinor int64
}

type ReconciliationService struct {
	repository repository.ReconciliationRepository
}

func NewReconciliationService(repo repository.ReconciliationRepository) *ReconciliationService {
	return &ReconciliationService{repository: repo}
}

func (s *ReconciliationService) Reconcile(
	ctx context.Context,
	source string,
	asOf time.Time,
	internalBalances []Balance,
	externalBalances []Balance,
) (*entity.ReconciliationRun, []entity.ReconciliationItem, error) {
	if source == "" || asOf.IsZero() {
		return nil, nil, ErrInvalidReconciliationInput
	}

	internal, err := indexBalances(internalBalances)
	if err != nil {
		return nil, nil, err
	}
	external, err := indexBalances(externalBalances)
	if err != nil {
		return nil, nil, err
	}

	keys := make(map[balanceKey]struct{}, len(internal)+len(external))
	for key := range internal {
		keys[key] = struct{}{}
	}
	for key := range external {
		keys[key] = struct{}{}
	}
	orderedKeys := make([]balanceKey, 0, len(keys))
	for key := range keys {
		orderedKeys = append(orderedKeys, key)
	}
	sort.Slice(orderedKeys, func(i, j int) bool {
		if orderedKeys[i].accountID == orderedKeys[j].accountID {
			return orderedKeys[i].currency < orderedKeys[j].currency
		}
		return orderedKeys[i].accountID < orderedKeys[j].accountID
	})

	runID := uuid.New()
	items := make([]entity.ReconciliationItem, 0)
	for _, key := range orderedKeys {
		internalAmount, hasInternal := internal[key]
		externalAmount, hasExternal := external[key]
		if hasInternal && hasExternal && internalAmount == externalAmount {
			continue
		}
		reason := "amount_mismatch"
		if !hasInternal {
			reason = "missing_internal"
		} else if !hasExternal {
			reason = "missing_external"
		}
		items = append(items, entity.ReconciliationItem{
			ImmutableEntity:     entity.ImmutableEntity{ID: uuid.New()},
			RunID:               runID,
			AccountID:           key.accountID,
			Currency:            key.currency,
			InternalAmountMinor: internalAmount,
			ExternalAmountMinor: externalAmount,
			DifferenceMinor:     internalAmount - externalAmount,
			Reason:              reason,
		})
	}

	status := "matched"
	if len(items) > 0 {
		status = "mismatched"
	}
	run := &entity.ReconciliationRun{
		ImmutableEntity: entity.ImmutableEntity{ID: runID},
		Source:          source,
		AsOf:            asOf.UTC(),
		Status:          status,
		TotalCount:      len(orderedKeys),
		MatchCount:      len(orderedKeys) - len(items),
		MismatchCount:   len(items),
	}
	if err := s.repository.CreateRunWithItems(ctx, run, items); err != nil {
		return nil, nil, err
	}
	return run, items, nil
}

type balanceKey struct {
	accountID string
	currency  string
}

func indexBalances(balances []Balance) (map[balanceKey]int64, error) {
	indexed := make(map[balanceKey]int64, len(balances))
	for _, balance := range balances {
		if balance.AccountID == "" || balance.Currency == "" {
			return nil, ErrInvalidReconciliationInput
		}
		key := balanceKey{accountID: balance.AccountID, currency: balance.Currency}
		if _, exists := indexed[key]; exists {
			return nil, ErrInvalidReconciliationInput
		}
		indexed[key] = balance.AmountMinor
	}
	return indexed, nil
}
