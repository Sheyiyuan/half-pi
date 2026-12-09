package facehttp

import (
	"encoding/json"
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
}
