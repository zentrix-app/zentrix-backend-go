package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/repository"
)

var (
	ErrIngestFailureNotOpen = errors.New("this line was already resolved or ignored")
	ErrIngestFailureSource  = errors.New("this line was refused by the broker service, retry it there")
	// ErrStillRefused wraps the reason a retried event was refused again.
	ErrStillRefused = errors.New("still refused")
)

const (
	maxFailureRef = 120
	// recallAppliedNote is shown to admins on a recall that was applied without them.
	recallAppliedNote = "Tự xử lý khi nhận được lệnh gốc"
)

// ApplyRebateEvent hands a validated broker event to the commission engine.
func ApplyRebateEvent(ctx context.Context, svc AffiliateService, ev *contracts.RebateEvent) error {
	var err error
	switch ev.Type {
	case contracts.RebateEventTrade:
		t := ev.Trade
		_, _, err = svc.ProcessTrade(ctx, IngestTradeCommand{
			TenantID:              ev.TenantID,
			TenantUserID:          t.TenantUserID,
			AllowLateClaim:        true,
			TradingAccountID:      t.TradingAccountID,
			ExternalTransactionID: t.Ticket,
			Symbol:                t.Symbol,
			Lots:                  t.Lots,
			OpenTime:              t.OpenTime,
			CloseTime:             t.CloseTime,
			RebateAmount:          t.RebateAmount,
			RebateCurrency:        t.RebateCurrency,
		})
	case contracts.RebateEventClawback:
		c := ev.Clawback
		_, _, err = svc.ProcessClawback(ctx, IngestClawbackCommand{
			TenantID:                      ev.TenantID,
			ExternalTransactionID:         c.ClawbackID,
			OriginalExternalTransactionID: c.OriginalTicket,
			RecallAmount:                  c.Amount,
			Currency:                      c.Currency,
			Reason:                        c.Reason,
			AccountNumber:                 c.AccountNumber,
		})
	}
	return err
}

// IngestFailureService keeps the broker events the commission engine refused until an admin settles them.
type IngestFailureService struct {
	txManager repository.TransactionManager
	repo      *repository.IngestFailureRepository
	affiliate AffiliateService
	audit     AuditFunc
}

func NewIngestFailureService(txManager repository.TransactionManager, repo *repository.IngestFailureRepository, affiliate AffiliateService, audit AuditFunc) *IngestFailureService {
	return &IngestFailureService{txManager: txManager, repo: repo, affiliate: affiliate, audit: audit}
}

// Record stores a refused event. The event needs a tenant and a known type.
func (s *IngestFailureService) Record(ctx context.Context, ev *contracts.RebateEvent, payload []byte, cause error) error {
	ref, statementDate := "", (*string)(nil)
	switch {
	case ev.Trade != nil:
		ref = ev.Trade.Ticket
	case ev.Clawback != nil:
		ref = ev.Clawback.ClawbackID
		if _, err := time.Parse(time.DateOnly, ev.Clawback.StatementDate); err == nil {
			statementDate = &ev.Clawback.StatementDate
		}
	}
	ref, reason := failureRef(ref, payload), failureReason(cause)
	err := s.repo.RecordWallet(ctx, ev.TenantID, string(ev.Type), ref, statementDate, payload, reason)
	if isDataException(err) {
		// JSONB refuses e.g. a NUL character or broken UTF-8. Keep the bytes; such an event is never accepted anyway.
		wrapped, encodeErr := json.Marshal(map[string][]byte{"payload_base64": payload})
		if encodeErr != nil {
			return encodeErr
		}
		err = s.repo.RecordWallet(ctx, ev.TenantID, string(ev.Type), ref, statementDate, wrapped, reason)
	}
	if err != nil {
		return fmt.Errorf("record refused event %s: %w", ref, err)
	}
	return nil
}

// ApplyRecalls runs the recorded clawbacks of a trade that exists by now, each in its own transaction. Call it after the
// trade commits, and after recording a recall whose trade was missing: whichever of the two commits last finds the other.
// A recall refused for another reason stays OPEN with that reason; an error means some were not tried.
func (s *IngestFailureService) ApplyRecalls(ctx context.Context, tenantID uuid.UUID, ticket string) error {
	ids, err := s.repo.RunnableRecalls(ctx, tenantID, ticket)
	if err != nil {
		return fmt.Errorf("find recalls of %s: %w", ticket, err)
	}
	for _, id := range ids {
		_, refused, err := s.run(ctx, id, func(txCtx context.Context, _ *entity.IngestFailure) error {
			return s.repo.Close(txCtx, id, entity.IngestFailureResolved, recallAppliedNote, nil)
		})
		if refused != nil {
			_, err = s.change(ctx, id, func(txCtx context.Context, f *entity.IngestFailure) error {
				if reason := failureReason(refused); reason != f.Reason {
					return s.repo.MarkRefused(txCtx, id, reason)
				}
				return nil
			})
		}
		// Not open any more: an admin or another replica was faster.
		if err != nil && !errors.Is(err, ErrIngestFailureNotOpen) {
			return fmt.Errorf("apply recall of %s: %w", ticket, err)
		}
	}
	return nil
}

