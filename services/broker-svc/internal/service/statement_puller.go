package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

// maxStatementBytes bounds a pulled statement (~200k lines).
const maxStatementBytes = 64 << 20

// StatementSource is a broker endpoint Zentrix pulls daily statements from:
// GET {URL}?date=YYYY-MM-DD with "Authorization: Bearer {Token}", answering a
// entity.Statement. A broker with its own format gets its own Fetcher.
type StatementSource struct {
	Code     string
	TenantID uuid.UUID
	URL      string
	Token    string
}

// Fetcher downloads one day's statement.
type Fetcher interface {
	Fetch(ctx context.Context, src StatementSource, date string) (*entity.Statement, error)
}

// HTTPFetcher fetches statements in the Zentrix contract format.
type HTTPFetcher struct {
	Client *http.Client
}

func (f HTTPFetcher) Fetch(ctx context.Context, src StatementSource, date string) (*entity.Statement, error) {
	u, err := url.Parse(src.URL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("date", date)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+src.Token)
	req.Header.Set("Accept", "application/json")

	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("statement endpoint returned %s", resp.Status)
	}

	var st entity.Statement
	dec := json.NewDecoder(io.LimitReader(resp.Body, maxStatementBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		return nil, fmt.Errorf("decode statement: %w", err)
	}
	if st.StatementDate != date {
		return nil, fmt.Errorf("asked for %s, broker returned statement_date %s", date, st.StatementDate)
	}
	return &st, nil
}

// StatementPuller pulls yesterday's statement of every source once a day at
// PullHourUTC, and on demand. Pulling the same day twice is harmless (lines are
// idempotent), so several replicas or a manual re-pull need no coordination.
type StatementPuller struct {
	Sources     map[string]StatementSource
	Fetcher     Fetcher
	Processor   *Processor
	PullHourUTC int
	Logger      logger.Logger
	now         func() time.Time

	mu         sync.Mutex
	lastPulled map[string]string // code -> statement date
}

var ErrUnknownSource = errors.New("no statement source configured for this broker")

// PullNow pulls one broker's statement for date (YYYY-MM-DD).
func (p *StatementPuller) PullNow(ctx context.Context, code, date string) (*Result, error) {
	src, ok := p.Sources[code]
	if !ok {
		return nil, ErrUnknownSource
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return nil, fmt.Errorf("%w: date must be YYYY-MM-DD", ErrInvalidEnvelope)
	}
	st, err := p.Fetcher.Fetch(ctx, src, date)
	if err != nil {
		p.Processor.recordFailure(ctx, &entity.StatementRecord{
			ID: uuid.New(), TenantID: src.TenantID, StatementDate: date,
			Source: entity.StatementSourcePull, ReceivedAt: p.clock().UTC(),
		}, err)
		return nil, infra(fmt.Errorf("pull %s statement %s: %w", code, date, err))
	}
	return p.Processor.ProcessStatement(ctx, src.TenantID, st, entity.StatementSourcePull)
}

// Run checks every few minutes and pulls each source once per day after
// PullHourUTC. A failed pull is retried on the next tick.
func (p *StatementPuller) Run(ctx context.Context, tick time.Duration) {
	if len(p.Sources) == 0 {
		return
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		p.RunOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RunOnce pulls every source whose yesterday's statement is still missing.
func (p *StatementPuller) RunOnce(ctx context.Context) {
	now := p.clock().UTC()
	if now.Hour() < p.PullHourUTC {
		return
	}
	date := now.AddDate(0, 0, -1).Format(time.DateOnly)

	for code := range p.Sources {
		p.mu.Lock()
		if p.lastPulled == nil {
			p.lastPulled = map[string]string{}
		}
		done := p.lastPulled[code] == date
		p.mu.Unlock()
		if done {
			continue
		}

		res, err := p.PullNow(ctx, code, date)
		if err != nil {
			if p.Logger != nil {
				p.Logger.Error("statement pull failed, will retry", logger.String("broker", code), logger.String("date", date), logger.Error(err))
			}
			continue
		}
		p.mu.Lock()
		p.lastPulled[code] = date
		p.mu.Unlock()
		if p.Logger != nil {
			p.Logger.Info("statement pulled", logger.String("broker", code), logger.String("date", date),
				logger.Int("accepted", res.Accepted), logger.Int("rejected", res.Rejected))
		}
	}
}

func (p *StatementPuller) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}
