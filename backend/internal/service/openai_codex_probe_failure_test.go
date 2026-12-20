package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAICodexProbeErrorCode(t *testing.T) {
	cases := map[string]string{
		`{"error":{"code":"token_revoked","message":"Encountered invalidated oauth token"}}`: "token_revoked",
		`{"detail":{"code":"deactivated_workspace"}}`:                                        "deactivated_workspace",
		`{"error":{"type":"invalid_request_error","message":"bad"}}`:                         "invalid_request_error",
		`{"detail":"Unauthorized"}`:                                                          "Unauthorized",
		`{"detail":"You do not have access to this resource"}`:                               "",
		`not json`: "",
	}
	for body, want := range cases {
		require.Equal(t, want, openAICodexProbeErrorCode([]byte(body)), body)
	}
}

func TestOpenAICodexProbeFailureDetail(t *testing.T) {
	require.Equal(t, "HTTP 401 token_revoked", openAICodexProbeFailureDetail(&openAICodexProbeStatusError{StatusCode: 401, Code: "token_revoked"}))
	require.Equal(t, "HTTP 403", openAICodexProbeFailureDetail(&openAICodexProbeStatusError{StatusCode: 403}))
	require.Equal(t, "no quota headers", openAICodexProbeFailureDetail(errOpenAICodexProbeNoQuotaHeaders))
	require.Equal(t, "timeout", openAICodexProbeFailureDetail(context.DeadlineExceeded))
	require.Len(t, openAICodexProbeFailureDetail(errors.New(strings.Repeat("x", 300))), 120)
	require.Empty(t, openAICodexProbeFailureDetail(nil))
}

func TestExtractOpenAICodexProbeUpdatesLeavesErrorBodyUnread(t *testing.T) {
	body := `{"error":{"code":"token_revoked"}}`
	resp := &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
	updates, err := extractOpenAICodexProbeUpdates(resp)
	require.Nil(t, updates)
	var statusErr *openAICodexProbeStatusError
	require.ErrorAs(t, err, &statusErr)
	require.Equal(t, http.StatusUnauthorized, statusErr.StatusCode)
	remaining, readErr := io.ReadAll(resp.Body)
	require.NoError(t, readErr)
	require.Equal(t, body, string(remaining))

	_, err = extractOpenAICodexProbeUpdates(&http.Response{StatusCode: http.StatusOK, Header: http.Header{}})
	require.ErrorIs(t, err, errOpenAICodexProbeNoQuotaHeaders)
}
