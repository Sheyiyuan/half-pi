package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type thinkingTransport func(*http.Request) (*http.Response, error)

func (f thinkingTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestThinkingCallbacksAndContinuation(t *testing.T) {
	cases := []struct {
		adapter, model, syncJSON, sse, settings, continuation string
	}{
		{
			adapter: "deepseek", model: "deepseek-chat",
			syncJSON: `{"choices":[{"message":{"reasoning_content":"思考","content":"answer"}}]}`,
			sse: "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"思\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"考\",\"content\":\"answer\"}}]}\n\n" +
				"data: [DONE]\n\n",
			settings: `"thinking":{"type":"enabled"}`, continuation: `"reasoning_content":"思考"`,
		},
		{
			adapter: "openai", model: "reasoner",
			syncJSON: `{"choices":[{"message":{"reasoning":"思考","content":"answer"}}]}`,
			sse: "data: {\"choices\":[{\"delta\":{\"reasoning\":\"思\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"考\",\"reasoning\":\"ignored\",\"content\":\"answer\"}}]}\n\ndata: [DONE]\n\n",
			settings: `"reasoning_effort":"high"`, continuation: `"reasoning_content":"思考"`,
		},
		{
			adapter: "anthropic", model: "claude",
			syncJSON: `{"content":[{"type":"thinking","thinking":"思考","signature":"verified"},{"type":"text","text":"answer"}]}`,
			sse: "data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}\n\n" +
				"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"思考\"}}\n\n" +
				"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"signature_delta\",\"signature\":\"verified\"}}\n\n" +
				"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"answer\"}}\n\n" +
				"data: {\"type\":\"message_stop\"}\n\n",
			settings: `"budget_tokens":4095`, continuation: `"signature":"verified"`,
		},
		{
			adapter: "gemini", model: "gemini-2.5-flash",
			syncJSON: `{"candidates":[{"content":{"parts":[{"text":"思考","thought":true},{"text":"answer"},{"functionCall":{"name":"lookup","id":"call","args":{}},"thoughtSignature":"verified"}]}}]}`,
			sse:      "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"思考\",\"thought\":true},{\"text\":\"answer\"},{\"functionCall\":{\"name\":\"lookup\",\"id\":\"call\",\"args\":{}},\"thoughtSignature\":\"verified\"}]}}]}\n\n",
			settings: `"includeThoughts":true`, continuation: `"thoughtSignature":"verified"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.adapter, func(t *testing.T) {
			ctx := context.Background()
			provider, err := New(tc.adapter, "https://fixture.invalid", "fixture-key", tc.model)
			if err != nil {
				t.Fatal(err)
			}
			previous := providerHTTPClient
			t.Cleanup(func() { providerHTTPClient = previous })
			var body string
			replies := []string{tc.syncJSON, tc.sse, tc.sse}
			providerHTTPClient = &http.Client{Transport: thinkingTransport(func(req *http.Request) (*http.Response, error) {
				data, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				body = string(data)
				reply := replies[0]
				replies = replies[1:]
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
			})}

			req := &LLMRequest{ReasoningEffort: "high", MaxTokens: 4096, Messages: []Message{
				{Role: RoleUser, Content: "old question"},
				{Role: RoleAssistant, Content: "old answer", ReasoningContent: "private-old", ReasoningSignature: "old-signature"},
				{Role: RoleUser, Content: "current question"},
			}}
			syncResp, err := provider.Chat(ctx, req)
			if err != nil || syncResp.Content != "answer" || syncResp.ReasoningContent != "思考" {
				t.Fatalf("sync response = %#v, %v", syncResp, err)
			}
			var visible, thinking strings.Builder
			response, err := ChatWithCallbacks(ctx, provider, req, StreamCallbacks{
				OnText:     func(delta string) error { visible.WriteString(delta); return nil },
				OnThinking: func(delta string) error { thinking.WriteString(delta); return nil },
			})
			if err != nil || response.ReasoningContent != "思考" || visible.String() != "answer" || thinking.String() != "思考" {
				t.Fatalf("stream response = %#v, %v; callbacks = %q / %q", response, err, visible.String(), thinking.String())
			}
			calls := response.ToolCalls
			if len(calls) == 0 {
				calls = []ToolCall{{ID: "call", Name: "lookup", Args: "{}"}}
			}
			req.Messages = append(req.Messages, Message{
				Role: RoleAssistant, ReasoningContent: response.ReasoningContent, ReasoningSignature: response.ReasoningSignature,
				ToolCalls: calls,
			}, Message{Role: RoleTool, Content: "tool result", ToolID: "call"})
			if _, err := ChatWithCallbacks(ctx, provider, req, StreamCallbacks{}); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(body, tc.settings) || !strings.Contains(body, tc.continuation) ||
				strings.Contains(body, "private-old") || strings.Contains(body, "old-signature") {
				t.Fatalf("unexpected continuation payload: %s", body)
			}
		})
	}
}

func TestProviderProbeDoesNotExposeUpstreamError(t *testing.T) {
	const key = "fixture-secret"
	previous := providerHTTPClient
	t.Cleanup(func() { providerHTTPClient = previous })
	providerHTTPClient = &http.Client{Transport: thinkingTransport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("x-goog-api-key") != key || req.URL.Path != "/v1beta/models/gemini" || req.Method != http.MethodGet {
			t.Fatalf("wrong provider probe %s %s", req.Method, req.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader("bad key: " + key))}, nil
	})}
	ok, message := Probe(context.Background(), "gemini", "https://fixture.invalid/v1beta", key, "gemini")
	if ok || message != "Provider returned HTTP 401" {
		t.Fatalf("unexpected result %t %q", ok, message)
	}
}

func TestOpenAIThinkingRequestSettings(t *testing.T) {
	for _, tc := range []struct {
		deepseek                   bool
		effort, thinking, upstream string
	}{
		{true, "", "", ""},
		{true, "none", "disabled", ""},
		{true, "low", "enabled", "low"},
		{true, "medium", "enabled", "high"},
		{true, "high", "enabled", "high"},
		{true, "xhigh", "enabled", "max"},
		{true, "max", "enabled", "max"},
		{false, "", "", ""},
		{false, "none", "", "none"},
		{false, "max", "", "max"},
	} {
		p := &openaiProvider{deepseek: tc.deepseek}
		body := p.buildRequestBody(&LLMRequest{ReasoningEffort: tc.effort, Temperature: 0.5, MaxTokens: 4096})
		temperature, tokens, completion := 0.5, 4096, 0
		if thinkingBudget(tc.effort) > 0 {
			temperature = 0
			if !tc.deepseek {
				tokens, completion = 0, 4096
			}
		}
		if (body.Thinking != nil) != (tc.thinking != "") || body.Thinking != nil && body.Thinking.Type != tc.thinking ||
			body.ReasoningEffort != tc.upstream || float64(body.Temperature) != temperature ||
			body.MaxTokens != tokens || body.MaxCompletionTokens != completion {
			t.Errorf("DeepSeek %t effort %q: %#v", tc.deepseek, tc.effort, body)
		}
		if tc.effort == "" {
			data, err := json.Marshal(body)
			if err != nil || strings.Contains(string(data), `"thinking"`) || strings.Contains(string(data), `"reasoning_effort"`) {
				t.Errorf("unexpected native-default payload %s, %v", data, err)
			}
		}
	}
}

func TestAnthropicThinkingRequestBudget(t *testing.T) {
	p := &anthropicProvider{}
	for _, tc := range []struct {
		effort                string
		limit, tokens, budget int
	}{
		{"", 0, 4096, 0},
		{"none", 0, 4096, 0},
		{"low", 0, 4096, 2048},
		{"high", 0, 20480, 16384},
		{"xhigh", 0, 36864, 32768},
		{"max", 0, 68096, 64000},
		{"max", 1025, 1025, 1024},
	} {
		body := p.buildRequestBody(&LLMRequest{ReasoningEffort: tc.effort, MaxTokens: tc.limit, Temperature: 0.5})
		if body.MaxTokens != tc.tokens || (body.Thinking != nil) != (tc.budget > 0) ||
			body.Thinking != nil && (body.Thinking.BudgetTokens != tc.budget || body.Temperature != 0) {
			t.Errorf("effort %q limit %d: %#v", tc.effort, tc.limit, body)
		}
	}
}

func TestGeminiThinkingRequestSettings(t *testing.T) {
	for _, tc := range []struct {
		model, effort, thinkingJSON string
	}{
		{"gemini-2.5-flash", "", ""},
		{"gemini-2.5-flash", "none", `{"thinkingBudget":0}`},
		{"gemini-2.5-pro", "max", `{"includeThoughts":true,"thinkingBudget":24576}`},
		{"gemini-3-flash", "none", `{"thinkingLevel":"MINIMAL"}`},
		{"gemini-3-flash", "medium", `{"includeThoughts":true,"thinkingLevel":"MEDIUM"}`},
		{"gemini-3.1-pro", "medium", `{"includeThoughts":true,"thinkingLevel":"HIGH"}`},
		{"gemini-3.1-pro", "low", `{"includeThoughts":true,"thinkingLevel":"LOW"}`},
		{"gemini-4-pro", "none", `{"thinkingLevel":"MINIMAL"}`},
		{"gemini-4-pro", "max", `{"includeThoughts":true,"thinkingLevel":"XHIGH"}`},
	} {
		p := &geminiProvider{Model: tc.model}
		body := p.buildRequestBody(&LLMRequest{ReasoningEffort: tc.effort})
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		if tc.thinkingJSON == "" && strings.Contains(string(data), `"thinkingConfig"`) ||
			tc.thinkingJSON != "" && !strings.Contains(string(data), `"thinkingConfig":`+tc.thinkingJSON) {
			t.Errorf("%s effort %q: %s", tc.model, tc.effort, data)
		}
	}
}
