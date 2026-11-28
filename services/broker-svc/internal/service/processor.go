package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/messaging"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

var (
	ErrAccountOwnerConflict = errors.New("account already belongs to another client")
	ErrAccountTypeChange    = errors.New("account type/currency differs from what was reported before")
	ErrUnknownAccount       = errors.New("account is unknown (no trade or ACCOUNT_UPSERT for it yet)")
	ErrInvalidEnvelope      = errors.New("invalid envelope")
)

// Store persists what the broker reports. It works on the shared database
// (trading_accounts, broker_clients, broker_statements; reads tenant_users).
type Store interface {
	// WithinTransaction runs fn in one transaction; row locks last until it returns.
	WithinTransaction(ctx context.Context, fn func(context.Context) error) error
	UpsertClient(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) error
	// FindAccount returns nil, nil when the account is unknown.
	FindAccount(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error)
	// FindAccountForUpdate is FindAccount plus a row lock (inside WithinTransaction).
	FindAccountForUpdate(ctx context.Context, tenantID uuid.UUID, accountNumber string) (*entity.TradingAccount, error)
	// CreateAccountIfAbsent inserts acc unless the account number exists, and
	// returns the stored row either way (locked when inside a transaction).
	CreateAccountIfAbsent(ctx context.Context, acc *entity.TradingAccount) (*entity.TradingAccount, error)
	SaveAccount(ctx context.Context, acc *entity.TradingAccount) error
	// FindMembershipByClient returns the membership whose SSO subject is the
	// broker client id, or nil, nil.
	FindMembershipByClient(ctx context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error)
	RecordStatement(ctx context.Context, rec *entity.StatementRecord) error
	// StatementHistory returns the tenant's earliest statement_date ("" if none) and PROCESSED/PARTIAL dates since from.
	StatementHistory(ctx context.Context, tenantID uuid.UUID, from string) (string, map[string]bool, error)
	ListPartners(ctx context.Context, tenantID uuid.UUID) ([]entity.PartnerView, error)
}

// LineResult describes a rejected line, so the broker can fix and resend it.
type LineResult struct {
	Kind   string `json:"kind"`
	Ref    string `json:"ref"`
	Reason string `json:"reason"`
}

// Result summarises a batch. Accepted lines are idempotent, so resending a
// whole batch after fixing the rejected lines is safe.
type Result struct {
	Accepted int          `json:"accepted"`
	Rejected int          `json:"rejected"`
	Errors   []LineResult `json:"errors,omitempty"`
}

func (r *Result) reject(kind, ref string, err error) {
	r.Rejected++
	r.Errors = append(r.Errors, LineResult{Kind: kind, Ref: ref, Reason: err.Error()})
}

// ProcessorOption configures Processor.
type ProcessorOption func(*Processor)

// WithOutbox configures Transactional Outbox persistence for rebate events.
func WithOutbox(outbox database.OutboxRepository) ProcessorOption {
	return func(p *Processor) {
		p.outboxRepo = outbox
	}
}

// Processor turns broker data into accounts, clients and rebate events.
type Processor struct {
	store      Store
	publisher  messaging.Publisher
	outboxRepo database.OutboxRepository
	logger     logger.Logger
	now        func() time.Time
}

