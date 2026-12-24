package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCacheWriteAsReadEnabledRequiresGroupToggleAndOpenAIAPIKey(t *testing.T) {
	on := &Group{CacheWriteAsRead: true}
	apiKeyAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	require.True(t, cacheWriteAsReadEnabled(apiKeyAccount, on))
	require.False(t, cacheWriteAsReadEnabled(apiKeyAccount, &Group{}))
	require.False(t, cacheWriteAsReadEnabled(apiKeyAccount, nil))
	require.False(t, cacheWriteAsReadEnabled(nil, on))
	require.False(t, cacheWriteAsReadEnabled(&Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}, on))
	require.False(t, cacheWriteAsReadEnabled(&Account{Platform: PlatformGrok, Type: AccountTypeAPIKey}, on))
}

func TestOpenAIGatewayServiceRecordUsage_CacheWriteAsRead(t *testing.T) {
	usage := OpenAIUsage{
		InputTokens: 1000, OutputTokens: 50, CacheReadInputTokens: 100,
		CacheCreationInputTokens: 200, CacheCreation30mInputTokens: 150, CacheCreation12hInputTokens: 50,
	}
	ttlOnly := OpenAIUsage{
		InputTokens: 1000, OutputTokens: 50, CacheReadInputTokens: 100,
		CacheCreation5mTokens: 120, CacheCreation1hTokens: 80,
	}
	total := OpenAIUsage{
		InputTokens: 2000, OutputTokens: 100, CacheReadInputTokens: 200,
		CacheCreationInputTokens: 400, CacheCreation30mInputTokens: 300, CacheCreation12hInputTokens: 100,
	}
	tests := []struct {
		name    string
		enabled bool
		usage   OpenAIUsage
		turns   []OpenAIUsage
		input   int
		write   int
		read    int
		cost    float64
	}{
		{name: "disabled", usage: usage, input: 700, write: 200, read: 100, cost: 150*6.25e-6 + 50*12.5e-6},
		{name: "single turn", enabled: true, usage: usage, input: 700, read: 300},
		{name: "ttl details only", enabled: true, usage: ttlOnly, input: 700, read: 300},
		{name: "multi turn", enabled: true, usage: total, turns: []OpenAIUsage{usage, usage}, input: 1400, read: 600},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			svc.billingService = NewBillingService(svc.cfg, &PricingService{pricingData: map[string]*LiteLLMModelPricing{
				"gpt-5.6-sol": {InputCostPerToken: 5e-6, OutputCostPerToken: 30e-6, CacheReadInputTokenCost: 0.5e-6},
			}})
			apiKey := openAIRecordUsageAPIKeyWithGroup(svc, 1057, false)
			apiKey.Group.CacheWriteAsRead = test.enabled
			result := &OpenAIForwardResult{
				RequestID: "resp_cache_write_as_read", Usage: test.usage, TurnUsages: test.turns,
				Model: "gpt-5.6-sol", Duration: time.Second,
			}

			require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: result, APIKey: apiKey, User: &User{ID: 2057},
				Account: &Account{ID: 3057, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
			}))

			log := usageRepo.lastLog
			require.NotNil(t, log)
			require.Equal(t, test.input, log.InputTokens)
			require.Equal(t, test.write, log.CacheCreationTokens)
			require.Equal(t, test.read, log.CacheReadTokens)
			require.InDelta(t, float64(test.input)*5e-6, log.InputCost, 1e-12)
			require.InDelta(t, test.cost, log.CacheCreationCost, 1e-12)
			require.InDelta(t, float64(test.read)*0.5e-6, log.CacheReadCost, 1e-12)
			if test.enabled {
				require.Zero(t, log.CacheCreation5mTokens+log.CacheCreation1hTokens+log.CacheCreation30mTokens+log.CacheCreation12hTokens)
			}
			require.Equal(t, test.usage, result.Usage)
		})
	}
}

func TestAPIKeyAuthSnapshotGroupCacheWriteAsReadRoundtrip(t *testing.T) {
	groupID := int64(53)
	apiKey := &APIKey{
		ID: 85, UserID: 41, GroupID: &groupID, Key: "sk-cache-write-as-read", Status: StatusActive,
		User: &User{ID: 41, Status: StatusActive},
		Group: &Group{
			ID: groupID, Name: "cache-write-as-read", Platform: PlatformOpenAI, Status: StatusActive,
			Hydrated: true, CacheWriteAsRead: true,
		},
	}
	svc := &APIKeyService{}
	payload, err := json.Marshal(&APIKeyAuthCacheEntry{Snapshot: svc.snapshotFromAPIKey(context.Background(), apiKey)})
	require.NoError(t, err)
	var cached APIKeyAuthCacheEntry
	require.NoError(t, json.Unmarshal(payload, &cached))
	materialized, used, err := svc.applyAuthCacheEntry(apiKey.Key, &cached)
	require.NoError(t, err)
	require.True(t, used)
	require.True(t, materialized.Group.CacheWriteAsRead)
}
