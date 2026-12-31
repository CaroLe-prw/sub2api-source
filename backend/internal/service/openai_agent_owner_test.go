package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type agentOwnerAccountRepo struct {
	AccountRepository
	accounts map[int64]*Account
}

func (r *agentOwnerAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	return r.accounts[id], nil
}

func newAgentOwnerService(accounts ...*Account) *OpenAIGatewayService {
	repo := &agentOwnerAccountRepo{accounts: map[int64]*Account{}}
	for _, account := range accounts {
		repo.accounts[account.ID] = account
	}
	return &OpenAIGatewayService{cfg: &config.Config{}, accountRepo: repo}
}

func agentOwnerAccount(id int64, workspace string) *Account {
	return &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"chatgpt_account_id": workspace}, Extra: map[string]any{}}
}

func agentOwnerContext() *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	return c
}

func agentMessageBody(ciphers ...string) []byte {
	body := `{"model":"gpt-5.1","prompt_cache_key":"owner-session","input":[`
	for i, cipher := range ciphers {
		if i > 0 {
			body += ","
		}
		body += `{"type":"agent_message","author":"/root/a","recipient":"/root","content":[{"type":"input_text","text":"Payload:\nresult"},{"type":"encrypted_content","encrypted_content":"` + cipher + `"}]}`
	}
	return []byte(body + `,{"type":"message","role":"user","content":"go"}]}`)
}

func TestCollectOpenAIAgentOutputDigests(t *testing.T) {
	done := []byte(`{"type":"response.output_item.done","item":{"type":"function_call","namespace":"collaboration","name":"spawn_agent","arguments":"{\"target\":\"/root/a\",\"message\":\"cipher-out\"}"}}`)
	require.Equal(t, []string{openAIEncryptedContentDigest("cipher-out")}, collectOpenAIAgentOutputDigests(done))

	completed := []byte(`{"type":"response.completed","response":{"output":[{"type":"function_call","name":"send_message","arguments":"{\"message\":\"cipher-a\"}"},{"type":"function_call","name":"followup_task","arguments":"{\"message\":\"cipher-b\"}"}]}}`)
	require.Equal(t, []string{openAIEncryptedContentDigest("cipher-a"), openAIEncryptedContentDigest("cipher-b")}, collectOpenAIAgentOutputDigests(completed))

	plaintext := []byte(`{"output":[{"type":"function_call","name":"send_message","encrypted_function_args":[],"arguments":"{\"message\":\"hello\"}"}]}`)
	require.Empty(t, collectOpenAIAgentOutputDigests(plaintext))

	other := []byte(`{"item":{"type":"function_call","name":"exec_command","arguments":"{\"message\":\"spawn_agent\"}"}}`)
	require.Empty(t, collectOpenAIAgentOutputDigests(other))
}

func TestOpenAIAgentOwnerRecordFromOutputAndPlan(t *testing.T) {
	svc := newAgentOwnerService(agentOwnerAccount(1, "ws-a"))
	groupID := int64(5)
	c := agentOwnerContext()
	beginUpstreamResponseModelObservation(c).ObserveOpenAI(
		[]byte(`{"type":"response.output_item.done","item":{"type":"function_call","name":"spawn_agent","arguments":"{\"message\":\"cipher-1\"}"}}`),
		"response.output_item.done")
	require.Equal(t, 1, svc.RecordOpenAIAgentOwners(c, &groupID, 9, agentOwnerAccount(1, "ws-a"), []byte(`{"input":[]}`)))

	plan := svc.PlanOpenAIAgentOwnerRouting(context.Background(), &groupID, 9, agentMessageBody("cipher-1"))
	require.Equal(t, int64(1), plan.OwnerID)
	require.Equal(t, 1, plan.OwnerCount)
	require.Empty(t, plan.StripDigests)

	require.Zero(t, svc.PlanOpenAIAgentOwnerRouting(context.Background(), &groupID, 10, agentMessageBody("cipher-1")).OwnerID)
	other := int64(6)
	require.Zero(t, svc.PlanOpenAIAgentOwnerRouting(context.Background(), &other, 9, agentMessageBody("cipher-1")).OwnerID)
}

