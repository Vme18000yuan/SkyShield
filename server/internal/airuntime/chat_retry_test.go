package airuntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	artexdb "github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/tool"
)

func chatHTTPRetryFixture(t *testing.T, handler http.HandlerFunc) (*chatRetryProvider, *usageSinkFixture) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	base, err := llm.NewProvider(llm.Config{Format: llm.FormatOpenAI, BaseURL: server.URL, APIKey: "fixture", Model: "fixture", HTTPClient: server.Client(),
		MaxRetries: 20, RetryInterval: time.Millisecond, EmptyResponseRetries: 20, EmptyResponseInterval: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	sink := &usageSinkFixture{}
	configured := ConfigureProvider(MeterLLMProvider(base, sink, "fixture", "fixture", "fixture"),
		agent.Config{Format: llm.FormatOpenAI, Stream: true, Retry: agent.RetryConfig{StreamAttempts: 20, StreamInterval: time.Millisecond}}, artexdb.LLMRetryPolicy{}, false)
	return &chatRetryProvider{Provider: BindLLMUsageUser(configured, 7), wait: func(context.Context, int) error { return nil }}, sink
}

func writeChatFixture(w http.ResponseWriter, r *http.Request, text, stop string) {
	var request struct {
		Stream bool `json:"stream"`
	}
	_ = json.NewDecoder(r.Body).Decode(&request)
	choice := map[string]any{"finish_reason": stop}
	field := "message"
	if request.Stream {
		field = "delta"
	}
	choice[field] = map[string]string{"content": text}
	body, _ := json.Marshal(map[string]any{"choices": []any{choice}, "usage": map[string]int{"prompt_tokens": 3, "completion_tokens": 1}})
	if request.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", body)
	} else {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}
}

func callChatFixture(ctx context.Context, p llm.Provider, stream bool) (string, error) {
	if !stream {
		message, _, _, err := p.Complete(ctx, llm.CompletionRequest{})
		return message.Text(), err
	}
	acc := llm.NewAccumulator()
	for event, err := range p.Stream(ctx, llm.CompletionRequest{}) {
		if err != nil {
			return acc.Message().Text(), err
		}
		acc.Add(event)
	}
	return acc.Message().Text(), nil
}

func TestChatRetriesShareFiveAttemptsAcrossNetworkAndEmptyResponses(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			var calls atomic.Int32
			p, sink := chatHTTPRetryFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch calls.Add(1) {
				case 1, 2:
					w.WriteHeader(http.StatusServiceUnavailable)
				case 3, 4, 5:
					writeChatFixture(w, r, " \n\t", "stop")
				case 6:
					writeChatFixture(w, r, "recovered", "stop")
				default:
					t.Error("request exceeded five retries")
					w.WriteHeader(http.StatusInternalServerError)
				}
			})
			var progress []string
			ctx := withExecutionProgress(t.Context(), func(s string) { progress = append(progress, s) })
			text, err := callChatFixture(ctx, p, stream)
			if err != nil || text != "recovered" || calls.Load() != 6 || len(sink.records) != 6 || len(progress) != 5 || !strings.Contains(progress[4], "5/5") {
				t.Fatalf("text=%q err=%v calls=%d records=%d progress=%v", text, err, calls.Load(), len(sink.records), progress)
			}
		})
	}
}

func TestChatRetryExhaustionNeverMultipliesSDKRetries(t *testing.T) {
	for _, mode := range []string{"network", "empty", "eof"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", mode, stream), func(t *testing.T) {
				var calls atomic.Int32
				p, _ := chatHTTPRetryFixture(t, func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					switch mode {
					case "network":
						w.WriteHeader(http.StatusBadGateway)
					case "empty":
						writeChatFixture(w, r, "", "stop")
					case "eof":
						connection, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						_ = connection.Close()
					}
				})
				text, err := callChatFixture(t.Context(), p, stream)
				if err == nil || text != "" || calls.Load() != 6 || !strings.Contains(err.Error(), "5/5") {
					t.Fatalf("text=%q err=%v calls=%d", text, err, calls.Load())
				}
				if mode == "empty" && !errors.Is(err, errEmptyChatResponse) {
					t.Fatal(err)
				}
				if mode == "eof" && !errors.Is(err, io.EOF) {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestChatDoesNotRetryPermanentRejections(t *testing.T) {
	for _, status := range []int{400, 401, 402, 403, 404, 413, 422, 429} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/stream=%t", status, stream), func(t *testing.T) {
				var calls atomic.Int32
				p, _ := chatHTTPRetryFixture(t, func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					w.WriteHeader(status)
					if status == 429 {
						_, _ = w.Write([]byte(`{"error":{"code":"insufficient_quota"}}`))
					}
				})
				_, err := callChatFixture(t.Context(), p, stream)
				if err == nil || calls.Load() != 1 {
					t.Fatalf("err=%v calls=%d", err, calls.Load())
				}
			})
		}
	}
}

