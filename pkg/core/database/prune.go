package database

import (
	"context"
	"time"
)

const (
	pruneEvery = 24 * time.Hour
	// Small batches with a pause keep the first clean-up of a large table from holding locks or starving live queries.
	pruneBatchSize = 1000
	prunePause     = 100 * time.Millisecond
	pruneTimeout   = 30 * time.Second
)

// PruneLoop runs deleteBatch until nothing is left to delete, now and then once a day, until ctx ends. deleteBatch deletes at
// most limit rows and returns how many; an error is passed to onError and tried again the next day.
func PruneLoop(ctx context.Context, deleteBatch func(ctx context.Context, limit int) (int64, error), onError func(error)) {
	for {
		if err := pruneAll(ctx, deleteBatch); err != nil && ctx.Err() == nil {
			onError(err)
		}
		if sleepContext(ctx, pruneEvery) != nil {
			return
		}
	}
}

func pruneAll(ctx context.Context, deleteBatch func(ctx context.Context, limit int) (int64, error)) error {
	for {
		batchCtx, cancel := context.WithTimeout(ctx, pruneTimeout)
		n, err := deleteBatch(batchCtx, pruneBatchSize)
		cancel()
		if err != nil || n < pruneBatchSize {
			return err
		}
		if err := sleepContext(ctx, prunePause); err != nil {
			return err
		}
	}
}
