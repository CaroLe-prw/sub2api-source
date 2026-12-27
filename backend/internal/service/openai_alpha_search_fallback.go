package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const alphaSearchUnsupportedTTL = time.Hour

type alphaSearchUnsupportedEntry struct {
	baseURL string
	until   time.Time
}

func canFallbackAlphaSearchToResponses(account *Account) bool {
	return account != nil && account.Platform == PlatformOpenAI && account.Type == AccountTypeAPIKey &&
		openai_compat.ShouldUseResponsesAPI(account.Extra)
}

func (s *OpenAIGatewayService) markAlphaSearchEndpointUnsupported(account *Account) {
	s.alphaSearchUnsupported.Store(account.ID, alphaSearchUnsupportedEntry{
		baseURL: account.GetOpenAIBaseURL(),
		until:   time.Now().Add(alphaSearchUnsupportedTTL),
	})
}

func (s *OpenAIGatewayService) shouldSkipAlphaSearchEndpoint(account *Account) bool {
	if !canFallbackAlphaSearchToResponses(account) {
		return false
	}
	value, ok := s.alphaSearchUnsupported.Load(account.ID)
	if !ok {
		return false
	}
	entry, ok := value.(alphaSearchUnsupportedEntry)
	if ok && entry.baseURL == account.GetOpenAIBaseURL() && time.Now().Before(entry.until) {
		return true
	}
	s.alphaSearchUnsupported.CompareAndDelete(account.ID, value)
	return false
}

func (s *OpenAIGatewayService) buildAPIKeyAlphaSearchResponsesRequest(ctx context.Context, c *gin.Context, account *Account, body []byte, token string) (*http.Request, error) {
	targetURL := openaiPlatformAPIURL
	if baseURL := account.GetOpenAIBaseURL(); baseURL != "" {
		validatedURL, err := s.validateUpstreamBaseURL(baseURL)
		if err != nil {
			return nil, err
		}
		targetURL = buildOpenAIResponsesURL(validatedURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI))
	authHeaders, err := s.buildOpenAIAuthenticationHeaders(ctx, account, token)
	if err != nil {
		return nil, fmt.Errorf("build openai authentication headers: %w", err)
	}
	for key, values := range authHeaders {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if userAgent := account.GetOpenAIUserAgent(); userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	} else if userAgent := openAIAlphaSearchInboundHeader(c, "User-Agent"); userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	account.ApplyHeaderOverrides(req.Context(), req.Header)
	req.Header.Del(responsesLiteHeaderKey)
	return req, nil
}

func alphaSearchResponsesFallbackRejection(account *Account, resp *http.Response, body []byte) error {
	if account.Type != AccountTypeAPIKey || resp.StatusCode < http.StatusBadRequest {
		return nil
	}
	message := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	if isOpenAIAlphaSearchRequestScoped400(message, body) {
		return nil
	}
	return &UpstreamFailoverError{
		StatusCode:      resp.StatusCode,
		ResponseBody:    body,
		ResponseHeaders: resp.Header,
		Reason:          OpenAIAlphaSearchRejectedReason,
	}
}

func alphaSearchResponsesPerformedSearch(upstreamBody, alphaBody []byte) bool {
	return bytes.Contains(upstreamBody, []byte("web_search_call")) || len(gjson.GetBytes(alphaBody, "results").Array()) > 0
}

func newAlphaSearchResponsesFallbackFailure(cause error) error {
	body, _ := json.Marshal(map[string]any{"error": map[string]any{
		"type":    "upstream_error",
		"message": "Web search failed: " + cause.Error(),
	}})
	return &UpstreamFailoverError{
		StatusCode:      http.StatusBadGateway,
		ResponseBody:    body,
		ResponseHeaders: http.Header{"Content-Type": []string{"application/json"}},
		Reason:          OpenAIAlphaSearchRejectedReason,
	}
}
