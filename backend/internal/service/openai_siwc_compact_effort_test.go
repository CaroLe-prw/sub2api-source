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
	`data: {"type":"response.completed","response":{"id":"r1","status":"completed","output":[{"type":"compaction","id":"cmp_1","encrypted_content":"AAA"}],"usage":{"input_tokens":50,"output_tokens":20,"output_tokens_details":{"reasoning_tokens":12},"total_tokens":70}}}` + "\n\n"

func TestCapSIWCCompactionEffort(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"max", `{"reasoning":{"effort":"max","summary":"auto"}}`, "medium"},
		{"xhigh", `{"reasoning":{"effort":"xhigh"}}`, "medium"},
		{"high", `{"reasoning":{"effort":"high"}}`, "medium"},
		{"medium", `{"reasoning":{"effort":"medium"}}`, "medium"},
		{"low", `{"reasoning":{"effort":"low"}}`, "low"},
		{"none", `{"reasoning":{"effort":"none"}}`, "none"},
		{"unset", `{"input":[]}`, ""},
		{"update raises", `{"reasoning":{"effort":"low"},"input":[{"type":"configuration_update","reasoning":{"effort":"max"}}]}`, "medium"},
		{"update lowers", `{"reasoning":{"effort":"max"},"input":[{"type":"configuration_update","reasoning":{"effort":"low"}}]}`, "low"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capped, err := capSIWCCompactionEffort([]byte(tc.body), "gpt-6.2-sol")
			require.NoError(t, err)
			sent, err := normalizeSIWCBody(capped)
			require.NoError(t, err)
			require.Equal(t, tc.want, gjson.GetBytes(sent, "reasoning.effort").String())
			require.Equal(t, gjson.Get(tc.body, "reasoning.summary").String(), gjson.GetBytes(sent, "reasoning.summary").String())
		})
	}
}

func TestSIWCForwardCapsEffortOnlyForCompaction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	history := strings.Repeat("history ", 1000)
	for _, tc := range []struct{ name, path, tail, want string }{
		{"trigger", "/v1/responses", `,{"type":"compaction_trigger"}`, "medium"},
		{"compact path", "/v1/responses/compact", "", "medium"},
		{"ordinary", "/v1/responses", "", "xhigh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &siwcReauthRepo{ciphertext: encryptedSIWCGrant(t, siwcGrant{AccessToken: "at", RefreshToken: "rt", ClientID: "client", Subject: "sub",
				Email: "user@example.com", Scope: openai.SIWCScopes, ExpiresAt: time.Now().Add(24 * time.Hour).Unix()})}
			upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK,
				Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(siwcCompactionTestSSE))}}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream, siwcService: newSIWCReauthService(repo, &siwcReauthTokenClient{})}
			account := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1,
				Credentials: map[string]any{"email": "user@example.com"}, Extra: map[string]any{OpenAISIWCEnabledKey: true}}
			body := []byte(`{"model":"gpt-6.2-sol","stream":true,"reasoning":{"effort":"xhigh"},"input":[{"type":"message","role":"user","content":"` + history + `"}` + tc.tail + `]}`)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(string(body)))

			result, err := svc.forwardSIWC(context.Background(), c, account, body, time.Now())
			require.NoError(t, err)
			require.Len(t, upstream.bodies, 1)
			require.Equal(t, tc.want, gjson.GetBytes(upstream.lastBody, "reasoning.effort").String())
			require.Equal(t, int64(1), gjson.GetBytes(upstream.lastBody, "input.#").Int())
			require.Equal(t, "user", gjson.GetBytes(upstream.lastBody, "input.0.role").String())
			require.NotNil(t, result.ReasoningEffort)
			require.Equal(t, tc.want, *result.ReasoningEffort)
			require.Equal(t, 20, result.Usage.OutputTokens)
			require.Contains(t, rec.Body.String(), "cmp_1")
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