func NewProcessor(store Store, pub messaging.Publisher, log logger.Logger, opts ...ProcessorOption) *Processor {
	p := &Processor{store: store, publisher: pub, logger: log, now: time.Now}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// ProcessWebhook handles a pushed batch. Clawbacks are not accepted here: the
// broker settles them per order on the daily statement.
func (p *Processor) ProcessWebhook(ctx context.Context, tenantID uuid.UUID, env *entity.WebhookEnvelope) (*Result, error) {
	if env.SchemaVersion != entity.SchemaVersion {
		return nil, fmt.Errorf("%w: unsupported schema_version %q", ErrInvalidEnvelope, env.SchemaVersion)
	}
	if len(env.Events) == 0 || len(env.Events) > entity.MaxWebhookEvents {
		return nil, fmt.Errorf("%w: events must contain 1..%d items", ErrInvalidEnvelope, entity.MaxWebhookEvents)
	}

	res := &Result{}
	for _, ev := range env.Events {
		ref := ev.EventID
		var err error
		switch ev.EventType {
		case entity.EventClientUpsert:
			var c entity.ClientUpsert
			if err = decodeStrict(ev.Data, &c); err == nil {
				reportedAt := ev.OccurredAt
				if reportedAt.IsZero() {
					reportedAt = p.now()
				}
				err = p.client(ctx, tenantID, c, reportedAt)
			}
		case entity.EventAccountUpsert:
			var a entity.AccountUpsert
			if err = decodeStrict(ev.Data, &a); err == nil {
				err = p.account(ctx, tenantID, a)
			}
		case entity.EventTradeClosed:
			var t entity.TradeLine
			if err = decodeStrict(ev.Data, &t); err == nil {
				err = p.trade(ctx, tenantID, t)
			}
		default:
			err = fmt.Errorf("unsupported event_type %q", ev.EventType)
		}
		if err != nil {
			if isInfra(err) {
				return nil, err
			}
			res.reject(ev.EventType, ref, err)
			continue
		}
		res.Accepted++
	}
	return res, nil
}

// ProcessStatement handles a daily statement (pulled or uploaded). Lines are
// applied clients -> accounts -> trades -> clawbacks, so a clawback finds the
// account (and, downstream, the trade) the same statement just reported.
func (p *Processor) ProcessStatement(ctx context.Context, tenantID uuid.UUID, st *entity.Statement, source string) (*Result, error) {
	rec := &entity.StatementRecord{
		ID: uuid.New(), TenantID: tenantID, StatementDate: st.StatementDate, Source: source,
		LinesTotal: len(st.Clients) + len(st.Accounts) + len(st.Trades) + len(st.Clawbacks),
		ReceivedAt: p.now().UTC(),
	}
	if err := st.ValidateHeader(); err != nil {
		p.recordFailure(ctx, rec, err)
		return nil, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}

	res := &Result{}
	apply := func(kind, ref string, err error) error {
		if err == nil {
			res.Accepted++
			return nil
		}
		if isInfra(err) {
			return err
		}
		res.reject(kind, ref, err)
		return nil
	}

	reportedAt, _ := time.Parse(time.DateOnly, st.StatementDate)
	var err error
	for _, c := range st.Clients {
		if err = apply("client", c.ClientID, p.client(ctx, tenantID, c, reportedAt)); err != nil {
			break
		}
	}
	for i := 0; err == nil && i < len(st.Accounts); i++ {
		a := st.Accounts[i]
		err = apply("account", a.AccountNumber, p.account(ctx, tenantID, a))
	}

	var outboxBatch []*database.OutboxMessage
	for i := 0; err == nil && i < len(st.Trades); i++ {
		t := st.Trades[i]
		if p.outboxRepo != nil {
			msg, tErr := p.buildTradeOutboxMessage(ctx, tenantID, t)
			if tErr == nil && msg != nil {
				outboxBatch = append(outboxBatch, msg)
				res.Accepted++
				continue
			}
			err = apply("trade", t.Ticket, tErr)
		} else {
			err = apply("trade", t.Ticket, p.trade(ctx, tenantID, t))
		}
	}
	for i := 0; err == nil && i < len(st.Clawbacks); i++ {
		c := st.Clawbacks[i]
		if p.outboxRepo != nil {
			msg, cErr := p.buildClawbackOutboxMessage(ctx, tenantID, c, st.StatementDate)
			if cErr == nil && msg != nil {
				outboxBatch = append(outboxBatch, msg)
				res.Accepted++
				continue
			}
			err = apply("clawback", c.ID(st.StatementDate), cErr)
		} else {
			err = apply("clawback", c.ID(st.StatementDate), p.clawback(ctx, tenantID, c, st.StatementDate))
		}
	}
	if err != nil {
		p.recordFailure(ctx, rec, err)
		return nil, err
	}

	rec.LinesAccepted, rec.LinesRejected = res.Accepted, res.Rejected
	rec.Status = entity.StatementProcessed
	if res.Rejected > 0 {
		rec.Status = entity.StatementPartial
	}

	if len(outboxBatch) > 0 && p.outboxRepo != nil {
		err = p.inTx(ctx, func(txCtx context.Context) error {
			if err := p.outboxRepo.SaveBatch(txCtx, nil, outboxBatch); err != nil {
				return err
			}
			return p.store.RecordStatement(txCtx, rec)
		})
	} else {
		err = p.store.RecordStatement(ctx, rec)
	}
	if err != nil {
		return nil, infra(err)
	}
	return res, nil
}

// IngestTrades handles trades from an admin CSV upload.
func (p *Processor) IngestTrades(ctx context.Context, tenantID uuid.UUID, trades []entity.TradeLine) (*Result, error) {
	res := &Result{}
	var outboxBatch []*database.OutboxMessage
	for _, t := range trades {
		if p.outboxRepo != nil {
			msg, err := p.buildTradeOutboxMessage(ctx, tenantID, t)
			if err != nil {
				if isInfra(err) {
					return nil, err
				}
				res.reject("trade", t.Ticket, err)
				continue
			}
			outboxBatch = append(outboxBatch, msg)
			res.Accepted++
		} else {
			if err := p.trade(ctx, tenantID, t); err != nil {
				if isInfra(err) {
					return nil, err
				}
				res.reject("trade", t.Ticket, err)
				continue
			}
			res.Accepted++
		}
	}

	if len(outboxBatch) > 0 && p.outboxRepo != nil {
		if err := p.inTx(ctx, func(txCtx context.Context) error {
			return p.outboxRepo.SaveBatch(txCtx, nil, outboxBatch)
		}); err != nil {
			return nil, infra(err)
		}
	}
	return res, nil
}

// ListPartners returns broker-reported partners for the admin choosing the F0.
func (p *Processor) ListPartners(ctx context.Context, tenantID uuid.UUID) ([]entity.PartnerView, error) {
	return p.store.ListPartners(ctx, tenantID)
}

func (p *Processor) client(ctx context.Context, tenantID uuid.UUID, c entity.ClientUpsert, reportedAt time.Time) error {
	if err := c.Validate(); err != nil {
		return err
	}
	return infra(p.store.UpsertClient(ctx, tenantID, c, reportedAt.UTC()))
}

func (p *Processor) account(ctx context.Context, tenantID uuid.UUID, a entity.AccountUpsert) error {
	if err := a.Validate(); err != nil {
		return err
	}
	owner, err := p.store.FindMembershipByClient(ctx, tenantID, a.ClientID)
	if err != nil {
		return infra(err)
	}

	return p.inTx(ctx, func(ctx context.Context) error {
		acc, err := p.store.FindAccountForUpdate(ctx, tenantID, a.AccountNumber)
		if err != nil {
			return infra(err)
		}
		if acc == nil {
			fresh := &entity.TradingAccount{
				ID: uuid.New(), TenantID: tenantID, TenantUserID: owner, ExternalClientID: &a.ClientID,
				AccountNumber: a.AccountNumber, Platform: &a.Platform, AccountType: a.AccountType,
				Currency: a.Currency, Status: a.Status,
			}
			if acc, err = p.store.CreateAccountIfAbsent(ctx, fresh); err != nil {
				return infra(err)
			}
			if acc.ID == fresh.ID {
				return nil
			}
		}

		// An account never moves to another client.
		if acc.ExternalClientID != nil && *acc.ExternalClientID != a.ClientID {
			return ErrAccountOwnerConflict
		}
		if acc.TenantUserID != nil && (owner == nil || *acc.TenantUserID != *owner) {
			return ErrAccountOwnerConflict
		}
		if acc.AccountType != a.AccountType || acc.Currency != a.Currency {
			return ErrAccountTypeChange
		}

		acc.ExternalClientID = &a.ClientID
		acc.Platform = &a.Platform
		acc.Status = a.Status
		if acc.TenantUserID == nil {
			acc.TenantUserID = owner
		}
		return infra(p.store.SaveAccount(ctx, acc))
	})
}

func (p *Processor) trade(ctx context.Context, tenantID uuid.UUID, t entity.TradeLine) error {
	if err := t.Validate(); err != nil {
		return err
	}
	acc, err := p.resolveAccount(ctx, tenantID, t)
	if err != nil {
		return err
	}

	ev := contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion,
		Type:          contracts.RebateEventTrade,
		TenantID:      tenantID,
		Trade: &contracts.TradeClosed{
			TenantUserID:     acc.TenantUserID, // nil: no member yet, the F0 keeps 100%
			TradingAccountID: acc.ID,
			AccountNumber:    acc.AccountNumber,
			Ticket:           t.Ticket,
			Symbol:           strings.ToUpper(t.Symbol),
			Lots:             t.Lots,
			OpenTime:         t.OpenTime,
			CloseTime:        t.CloseTime.UTC(),
			RebateAmount:     t.RebateAmount,
			RebateCurrency:   t.RebateCurrency,
		},
	}
	return p.publish(ctx, &ev)
}