func TestOpenAIAgentOwnerRecordFromConsumedRequest(t *testing.T) {
	svc := newAgentOwnerService()
	groupID := int64(5)
	body := agentMessageBody("cipher-consumed")
	require.Equal(t, 1, svc.RecordOpenAIAgentOwners(agentOwnerContext(), &groupID, 9, agentOwnerAccount(3, "ws"), body))
	require.Equal(t, int64(3), svc.PlanOpenAIAgentOwnerRouting(context.Background(), &groupID, 9, body).OwnerID)

	siwc := agentOwnerAccount(4, "ws")
	siwc.Extra[OpenAISIWCEnabledKey] = true
	require.Zero(t, svc.RecordOpenAIAgentOwners(agentOwnerContext(), &groupID, 9, siwc, agentMessageBody("cipher-siwc")))
}

func TestOpenAIAgentOwnerRecordSkipsInvalidatedCipher(t *testing.T) {
	svc := newAgentOwnerService()
	groupID := int64(0)
	c := agentOwnerContext()
	body := agentMessageBody("cipher-stale")
	svc.markOpenAIWSInvalidEncryptedContentLineageForAccount(0, svc.GenerateSessionHash(c, body), 9, 3, []string{openAIEncryptedContentDigest("cipher-stale")}, false)
	require.Zero(t, svc.RecordOpenAIAgentOwners(c, &groupID, 9, agentOwnerAccount(3, "ws"), body))
}

func TestOpenAIAgentOwnerPlanMultipleOwners(t *testing.T) {
	groupID := int64(5)
	seed := func(svc *OpenAIGatewayService, cipher string, owner int64) {
		svc.storeOpenAIAgentOwner(context.Background(), &groupID, 9, openAIEncryptedContentDigest(cipher), owner, time.Hour)
	}

	svc := newAgentOwnerService(agentOwnerAccount(1, "ws-a"), agentOwnerAccount(2, "ws-b"))
	seed(svc, "c1", 1)
	seed(svc, "c2", 2)
	plan := svc.PlanOpenAIAgentOwnerRouting(context.Background(), &groupID, 9, agentMessageBody("c1", "c2", "unknown"))
	require.Equal(t, int64(2), plan.OwnerID)
	require.Equal(t, 2, plan.OwnerCount)
	require.Equal(t, []string{openAIEncryptedContentDigest("c1")}, plan.StripDigests)

	same := newAgentOwnerService(agentOwnerAccount(1, "ws-a"), agentOwnerAccount(2, "ws-a"))
	seed(same, "c1", 1)
	seed(same, "c2", 2)
	plan = same.PlanOpenAIAgentOwnerRouting(context.Background(), &groupID, 9, agentMessageBody("c2", "c1"))
	require.Equal(t, int64(1), plan.OwnerID)
	require.Empty(t, plan.StripDigests)

	got, count, err := svc.StripOpenAIAgentDigests(agentOwnerContext(), agentMessageBody("c1", "c2"), []string{openAIEncryptedContentDigest("c1")})
	require.NoError(t, err)
	require.Equal(t, 1, count)
	require.NotContains(t, string(got), `"c1"`)
	require.Contains(t, string(got), `"c2"`)
}

func TestOpenAIAgentOwnerTemporaryWait(t *testing.T) {
	soon := time.Now().Add(10 * time.Minute)
	far := time.Now().Add(5 * time.Hour)

	limited := agentOwnerAccount(1, "ws")
	limited.RateLimitResetAt = &soon
	overloaded := agentOwnerAccount(2, "ws")
	overloaded.OverloadUntil = &soon
	longLimit := agentOwnerAccount(3, "ws")
	longLimit.RateLimitResetAt = &far
	disabled := agentOwnerAccount(4, "ws")
	disabled.RateLimitResetAt = &soon
	disabled.Schedulable = false
	healthy := agentOwnerAccount(5, "ws")
	svc := newAgentOwnerService(limited, overloaded, longLimit, disabled, healthy)

	wait, ok := svc.OpenAIAgentOwnerTemporaryWait(context.Background(), 1)
	require.True(t, ok)
	require.Equal(t, http.StatusTooManyRequests, wait.StatusCode)
	require.Equal(t, "encrypted_agent_owner_rate_limited", wait.Code)
	require.WithinDuration(t, soon, wait.RetryAt, time.Second)

	wait, ok = svc.OpenAIAgentOwnerTemporaryWait(context.Background(), 2)
	require.True(t, ok)
	require.Equal(t, http.StatusServiceUnavailable, wait.StatusCode)

	for _, id := range []int64{3, 4, 5, 99} {
		_, ok = svc.OpenAIAgentOwnerTemporaryWait(context.Background(), id)
		require.False(t, ok, id)
	}
}

