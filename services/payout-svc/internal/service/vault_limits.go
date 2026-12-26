package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

const vaultReadTimeout = 10 * time.Second

// VaultReader reads the vault's current on-chain payout limits in token units.
type VaultReader func(ctx context.Context) (maxPayout, daily decimal.Decimal, err error)

// VaultLimits keeps the effective limits (config clamped to the vault) fresh while the server runs.
type VaultLimits struct {
	configured Limits
	read       VaultReader
	log        logger.Logger

	mu      sync.RWMutex
	current Limits

	stopOnce sync.Once
	stopCh   chan struct{}
	wg       sync.WaitGroup
}

// NewVaultLimits starts from the configured limits; a nil reader (no vault) keeps them forever.
func NewVaultLimits(configured Limits, read VaultReader, log logger.Logger) *VaultLimits {
	if log == nil {
		log = logger.NewNopLogger()
	}
	return &VaultLimits{configured: configured, current: configured, read: read, log: log, stopCh: make(chan struct{})}
}

// Current returns the last known effective limits.
func (v *VaultLimits) Current() Limits {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.current
}

// Refresh re-reads the vault; on any error the last known limits stay in force.
func (v *VaultLimits) Refresh(ctx context.Context) error {
	if v.read == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, vaultReadTimeout)
	defer cancel()
	maxPayout, daily, err := v.read(ctx)
	if err != nil {
		return fmt.Errorf("read vault payout limits: %w", err)
	}
	if !maxPayout.IsPositive() || !daily.IsPositive() {
		return fmt.Errorf("vault reports non-positive payout limits (max %s, daily %s)", maxPayout, daily)
	}
	next := Limits{
		MaxPerPayout: decimal.Min(v.configured.MaxPerPayout, maxPayout),
		Daily:        decimal.Min(v.configured.Daily, daily),
	}
	v.mu.Lock()
	prev := v.current
	v.current = next
	v.mu.Unlock()
	if !prev.MaxPerPayout.Equal(next.MaxPerPayout) || !prev.Daily.Equal(next.Daily) {
		v.log.WithContext(ctx).Warn("effective payout limits changed",
			logger.String("max_per_payout", next.MaxPerPayout.String()), logger.String("daily", next.Daily.String()),
			logger.String("configured_max", v.configured.MaxPerPayout.String()), logger.String("vault_max", maxPayout.String()))
	}
	return nil
}

// Start refreshes the limits every interval until Stop or ctx ends.
func (v *VaultLimits) Start(ctx context.Context, interval time.Duration) {
	if v.read == nil {
		return
	}
	v.wg.Add(1)
	go func() {
		defer v.wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-v.stopCh:
				return
			case <-ticker.C:
				if err := v.Refresh(ctx); err != nil {
					v.log.WithContext(ctx).Warn("vault limits refresh failed, keeping the last known values", logger.Error(err))
				}
			}
		}
	}()
}

func (v *VaultLimits) Stop() {
	v.stopOnce.Do(func() { close(v.stopCh) })
	v.wg.Wait()
}
