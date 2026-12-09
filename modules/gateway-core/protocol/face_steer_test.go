package protocol

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestFaceChatSteerContract 验证插话命令、结果和事件的协议边界。
func TestFaceChatSteerContract(t *testing.T) {
	marshal := func(value any) json.RawMessage {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	request := FaceChatSteer{
		RequestID: "command", ConversationID: "conversation", SteerID: "steer", Content: "跟进",
	}
	if !IsFaceCommandType(TypeFaceChatSteer) || !validFaceFeature(FaceFeatureChatSteer) || !validFaceOperation(FaceOperationChatSteer) {
		t.Fatal("Chat steer is missing from the protocol registry")
	}
	if err := ValidateFacePayload(TypeFaceChatSteer, marshal(request)); err != nil {
		t.Fatalf("valid steer request: %v", err)
	}
	for name, change := range map[string]func(*FaceChatSteer){
		"request":         func(v *FaceChatSteer) { v.RequestID = "" },
		"conversation":    func(v *FaceChatSteer) { v.ConversationID = "" },
		"blank ID":        func(v *FaceChatSteer) { v.SteerID = "  " },
		"long ID":         func(v *FaceChatSteer) { v.SteerID = strings.Repeat("界", 43) },
		"control ID":      func(v *FaceChatSteer) { v.SteerID = "steer\x7f" },
		"blank target":    func(v *FaceChatSteer) { v.TargetRequestID = "  " },
		"control target":  func(v *FaceChatSteer) { v.TargetRequestID = "chat\n" },
		"blank input":     func(v *FaceChatSteer) { v.Content = " \n" },
		"oversized input": func(v *FaceChatSteer) { v.Content = strings.Repeat("x", MaxFaceChatContentBytes+1) },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := request
			change(&invalid)
			if err := ValidateFacePayload(TypeFaceChatSteer, marshal(invalid)); err == nil {
				t.Fatal("invalid steer was accepted")
			}
		})
	}
	for _, invalid := range []json.RawMessage{
		[]byte(`{"request_id":"command","conversation_id":"conversation","steer_id":"steer","content":"x","unknown":1}`),
		[]byte("{\"request_id\":\"command\",\"conversation_id\":\"conversation\",\"steer_id\":\"steer\",\"content\":\"\xff\"}"),
	} {
		if err := ValidateFacePayload(TypeFaceChatSteer, invalid); err == nil {
			t.Fatal("malformed steer was accepted")
		}
	}

	result := FaceChatSteerResult{ConversationID: "conversation", TargetRequestID: "chat", SteerID: "steer", Accepted: true, Applied: true}
	if err := ValidateFaceResultData(FaceOperationChatSteer, marshal(result)); err != nil {
		t.Fatalf("valid steer result: %v", err)
	}
	result.Accepted = false
	if err := ValidateFaceResultData(FaceOperationChatSteer, marshal(result)); err == nil {
		t.Fatal("applied result requires acceptance")
	}
	if err := ValidateFaceResultData(FaceOperationChatSteer, []byte(`{"conversation_id":"c","target_request_id":"r","steer_id":"s"}`)); err == nil {
		t.Fatal("steer result must report acceptance")
	}

	at := time.Now().UTC()
	data := FaceChatSteered{ConversationID: "conversation", RequestID: "chat", SteerID: "steer", Content: "follow up",
		MessageSeq: 4, AppliedAt: at.Format(time.RFC3339Nano)}
	event := FaceEvent{EventSeq: 1, ConversationID: data.ConversationID, RequestID: data.RequestID,
		Type: FaceEventChatSteered, Source: "mind", Message: "Chat steer applied", Level: FaceEventLevelInfo, Timestamp: at, Data: marshal(data)}
	if err := ValidateFacePayload(TypeFaceEvent, marshal(event)); err != nil {
		t.Fatalf("valid steered event: %v", err)
	}
	for _, change := range []func(*FaceChatSteered){
		func(v *FaceChatSteered) { v.ConversationID = "other" },
		func(v *FaceChatSteered) { v.RequestID = "other" },
		func(v *FaceChatSteered) { v.SteerID = "\t" },
		func(v *FaceChatSteered) { v.Content = "" },
		func(v *FaceChatSteered) { v.MessageSeq = -1 },
		func(v *FaceChatSteered) { v.AppliedAt = "yesterday" },
		func(v *FaceChatSteered) { v.AppliedAt = "0001-01-01T00:00:00Z" },
	} {
		invalid := data
		change(&invalid)
		event.Data = marshal(invalid)
		if err := ValidateFacePayload(TypeFaceEvent, marshal(event)); err == nil {
			t.Fatalf("invalid steer event passed: %+v", invalid)
		}
	}
}
