package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestFaceModelsStrictSchemas(t *testing.T) {
	for _, tc := range []struct {
		typ, payload string
		valid        bool
	}{
		{TypeFaceProviderUpsert, `{"request_id":"1","name":"openai","adapter":"openai","base_url":"https://api.example/v1","api_key":"new-key"}`, true},
		{TypeFaceProviderUpsert, `{"request_id":"1","name":"openai","adapter":"openai","base_url":"https://api.example/v1","api_key":"new-key","clear_api_key":true}`, false},
		{TypeFaceProviderUpsert, `{"request_id":"1","name":"openai","adapter":"openai","base_url":"https://key@api.example/v1"}`, false},
		{TypeFaceProviderUpsert, `{"request_id":"1","name":"openai","adapter":"scripted","base_url":"https://api.example/v1"}`, false},
		{TypeFaceConversationSettingsSet, `{"request_id":"1","conversation_id":"c","model_id":"","reasoning_effort":"","context_window":0}`, true},
		{TypeFaceConversationSettingsSet, `{"request_id":"1","conversation_id":"c","context_window":-1}`, false},
		{TypeFaceConversationSettingsSet, `{"request_id":"1","conversation_id":"c","reasoning_effort":"largest"}`, false},
		{TypeFaceConversationSettingsSet, `{"request_id":"1","conversation_id":"c","context_window":5,"other":1}`, false},
		{TypeFaceChatDelta, `{"request_id":"1","conversation_id":"c","kind":"thinking","response_index":1,"seq":1,"offset":0,"delta":"思"}`, true},
		{TypeFaceChatDelta, `{"request_id":"1","conversation_id":"c","kind":"hidden","response_index":1,"seq":1,"offset":0,"delta":"思"}`, false},
	} {
		err := ValidateFacePayload(tc.typ, json.RawMessage(tc.payload))
		if (err == nil) != tc.valid {
			t.Errorf("%s %s: %v", tc.typ, tc.payload, err)
		}
	}
	result := json.RawMessage(`{"name":"openai","adapter":"openai","base_url":"https://api.example/v1","api_key_set":true,"updated_at":"2026-12-08T00:00:00Z"}`)
	if err := ValidateFaceResultData(FaceOperationProviderUpsert, result); err != nil {
		t.Fatal(err)
	}
	result = append(append(json.RawMessage(nil), result[:len(result)-1]...), []byte(`,"api_key":"unexpected"}`)...)
	if err := ValidateFaceResultData(FaceOperationProviderUpsert, result); err == nil {
		t.Fatal("provider view accepted a plaintext key")
	}
}

