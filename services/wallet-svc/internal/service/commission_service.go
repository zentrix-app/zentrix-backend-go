package service

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/domain/repository"
)

var (
	ErrInvalidCommissionInput = errors.New("invalid commission input")
	ErrCommissionOverflow     = errors.New("commission amount overflows int64")
)

type CommissionRequest struct {
	AgreementKey     string
	FillID           string
	GrossAmountMinor int64
	Currency         string
	OccurredAt       time.Time
}

type CommissionService struct {
	repository repository.CommissionRepository
}

func NewCommissionService(repo repository.CommissionRepository) *CommissionService {
	return &CommissionService{repository: repo}
}

func (s *CommissionService) CalculateAndPost(
	ctx context.Context,
	request CommissionRequest,
) (*entity.CommissionTransaction, error) {
	if request.AgreementKey == "" || request.FillID == "" || request.Currency == "" ||
		request.GrossAmountMinor < 0 || request.OccurredAt.IsZero() {
		return nil, ErrInvalidCommissionInput
	}

	agreement, err := s.repository.FindEffectiveAgreement(ctx, request.AgreementKey, request.OccurredAt)
	if err != nil {
		return nil, err
	}
	if agreement.Currency != request.Currency || agreement.RateBasisPoints < 0 || agreement.FixedAmountMinor < 0 {
		return nil, fmt.Errorf("%w: agreement terms", ErrInvalidCommissionInput)
	}

	amount, err := calculateCommissionMinor(
		request.GrossAmountMinor,
		agreement.RateBasisPoints,
		agreement.FixedAmountMinor,
	)
	if err != nil {
		return nil, err
	}

	transaction := &entity.CommissionTransaction{
		ImmutableEntity:       entity.ImmutableEntity{ID: uuid.New()},
		AgreementID:           agreement.ID,
		FillID:                request.FillID,
		BeneficiaryID:         agreement.BeneficiaryID,
		GrossAmountMinor:      request.GrossAmountMinor,
		CommissionAmountMinor: amount,
		Currency:              request.Currency,
		OccurredAt:            request.OccurredAt.UTC(),
	}
	if err := s.repository.CreateTransaction(ctx, transaction); err != nil {
		return nil, err
	}
	return transaction, nil
}

func calculateCommissionMinor(gross, basisPoints, fixed int64) (int64, error) {
	value := new(big.Int).Mul(big.NewInt(gross), big.NewInt(basisPoints))
	value.Quo(value, big.NewInt(10_000))
	value.Add(value, big.NewInt(fixed))
	if !value.IsInt64() {
		return 0, ErrCommissionOverflow
	}
	return value.Int64(), nil
}

// SelectEffectiveAgreement selects the newest applicable version using a
// half-open effective interval [EffectiveFrom, EffectiveTo).
func SelectEffectiveAgreement(
	agreements []entity.CommissionAgreement,
	occurredAt time.Time,
) (*entity.CommissionAgreement, error) {
	candidates := make([]entity.CommissionAgreement, 0, len(agreements))
	for _, agreement := range agreements {
		if agreement.EffectiveFrom.After(occurredAt) {
			continue
		}
		if agreement.EffectiveTo != nil && !occurredAt.Before(*agreement.EffectiveTo) {
			continue
		}
		candidates = append(candidates, agreement)
	}
	if len(candidates) == 0 {
		return nil, repository.ErrEffectiveAgreementNotFound
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].EffectiveFrom.Equal(candidates[j].EffectiveFrom) {
			return candidates[i].Version > candidates[j].Version
		}
		return candidates[i].EffectiveFrom.After(candidates[j].EffectiveFrom)
	})
	return &candidates[0], nil
}
