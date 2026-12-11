package facehttp

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestOpenAPIFaceAuthentication(t *testing.T) {
	var spec struct {
		Components struct {
			SecuritySchemes map[string]struct {
				Type   string `json:"type"`
				Scheme string `json:"scheme"`
			} `json:"securitySchemes"`
		} `json:"components"`
		Security []map[string][]string `json:"security"`
		Paths    map[string]map[string]struct {
			Security json.RawMessage `json:"security"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(OpenAPI(), &spec); err != nil {
		t.Fatal(err)
	}
	if len(spec.Security) != 2 {
		t.Fatalf("expected two authentication alternatives, got %v", spec.Security)
	}
	for i, want := range []struct{ name, scheme string }{{"faceBearer", "bearer"}, {"faceBasic", "basic"}} {
		scheme := spec.Components.SecuritySchemes[want.name]
		if scheme.Type != "http" || scheme.Scheme != want.scheme || len(spec.Security[i]) != 1 || spec.Security[i][want.name] == nil {
			t.Fatalf("incorrect %s authentication contract: %+v", want.name, scheme)
		}
	}
	for path, methods := range spec.Paths {
		for method, operation := range methods {
			if path == OpenAPIPath {
				if string(operation.Security) != "[]" {
					t.Fatalf("OpenAPI endpoint must be public, got %s", operation.Security)
				}
			} else if operation.Security != nil {
				t.Fatalf("%s %s should inherit Face authentication, got %s", method, path, operation.Security)
			}
		}
	}
}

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
		protocol.TypeFaceSettingsSet:        protocol.FaceFeatureSettings,
		protocol.TypeFaceHandCredentialList: protocol.FaceFeatureHandsManage,
		protocol.TypeFaceHandAdd:            protocol.FaceFeatureHandsManage,
		protocol.TypeFaceHandRemove:         protocol.FaceFeatureHandsManage,
		protocol.TypeFaceSecretList:         protocol.FaceFeatureSecrets,
		protocol.TypeFaceSecretUpsert:       protocol.FaceFeatureSecrets,
		protocol.TypeFaceSecretVerify:       protocol.FaceFeatureSecrets,
		protocol.TypeFaceSecretDelete:       protocol.FaceFeatureSecrets,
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

func TestOpenAPIArtifacts(t *testing.T) {
	type schema struct {
		Type       string            `json:"type"`
		Format     string            `json:"format"`
		Properties map[string]schema `json:"properties"`
		Required   []string          `json:"required"`
		Items      *schema           `json:"items"`
		Unique     bool              `json:"uniqueItems"`
		MaxItems   int               `json:"maxItems"`
		MaxLength  int               `json:"maxLength"`
		Pattern    string            `json:"pattern"`
	}
	type media struct {
		Schema schema            `json:"schema"`
		Events map[string]schema `json:"x-face-event-data"`
	}
	type content struct {
		Content map[string]media  `json:"content"`
		Headers map[string]schema `json:"headers"`
	}
	type parameter struct {
		Name string `json:"name"`
		In   string `json:"in"`
	}
	type operation struct {
		Feature    protocol.FaceFeature `json:"x-face-feature"`
		Scope      protocol.FaceScope   `json:"x-face-scope"`
		Scopes     []protocol.FaceScope `json:"x-face-scopes"`
		Parameters []parameter          `json:"parameters"`
		Request    content              `json:"requestBody"`
		Result     schema               `json:"x-face-result-data"`
		Responses  map[string]content   `json:"responses"`
	}
	var spec struct {
		Paths map[string]map[string]operation `json:"paths"`
	}
	if err := json.Unmarshal(OpenAPI(), &spec); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		command        string
		resultProperty string
	}{
		{protocol.TypeFaceArtifactList, "artifacts"},
		{protocol.TypeFaceArtifactGet, "artifact"},
		{protocol.TypeFaceArtifactDelete, "artifact_id"},
	} {
		path, ok := CommandPath(test.command)
		post := spec.Paths[path]["post"]
		if !ok || post.Feature != protocol.FaceFeatureArtifacts || post.Scope != protocol.FaceScopeSessionsRead {
			t.Fatalf("artifact command has incorrect feature or scope: %s", test.command)
		}
		request := post.Request.Content["application/json"].Schema
		if !slices.Contains(request.Required, "conversation_id") || !slices.Contains(request.Required, "request_id") ||
			!slices.Contains(post.Result.Required, test.resultProperty) {
			t.Fatalf("incorrect command schema for %s: request=%+v result=%+v", test.command, request, post.Result)
		}
	}
	path, _ := CommandPath(protocol.TypeFaceCapabilitiesGet)
	limits := spec.Paths[path]["post"].Result.Properties["limits"]
	if limits.Properties["max_artifact_bytes"].Type != "integer" || slices.Contains(limits.Required, "max_artifact_bytes") {
		t.Fatalf("wrong OpenAPI artifact limit schema: %+v", limits)
	}
	download := spec.Paths[ArtifactDownloadPattern]["get"]
	partial := download.Responses["206"]
	if download.Feature != protocol.FaceFeatureArtifacts || download.Scope != protocol.FaceScopeSessionsRead ||
		download.Responses["200"].Content["application/octet-stream"].Schema.Format != "binary" ||
		partial.Content["image/png"].Schema.Format != "binary" {
		t.Fatalf("incorrect authenticated binary download contract: %+v", download)
	}
	for _, header := range []string{"Content-Disposition", "Content-Range", "ETag", "X-Artifact-SHA256"} {
		if _, ok := partial.Headers[header]; !ok {
			t.Errorf("artifact download is missing %s header", header)
		}
	}
	upload := spec.Paths[ArtifactUploadPath]["post"]
	if upload.Feature != protocol.FaceFeatureArtifacts || !slices.Equal(upload.Scopes, []protocol.FaceScope{protocol.FaceScopeChat, protocol.FaceScopeSessionsWrite}) ||
		upload.Request.Content["application/octet-stream"].Schema.Format != "binary" {
		t.Fatalf("incorrect authenticated binary upload contract: %+v", upload)
	}
	for _, header := range []string{ArtifactConversationIDHeader, ArtifactFilenameHeader} {
		if !slices.Contains(upload.Parameters, parameter{Name: header, In: "header"}) {
			t.Errorf("artifact upload is missing %s header", header)
		}
	}
	form := upload.Request.Content["multipart/form-data"].Schema
	if !slices.Contains(form.Required, "conversation_id") || !slices.Contains(form.Required, "file") ||
		form.Properties["conversation_id"].Type != "string" || form.Properties["file"].Format != "binary" {
		t.Fatalf("incorrect artifact upload multipart schema: %+v", form)
	}
	response := upload.Responses["201"].Content["application/json"].Schema
	for _, required := range []string{"artifact_id", "direction", "conversation_id", "size_bytes", "sha256"} {
		if !slices.Contains(response.Required, required) {
			t.Errorf("artifact upload result does not require %s", required)
		}
	}
	chatPath, _ := CommandPath(protocol.TypeFaceChat)
	chat := spec.Paths[chatPath]["post"].Request.Content["application/json"].Schema
	attachments := chat.Properties["artifact_ids"]
	if slices.Contains(chat.Required, "artifact_ids") || attachments.Type != "array" || !attachments.Unique ||
		attachments.MaxItems != protocol.MaxFaceChatArtifactIDs || attachments.Items == nil ||
		attachments.Items.MaxLength != protocol.MaxArtifactIDBytes || attachments.Items.Pattern == "" {
		t.Fatalf("incorrect Chat artifact_ids schema: %+v", attachments)
	}
	events := spec.Paths[EventsPath]["get"].Responses["200"].Content[EventStreamContentType].Events
	ready := events[string(protocol.FaceEventArtifactReady)]
	if !slices.Contains(ready.Required, "artifact_id") || !slices.Contains(ready.Required, "conversation_id") ||
		ready.Properties["created_at"].Format != "date-time" || ready.Properties["previewable"].Type != "boolean" {
		t.Fatalf("incorrect artifact.ready event schema: %+v", ready)
	}
}

func TestOpenAPIHandSandboxSchema(t *testing.T) {
	type schema struct {
		Type       string            `json:"type"`
		Enum       []string          `json:"enum"`
		Properties map[string]schema `json:"properties"`
		Required   []string          `json:"required"`
		Items      *schema           `json:"items"`
	}
	var spec struct {
		Paths map[string]struct {
			Post struct {
				Result schema `json:"x-face-result-data"`
			} `json:"post"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(OpenAPI(), &spec); err != nil {
		t.Fatal(err)
	}

	listPath, ok := CommandPath(protocol.TypeFaceHandList)
	if !ok {
		t.Fatal("missing hand.list path")
	}
	handItem := spec.Paths[listPath].Post.Result.Properties["hands"].Items
	if handItem == nil {
		t.Fatalf("missing hands items schema in hand.list")
	}
	sb := handItem.Properties["sandbox"]
	if slices.Contains(handItem.Required, "sandbox") {
		t.Fatalf("sandbox must be optional on HandSummary")
	}
	if sb.Type != "object" || sb.Properties["mode"].Type != "string" || sb.Properties["backend"].Type != "string" ||
		sb.Properties["allow_network"].Type != "boolean" || sb.Properties["available"].Type != "boolean" {
		t.Fatalf("unexpected sandbox schema: %+v", sb)
	}
	if !slices.Equal(sb.Properties["mode"].Enum, []string{"auto", "read-only", "workspace-write", "danger-full-access"}) {
		t.Fatalf("unexpected sandbox mode enum: %v", sb.Properties["mode"].Enum)
	}
	if !slices.Equal(sb.Properties["backend"].Enum, []string{"bwrap", "seatbelt", "none"}) {
		t.Fatalf("unexpected sandbox backend enum: %v", sb.Properties["backend"].Enum)
	}

	getPath, ok := CommandPath(protocol.TypeFaceHandGet)
	if !ok {
		t.Fatal("missing hand.get path")
	}
	if spec.Paths[getPath].Post.Result.Properties["hand"].Properties["sandbox"].Type != "object" {
		t.Fatalf("missing sandbox schema on hand.get")
	}
}