func TestFaceModelOptions(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		valid        bool
	}{
		{"legacy", "", true},
		{"new fields", `,"default_reasoning_effort":"max","context_window_options":[64,32,100]`, true},
		{"null effort", `,"default_reasoning_effort":null`, false},
		{"null tiers", `,"context_window_options":null`, false},
		{"invalid effort", `,"default_reasoning_effort":"extreme"`, false},
		{"unlisted effort", `,"default_reasoning_effort":"low"`, false},
		{"duplicate tier", `,"context_window_options":[32,32]`, false},
		{"zero tier", `,"context_window_options":[0]`, false},
		{"fractional tier", `,"context_window_options":[1.5]`, false},
		{"oversized tier", `,"context_window_options":[101]`, false},
		{"too many tiers", `,"context_window_options":[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common := `"id":"m","name":"Model","provider":"p","context_window":100,"supports_reasoning":true,"reasoning_levels":["max"]` + tc.fields
			command := json.RawMessage(`{"request_id":"r",` + common + `}`)
			result := json.RawMessage(`{"capabilities":[],"max_tokens":0,"temperature":0,"is_default":true,` + common + `}`)
			if err := ValidateFacePayload(TypeFaceModelUpsert, command); (err == nil) != tc.valid {
				t.Errorf("command: %v", err)
			}
			if err := ValidateFaceResultData(FaceOperationModelUpsert, result); (err == nil) != tc.valid {
				t.Errorf("result: %v", err)
			}
			catalog := json.RawMessage(`{"providers":[],"models":[` + string(result) + `],"default_model_id":"m","can_manage":true}`)
			if err := ValidateFaceResultData(FaceOperationModelList, catalog); (err == nil) != tc.valid {
				t.Errorf("catalog: %v", err)
			}
		})
	}
	for _, payload := range []string{
		`{"request_id":"r","id":"m","name":"Model","provider":"p","default_reasoning_effort":"max"}`,
		`{"request_id":"r","id":"m","name":"Model","provider":"p","supports_reasoning":false,"default_reasoning_effort":"none"}`,
	} {
		if err := ValidateFacePayload(TypeFaceModelUpsert, json.RawMessage(payload)); err == nil {
			t.Errorf("accepted default effort without reasoning support: %s", payload)
		}
	}
	if err := ValidateFacePayload(TypeFaceModelUpsert, json.RawMessage(
		`{"request_id":"r","id":"m","name":"Model","provider":"p","supports_reasoning":true,"default_reasoning_effort":"max","context_window_options":[100]}`,
	)); err != nil {
		t.Fatal(err)
	}
	if err := ValidateFacePayload(TypeFaceConversationSettingsSet, json.RawMessage(
		`{"request_id":"r","conversation_id":"c","reasoning_effort":"max"}`,
	)); err != nil {
		t.Fatal(err)
	}
}

// TestFaceProviderModelsCommand 覆盖实时发现命令及操作注册的严格校验。
func TestFaceProviderModelsCommand(t *testing.T) {
	if !IsFaceCommandType(TypeFaceProviderModels) {
		t.Fatal("provider discovery is not registered as a command")
	}
	accepted := json.RawMessage(`{"request_id":"discover","operation":"provider.models"}`)
	if err := ValidateFacePayload(TypeFaceAccepted, accepted); err != nil {
		t.Fatal(err)
	}
	if err := ValidateFacePayload(TypeFaceProviderModels, json.RawMessage(`{"request_id":"discover","name":"my-provider"}`)); err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{
		`{"name":"my-provider"}`,
		`{"request_id":"discover"}`,
		`{"request_id":"discover","name":""}`,
		`{"request_id":"discover","name":" my-provider"}`,
		`{"request_id":"discover","name":"my\u0085provider"}`,
		`{"request_id":"discover","name":"` + strings.Repeat("模", 86) + `"}`,
		`{"request_id":"discover","name":"my-provider","api_key":"unexpected"}`,
	} {
		if err := ValidateFacePayload(TypeFaceProviderModels, json.RawMessage(payload)); err == nil {
			t.Errorf("accepted invalid discovery command %s", payload)
		}
	}
}

// TestFaceProviderModelsResult 覆盖实时发现结果的模型字段及数量上限。
func TestFaceProviderModelsResult(t *testing.T) {
	const model = `{"id":"m","name":"m","display_name":"Model","provider":"p","context_window":100,"max_tokens":10,"supports_reasoning":true}`
	const options = `,"context_window_options":[50,100],"long_context_threshold":80,"reasoning_levels":["low","high"],"default_reasoning_effort":"high","doc_url":"https://example.com/models/m","already_configured":true}`
	result := func(models ...string) string {
		return `{"provider":"p","models":[` + strings.Join(models, ",") + `]}`
	}
	models := make([]string, MaxFaceProviderDiscoveredModels+1)
	for i := range models {
		models[i] = strings.Replace(model, `"id":"m"`, fmt.Sprintf(`"id":"m-%d"`, i), 1)
	}
	for _, tc := range []struct {
		name, payload string
		valid         bool
	}{
		{"empty list", result(), true},
		{"model", result(model), true},
		{"options", result(strings.TrimSuffix(model, "}") + options), true},
		{"maximum models", result(models[:MaxFaceProviderDiscoveredModels]...), true},
		{"too many models", result(models...), false},
		{"missing provider", `{"models":[]}`, false},
		{"invalid provider", `{"provider":"p ","models":[]}`, false},
		{"missing models", `{"provider":"p"}`, false},
		{"null models", `{"provider":"p","models":null}`, false},
		{"null model", result(`null`), false},
		{"unknown result field", `{"provider":"p","models":[],"api_key":"unexpected"}`, false},
		{"unknown model field", result(strings.TrimSuffix(model, "}") + `,"api_key":"unexpected"}`), false},
		{"duplicate ID", result(model, model), false},
		{"provider mismatch", result(strings.Replace(model, `"provider":"p"`, `"provider":"other"`, 1)), false},
		{"invalid display name", result(strings.Replace(model, `"display_name":"Model"`, `"display_name":"Model\u0000"`, 1)), false},
		{"missing context window", result(strings.Replace(model, `"context_window":100,`, "", 1)), false},
		{"missing max tokens", result(strings.Replace(model, `"max_tokens":10,`, "", 1)), false},
		{"missing reasoning support", result(strings.Replace(model, `,"supports_reasoning":true`, "", 1)), false},
		{"null context window", result(strings.Replace(model, `"context_window":100`, `"context_window":null`, 1)), false},
		{"null max tokens", result(strings.Replace(model, `"max_tokens":10`, `"max_tokens":null`, 1)), false},
		{"null reasoning support", result(strings.Replace(model, `"supports_reasoning":true`, `"supports_reasoning":null`, 1)), false},
		{"oversized context window", result(strings.Replace(model, `"context_window":100`, `"context_window":9007199254740992`, 1)), false},
		{"oversized max tokens", result(strings.Replace(model, `"max_tokens":10`, `"max_tokens":9007199254740992`, 1)), false},
		{"invalid threshold", result(strings.TrimSuffix(model, "}") + `,"long_context_threshold":-1}`), false},
		{"null threshold", result(strings.TrimSuffix(model, "}") + `,"long_context_threshold":null}`), false},
		{"invalid reasoning level", result(strings.TrimSuffix(model, "}") + `,"reasoning_levels":["extreme"]}`), false},
		{"null reasoning levels", result(strings.TrimSuffix(model, "}") + `,"reasoning_levels":null}`), false},
		{"null effort", result(strings.TrimSuffix(model, "}") + `,"default_reasoning_effort":null}`), false},
		{"null tiers", result(strings.TrimSuffix(model, "}") + `,"context_window_options":null}`), false},
		{"null doc URL", result(strings.TrimSuffix(model, "}") + `,"doc_url":null}`), false},
		{"null configured status", result(strings.TrimSuffix(model, "}") + `,"already_configured":null}`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateFaceResultData(FaceOperationProviderModels, json.RawMessage(tc.payload)); (err == nil) != tc.valid {
				t.Errorf("valid=%t, got error %v", tc.valid, err)
			}
		})
	}
}