// ApplyMissedRecalls runs the recalls that still wait for a trade which was split meanwhile.
func (s *IngestFailureService) ApplyMissedRecalls(ctx context.Context) error {
	missed, err := s.repo.MissedRecalls(ctx, failureReason(ErrOriginalTradePending))
	if err != nil {
		return fmt.Errorf("find missed recalls: %w", err)
	}
	failed := make([]error, len(missed))
	for i, m := range missed {
		failed[i] = s.ApplyRecalls(ctx, m.TenantID, m.Ticket)
	}
	return errors.Join(failed...)
}

func (s *IngestFailureService) Get(ctx context.Context, id uuid.UUID) (*entity.IngestFailure, error) {
	return s.repo.Find(ctx, id)
}

// Retry runs the stored event again; a second refusal is counted and returned as ErrStillRefused.
func (s *IngestFailureService) Retry(ctx context.Context, id, adminID uuid.UUID) (*entity.IngestFailure, error) {
	failure, refused, err := s.run(ctx, id, func(txCtx context.Context, f *entity.IngestFailure) error {
		if err := s.repo.Close(txCtx, id, entity.IngestFailureResolved, "", &adminID); err != nil {
			return err
		}
		return s.audit(txCtx, failureAudit(f, adminID, "ingest_failure.retry", map[string]any{"status": entity.IngestFailureResolved}))
	})
	if refused == nil {
		return failure, err
	}

	// The refused attempt was rolled back; count it on its own.
	reason := failureReason(refused)
	if _, err := s.change(ctx, id, func(txCtx context.Context, f *entity.IngestFailure) error {
		if err := s.repo.MarkRefused(txCtx, id, reason); err != nil {
			return err
		}
		return s.audit(txCtx, failureAudit(f, adminID, "ingest_failure.retry", map[string]any{"status": f.Status, "reason": reason}))
	}); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%w: %s", ErrStillRefused, reason)
}

// run processes the stored event and accepted in one transaction. refused is set when the event was refused again;
// everything is rolled back then.
func (s *IngestFailureService) run(ctx context.Context, id uuid.UUID, accepted func(ctx context.Context, f *entity.IngestFailure) error) (updated *entity.IngestFailure, refused, err error) {
	updated, err = s.change(ctx, id, func(txCtx context.Context, f *entity.IngestFailure) error {
		if f.Source != entity.IngestSourceWallet {
			return ErrIngestFailureSource
		}
		var ev contracts.RebateEvent
		if refused = json.Unmarshal(f.Payload, &ev); refused == nil {
			refused = ev.Validate()
		}
		if refused != nil {
			return refused
		}
		if err := ApplyRebateEvent(txCtx, s.affiliate, &ev); err != nil {
			if IsPermanent(err) {
				refused = err
			}
			return err
		}
		return accepted(txCtx, f)
	})
	return updated, refused, err
}

// Ignore closes a failure of any source without processing it.
func (s *IngestFailureService) Ignore(ctx context.Context, id uuid.UUID, reason string, adminID uuid.UUID) (*entity.IngestFailure, error) {
	reason, err := cleanReason(reason)
	if err != nil {
		return nil, err
	}
	return s.change(ctx, id, func(txCtx context.Context, f *entity.IngestFailure) error {
		if err := s.repo.Close(txCtx, id, entity.IngestFailureIgnored, reason, &adminID); err != nil {
			return err
		}
		return s.audit(txCtx, failureAudit(f, adminID, "ingest_failure.ignore", map[string]any{"status": entity.IngestFailureIgnored, "reason": reason}))
	})
}

// change runs fn on the locked OPEN failure and returns its new state.
func (s *IngestFailureService) change(ctx context.Context, id uuid.UUID, fn func(ctx context.Context, f *entity.IngestFailure) error) (*entity.IngestFailure, error) {
	var updated *entity.IngestFailure
	err := s.txManager.WithinTransaction(ctx, func(txCtx context.Context) error {
		f, err := s.repo.FindForUpdate(txCtx, id)
		if err != nil {
			return err
		}
		if f.Status != entity.IngestFailureOpen {
			return ErrIngestFailureNotOpen
		}
		if err := fn(txCtx, f); err != nil {
			return err
		}
		updated, err = s.repo.Find(txCtx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func failureAudit(f *entity.IngestFailure, adminID uuid.UUID, action string, newValue any) adminaccess.Entry {
	return adminaccess.Entry{
		AdminID:    adminID,
		Action:     action,
		Category:   adminaccess.CategoryStatement,
		TenantID:   &f.TenantID,
		TargetType: "ingest_failure",
		TargetID:   f.ID.String(),
		OldValue:   map[string]any{"status": f.Status, "source": f.Source, "kind": f.Kind, "ref": f.Ref, "reason": f.Reason},
		NewValue:   newValue,
	}
}

// failureRef is the id of the refused line, shortened with a hash when it does not fit or cannot be stored.
func failureRef(ref string, payload []byte) string {
	if utf8.ValidString(ref) && !strings.ContainsRune(ref, 0) && strings.TrimSpace(ref) != "" && utf8.RuneCountInString(ref) <= maxFailureRef {
		return ref
	}
	source := []byte(ref)
	if strings.TrimSpace(ref) == "" {
		source = payload
	}
	sum := sha256.Sum256(source)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func failureReason(err error) string {
	reason := strings.ReplaceAll(strings.ToValidUTF8(err.Error(), "?"), "\x00", "")
	if r := []rune(reason); len(r) > maxReasonLength {
		reason = string(r[:maxReasonLength])
	}
	return reason
}
