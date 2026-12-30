package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const siwcCompactionTestSSE = "event: response.created\n" +
	`data: {"type":"response.created","response":{"id":"r1","output":[]}}` + "\n\n" +
	"event: response.output_item.done\n" +
	`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"compaction","id":"cmp_1","encrypted_content":"AAA"}}` + "\n\n" +
	"event: response.completed\n" +
	`data: {"type":"response.completed","response":{"id":"r1","status":"completed","output":[{"type":"compaction","id":"cmp_1","encrypted_content":"AAA"}],"usage":{"input_tokens":50,"input_tokens_details":{"cached_tokens":32},"output_tokens":20,"output_tokens_details":{"reasoning_tokens":12},"total_tokens":70}}}` + "\n\n"

func TestSIWCCompactionPreservesEffectiveEffort(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"max", `{"reasoning":{"effort":"max","summary":"auto"}}`, "max"},
		{"xhigh", `{"reasoning":{"effort":"xhigh"}}`, "xhigh"},
		{"high", `{"reasoning":{"effort":"high"}}`, "high"},
		{"medium", `{"reasoning":{"effort":"medium"}}`, "medium"},
		{"low", `{"reasoning":{"effort":"low"}}`, "low"},
		{"none", `{"reasoning":{"effort":"none"}}`, "none"},
		{"unset", `{"input":[]}`, ""},
		{"update raises", `{"reasoning":{"effort":"low"},"input":[{"type":"configuration_update","reasoning":{"effort":"max"}}]}`, "max"},
		{"update lowers", `{"reasoning":{"effort":"max"},"input":[{"type":"configuration_update","reasoning":{"effort":"low"}}]}`, "low"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent, err := normalizeSIWCBody([]byte(tc.body))
			require.NoError(t, err)
			require.Equal(t, tc.want, gjson.GetBytes(sent, "reasoning.effort").String())
			require.Equal(t, gjson.Get(tc.body, "reasoning.summary").String(), gjson.GetBytes(sent, "reasoning.summary").String())
		})
	}
}

