package service

import (
	"context"
	"fmt"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	AccountProxyModeSIWCAuto  = "siwc_auto"
	siwcAutoProxyAccountLimit = 5
)

func validateSIWCAutoProxyInput(input *CreateAccountInput) error {
	if input.Platform != PlatformOpenAI || input.Type != AccountTypeOAuth {
		return infraerrors.BadRequest("PROXY_SELECTION_INVALID", "siwc_auto 仅适用于 OpenAI OAuth 账号")
	}
	if input.ProxyID != nil && *input.ProxyID != 0 {
		return infraerrors.BadRequest("PROXY_SELECTION_CONFLICT", "自动选择不能同时指定代理")
	}
	return nil
}

func (s *adminServiceImpl) selectSIWCAccountProxy(ctx context.Context) (*int64, error) {
	repo, ok := s.proxyRepo.(interface {
		SelectSIWCAccountProxy(context.Context) (int64, int64, error)
	})
	if !ok {
		return nil, fmt.Errorf("自动代理选择服务不可用")
	}
	id, bound, err := repo.SelectSIWCAccountProxy(ctx)
	if err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, infraerrors.BadRequest("PROXY_POOL_EMPTY", "没有启用且未过期的代理")
	}
	if bound >= siwcAutoProxyAccountLimit {
		return nil, infraerrors.BadRequest("PROXY_POOL_FULL", fmt.Sprintf("所有可用代理都已绑定 %d 个账号，请先添加代理", siwcAutoProxyAccountLimit))
	}
	return &id, nil
}
