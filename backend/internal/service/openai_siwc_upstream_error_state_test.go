//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func siwcUpstreamErrorStateFixture(siwc bool) (*OpenAIGatewayService, *streamFailedTempUnschedRepo, *Account) {
	repo := &streamFailedTempUnschedRepo{}
	svc := &OpenAIGatewayService{
		accountRepo:      repo,
		rateLimitService: NewRateLimitService(repo, nil, &config.Config{}, nil, nil),
	}
	extra := map[string]any{}
	if siwc {
		extra[OpenAISIWCEnabledKey] = true
	}
	account := &Account{ID: 3620, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"email": "user@example.com"}, Extra: extra}
	return svc, repo, account
}

func TestSIWCUpstream401DoesNotDisableAccount(t *testing.T) {
	svc, repo, account := siwcUpstreamErrorStateFixture(true)
	body := []byte(`{"error_code":"invalid_token"}`)
	require.False(t, svc.handleOpenAIAccountUpstreamError(context.Background(), account, http.StatusUnauthorized, http.Header{}, body, "gpt-6.2-sol"))
	require.Zero(t, repo.errorCalls)
	require.Zero(t, repo.tempCalls)
	require.Zero(t, repo.rateLimitedCalls)
}

func TestCodexOAuthUpstream401WithoutRefreshTokenStillDisables(t *testing.T) {
	svc, repo, account := siwcUpstreamErrorStateFixture(false)
	body := []byte(`{"error_code":"invalid_token"}`)
	require.True(t, svc.handleOpenAIAccountUpstreamError(context.Background(), account, http.StatusUnauthorized, http.Header{}, body, "gpt-5.4"))
	require.Equal(t, 1, repo.errorCalls)
}

func TestSIWCQuotaExhaustionStillRateLimits(t *testing.T) {
	svc, repo, account := siwcUpstreamErrorStateFixture(true)
	body := []byte(`{"error":{"code":"subscription_sharing_usage_limit_exceeded","message":"limit"}}`)
	require.True(t, svc.handleOpenAIAccountUpstreamError(context.Background(), account, http.StatusTooManyRequests, http.Header{}, body, "gpt-6.2-sol"))
	require.Equal(t, 1, repo.rateLimitedCalls)
	require.Zero(t, repo.errorCalls)
}

func TestSIWCAccountIsNotCodexTicketAccount(t *testing.T) {
	_, _, siwc := siwcUpstreamErrorStateFixture(true)
	_, _, codex := siwcUpstreamErrorStateFixture(false)
	require.False(t, isOpenAICodexTicketAccount(siwc))
	require.True(t, isOpenAICodexTicketAccount(codex))
}

func TestSIWCCodexModelsManifestIsRetryable(t *testing.T) {
	_, _, account := siwcUpstreamErrorStateFixture(true)
	svc := &OpenAIGatewayService{}
	_, err := svc.FetchCodexModelsManifest(context.Background(), account, "", "")
	require.Error(t, err)
	require.True(t, IsRetryableCodexModelsManifestError(err))
}

func TestSIWCUsageSkipsCodexProbeAndKeepsLocalWindows(t *testing.T) {
	_, _, account := siwcUpstreamErrorStateFixture(true)
	svc := &AccountUsageService{cache: NewUsageCache(), usageLogRepo: &usageBatchLogRepoStub{}}
	usage, err := svc.getOpenAIUsage(context.Background(), account, true)
	require.NoError(t, err)
	require.Empty(t, usage.ErrorDetail)
	require.Empty(t, usage.ErrorCode)
	require.Equal(t, "passive", usage.Source)
	require.Nil(t, usage.UpdatedAt)
	for _, window := range []*UsageProgress{usage.FiveHour, usage.SevenDay} {
		require.NotNil(t, window)
		require.NotNil(t, window.WindowStats)
		require.True(t, window.UtilizationUnknown)
	}

	account.Extra["codex_5h_used_percent"] = 32.0
	usage, err = svc.getOpenAIUsage(context.Background(), account, false)
	require.NoError(t, err)
	require.NotNil(t, usage.FiveHour)
	require.NotNil(t, usage.FiveHour.WindowStats)
	require.False(t, usage.FiveHour.UtilizationUnknown)
	require.Equal(t, 32.0, usage.FiveHour.Utilization)
	require.NotNil(t, usage.SevenDay)
	require.True(t, usage.SevenDay.UtilizationUnknown)
}
