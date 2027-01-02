package service

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrInvalidPlatformFeeRate  = errors.New("a platform fee needs a symbol of at most 20 characters, or *, and a rate from 0 to 1000 USD per lot with at most 6 decimals")
	ErrInvalidPlatformTransfer = errors.New("a transfer needs a positive amount with at most 6 decimals, an address of 0x and 40 hex digits, a transaction hash of 0x and 64 hex digits and a time that is not in the future")
)

var (
	maxFeePerLot = decimal.NewFromInt(1000)
	txHashRegex  = regexp.MustCompile(`^0x[0-9a-fA-F]{64}$`)
)

// transferClockSkew lets the clock of the admin's browser run a little ahead.
const transferClockSkew = 5 * time.Minute

type PlatformTransferCommand struct {
	Amount            decimal.Decimal
	ToAddress, TxHash string
	TransferredAt     time.Time
	Note              string
	AdminID           uuid.UUID
}

// TreeLocker stops the split of a broker's trades while a rate changes (TenantUserRepository).
type TreeLocker interface {
	LockTree(ctx context.Context, tenantID uuid.UUID) error
}

// PlatformService sets Zentrix's fee per lot and records what left its wallet.
type PlatformService struct {
	txManager repository.TransactionManager
	repo      *repository.PlatformRepository
	tree      TreeLocker
	audit     AuditFunc
}

func NewPlatformService(txManager repository.TransactionManager, repo *repository.PlatformRepository, tree TreeLocker, audit AuditFunc) *PlatformService {
	return &PlatformService{txManager: txManager, repo: repo, tree: tree, audit: audit}
}

// SetRate applies to trades closed from now on. The lock makes "now" later than every trade already split at the old rate.
func (s *PlatformService) SetRate(ctx context.Context, tenantID uuid.UUID, symbol string, usdPerLot decimal.Decimal, adminID uuid.UUID) (*entity.PlatformFeeRate, error) {
	symbol, ok := feeSymbol(symbol)
	if !ok || !microAmount(usdPerLot) || usdPerLot.IsNegative() || usdPerLot.GreaterThan(maxFeePerLot) {
		return nil, ErrInvalidPlatformFeeRate
	}
	var rate *entity.PlatformFeeRate
	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.tree.LockTree(txCtx, tenantID); err != nil {
			return err
		}
		current, err := s.repo.CurrentRate(txCtx, tenantID, symbol)
		if err != nil && !errors.Is(err, repository.ErrPlatformFeeRateNotFound) {
			return err
		}
		if current != nil && current.UsdPerLot.Equal(usdPerLot) {
			rate = current
			return nil
		}
		from, err := s.repo.NextRateStart(txCtx, tenantID, symbol)
		if err != nil {
			return err
		}
		var before any
		if current != nil {
			if err := s.repo.EndRate(txCtx, current.ID, from); err != nil {
				return err
			}
			before = map[string]any{"usd_per_lot": current.UsdPerLot}
		}
		if rate, err = s.repo.CreateRate(txCtx, tenantID, symbol, usdPerLot, from, adminID); err != nil {
			return err
		}
		return s.audit(txCtx, platformAudit(adminID, "platform_fee.set", "tenant", tenantID, before,
			map[string]any{"symbol": rate.Symbol, "usd_per_lot": rate.UsdPerLot, "effective_from": rate.EffectiveFrom}))
	})
	if isDataException(err) { // e.g. a NUL character, or a symbol that is longer in upper case
		return nil, ErrInvalidPlatformFeeRate
	}
	if err != nil {
		return nil, err
	}
	return rate, nil
}

// EndRate leaves the symbol with the broker's default, and the default with no fee.
func (s *PlatformService) EndRate(ctx context.Context, tenantID uuid.UUID, symbol string, adminID uuid.UUID) error {
	symbol, ok := feeSymbol(symbol)
	if !ok {
		return ErrInvalidPlatformFeeRate
	}
	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		if err := s.tree.LockTree(txCtx, tenantID); err != nil {
			return err
		}
		current, err := s.repo.CurrentRate(txCtx, tenantID, symbol)
		if err != nil {
			return err
		}
		at, err := s.repo.NextRateStart(txCtx, tenantID, symbol)
		if err != nil {
			return err
		}
		if err := s.repo.EndRate(txCtx, current.ID, at); err != nil {
			return err
		}
		return s.audit(txCtx, platformAudit(adminID, "platform_fee.end", "tenant", tenantID,
			map[string]any{"symbol": current.Symbol, "usd_per_lot": current.UsdPerLot}, map[string]any{"effective_to": at}))
	})
	if isDataException(err) {
		return ErrInvalidPlatformFeeRate
	}
	return err
}

