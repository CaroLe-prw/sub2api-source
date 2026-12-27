package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestUpstreamRateLimitRetryAfterSeconds_Header(t *testing.T) {
	seconds, ok := UpstreamRateLimitRetryAfterSeconds(
		http.StatusTooManyRequests,
		http.Header{"Retry-After": []string{"17"}},
		nil,
		300,
	)
	require.True(t, ok)
	require.Equal(t, 17, seconds)
}

func TestUpstreamRateLimitRetryAfterSeconds_HeaderMillisecondsRoundsUp(t *testing.T) {
	seconds, ok := UpstreamRateLimitRetryAfterSeconds(
		http.StatusTooManyRequests,
		http.Header{"Retry-After-Ms": []string{"1500"}},
		nil,
		300,
	)
	require.True(t, ok)
	require.Equal(t, 2, seconds, "sub-second hints must round up, never to zero")
}

func TestUpstreamRateLimitRetryAfterSeconds_BodyMilliseconds(t *testing.T) {
	body := []byte(`{"error":{"headers":{"retry-after-ms":"1500"}}}`)

	seconds, ok := UpstreamRateLimitRetryAfterSeconds(http.StatusTooManyRequests, nil, body, 300)
	require.True(t, ok)
	require.Equal(t, 2, seconds)
}

func TestUpstreamRateLimitRetryAfterSeconds_BodySeconds(t *testing.T) {
	body := []byte(`{"response":{"error":{"headers":{"retry-after":"12"}}}}`)

	seconds, ok := UpstreamRateLimitRetryAfterSeconds(http.StatusTooManyRequests, nil, body, 300)
	require.True(t, ok)
	require.Equal(t, 12, seconds)
}

func TestUpstreamRateLimitRetryAfterSeconds_CapsAtConfiguredMaximum(t *testing.T) {
	seconds, ok := UpstreamRateLimitRetryAfterSeconds(
		http.StatusTooManyRequests,
		http.Header{"Retry-After": []string{"600"}},
		nil,
		300,
	)
	require.True(t, ok)
	require.Equal(t, 300, seconds)
}

func TestUpstreamRateLimitRetryAfterSeconds_DefaultCapWhenUnset(t *testing.T) {
	seconds, ok := UpstreamRateLimitRetryAfterSeconds(
		http.StatusTooManyRequests,
		http.Header{"Retry-After": []string{"3600"}},
		nil,
		0,
	)
	require.True(t, ok)
	require.Equal(t, defaultRetryAfterMaxSeconds, seconds)
}

func TestUpstreamRateLimitRetryAfterSeconds_RejectsCapacityShed(t *testing.T) {
	body := []byte(`{"error":{"type":"server_error","code":"server_is_overloaded","message":"Our servers are currently overloaded. Please try again later.","headers":{"retry-after":"480"}}}`)

	seconds, ok := UpstreamRateLimitRetryAfterSeconds(http.StatusTooManyRequests, nil, body, 300)
	require.False(t, ok, "capacity-shed windows are intentionally not forwarded (#8560, #8938)")
	require.Zero(t, seconds)
}

func TestUpstreamRateLimitRetryAfterSeconds_IgnoresNonRateLimitStatuses(t *testing.T) {
	for _, status := range []int{
		http.StatusOK,
		http.StatusBadRequest,
		http.StatusServiceUnavailable,
		http.StatusBadGateway,
		http.StatusGatewayTimeout,
		529,
	} {
		seconds, ok := UpstreamRateLimitRetryAfterSeconds(
			status,
			http.Header{"Retry-After": []string{"30"}},
			nil,
			300,
		)
		require.False(t, ok, "status %d must not forward Retry-After", status)
		require.Zero(t, seconds)
	}
}

func TestUpstreamRateLimitRetryAfterSeconds_NoHint(t *testing.T) {
	seconds, ok := UpstreamRateLimitRetryAfterSeconds(
		http.StatusTooManyRequests,
		http.Header{},
		[]byte(`{"error":{"message":"rate limit exceeded"}}`),
		300,
	)
	require.False(t, ok, "unknown recovery time must not be invented")
	require.Zero(t, seconds)
}

func TestUpstreamRateLimitRetryAfterSeconds_HTTPDate(t *testing.T) {
	header := http.Header{"Retry-After": []string{time.Now().Add(30 * time.Second).UTC().Format(http.TimeFormat)}}

	seconds, ok := UpstreamRateLimitRetryAfterSeconds(http.StatusTooManyRequests, header, nil, 300)
	require.True(t, ok)
	require.GreaterOrEqual(t, seconds, 27)
	require.LessOrEqual(t, seconds, 30)
}

func TestParseUpstreamTryAgainInDelay_Units(t *testing.T) {
	cases := []struct {
		name string
		body string
		want time.Duration
	}{
		{"milliseconds", `{"error":{"message":"Rate limit reached. Please try again in 139ms."}}`, 139 * time.Millisecond},
		{"seconds", `{"error":{"message":"Rate limit reached. Please try again in 2.5s."}}`, 2500 * time.Millisecond},
		{"minutes", `{"error":{"message":"Please try again in 1.5 minutes."}}`, 90 * time.Second},
		{"response envelope", `{"response":{"error":{"message":"Please try again in 300ms"}}}`, 300 * time.Millisecond},
		{"top level message", `{"message":"Please try again in 250ms"}`, 250 * time.Millisecond},
		{"non json body", `Rate limit reached. Please try again in 120ms.`, 120 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			delay, ok := parseUpstreamTryAgainInDelay([]byte(tc.body))
			require.True(t, ok)
			require.Equal(t, tc.want, delay)
		})
	}
}

