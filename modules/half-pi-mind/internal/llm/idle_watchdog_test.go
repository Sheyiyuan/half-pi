package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestStreamIdleWatchdogSilentHangTimesOut(t *testing.T) {
	const idleTimeout = 80 * time.Millisecond

	for _, tc := range []struct {
		name     string
		provider func(baseURL string) CallbackProvider
	}{
		{
			name: "openai",
			provider: func(baseURL string) CallbackProvider {
				return NewOpenAI(baseURL, "k", "gpt-4o").(CallbackProvider)
			},
		},
		{
			name: "anthropic",
			provider: func(baseURL string) CallbackProvider {
				return NewAnthropic(baseURL, "k", "claude-sonnet-4-20250514").(CallbackProvider)
			},
		},
		{
			name: "gemini",
			provider: func(baseURL string) CallbackProvider {
				return NewGemini(baseURL, "k", "gemini-2.5-flash").(CallbackProvider)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				if flusher, ok := w.(http.Flusher); ok {
					flusher.Flush()
				}
				// 保持连接打开但静默，直到客户端取消。
				<-r.Context().Done()
			}))
			defer server.Close()

			beforeGoroutines := runtime.NumGoroutine()
			ctx := WithStreamIdleTimeout(t.Context(), idleTimeout)
			start := time.Now()
			_, err := tc.provider(server.URL).ChatStreamWithCallbacks(ctx, &LLMRequest{
				Messages: []Message{{Role: RoleUser, Content: "hi"}},
			}, StreamCallbacks{})
			elapsed := time.Since(start)
			if !errors.Is(err, ErrStreamIdleTimeout) {
				t.Fatalf("expected ErrStreamIdleTimeout, got %v", err)
			}
			if elapsed > 2*time.Second {
				t.Fatalf("idle timeout took too long: %s", elapsed)
			}
			// 给 HTTP transport 连接回收一点时间后确认无明显 goroutine 泄漏。
			deadline := time.Now().Add(500 * time.Millisecond)
			for runtime.NumGoroutine() > beforeGoroutines+4 && time.Now().Before(deadline) {
				runtime.Gosched()
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func TestStreamIdleWatchdogKeepaliveDoesNotReset(t *testing.T) {
	const idleTimeout = 80 * time.Millisecond

	for _, tc := range []struct {
		name      string
		provider  func(baseURL string) CallbackProvider
		keepalive string
	}{
		{
			name: "openai_sse_comments",
			provider: func(baseURL string) CallbackProvider {
				return NewOpenAI(baseURL, "k", "gpt-4o").(CallbackProvider)
			},
			keepalive: ": keepalive ping\n\n",
		},
		{
			name: "anthropic_ping_events",
			provider: func(baseURL string) CallbackProvider {
				return NewAnthropic(baseURL, "k", "claude-sonnet-4-20250514").(CallbackProvider)
			},
			keepalive: "event: ping\ndata: {\"type\":\"ping\"}\n\n",
		},
		{
			name: "gemini_sse_comments",
			provider: func(baseURL string) CallbackProvider {
				return NewGemini(baseURL, "k", "gemini-2.5-flash").(CallbackProvider)
			},
			keepalive: ": keepalive\n\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				flusher, _ := w.(http.Flusher)
				ticker := time.NewTicker(20 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-r.Context().Done():
						return
					case <-ticker.C:
						_, _ = fmt.Fprint(w, tc.keepalive)
						if flusher != nil {
							flusher.Flush()
						}
					}
				}
			}))
			defer server.Close()

			ctx := WithStreamIdleTimeout(t.Context(), idleTimeout)
			start := time.Now()
			_, err := tc.provider(server.URL).ChatStreamWithCallbacks(ctx, &LLMRequest{
				Messages: []Message{{Role: RoleUser, Content: "hi"}},
			}, StreamCallbacks{})
			elapsed := time.Since(start)
			if !errors.Is(err, ErrStreamIdleTimeout) {
				t.Fatalf("keepalive-only stream should still hit ErrStreamIdleTimeout, got %v", err)
			}
			if elapsed > 2*time.Second {
				t.Fatalf("keepalive-only stream timed out too slowly: %s", elapsed)
			}
		})
	}
}

