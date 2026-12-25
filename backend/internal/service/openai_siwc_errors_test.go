package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestIsOpenAISubscriptionQuotaErrorRecognizesSIWCUsageLimit(t *testing.T) {
	for _, body := range []string{
		`{"error":{"code":"usage_limit_reached","message":"The ChatGPT user has reached their Subscription Sharing usage limit."}}`,
		`{"error":{"type":"usage_limit_reached","message":"limit reached"}}`,
		`{"type":"error","code":"usage_limit_reached"}`,
		`{"response":{"error":{"code":"subscription_sharing_usage_limit_exceeded"}}}`,
	} {
		require.True(t, IsOpenAISubscriptionQuotaError([]byte(body)), body)
	}
	require.False(t, IsOpenAISubscriptionQuotaError([]byte(`{"error":{"message":"usage_limit_reached"}}`)))
}

func TestSIWCUsageLimitSwitchesWithoutSameAccountRetry(t *testing.T) {
	account := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra:    map[string]any{OpenAISIWCEnabledKey: true},
	}
	body := []byte(`{"error":{"code":"usage_limit_reached","message":"The ChatGPT user has reached their Subscription Sharing usage limit."}}`)
	err := (&OpenAIGatewayService{}).newOpenAIAccountFailoverError(
		account, "gpt-6.1-sol", http.StatusTooManyRequests, nil, body, "limit reached", false, true, true,
	)

	require.Equal(t, http.StatusTooManyRequests, err.StatusCode)
	require.Equal(t, NextAccountRetry, err.NextAccountAction)
	require.True(t, err.ShouldRetryNextAccount())
	require.False(t, err.AllowsOneSameAccountRetryBeforeSwitch())
	require.False(t, err.RetryableOnSameAccount)
	require.False(t, err.RetryableOnSameAccountIfNoOtherAccount)
	require.Equal(t, http.StatusTooManyRequests, err.ClientStatusCode)
}

func TestSIWCQuotaWithBillableUsageDoesNotReplay(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	account := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAISIWCEnabledKey: true}}
	payload := []byte(`{"type":"response.failed","response":{"error":{"code":"usage_limit_reached"},"usage":{"input_tokens":12,"output_tokens":1}}}`)
	svc := &OpenAIGatewayService{}
	failure := svc.newOpenAIStreamFailoverError(c, account, true, "", payload, "limit reached")

	require.True(t, svc.isOpenAIAccountRuntimeBlocked(account))
	require.True(t, failure.BillingExposurePossible)
	require.False(t, failure.ShouldRetryNextAccount())
	require.False(t, failure.AllowsOneSameAccountRetryBeforeSwitch())
}

const siwcQuotaTestMessage = "The ChatGPT user has reached their Subscription Sharing usage limit. Ask the user to try again after their usage limit resets or use an API key instead."

func TestSIWCQuotaDiagnosticOnlyMatchesExactErrors(t *testing.T) {
	for _, body := range []string{
		`{"error":{"message":"` + siwcQuotaTestMessage + `"}}`,
		`{"type":"error","message":"` + siwcQuotaTestMessage + `"}`,
		`{"type":"response.failed","response":{"error":{"message":"` + siwcQuotaTestMessage + `"}}}`,
	} {
		require.True(t, IsOpenAISubscriptionQuotaError([]byte(body)), body)
	}
	for _, body := range []string{
		`{"input":[{"message":"` + siwcQuotaTestMessage + `"}]}`,
		`{"error":{"message":"Invalid input: ` + siwcQuotaTestMessage + `"}}`,
		`{"type":"response.completed","message":"` + siwcQuotaTestMessage + `"}`,
		`{"error":{"type":"rate_limit_exceeded","message":"Too many requests"}}`,
	} {
		require.False(t, IsOpenAISubscriptionQuotaError([]byte(body)), body)
	}
}