// resolveAccount finds the trade's account, creating it (owner unknown) when
// the broker has not described it yet, and claims an owner who has logged in since.
func (p *Processor) resolveAccount(ctx context.Context, tenantID uuid.UUID, t entity.TradeLine) (*entity.TradingAccount, error) {
	acc, err := p.store.FindAccount(ctx, tenantID, t.AccountNumber)
	if err != nil {
		return nil, infra(err)
	}
	if acc == nil {
		acc, err = p.store.CreateAccountIfAbsent(ctx, &entity.TradingAccount{
			ID: uuid.New(), TenantID: tenantID, AccountNumber: t.AccountNumber,
			AccountType: entity.AccountTypeFor(t.RebateCurrency), Currency: t.RebateCurrency,
			Status: entity.AccountStatusActive,
		})
		if err != nil {
			return nil, infra(err)
		}
	}
	if acc.Currency != t.RebateCurrency {
		return nil, fmt.Errorf("rebate_currency %s does not match account currency %s", t.RebateCurrency, acc.Currency)
	}

	if acc.TenantUserID == nil && acc.ExternalClientID != nil {
		owner, err := p.store.FindMembershipByClient(ctx, tenantID, *acc.ExternalClientID)
		if err != nil {
			return nil, infra(err)
		}
		if owner != nil {
			return p.claimOwner(ctx, acc, owner)
		}
	}
	return acc, nil
}

