package database

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"testing/fstest"
	"time"
)

func TestDSN_EscapesCredentials(t *testing.T) {
	cfg := DatabaseConfig{Host: "db", Port: "5432", User: "admin", Password: "p@ss w'rd=1", DBName: "auth-service", SSLMode: "require"}
	u, err := url.Parse(cfg.DSN())
	if err != nil {
		t.Fatal(err)
	}
	pw, _ := u.User.Password()
	if pw != cfg.Password || u.User.Username() != "admin" || u.Host != "db:5432" || u.Path != "/auth-service" || u.Query().Get("sslmode") != "require" {
		t.Fatalf("round trip mismatch: %s", cfg.DSN())
	}
}

func TestLoadMigrations_RejectsMisnamedUpFile(t *testing.T) {
	files := fstest.MapFS{
		"sql/000001_init.up.sql":   {Data: []byte("SELECT 1;")},
		"sql/000001_init.down.sql": {Data: []byte("SELECT 1;")},
		"sql/2_add_index.sql":      {Data: []byte("SELECT 1;")},
	}
	if _, err := LoadMigrations(files, "sql"); err == nil {
		t.Fatal("expected error for misnamed migration")
	}

	delete(files, "sql/2_add_index.sql")
	items, err := LoadMigrations(files, "sql")
	if err != nil || len(items) != 1 || items[0].Version != 1 {
		t.Fatalf("items=%+v err=%v", items, err)
	}
}

func TestPublishInOrder_DefersSameKeyAfterFailure(t *testing.T) {
	items := []*OutboxMessage{
		{Topic: "w", Key: "A", Payload: []byte("1")},
		{Topic: "w", Key: "B", Payload: []byte("2")},
		{Topic: "w", Key: "A", Payload: []byte("3")},
		{Topic: "w", Key: "B", Payload: []byte("4")},
	}
	var published []string
	out := publishInOrder(context.Background(), items, func(ctx context.Context, m *OutboxMessage) error {
		if string(m.Payload) == "1" {
			return errors.New("kafka down")
		}
		published = append(published, string(m.Payload))
		return nil
	})

	if len(published) != 2 || published[0] != "2" || published[1] != "4" {
		t.Fatalf("published = %v, want [2 4]", published)
	}
	if out[0].err == nil || !out[2].deferred || out[1].err != nil || out[3].deferred {
		t.Fatalf("unexpected outcomes: %+v", out)
	}
}

func TestOutboxWorker_StopIsIdempotent(t *testing.T) {
	w := NewOutboxWorker("svc", nil, nil, nil, nil, time.Millisecond)
	w.Stop() // before Start: must not block or panic
	w.Start(context.Background())
	w.Stop()
	w.Stop()
}

func TestOutboxWorker_WithBatchSize(t *testing.T) {
	w := NewOutboxWorker("svc", nil, nil, nil, nil, time.Millisecond).WithBatchSize(100)
	if w.batchSize != 100 {
		t.Fatalf("batchSize = %d, want 100", w.batchSize)
	}
	w.WithBatchSize(0) // non-positive values ignored
	if w.batchSize != 100 {
		t.Fatalf("batchSize = %d, want 100 after 0", w.batchSize)
	}
}
