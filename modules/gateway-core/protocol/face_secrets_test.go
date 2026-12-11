package protocol

import (
	"encoding/base64"
	"encoding/json"
	"testing"
)

func TestFaceSecretsCommandsAndResults(t *testing.T) {
	if !validFaceScope(FaceScopeSecretsManage) {
		t.Fatal("FaceScopeSecretsManage should be valid")
	}
	if !validFaceFeature(FaceFeatureSecrets) {
		t.Fatal("FaceFeatureSecrets should be valid")
	}
	if !validFaceErrorCode(FaceErrorRateLimited) {
		t.Fatal("FaceErrorRateLimited should be valid")
	}

	b64Valid := base64.StdEncoding.EncodeToString([]byte{0x00, 0x01, 0x02, 0x03, 0x04, 0x05})
	b64Short := base64.StdEncoding.EncodeToString([]byte("12345"))

	commandCases := []struct {
		name    string
		typ     string
		payload string
		valid   bool
	}{
		{"list valid", TypeFaceSecretList, `{"request_id":"req-1"}`, true},
		{"list missing request_id", TypeFaceSecretList, `{}`, false},
		{"list extra field", TypeFaceSecretList, `{"request_id":"req-1","extra":1}`, false},

		{"upsert env valid", TypeFaceSecretUpsert, `{"request_id":"req-2","name":"api_key","kind":"env","value":"secret-123"}`, true},
		{"upsert file base64 valid", TypeFaceSecretUpsert, `{"request_id":"req-2","name":"tls_key","kind":"file","value_base64":"` + b64Valid + `","allowed_hands":["h1"],"require_confirm":false}`, true},
		{"upsert missing request_id", TypeFaceSecretUpsert, `{"name":"api_key","kind":"env","value":"secret-123"}`, false},
		{"upsert missing name", TypeFaceSecretUpsert, `{"request_id":"req-2","kind":"env","value":"secret-123"}`, false},
		{"upsert bad kind", TypeFaceSecretUpsert, `{"request_id":"req-2","name":"api_key","kind":"other","value":"secret-123"}`, false},
		{"upsert missing value", TypeFaceSecretUpsert, `{"request_id":"req-2","name":"api_key","kind":"env"}`, false},
		{"upsert both value and base64", TypeFaceSecretUpsert, `{"request_id":"req-2","name":"api_key","kind":"env","value":"secret-123","value_base64":"` + b64Valid + `"}`, false},
		{"upsert short value", TypeFaceSecretUpsert, `{"request_id":"req-2","name":"api_key","kind":"env","value":"12345"}`, false},
		{"upsert short base64", TypeFaceSecretUpsert, `{"request_id":"req-2","name":"api_key","kind":"file","value_base64":"` + b64Short + `"}`, false},
		{"upsert invalid base64", TypeFaceSecretUpsert, `{"request_id":"req-2","name":"api_key","kind":"file","value_base64":"!!!"}`, false},

		{"verify candidate valid", TypeFaceSecretVerify, `{"request_id":"req-3","name":"api_key","candidate":"secret-123"}`, true},
		{"verify candidate_base64 valid", TypeFaceSecretVerify, `{"request_id":"req-3","name":"tls_key","candidate_base64":"` + b64Valid + `"}`, true},
		{"verify missing candidate", TypeFaceSecretVerify, `{"request_id":"req-3","name":"api_key"}`, false},
		{"verify both candidates", TypeFaceSecretVerify, `{"request_id":"req-3","name":"api_key","candidate":"secret-123","candidate_base64":"` + b64Valid + `"}`, false},
		{"verify invalid base64", TypeFaceSecretVerify, `{"request_id":"req-3","name":"api_key","candidate_base64":"!!!"}`, false},

		{"delete valid", TypeFaceSecretDelete, `{"request_id":"req-4","name":"api_key"}`, true},
		{"delete missing name", TypeFaceSecretDelete, `{"request_id":"req-4"}`, false},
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
			FaceOperationSecretList,
			`{"secrets":[]}`,
			true,
		},
		{
			"list populated",
			FaceOperationSecretList,
			`{"secrets":[{"id":"sec-1","name":"api_key","description":"","kind":"env","version":1,"allowed_hands":[],"require_confirm":true,"created_at":"2026-12-10T10:00:00Z","updated_at":"2026-12-10T10:00:00Z"}]}`,
			true,
		},
		{
			"list null allowed_hands rejected",
			FaceOperationSecretList,
			`{"secrets":[{"id":"sec-1","name":"api_key","description":"","kind":"env","version":1,"allowed_hands":null,"require_confirm":true,"created_at":"2026-12-10T10:00:00Z","updated_at":"2026-12-10T10:00:00Z"}]}`,
			false,
		},
		{
			"upsert valid",
			FaceOperationSecretUpsert,
			`{"secret":{"id":"sec-1","name":"api_key","description":"prod","kind":"env","version":2,"allowed_hands":["h1"],"require_confirm":true,"created_at":"2026-12-10T10:00:00Z","updated_at":"2026-12-10T10:05:00Z"}}`,
			true,
		},
		{
			"verify valid",
			FaceOperationSecretVerify,
			`{"name":"api_key","matched":true}`,
			true,
		},
		{
			"verify missing matched",
			FaceOperationSecretVerify,
			`{"name":"api_key"}`,
			false,
		},
		{
			"delete valid",
			FaceOperationSecretDelete,
			`{"name":"api_key","deleted":true}`,
			true,
		},
		{
			"delete missing deleted",
			FaceOperationSecretDelete,
			`{"name":"api_key"}`,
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
