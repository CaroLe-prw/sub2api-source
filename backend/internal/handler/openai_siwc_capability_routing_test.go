//go:build unit

package handler

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const siwcClientVideoReadRequest = `{"model":"public-alias","input":[{"role":"user","content":[{"type":"input_video_reference","execution":"client","video_id":"clip"},{"type":"input_text","text":"look"}]}],"tools":[{"type":"video_read","execution":"client"}],"store":false,"stream":false}`

const siwcAudioRequest = `{"model":"public-alias","input":[{"role":"user","content":[{"type":"input_audio","audio_url":"data:audio/wav;base64,AAAA"},{"type":"input_text","text":"Transcribe the audio."}]}],"store":false,"stream":false}`

func siwcRoutingAccounts(withCompatible bool) []service.Account {
	accounts := solToolsTestAccounts(true, true)
	accounts[0].Type = service.AccountTypeOAuth
	accounts[0].Extra[service.OpenAISIWCEnabledKey] = true
	accounts[0].Priority = 0
	accounts[1].Priority = 50
	if !withCompatible {
		return accounts[:1]
	}
	return accounts
}

type siwcRoutingRepo struct {
	*grokCredentialHandlerRepo
}

func (r siwcRoutingRepo) ListModelAvailabilityCandidates(_ context.Context, _ *int64, _ []string, _ bool) ([]service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]service.Account(nil), r.accounts...), nil
}

type siwcRoutingGrants struct{ service.OpenAISIWCRepository }

func (siwcRoutingGrants) GetSIWCCredentials(context.Context, int64) (string, error) {
	return `{"access_token":"test-access","refresh_token":"test-refresh","client_id":"test-client","subject":"test-subject","email":"user@example.com","scope":"chatgpt.tokens.use.direct","expires_at":4102444800}`, nil
}

// Share the read-only fixture so the SIWC session store starts just one cleanup worker.
var siwcRoutingService = sync.OnceValue(func() *service.OpenAISIWCService {
	cfg := &config.Config{}
	cfg.Totp.EncryptionKeyConfigured = true
	return service.NewOpenAISIWCService(siwcRoutingGrants{}, &grokCredentialHandlerRepo{}, nil, nil, passthroughEncryptor{}, cfg)
})

func newSIWCRoutingHandler(t *testing.T, accounts []service.Account, upstream service.HTTPUpstream) *OpenAIGatewayHandler {
	t.Helper()
	cfg := &config.Config{RunMode: config.RunModeSimple}
	repo := siwcRoutingRepo{&grokCredentialHandlerRepo{accounts: accounts}}
	gateway := service.ProvideOpenAIGatewayService(
		repo, nil, nil, nil, nil, nil, nil, cfg,
		nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, nil, nil, nil, nil, nil, siwcRoutingService(),
	)
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	h := NewOpenAIGatewayHandler(
		gateway, service.NewConcurrencyService(nil), billing,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil, nil, nil, nil, cfg,
	)
	h.maxAccountSwitches = 10
	return h
}

func siwcRoutingOK() *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(solToolsTestResponse)),
	}
}

func TestSIWCHostedToolReroutesToCompatibleAccount(t *testing.T) {
	accounts := siwcRoutingAccounts(true)
	require.True(t, accounts[0].IsSIWCEnabled())
	upstream := newAstraProCapturedUpstream(siwcRoutingOK())
	h := newSIWCRoutingHandler(t, accounts, upstream)
	c, rec := newAstraProFailoverContext(t, siwcClientVideoReadRequest)
	h.Responses(c)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	_, ids, _ := upstream.snapshot()
	require.Equal(t, []int64{2}, ids)
}

