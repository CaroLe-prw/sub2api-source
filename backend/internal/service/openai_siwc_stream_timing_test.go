package service

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSIWCRequestHeadersDisableCompression(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "https://api.openai.com/v1/responses", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer token")
	req.Header.Set("Accept-Encoding", "gzip, br")
	applySIWCRequestHeaders(req)
	require.Equal(t, []string{"identity"}, req.Header.Values("Accept-Encoding"))
	require.Equal(t, "Bearer token", req.Header.Get("Authorization"))
}

func TestSIWCStreamTimingForwardsIncrementallyAndReportsOnce(t *testing.T) {
	reader, writer := io.Pipe()
	var reports []siwcStreamTiming
	start := time.Now()
	body := newSIWCStreamTimingBody(reader, start, start, func(timing siwcStreamTiming) {
		reports = append(reports, timing)
	})
	release := make(chan struct{})
	go func() {
		_, _ = io.WriteString(writer, "data: one\n")
		<-release
		time.Sleep(60 * time.Millisecond)
		_, _ = io.WriteString(writer, "data: two\n")
		_ = writer.Close()
	}()
	lines := bufio.NewReader(body)
	first, err := lines.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "data: one\n", first)
	require.Empty(t, reports)
	close(release)
	rest, err := io.ReadAll(lines)
	require.NoError(t, err)
	require.Equal(t, "data: two\n", string(rest))
	require.NoError(t, body.Close())
	require.Len(t, reports, 1)
	require.Equal(t, int64(20), reports[0].bytes)
	require.GreaterOrEqual(t, reports[0].firstByteMs, int64(0))
	require.GreaterOrEqual(t, reports[0].maxGapMs, int64(50))
	require.GreaterOrEqual(t, reports[0].totalMs, reports[0].maxGapMs)
}

func TestSIWCStreamTimingReportsCloseBeforeFirstByte(t *testing.T) {
	reader, _ := io.Pipe()
	var reports []siwcStreamTiming
	body := newSIWCStreamTimingBody(reader, time.Now(), time.Now(), func(timing siwcStreamTiming) {
		reports = append(reports, timing)
	})
	require.NoError(t, body.Close())
	require.NoError(t, body.Close())
	require.Len(t, reports, 1)
	require.Equal(t, int64(-1), reports[0].firstByteMs)
}

func TestSIWCStreamTimingSkipsErrorResponses(t *testing.T) {
	resp := &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody, Header: http.Header{}}
	observeSIWCStreamTiming(context.Background(), resp, &Account{ID: 1}, false, time.Now())
	require.Equal(t, http.NoBody, resp.Body)
}
