package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/testutil"
)

// slowRead widens the gap between reading an account and saving it.
type slowRead struct{ *testutil.MockStore }

func (s slowRead) FindAccountForUpdate(ctx context.Context, tenantID uuid.UUID, number string) (*entity.TradingAccount, error) {
	acc, err := s.MockStore.FindAccountForUpdate(ctx, tenantID, number)
	time.Sleep(20 * time.Millisecond)
	return acc, err
}

func TestConcurrentAccountUpsertsKeepOneOwner(t *testing.T) {
	p, store, _ := newTestProcessor()
	ctx := context.Background()
	if _, err := p.IngestTrades(ctx, exness, []entity.TradeLine{trade("T-1", "777", "5", "USD")}); err != nil {
		t.Fatal(err)
	}
	p.store = slowRead{store}

	const n = 5
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = p.account(ctx, exness, account(fmt.Sprintf("exn-%d", i), "777", "USD"))
		}(i)
	}
	wg.Wait()

	winner := -1
	for i, err := range errs {
		switch {
		case err == nil && winner == -1:
			winner = i
		case err == nil:
			t.Fatalf("clients %d and %d both claimed the account", winner, i)
		case !errors.Is(err, ErrAccountOwnerConflict):
			t.Fatalf("client %d: %v", i, err)
		}
	}
	if winner == -1 {
		t.Fatal("no ACCOUNT_UPSERT was accepted")
	}
	if a := store.Account(exness, "777"); *a.ExternalClientID != fmt.Sprintf("exn-%d", winner) {
		t.Fatalf("owner = %s, winner = exn-%d", *a.ExternalClientID, winner)
	}
}

// archiveDuringClaim archives the account between the trade's read and its owner claim.
type archiveDuringClaim struct {
	*testutil.MockStore
	p     *Processor
	fired bool
}

func (s *archiveDuringClaim) FindMembershipByClient(ctx context.Context, tenantID uuid.UUID, clientID string) (*uuid.UUID, error) {
	if !s.fired {
		s.fired = true
		archived := account(clientID, "51234567", "USD")
		archived.Status = "ARCHIVED"
		if err := s.p.account(ctx, tenantID, archived); err != nil {
			return nil, err
		}
	}
	return s.MockStore.FindMembershipByClient(ctx, tenantID, clientID)
}

func TestTradeClaimKeepsConcurrentStatusChange(t *testing.T) {
	p, store, _ := newTestProcessor()
	ctx := context.Background()
	if err := p.account(ctx, exness, account("exn-hung", "51234567", "USD")); err != nil {
		t.Fatal(err)
	}
	store.SetMembership(exness, "exn-hung", hungTU)

	racing := &archiveDuringClaim{MockStore: store, p: p}
	p.store = racing
	if _, err := p.IngestTrades(ctx, exness, []entity.TradeLine{trade("T-1", "51234567", "5", "USD")}); err != nil {
		t.Fatal(err)
	}
	if !racing.fired {
		t.Fatal("race hook did not run")
	}

	a := store.Account(exness, "51234567")
	if a.Status != "ARCHIVED" {
		t.Fatalf("trade claim overwrote status: %s", a.Status)
	}
	if a.TenantUserID == nil || *a.TenantUserID != hungTU {
		t.Fatalf("owner not claimed: %v", a.TenantUserID)
	}
}

type failingCommit struct{ *testutil.MockStore }

func (s failingCommit) WithinTransaction(ctx context.Context, fn func(context.Context) error) error {
	if err := fn(ctx); err != nil {
		return err
	}
	return errors.New("commit failed")
}

func TestAccountCommitFailureIsInfra(t *testing.T) {
	p, store, _ := newTestProcessor()
	p.store = failingCommit{store}

	_, err := p.ProcessWebhook(context.Background(), exness, &entity.WebhookEnvelope{SchemaVersion: "1.0", Events: []entity.WebhookEvent{
		event(t, entity.EventAccountUpsert, account("exn-hung", "51234567", "USD")),
	}})
	if !isInfra(err) {
		t.Fatalf("commit failure must fail the request for retry, got %v", err)
	}
}
