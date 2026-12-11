package protocol

import (
	"encoding/json"
	"testing"
)

func TestFaceHandsManageCommandsAndResults(t *testing.T) {
	if !validFaceScope(FaceScopeHandsManage) {
		t.Fatal("FaceScopeHandsManage should be valid")
	}
	if !validFaceFeature(FaceFeatureHandsManage) {
		t.Fatal("FaceFeatureHandsManage should be valid")
	}

	commandCases := []struct {
		name    string
		typ     string
		payload string
		valid   bool
	}{
		{"list valid", TypeFaceHandCredentialList, `{"request_id":"req-1"}`, true},
		{"list missing request_id", TypeFaceHandCredentialList, `{}`, false},
		{"list extra field", TypeFaceHandCredentialList, `{"request_id":"req-1","extra":1}`, false},
		{"add valid", TypeFaceHandAdd, `{"request_id":"req-2","label":"gpu-box"}`, true},
		{"add empty label", TypeFaceHandAdd, `{"request_id":"req-2","label":""}`, false},
		{"add whitespace label", TypeFaceHandAdd, `{"request_id":"req-2","label":"   "}`, false},
		{"add missing request_id", TypeFaceHandAdd, `{"label":"gpu-box"}`, false},
		{"remove by id", TypeFaceHandRemove, `{"request_id":"req-3","id":7}`, true},
		{"remove by label", TypeFaceHandRemove, `{"request_id":"req-3","label":"gpu-box"}`, true},
		{"remove neither", TypeFaceHandRemove, `{"request_id":"req-3"}`, false},
		{"remove whitespace label", TypeFaceHandRemove, `{"request_id":"req-3","label":"  "}`, false},
		{"remove negative id", TypeFaceHandRemove, `{"request_id":"req-3","id":-1}`, false},
	}
	for _, tc := range commandCases {
		t.Run(tc.name, func(t *testing.T) {
			if !IsFaceCommandType(tc.typ) {
				t.Fatalf("%s should be a Face command type", tc.typ)
			}
			err := ValidateFacePayload(tc.typ, json.RawMessage(tc.payload))
			if (err == nil) != tc.valid {
				t.Fatalf("ValidateFacePayload(%s, %s) err = %v, want valid=%v", tc.typ, tc.payload, err, tc.valid)
			}
		})
	}

	resultCases := []struct {
		name  string
		op    FaceOperation
		data  string
		valid bool
	}{
		{
			"list empty",
			FaceOperationHandCredentialList,
			`{"credentials":[],"hand_url":"grpcs://127.0.0.1:15708"}`,
			true,
		},
		{
			"list populated",
			FaceOperationHandCredentialList,
			`{"credentials":[{"id":1,"label":"worker-1","created_at":"2026-12-10T10:00:00Z","connected":true}]}`,
			true,
		},
		{
			"list missing credentials",
			FaceOperationHandCredentialList,
			`{"hand_url":"grpcs://127.0.0.1:15708"}`,
			false,
		},
		{
			"list bad timestamp",
			FaceOperationHandCredentialList,
			`{"credentials":[{"id":1,"label":"worker-1","created_at":"not-a-time","connected":false}]}`,
			false,
		},
		{
			"add valid",
			FaceOperationHandAdd,
			`{"id":2,"label":"worker-2","token":"0123456789abcdef0123456789abcdef","application_key":"fedcba9876543210fedcba9876543210","created_at":"2026-12-10T10:00:00Z","hand_url":"grpcs://127.0.0.1:15708"}`,
			true,
		},
		{
			"add missing secret",
			FaceOperationHandAdd,
			`{"id":2,"label":"worker-2","token":"","application_key":"fedcba9876543210fedcba9876543210","created_at":"2026-12-10T10:00:00Z"}`,
			false,
		},
		{
			"remove valid",
			FaceOperationHandRemove,
			`{"id":2,"label":"worker-2","disconnected":true}`,
			true,
		},
		{
			"remove missing disconnected",
			FaceOperationHandRemove,
			`{"id":2,"label":"worker-2"}`,
			false,
		},
	}
	for _, tc := range resultCases {
		t.Run(tc.name, func(t *testing.T) {
			if !validFaceOperation(tc.op) {
				t.Fatalf("%s should be a valid Face operation", tc.op)
			}
			err := ValidateFaceResultData(tc.op, json.RawMessage(tc.data))
			if (err == nil) != tc.valid {
				t.Fatalf("ValidateFaceResultData(%s, %s) err = %v, want valid=%v", tc.op, tc.data, err, tc.valid)
			}
		})
	}
}
