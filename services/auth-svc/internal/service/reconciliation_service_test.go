package service

import (
	"context"
	"testing"
	"time"

	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/entity"
)

type reconciliationRepositoryStub struct {
	run   *entity.ReconciliationRun
	items []entity.ReconciliationItem
}

func (s *reconciliationRepositoryStub) CreateRunWithItems(
	_ context.Context,
	run *entity.ReconciliationRun,
	items []entity.ReconciliationItem,
) error {
	s.run = run
	s.items = append([]entity.ReconciliationItem(nil), items...)
	return nil
}

func TestReconciliationServicePersistsOnlyMismatches(t *testing.T) {
	t.Parallel()
	repo := &reconciliationRepositoryStub{}
	svc := NewReconciliationService(repo)

	run, items, err := svc.Reconcile(
		context.Background(),
		"custodian-a",
		time.Date(2026, 9, 29, 0, 0, 0, 0, time.UTC),
		[]Balance{
			{AccountID: "a", Currency: "USD", AmountMinor: 100},
			{AccountID: "b", Currency: "USD", AmountMinor: 200},
			{AccountID: "internal-only", Currency: "EUR", AmountMinor: 50},
		},
		[]Balance{
			{AccountID: "a", Currency: "USD", AmountMinor: 100},
			{AccountID: "b", Currency: "USD", AmountMinor: 175},
			{AccountID: "external-only", Currency: "EUR", AmountMinor: 75},
		},
	)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if run.Status != "mismatched" || run.TotalCount != 4 || run.MatchCount != 1 || run.MismatchCount != 3 {
		t.Fatalf("unexpected run summary: %+v", run)
	}
	if len(items) != 3 {
		t.Fatalf("item count = %d, want 3", len(items))
	}
	if items[0].AccountID != "b" || items[0].DifferenceMinor != 25 || items[0].Reason != "amount_mismatch" {
		t.Fatalf("unexpected amount mismatch: %+v", items[0])
	}
	if items[1].Reason != "missing_internal" || items[1].DifferenceMinor != -75 {
		t.Fatalf("unexpected external-only item: %+v", items[1])
	}
	if items[2].Reason != "missing_external" || items[2].DifferenceMinor != 50 {
		t.Fatalf("unexpected internal-only item: %+v", items[2])
	}
	if repo.run != run || len(repo.items) != len(items) {
		t.Fatal("run and mismatch items were not persisted together")
	}
}
