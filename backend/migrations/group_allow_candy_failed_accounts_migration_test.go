package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGroupAllowCandyFailedAccountsMigration(t *testing.T) {
	content, err := FS.ReadFile("263_group_allow_candy_failed_accounts.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql,
		"ADD COLUMN IF NOT EXISTS allow_candy_failed_accounts BOOLEAN NOT NULL DEFAULT FALSE")
	require.Contains(t, sql, "COMMENT ON COLUMN groups.allow_candy_failed_accounts")
}
