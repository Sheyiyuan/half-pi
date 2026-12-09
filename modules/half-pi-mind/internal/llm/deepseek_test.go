package llm

import (
	"encoding/json"
	"testing"
)

func TestDefaultToolRequestsKeepNativeThinking(t *testing.T) {
	for _, adapter := range []string{"deepseek", "openai"} {
		t.Run(adapter, func(t *testing.T) {
			provider, err := New(adapter, "https://api.deepseek.com", "", "deepseek-flash")
			if err != nil {
				t.Fatal(err)
			}
			body := provider.(*openaiProvider).buildRequestBody(&LLMRequest{
				Tools: []ToolDef{{Name: "read_file"}},
			})
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(data, &fields); err != nil {
				t.Fatal(err)
			}
			if fields["thinking"] != nil || fields["reasoning_effort"] != nil || len(body.Tools) != 1 {
				t.Fatalf("unexpected request body %s", data)
			}
		})
	}
}

func TestDeepSeekOmitsZeroMaxTokens(t *testing.T) {
	provider, err := New("deepseek", "https://api.deepseek.com", "", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	for _, effort := range []string{"", "high"} {
		body := provider.(*openaiProvider).buildRequestBody(&LLMRequest{
			ReasoningEffort: effort,
			MaxTokens:       0,
		})
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		if fields["max_tokens"] != nil || fields["max_completion_tokens"] != nil {
			t.Fatalf("effort %q serialized max_tokens unexpectedly: %s", effort, data)
		}
	}
}
