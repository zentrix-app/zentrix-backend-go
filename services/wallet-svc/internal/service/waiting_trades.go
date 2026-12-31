package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

const waitingBatch = 500

// RecallApplier runs the recorded recalls of a trade (IngestFailureService).
type RecallApplier interface {
	ApplyRecalls(ctx context.Context, tenantID uuid.UUID, ticket string) error
	ApplyMissedRecalls(ctx context.Context) error
}

// PendingTreeSyncer applies the tree reports that are still open (TreeSyncService).
type PendingTreeSyncer interface {
	SyncPending(ctx context.Context) error
}

// WaitingTradeService splits the PENDING trades of everyone who has a place in the tree by now.
type WaitingTradeService struct {
	tree      PendingTreeSyncer
	trades    repository.TransactionRepository
	affiliate AffiliateService
	recalls   RecallApplier
}

func NewWaitingTradeService(tree PendingTreeSyncer, trades repository.TransactionRepository, affiliate AffiliateService, recalls RecallApplier) *WaitingTradeService {
	return &WaitingTradeService{tree: tree, trades: trades, affiliate: affiliate, recalls: recalls}
}

// RunOnce splits each trade in its own transaction. One that fails is reported and does not hold up the others. A run that
// stopped between a split and its recalls is completed by the next one.
func (s *WaitingTradeService) RunOnce(ctx context.Context) error {
	failed := []error{s.tree.SyncPending(ctx), s.recalls.ApplyMissedRecalls(ctx)}
	for last := (repository.WaitingTrade{}); ; {
		batch, err := s.trades.ListSplittable(ctx, last, waitingBatch)
		if err != nil {
			return errors.Join(append(failed, fmt.Errorf("list waiting trades: %w", err))...)
		}
		for _, w := range batch {
			done, err := s.affiliate.SplitWaiting(ctx, w.ID)
			if err == nil && done != nil {
				err = s.recalls.ApplyRecalls(ctx, w.TenantID, w.Ticket)
			}
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				failed = append(failed, err)
			}
		}
		if len(batch) < waitingBatch {
			return errors.Join(failed...)
		}
		last = batch[len(batch)-1]
	}
}
