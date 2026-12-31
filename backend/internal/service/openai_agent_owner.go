package service

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	openAIAgentOwnerTTL        = 24 * time.Hour
	openAIAgentOwnerMaxWait    = time.Hour
	openAIAgentOwnerKeyPrefix  = "openai_agent_owner:"
	openAIAgentOwnerMemoryCap  = 50000
	openAIAgentOwnerMaxDigests = 256
)

var openAIAgentCollaborationCallNames = map[string]struct{}{
	"spawn_agent":   {},
	"send_message":  {},
	"followup_task": {},
}

type openAIAgentOwnerEntry struct {
	accountID int64
	expiresAt time.Time
}

type openAIAgentOwnerMemory struct {
	mu      sync.Mutex
	entries map[string]openAIAgentOwnerEntry
}

func (m *openAIAgentOwnerMemory) get(key string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.entries[key]
	if !ok {
		return 0
	}
	if time.Now().After(entry.expiresAt) {
		delete(m.entries, key)
		return 0
	}
	return entry.accountID
}

func (m *openAIAgentOwnerMemory) set(key string, accountID int64, ttl time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries == nil {
		m.entries = make(map[string]openAIAgentOwnerEntry)
	}
	now := time.Now()
	if len(m.entries) >= openAIAgentOwnerMemoryCap {
		for k, entry := range m.entries {
			if now.After(entry.expiresAt) {
				delete(m.entries, k)
			}
		}
		if len(m.entries) >= openAIAgentOwnerMemoryCap {
			return
		}
	}
	m.entries[key] = openAIAgentOwnerEntry{accountID: accountID, expiresAt: now.Add(ttl)}
}

type OpenAIAgentOwnerPlan struct {
	OwnerID      int64
	OwnerCount   int
	StripDigests []string
}

type OpenAIAgentOwnerWait struct {
	RetryAt    time.Time
	StatusCode int
	Code       string
}

func (w OpenAIAgentOwnerWait) RetryAfterSeconds() string {
	seconds := int(time.Until(w.RetryAt).Seconds()) + 1
	if seconds < 1 {
		seconds = 1
	}
	return strconv.Itoa(seconds)
}

func openAIAgentOwnerKey(apiKeyID int64, digest string) string {
	return openAIAgentOwnerKeyPrefix + strconv.FormatInt(apiKeyID, 10) + ":" + digest
}

func (s *OpenAIGatewayService) lookupOpenAIAgentOwner(ctx context.Context, groupID *int64, apiKeyID int64, digest string) int64 {
	key := openAIAgentOwnerKey(apiKeyID, digest)
	if s.cache != nil {
		id, err := s.cache.GetSessionAccountID(ctx, derefGroupID(groupID), key)
		if err == nil && id > 0 {
			return id
		}
		if err != nil && !errors.Is(err, ErrStickySessionNotFound) {
			return s.openAIAgentOwners.get(strconv.FormatInt(derefGroupID(groupID), 10) + ":" + key)
		}
		return 0
	}
	return s.openAIAgentOwners.get(strconv.FormatInt(derefGroupID(groupID), 10) + ":" + key)
}

func (s *OpenAIGatewayService) storeOpenAIAgentOwner(ctx context.Context, groupID *int64, apiKeyID int64, digest string, accountID int64, ttl time.Duration) {
	key := openAIAgentOwnerKey(apiKeyID, digest)
	s.openAIAgentOwners.set(strconv.FormatInt(derefGroupID(groupID), 10)+":"+key, accountID, ttl)
	if s.cache != nil {
		_ = s.cache.SetSessionAccountID(ctx, derefGroupID(groupID), key, accountID, ttl)
	}
}

