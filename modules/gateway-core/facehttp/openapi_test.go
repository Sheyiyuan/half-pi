package facehttp

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestOpenAPIWorkspaceCommands(t *testing.T) {
	var spec struct {
		Paths map[string]struct {
			Post struct {
				Feature     protocol.FaceFeature `json:"x-face-feature"`
				Result      json.RawMessage      `json:"x-face-result-data"`
				RequestBody json.RawMessage      `json:"requestBody"`
			} `json:"post"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(OpenAPI(), &spec); err != nil {
		t.Fatal(err)
	}
	for command, feature := range map[string]protocol.FaceFeature{
		protocol.TypeFaceChatSteer:   protocol.FaceFeatureChatSteer,
		protocol.TypeFaceProjectList: protocol.FaceFeatureProjects, protocol.TypeFaceProjectUpsert: protocol.FaceFeatureProjects,
		protocol.TypeFaceProjectDelete: protocol.FaceFeatureProjects, protocol.TypeFaceSettingsGet: protocol.FaceFeatureSettings,
		protocol.TypeFaceSettingsSet: protocol.FaceFeatureSettings,
	} {
		path, ok := CommandPath(command)
		post := spec.Paths[path].Post
		if !ok || post.Feature != feature || len(post.Result) == 0 || len(post.RequestBody) == 0 {
			t.Errorf("missing OpenAPI route or schema for %s", command)
		}
	}

	type schema struct {
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
		Required []string `json:"required"`
		AnyOf    []struct {
			Required []string `json:"required"`
		} `json:"anyOf"`
	}
	checkReviewModel := func(command string, payload schema) {
		t.Helper()
		if payload.Properties["review_model_id"].Type != "string" || slices.Contains(payload.Required, "review_model_id") {
			t.Errorf("%s schema should contain an optional string review_model_id: %+v", command, payload)
		}
	}
	for _, command := range []string{protocol.TypeFaceSettingsGet, protocol.TypeFaceSettingsSet} {
		path, _ := CommandPath(command)
		var result schema
		if err := json.Unmarshal(spec.Paths[path].Post.Result, &result); err != nil {
			t.Fatalf("%s result schema: %v", command, err)
		}
		checkReviewModel(command+" result", result)
	}
	path, _ := CommandPath(protocol.TypeFaceSettingsSet)
	var request struct {
		Content map[string]struct {
			Schema schema `json:"schema"`
		} `json:"content"`
	}
	if err := json.Unmarshal(spec.Paths[path].Post.RequestBody, &request); err != nil {
		t.Fatal(err)
	}
	patch := request.Content["application/json"].Schema
	checkReviewModel("settings.set request", patch)
	if patch.Properties["default_mode"].Type != "string" || !slices.Equal(patch.Required, []string{"request_id"}) {
		t.Errorf("settings.set request schema should allow partial updates: %+v", patch)
	}
	if len(patch.AnyOf) != 2 || !slices.Equal(patch.AnyOf[0].Required, []string{"default_mode"}) ||
		!slices.Equal(patch.AnyOf[1].Required, []string{"review_model_id"}) {
		t.Errorf("settings.set request schema should require at least one setting: %+v", patch.AnyOf)
	}
}

// TestOpenAPIProviderModels 验证实时发现的请求及嵌套结果都出现在模型功能契约中。
func TestOpenAPIProviderModels(t *testing.T) {
	type schema struct {
		Type                 string            `json:"type"`
		AdditionalProperties *bool             `json:"additionalProperties"`
		Properties           map[string]schema `json:"properties"`
		Required             []string          `json:"required"`
		Items                *schema           `json:"items"`
		MaxItems             int               `json:"maxItems"`
	}
	var spec struct {
		Paths map[string]struct {
			Post struct {
				Feature protocol.FaceFeature `json:"x-face-feature"`
				Result  schema               `json:"x-face-result-data"`
				Request struct {
					Content map[string]struct {
						Schema schema `json:"schema"`
					} `json:"content"`
				} `json:"requestBody"`
			} `json:"post"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(OpenAPI(), &spec); err != nil {
		t.Fatal(err)
	}
	path, ok := CommandPath(protocol.TypeFaceProviderModels)
	post := spec.Paths[path].Post
	if !ok || post.Feature != protocol.FaceFeatureModels {
		t.Fatalf("missing models.v1 discovery command at %q", path)
	}
	request := post.Request.Content["application/json"].Schema
	if request.Type != "object" || !slices.Equal(request.Required, []string{"request_id", "name"}) ||
		len(request.Properties) != 2 || request.Properties["request_id"].Type != "string" || request.Properties["name"].Type != "string" {
		t.Errorf("invalid provider discovery request schema: %+v", request)
	}
	result := post.Result
	if result.Type != "object" || !slices.Equal(result.Required, []string{"provider", "models"}) || result.Properties["provider"].Type != "string" {
		t.Errorf("invalid provider discovery result schema: %+v", result)
	}
	models := result.Properties["models"]
	if models.Type != "array" || models.MaxItems != protocol.MaxFaceProviderDiscoveredModels || models.Items == nil {
		t.Fatalf("invalid discovered models schema: %+v", models)
	}
	model := models.Items
	if model.Type != "object" || model.AdditionalProperties == nil || *model.AdditionalProperties ||
		!slices.Equal(model.Required, []string{"id", "name", "display_name", "provider", "context_window", "max_tokens", "supports_reasoning"}) ||
		model.Properties["already_configured"].Type != "boolean" || model.Properties["context_window_options"].MaxItems != 16 {
		t.Errorf("invalid discovered model schema: %+v", model)
	}
}

// TestOpenAPIChatSteeredEvent 验证事件的数据契约与 SSE 载荷同时发布。
func TestOpenAPIChatSteeredEvent(t *testing.T) {
	var spec struct {
		Paths map[string]struct {
			Get struct {
				Responses map[string]struct {
					Content map[string]struct {
						Events map[string]json.RawMessage `json:"x-sse-events"`
						Data   map[string]struct {
							Required []string `json:"required"`
						} `json:"x-face-event-data"`
					} `json:"content"`
				} `json:"responses"`
			} `json:"get"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(OpenAPI(), &spec); err != nil {
		t.Fatal(err)
	}
	stream := spec.Paths[EventsPath].Get.Responses["200"].Content[EventStreamContentType]
	if len(stream.Events[protocol.TypeFaceEvent]) == 0 {
		t.Fatal("missing domain event SSE envelope schema")
	}
	fields := stream.Data[string(protocol.FaceEventChatSteered)].Required
	if !slices.Equal(fields, []string{"conversation_id", "request_id", "steer_id", "content", "applied_at"}) {
		t.Fatalf("steered event required fields = %v", fields)
	}
}