func TestSIWCHostedToolWithoutCompatibleAccountKeepsRejection(t *testing.T) {
	upstream := newAstraProCapturedUpstream()
	h := newSIWCRoutingHandler(t, siwcRoutingAccounts(false), upstream)
	c, rec := newAstraProFailoverContext(t, siwcClientVideoReadRequest)
	h.Responses(c)
	_, ids, _ := upstream.snapshot()
	require.Empty(t, ids)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Equal(t, "OPENAI_SIWC_UNSUPPORTED_TOOL", gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
}

func TestAudioInputSkipsSIWCAccount(t *testing.T) {
	upstream := newAstraProCapturedUpstream(siwcRoutingOK())
	h := newSIWCRoutingHandler(t, siwcRoutingAccounts(true), upstream)
	c, rec := newAstraProFailoverContext(t, siwcAudioRequest)
	h.Responses(c)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	_, ids, _ := upstream.snapshot()
	require.Equal(t, []int64{2}, ids)
}

func TestAudioInputWithOnlySIWCAccountsRejectsLocally(t *testing.T) {
	upstream := newAstraProCapturedUpstream()
	h := newSIWCRoutingHandler(t, siwcRoutingAccounts(false), upstream)
	c, rec := newAstraProFailoverContext(t, siwcAudioRequest)
	h.Responses(c)
	_, ids, _ := upstream.snapshot()
	require.Empty(t, ids)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	require.Equal(t, audioInputUnsupportedCode, gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
}

func siwcQuotaResponse() *http.Response {
	return &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Content-Type": {"application/json"}, "Retry-After": {"60"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"subscription_sharing_usage_limit_exceeded","message":"limit reached"}}`)),
	}
}

func TestSIWCQuotaSwitchesDirectlyToNextAccount(t *testing.T) {
	const quotaFrame = `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"usage_limit_reached","message":"limit reached"}}}` + "\n\n"
	for _, tc := range []struct {
		name       string
		stream     bool
		first      *http.Response
		second     *http.Response
		wantStatus int
	}{
		{"success", false, siwcQuotaResponse(), siwcRoutingOK(), http.StatusOK},
		{"stream", true, preContentSSEResponse(io.NopCloser(strings.NewReader(quotaFrame))), openAIResponsesSSEOKResponse("gpt-6.1-sol"), http.StatusOK},
		{"exhausted", false, siwcQuotaResponse(), siwcQuotaResponse(), http.StatusTooManyRequests},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accounts := siwcRoutingAccounts(true)
			for i := range accounts {
				accounts[i].Type = service.AccountTypeOAuth
				accounts[i].Extra[service.OpenAISIWCEnabledKey] = true
				accounts[i].Credentials["email"] = "user@example.com"
			}
			upstream := newAstraProCapturedUpstream(tc.first, tc.second)
			h := newSIWCRoutingHandler(t, accounts, upstream)
			c, rec := newAstraProFailoverContext(t, fmt.Sprintf(`{"model":"public-alias","input":"hello","stream":%t}`, tc.stream))
			h.Responses(c)
			_, ids, _ := upstream.snapshot()
			require.Equal(t, []int64{1, 2}, ids, rec.Body.String())
			require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
			if tc.wantStatus == http.StatusOK {
				require.Contains(t, rec.Body.String(), "completed")
				require.NotContains(t, rec.Body.String(), "usage_limit_reached")
			} else {
				require.Equal(t, "60", rec.Header().Get("Retry-After"))
				require.Equal(t, "usage_limit_reached", gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
			}
		})
	}
}

func TestSIWCQuotaExhaustionReplacesStagedStreamHeaders(t *testing.T) {
	c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6.1-sol","input":"hello","stream":true}`)
	c.Header("Content-Type", "text/event-stream")
	failure := &service.UpstreamFailoverError{
		StatusCode:      http.StatusTooManyRequests,
		ResponseHeaders: http.Header{"Retry-After": {"60"}},
		ResponseBody:    []byte(`{"error":{"code":"usage_limit_reached"}}`),
	}
	(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, failure, false)
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	require.Contains(t, rec.Header().Get("Content-Type"), "application/json")
	require.Equal(t, "60", rec.Header().Get("Retry-After"))
	require.Equal(t, "usage_limit_reached", gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
	require.Equal(t, "当前账号额度已用完，请等待额度恢复后重试。", gjson.GetBytes(rec.Body.Bytes(), "error.message").String())
}