func (s *OpenAIGatewayService) PlanOpenAIAgentOwnerRouting(ctx context.Context, groupID *int64, apiKeyID int64, body []byte) OpenAIAgentOwnerPlan {
	var plan OpenAIAgentOwnerPlan
	if s == nil || !HasEncryptedAgentMessage(body) {
		return plan
	}
	digests := collectOpenAIEncryptedAgentMessageDigestsRaw(body)
	if len(digests) > openAIAgentOwnerMaxDigests {
		digests = digests[len(digests)-openAIAgentOwnerMaxDigests:]
	}
	owners := make(map[string]int64, len(digests))
	distinct := make(map[int64]struct{})
	for _, digest := range digests {
		if _, seen := owners[digest]; seen {
			continue
		}
		owner := s.lookupOpenAIAgentOwner(ctx, groupID, apiKeyID, digest)
		owners[digest] = owner
		if owner > 0 {
			distinct[owner] = struct{}{}
		}
	}
	for i := len(digests) - 1; i >= 0; i-- {
		if owner := owners[digests[i]]; owner > 0 {
			plan.OwnerID = owner
			break
		}
	}
	plan.OwnerCount = len(distinct)
	if plan.OwnerCount <= 1 {
		return plan
	}
	if s.openAIAgentOwnersShareWorkspace(ctx, plan.OwnerID, distinct) {
		return plan
	}
	for digest, owner := range owners {
		if owner > 0 && owner != plan.OwnerID {
			plan.StripDigests = append(plan.StripDigests, digest)
		}
	}
	return plan
}

func (s *OpenAIGatewayService) openAIAgentOwnersShareWorkspace(ctx context.Context, target int64, owners map[int64]struct{}) bool {
	if s.accountRepo == nil {
		return false
	}
	workspace := func(id int64) string {
		account, err := s.accountRepo.GetByID(ctx, id)
		if err != nil || account == nil {
			return ""
		}
		return strings.TrimSpace(account.GetChatGPTAccountID())
	}
	want := workspace(target)
	if want == "" {
		return false
	}
	for id := range owners {
		if id != target && workspace(id) != want {
			return false
		}
	}
	return true
}

func (s *OpenAIGatewayService) StripOpenAIAgentDigests(c *gin.Context, body []byte, digests []string) ([]byte, int, error) {
	return s.degradeOpenAIEncryptedPayloadDigests(c, body, 0, digests)
}

func (s *OpenAIGatewayService) OpenAIAgentOwnerTemporaryWait(ctx context.Context, ownerID int64) (OpenAIAgentOwnerWait, bool) {
	if s == nil || s.accountRepo == nil || ownerID <= 0 {
		return OpenAIAgentOwnerWait{}, false
	}
	account, err := s.accountRepo.GetByID(ctx, ownerID)
	if err != nil || account == nil || !account.IsActive() || !account.Schedulable || account.IsSIWCEnabled() {
		return OpenAIAgentOwnerWait{}, false
	}
	now := time.Now()
	wait := OpenAIAgentOwnerWait{StatusCode: http.StatusServiceUnavailable, Code: "encrypted_agent_owner_overloaded"}
	for _, until := range []*time.Time{account.RateLimitResetAt, account.OverloadUntil, account.TempUnschedulableUntil} {
		if until != nil && until.After(now) && until.After(wait.RetryAt) {
			wait.RetryAt = *until
		}
	}
	if account.RateLimitResetAt != nil && account.RateLimitResetAt.After(now) {
		wait.StatusCode = http.StatusTooManyRequests
		wait.Code = "encrypted_agent_owner_rate_limited"
	}
	if wait.RetryAt.IsZero() || wait.RetryAt.After(now.Add(openAIAgentOwnerMaxWait)) {
		return OpenAIAgentOwnerWait{}, false
	}
	return wait, true
}