func TestSIWCQuotaBlocksSchedulingAndAllowsFailover(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		header http.Header
		wait   time.Duration
	}{
		{"http", 429, `{"error":{"message":"` + siwcQuotaTestMessage + `"}}`, http.Header{"Retry-After": {"120"}}, 2 * time.Minute},
		{"wrapped", 502, `{"error":{"message":"` + siwcQuotaTestMessage + `"}}`, nil, openAIOAuth429FallbackCooldown},
		{"failed", 200, `{"type":"response.failed","response":{"error":{"code":"usage_limit_reached","resets_in_seconds":3600}}}`, nil, time.Hour},
		{"error", 200, `{"type":"error","message":"` + siwcQuotaTestMessage + `"}`, http.Header{"Retry-After": {"45"}}, 45 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Gateway.OpenAIScheduler.PreserveAccountOn429 = true
			repo := &siwcIneligibleAccountRepo{}
			svc := &OpenAIGatewayService{cfg: cfg, accountRepo: repo}
			a := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAISIWCEnabledKey: true}}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			resp := &http.Response{StatusCode: tc.status, Header: tc.header}
			var failure *UpstreamFailoverError
			if tc.name == "error" {
				resp.Header.Set("Content-Type", "text/event-stream")
				resp.Body = io.NopCloser(strings.NewReader("data: " + tc.body + "\n\n"))
				_, err := svc.handleStreamingResponsePassthrough(context.Background(), resp, c, a, time.Now(), "gpt-6.1-sol", "gpt-6.1-sol")
				require.ErrorAs(t, err, &failure)
				require.False(t, c.Writer.Written())
			} else if tc.status == 200 {
				_, err := svc.handlePassthroughSSEToJSON(resp, c, a, []byte("data: "+tc.body+"\n\n"), "gpt-6.1-sol", "gpt-6.1-sol")
				require.ErrorAs(t, err, &failure)
			} else {
				require.True(t, shouldFailoverOpenAIPassthroughResponse(a, tc.status, []byte(tc.body)))
				err := svc.handleFailoverErrorResponsePassthrough(context.Background(), resp, c, a, nil, []byte(tc.body))
				require.ErrorAs(t, err, &failure)
			}
			require.Equal(t, 429, failure.StatusCode)
			require.True(t, IsOpenAISubscriptionQuotaError(failure.ResponseBody))
			require.True(t, failure.ShouldRetryNextAccount())
			require.False(t, failure.RetryableOnSameAccount)
			require.False(t, failure.AllowsOneSameAccountRetryBeforeSwitch())
			require.True(t, svc.isOpenAIAccountRuntimeBlocked(a))
			require.Equal(t, 1, repo.calls)
			require.Equal(t, a.ID, repo.id)
			require.WithinDuration(t, time.Now().Add(tc.wait), repo.resetAt, 2*time.Second)
		})
	}
}

type siwcQuotaRepo struct {
	siwcIneligibleAccountRepo
}

func (r *siwcQuotaRepo) SetRateLimitedIfLater(ctx context.Context, id int64, reset time.Time) error {
	if reset.After(r.resetAt) {
		return r.SetRateLimited(ctx, id, reset)
	}
	return nil
}

func TestSIWCQuotaFallbackCannotShortenKnownReset(t *testing.T) {
	repo := &siwcQuotaRepo{}
	svc := &OpenAIGatewayService{accountRepo: repo}
	a := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAISIWCEnabledKey: true}}
	ctx := context.Background()
	require.True(t, svc.handleOpenAIAccountUpstreamError(ctx, a, 429, nil, []byte(`{"error":{"type":"usage_limit_reached","resets_in_seconds":7200}}`)))
	reset := repo.resetAt
	require.WithinDuration(t, time.Now().Add(2*time.Hour), reset, 2*time.Second)
	require.True(t, svc.handleOpenAIAccountUpstreamError(ctx, a, 429, nil, []byte(`{"error":{"code":"usage_limit_reached"}}`)))
	require.Equal(t, reset, repo.resetAt)
}