// claimOwner sets the member on the locked row, so a concurrent ACCOUNT_UPSERT
// (status, platform) is not overwritten by this stale copy.
func (p *Processor) claimOwner(ctx context.Context, acc *entity.TradingAccount, owner *uuid.UUID) (*entity.TradingAccount, error) {
	var locked *entity.TradingAccount
	err := p.inTx(ctx, func(ctx context.Context) error {
		var err error
		if locked, err = p.store.FindAccountForUpdate(ctx, acc.TenantID, acc.AccountNumber); err != nil {
			return infra(err)
		}
		if locked == nil {
			return infra(fmt.Errorf("trading account %s vanished", acc.AccountNumber))
		}
		if locked.TenantUserID != nil {
			return nil
		}
		locked.TenantUserID = owner
		return infra(p.store.SaveAccount(ctx, locked))
	})
	if err != nil {
		return nil, err
	}
	return locked, nil
}

func (p *Processor) clawback(ctx context.Context, tenantID uuid.UUID, c entity.ClawbackLine, statementDate string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	acc, err := p.store.FindAccount(ctx, tenantID, c.AccountNumber)
	if err != nil {
		return infra(err)
	}
	if acc == nil {
		return ErrUnknownAccount
	}
	if acc.Currency != c.Currency {
		return fmt.Errorf("currency %s does not match account currency %s", c.Currency, acc.Currency)
	}

	ev := contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion,
		Type:          contracts.RebateEventClawback,
		TenantID:      tenantID,
		Clawback: &contracts.RebateClawback{
			ClawbackID:     c.ID(statementDate),
			OriginalTicket: c.OriginalTicket,
			AccountNumber:  acc.AccountNumber,
			Amount:         c.Amount,
			Currency:       c.Currency,
			Reason:         c.Reason,
			StatementDate:  statementDate,
		},
	}
	return p.publish(ctx, &ev)
}

func (p *Processor) buildTradeOutboxMessage(ctx context.Context, tenantID uuid.UUID, t entity.TradeLine) (*database.OutboxMessage, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	acc, err := p.resolveAccount(ctx, tenantID, t)
	if err != nil {
		return nil, err
	}

	ev := contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion,
		Type:          contracts.RebateEventTrade,
		TenantID:      tenantID,
		Trade: &contracts.TradeClosed{
			TenantUserID:     acc.TenantUserID,
			TradingAccountID: acc.ID,
			AccountNumber:    acc.AccountNumber,
			Ticket:           t.Ticket,
			Symbol:           strings.ToUpper(t.Symbol),
			Lots:             t.Lots,
			OpenTime:         t.OpenTime,
			CloseTime:        t.CloseTime.UTC(),
			RebateAmount:     t.RebateAmount,
			RebateCurrency:   t.RebateCurrency,
		},
	}
	if err := ev.Validate(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return nil, infra(err)
	}
	return &database.OutboxMessage{
		ID:        uuid.New(),
		Service:   contracts.ServiceBroker,
		Topic:     contracts.TopicRebateEvents,
		Key:       ev.PartitionKey(),
		Payload:   payload,
		Status:    database.OutboxStatusPending,
		CreatedAt: p.now().UTC(),
	}, nil
}

