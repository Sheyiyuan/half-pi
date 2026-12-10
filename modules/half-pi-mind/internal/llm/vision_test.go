package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOpenAIAndDeepSeekMultimodalEncoding(t *testing.T) {
	for _, adapter := range []string{"openai", "deepseek"} {
		t.Run(adapter, func(t *testing.T) {
			p, err := New(adapter, "https://api.example.com", "key", "gpt-4o")
			if err != nil {
				t.Fatal(err)
			}
			body := p.(*openaiProvider).buildRequestBody(&LLMRequest{
				Messages: []Message{
					{Role: RoleUser, Content: "plain text"},
					{Role: RoleAssistant, Content: "assistant text", Images: []ImageAttachment{{MediaType: "image/png", Base64Data: "AAAA"}}},
					{
						Role:    RoleUser,
						Content: "describe this image",
						Images: []ImageAttachment{
							{MediaType: "image/png", Base64Data: "iVBORw0KGgo=", Filename: "a.png"},
							{MediaType: "image/jpeg", Base64Data: "/9j/4AAQ", Filename: "b.jpg"},
						},
					},
				},
			})

			data, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			var decoded struct {
				Messages []struct {
					Role    string          `json:"role"`
					Content json.RawMessage `json:"content"`
				} `json:"messages"`
			}
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatal(err)
			}
			if len(decoded.Messages) != 3 {
				t.Fatalf("messages len = %d, want 3", len(decoded.Messages))
			}

			// 普通文本消息保持字符串格式。
			var plain string
			if err := json.Unmarshal(decoded.Messages[0].Content, &plain); err != nil || plain != "plain text" {
				t.Fatalf("plain user content = %s, err = %v", decoded.Messages[0].Content, err)
			}
			// 非 user 角色忽略 Images，保持字符串格式。
			var assistant string
			if err := json.Unmarshal(decoded.Messages[1].Content, &assistant); err != nil || assistant != "assistant text" {
				t.Fatalf("assistant content = %s, err = %v", decoded.Messages[1].Content, err)
			}

			// 带图片的 user 消息编码为多模态数组。
			var parts []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				ImageURL *struct {
					URL string `json:"url"`
				} `json:"image_url"`
			}
			if err := json.Unmarshal(decoded.Messages[2].Content, &parts); err != nil {
				t.Fatalf("unmarshal multimodal parts: %v (raw: %s)", err, decoded.Messages[2].Content)
			}
			if len(parts) != 3 {
				t.Fatalf("parts len = %d, want 3", len(parts))
			}
			if parts[0].Type != "text" || parts[0].Text != "describe this image" {
				t.Fatalf("parts[0] = %+v", parts[0])
			}
			if parts[1].Type != "image_url" || parts[1].ImageURL == nil || parts[1].ImageURL.URL != "data:image/png;base64,iVBORw0KGgo=" {
				t.Fatalf("parts[1] = %+v", parts[1])
			}
			if parts[2].Type != "image_url" || parts[2].ImageURL == nil || parts[2].ImageURL.URL != "data:image/jpeg;base64,/9j/4AAQ" {
				t.Fatalf("parts[2] = %+v", parts[2])
			}
		})
	}
}

func TestAnthropicMultimodalEncoding(t *testing.T) {
	p := &anthropicProvider{Model: "claude-sonnet-5-5"}
	body := p.buildRequestBody(&LLMRequest{
		Messages: []Message{
			{
				Role:    RoleUser,
				Content: "what is in this photo?",
				Images: []ImageAttachment{
					{MediaType: "image/webp", Base64Data: "UklGRg==", Filename: "photo.webp"},
				},
			},
		},
	})

	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Source *struct {
					Type      string `json:"type"`
					MediaType string `json:"media_type"`
					Data      string `json:"data"`
				} `json:"source"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Messages) != 1 || len(decoded.Messages[0].Content) != 2 {
		t.Fatalf("unexpected anthropic payload: %s", data)
	}
	blocks := decoded.Messages[0].Content
	if blocks[0].Type != "text" || blocks[0].Text != "what is in this photo?" {
		t.Fatalf("blocks[0] = %+v", blocks[0])
	}
	if blocks[1].Type != "image" || blocks[1].Source == nil ||
		blocks[1].Source.Type != "base64" || blocks[1].Source.MediaType != "image/webp" || blocks[1].Source.Data != "UklGRg==" {
		t.Fatalf("blocks[1] = %+v", blocks[1])
	}
}

func TestGeminiMultimodalEncoding(t *testing.T) {
	p := &geminiProvider{Model: "gemini-4-carbon"}
	body := p.buildRequestBody(&LLMRequest{
		Messages: []Message{
			{
				Role:    RoleUser,
				Content: "analyze screenshot",
				Images: []ImageAttachment{
					{MediaType: "image/png", Base64Data: "iVBORw0KGgo=", Filename: "screen.png"},
				},
			},
		},
	})

	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Contents []struct {
			Role  string `json:"role"`
			Parts []struct {
				Text       string `json:"text"`
				InlineData *struct {
					MimeType string `json:"mimeType"`
					Data     string `json:"data"`
				} `json:"inlineData"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Contents) != 1 || len(decoded.Contents[0].Parts) != 2 {
		t.Fatalf("unexpected gemini payload: %s", data)
	}
	parts := decoded.Contents[0].Parts
	if parts[0].Text != "analyze screenshot" {
		t.Fatalf("parts[0] = %+v", parts[0])
	}
	if parts[1].InlineData == nil || parts[1].InlineData.MimeType != "image/png" || parts[1].InlineData.Data != "iVBORw0KGgo=" {
		t.Fatalf("parts[1] = %+v", parts[1])
	}
}

func TestMessageImagesOmittedFromJSON(t *testing.T) {
	raw, err := json.Marshal(Message{
		Role:    RoleUser,
		Content: "hello",
		Images:  []ImageAttachment{{MediaType: "image/png", Base64Data: "SECRET_IMAGE_BYTES"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "SECRET_IMAGE_BYTES") || strings.Contains(string(raw), "Images") {
		t.Fatalf("Message JSON leaked Images: %s", raw)
	}
}
