package worker

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
)

const TreeGroup = "wallet-tree-consumer"

// TreeSyncer applies a tenant's pending tree reports (service.TreeSyncService).
type TreeSyncer interface {
	Sync(ctx context.Context, tenantID uuid.UUID) error
}

// TreeSyncWorker consumes contracts.TopicTreeEvents, so a tree changes even while nobody trades.
type TreeSyncWorker struct {
	subscriber messaging.Subscriber
	tree       TreeSyncer
	synced     func()
	logger     logger.Logger
	cancel     context.CancelFunc
	mu         sync.Mutex
}

// NewTreeSyncWorker calls synced after every sync.
func NewTreeSyncWorker(sub messaging.Subscriber, tree TreeSyncer, synced func(), log logger.Logger) *TreeSyncWorker {
	return &TreeSyncWorker{subscriber: sub, tree: tree, synced: synced, logger: log}
}

// Start subscribes to the tree events topic.
func (w *TreeSyncWorker) Start(ctx context.Context) error {
	w.mu.Lock()
	ctx, w.cancel = context.WithCancel(ctx)
	w.mu.Unlock()
	return w.subscriber.Subscribe(ctx, contracts.TopicTreeEvents, TreeGroup, w.Handle)
}

// Handle syncs the tenant; an error has the event delivered again. A message that names no tenant is dropped.
func (w *TreeSyncWorker) Handle(ctx context.Context, key string, payload []byte) error {
	var ev contracts.TreeChanged
	if err := json.Unmarshal(payload, &ev); err != nil || ev.SchemaVersion != contracts.CurrentSchemaVersion || ev.TenantID == uuid.Nil {
		w.logger.WithContext(ctx).Error("drop invalid tree event", logger.Error(err), logger.String("key", key))
		return nil
	}
	if err := w.tree.Sync(ctx, ev.TenantID); err != nil {
		w.logger.WithContext(ctx).Error("broker tree not applied, will retry", logger.Error(err), logger.String("key", key))
		return err
	}
	w.synced()
	return nil
}

// Stop terminates the worker.
func (w *TreeSyncWorker) Stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cancel != nil {
		w.cancel()
	}
}
