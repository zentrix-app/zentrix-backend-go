package module

import (
	"testing"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/config"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/service"
)

func TestInitTokenStore_FailsClosedOutsideLocal(t *testing.T) {
	log := logger.NewNopLogger()
	for _, tc := range []struct {
		env, addr string
		wantErr   bool
	}{
		{"production", "", true},
		{"staging", "127.0.0.1:1", true},
		{"local", "", false},
		{"development", "127.0.0.1:1", false},
	} {
		cfg := &config.Config{Environment: tc.env}
		cfg.Redis.Default.Address = tc.addr
		store, err := initTokenStore(cfg, log)
		if tc.wantErr {
			if err == nil || store != nil {
				t.Errorf("%s/%q: expected startup error, got %T", tc.env, tc.addr, store)
			}
			continue
		}
		if _, ok := store.(*service.InMemoryTokenStore); err != nil || !ok {
			t.Errorf("%s/%q: expected in-memory store, got %T, %v", tc.env, tc.addr, store, err)
		}
	}
}
