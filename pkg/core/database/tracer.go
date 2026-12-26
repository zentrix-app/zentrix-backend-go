package database

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

type queryTraceKey struct{}

type queryTraceInfo struct {
	startTime time.Time
	sql       string
}

// SlowQueryTracer implements pgx.QueryTracer to log slow queries and errors.
type SlowQueryTracer struct {
	logger        logger.Logger
	slowThreshold time.Duration
}

// NewSlowQueryTracer constructs a new SlowQueryTracer with a minimum duration threshold.
func NewSlowQueryTracer(log logger.Logger, slowThreshold time.Duration) *SlowQueryTracer {
	if slowThreshold <= 0 {
		slowThreshold = 200 * time.Millisecond
	}
	return &SlowQueryTracer{
		logger:        log,
		slowThreshold: slowThreshold,
	}
}

// TraceQueryStart records the query start time and SQL in the context.
func (t *SlowQueryTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, queryTraceKey{}, queryTraceInfo{
		startTime: time.Now(),
		sql:       data.SQL,
	})
}

// TraceQueryEnd checks the query duration and logs slow queries or execution errors.
func (t *SlowQueryTracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	val := ctx.Value(queryTraceKey{})
	if val == nil {
		return
	}
	info, ok := val.(queryTraceInfo)
	if !ok {
		return
	}

	duration := time.Since(info.startTime)

	// Don't report pgx.ErrNoRows as an error since finding 0 rows is expected in standard queries.
	if data.Err != nil && !errors.Is(data.Err, pgx.ErrNoRows) {
		if t.logger != nil {
			t.logger.WithContext(ctx).Error("database query error",
				logger.String("sql", info.sql),
				logger.Duration(duration),
				logger.Error(data.Err),
			)
		}
		return
	}

	if duration >= t.slowThreshold {
		if t.logger != nil {
			t.logger.WithContext(ctx).Warn("database slow query",
				logger.String("sql", info.sql),
				logger.Duration(duration),
				logger.Any("threshold", t.slowThreshold),
			)
		}
	}
}
