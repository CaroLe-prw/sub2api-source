package repository

import (
	"context"
	"database/sql/driver"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestOpsErrorLogDetailWithoutDiagnosticSnapshot(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() {
		mock.ExpectClose()
		require.NoError(t, db.Close())
	})
	values := []driver.Value{
		int64(1), time.Now(), "request", "api_error", "client", "client_request", "error", 400, "openai", "test", false, nil, nil, "cid", "rid", "invalid content", "{}", 400, "", "", "[]", false, nil, "", nil, nil, "", nil, "", nil, "/v1/responses", false, "", "", "", "", nil, "", nil, nil, nil, nil, nil, "", "", nil,
	}
	columns := make([]string, len(values))
	for i := range columns {
		columns[i] = fmt.Sprintf("column_%d", i)
	}
	mock.ExpectQuery(`FROM ops_error_logs e`).WithArgs(int64(1)).WillReturnRows(sqlmock.NewRows(columns).AddRow(values...))
	got, err := NewOpsRepository(db).GetErrorLogByID(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, "invalid content", got.Message)
	require.NoError(t, mock.ExpectationsWereMet())
}
