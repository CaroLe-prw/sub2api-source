package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const wsEncryptedAgentFrame = `{"type":"response.create","model":"gpt-5.1","input":[{"type":"agent_message","author":"/root/child","recipient":"/root","content":[{"type":"input_text","text":"Message Type: MESSAGE\nPayload:\n"},{"type":"encrypted_content","encrypted_content":"ws-owner-cipher"}]},{"type":"message","role":"user","content":"continue"}]}`

type wsAgentOwnerHarness struct {
	gateway *service.OpenAIGatewayService
	repo    *openAIWSFailoverHandlerAccountRepoStub
	apiKey  *service.APIKey
	url     string
	done    chan struct{}
}

func wsAgentOwnerAccount(id int64, priority int, baseURL string) service.Account {
	return service.Account{
		ID: id, Name: "ws-owner-" + string(rune('a'+id%26)), Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Concurrency: 2, Priority: priority,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": baseURL},
		Extra: map[string]any{
			"openai_apikey_responses_websockets_v2_enabled": true,
			"openai_apikey_responses_websockets_v2_mode":    service.OpenAIWSIngressModeCtxPool,
		},
	}
}

func newWSAgentOwnerHarness(t *testing.T, accounts []service.Account) *wsAgentOwnerHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	groupID := int64(4377)
	cfg := &config.Config{}
	cfg.RunMode = config.RunModeSimple
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.ModeRouterV2Enabled = true
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3
	cfg.Gateway.MaxAccountSwitches = 2

	repo := &openAIWSFailoverHandlerAccountRepoStub{accounts: accounts}
	rateLimitSvc := service.NewRateLimitService(repo, nil, cfg, nil, nil)
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	gateway := service.NewOpenAIGatewayService(
		repo, nil, nil, nil, nil, nil, nil, cfg, nil, nil,
		service.NewBillingService(cfg, nil), rateLimitSvc, billing, nil, &service.DeferredService{},
		nil, nil, nil, nil, nil, nil, nil,
	)
	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) {
			return true, nil
		},
	}
	h := &OpenAIGatewayHandler{
		gatewayService:      gateway,
		billingCacheService: billing,
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, time.Second),
		maxAccountSwitches:  2,
	}
	apiKey := &service.APIKey{
		ID: 1877, GroupID: &groupID,
		User:  &service.User{ID: 1777, Status: service.StatusActive},
		Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive},
	}
	done := make(chan struct{})
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 1})
		c.Next()
	})
	router.GET("/openai/v1/responses", func(c *gin.Context) {
		h.ResponsesWebSocket(c)
		close(done)
	})
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	return &wsAgentOwnerHarness{gateway: gateway, repo: repo, apiKey: apiKey,
		url: "ws" + strings.TrimPrefix(server.URL, "http") + "/openai/v1/responses", done: done}
}

func (h *wsAgentOwnerHarness) seedOwner(t *testing.T, owner service.Account) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	require.Equal(t, 1, h.gateway.RecordOpenAIAgentOwners(c, h.apiKey.GroupID, h.apiKey.ID, &owner, []byte(wsEncryptedAgentFrame)))
}

func (h *wsAgentOwnerHarness) sendFirstFrame(t *testing.T) *coderws.Conn {
	t.Helper()
	dialCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := coderws.Dial(dialCtx, h.url, &coderws.DialOptions{CompressionMode: coderws.CompressionContextTakeover})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })
	writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelWrite()
	require.NoError(t, conn.Write(writeCtx, coderws.MessageText, []byte(wsEncryptedAgentFrame)))
	return conn
}

func (h *wsAgentOwnerHarness) waitDone(t *testing.T) {
	t.Helper()
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		t.Fatal("websocket handler did not finish")
	}
}

func TestOpenAIResponsesWebSocket_EncryptedAgentOwnerRateLimitedAsksClientToWait(t *testing.T) {
	var hits sync.Map
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Store(r.URL.Path, true)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	accounts := []service.Account{wsAgentOwnerAccount(9921, 50, upstream.URL), wsAgentOwnerAccount(9922, 1, upstream.URL)}
	h := newWSAgentOwnerHarness(t, accounts)
	h.seedOwner(t, accounts[0])
	resetAt := time.Now().Add(10 * time.Minute)
	h.repo.accounts[0].RateLimitResetAt = &resetAt

	conn := h.sendFirstFrame(t)
	readCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, event, err := conn.Read(readCtx)
	cancel()
	require.NoError(t, err)
	require.Equal(t, "error", gjson.GetBytes(event, "type").String())
	require.Equal(t, "encrypted_agent_owner_rate_limited", gjson.GetBytes(event, "error.code").String())
	require.Equal(t, int64(http.StatusTooManyRequests), gjson.GetBytes(event, "status").Int())
	require.NotEmpty(t, gjson.GetBytes(event, "retry_after").String())

	closeCtx, cancelClose := context.WithTimeout(context.Background(), 3*time.Second)
	_, _, err = conn.Read(closeCtx)
	cancelClose()
	var closeErr coderws.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, coderws.StatusTryAgainLater, closeErr.Code)
	require.Equal(t, encryptedAgentOwnerWaitCloseReason, closeErr.Reason)
	h.waitDone(t)

	empty := true
	hits.Range(func(any, any) bool { empty = false; return false })
	require.True(t, empty, "a waiting owner must not trigger any upstream dial")
}

func TestOpenAIResponsesWebSocket_EncryptedAgentOwnerPinnedFirst(t *testing.T) {
	var mu sync.Mutex
	var order []string
	newUpstream := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
		}))
	}
	ownerUpstream := newUpstream("owner")
	defer ownerUpstream.Close()
	otherUpstream := newUpstream("other")
	defer otherUpstream.Close()
	accounts := []service.Account{wsAgentOwnerAccount(9931, 50, ownerUpstream.URL), wsAgentOwnerAccount(9932, 1, otherUpstream.URL)}
	h := newWSAgentOwnerHarness(t, accounts)
	h.seedOwner(t, accounts[0])

	conn := h.sendFirstFrame(t)
	for {
		readCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _, err := conn.Read(readCtx)
		cancel()
		if err != nil {
			break
		}
	}
	h.waitDone(t)
	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, order)
	require.Equal(t, "owner", order[0])
}
