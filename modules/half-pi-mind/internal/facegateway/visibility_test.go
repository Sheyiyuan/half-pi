package facegateway

import (
	"slices"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

func TestSubscriptionDetailModeEnforcesProfile(t *testing.T) {
	fixture := newGatewayFixture(t, 8)
	observer := protocol.FaceIdentity{ID: "observer", Label: "observer", Profile: protocol.FaceProfileObserver}
	state := newGatewayTestConnection(8, observer)
	_, code, _ := fixture.gateway.validateSubscription(state, observer, protocol.FaceSubscribe{
		RequestID: "transparent", DetailMode: protocol.FaceDetailModeTransparent,
	})
	if code != protocol.FaceErrorForbidden {
		t.Fatalf("observer transparent code = %q", code)
	}
	filter, code, _ := fixture.gateway.validateSubscription(state, observer, protocol.FaceSubscribe{RequestID: "summary"})
	if code != "" || filter.detailMode != protocol.FaceDetailModeSummary {
		t.Fatalf("observer default = %q, code=%q", filter.detailMode, code)
	}

	operator := protocol.FaceIdentity{ID: "operator", Label: "operator", Profile: protocol.FaceProfileOperator}
	filter, code, _ = fixture.gateway.validateSubscription(state, operator, protocol.FaceSubscribe{RequestID: "default"})
	if code != "" || filter.detailMode != protocol.FaceDetailModeTransparent {
		t.Fatalf("operator default = %q, code=%q", filter.detailMode, code)
	}
}

func TestSummaryProjectionDropsToolAndApprovalDetails(t *testing.T) {
	args := &protocol.ToolArgsView{ProjectionVersion: "tool-display.v1", Fields: map[string]protocol.ToolFieldView{}, Warnings: []string{}}
	called := projectDomainData(protocol.ChatToolCalledEventData{
		RequestID: "chat", Tool: "tool", ArgsDigest: "sha256:args", Args: args, ProjectionVersion: args.ProjectionVersion,
	}, protocol.FaceDetailModeSummary).(protocol.ChatToolCalledEventData)
	if called.Args != nil || called.ProjectionVersion != "" || called.ArgsDigest == "" {
		t.Fatalf("summary tool projection = %+v", called)
	}
	completed := projectDomainData(protocol.ChatToolCompletedEventData{
		RequestID: "chat", Tool: "tool", Success: true, Result: &protocol.ToolOutputView{Stdout: "tool output"},
		ProjectionVersion: args.ProjectionVersion, OutputBytes: 11,
	}, protocol.FaceDetailModeSummary).(protocol.ChatToolCompletedEventData)
	if completed.Result != nil || completed.ProjectionVersion != "" || completed.OutputBytes != 11 {
		t.Fatalf("summary tool completion = %+v", completed)
	}
	approval := projectDomainData(protocol.ApprovalRequest{
		ApprovalID: "approval", ArgsDigest: "sha256:args", Args: args, ProjectionVersion: args.ProjectionVersion,
	}, protocol.FaceDetailModeSummary).(protocol.ApprovalRequest)
	if approval.Args != nil || approval.ProjectionVersion != "" || approval.ArgsDigest == "" {
		t.Fatalf("summary approval projection = %+v", approval)
	}
}

func TestChatToolDisplayRedactsBeforeTruncating(t *testing.T) {
	const secret = "secret-value-for-display-test"
	prefix := strings.Repeat("x", executor.MaxDisplayOutputBytes-32)
	raw := prefix + "\ntoken=" + secret
	view := projectChatToolOutput(raw, "", nil)
	if view.Stdout != prefix+"\ntoken=<redacted>" || view.StdoutBytes != len(raw) ||
		!slices.Contains(view.Warnings, "sensitive_output_redacted") {
		t.Fatalf("display output bytes=%d retained=%d warnings=%v", view.StdoutBytes, len(view.Stdout), view.Warnings)
	}
	blocks := []executor.ResultBlock{{Kind: executor.ResultBlockDiff, Content: "-password=" + secret + "\n+keep this line\n"}}
	view = projectChatToolOutput("readable stdout", "", blocks)
	if len(view.Blocks) != 1 || view.Blocks[0].Content != "-password=<redacted>\n+keep this line\n" ||
		view.Stdout != "readable stdout" || strings.Contains(view.Blocks[0].Content, secret) {
		t.Fatalf("display blocks = %+v, stdout=%q", view.Blocks, view.Stdout)
	}
}

func TestTaskLogProjectionRequiresTransparentAdmissionAndConnection(t *testing.T) {
	log := protocol.TaskLogResp{
		TaskID: "task", Offset: 4, NextOffset: 10, Data: []byte("secret"), EOF: true, Truncated: true,
	}
	transparent := projectTaskLog(log, protocol.FaceDetailModeTransparent, protocol.FaceDetailModeTransparent)
	if string(transparent.Data) != "secret" || transparent.DataBytes != 6 || transparent.Digest == "" {
		t.Fatalf("transparent task log = %+v", transparent)
	}
	for _, modes := range [][2]protocol.FaceDetailMode{
		{protocol.FaceDetailModeSummary, protocol.FaceDetailModeTransparent},
		{protocol.FaceDetailModeTransparent, protocol.FaceDetailModeSummary},
	} {
		summary := projectTaskLog(log, modes[0], modes[1])
		if len(summary.Data) != 0 || summary.DataBytes != 6 || summary.NextOffset != log.NextOffset || summary.Digest != transparent.Digest {
			t.Fatalf("summary task log for %v = %+v", modes, summary)
		}
	}
}

func TestChatToolDisplayOmitsInternalFileObservation(t *testing.T) {
	block := executor.NewFileObservationBlock(executor.FileObservation{
		CanonicalPath: "/private/work/file", SHA256: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	})
	view := projectChatToolOutput("read completed", "", []executor.ResultBlock{block})
	expected := projectChatToolOutput("read completed", "", nil)
	if len(view.Blocks) != 0 || view.OutputBytes != expected.OutputBytes || view.Digest != expected.Digest {
		t.Fatalf("internal file observation affected Face projection: %+v", view)
	}
}
