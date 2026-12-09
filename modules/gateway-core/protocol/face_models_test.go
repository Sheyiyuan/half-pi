package protocol

import (
	"encoding/json"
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
