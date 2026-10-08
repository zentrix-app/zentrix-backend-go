package service

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/khuongphamduyme-commits/go-core/auth-svc/internal/domain/entity"
)

type commissionRepositoryStub struct {
	agreement  *entity.CommissionAgreement
	occurredAt time.Time
	created    *entity.CommissionTransaction
}

func (s *commissionRepositoryStub) FindEffectiveAgreement(
	_ context.Context,
	_ string,
	occurredAt time.Time,
) (*entity.CommissionAgreement, error) {
	s.occurredAt = occurredAt
	return s.agreement, nil
}

func (s *commissionRepositoryStub) CreateTransaction(
	_ context.Context,
	transaction *entity.CommissionTransaction,
) error {
	s.created = transaction
	return nil
}

func TestSelectEffectiveAgreementChoosesNewestVersion(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 9, 29, 10, 0, 0, 0, time.UTC)
	oldEnd := now.Add(-time.Hour)
	agreements := []entity.CommissionAgreement{
		{Version: 1, EffectiveFrom: now.Add(-48 * time.Hour), EffectiveTo: &oldEnd},
		{Version: 2, EffectiveFrom: now.Add(-time.Hour)},
		{Version: 3, EffectiveFrom: now.Add(time.Hour)},
	}

	selected, err := SelectEffectiveAgreement(agreements, now)
	if err != nil {
		t.Fatalf("SelectEffectiveAgreement() error = %v", err)
	}
	if selected.Version != 2 {
		t.Fatalf("selected version = %d, want 2", selected.Version)
	}
}

func TestCommissionServiceCalculatesAndPosts(t *testing.T) {
	t.Parallel()
	occurredAt := time.Date(2026, 9, 29, 11, 30, 0, 0, time.FixedZone("ICT", 7*60*60))
	agreementID := uuid.New()
	beneficiaryID := uuid.New()
	repo := &commissionRepositoryStub{agreement: &entity.CommissionAgreement{
		ImmutableEntity:  entity.ImmutableEntity{ID: agreementID},
		BeneficiaryID:    beneficiaryID,
		Currency:         "USD",
		RateBasisPoints:  250,
		FixedAmountMinor: 25,
	}}
	svc := NewCommissionService(repo)

	transaction, err := svc.CalculateAndPost(context.Background(), CommissionRequest{
		AgreementKey:     "broker-standard",
		FillID:           "fill-42",
		GrossAmountMinor: 10_000,
		Currency:         "USD",
		OccurredAt:       occurredAt,
	})
	if err != nil {
		t.Fatalf("CalculateAndPost() error = %v", err)
	}
	if transaction.CommissionAmountMinor != 275 {
		t.Fatalf("commission = %d, want 275", transaction.CommissionAmountMinor)
	}
	if !repo.occurredAt.Equal(occurredAt) {
		t.Fatalf("agreement lookup time = %v, want %v", repo.occurredAt, occurredAt)
	}
	if repo.created != transaction {
		t.Fatal("transaction was not persisted")
	}
	if transaction.AgreementID != agreementID || transaction.BeneficiaryID != beneficiaryID {
		t.Fatal("transaction did not retain agreement and beneficiary")
	}
}
