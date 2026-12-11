package airuntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"regexp"
	"strings"
	"time"

	"github.com/Autumn-27/artex/llmpool"
	"github.com/Autumn-27/norma/llm"
)

const chatModelRetries = 5

var errEmptyChatResponse = errors.New("模型返回空内容")
var chatHTTPStatus = regexp.MustCompile(`(?i)\bstatus\s+(\d{3})\b`)

// One retry owner per model turn, not per conversation or tool execution.
// Internal connection/empty/stream retries are disabled in this request's
// context, so five retries cannot multiply across the SDK and host wrappers.
type chatRetryProvider struct {
	llm.Provider
	wait func(context.Context, int) error
}

func (p *chatRetryProvider) RuntimeModelOptions() RuntimeModelOptions {
	return ModelOptions(p.Provider)
}
func (p *chatRetryProvider) ContextWindowTokens() int {
	if provider, ok := p.Provider.(interface{ ContextWindowTokens() int }); ok {
		return provider.ContextWindowTokens()
	}
	return 0 // Let the harness retain the explicit ChatRun context window.
}

func (p *chatRetryProvider) pause(ctx context.Context, attempt int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	executionProgress(ctx, fmt.Sprintf("模型请求失败，正在重试（%d/%d）", attempt+1, chatModelRetries))
	if p.wait != nil {
		return p.wait(ctx, attempt)
	}
	delay := min(500*time.Millisecond*time.Duration(1<<attempt), 4*time.Second)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func retryableChatError(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, llmpool.ErrExhausted) {
		return false
	}
	// A single API call timing out is recoverable while the conversation's
	// own deadline is still live. User/run cancellation is never retried.
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if !retryableStreamError(err) {
		return false
	}
	if status := chatHTTPStatus.FindStringSubmatch(err.Error()); len(status) == 2 {
		switch status[1] {
		case "408", "429", "500", "502", "503", "504":
			return true
		default:
			return false
		}
	}
	return true
}

func chatRetryError(err error, retries int) error {
	if retries == 0 {
		return err
	}
	return fmt.Errorf("模型请求失败（已重试 %d/%d 次）: %w", retries, chatModelRetries, err)
}

func emptyChatCompletion(message llm.Message, stop string) bool {
	if stop != "" && stop != "end_turn" {
		return false // Preserve max_tokens/refusal/tool semantics for the harness.
	}
	for _, block := range message.Content {
		if block.Type == llm.BlockToolUse || strings.TrimSpace(block.Text) != "" || strings.TrimSpace(block.Thinking) != "" {
			return false
		}
	}
	return true
}

func (p *chatRetryProvider) Complete(ctx context.Context, request llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	ctx = llm.WithSingleAttempt(ctx)
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		message, stop, usage, err := p.Provider.Complete(ctx, request)
		if err == nil && emptyChatCompletion(message, stop) {
			err = errEmptyChatResponse
		}
		if ctx.Err() != nil {
			return llm.Message{}, "", usage, ctx.Err()
		}
		if err == nil {
			return message, stop, usage, nil
		}
		if attempt >= chatModelRetries || !retryableChatError(ctx, err) {
			return llm.Message{}, "", usage, chatRetryError(err, attempt)
		}
		if err := p.pause(ctx, attempt); err != nil {
			return llm.Message{}, "", usage, err
		}
	}
}

func chatStreamContent(event llm.StreamEvent) bool {
	switch event.Type {
	case llm.SETextDelta, llm.SEThinkingDelta:
		return strings.TrimSpace(event.Text) != ""
	case llm.SEToolUseStart, llm.SEToolInputJSON:
		return true // Never replay a tool call, including incomplete arguments.
	}
	return false
}

func (p *chatRetryProvider) Stream(ctx context.Context, request llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		ctx = llm.WithSingleAttempt(ctx)
		fallbackUsed, fallbackNext := false, false
		for attempt := 0; ; attempt++ {
			if err := ctx.Err(); err != nil {
				yield(llm.StreamEvent{}, err)
				return
			}
			var sequence iter.Seq2[llm.StreamEvent, error]
			if fallbackNext {
				fallbackNext = false
				sequence = p.nonStreamingRecovery(ctx, request)
			} else {
				sequence = p.Provider.Stream(ctx, request)
			}
			committed := false
			var pending []llm.StreamEvent
			var failure error
			var stop string
			for event, err := range sequence {
				if err != nil {
					failure = err
					break
				}
				if event.StopReason != "" {
					stop = event.StopReason
				}
				// Hold metadata and empty deltas until real content arrives. Flush
				// a bounded buffer if necessary, after which replay is prohibited.
				if !committed && !chatStreamContent(event) && len(pending) < 256 {
					pending = append(pending, event)
					continue
				}
				if !committed {
					for _, buffered := range pending {
						if !yield(buffered, nil) {
							return
						}
					}
					pending = nil
					committed = true
				}
				if !yield(event, nil) {
					return
				}
			}
			if ctx.Err() != nil {
				yield(llm.StreamEvent{}, ctx.Err())
				return
			}
			if failure == nil && !committed && (stop == "" || stop == "end_turn") {
				failure = errEmptyChatResponse
			}
			if failure == nil {
				for _, event := range pending {
					if !yield(event, nil) {
						return
					}
				}
				return
			}
			if committed || attempt >= chatModelRetries || !retryableChatError(ctx, failure) {
				yield(llm.StreamEvent{}, chatRetryError(failure, attempt))
				return
			}
			// OpenAI-compatible gateways can drop streaming POSTs before headers.
			// Preserve the existing non-streaming recovery, counting it as one
			// of the five retries rather than granting it an extra allowance.
			if !fallbackUsed && ModelOptions(p.Provider).Format == llm.FormatOpenAI && (errors.Is(failure, io.EOF) || errors.Is(failure, io.ErrUnexpectedEOF)) {
				fallbackUsed, fallbackNext = true, true
			}
			if err := p.pause(ctx, attempt); err != nil {
				yield(llm.StreamEvent{}, err)
				return
			}
		}
	}
}

func (p *chatRetryProvider) nonStreamingRecovery(ctx context.Context, request llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		message, stop, usage, err := p.Provider.Complete(ctx, request)
		var events []llm.StreamEvent
		if err == nil {
			events, err = completionAsStream(message, stop, usage)
		}
		if err != nil {
			yield(llm.StreamEvent{}, err)
			return
		}
		for _, event := range events {
			if !yield(event, nil) {
				return
			}
		}
	}
}