func (s *PlatformService) RecordTransfer(ctx context.Context, cmd PlatformTransferCommand) (*entity.PlatformTransfer, error) {
	note, err := cleanNote(cmd.Note)
	if err != nil {
		return nil, err
	}
	address, hash := strings.TrimSpace(cmd.ToAddress), strings.TrimSpace(cmd.TxHash)
	if !microAmount(cmd.Amount) || !cmd.Amount.IsPositive() || cmd.Amount.GreaterThanOrEqual(maxAdjustment) || !evmAddressRegex.MatchString(address) || strings.Trim(address, "0xX") == "" ||
		!txHashRegex.MatchString(hash) || cmd.TransferredAt.IsZero() || cmd.TransferredAt.After(time.Now().Add(transferClockSkew)) {
		return nil, ErrInvalidPlatformTransfer
	}
	return s.transfer(ctx, func(txCtx context.Context) (*entity.PlatformTransfer, adminaccess.Entry, error) {
		t, err := s.repo.RecordTransfer(txCtx, entity.PlatformTransfer{
			AmountUsd: cmd.Amount, ToAddress: strings.ToLower(address), TxHash: strings.ToLower(hash), Note: note, TransferredAt: cmd.TransferredAt.UTC(),
		}, cmd.AdminID)
		if err != nil {
			return nil, adminaccess.Entry{}, err
		}
		return t, platformAudit(cmd.AdminID, "platform_transfer.record", "platform_transfer", t.ID, nil, map[string]any{
			"amount_usd": t.AmountUsd, "to_address": t.ToAddress, "tx_hash": t.TxHash, "transferred_at": t.TransferredAt, "note": t.Note,
		}), nil
	})
}

func (s *PlatformService) VoidTransfer(ctx context.Context, id uuid.UUID, reason string, adminID uuid.UUID) (*entity.PlatformTransfer, error) {
	reason, err := cleanReason(reason)
	if err != nil {
		return nil, err
	}
	return s.transfer(ctx, func(txCtx context.Context) (*entity.PlatformTransfer, adminaccess.Entry, error) {
		t, err := s.repo.VoidTransfer(txCtx, id, reason, adminID)
		if err != nil {
			return nil, adminaccess.Entry{}, err
		}
		return t, platformAudit(adminID, "platform_transfer.void", "platform_transfer", id,
			map[string]any{"amount_usd": t.AmountUsd, "tx_hash": t.TxHash}, map[string]any{"void_reason": reason}), nil
	})
}

// transfer commits a change of a transfer together with its audit entry.
func (s *PlatformService) transfer(ctx context.Context, fn func(ctx context.Context) (*entity.PlatformTransfer, adminaccess.Entry, error)) (*entity.PlatformTransfer, error) {
	var changed *entity.PlatformTransfer
	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		t, entry, err := fn(txCtx)
		if err != nil {
			return err
		}
		changed = t
		return s.audit(txCtx, entry)
	})
	if err != nil {
		return nil, err
	}
	return changed, nil
}

// platformAudit names no tenant: operators read the audit log of their brokers and must not learn the fee.
func platformAudit(adminID uuid.UUID, action, target string, id uuid.UUID, oldValue, newValue any) adminaccess.Entry {
	return adminaccess.Entry{AdminID: adminID, Action: action, Category: adminaccess.CategorySettlement,
		TargetType: target, TargetID: id.String(), OldValue: oldValue, NewValue: newValue}
}

func feeSymbol(symbol string) (string, bool) {
	symbol = strings.TrimSpace(symbol)
	return symbol, symbol != "" && utf8.ValidString(symbol) && utf8.RuneCountInString(symbol) <= maxSymbol
}

// microAmount accepts at most 6 decimals. It looks at the exponent first: comparing 1e999999999 would never end.
func microAmount(d decimal.Decimal) bool {
	return d.Exponent() >= -30 && d.Exponent() <= 20 && d.Equal(entity.Truncate6(d))
}
