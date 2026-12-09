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