func (p *Processor) buildClawbackOutboxMessage(ctx context.Context, tenantID uuid.UUID, c entity.ClawbackLine, statementDate string) (*database.OutboxMessage, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	acc, err := p.store.FindAccount(ctx, tenantID, c.AccountNumber)
	if err != nil {
		return nil, infra(err)
	}
	if acc == nil {
		return nil, ErrUnknownAccount
	}
	if acc.Currency != c.Currency {
		return nil, fmt.Errorf("currency %s does not match account currency %s", c.Currency, acc.Currency)
	}

	ev := contracts.RebateEvent{
		SchemaVersion: contracts.CurrentSchemaVersion,
		Type:          contracts.RebateEventClawback,
		TenantID:      tenantID,
		Clawback: &contracts.RebateClawback{
			ClawbackID:     c.ID(statementDate),
			OriginalTicket: c.OriginalTicket,
			AccountNumber:  acc.AccountNumber,
			Amount:         c.Amount,
			Currency:       c.Currency,
			Reason:         c.Reason,
			StatementDate:  statementDate,
		},
	}
	if err := ev.Validate(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return nil, infra(err)
	}
	return &database.OutboxMessage{
		ID:        uuid.New(),
		Service:   contracts.ServiceBroker,
		Topic:     contracts.TopicRebateEvents,
		Key:       ev.PartitionKey(),
		Payload:   payload,
		Status:    database.OutboxStatusPending,
		CreatedAt: p.now().UTC(),
	}, nil
}

func (p *Processor) publish(ctx context.Context, ev *contracts.RebateEvent) error {
	if err := ev.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return infra(err)
	}

	if p.outboxRepo != nil {
		msg := &database.OutboxMessage{
			ID:        uuid.New(),
			Service:   contracts.ServiceBroker,
			Topic:     contracts.TopicRebateEvents,
			Key:       ev.PartitionKey(),
			Payload:   payload,
			Status:    database.OutboxStatusPending,
			CreatedAt: p.now().UTC(),
		}
		return infra(p.outboxRepo.Save(ctx, nil, msg))
	}

	if p.publisher == nil {
		return infra(errors.New("no message publisher configured"))
	}
	return infra(p.publisher.Publish(ctx, contracts.TopicRebateEvents, ev.PartitionKey(), payload))
}

func (p *Processor) recordFailure(ctx context.Context, rec *entity.StatementRecord, cause error) {
	msg := cause.Error()
	rec.Status, rec.Error = entity.StatementFailed, &msg
	if err := p.store.RecordStatement(ctx, rec); err != nil && p.logger != nil {
		p.logger.Error("record failed statement", logger.Error(err))
	}
}

// infraError marks database / broker failures: the whole request fails (5xx)
// so the sender retries, instead of the line being reported as bad data.
type infraError struct{ err error }

func (e *infraError) Error() string { return e.err.Error() }
func (e *infraError) Unwrap() error { return e.err }

func infra(err error) error {
	if err == nil {
		return nil
	}
	return &infraError{err}
}

// inTx runs fn in a store transaction; a begin/commit failure is infra.
func (p *Processor) inTx(ctx context.Context, fn func(context.Context) error) error {
	var fnErr error
	err := p.store.WithinTransaction(ctx, func(ctx context.Context) error {
		fnErr = fn(ctx)
		return fnErr
	})
	if fnErr != nil {
		return fnErr
	}
	return infra(err)
}

func isInfra(err error) bool {
	var ie *infraError
	return errors.As(err, &ie)
}

// decodeStrict rejects unknown fields so a typo in a field name is reported
// instead of silently zeroing the value.
func decodeStrict(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid data: %v", err)
	}
	return nil
}
