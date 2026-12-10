package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
)

func TestFetchArtifactSchemaAndRuntime(t *testing.T) {
	tool, ok := executor.FindTool("fetch_artifact")
	if !ok || !tool.Annotations.WorkspaceBound || tool.Annotations.ReadOnly || !tool.DefaultConfirm || len(tool.Parameters.Properties) != 3 {
		t.Fatalf("fetch_artifact registration = %+v, found = %v", tool, ok)
	}
	args := json.RawMessage(`{"artifact_id":"art_example","hand_id":"hand-1","path":"report.csv"}`)
	projected, complete, err := executor.ProjectReviewArgs(tool, args)
	if err != nil || !complete || string(projected) != string(args) {
		t.Fatalf("review projection = %s, complete = %v, err = %v", projected, complete, err)
	}
	if _, decision, _, _ := executor.CheckTool("fetch_artifact", args); decision != executor.DecisionConfirm {
		t.Fatalf("fetch_artifact check = %v, want confirmation", decision)
	}
	for _, invalid := range []json.RawMessage{
		json.RawMessage(`{"path":"report.csv"}`),
		json.RawMessage(`{"artifact_id":"art_example","path":"report.csv","_artifact_transfer":{}}`),
	} {
		if _, err := (executor.Invocation{Tool: "fetch_artifact", Args: invalid}).Freeze(); err == nil {
			t.Fatalf("accepted invalid arguments: %s", invalid)
		}
	}
	for _, invalid := range []json.RawMessage{
		json.RawMessage(`{"artifact_id":"art_../private","path":"report.csv"}`),
		json.RawMessage(`{"artifact_id":"art_example","path":"a/../report.csv"}`),
		json.RawMessage(`{"artifact_id":"art_example","path":".aws/credentials"}`),
		json.RawMessage(`{"artifact_id":"art_example","path":"report.csv","hand_id":"unsafe\u0000"}`),
	} {
		if decision, _ := tool.Check(invalid); decision != executor.DecisionDeny {
			t.Fatalf("unexpected decision %v for %s", decision, invalid)
		}
	}
	if decision, reason := tool.Check(json.RawMessage(`{"artifact_id":"art_example","path":"work/.env"}`)); decision != executor.DecisionConfirm || reason == "" {
		t.Fatalf("credential-risk check = %v, %q", decision, reason)
	}
	runtime := executor.NewToolRuntime(publishTestAuthorizer{}, nil)
	call := executor.Invocation{Tool: "fetch_artifact", Args: args}
	if result := runtime.Execute(t.Context(), call); result.ExecutionOutcome == executor.ExecutionSucceeded {
		t.Fatalf("fetch without service succeeded: %+v", result)
	}
	ctx := WithFileFetcher(t.Context(), func(ctx context.Context, request FetchArtifactRequest) (executor.ArtifactPublication, error) {
		if request != (FetchArtifactRequest{ArtifactID: "art_example", Path: "report.csv", HandID: "hand-1"}) {
			t.Fatalf("unexpected fetcher request: %+v", request)
		}
		if _, ok := executor.LifecycleMetaFromContext(ctx); !ok {
			t.Fatal("fetcher must receive the tool execution context")
		}
		return testArtifactPublication("art_example", "row\n"), nil
	})
	result := runtime.Execute(ctx, call)
	if result.ExecutionOutcome != executor.ExecutionSucceeded || result.DeliveryOutcome != lifecycle.OutcomeSucceeded || len(result.Blocks) != 0 ||
		!strings.Contains(result.Output, "art_example") || !strings.Contains(result.Output, "report.csv") {
		t.Fatalf("unexpected fetch result: %+v", result)
	}
}
