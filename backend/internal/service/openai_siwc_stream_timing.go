package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

type siwcStreamTiming struct {
	headerMs    int64
	firstByteMs int64
	maxGapMs    int64
	totalMs     int64
	bytes       int64
}

type siwcStreamTimingBody struct {
	io.ReadCloser
	mu       sync.Mutex
	start    time.Time
	last     time.Time
	timing   siwcStreamTiming
	reported bool
	report   func(siwcStreamTiming)
}

func newSIWCStreamTimingBody(source io.ReadCloser, start, headerAt time.Time, report func(siwcStreamTiming)) *siwcStreamTimingBody {
	return &siwcStreamTimingBody{
		ReadCloser: source,
		start:      start,
		last:       headerAt,
		timing:     siwcStreamTiming{headerMs: headerAt.Sub(start).Milliseconds(), firstByteMs: -1},
		report:     report,
	}
}

func (b *siwcStreamTimingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reported {
		return n, err
	}
	if n > 0 {
		now := time.Now()
		if b.timing.firstByteMs < 0 {
			b.timing.firstByteMs = now.Sub(b.start).Milliseconds()
		}
		if gap := now.Sub(b.last).Milliseconds(); gap > b.timing.maxGapMs {
			b.timing.maxGapMs = gap
		}
		b.timing.bytes += int64(n)
		b.last = now
	}
	if err != nil {
		b.finish()
	}
	return n, err
}

func (b *siwcStreamTimingBody) Close() error {
	err := b.ReadCloser.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.finish()
	return err
}

func (b *siwcStreamTimingBody) finish() {
	if b.reported {
		return
	}
	b.reported = true
	b.timing.totalMs = time.Since(b.start).Milliseconds()
	b.report(b.timing)
}

func observeSIWCStreamTiming(ctx context.Context, resp *http.Response, account *Account, proxied bool, start time.Time) {
	if resp == nil || resp.Body == nil || resp.StatusCode != http.StatusOK {
		return
	}
	accountID := account.ID
	proto := resp.Proto
	compressed := resp.Uncompressed || strings.TrimSpace(resp.Header.Get("Content-Encoding")) != ""
	contentEncoding := resp.Header.Get("Content-Encoding")
	requestID := resp.Header.Get("x-request-id")
	resp.Body = newSIWCStreamTimingBody(resp.Body, start, time.Now(), func(timing siwcStreamTiming) {
		logger.FromContext(ctx).Info("openai_siwc.stream_timing",
			zap.String("component", "service.openai_gateway"),
			zap.Int64("account_id", accountID),
			zap.String("upstream_request_id", requestID),
			zap.String("proto", proto),
			zap.Bool("proxied", proxied),
			zap.Bool("upstream_compressed", compressed),
			zap.String("undecoded_content_encoding", contentEncoding),
			zap.Int64("header_ms", timing.headerMs),
			zap.Int64("first_byte_ms", timing.firstByteMs),
			zap.Int64("max_gap_ms", timing.maxGapMs),
			zap.Int64("total_ms", timing.totalMs),
			zap.Int64("bytes", timing.bytes),
		)
	})
}
