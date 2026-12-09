package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestListModelsAdapters(t *testing.T) {
	const key = "test-discovery-key"
	for _, tc := range []struct {
		name, adapter, basePath, path, header, auth, body string
		want                                              []DiscoveredModel
	}{
		{"OpenAI", "openai", "/v1/", "/v1/models", "Authorization", "Bearer " + key,
			`{"data":[{"id":"gpt-fixture","display_name":123}]}`, []DiscoveredModel{{ID: "gpt-fixture", DisplayName: "gpt-fixture"}}},
		{"DeepSeek", "deepseek", "", "/models", "Authorization", "Bearer " + key,
			`{"data":[{"id":"deepseek-fixture"}]}`, []DiscoveredModel{{ID: "deepseek-fixture", DisplayName: "deepseek-fixture"}}},
		{"Compatible", "custom", "", "/models", "Authorization", "Bearer " + key,
			`{"data":[]}`, []DiscoveredModel{}},
		{"Anthropic", "anthropic", "", "/v1/models", "x-api-key", key,
			`{"data":[{"id":"claude-fixture","display_name":"Claude Fixture"}]}`, []DiscoveredModel{{ID: "claude-fixture", DisplayName: "Claude Fixture"}}},
		{"AnthropicVersioned", "anthropic", "/proxy/v1/", "/proxy/v1/models", "x-api-key", key,
			`{"data":[]}`, []DiscoveredModel{}},
		{"Gemini", "gemini", "/v1beta", "/v1beta/models", "x-goog-api-key", key,
			`{"models":[
				{"name":" models/gemini-fixture ","displayName":"Gemini Fixture","inputTokenLimit":128000,"outputTokenLimit":8192,"thinking":true,"supportedGenerationMethods":["countTokens","generateContent"]},
				{"name":"models/embed-fixture","supportedGenerationMethods":["embedContent"]},
				{"name":"models/negative-limits","inputTokenLimit":-1,"outputTokenLimit":-2,"supportedGenerationMethods":["generateContent"]}
			]}`, []DiscoveredModel{
				{ID: "gemini-fixture", DisplayName: "Gemini Fixture", ContextWindow: 128000, MaxTokens: 8192, SupportsReasoning: true},
				{ID: "negative-limits", DisplayName: "negative-limits"},
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != tc.path || r.URL.RawQuery != "" {
					t.Errorf("unexpected model discovery request method or URL")
				}
				if r.Header.Get(tc.header) != tc.auth || (tc.adapter == "anthropic" && r.Header.Get("anthropic-version") != "2023-06-01") {
					t.Error("unexpected model discovery authentication headers")
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			got, err := ListModels(t.Context(), tc.adapter, server.URL+tc.basePath, key)
			if err != nil || got == nil || !slices.Equal(got, tc.want) {
				t.Fatalf("ListModels = %#v, %v, want %#v", got, err, tc.want)
			}
		})
	}
}

func TestListModelsSanitizesLabelsAndKeepsFirstID(t *testing.T) {
	const key = "test-discovery-key"
	overlong := strings.Repeat("模", 86)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{
			{"id": " first ", "display_name": " First name "},
			{"id": "first", "display_name": "Duplicate"},
			{"id": " ", "display_name": "Missing ID"},
			{"id": "invalid\x7fid"},
			{"id": overlong},
			{"id": "second", "display_name": "invalid\x7fdisplay"},
			{"id": "third", "display_name": overlong},
			{"id": "fourth", "display_name": "echoed " + key},
			{"id": "echoed-" + key},
		}})
	}))
	defer server.Close()
	got, err := ListModels(t.Context(), "anthropic", server.URL, " "+key+" ")
	want := []DiscoveredModel{
		{ID: "first", DisplayName: "First name"}, {ID: "second", DisplayName: "second"},
		{ID: "third", DisplayName: "third"}, {ID: "fourth", DisplayName: "fourth"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatal("model discovery did not sanitize labels or preserve the first ID")
	}
}

func TestListModelsFailuresAreSafe(t *testing.T) {
	const key = "test-discovery-key"
	const upstream = "raw provider error " + key
	for _, tc := range []struct {
		name, adapter, body string
		status              int
		want                error
	}{
		{"HTTP failure", "openai", upstream, http.StatusUnauthorized, nil},
		{"Oversized body", "openai", strings.Repeat("x", maxDiscoverResponseBytes+1), http.StatusOK, ErrResponseByteLimit},
		{"Invalid JSON", "openai", upstream, http.StatusOK, nil},
		{"Missing data", "openai", `{}`, http.StatusOK, nil},
		{"Null data", "anthropic", `{"data":null}`, http.StatusOK, nil},
		{"Null models", "gemini", `{"models":null}`, http.StatusOK, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			_, err := ListModels(t.Context(), tc.adapter, server.URL, key)
			if err == nil || strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "raw provider error") {
				t.Fatal("expected a safe, non-empty error")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if tc.status == http.StatusUnauthorized {
				var providerErr *ProviderError
				if !errors.As(err, &providerErr) || providerErr.StatusCode != tc.status {
					t.Fatalf("expected typed HTTP error, got %v", err)
				}
			}
		})
	}
	if _, err := ListModels(t.Context(), "openai", "://"+key, key); err == nil || err.Error() != "provider endpoint is invalid" {
		t.Fatal("invalid URL did not return a safe error")
	}
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	if _, err := ListModels(t.Context(), "openai", server.URL+"/"+key, key); err == nil || err.Error() != "provider connection failed" {
		t.Fatal("failed connection did not return a safe error")
	}
}

func TestListModelsTimeoutAndBodyCancellation(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":[`)
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	timedOut, cancelTimeout := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancelTimeout()
	if _, err := ListModels(timedOut, "openai", server.URL, "fixture"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired context error = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := ListModels(ctx, "openai", server.URL, "fixture")
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("model discovery did not start reading the response")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled context error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("model discovery did not stop after cancellation")
	}
}