func (s *OpenAIGatewayService) ExtendOpenAIAgentOwners(ctx context.Context, groupID *int64, apiKeyID int64, body []byte, ownerID int64, until time.Time) {
	if s == nil || ownerID <= 0 {
		return
	}
	ttl := time.Until(until) + openAIAgentOwnerTTL
	for _, digest := range collectOpenAIEncryptedAgentMessageDigestsRaw(body) {
		if s.lookupOpenAIAgentOwner(ctx, groupID, apiKeyID, digest) == ownerID {
			s.storeOpenAIAgentOwner(ctx, groupID, apiKeyID, digest, ownerID, ttl)
		}
	}
}

func (s *OpenAIGatewayService) RecordOpenAIAgentOwners(c *gin.Context, groupID *int64, apiKeyID int64, account *Account, body []byte) int {
	return s.recordOpenAIAgentOwnerDigests(c, groupID, apiKeyID, account, observedOpenAIAgentOutputDigests(c), collectOpenAIEncryptedAgentMessageDigestsRaw(body), body)
}

func (s *OpenAIGatewayService) RecordOpenAIAgentOwnerTurn(c *gin.Context, groupID *int64, apiKeyID int64, account *Account, consumed, produced []string) int {
	return s.recordOpenAIAgentOwnerDigests(c, groupID, apiKeyID, account, produced, consumed, nil)
}

func OpenAIAgentMessageDigests(payload []byte) []string {
	return collectOpenAIEncryptedAgentMessageDigestsRaw(payload)
}

func (s *OpenAIGatewayService) recordOpenAIAgentOwnerDigests(c *gin.Context, groupID *int64, apiKeyID int64, account *Account, produced, consumed []string, sessionBody []byte) int {
	if s == nil || c == nil || c.Request == nil || account == nil || account.Platform != PlatformOpenAI || account.IsSIWCEnabled() {
		return 0
	}
	ctx := c.Request.Context()
	digests := append([]string(nil), produced...)
	if len(consumed) > 0 {
		invalid := s.invalidEncryptedContentDigestsForAccount(getOpenAIGroupIDFromContext(c), s.openAIWSLineageSessionHashFromContext(c, sessionBody), apiKeyID, account.ID)
		for _, digest := range consumed {
			if _, stale := invalid[digest]; !stale {
				digests = append(digests, digest)
			}
		}
	}
	if len(digests) > openAIAgentOwnerMaxDigests {
		digests = digests[len(digests)-openAIAgentOwnerMaxDigests:]
	}
	seen := make(map[string]struct{}, len(digests))
	for _, digest := range digests {
		if _, dup := seen[digest]; dup {
			continue
		}
		seen[digest] = struct{}{}
		s.storeOpenAIAgentOwner(ctx, groupID, apiKeyID, digest, account.ID, openAIAgentOwnerTTL)
	}
	return len(seen)
}

func collectOpenAIAgentOutputDigests(payload []byte) []string {
	if len(payload) == 0 || !bytes.Contains(payload, []byte("function_call")) {
		return nil
	}
	if !bytes.Contains(payload, []byte("spawn_agent")) && !bytes.Contains(payload, []byte("send_message")) &&
		!bytes.Contains(payload, []byte("followup_task")) {
		return nil
	}
	root := gjson.ParseBytes(payload)
	var digests []string
	visit := func(item gjson.Result) {
		if item.Get("type").String() != "function_call" {
			return
		}
		if _, ok := openAIAgentCollaborationCallNames[item.Get("name").String()]; !ok {
			return
		}
		if marker := item.Get("encrypted_function_args"); marker.IsArray() && len(marker.Array()) == 0 {
			return
		}
		message := gjson.Get(item.Get("arguments").String(), "message")
		if message.Type != gjson.String || strings.TrimSpace(message.String()) == "" {
			return
		}
		digests = append(digests, openAIEncryptedContentDigest(message.String()))
	}
	visitOutput := func(output gjson.Result) {
		output.ForEach(func(_, item gjson.Result) bool {
			visit(item)
			return true
		})
	}
	visit(root.Get("item"))
	visitOutput(root.Get("response.output"))
	visitOutput(root.Get("output"))
	return digests
}