func TestParseUpstreamTryAgainInDelay_NoMatch(t *testing.T) {
	for _, body := range []string{
		``,
		`{"error":{"message":"rate limit exceeded"}}`,
		`{"error":{"message":"Please try again in 0ms"}}`,
		`{"error":{"message":"Please try again in -5s"}}`,
		`{"error":{"message":"Please try again soon"}}`,
	} {
		delay, ok := parseUpstreamTryAgainInDelay([]byte(body))
		require.False(t, ok, "body %q must not yield a hint", body)
		require.Zero(t, delay)
	}
}

func TestParseUpstreamTryAgainInDelay_IgnoresNonErrorFields(t *testing.T) {
	body := []byte(`{"input":"Please try again in 5 minutes","error":{"message":"rate limit exceeded"}}`)

	delay, ok := parseUpstreamTryAgainInDelay(body)
	require.False(t, ok, "a phrase outside error-message fields must never be read as a hint")
	require.Zero(t, delay)
}

func TestOpenAIRequestScopedRetryDelay_FallsBackToTryAgainIn(t *testing.T) {
	body := []byte(`{"error":{"message":"Rate limit reached for gpt-6.3-astra on tokens per min (TPM). Please try again in 139ms."}}`)

	require.Equal(t, 139*time.Millisecond, openAIRequestScopedRetryDelay(nil, body))
}

func TestOpenAIRequestScopedRetryDelay_HeaderWinsOverBody(t *testing.T) {
	headers := http.Header{"Retry-After": []string{"2"}}
	body := []byte(`{"error":{"message":"Please try again in 139ms"}}`)

	require.Equal(t, 2*time.Second, openAIRequestScopedRetryDelay(headers, body))
}

func TestOpenAIRequestScopedRetryDelay_ClampsTryAgainIn(t *testing.T) {
	body := []byte(`{"error":{"message":"Please try again in 20 minutes"}}`)

	require.Equal(t, openAIRequestScopedRetryMaxDelay, openAIRequestScopedRetryDelay(nil, body))
}

func TestOpenAIRequestScopedRetryDelay_NoHint(t *testing.T) {
	require.Zero(t, openAIRequestScopedRetryDelay(nil, []byte(`{"error":{"message":"rate limit exceeded"}}`)))
}

func TestCeilRetryAfterSeconds(t *testing.T) {
	require.Zero(t, ceilRetryAfterSeconds(0, 300))
	require.Zero(t, ceilRetryAfterSeconds(-time.Second, 300))
	require.Equal(t, 1, ceilRetryAfterSeconds(200*time.Millisecond, 300))
	require.Equal(t, 2, ceilRetryAfterSeconds(1500*time.Millisecond, 300))
	require.Equal(t, 300, ceilRetryAfterSeconds(10*time.Minute, 300))
}

func TestAccountCooldownRemaining_OverlappingWindowsUseLatestEnd(t *testing.T) {
	now := time.Now()
	rateLimitResetAt := now.Add(30 * time.Second)
	tempUnschedulableUntil := now.Add(90 * time.Second)
	account := &Account{
		RateLimitResetAt:       &rateLimitResetAt,
		TempUnschedulableUntil: &tempUnschedulableUntil,
	}

	remaining := accountCooldownRemaining(context.Background(), account, "gpt-5")
	require.GreaterOrEqual(t, remaining, 89*time.Second)
	require.LessOrEqual(t, remaining, 90*time.Second)
}

func TestAccountCooldownRemaining_ModelRateLimit(t *testing.T) {
	resetAt := time.Now().Add(2 * time.Minute).UTC().Format(time.RFC3339)
	account := &Account{
		Extra: map[string]any{
			modelRateLimitsKey: map[string]any{
				"gpt-5": map[string]any{"rate_limit_reset_at": resetAt},
			},
		},
	}

	remaining := accountCooldownRemaining(context.Background(), account, "gpt-5")
	require.GreaterOrEqual(t, remaining, 119*time.Second)
	require.LessOrEqual(t, remaining, 120*time.Second)
}

func TestAccountCooldownRemaining_NoCooldown(t *testing.T) {
	require.Zero(t, accountCooldownRemaining(context.Background(), nil, "gpt-5"))
	require.Zero(t, accountCooldownRemaining(context.Background(), &Account{}, "gpt-5"))
}

func TestDownstreamRetryAfterMaxSeconds(t *testing.T) {
	require.Equal(t, 300, DownstreamRetryAfterMaxSeconds(nil))
	require.Equal(t, 300, DownstreamRetryAfterMaxSeconds(&config.Config{}))

	cfg := &config.Config{Gateway: config.GatewayConfig{RetryAfterMaxSeconds: 60}}
	require.Equal(t, 60, DownstreamRetryAfterMaxSeconds(cfg))

	seconds, ok := UpstreamRateLimitRetryAfterSeconds(
		http.StatusTooManyRequests,
		http.Header{"Retry-After": []string{"600"}},
		nil,
		DownstreamRetryAfterMaxSeconds(cfg),
	)
	require.True(t, ok)
	require.Equal(t, 60, seconds)
}
