//go:build unit

package service

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type siwcCloseTracker struct {
	io.Reader
	closed bool
}

func (c *siwcCloseTracker) Close() error {
	c.closed = true
	return nil
}

func TestLogSIWCUpstreamUnauthorizedKeepsBodyReadable(t *testing.T) {
	body := `{"error":{"code":"token_invalidated","type":"invalid_request_error"}}` + strings.Repeat(" ", 20000)
	tracker := &siwcCloseTracker{Reader: strings.NewReader(body)}
	resp := &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Body: tracker}
	logSIWCUpstreamUnauthorized(&Account{ID: 1}, resp)
	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, body, string(got))
	require.NoError(t, resp.Body.Close())
	require.True(t, tracker.closed)
}

func TestSIWCRefreshFailureKeepsUpstreamCode(t *testing.T) {
	err := NewSIWCRefreshFailure(http.StatusUnauthorized, []byte(`{"error":"refresh_token_reused"}`), "")
	var failure *SIWCRefreshFailure
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "requires_relogin", failure.Code)
	require.Equal(t, "refresh_token_reused", failure.UpstreamCode)
	require.True(t, failure.Permanent)
}
