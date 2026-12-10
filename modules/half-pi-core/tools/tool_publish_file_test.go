package tools

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
)

func TestPublishFileSchema(t *testing.T) {
	tool, ok := executor.FindTool("publish_file")
	if !ok || !tool.Annotations.WorkspaceBound || !tool.DefaultConfirm || tool.Annotations.ReadOnly {
		t.Fatalf("publish_file registration = %+v, found = %v", tool, ok)
	}
	if !reflect.DeepEqual(tool.Parameters.Required, []string{"path"}) || len(tool.Parameters.Properties) != 4 {
		t.Fatalf("publish_file parameters = %+v", tool.Parameters)
	}
	args := json.RawMessage(`{"display_name":"图表.png","hand_id":"hand-1","path":"output/chart.png","title":"分析报告"}`)
	projected, complete, err := executor.ProjectReviewArgs(tool, args)
	if err != nil || !complete || string(projected) != string(args) {
		t.Fatalf("review projection = %s, complete = %v, err = %v", projected, complete, err)
	}
	for _, property := range tool.Parameters.Properties {
		if property.Type != "string" || property.Review != executor.ReviewInclude || property.Internal {
			t.Fatalf("publish_file property = %+v", property)
		}
	}
	if _, decision, _, _ := executor.CheckTool("publish_file", args); decision != executor.DecisionConfirm {
		t.Fatalf("publish_file check = %v, want confirmation", decision)
	}
	for _, invalid := range []json.RawMessage{
		json.RawMessage(`{}`),
		json.RawMessage(`{"path":123}`),
		json.RawMessage(`{"path":"report.png","title":null}`),
		json.RawMessage(`{"path":"report.png","ticket":"untrusted"}`),
	} {
		if _, err := (executor.Invocation{Tool: "publish_file", Args: invalid}).Freeze(); err == nil {
			t.Fatalf("accepted invalid arguments: %s", invalid)
		}
	}
}

func TestPublishFileChecksArgumentsAndPublisher(t *testing.T) {
	tool, _ := executor.FindTool("publish_file")
	ctx := WithFilePublisher(t.Context(), func(context.Context, PublishFileRequest) (executor.ArtifactPublication, error) {
		t.Fatal("publisher must not receive invalid arguments")
		return executor.ArtifactPublication{}, nil
	})
	for _, invalid := range []string{
		`{"path":""}`,
		`{"path":" \t"}`,
		`{"path":"."}`,
		`{"path":"reports/"}`,
		`{"path":"reports/../a.png"}`,
		`{"path":"C:\\workspace\\..\\test.png"}`,
		`{"path":".ssh/id_rsa"}`,
		`{"path":".aws/config"}`,
		`{"path":"report.png","display_name":"../report.png"}`,
		`{"path":"report.png","display_name":"some\\file.png"}`,
		`{"path":"report.png","display_name":"a\nb.png"}`,
		`{"path":"report.png","title":"unsafe\u001b"}`,
		`{"path":"report.png","hand_id":"unsafe\u0000"}`,
	} {
		args := json.RawMessage(invalid)
		if decision, _ := tool.Check(args); decision != executor.DecisionDeny {
			t.Errorf("Check accepted invalid arguments: %s", args)
		}
		if result := tool.Execute(ctx, args); result.Success || result.Error == "" {
			t.Errorf("Execute accepted invalid arguments: %s", args)
		}
	}
	if decision, reason := tool.Check(json.RawMessage(`{"path":"work/config.pem"}`)); decision != executor.DecisionConfirm || reason == "" {
		t.Fatalf("credential-risk check = %v, %q", decision, reason)
	}
	args := json.RawMessage(`{"path":"report.png"}`)
	result := tool.Execute(t.Context(), args)
	if result.Success || result.Error == "" || len(result.Blocks) != 0 {
		t.Fatalf("missing publisher result = %+v", result)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if result := tool.Execute(ctx, args); result.Success || result.Error != context.Canceled.Error() {
		t.Fatalf("cancelled publish result = %+v", result)
	}
	ctx = WithFilePublisher(t.Context(), func(context.Context, PublishFileRequest) (executor.ArtifactPublication, error) {
		return executor.ArtifactPublication{}, errors.New("publish quota exhausted")
	})
	if result := tool.Execute(ctx, args); result.Success || !strings.Contains(result.Error, "publish quota exhausted") || len(result.Blocks) != 0 {
		t.Fatalf("publisher failure result = %+v", result)
	}
}

type publishTestAuthorizer struct{}

func (publishTestAuthorizer) Authorize(context.Context, executor.FrozenInvocation) executor.Authorization {
	return executor.Authorization{Allowed: true, Decision: "allow"}
}

func TestPublishFileResultThroughRuntime(t *testing.T) {
	wantRequest := PublishFileRequest{Path: "private/report.csv", DisplayName: "用户报告.csv", Title: "报告", HandID: "hand-1"}
	wantPublication := executor.ArtifactPublication{
		ArtifactID: "art_01example", Filename: wantRequest.DisplayName, MediaType: "text/csv", SizeBytes: 0,
		SHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
	}
	ctx := WithFilePublisher(t.Context(), func(ctx context.Context, request PublishFileRequest) (executor.ArtifactPublication, error) {
		if request != wantRequest {
			t.Fatalf("publisher request = %+v, want %+v", request, wantRequest)
		}
		if _, ok := executor.LifecycleMetaFromContext(ctx); !ok {
			t.Fatal("publisher must receive the tool execution context")
		}
		return wantPublication, nil
	})
	args, err := json.Marshal(wantRequest)
	if err != nil {
		t.Fatal(err)
	}
	runtime := executor.NewToolRuntime(publishTestAuthorizer{}, nil)
	result := runtime.Execute(ctx, executor.Invocation{Tool: "publish_file", Args: args})
	if result.ExecutionOutcome != executor.ExecutionSucceeded || result.DeliveryOutcome != lifecycle.OutcomeSucceeded || len(result.Blocks) != 1 {
		t.Fatalf("publish result = %+v", result)
	}
	block := result.Blocks[0]
	publication, err := executor.ParseArtifactBlock(block)
	if block.Title != wantRequest.Title || err != nil || publication != wantPublication {
		t.Fatalf("block = %+v, publication = %+v, err = %v", block, publication, err)
	}
	if !strings.Contains(result.Output, wantPublication.ArtifactID) || !strings.Contains(result.Output, wantPublication.Filename) ||
		strings.Contains(result.Output, wantRequest.Path) || strings.Contains(block.Content, wantRequest.Path) {
		t.Fatalf("unexpected result projection: %+v", result)
	}
	for _, content := range []string{
		strings.Replace(block.Content, `,"size_bytes":0`, "", 1),
		strings.Replace(block.Content, `"size_bytes":0`, `"size_bytes":null`, 1),
		strings.Replace(block.Content, `"size_bytes":0`, `"size_bytes":0,"bytes":"secret"`, 1),
		block.Content + ` {}`,
	} {
		invalid := block
		invalid.Content = content
		if _, err := executor.ParseArtifactBlock(invalid); err == nil {
			t.Errorf("accepted invalid artifact content: %s", content)
		}
	}
}
