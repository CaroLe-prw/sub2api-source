package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func runDelayedResponseStreamForTTFT(
	t *testing.T,
	account *Account,
	preamble string,
	delay time.Duration,
	tail string,
	firstOutputTimeout time.Duration,
) (*openaiStreamingResultPassthrough, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pr.Close() })

	go func() {
		defer func() { _ = pw.Close() }()
		if preamble != "" {
			if _, err := io.WriteString(pw, preamble); err != nil {
				return
			}
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-c.Request.Context().Done():
				return
			}
		}
		if tail != "" {
			_, _ = io.WriteString(pw, tail)
		}
	}()

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       pr,
	}
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	return svc.handleStreamingResponsePassthroughWithFirstOutput(
		c.Request.Context(),
		resp,
		c,
		account,
		time.Now(),
		"gpt-6.3-astra",
		"gpt-6.3-astra",
		"",
		firstOutputTimeout,
	)
}

func TestSIWCFirstTokenUsesFirstUpstreamResponseEvent(t *testing.T) {
	const (
		preamble = "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\"}}\n\n"
		tail     = "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"
		delay = 180 * time.Millisecond
	)

	t.Run("siwc records first response event time", func(t *testing.T) {
		account := &Account{
			ID:       1,
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Extra:    map[string]any{OpenAISIWCEnabledKey: true},
		}
		result, err := runDelayedResponseStreamForTTFT(t, account, preamble, delay, tail, 0)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotNil(t, result.firstTokenMs)
		require.Less(t, *result.firstTokenMs, int(delay.Milliseconds())-40)
	})

	t.Run("non-siwc keeps semantic ttft", func(t *testing.T) {
		account := &Account{
			ID:       2,
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
		}
		result, err := runDelayedResponseStreamForTTFT(t, account, preamble, delay, tail, 0)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotNil(t, result.firstTokenMs)
		require.GreaterOrEqual(t, *result.firstTokenMs, int(delay.Milliseconds())-20)
	})

	t.Run("siwc response created does not disarm first output timeout", func(t *testing.T) {
		account := &Account{
			ID:       3,
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Extra:    map[string]any{OpenAISIWCEnabledKey: true},
		}
		_, err := runDelayedResponseStreamForTTFT(t, account, preamble, 250*time.Millisecond, tail, 80*time.Millisecond)
		require.Error(t, err)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
	})

	t.Run("siwc ignores leading keepalive and failed events", func(t *testing.T) {
		account := &Account{
			ID:       4,
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Extra:    map[string]any{OpenAISIWCEnabledKey: true},
		}
		keepalive := "event: keepalive\ndata: {\"type\":\"keepalive\"}\n\n"
		result, err := runDelayedResponseStreamForTTFT(t, account, keepalive, delay, tail, 0)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.NotNil(t, result.firstTokenMs)
		require.GreaterOrEqual(t, *result.firstTokenMs, int(delay.Milliseconds())-20)

		// Under visible TTFT mode, response.failed alone does not set firstTokenMs,
		// so this directly verifies siwcFirstResponseMs skips response.failed.
		gatewayForwardingCache.Store(&cachedGatewayForwardingSettings{
			openAITTFTMode: OpenAITTFTModeVisible,
			expiresAt:      time.Now().Add(time.Minute).UnixNano(),
		})
		t.Cleanup(func() {
			gatewayForwardingCache.Store(&cachedGatewayForwardingSettings{
				openAITTFTMode: OpenAITTFTModeSemantic,
				expiresAt:      time.Now().Add(time.Minute).UnixNano(),
			})
		})
		gin.SetMode(gin.TestMode)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		pr, pw := io.Pipe()
		go func() {
			defer func() { _ = pw.Close() }()
			_, _ = io.WriteString(pw, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":\"cyber_policy\",\"message\":\"blocked\"},\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n")
		}()
		svc := &OpenAIGatewayService{cfg: &config.Config{}}
		failedResult, failedErr := svc.handleStreamingResponsePassthroughWithFirstOutput(
			context.Background(),
			&http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: pr},
			c,
			account,
			time.Now(),
			"gpt-6.3-astra",
			"gpt-6.3-astra",
			"",
			0,
		)
		require.Error(t, failedErr)
		require.NotNil(t, failedResult)
		require.Nil(t, failedResult.firstTokenMs)
	})
}
