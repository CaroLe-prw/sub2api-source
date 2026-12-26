//go:build unit

package repository

import (
	"context"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/stretchr/testify/require"
)

func TestSelectSIWCAccountProxyCountsAndConcurrency(t *testing.T) {
	db := scopedAdminKeyTestDB(t)
	_, err := db.Exec(`CREATE TABLE proxies(id BIGINT PRIMARY KEY,status TEXT DEFAULT 'active',expires_at TIMESTAMPTZ,deleted_at TIMESTAMPTZ);
 CREATE TABLE accounts(id BIGSERIAL PRIMARY KEY,proxy_id BIGINT,parent_account_id BIGINT,deleted_at TIMESTAMPTZ);
 INSERT INTO proxies(id,status,expires_at,deleted_at) VALUES
  (1,'inactive',NULL,NULL),(2,'active',NOW()-INTERVAL '1 hour',NULL),(3,'active',NULL,NOW()),
  (4,'active',NULL,NULL),(5,'active',NOW()+INTERVAL '1 day',NULL);
 INSERT INTO accounts(proxy_id) SELECT 4 FROM generate_series(1,2);
 INSERT INTO accounts(proxy_id) SELECT 5 FROM generate_series(1,1);
 INSERT INTO accounts(proxy_id,parent_account_id) VALUES(5,1),(5,2),(5,3);
 INSERT INTO accounts(proxy_id,deleted_at) VALUES(5,NOW()),(5,NOW());`)
	require.NoError(t, err)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	repo := newProxyRepositoryWithSQL(client, db)
	_, _, err = repo.SelectSIWCAccountProxy(context.Background())
	require.Error(t, err)

	pick := func(limit int64) (int64, int64, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		tx, err := client.Tx(ctx)
		if err != nil {
			return 0, 0, err
		}
		defer func() { _ = tx.Rollback() }()
		txctx := dbent.NewTxContext(ctx, tx)
		id, bound, err := repo.SelectSIWCAccountProxy(txctx)
		if err != nil || id == 0 || bound >= limit {
			return id, bound, err
		}
		if _, err = tx.Client().ExecContext(txctx, `INSERT INTO accounts(proxy_id) VALUES($1)`, id); err != nil {
			return 0, 0, err
		}
		return id, bound, tx.Commit()
	}
	id, bound, err := pick(0)
	require.NoError(t, err)
	require.EqualValues(t, 5, id)
	require.EqualValues(t, 1, bound)

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := pick(5)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	for _, proxyID := range []int64{4, 5} {
		var count int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM accounts WHERE proxy_id=$1 AND deleted_at IS NULL AND parent_account_id IS NULL`, proxyID).Scan(&count))
		require.Equal(t, 5, count)
	}
	_, err = db.Exec(`UPDATE proxies SET status='inactive'`)
	require.NoError(t, err)
	id, _, err = pick(5)
	require.NoError(t, err)
	require.Zero(t, id)
}
