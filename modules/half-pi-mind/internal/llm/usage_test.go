package llm

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestCacheUsageAcrossResponseModes(t *testing.T) {
	original := providerHTTPClient
	t.Cleanup(func() { providerHTTPClient = original })
	const url = "https://fixture.test"
	for _, tt := range []struct {
		name     string
		provider Provider
		sync     string
		stream   []string
		want     Usage
	}{
		{
			name: "OpenAI", provider: NewOpenAI(url, "fixture", "gpt-test"),
			sync: `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":12,"prompt_tokens_details":{"cached_tokens":7},"completion_tokens":3}}`,
			stream: []string{`{"choices":[{"delta":{"content":"ok"}}]}`,
				`{"choices":[],"usage":{"prompt_tokens":12,"prompt_tokens_details":{"cached_tokens":7},"completion_tokens":3}}`, "[DONE]"},
			want: Usage{InputTokens: 12, CacheReadTokens: 7, OutputTokens: 3},
		},
		{
			name: "DeepSeek", provider: &openaiProvider{BaseURL: url, APIKey: "fixture", Model: "deepseek-flash", deepseek: true},
			sync: `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":14,"prompt_cache_hit_tokens":9,"prompt_tokens_details":{"cached_tokens":1},"completion_tokens":2}}`,
			stream: []string{`{"choices":[{"delta":{"content":"ok"}}]}`,
				`{"choices":[],"usage":{"prompt_tokens":14,"prompt_cache_hit_tokens":9,"prompt_tokens_details":{"cached_tokens":1},"completion_tokens":2}}`, "[DONE]"},
			want: Usage{InputTokens: 14, CacheReadTokens: 9, OutputTokens: 2},
		},
		{
			name: "Anthropic", provider: NewAnthropic(url, "fixture", "claude-opus-5-5"),
			sync: `{"content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":6,"cache_read_input_tokens":8,"cache_creation_input_tokens":5,"output_tokens":4}}`,
			stream: []string{`{"type":"message_start","message":{"usage":{"input_tokens":6,"cache_read_input_tokens":7,"cache_creation_input_tokens":5,"output_tokens":1}}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
				`{"type":"message_delta","usage":{"input_tokens":6,"cache_read_input_tokens":8,"cache_creation_input_tokens":5,"output_tokens":4}}`,
				`{"type":"message_delta","usage":{"cache_read_input_tokens":8}}`, `{"type":"message_stop"}`},
			want: Usage{InputTokens: 19, CacheReadTokens: 8, CacheWriteTokens: 5, OutputTokens: 4},
		},
		{
			name: "Gemini", provider: NewGemini(url, "fixture", "gemini-4-carbon"),
			sync: `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":13,"cachedContentTokenCount":9,"candidatesTokenCount":3}}`,
			stream: []string{`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`,
				`{"usageMetadata":{"promptTokenCount":13,"cachedContentTokenCount":9,"candidatesTokenCount":3}}`},
			want: Usage{InputTokens: 13, CacheReadTokens: 9, OutputTokens: 3},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, stream := range []bool{false, true} {
				body, contentType := tt.sync, "application/json"
				if stream {
					body, contentType = "data: "+strings.Join(tt.stream, "\n\ndata: ")+"\n\n", "text/event-stream"
				}
				providerHTTPClient = &http.Client{Transport: thinkingTransport(func(req *http.Request) (*http.Response, error) {
					_ = req.Body.Close()
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{contentType}},
						Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
				})}
				var response *LLMResponse
				var err error
				if stream {
					response, err = ChatWithStreaming(t.Context(), tt.provider, &LLMRequest{}, nil)
				} else {
					response, err = tt.provider.Chat(t.Context(), &LLMRequest{})
				}
				if err != nil || response == nil || response.Usage != tt.want || response.Content != "ok" {
					t.Errorf("stream=%v response=%+v, error=%v, want usage %+v", stream, response, err, tt.want)
				}
			}
		})
	}
}

func TestClaudeAdaptiveThinkingPayload(t *testing.T) {
	for _, model := range []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5", "CLAUDE-FABLE-5-2", "claude-opus-4-6", "claude-sonnet-4-6"} {
		t.Run(model, func(t *testing.T) {
			p := &anthropicProvider{Model: model}
			body := p.buildRequestBody(&LLMRequest{ReasoningEffort: "high", MaxTokens: 100, Temperature: 0.5})
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), `"thinking":{"type":"adaptive"}`) ||
				!strings.Contains(string(raw), `"output_config":{"effort":"high"}`) || strings.Contains(string(raw), "budget_tokens") || body.Temperature != 0 {
				t.Fatalf("adaptive payload = %s", raw)
			}
			off := p.buildRequestBody(&LLMRequest{ReasoningEffort: "none"})
			if (off.Thinking != nil) != isAlwaysOnThinkingModel(model) || off.OutputConfig != nil {
				t.Fatalf("none option = %+v", off)
			}
		})
	}
	legacy := (&anthropicProvider{Model: "claude-sonnet-4-5"}).buildRequestBody(&LLMRequest{ReasoningEffort: "high"})
	if legacy.Thinking == nil || legacy.Thinking.Type != "enabled" || legacy.Thinking.BudgetTokens != 16384 || legacy.OutputConfig != nil {
		t.Fatalf("legacy thinking = %+v", legacy)
	}
}

func TestGeminiThinkingLevelsForCurrentModels(t *testing.T) {
	for _, model := range []string{"gemini-4-carbon", "gemini-4-hydrogen", "gemini-3.6-flash"} {
		t.Run(model, func(t *testing.T) {
			for effort, want := range map[string]string{
				"minimal": "LOW", "none": "LOW", "low": "LOW", "medium": "MEDIUM", "high": "HIGH", "xhigh": "XHIGH", "max": "XHIGH",
			} {
				if model == "gemini-4-carbon" && want == "XHIGH" {
					want = "HIGH"
				}
				if model == "gemini-3.6-flash" {
					switch effort {
					case "minimal", "none":
						want = "MINIMAL"
					case "xhigh", "max":
						want = "HIGH"
					}
				}
				cfg := (&geminiProvider{Model: model}).buildRequestBody(&LLMRequest{ReasoningEffort: effort}).GenerationConfig
				if cfg == nil || cfg.ThinkingConfig == nil || cfg.ThinkingConfig.ThinkingLevel != want || cfg.ThinkingConfig.ThinkingBudget != nil {
					t.Fatalf("effort %s = %+v, want %s level", effort, cfg, want)
				}
			}
		})
	}
}
