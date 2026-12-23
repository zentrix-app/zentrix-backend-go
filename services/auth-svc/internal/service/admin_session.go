package service

import (
	"context"
	"errors"
	"time"
)

// maxCutoffWait bounds the login delay when another server's clock is ahead.
const maxCutoffWait = 2 * time.Second

var errCutoffAhead = errors.New("session cut-off is ahead of this server's clock")

// waitPastSessionCutoff returns once a token issued now is newer than the whole cut-off second.
func waitPastSessionCutoff(ctx context.Context, cutoff *time.Time) error {
	if cutoff == nil {
		return nil
	}
	wait := time.Until(time.Unix(cutoff.Unix()+1, 0))
	if wait <= 0 {
		return nil
	}
	if wait > maxCutoffWait {
		return errCutoffAhead
	}
	select {
	case <-time.After(wait):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
