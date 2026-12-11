package local

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestHandToolControlPlane(t *testing.T) {
	const device = "control-hand"
	const session = "control-session"
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	h := hub.New()
	defer h.Close()
	enableTestHandshake(h)
	runs := remoteexec.NewRegistry()
	authority := remoteexec.NewAuthority(h, runs, nil)
	h.OnMessage(authority.HandleHandMessage)
	connected := make(chan struct{})
	h.OnConnect(func(*hub.Peer) { close(connected) })
	credential := testHandCredentials(device)
	transport := &handControlTransport{
		ctx: ctx, incoming: make(chan protocol.Envelope, 1), workspace: credential.Info.WorkDir,
		created: time.Now().UnixMilli(), status: protocol.TaskRunning,
	}
	stopped := make(chan error, 1)
	go func() {
		stopped <- h.ServeTransport(ctx, hub.PeerKey{Type: hub.PeerHand, Label: device},
			credential.Token, credential.ApplicationKey, credential.Info, transport)
	}()
	select {
	case <-connected:
	case err := <-stopped:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	db, err := store.New(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSession(group.ID, session); err != nil {
		t.Fatal(err)
	}
	taskID := protocol.MustNewMsgID()
	tasks := remoteexec.NewTaskService(authority, db)
	peer := h.PeerByType(hub.PeerHand, device)
	if peer == nil {
		t.Fatalf("expected online peer for %q", device)
	}
	if err := tasks.CreateStartSnapshot(remoteexec.Task{
		TaskID: taskID, SessionID: session, HandID: device, HandPrincipalID: peer.PrincipalID, Tool: "exec_command",
		DetailMode: protocol.FaceDetailModeTransparent, ArgsDigest: "secret-digest",
	}); err != nil {
		t.Fatal(err)
	}

	var active string
	bridge := &RemoteBridge{
		Hub: h, Authority: authority, Tasks: tasks, ActiveHand: func() string { return active },
		SetActiveHand: func(id string) error { active = id; return nil }, SessionID: func() string { return session },
	}
	ctx = WithRemoteBridge(ctx, bridge)
	runtime := executor.NewToolRuntime(allowToolAuthorizer{}, nil)
	run := func(ctx context.Context, payload string) executor.Result {
		t.Helper()
		return runtime.Execute(ctx, executor.Invocation{Tool: "hand", Args: json.RawMessage(payload)})
	}
	assertResponse := func(ctx context.Context, payload string, want ...string) executor.Result {
		t.Helper()
		result := run(ctx, payload)
		if result.ExecutionOutcome != executor.ExecutionSucceeded {
			t.Fatalf("hand %s failed: %s", payload, result.Output)
		}
		for _, value := range want {
			if !strings.Contains(result.Output, value) {
				t.Errorf("hand %s output %s missing %s", payload, result.Output, value)
			}
		}
		return result
	}
	assertResponse(ctx, `{"action":"list"}`, `"id":"control-hand"`, `"arch":"amd64"`, `"active":false`)
	assertResponse(ctx, `{"action":"select","hand_id":"control-hand"}`, `"active_hand":"control-hand"`, `"status":"online"`, `"custom_tools":["custom_deploy"]`)
	assertResponse(ctx, `{"action":"list"}`, `"active":true`)
	assertResponse(ctx, `{"action":"select"}`, `"active_hand":"control-hand"`)
	info := assertResponse(ctx, `{"action":"info"}`, `"hostname":"test"`, `"name":"custom_deploy"`)
	if strings.Contains(info.Output, "parameters") {
		t.Errorf("info exposed complete schemas: %s", info.Output)
	}
	schema := assertResponse(ctx, `{"action":"tool_schema","tool":"custom_deploy"}`, `"parameters"`, `"required":["env"]`)
	gotSchema, err := protocol.StrictDecode[protocol.ToolInfo]([]byte(schema.Output))
	if err != nil || gotSchema.Name != "custom_deploy" {
		t.Fatalf("advertised tool schema = %+v, %v", gotSchema, err)
	}
	assertResponse(ctx, `{"action":"task_list"}`, taskID)
	task := assertResponse(ctx, fmt.Sprintf(`{"action":"task_list","task_id":%q}`, taskID), `"status":"running"`)
	if strings.Contains(task.Output, "secret-digest") {
		t.Error("task_list leaked the internal digest")
	}
	logRequest := fmt.Sprintf(`{"action":"task_log","task_id":%q,"offset":7}`, taskID)
	cancelRequest := fmt.Sprintf(`{"action":"task_cancel","task_id":%q}`, taskID)
	access := requestctx.Access{
		ConversationID: session, GroupID: group.ID, PrincipalID: "face",
		FaceScopes:     []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead},
		ToolDetailMode: protocol.FaceDetailModeSummary,
	}
	face := requestctx.WithAccess(requestctx.WithSource(ctx, "face"), func(context.Context) (requestctx.Access, error) { return access, nil })
	for _, request := range []string{logRequest, cancelRequest} {
		if result := run(face, request); result.ExecutionOutcome == executor.ExecutionSucceeded {
			t.Fatalf("insufficient Face scope/detail allowed %s", request)
		}
	}
	access.ToolDetailMode = protocol.FaceDetailModeTransparent
	log := assertResponse(face, logRequest, `"offset":7`, `"eof":true`, `"truncated":true`)
	if strings.Contains(log.Output, "private_fixture_value") {
		t.Errorf("task_log leaked sensitive text: %s", log.Output)
	}
	access.FaceScopes = append(access.FaceScopes, protocol.FaceScopeTasksCancel)
	assertResponse(face, cancelRequest, `"status":"cancelled"`)
	assertResponse(ctx, `{"action":"task_list"}`, `"status":"cancelled"`)
	for _, request := range []string{`{"action":"task_log"}`, `{"action":"task_cancel"}`, `{"action":"info","hand_id":"offline"}`, `{"action":"tool_schema","tool":"missing"}`, `{"action":"unknown"}`} {
		if result := run(ctx, request); result.ExecutionOutcome == executor.ExecutionSucceeded {
			t.Errorf("invalid hand request %s succeeded", request)
		}
	}
}

type handControlTransport struct {
	ctx       context.Context
	incoming  chan protocol.Envelope
	workspace string
	created   int64
	status    protocol.TaskStatus
}

func (*handControlTransport) Ready(string) error { return nil }
func (*handControlTransport) Close() error       { return nil }

func (f *handControlTransport) Read() (protocol.Envelope, error) {
	select {
	case response := <-f.incoming:
		return response, nil
	case <-f.ctx.Done():
		return protocol.Envelope{}, io.EOF
	}
}

func (f *handControlTransport) SendContext(ctx context.Context, env protocol.Envelope) error {
	reply := func(typ string, fields any) error {
		response, err := protocol.NewEnvelope(env.MsgID, typ, fields)
		if err != nil {
			return err
		}
		select {
		case f.incoming <- *response:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	switch env.Type {
	case protocol.TypeHandInfoReq:
		req, err := protocol.DecodePayload[protocol.HandInfoReq](&env)
		if err != nil {
			return err
		}
		return reply(protocol.TypeHandInfoResp, protocol.HandInfoResp{
			ID: req.ID, WorkDir: f.workspace, Host: "test", OS: "linux",
			Tools: []protocol.ToolInfo{
				{Name: "exec_command", Parameters: map[string]any{"type": "object"}},
				{Name: "custom_deploy", Description: "deploy fixture", Parameters: map[string]any{
					"type": "object", "required": []string{"env"},
					"properties": map[string]any{"env": map[string]any{"type": "string"}},
				}},
			},
		})
	case protocol.TypeTaskLogReq:
		req, err := protocol.DecodePayload[protocol.TaskLogReq](&env)
		if err != nil {
			return err
		}
		if req.Limit != 4096 {
			return fmt.Errorf("unexpected task log limit %d", req.Limit)
		}
		data := []byte("api_key=private_fixture_value")
		return reply(protocol.TypeTaskLogResp, protocol.TaskLogResp{
			ID: req.ID, TaskID: req.TaskID, Offset: req.Offset, NextOffset: req.Offset + int64(len(data)), Data: data, EOF: true, Truncated: true,
		})
	case protocol.TypeTaskCancel:
		req, err := protocol.DecodePayload[protocol.TaskCancel](&env)
		if err != nil {
			return err
		}
		f.status = protocol.TaskCancelled
		return reply(protocol.TypeTaskCancelResult, protocol.TaskCancelResult{ID: req.ID, TaskID: req.TaskID, Status: protocol.TaskCancelCancelled})
	case protocol.TypeTaskStatusReq:
		req, err := protocol.DecodePayload[protocol.TaskStatusReq](&env)
		if err != nil {
			return err
		}
		status := protocol.TaskStatusResp{ID: req.ID, TaskID: req.TaskID, Tool: "exec_command", Status: f.status, CreatedAt: f.created, StartedAt: f.created}
		if status.Status == protocol.TaskCancelled {
			status.FinishedAt = f.created
		}
		return reply(protocol.TypeTaskStatusResp, status)
	default:
		return fmt.Errorf("unexpected control request %s", env.Type)
	}
}
