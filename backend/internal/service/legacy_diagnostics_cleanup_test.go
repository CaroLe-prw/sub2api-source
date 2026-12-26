package service

import (
	"database/sql"
	"os"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestLegacyDiagnosticCleanupLifecycle(t *testing.T) {
	db, _, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	s := &OpsCleanupService{db: db, cfg: &config.Config{}}
	s.Start()
	done := s.diagnosticDone
	require.NotNil(t, done, "historical cleanup must run even with monitoring disabled")
	s.Start()
	require.Equal(t, done, s.diagnosticDone)
	s.Stop()
	select {
	case <-done:
	default:
		t.Fatal("cleanup did not shut down")
	}
}

func TestLegacyDiagnosticCleanupRollsBackFailedBatch(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT value::bigint FROM settings .* FOR UPDATE").
		WithArgs("cleanup_legacy_response_diagnostics").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(999))
	mock.ExpectQuery("UPDATE usage_logs SET response_diagnostics = NULL").
		WithArgs(999, 200).WillReturnError(sql.ErrConnDone)
	mock.ExpectRollback()
	done, err := legacyDiagnosticTargets[1].clearBatch(t.Context(), db)
	require.ErrorIs(t, err, sql.ErrConnDone)
	require.False(t, done)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Use an isolated test database with a single session and temporary tables only.
func TestLegacyDiagnosticCleanupPostgres(t *testing.T) {
	dsn := os.Getenv("SUB2API_DIAGNOSTICS_TEST_DSN")
	if dsn == "" {
		t.Skip("set SUB2API_DIAGNOSTICS_TEST_DSN to run the PostgreSQL test")
	}
	db, err := sql.Open("postgres", dsn+" search_path=pg_temp")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(t.Context(), `
CREATE TEMP TABLE settings (key text primary key, value text not null, updated_at timestamptz default now());
CREATE TEMP TABLE usage_logs (id bigint primary key, actual_cost numeric, response_diagnostics jsonb);
CREATE TEMP TABLE ops_error_logs (id bigint primary key, status_code int, request_diagnostics jsonb);
INSERT INTO usage_logs SELECT id, 1.25, CASE WHEN id <= 201 THEN '{"summary":{}}'::jsonb END FROM generate_series(1,401) id;
INSERT INTO ops_error_logs SELECT id, 502, jsonb_build_object('body',repeat('a',CASE WHEN id = 1 THEN 2097152 ELSE 100 END)) FROM generate_series(1,33) id;
`)
	require.NoError(t, err)
	for _, target := range legacyDiagnosticTargets {
		for i := 0; i < 10; i++ {
			done, err := target.clearBatch(t.Context(), db)
			require.NoError(t, err)
			if i == 1 {
				var remaining int
				require.NoError(t, db.QueryRow("SELECT count("+target.column+") FROM "+target.table).Scan(&remaining))
				if target.table == "usage_logs" {
					require.Equal(t, 201, remaining, "a page of nulls must not finish the entire job")
				} else {
					require.Equal(t, 1, remaining)
				}
			}
			if done {
				break
			}
		}
		done, err := target.clearBatch(t.Context(), db)
		require.NoError(t, err)
		require.True(t, done, "completion must persist across restarts")
	}
	var usage, ops int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM usage_logs WHERE actual_cost = 1.25 AND response_diagnostics IS NULL").Scan(&usage))
	require.NoError(t, db.QueryRow("SELECT count(*) FROM ops_error_logs WHERE status_code = 502 AND request_diagnostics IS NULL").Scan(&ops))
	require.Equal(t, 401, usage)
	require.Equal(t, 33, ops)
}
