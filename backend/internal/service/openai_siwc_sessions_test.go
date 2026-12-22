//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newSIWCSessionTestService(t *testing.T, mr *miniredis.Miniredis) *OpenAISIWCService {
	t.Helper()
	var rdb *redis.Client
	if mr != nil {
		rdb = redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })
	}
	cfg := &config.Config{}
	cfg.Totp.EncryptionKeyConfigured = true
	svc := ProvideOpenAISIWCService(&siwcReauthRepo{}, &siwcReauthAccountRepo{}, nil, nil, siwcReauthEncryptor{}, cfg, rdb)
	t.Cleanup(svc.sessions.Stop)
	return svc
}

func TestSIWCSessionsSurviveRestartAndAreSingleUse(t *testing.T) {
	mr := miniredis.RunT(t)
	ctx := context.Background()
	id, err := openai.GenerateSessionID()
	require.NoError(t, err)

	first := newSIWCSessionTestService(t, mr)
	require.NoError(t, first.setSIWCSession(ctx, id, &openai.OAuthSession{
		State: "state-1", CodeVerifier: "verifier-1", SIWCAccountID: 7, CreatedAt: time.Now(),
		SIWCNonce: "nonce-1", SIWCHostID: "urn:uuid:h1", SIWCPreviousGrant: "prev",
		SIWCExpectedCredentials: map[string]any{"email": "user@example.com"},
	}))
	stored, err := mr.Get(siwcSessionPrefix + id)
	require.NoError(t, err)
	require.Contains(t, stored, "ENC:")

	restarted := newSIWCSessionTestService(t, mr)
	session, err := restarted.readSIWCSession(ctx, id, false)
	require.NoError(t, err)
	require.NotNil(t, session)
	require.Equal(t, "state-1", session.State)

	taken, err := restarted.readSIWCSession(ctx, id, true)
	require.NoError(t, err)
	require.NotNil(t, taken)
	require.Equal(t, "verifier-1", taken.CodeVerifier)
	require.Equal(t, int64(7), taken.SIWCAccountID)
	require.Equal(t, "nonce-1", taken.SIWCNonce)
	require.Equal(t, "urn:uuid:h1", taken.SIWCHostID)
	require.Equal(t, "prev", taken.SIWCPreviousGrant)
	require.Equal(t, "user@example.com", taken.SIWCExpectedCredentials["email"])
	session, err = first.readSIWCSession(ctx, id, true)
	require.NoError(t, err)
	require.Nil(t, session)
}

func TestSIWCSessionsRejectMalformedIDs(t *testing.T) {
	mr := miniredis.RunT(t)
	svc := newSIWCSessionTestService(t, mr)
	require.Error(t, svc.setSIWCSession(context.Background(), "../../etc", &openai.OAuthSession{SIWCAccountID: 1, CreatedAt: time.Now()}))
	session, err := svc.readSIWCSession(context.Background(), "../../etc", false)
	require.NoError(t, err)
	require.Nil(t, session)
}

func TestSIWCSessionsFallBackToMemoryWithoutRedis(t *testing.T) {
	svc := newSIWCSessionTestService(t, nil)
	id, err := openai.GenerateSessionID()
	require.NoError(t, err)
	require.NoError(t, svc.setSIWCSession(context.Background(), id, &openai.OAuthSession{State: "s", SIWCAccountID: 1, CreatedAt: time.Now()}))
	session, err := svc.readSIWCSession(context.Background(), id, true)
	require.NoError(t, err)
	require.NotNil(t, session)
	session, err = svc.readSIWCSession(context.Background(), id, true)
	require.NoError(t, err)
	require.Nil(t, session)
}

func TestSIWCSessionsExpireAndRejectCopiedValues(t *testing.T) {
	mr := miniredis.RunT(t)
	svc := newSIWCSessionTestService(t, mr)
	ctx := context.Background()
	id, err := openai.GenerateSessionID()
	require.NoError(t, err)
	other, err := openai.GenerateSessionID()
	require.NoError(t, err)
	require.NoError(t, svc.setSIWCSession(ctx, id, &openai.OAuthSession{SIWCAccountID: 7, CreatedAt: time.Now()}))
	key := siwcSessionPrefix + id
	require.Equal(t, 30*time.Minute, mr.TTL(key))
	value, err := mr.Get(key)
	require.NoError(t, err)
	require.NoError(t, mr.Set(siwcSessionPrefix+other, value))
	copied, err := svc.readSIWCSession(ctx, other, false)
	require.NoError(t, err)
	require.Nil(t, copied)
	mr.FastForward(openai.SessionTTL)
	require.False(t, mr.Exists(key))
	expired, err := svc.readSIWCSession(ctx, id, true)
	require.NoError(t, err)
	require.Nil(t, expired)
}

func TestSIWCSessionsReportStorageOutageWithoutLocalFallback(t *testing.T) {
	mr := miniredis.RunT(t)
	svc := newSIWCSessionTestService(t, mr)
	ctx := context.Background()
	id, err := openai.GenerateSessionID()
	require.NoError(t, err)
	mr.SetError("ERR simulated storage failure")
	defer mr.SetError("")
	err = svc.setSIWCSession(ctx, id, &openai.OAuthSession{SIWCAccountID: 7, CreatedAt: time.Now()})
	require.True(t, infraerrors.IsServiceUnavailable(err))
	_, found := svc.sessions.Get(id)
	require.False(t, found)
	err = svc.CompleteSIWCAuthorization(ctx, 7, id, "")
	require.True(t, infraerrors.IsServiceUnavailable(err))
	require.Equal(t, "OPENAI_SIWC_SESSION_STORAGE_UNAVAILABLE", infraerrors.Reason(err))
	_, err = svc.readSIWCSession(ctx, id, true)
	require.True(t, infraerrors.IsServiceUnavailable(err))
	require.True(t, infraerrors.IsServiceUnavailable(svc.deleteSIWCSession(ctx, id)))
}