func TestOpenAIAgentOwnerExtendKeepsOnlyMatchingOwner(t *testing.T) {
	svc := newAgentOwnerService()
	groupID := int64(5)
	svc.storeOpenAIAgentOwner(context.Background(), &groupID, 9, openAIEncryptedContentDigest("c1"), 1, time.Millisecond)
	svc.storeOpenAIAgentOwner(context.Background(), &groupID, 9, openAIEncryptedContentDigest("c2"), 2, time.Millisecond)
	svc.ExtendOpenAIAgentOwners(context.Background(), &groupID, 9, agentMessageBody("c1", "c2"), 1, time.Now().Add(time.Minute))
	time.Sleep(5 * time.Millisecond)
	require.Equal(t, int64(1), svc.lookupOpenAIAgentOwner(context.Background(), &groupID, 9, openAIEncryptedContentDigest("c1")))
	require.Zero(t, svc.lookupOpenAIAgentOwner(context.Background(), &groupID, 9, openAIEncryptedContentDigest("c2")))
}

func TestOpenAIAgentOwnerSharedThroughGatewayCache(t *testing.T) {
	cache := &schedulerTestGatewayCache{}
	groupID := int64(5)
	writer := &OpenAIGatewayService{cfg: &config.Config{}, cache: cache}
	reader := &OpenAIGatewayService{cfg: &config.Config{}, cache: cache}
	require.Equal(t, 1, writer.RecordOpenAIAgentOwners(agentOwnerContext(), &groupID, 9, agentOwnerAccount(7, "ws"), agentMessageBody("shared")))
	require.Equal(t, int64(7), cache.sessionBindings[openAIAgentOwnerKey(9, openAIEncryptedContentDigest("shared"))])
	require.Equal(t, int64(7), reader.PlanOpenAIAgentOwnerRouting(context.Background(), &groupID, 9, agentMessageBody("shared")).OwnerID)
}

func TestOpenAIAgentOwnerTurnRecording(t *testing.T) {
	svc := newAgentOwnerService()
	groupID := int64(5)
	c := agentOwnerContext()
	c.Set(openAIWSIngressSessionHashContextKey, "ws-session")
	svc.markOpenAIWSInvalidEncryptedContentLineageForAccount(0, "ws-session", 9, 8, []string{openAIEncryptedContentDigest("stale")}, false)

	consumed := OpenAIAgentMessageDigests(agentMessageBody("live", "stale"))
	produced := []string{openAIEncryptedContentDigest("produced")}
	require.Equal(t, 2, svc.RecordOpenAIAgentOwnerTurn(c, &groupID, 9, agentOwnerAccount(8, "ws"), consumed, produced))
	for cipher, want := range map[string]int64{"live": 8, "produced": 8, "stale": 0} {
		require.Equal(t, want, svc.lookupOpenAIAgentOwner(context.Background(), &groupID, 9, openAIEncryptedContentDigest(cipher)), cipher)
	}
}

func TestUpstreamObserverCollectsAgentOutputDigests(t *testing.T) {
	observer := &upstreamResponseModelObserver{}
	observer.ObserveOpenAI([]byte(`{"type":"response.output_item.done","item":{"type":"function_call","name":"send_message","arguments":"{\"message\":\"x\"}"}}`), "response.output_item.done")
	observer.ObserveOpenAI([]byte(`{"type":"response.output_text.delta","delta":"hi"}`), "response.output_text.delta")
	require.Equal(t, []string{openAIEncryptedContentDigest("x")}, observer.AgentOutputDigests())
	require.Nil(t, (&upstreamResponseModelObserver{}).AgentOutputDigests())
}