type chatFailureFixture struct {
	calls   int
	events  []llm.StreamEvent
	failure error
}

func (p *chatFailureFixture) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		p.calls++
		for _, event := range p.events {
			if !yield(event, nil) {
				return
			}
		}
		yield(llm.StreamEvent{}, p.failure)
	}
}
func (p *chatFailureFixture) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls++
	return llm.Message{}, "", llm.Usage{}, p.failure
}

func TestChatRetriesNeverReplayDeliveredContentOrTools(t *testing.T) {
	for _, event := range []llm.StreamEvent{
		{Type: llm.SETextDelta, Text: "already delivered"},
		{Type: llm.SEThinkingDelta, Text: "already thinking"},
		{Type: llm.SEToolUseStart, ToolID: "one", ToolName: "probe"},
		{Type: llm.SEToolInputJSON, Text: "{"},
	} {
		t.Run(string(event.Type), func(t *testing.T) {
			base := &chatFailureFixture{events: []llm.StreamEvent{event}, failure: io.ErrUnexpectedEOF}
			p := &chatRetryProvider{Provider: base}
			_, err := callChatFixture(t.Context(), p, true)
			if !errors.Is(err, io.ErrUnexpectedEOF) || base.calls != 1 {
				t.Fatalf("err=%v calls=%d", err, base.calls)
			}
		})
	}
}

func TestChatRetryCancellationAndPerCallTimeout(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			base := &chatFailureFixture{failure: context.DeadlineExceeded}
			p := &chatRetryProvider{Provider: base, wait: func(context.Context, int) error { return nil }}
			_, err := callChatFixture(t.Context(), p, stream)
			if !errors.Is(err, context.DeadlineExceeded) || base.calls != 6 {
				t.Fatalf("call timeout err=%v calls=%d", err, base.calls)
			}
			for _, failure := range []error{context.Canceled, llm.ErrRunBudget} {
				base.calls, base.failure = 0, failure
				_, err = callChatFixture(t.Context(), p, stream)
				if !errors.Is(err, failure) || base.calls != 1 {
					t.Fatalf("terminal error=%v calls=%d", err, base.calls)
				}
			}
			base.calls, base.failure = 0, io.EOF
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx = withExecutionProgress(ctx, func(string) { cancel() })
			p.wait = nil
			start := time.Now()
			_, err = callChatFixture(ctx, p, stream)
			if !errors.Is(err, context.Canceled) || base.calls != 1 || time.Since(start) > 300*time.Millisecond {
				t.Fatalf("cancel err=%v calls=%d", err, base.calls)
			}
		})
	}
}

func TestChatRetriesPreserveLengthTermination(t *testing.T) {
	for _, stream := range []bool{false, true} {
		var calls atomic.Int32
		p, _ := chatHTTPRetryFixture(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); writeChatFixture(w, r, "", "length") })
		_, err := callChatFixture(t.Context(), p, stream)
		if err != nil || calls.Load() != 1 {
			t.Fatalf("stream=%t err=%v calls=%d", stream, err, calls.Load())
		}
	}
}

func TestChatRunnerRetriesOnlyFailedModelTurnAfterToolExecution(t *testing.T) {
	var calls, executions atomic.Int32
	p, _ := chatHTTPRetryFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"one\",\"function\":{\"name\":\"probe\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 3:
			writeChatFixture(w, r, "", "stop")
		case 4:
			writeChatFixture(w, r, "recovered after tool", "stop")
		default:
			t.Error("unexpected request")
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	runner, err := NewChatRunner(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := reliabilityChatRun(p.Provider) // Exercise ChatRunner's production wrapper, not the fast test wrapper.
	run.Tools = []tool.CoreTool{tool.Build(tool.Spec{Name: "probe", Schema: map[string]any{"type": "object"}, Run: func(context.Context, json.RawMessage, *tool.ToolContext) (tool.Result, error) {
		executions.Add(1)
		return tool.Text("saved evidence"), nil
	}})}
	var progress []string
	reply, err := runner.Run(t.Context(), run, func(a Activity) {
		if a.Kind == "progress" {
			progress = append(progress, a.Summary)
		}
	})
	if err != nil || reply != "recovered after tool" || calls.Load() != 4 || executions.Load() != 1 || len(progress) != 2 {
		t.Fatalf("reply=%q err=%v calls=%d tool=%d progress=%v", reply, err, calls.Load(), executions.Load(), progress)
	}
}
