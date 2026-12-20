package service

import (
	"context"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const DefaultChannelPriceCurrency = "USD"

// NormalizeChannelPriceCurrency normalizes price metadata only. It never changes
// price amounts or converts currencies. Legacy channels without a code use USD.
func NormalizeChannelPriceCurrency(currency string) (string, error) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency == "" {
		return DefaultChannelPriceCurrency, nil
	}
	if currency == "RMB" {
		currency = "CNY"
	}
	switch currency {
	case "USD", "CNY", "EUR", "GBP", "JPY", "HKD", "SGD", "AUD", "CAD", "CHF", "KRW":
		return currency, nil
	default:
		return "", infraerrors.BadRequest("INVALID_CHANNEL_PRICE_CURRENCY", "unsupported channel price currency")
	}
}

func (c *Channel) EffectivePriceCurrency() string {
	if c == nil || c.PriceCurrency == "" {
		return DefaultChannelPriceCurrency
	}
	return c.PriceCurrency
}

// UsagePriceCurrency resolves the current channel quote for the admin breakdown.
// Logs do not snapshot currency. Keep global fallback prices in USD and never
// use a replacement channel after a group has been reassigned.
func (s *ChannelService) UsagePriceCurrency(ctx context.Context, log *UsageLog) string {
	if s == nil || log == nil || log.ChannelID == nil || log.GroupID == nil {
		return DefaultChannelPriceCurrency
	}
	cache, err := s.loadCache(ctx)
	if err != nil || cache == nil {
		return DefaultChannelPriceCurrency
	}
	gid := *log.GroupID
	ch := cache.channelByGroupID[gid]
	if ch == nil || ch.ID != *log.ChannelID || ch.EffectivePriceCurrency() == DefaultChannelPriceCurrency {
		return DefaultChannelPriceCurrency
	}
	for _, model := range usageBillingModelCandidates(log.Model, log.RequestedModel,
		optionalStringValue(log.UpstreamModel), optionalStringValue(log.UpstreamResponseModel)) {
		pricing := lookupPricingAcrossPlatforms(cache, gid, cache.groupPlatform[gid], model)
		if !pricingNeedsFallback(pricing) {
			return ch.EffectivePriceCurrency()
		}
	}
	return DefaultChannelPriceCurrency
}
