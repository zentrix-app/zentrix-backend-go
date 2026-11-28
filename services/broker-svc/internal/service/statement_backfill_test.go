package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

type statementServer struct {
	mu    sync.Mutex
	calls []string
	fail  map[string]bool
}

func (s *statementServer) handler(w http.ResponseWriter, r *http.Request) {
	date := r.URL.Query().Get("date")
	s.mu.Lock()
	s.calls = append(s.calls, date)
	failing := s.fail[date]
	s.mu.Unlock()
	if failing {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	st := statement(nil, nil)
	st.StatementDate = date
	_ = json.NewEncoder(w).Encode(st)
}

func (s *statementServer) takeCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.calls
	s.calls = nil
	return out
}

func newBackfillPuller(t *testing.T, srv *statementServer, now *time.Time) (*StatementPuller, func(rec entity.StatementRecord)) {
	ts := httptest.NewServer(http.HandlerFunc(srv.handler))
	t.Cleanup(ts.Close)
	p, store, _ := newTestProcessor()
	puller := &StatementPuller{
		Sources:     map[string]StatementSource{"exness": {Code: "exness", TenantID: exness, URL: ts.URL, Token: "tok"}},
		Fetcher:     HTTPFetcher{Client: ts.Client()},
		Processor:   p,
		PullHourUTC: 2,
		now:         func() time.Time { return *now },
	}
	seed := func(rec entity.StatementRecord) {
		rec.TenantID = exness
		_ = store.RecordStatement(context.Background(), &rec)
	}
	return puller, seed
}

func equalDates(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestPullerBackfillsDaysMissedSinceLastSuccess(t *testing.T) {
	srv := &statementServer{}
	now := time.Date(2026, 10, 24, 3, 0, 0, 0, time.UTC)
	puller, seed := newBackfillPuller(t, srv, &now)
	seed(entity.StatementRecord{StatementDate: "2026-10-20", Status: entity.StatementProcessed})

	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); !equalDates(got, []string{"2026-10-21", "2026-10-22", "2026-10-23"}) {
		t.Fatalf("calls %v, want the missed days oldest first", got)
	}
	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); len(got) != 0 {
		t.Fatalf("processed days must not be pulled again, got %v", got)
	}
}

func TestPullerRetriesMissedDayAfterDateRollsOver(t *testing.T) {
	srv := &statementServer{fail: map[string]bool{"2026-10-22": true}}
	now := time.Date(2026, 10, 23, 2, 0, 0, 0, time.UTC)
	puller, seed := newBackfillPuller(t, srv, &now)
	seed(entity.StatementRecord{StatementDate: "2026-10-21", Status: entity.StatementProcessed})

	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); !equalDates(got, []string{"2026-10-22"}) {
		t.Fatalf("calls %v", got)
	}

	// The broker was down all day; next day the puller must still go back for 10-22.
	now = time.Date(2026, 10, 24, 2, 0, 0, 0, time.UTC)
	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); !equalDates(got, []string{"2026-10-22", "2026-10-23"}) {
		t.Fatalf("calls %v, want failed 10-22 retried and 10-23 still pulled", got)
	}

	srv.mu.Lock()
	srv.fail = nil
	srv.mu.Unlock()
	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); !equalDates(got, []string{"2026-10-22"}) {
		t.Fatalf("calls %v, want only the still-missing day", got)
	}
	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); len(got) != 0 {
		t.Fatalf("calls %v, want nothing left to pull", got)
	}
}

func TestPullerBackfillIsBoundedAndSkipsDaysBeforeFirstRecord(t *testing.T) {
	srv := &statementServer{}
	now := time.Date(2026, 10, 30, 3, 0, 0, 0, time.UTC)
	puller, seed := newBackfillPuller(t, srv, &now)

	// A brand-new tenant starts at yesterday only.
	puller.RunOnce(context.Background())
	if got := srv.takeCalls(); !equalDates(got, []string{"2026-10-29"}) {
		t.Fatalf("calls %v, want yesterday only", got)
	}

	// Last success long ago: only the bounded window is re-pulled.
	now = time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC)
	seed(entity.StatementRecord{StatementDate: "2026-01-01", Status: entity.StatementProcessed})
	puller.RunOnce(context.Background())
	got := srv.takeCalls()
	if len(got) != StatementBackfillDays || got[0] != "2026-11-23" || got[len(got)-1] != "2026-11-29" {
		t.Fatalf("calls %v, want the last %d days", got, StatementBackfillDays)
	}
}
