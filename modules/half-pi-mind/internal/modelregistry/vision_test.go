package modelregistry

import (
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestSupportsVisionDetection(t *testing.T) {
	cases := []struct {
		name  string
		model protocol.FaceModelView
		want  bool
	}{
		{
			name:  "explicit vision capability on custom model",
			model: protocol.FaceModelView{ID: "my-custom", Name: "my-custom", Capabilities: []string{"tools", "vision"}},
			want:  true,
		},
		{
			name:  "explicit non-vision capabilities override known family",
			model: protocol.FaceModelView{ID: "gpt-4o", Name: "gpt-4o", Capabilities: []string{"tools"}},
			want:  false,
		},
		{
			name:  "claude 5 inferred",
			model: protocol.FaceModelView{ID: "claude-sonnet-5-5", Name: "claude-sonnet-5-5"},
			want:  true,
		},
		{
			name:  "gpt-4o inferred",
			model: protocol.FaceModelView{ID: "gpt-4o", Name: "gpt-4o"},
			want:  true,
		},
		{
			name:  "gemini inferred",
			model: protocol.FaceModelView{ID: "gemini-4-carbon", Name: "gemini-4-carbon"},
			want:  true,
		},
		{
			name:  "deepseek v4 inferred",
			model: protocol.FaceModelView{ID: "deepseek-v4-pro", Name: "deepseek-v4-pro"},
			want:  true,
		},
		{
			name:  "deepseek flash inferred",
			model: protocol.FaceModelView{ID: "deepseek-flash", Name: "deepseek-flash"},
			want:  true,
		},
		{
			name:  "prefixed openrouter model inferred",
			model: protocol.FaceModelView{ID: "anthropic/claude-sonnet-4-5", Name: "anthropic/claude-sonnet-4-5"},
			want:  true,
		},
		{
			name:  "deepseek-chat text only",
			model: protocol.FaceModelView{ID: "deepseek-chat", Name: "deepseek-chat"},
			want:  false,
		},
		{
			name:  "unknown model text only",
			model: protocol.FaceModelView{ID: "local-llama-text", Name: "local-llama-text"},
			want:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SupportsVision(tc.model); got != tc.want {
				t.Fatalf("SupportsVision(%+v) = %t, want %t", tc.model, got, tc.want)
			}
		})
	}
}

func TestRegistryResolvePropagatesSupportsVision(t *testing.T) {
	registry := newDiscoveryRegistry(t, []store.LLMProvider{
		{Name: "openai", Adapter: "openai", BaseURL: "https://api.openai.com/v1", APIKey: "fixture-key"},
	}, []protocol.FaceModelView{
		{ID: "vision-explicit", Name: "custom-v", Provider: "openai", Capabilities: []string{"vision"}, IsDefault: true},
		{ID: "text-only", Name: "custom-t", Provider: "openai", Capabilities: []string{"tools"}},
	})

	visionResolved, err := registry.ResolveModel(t.Context(), "vision-explicit")
	if err != nil {
		t.Fatal(err)
	}
	if !visionResolved.SupportsVision {
		t.Fatal("expected SupportsVision=true for vision-explicit")
	}

	textResolved, err := registry.ResolveModel(t.Context(), "text-only")
	if err != nil {
		t.Fatal(err)
	}
	if textResolved.SupportsVision {
		t.Fatal("expected SupportsVision=false for text-only")
	}
}
