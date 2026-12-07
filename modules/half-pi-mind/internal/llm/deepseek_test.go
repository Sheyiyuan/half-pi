package llm

import (
	"encoding/json"
	"testing"
)

func TestDeepSeekToolRequestsDisableThinking(t *testing.T) {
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
			var want string
			if adapter == "deepseek" {
				want = `{"type":"disabled"}`
			}
			if string(fields["thinking"]) != want || len(body.Tools) != 1 {
				t.Fatalf("unexpected request body %s", data)
			}
		})
	}
}
