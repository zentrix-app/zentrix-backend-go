package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestVaultLimits_ClampsFollowsVaultAndKeepsLastKnown(t *testing.T) {
	var vaultMax, vaultDaily decimal.Decimal
	var rpcErr error
	v := NewVaultLimits(Limits{MaxPerPayout: decimal.NewFromInt(1000), Daily: decimal.NewFromInt(5000)},
		func(context.Context) (decimal.Decimal, decimal.Decimal, error) { return vaultMax, vaultDaily, rpcErr }, nil)

	step := func(maxPayout, daily int64, err error, wantErr bool, wantMax, wantDaily string) {
		t.Helper()
		vaultMax, vaultDaily, rpcErr = decimal.NewFromInt(maxPayout), decimal.NewFromInt(daily), err
		if got := v.Refresh(context.Background()); (got != nil) != wantErr {
			t.Fatalf("refresh error = %v, want error %v", got, wantErr)
		}
		if cur := v.Current(); cur.MaxPerPayout.String() != wantMax || cur.Daily.String() != wantDaily {
			t.Fatalf("limits = %s/%s, want %s/%s", cur.MaxPerPayout, cur.Daily, wantMax, wantDaily)
		}
	}
	step(200, 2000, nil, false, "200", "2000")
	step(0, 0, errors.New("rpc down"), true, "200", "2000")
	step(0, 2000, nil, true, "200", "2000")
	step(500, 9000, nil, false, "500", "5000")
	step(9999, 9999, nil, false, "1000", "5000")
	step(100, 100, nil, false, "100", "100")
}

func TestVaultLimits_StartRefreshesUntilStopped(t *testing.T) {
	calls := make(chan struct{}, 100)
	v := NewVaultLimits(Limits{MaxPerPayout: decimal.NewFromInt(1000), Daily: decimal.NewFromInt(1000)},
		func(context.Context) (decimal.Decimal, decimal.Decimal, error) {
			select {
			case calls <- struct{}{}:
			default:
			}
			return decimal.NewFromInt(200), decimal.NewFromInt(300), nil
		}, nil)
	v.Start(context.Background(), time.Millisecond)
	select {
	case <-calls:
	case <-time.After(5 * time.Second):
		t.Fatal("limits were never refreshed")
	}
	v.Stop()
	v.Stop()
	if got := v.Current().MaxPerPayout.String(); got != "200" {
		t.Fatalf("max = %s, want 200", got)
	}
}
