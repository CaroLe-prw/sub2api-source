//go:build unit

package service

import (
	"context"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type siwcSelectionProxyRepo struct {
	ProxyRepository
	id, bound int64
	calls     int
}

func (r *siwcSelectionProxyRepo) SelectSIWCAccountProxy(ctx context.Context) (int64, int64, error) {
	if dbent.TxFromContext(ctx) == nil {
		panic("selection requires the account transaction")
	}
	r.calls++
	return r.id, r.bound, nil
}

type siwcSelectionAccountRepo struct {
	AccountRepository
	created *Account
	inTx    bool
	err     error
}

func (r *siwcSelectionAccountRepo) Create(ctx context.Context, account *Account) error {
	r.inTx = dbent.TxFromContext(ctx) != nil
	if r.err != nil {
		return r.err
	}
	account.ID = 77
	r.created = account
	return nil
}

func TestCreateAccountSIWCAutoProxy(t *testing.T) {
	proxyID := int64(9)
	for _, tc := range []struct {
		name            string
		platform, kind  string
		explicit        *int64
		id, bound       int64
		createErr       error
		reason          string
		begins, commits bool
	}{
		{name: "binds below limit", platform: PlatformOpenAI, kind: AccountTypeOAuth, id: 3, bound: 4, begins: true, commits: true},
		{name: "full pool", platform: PlatformOpenAI, kind: AccountTypeOAuth, id: 3, bound: 5, reason: "PROXY_POOL_FULL", begins: true},
		{name: "over limit pool", platform: PlatformOpenAI, kind: AccountTypeOAuth, id: 3, bound: 8, reason: "PROXY_POOL_FULL", begins: true},
		{name: "empty pool", platform: PlatformOpenAI, kind: AccountTypeOAuth, reason: "PROXY_POOL_EMPTY", begins: true},
		{name: "create failure rolls back", platform: PlatformOpenAI, kind: AccountTypeOAuth, id: 3, createErr: infraerrors.BadRequest("CREATE_FAILED", "failed"), reason: "CREATE_FAILED", begins: true},
		{name: "other platform", platform: PlatformAnthropic, kind: AccountTypeOAuth, id: 3, reason: "PROXY_SELECTION_INVALID"},
		{name: "api key", platform: PlatformOpenAI, kind: AccountTypeAPIKey, id: 3, reason: "PROXY_SELECTION_INVALID"},
		{name: "explicit proxy conflict", platform: PlatformOpenAI, kind: AccountTypeOAuth, explicit: &proxyID, id: 3, reason: "PROXY_SELECTION_CONFLICT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			if tc.begins {
				mock.ExpectBegin()
				if tc.commits {
					mock.ExpectCommit()
				} else {
					mock.ExpectRollback()
				}
			}
			proxies := &siwcSelectionProxyRepo{id: tc.id, bound: tc.bound}
			accounts := &siwcSelectionAccountRepo{err: tc.createErr}
			svc := &adminServiceImpl{accountRepo: accounts, proxyRepo: proxies, entClient: dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))}
			input := &CreateAccountInput{Name: "plan", Platform: tc.platform, Type: tc.kind, Credentials: map[string]any{"email": "user@example.com"}, ProxyID: tc.explicit, ProxyMode: AccountProxyModeSIWCAuto, SkipDefaultGroupBind: true}
			account, err := svc.CreateAccount(context.Background(), input)
			if tc.reason != "" {
				require.Equal(t, tc.reason, infraerrors.Reason(err))
				require.Nil(t, accounts.created)
			} else {
				require.NoError(t, err)
				require.True(t, accounts.inTx)
				require.NotNil(t, account.ProxyID)
				require.EqualValues(t, 3, *account.ProxyID)
				require.Nil(t, input.ProxyID)
			}
			if !tc.begins {
				require.Zero(t, proxies.calls)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
	_, err := NormalizeAccountProxyMode(AccountProxyModeSIWCAuto, nil, false)
	require.Error(t, err)
}
