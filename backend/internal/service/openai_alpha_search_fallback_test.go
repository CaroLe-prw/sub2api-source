package service

import (
	"bytes"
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
	"github.com/tidwall/gjson"
)

type alphaFallbackReply struct {
	status int
	body   string
}

type alphaFallbackUpstream struct {
	HTTPUpstream
	replies map[string]alphaFallbackReply
	urls    []string
	bodies  [][]byte
	headers []http.Header
}

func (u *alphaFallbackUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	u.urls = append(u.urls, req.URL.String())
	u.bodies = append(u.bodies, body)
	u.headers = append(u.headers, req.Header.Clone())
	reply := u.replies[req.URL.Path]
	return &http.Response{StatusCode: reply.status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(reply.body))}, nil
}

func runAlphaFallback(t *testing.T, svc *OpenAIGatewayService, account *Account) (*OpenAIForwardResult, *httptest.ResponseRecorder, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	body := []byte(`{"id":"s","model":"gpt-6.3-astra","commands":{"search_query":[{"q":"news"}]}}`)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/alpha/search", bytes.NewReader(body))
	c.Request.Header.Set("Authorization", "Bearer client-key")
	c.Request.Header.Set("User-Agent", "codex_cli_rs/1.0")
	result, err := svc.ForwardAlphaSearch(context.Background(), c, account, body)
	return result, recorder, err
}

func alphaFallbackFixture(replies map[string]alphaFallbackReply) (*OpenAIGatewayService, *alphaFallbackUpstream, *alphaSearchAccountStateRepo, *Account) {
	upstream := &alphaFallbackUpstream{replies: replies}
	repo := &alphaSearchAccountStateRepo{}
	cfg := &config.Config{}
	svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream, accountRepo: repo, rateLimitService: NewRateLimitService(repo, nil, cfg, nil, nil)}
	account := &Account{ID: 10, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"api_key": "sk-upstream", "base_url": "https://relay.example/v1"}}
	return svc, upstream, repo, account
}

func TestAlphaSearchAPIKeyFallsBackToResponses(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		svc, upstream, repo, account := alphaFallbackFixture(map[string]alphaFallbackReply{
			"/v1/alpha/search": {status, `{"error":{"message":"Invalid URL (POST /v1/alpha/search)."}}`},
			"/v1/responses":    {http.StatusOK, alphaSearchResponsesSSE("search result")},
		})
		result, recorder, err := runAlphaFallback(t, svc, account)
		require.NoError(t, err)
		require.Equal(t, 1, result.WebSearchCalls)
		require.Equal(t, "/v1/responses", result.UpstreamEndpoint)
		require.Equal(t, http.StatusOK, recorder.Code)
		require.Equal(t, "search result", gjson.Get(recorder.Body.String(), "output").String())
		require.Equal(t, "https://example.com/news", gjson.Get(recorder.Body.String(), "results.0.url").String())
		require.Equal(t, []string{"https://relay.example/v1/alpha/search", "https://relay.example/v1/responses"}, upstream.urls)
		require.Equal(t, "web_search", gjson.GetBytes(upstream.bodies[1], "tools.0.type").String())
		require.Equal(t, "gpt-6.3-astra", gjson.GetBytes(upstream.bodies[1], "model").String())
		require.Equal(t, "Bearer sk-upstream", upstream.headers[1].Get("Authorization"))
		require.Equal(t, "codex_cli_rs/1.0", upstream.headers[1].Get("User-Agent"))

		_, _, err = runAlphaFallback(t, svc, account)
		require.NoError(t, err)
		require.Len(t, upstream.urls, 3)
		require.Equal(t, "https://relay.example/v1/responses", upstream.urls[2])

		account.Credentials["base_url"] = "https://other.example/v1"
		_, _, err = runAlphaFallback(t, svc, account)
		require.NoError(t, err)
		require.Equal(t, "https://other.example/v1/alpha/search", upstream.urls[3])

		svc.alphaSearchUnsupported.Store(account.ID, alphaSearchUnsupportedEntry{baseURL: account.GetOpenAIBaseURL(), until: time.Now().Add(-time.Second)})
		require.False(t, svc.shouldSkipAlphaSearchEndpoint(account))
		require.Zero(t, repo.setErrorCalls)
	}
}

func TestAlphaSearchAPIKeyKeepsNativeEndpoint(t *testing.T) {
	svc, upstream, _, account := alphaFallbackFixture(map[string]alphaFallbackReply{"/v1/alpha/search": {http.StatusOK, `{"output":"native"}`}})
	result, recorder, err := runAlphaFallback(t, svc, account)
	require.NoError(t, err)
	require.Equal(t, 1, result.WebSearchCalls)
	require.Equal(t, `{"output":"native"}`, recorder.Body.String())
	require.Len(t, upstream.urls, 1)
}

func TestAlphaSearchAPIKeyFallbackFailuresSwitchAccountWithoutBilling(t *testing.T) {
	for name, tc := range map[string]struct {
		reply  alphaFallbackReply
		status int
	}{
		"responses missing":     {alphaFallbackReply{http.StatusNotFound, `{"error":{"message":"Not Found"}}`}, http.StatusNotFound},
		"web search rejected":   {alphaFallbackReply{http.StatusBadRequest, `{"error":{"message":"Unsupported tool: web_search"}}`}, http.StatusBadRequest},
		"stream failed":         {alphaFallbackReply{http.StatusOK, "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\"}}\n\n"}, http.StatusBadGateway},
		"tool silently ignored": {alphaFallbackReply{http.StatusOK, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"made up\"}]}]}}\n\n"}, http.StatusBadGateway},
	} {
		t.Run(name, func(t *testing.T) {
			svc, upstream, repo, account := alphaFallbackFixture(map[string]alphaFallbackReply{
				"/v1/alpha/search": {http.StatusNotFound, `{"error":{"message":"Invalid URL"}}`},
				"/v1/responses":    tc.reply,
			})
			result, recorder, err := runAlphaFallback(t, svc, account)
			require.Nil(t, result)
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.Equal(t, tc.status, failoverErr.StatusCode)
			require.True(t, failoverErr.ShouldRetryNextAccount())
			require.Empty(t, recorder.Body.String())
			require.Len(t, upstream.urls, 2)
			require.Zero(t, repo.setErrorCalls)
		})
	}
}