func TestStreamIdleWatchdogActiveChunksResetAndComplete(t *testing.T) {
	const idleTimeout = 90 * time.Millisecond

	for _, tc := range []struct {
		name     string
		provider func(baseURL string) CallbackProvider
		chunks   []string
		wantText string
	}{
		{
			name: "openai",
			provider: func(baseURL string) CallbackProvider {
				return NewOpenAI(baseURL, "k", "gpt-4o").(CallbackProvider)
			},
			chunks: []string{
				"data: {\"choices\":[{\"delta\":{\"content\":\"one \"}}]}\n\n",
				"data: {\"choices\":[{\"delta\":{\"content\":\"two \"}}]}\n\n",
				"data: {\"choices\":[{\"delta\":{\"content\":\"three\"},\"finish_reason\":\"stop\"}]}\n\n",
				"data: [DONE]\n\n",
			},
			wantText: "one two three",
		},
		{
			name: "anthropic",
			provider: func(baseURL string) CallbackProvider {
				return NewAnthropic(baseURL, "k", "claude-sonnet-4-20250514").(CallbackProvider)
			},
			chunks: []string{
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"alpha \"}}\n\n",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"beta \"}}\n\n",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"gamma\"}}\n\n",
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
			},
			wantText: "alpha beta gamma",
		},
		{
			name: "gemini",
			provider: func(baseURL string) CallbackProvider {
				return NewGemini(baseURL, "k", "gemini-2.5-flash").(CallbackProvider)
			},
			chunks: []string{
				"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"foo \"}]}}]}\n\n",
				"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"bar \"}]}}]}\n\n",
				"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"baz\"}]},\"finishReason\":\"STOP\"}]}\n\n",
			},
			wantText: "foo bar baz",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				flusher, _ := w.(http.Flusher)
				// 每个 chunk 间隔 40ms（总时长 > 120ms > idleTimeout=90ms），验证有效进展能重置看门狗。
				for _, chunk := range tc.chunks {
					select {
					case <-r.Context().Done():
						return
					case <-time.After(40 * time.Millisecond):
					}
					_, _ = fmt.Fprint(w, chunk)
					if flusher != nil {
						flusher.Flush()
					}
				}
			}))
			defer server.Close()

			var got strings.Builder
			resp, err := tc.provider(server.URL).ChatStreamWithCallbacks(t.Context(), &LLMRequest{
				Messages:          []Message{{Role: RoleUser, Content: "hi"}},
				StreamIdleTimeout: idleTimeout,
			}, StreamCallbacks{
				OnText: func(delta string) error {
					got.WriteString(delta)
					return nil
				},
			})
			if err != nil {
				t.Fatalf("active stream failed unexpectedly: %v", err)
			}
			if resp.Content != tc.wantText || got.String() != tc.wantText {
				t.Fatalf("content=%q streamed=%q, want %q", resp.Content, got.String(), tc.wantText)
			}
		})
	}
}

func TestStreamTerminalMarkerClosesOpenResponse(t *testing.T) {
	for _, tc := range []struct {
		name       string
		provider   func(baseURL, apiKey, model string) Provider
		stream     string
		wantFinish string
	}{
		{
			name:       "openai",
			provider:   NewOpenAI,
			wantFinish: "stop",
			stream: "data: {\"choices\":[{\"delta\":{\"content\":\"complete\"},\"finish_reason\":\"stop\"}]}\n\n" +
				"data: {\"usage\":{\"completion_tokens\":3}}\n\n" +
				"data: [DONE]\n\n",
		},
		{
			name:       "anthropic",
			provider:   NewAnthropic,
			wantFinish: "end_turn",
			stream: "event: content_block_delta\ndata: {\"delta\":{\"type\":\"text_delta\",\"text\":\"complete\"}}\n\n" +
				"event: message_delta\ndata: {\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\n" +
				"event: message_stop\ndata: {}\n\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			closed := make(chan struct{})
			original := providerHTTPClient
			t.Cleanup(func() { providerHTTPClient = original })
			providerHTTPClient = &http.Client{Transport: thinkingTransport(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body: &openStreamBody{
						reader: strings.NewReader(tc.stream),
						ctx:    req.Context(),
						closed: closed,
					},
				}, nil
			})}

			var streamed strings.Builder
			result, err := tc.provider("https://provider.test", "k", "model").(CallbackProvider).ChatStreamWithCallbacks(t.Context(), &LLMRequest{
				StreamIdleTimeout: 100 * time.Millisecond,
			}, StreamCallbacks{OnText: func(delta string) error {
				streamed.WriteString(delta)
				return nil
			}})
			if err != nil {
				t.Fatalf("terminal marker did not finish the stream: %v", err)
			}
			if result.Content != "complete" || streamed.String() != "complete" || result.FinishReason != tc.wantFinish || result.Usage.OutputTokens != 3 {
				t.Fatalf("result = %+v, streamed = %q", result, streamed.String())
			}
			select {
			case <-closed:
			default:
				t.Fatal("response body remained open after successful completion")
			}
		})
	}
}

type openStreamBody struct {
	reader *strings.Reader
	ctx    context.Context
	closed chan struct{}
}

func (b *openStreamBody) Read(p []byte) (int, error) {
	if b.reader.Len() > 0 {
		return b.reader.Read(p)
	}
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (b *openStreamBody) Close() error {
	close(b.closed)
	return nil
}

func TestStreamIdleWatchdogParentCancelDoesNotReportIdleTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(WithStreamIdleTimeout(t.Context(), 5*time.Second))
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	_, err := NewOpenAI(server.URL, "k", "gpt-4o").(CallbackProvider).ChatStreamWithCallbacks(ctx, &LLMRequest{
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
	}, StreamCallbacks{})
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrStreamIdleTimeout) {
		t.Fatalf("expected plain context.Canceled, got %v", err)
	}
}
