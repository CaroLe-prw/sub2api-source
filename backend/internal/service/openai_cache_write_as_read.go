package service

func cacheWriteAsReadEnabled(account *Account, group *Group) bool {
	return account != nil && account.IsOpenAIApiKey() && group != nil && group.CacheWriteAsRead
}

func (usage OpenAIUsage) cacheWriteAsRead() OpenAIUsage {
	usage.CacheReadInputTokens += usage.billingUsageTokens().CacheCreationTokens
	usage.CacheCreationInputTokens = 0
	usage.CacheCreation5mTokens = 0
	usage.CacheCreation1hTokens = 0
	usage.CacheCreation30mInputTokens = 0
	usage.CacheCreation12hInputTokens = 0
	return usage
}

func withCacheWriteAsRead(result *OpenAIForwardResult) *OpenAIForwardResult {
	folded := *result
	folded.Usage = result.Usage.cacheWriteAsRead()
	if len(result.TurnUsages) > 0 {
		folded.TurnUsages = make([]OpenAIUsage, len(result.TurnUsages))
		for i, usage := range result.TurnUsages {
			folded.TurnUsages[i] = usage.cacheWriteAsRead()
		}
	}
	return &folded
}
