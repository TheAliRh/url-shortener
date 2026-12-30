package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	defaultSessionCleanupInterval = time.Hour
	sessionCleanupBatchSize       = 1000
	sessionCleanupTimeout         = time.Minute // limit for one run
)

// execer is satisfied by both the pool and a transaction.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// deleteSessionBatch removes up to size expired sessions. SKIP LOCKED lets
// several app instances clean up without waiting on each other.
func deleteSessionBatch(ctx context.Context, db execer, size int) (int64, error) {
	tag, err := db.Exec(ctx, `DELETE FROM sessions WHERE id IN (
		SELECT id FROM sessions WHERE expires_at <= now()
		ORDER BY expires_at LIMIT $1 FOR UPDATE SKIP LOCKED)`, size)
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}

// deleteExpiredSessions removes expired sessions in batches, each committed on
// its own. On error it still returns how many rows were already deleted.
func deleteExpiredSessions(ctx context.Context) (int64, error) {
	var total int64
	for {
		n, err := deleteSessionBatch(ctx, dbPool, sessionCleanupBatchSize)
		total += n
		if err != nil || n < sessionCleanupBatchSize {
			return total, err
		}
	}
}

func sessionCleanupInterval() (time.Duration, error) {
	raw := os.Getenv("SessionCleanupInterval")
	if raw == "" {
		return defaultSessionCleanupInterval, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid SessionCleanupInterval %q: must be a positive duration such as 30m or 1h", raw)
	}
	return d, nil
}

// startSessionCleanup cleans up now and then every interval until ctx is
// cancelled. The returned channel is closed once the worker has stopped.
func startSessionCleanup(ctx context.Context, interval time.Duration) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		logger := slog.With("worker", "session_cleanup")
		for ctx.Err() == nil {
			runCtx, cancel := context.WithTimeout(ctx, sessionCleanupTimeout)
			n, err := deleteExpiredSessions(runCtx)
			cancel()

			if n > 0 {
				logger.InfoContext(ctx, "expired sessions deleted", "count", n)
			}
			if err != nil && !errors.Is(err, context.Canceled) {
				logger.ErrorContext(ctx, "session cleanup failed", "error", err)
			}

			select {
			case <-ctx.Done():
			case <-ticker.C:
			}
		}
	}()
	return done
}
