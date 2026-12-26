package repository

import (
	"context"
	"fmt"

	dbent "github.com/Wei-Shaw/sub2api/ent"
)

func (r *proxyRepository) SelectSIWCAccountProxy(ctx context.Context) (int64, int64, error) {
	tx := dbent.TxFromContext(ctx)
	if tx == nil {
		return 0, 0, fmt.Errorf("代理选择需要写事务")
	}
	client := tx.Client()
	if _, err := client.ExecContext(ctx, `SELECT pg_advisory_xact_lock(742319830125)`); err != nil {
		return 0, 0, err
	}
	rows, err := client.QueryContext(ctx, `SELECT p.id, COUNT(a.id) AS bound
  FROM proxies p
  LEFT JOIN accounts a ON a.proxy_id=p.id AND a.deleted_at IS NULL AND a.parent_account_id IS NULL
  WHERE p.deleted_at IS NULL AND p.status='active' AND (p.expires_at IS NULL OR p.expires_at>NOW())
  GROUP BY p.id ORDER BY bound,p.id LIMIT 1`)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = rows.Close() }()
	var id, bound int64
	if rows.Next() {
		if err = rows.Scan(&id, &bound); err != nil {
			return 0, 0, err
		}
	}
	return id, bound, rows.Err()
}
