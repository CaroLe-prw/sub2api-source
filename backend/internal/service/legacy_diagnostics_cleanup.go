package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"
)

// The snapshot columns remain nullable for compatibility with old deployments.
// Only these fixed identifiers are interpolated into the cleanup statements.
type legacyDiagnosticTarget struct {
	table, column string
	batchSize     int
}

var legacyDiagnosticTargets = [...]legacyDiagnosticTarget{
	{"ops_error_logs", "request_diagnostics", 32}, // May contain multi-MiB snapshots.
	{"usage_logs", "response_diagnostics", 200},
}

// Run independently of the retention cron: disabling monitoring or log expiry
// should not leave retired payloads behind. Shutdown cancels the current batch.
func cleanupLegacyDiagnostics(ctx context.Context, db *sql.DB) {
	// Allow old workers to drain before the first pass.
	if sleepWithContext(ctx, 30*time.Second) != nil {
		return
	}
	var done [len(legacyDiagnosticTargets)]bool
	for ctx.Err() == nil {
		pending := false
		for i, target := range legacyDiagnosticTargets {
			if done[i] {
				continue
			}
			finished, err := target.clearBatch(ctx, db)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				var pgErr interface{ SQLState() string }
				if errors.As(err, &pgErr) && (pgErr.SQLState() == "42703" || pgErr.SQLState() == "42P01") {
					// A prior manual cleanup may already have removed the column.
					done[i] = true
					continue
				}
				slog.Warn("legacy diagnostic cleanup will retry", "table", target.table, "error", err)
				if sleepWithContext(ctx, time.Minute) != nil {
					return
				}
			} else if finished {
				slog.Info("legacy diagnostic cleanup complete", "table", target.table)
				done[i] = true
				continue
			}
			pending = true
		}
		if !pending || sleepWithContext(ctx, 200*time.Millisecond) != nil {
			return
		}
	}
}

func (target legacyDiagnosticTarget) clearBatch(parent context.Context, db *sql.DB) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	// Lock only the cursor for this table. Concurrent instances share progress,
	// and a failed update cannot commit a cursor past rows that still need work.
	key := "cleanup_legacy_" + target.column
	var before int64
	err = tx.QueryRowContext(ctx, "SELECT value::bigint FROM settings WHERE key = $1 FOR UPDATE", key).Scan(&before)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, "INSERT INTO settings (key, value) VALUES ($1, $2) ON CONFLICT (key) DO NOTHING", key, fmt.Sprint(math.MaxInt64)); err != nil {
			return false, err
		}
		return false, tx.Commit()
	}
	if err != nil {
		return false, err
	}
	if before == 0 {
		return true, nil
	}

	// Walk backwards so live traffic cannot keep extending this one-time job.
	// Include nulls when paging to bound work on sparse tables. Never skip
	// locked rows: an update failure must roll back the cursor too.
	query := fmt.Sprintf(`
WITH batch AS (
    SELECT id FROM %[1]s WHERE id < $1 ORDER BY id DESC LIMIT $2
), cleared AS (
    UPDATE %[1]s SET %[2]s = NULL
    WHERE id IN (SELECT id FROM batch) AND %[2]s IS NOT NULL
)
SELECT COALESCE(min(id), 0) FROM batch`, target.table, target.column)
	var next int64
	if err := tx.QueryRowContext(ctx, query, before, target.batchSize).Scan(&next); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE settings SET value = $2, updated_at = NOW() WHERE key = $1", key, fmt.Sprint(next)); err != nil {
		return false, err
	}
	return next == 0, tx.Commit()
}
