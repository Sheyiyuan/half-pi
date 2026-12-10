package agentcore

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/executor/local"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

func TestLocalPublishFileChatProjection(t *testing.T) {
	db, sessionID := newContextTestStore(t)
	workDir := t.TempDir()
	const body = "private file content"
	if err := os.WriteFile(filepath.Join(workDir, "report.csv"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	service, err := artifact.New(t.Context(), db, t.TempDir(), artifact.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	provider := llm.NewScriptedProvider(
		llm.ScriptedStep{Response: llm.LLMResponse{ToolCalls: []llm.ToolCall{
			{ID: "publish-1", Name: "publish_file", Args: `{"path":"report.csv","title":"Report"}`},
		}}},
		llm.ScriptedStep{
			Check: func(req *llm.LLMRequest) error {
				message := req.Messages[len(req.Messages)-1]
				if message.Role != llm.RoleTool || !strings.Contains(message.Content, "artifact_id=art_") ||
					strings.Contains(message.Content, body) || strings.Contains(message.Content, "conversation_id") {
					t.Errorf("model tool output = %+v", message)
				}
				return nil
			},
			Response: llm.LLMResponse{Content: "Done."},
		},
	)
	core, err := New(provider, local.New())
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStore(db, sessionID); err != nil {
		t.Fatal(err)
	}
	core.SetArtifactService(service, workDir)
	if err := core.SetMode("yolo"); err != nil {
		t.Fatal(err)
	}
	ctx := requestctx.WithRequestID(requestctx.WithPrincipalID(t.Context(), "face-principal"), "face-request")
	var view ChatToolResult
	if _, err := core.ChatWithTransport(ctx, "Publish report.csv", ChatTransport{
		ToolCompleted: func(result ChatToolResult) { view = result },
	}); err != nil {
		t.Fatal(err)
	}
	if !view.Success || len(view.Blocks) != 1 || view.Blocks[0].Kind != executor.ResultBlockArtifact {
		t.Fatalf("Face tool output = %+v", view)
	}
	var ref protocol.ArtifactRef
	if err := json.Unmarshal([]byte(view.Blocks[0].Content), &ref); err != nil {
		t.Fatal(err)
	}
	file, record, err := service.Open(ctx, ref.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil || string(data) != body || record.PrincipalID != "face-principal" || record.RequestID != "face-request" ||
		ref.ConversationID != sessionID || ref.Filename != "report.csv" || ref.Title != "Report" || ref.RunID != "" {
		t.Fatalf("published record = %+v, Face ref = %+v, body = %q, error = %v", record, ref, data, err)
	}
}
