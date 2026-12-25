package service

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
)

const (
	siwcCompactionMaxEffort        = "medium"
	siwcCompactionTimingContextKey = "siwc_compaction_timing"
)

func capSIWCCompactionEffort(body []byte, model string) ([]byte, error) {
	effort := extractOpenAIReasoningEffortFromBody(body, model)
	if effort == nil {
		return body, nil
	}
	rank, known := reasoningEffortRank(*effort)
	limit, _ := reasoningEffortRank(siwcCompactionMaxEffort)
	if !known || rank <= limit {
		return body, nil
	}
	capped, err := sjson.SetBytes(body, "reasoning.effort", siwcCompactionMaxEffort)
	if err != nil {
		return nil, fmt.Errorf("cap SIWC compaction reasoning effort: %w", err)
	}
	for i, item := range gjson.GetBytes(body, "input").Array() {
		if item.Get("type").String() != responsesConfigurationUpdate || item.Get("reasoning.effort").String() == "" {
			continue
		}
		capped, err = sjson.SetBytes(capped, fmt.Sprintf("input.%d.reasoning.effort", i), siwcCompactionMaxEffort)
		if err != nil {
			return nil, fmt.Errorf("cap SIWC compaction reasoning effort: %w", err)
		}
	}
	return capped, nil
}

func shouldTimeSIWCCompaction(c *gin.Context) bool {
	return isSIWCCompactionTrigger(c) || (c != nil && c.GetBool(siwcCompactionTimingContextKey))
}

type siwcCompactionTiming struct {
	compactionMs    int64
	terminalMs      int64
	terminalType    string
	outputTokens    int64
	reasoningTokens int64
}

func (t siwcCompactionTiming) fields(accountID int64, effort string) []zap.Field {
	trailing := int64(-1)
	if t.compactionMs >= 0 && t.terminalMs >= 0 {
		trailing = t.terminalMs - t.compactionMs
	}
	return []zap.Field{
		zap.String("component", "service.openai_gateway"),
		zap.Int64("account_id", accountID),
		zap.String("reasoning_effort", effort),
		zap.Int64("compaction_item_ms", t.compactionMs),
		zap.Int64("terminal_ms", t.terminalMs),
		zap.Int64("trailing_ms", trailing),
		zap.String("terminal_type", t.terminalType),
		zap.Int64("output_tokens", t.outputTokens),
		zap.Int64("reasoning_tokens", t.reasoningTokens),
	}
}

type siwcCompactionTimingBody struct {
	io.ReadCloser
	mu       sync.Mutex
	start    time.Time
	line     []byte
	timing   siwcCompactionTiming
	reported bool
	report   func(siwcCompactionTiming)
}

func newSIWCCompactionTimingBody(source io.ReadCloser, start time.Time, report func(siwcCompactionTiming)) io.ReadCloser {
	return &siwcCompactionTimingBody{ReadCloser: source, start: start, report: report,
		timing: siwcCompactionTiming{compactionMs: -1, terminalMs: -1}}
}

func (b *siwcCompactionTimingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.reported {
		b.observe(p[:n])
		if err != nil {
			b.observeLine()
			b.finish()
		}
	}
	return n, err
}

func (b *siwcCompactionTimingBody) Close() error {
	err := b.ReadCloser.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.finish()
	return err
}

func (b *siwcCompactionTimingBody) observe(chunk []byte) {
	for len(chunk) > 0 && !b.reported {
		end := bytes.IndexByte(chunk, '\n')
		if end < 0 {
			b.line = append(b.line, chunk...)
			return
		}
		b.line = append(b.line, chunk[:end]...)
		b.observeLine()
		chunk = chunk[end+1:]
	}
}

func (b *siwcCompactionTimingBody) observeLine() {
	line := b.line
	b.line = b.line[:0]
	if !bytes.HasPrefix(line, []byte("data:")) {
		return
	}
	data := bytes.TrimSpace(line[len("data:"):])
	switch eventType := gjson.GetBytes(data, "type").String(); eventType {
	case "response.output_item.done":
		if b.timing.compactionMs < 0 && gjson.GetBytes(data, "item.type").String() == "compaction" {
			b.timing.compactionMs = time.Since(b.start).Milliseconds()
		}
	case "response.completed", "response.incomplete", "response.failed":
		b.timing.terminalMs = time.Since(b.start).Milliseconds()
		b.timing.terminalType = strings.TrimPrefix(eventType, "response.")
		usage := gjson.GetBytes(data, "response.usage")
		b.timing.outputTokens = usage.Get("output_tokens").Int()
		b.timing.reasoningTokens = usage.Get("output_tokens_details.reasoning_tokens").Int()
		b.finish()
	}
}

func (b *siwcCompactionTimingBody) finish() {
	if b.reported {
		return
	}
	b.reported = true
	b.line = nil
	b.report(b.timing)
}
