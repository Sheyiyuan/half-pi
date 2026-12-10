package protocol

import (
	"encoding/json"
	"testing"
	"time"
)

func TestFaceWorkspaceCommandAndResultValidation(t *testing.T) {
	for _, tt := range []struct {
		name, typ, payload string
		valid              bool
	}{
		{"project list", TypeFaceProjectList, `{"request_id":"r"}`, true},
		{"project list requires ID", TypeFaceProjectList, `{}`, false},
		{"project upsert", TypeFaceProjectUpsert, `{"request_id":"r","name":"Project","workspaces":[{"hand_id":"a","work_dir":"/x"},{"hand_id":"a","work_dir":"/y"}]}`, true},
		{"duplicate workspace", TypeFaceProjectUpsert, `{"request_id":"r","name":"Project","workspaces":[{"hand_id":"a","work_dir":"/x"},{"hand_id":"a","work_dir":"/x"}]}`, false},
		{"blank name", TypeFaceProjectUpsert, `{"request_id":"r","name":"  ","workspaces":[]}`, false},
		{"invalid default mode", TypeFaceProjectUpsert, `{"request_id":"r","name":"Project","workspaces":[],"default_mode":"trust"}`, false},
		{"project delete", TypeFaceProjectDelete, `{"request_id":"r","id":"p"}`, true},
		{"missing delete ID", TypeFaceProjectDelete, `{"request_id":"r"}`, false},
		{"settings get", TypeFaceSettingsGet, `{"request_id":"r"}`, true},
		{"settings set mode", TypeFaceSettingsSet, `{"request_id":"r","default_mode":"review"}`, true},
		{"settings set review model", TypeFaceSettingsSet, `{"request_id":"r","review_model_id":"review-model"}`, true},
		{"settings clear review model", TypeFaceSettingsSet, `{"request_id":"r","review_model_id":""}`, true},
		{"settings set both", TypeFaceSettingsSet, `{"request_id":"r","default_mode":"strict","review_model_id":"review-model"}`, true},
		{"settings reject empty patch", TypeFaceSettingsSet, `{"request_id":"r"}`, false},
		{"settings reject mode alias", TypeFaceSettingsSet, `{"request_id":"r","default_mode":"trust"}`, false},
		{"settings reject empty mode", TypeFaceSettingsSet, `{"request_id":"r","default_mode":""}`, false},
		{"settings reject invalid review model", TypeFaceSettingsSet, `{"request_id":"r","review_model_id":" bad"}`, false},
		{"settings set requires ID", TypeFaceSettingsSet, `{"review_model_id":"review-model"}`, false},
		{"conversation mode only", TypeFaceConversationSettingsSet, `{"request_id":"r","conversation_id":"c","mode":"strict"}`, true},
		{"conversation set project only", TypeFaceConversationSettingsSet, `{"request_id":"r","conversation_id":"c","project_id":"p"}`, true},
		{"conversation clear project", TypeFaceConversationSettingsSet, `{"request_id":"r","conversation_id":"c","project_id":""}`, true},
		{"conversation set active_workspace_dir", TypeFaceConversationSettingsSet, `{"request_id":"r","conversation_id":"c","active_workspace_dir":"/workspace/sub"}`, true},
		{"conversation clear active_workspace_dir", TypeFaceConversationSettingsSet, `{"request_id":"r","conversation_id":"c","active_workspace_dir":""}`, true},
		{"conversation rejects whitespace active_workspace_dir", TypeFaceConversationSettingsSet, `{"request_id":"r","conversation_id":"c","active_workspace_dir":"   "}`, false},
		{"conversation rejects control char active_workspace_dir", TypeFaceConversationSettingsSet, "{\"request_id\":\"r\",\"conversation_id\":\"c\",\"active_workspace_dir\":\"/a\\nb\"}", false},
		{"conversation rejects mode alias", TypeFaceConversationSettingsSet, `{"request_id":"r","conversation_id":"c","mode":"ai_review"}`, false},
		{"conversation rejects empty mode", TypeFaceConversationSettingsSet, `{"request_id":"r","conversation_id":"c","mode":""}`, false},
		{"conversation rejects empty patch", TypeFaceConversationSettingsSet, `{"request_id":"r","conversation_id":"c"}`, false},
		{"create rejects bad project ID", TypeFaceConversationCreate, `{"request_id":"r","project_id":" bad"}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if !IsFaceCommandType(tt.typ) {
				t.Fatalf("%s is not registered", tt.typ)
			}
			if err := ValidateFacePayload(tt.typ, json.RawMessage(tt.payload)); (err == nil) != tt.valid {
				t.Fatalf("validation error = %v, valid = %v", err, tt.valid)
			}
		})
	}
	for _, tt := range []struct {
		op        FaceOperation
		good, bad string
	}{
		{FaceOperationProjectList, `{"projects":[]}`, `{"projects":null}`},
		{FaceOperationProjectUpsert, `{"id":"p","name":"P","workspaces":[],"created_at":"2026-12-09T00:00:00Z","updated_at":"2026-12-09T00:00:00Z"}`, `{"id":"p","name":"P","workspaces":[]}`},
		{FaceOperationProjectDelete, `{}`, `null`},
		{FaceOperationSettingsGet, `{"default_mode":"normal","can_manage":false}`, `{"default_mode":"normal"}`},
		{FaceOperationSettingsSet, `{"default_mode":"review","can_manage":true}`, `{"default_mode":"invalid","can_manage":true}`},
		{FaceOperationConversationSettingsSet, `{"model_id":"","reasoning_effort":"","context_window":0,"mode":"strict","project_id":"p"}`, `{"model_id":"","reasoning_effort":"","context_window":0,"project_id":" bad"}`},
	} {
		if !validFaceOperation(tt.op) || ValidateFaceResultData(tt.op, json.RawMessage(tt.good)) != nil ||
			ValidateFaceResultData(tt.op, json.RawMessage(tt.bad)) == nil {
			t.Errorf("unexpected result validation for %s", tt.op)
		}
	}
}

func TestFaceSettingsReviewModelResultValidation(t *testing.T) {
	for _, op := range []FaceOperation{FaceOperationSettingsGet, FaceOperationSettingsSet} {
		t.Run(string(op), func(t *testing.T) {
			for _, tc := range []struct {
				name, data string
				valid      bool
			}{
				{"omitted", `{"default_mode":"normal","can_manage":false}`, true},
				{"configured", `{"default_mode":"review","review_model_id":"review-model","can_manage":true}`, true},
				{"empty", `{"default_mode":"review","review_model_id":"","can_manage":true}`, true},
				{"invalid", `{"default_mode":"review","review_model_id":" bad","can_manage":true}`, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					if err := ValidateFaceResultData(op, json.RawMessage(tc.data)); (err == nil) != tc.valid {
						t.Fatalf("validation error = %v, valid = %v", err, tc.valid)
					}
				})
			}
		})
	}
}

func TestFaceOfficialPresetsValidation(t *testing.T) {
	catalog := FaceModelListResult{
		Providers: []FaceProviderView{}, Models: []FaceModelView{},
		Presets: &FaceOfficialCatalog{UpdatedAt: "2026-12-09",
			Providers: []FaceOfficialProviderPreset{{Name: "p", DisplayName: "Provider", Adapter: "openai", BaseURL: "https://api.example.test", EnvKey: "LLM_P_API_KEY"}},
			Models: []FaceOfficialModelPreset{{ID: "m", Name: "m", DisplayName: "Model", Provider: "p", ContextWindow: 200, MaxTokens: 20,
				ContextWindowOptions: []int{100, 200}, SupportsReasoning: true, ReasoningLevels: []string{"low", "high"}, DefaultReasoningEffort: "high"}},
		},
	}
	for _, tt := range []struct {
		name  string
		edit  func(*FaceModelListResult)
		valid bool
	}{
		{"valid", func(*FaceModelListResult) {}, true},
		{"omitted", func(v *FaceModelListResult) { v.Presets = nil }, true},
		{"empty date", func(v *FaceModelListResult) { v.Presets.UpdatedAt = "" }, false},
		{"nil providers", func(v *FaceModelListResult) { v.Presets.Providers = nil }, false},
		{"nil models", func(v *FaceModelListResult) { v.Presets.Models = nil }, false},
		{"invalid adapter", func(v *FaceModelListResult) { v.Presets.Providers[0].Adapter = "scripted" }, false},
		{"invalid URL", func(v *FaceModelListResult) { v.Presets.Providers[0].BaseURL = "file:///tmp" }, false},
		{"invalid threshold", func(v *FaceModelListResult) { v.Presets.Models[0].LongContextThreshold = -1 }, false},
		{"invalid window", func(v *FaceModelListResult) { v.Presets.Models[0].ContextWindowOptions = []int{300} }, false},
		{"invalid effort", func(v *FaceModelListResult) { v.Presets.Models[0].DefaultReasoningEffort = "max" }, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v := catalog
			presets := *catalog.Presets
			presets.Providers = append([]FaceOfficialProviderPreset(nil), catalog.Presets.Providers...)
			presets.Models = append([]FaceOfficialModelPreset(nil), catalog.Presets.Models...)
			v.Presets = &presets
			tt.edit(&v)
			data, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			if err := ValidateFaceResultData(FaceOperationModelList, data); (err == nil) != tt.valid {
				t.Fatalf("validation error = %v, valid = %v", err, tt.valid)
			}
		})
	}
}

func TestFaceUsageEventAndSnapshotValidation(t *testing.T) {
	turn := FaceUsage{InputTokens: 10, CacheReadTokens: 5, CacheWriteTokens: 2, OutputTokens: 4, ContextWindow: 100}
	snapshot := FaceSnapshot{RequestID: "s", Snapshot: ConversationSnapshot{
		ConversationID: "c", Name: "C", Mode: "normal", SnapshotVersion: 2, Messages: []FaceMessage{},
		PendingChats: []ChatSummary{}, PendingApprovals: []ApprovalSummary{}, ActiveRuns: []RemoteRunSummary{}, Tasks: []TaskSummary{},
	}}
	event := FaceEvent{EventSeq: 1, ConversationID: "c", RequestID: "r", Type: FaceEventChatUsage,
		Source: "chat", Level: FaceEventLevelInfo, Message: "usage", Timestamp: time.Now()}
	check := func(typ string, payload any, valid bool) {
		t.Helper()
		bytes, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateFacePayload(typ, bytes); (err == nil) != valid {
			t.Fatalf("%s validation error = %v, valid = %v", typ, err, valid)
		}
	}
	for _, feature := range []FaceFeature{FaceFeatureChatUsage, FaceFeatureProjects, FaceFeatureSettings} {
		if !validFaceFeature(feature) {
			t.Errorf("feature %q is not registered", feature)
		}
	}
	check(TypeFaceSnapshot, snapshot, true)
	for _, tc := range []struct {
		update              func(*ChatUsageEventData)
		eventOK, snapshotOK bool
	}{
		{func(*ChatUsageEventData) {}, true, true},
		{func(v *ChatUsageEventData) { v.RequestID = "wrong" }, false, true},
		{func(v *ChatUsageEventData) { v.Turn.OutputTokens = -1 }, false, false},
		{func(v *ChatUsageEventData) { v.Turn.CacheWriteTokens = 6 }, false, false},
		{func(v *ChatUsageEventData) { v.Cumulative.InputTokens = 9 }, false, false},
		{func(v *ChatUsageEventData) { v.Turns = -1 }, false, false},
	} {
		data := ChatUsageEventData{RequestID: "r", Turn: turn, Cumulative: turn, Turns: 1, ContextWindow: 100}
		tc.update(&data)
		var err error
		event.Data, err = json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		check(TypeFaceEvent, event, tc.eventOK)
		snapshot.Snapshot.Usage = &FaceSessionUsage{LastTurn: data.Turn, Cumulative: data.Cumulative, Turns: data.Turns}
		check(TypeFaceSnapshot, snapshot, tc.snapshotOK)
	}
}
