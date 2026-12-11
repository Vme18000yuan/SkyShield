package llm

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestSingleAttemptDoesNotChangeSharedProviderPolicy(t *testing.T) {
	for _, empty := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("empty=%t/stream=%t", empty, stream), func(t *testing.T) {
				var calls atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if !empty {
						w.WriteHeader(http.StatusServiceUnavailable)
					} else if stream {
						_, _ = io.WriteString(w, emptyStop)
					} else {
						_, _ = io.WriteString(w, `{"choices":[{"message":{"content":""},"finish_reason":"stop"}]}`)
					}
				}))
				defer srv.Close()
				p, err := NewProvider(Config{Format: FormatOpenAI, BaseURL: srv.URL, Model: "fixture", HTTPClient: srv.Client(),
					MaxRetries: 2, RetryInterval: time.Millisecond, EmptyResponseRetries: 2, EmptyResponseInterval: time.Millisecond})
				if err != nil {
					t.Fatal(err)
				}
				call := func(ctx context.Context) {
					if stream {
						for range p.Stream(ctx, CompletionRequest{}) {
						}
					} else {
						_, _, _, _ = p.Complete(ctx, CompletionRequest{})
					}
				}
				call(WithSingleAttempt(t.Context()))
				if calls.Load() != 1 {
					t.Fatalf("host-owned request made %d attempts", calls.Load())
				}
				call(t.Context())
				if calls.Load() != 4 {
					t.Fatalf("shared provider policy changed: total=%d, want 1+3", calls.Load())
				}
			})
		}
	}
}
