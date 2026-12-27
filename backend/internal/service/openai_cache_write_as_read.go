package service

func cacheWriteAsInputEnabled(account *Account, group *Group) bool {
	return account != nil && account.IsOpenAIApiKey() && group != nil && group.CacheWriteAsRead
}

func (usage OpenAIUsage) cacheWriteAsInput() OpenAIUsage {
	usage.CacheCreationInputTokens = 0
	usage.CacheCreation5mTokens = 0
	usage.CacheCreation1hTokens = 0
	usage.CacheCreation30mInputTokens = 0
	usage.CacheCreation12hInputTokens = 0
	return usage
}

func withCacheWriteAsInput(result *OpenAIForwardResult) *OpenAIForwardResult {
	folded := *result
	folded.Usage = result.Usage.cacheWriteAsInput()
	if len(result.TurnUsages) > 0 {
		folded.TurnUsages = make([]OpenAIUsage, len(result.TurnUsages))
		for i, usage := range result.TurnUsages {
			folded.TurnUsages[i] = usage.cacheWriteAsInput()
		}
	}
	return &folded
}