func TestSIWCForwardPreservesCacheAndEffortAcrossCompaction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const summarySSE = "event: response.completed\n" +
		`data: {"type":"response.completed","response":{"id":"r1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"summary result"}]}],"usage":{"input_tokens":50,"input_tokens_details":{"cached_tokens":32},"output_tokens":20,"total_tokens":70}}}` + "\n\n"
	for _, tc := range []struct {
		name, path, tail string
		apiKey, summary  bool
	}{
		{"trigger", "/v1/responses", `,{"type":"compaction_trigger"}`, false, false},
		{"compact path", "/v1/responses/compact", "", false, false},
		{"summary", "/v1/responses/compact", "", false, true},
		{"ordinary", "/v1/responses", "", false, false},
		{"api key compact", "/v1/responses/compact", "", true, false},
		{"api key summary", "/v1/responses/compact", "", true, true},
		{"api key trigger", "/v1/responses", `,{"type":"compaction_trigger"}`, true, false},
		{"api key ordinary", "/v1/responses", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &siwcReauthRepo{ciphertext: encryptedSIWCGrant(t, siwcGrant{AccessToken: "at", RefreshToken: "rt", ClientID: "client", Subject: "sub",
				Email: "user@example.com", Scope: openai.SIWCScopes, ExpiresAt: time.Now().Add(24 * time.Hour).Unix()})}
			history := strings.Repeat("history ", 1000)
			stream, expectedOutput, inputCount := siwcCompactionTestSSE, "cmp_1", int64(1)
			if tc.summary {
				history = "short history"
				stream, expectedOutput, inputCount = summarySSE, "summary result", 2
			}
			upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK,
				Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream, siwcService: newSIWCReauthService(repo, &siwcReauthTokenClient{})}
			account := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1,
				Credentials: map[string]any{"email": "user@example.com"}, Extra: map[string]any{OpenAISIWCEnabledKey: true}}
			if tc.apiKey {
				account.Type = AccountTypeAPIKey
				account.Credentials = map[string]any{"api_key": "sk-test", "base_url": "https://relay.example.com"}
				account.Extra = map[string]any{OpenAISIWCUpstreamKey: true}
			}
			account.Credentials["model_mapping"] = map[string]any{"gpt-6-sol": "gpt-6.2-sol"}
			body := []byte(`{"model":"gpt-6-sol","prompt_cache_key":"conversation-A","stream":true,"reasoning":{"effort":"xhigh"},"input":[{"type":"message","role":"user","content":"` + history + `"}` + tc.tail + `]}`)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(string(body)))
			if isOpenAIResponsesCompactPath(c) {
				c.Set(openAICompactSessionSeedKey, "conversation-A")
				normalized, _, err := normalizeOpenAICompactRequestBody(body)
				require.NoError(t, err)
				require.False(t, gjson.GetBytes(normalized, "prompt_cache_key").Exists())
				body = normalized
			}

			result, err := svc.Forward(context.Background(), c, account, body)
			require.NoError(t, err)
			require.Len(t, upstream.bodies, 1)
			expectedKey := isolateOpenAIUpstreamSessionID(getAPIKeyIDFromContext(c), account, "conversation-A")
			if tc.apiKey {
				expectedKey = "conversation-A"
				require.Equal(t, "https://relay.example.com/v1/responses", upstream.lastReq.URL.String())
				require.Equal(t, "Bearer sk-test", upstream.lastReq.Header.Get("Authorization"))
			}
			require.Equal(t, expectedKey, gjson.GetBytes(upstream.lastBody, "prompt_cache_key").String())
			require.Equal(t, generateSessionUUID(expectedKey), upstream.lastReq.Header.Get("session_id"))
			require.Equal(t, "gpt-6.2-sol", gjson.GetBytes(upstream.lastBody, "model").String())
			require.Equal(t, "xhigh", gjson.GetBytes(upstream.lastBody, "reasoning.effort").String())
			require.Equal(t, inputCount, gjson.GetBytes(upstream.lastBody, "input.#").Int())
			require.Equal(t, "user", gjson.GetBytes(upstream.lastBody, "input.0.role").String())
			require.NotNil(t, result.ReasoningEffort)
			require.Equal(t, "xhigh", *result.ReasoningEffort)
			require.Equal(t, 32, result.Usage.CacheReadInputTokens)
			require.Equal(t, 20, result.Usage.OutputTokens)
			require.Contains(t, rec.Body.String(), expectedOutput)
			if isOpenAIResponsesCompactPath(c) {
				require.Equal(t, int64(32), gjson.GetBytes(rec.Body.Bytes(), "usage.input_tokens_details.cached_tokens").Int())
			}
			require.Equal(t, tc.path, c.Request.URL.Path)
		})
	}
}

func TestSIWCCompactionTimingBodyReportsOnceAndPreservesStream(t *testing.T) {
	var reports []siwcCompactionTiming
	body := newSIWCCompactionTimingBody(io.NopCloser(iotest.OneByteReader(strings.NewReader(siwcCompactionTestSSE))),
		time.Now().Add(-time.Second), func(timing siwcCompactionTiming) { reports = append(reports, timing) })
	out, err := io.ReadAll(body)
	require.NoError(t, err)
	require.NoError(t, body.Close())
	require.Equal(t, siwcCompactionTestSSE, string(out))
	require.Len(t, reports, 1)
	require.GreaterOrEqual(t, reports[0].compactionMs, int64(1000))
	require.GreaterOrEqual(t, reports[0].terminalMs, reports[0].compactionMs)
	require.Equal(t, "completed", reports[0].terminalType)
	require.Equal(t, int64(50), reports[0].inputTokens)
	require.Equal(t, 32, reports[0].cachedTokens)
	require.Equal(t, int64(20), reports[0].outputTokens)
	require.Equal(t, int64(12), reports[0].reasoningTokens)
}

func TestSIWCCompactionTimingBodyReportsTruncatedStream(t *testing.T) {
	var reports []siwcCompactionTiming
	body := newSIWCCompactionTimingBody(io.NopCloser(strings.NewReader("data: {\"type\":\"response.created\"}\n")), time.Now(),
		func(timing siwcCompactionTiming) { reports = append(reports, timing) })
	_, err := io.ReadAll(body)
	require.NoError(t, err)
	require.NoError(t, body.Close())
	require.Equal(t, []siwcCompactionTiming{{compactionMs: -1, terminalMs: -1}}, reports)
}
