package local

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/testhand"
)

func TestBackgroundStartAuditFailureReconcilesToOneHandReport(t *testing.T) {
	const (
		conversationID = "start-audit-conversation"
		handID         = "start-audit-hand"
		toolName       = "read_file"
	)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dbPath := filepath.Join(t.TempDir(), "mind.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fixture, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer fixture.Close()
	group, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSession(group.ID, conversationID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.ExecContext(ctx, `CREATE TRIGGER fail_start_result_audit BEFORE UPDATE OF status ON remote_runs
		WHEN NEW.status = 'succeeded' BEGIN SELECT RAISE(ABORT, 'injected start result audit failure'); END`); err != nil {
		t.Fatal(err)
	}

	h := hub.New()
	enableTestHandshake(h)
	runs := remoteexec.NewRegistry(db)
	authority := remoteexec.NewAuthority(h, runs, nil)
	tasks := remoteexec.NewTaskService(authority, db)
	h.OnMessage(authority.HandleHandMessage)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		if conn, err := upgrader.Upgrade(w, r, nil); err == nil {
			_ = h.ServeWS(conn)
		}
	}))
	defer srv.Close()
	defer h.Close()
	hand, err := wss.NewClient("ws" + strings.TrimPrefix(srv.URL, "http")).ConnectAndRegister(testHandCredentials(handID))
	if err != nil {
		t.Fatal(err)
	}
	defer hand.Conn.Close()
	waitForTestHand(t, h, handID)
	deadline, _ := ctx.Deadline()
	if err := hand.Conn.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}

	bridge := &RemoteBridge{
		Hub: h, Authority: authority, Runs: runs, Tasks: tasks,
		ActiveHand: func() string { return handID }, SessionID: func() string { return conversationID },
		PrepareRemote: testRemotePreparer(nil),
	}
	tool, ok := executor.FindTool("use_hand")
	if !ok {
		t.Fatal("use_hand tool not registered")
	}
	start := make(chan *executor.ToolResult, 1)
	go func() {
		start <- tool.Execute(WithRemoteBridge(ctx, bridge), json.RawMessage(`{
			"tool":"read_file", "args":{"path":"report.txt"}, "background":true,
			"timeout_ms":3000, "task_timeout_ms":5000
		}`))
	}()
	send := func(typ string, payload any) {
		t.Helper()
		if err := hand.SendPayload("", typ, payload); err != nil {
			t.Fatal(err)
		}
	}
	env, err := testhand.ReadOperation(hand, toolName)
	if err != nil || env.Type != protocol.TypeRPC {
		t.Fatalf("start RPC = %+v, %v", env, err)
	}
	rpc, err := protocol.DecodePayload[protocol.RPC](&env)
	if err != nil || rpc.Background == nil || rpc.Background.TaskID != rpc.RunID {
		t.Fatalf("start payload = %+v, %v", rpc, err)
	}
	taskID := rpc.RunID
	now := time.Now().UnixMilli()
	send(protocol.TypeRPCAccepted, protocol.RPCAccepted{RunID: taskID, StartedAt: now})
	send(protocol.TypeRPCResult, protocol.RPCResult{
		RunID: taskID, Success: true, TaskID: taskID, TaskStatus: protocol.TaskRunning,
	})
	select {
	case result := <-start:
		if result.Success || !strings.HasPrefix(result.Error, "后台任务状态待对账: ") ||
			!strings.Contains(result.Error, "injected start result audit failure") || strings.Contains(result.Error, "Hand 拒绝执行") {
			t.Fatalf("start result = %+v, want Mind audit failure", result)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	task, err := db.GetRemoteTask(taskID)
	if err != nil || !task.Stale || task.ConfirmedTerminal() {
		t.Fatalf("task prior to reconciliation = %+v, %v", task, err)
	}
	query := reports.Query{ConversationID: conversationID, VisibleKinds: []reports.SubjectKind{reports.SubjectTask}, Limit: 10}
	page, err := db.ListConversationReports(ctx, query)
	if err != nil || len(page.Reports) != 0 {
		t.Fatalf("reports prior to reconciliation = %+v, %v", page, err)
	}

	reconcileCtx, stopReconciler := context.WithCancel(ctx)
	reconciler := remoteexec.NewTaskReconciler(tasks, db, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		reconciler.Run(reconcileCtx)
	}()
	defer func() {
		stopReconciler()
		<-done
	}()
	ready := make(chan reports.Report, 1)
	unsubscribe := db.SubscribeConversationReports(func(report reports.Report) { ready <- report })
	defer unsubscribe()
	replyWithTerminalStatus := func() {
		t.Helper()
		env, err := hand.Read()
		if err != nil || env.Type != protocol.TypeTaskStatusReq {
			t.Fatalf("status request = %+v, %v", env, err)
		}
		request, err := protocol.DecodePayload[protocol.TaskStatusReq](&env)
		if err != nil || request.TaskID != taskID {
			t.Fatalf("status request payload = %+v, %v", request, err)
		}
		send(protocol.TypeTaskStatusResp, protocol.TaskStatusResp{
			ID: request.ID, TaskID: taskID, Tool: toolName, Status: protocol.TaskSucceeded,
			CreatedAt: now, StartedAt: now, FinishedAt: time.Now().UnixMilli(),
		})
	}
	replyWithTerminalStatus()
	var committed reports.Report
	select {
	case committed = <-ready:
		if committed.Outcome != reports.OutcomeSucceeded || committed.SubjectID != taskID {
			t.Fatalf("reconciled report = %+v", committed)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stopReconciler()
	<-done
	refreshed := make(chan error, 1)
	go func() {
		_, err := tasks.Get(ctx, conversationID, taskID)
		refreshed <- err
	}()
	replyWithTerminalStatus()
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
	task, err = db.GetRemoteTask(taskID)
	if err != nil || task.Status != protocol.TaskSucceeded || task.TerminalSource != remoteexec.TaskObservationHand {
		t.Fatalf("reconciled task = %+v, %v", task, err)
	}
	page, err = db.ListConversationReports(ctx, query)
	if err != nil || len(page.Reports) != 1 || page.Reports[0].ReportID != committed.ReportID {
		t.Fatalf("report after repeated terminal observation = %+v, %v", page, err)
	}
}
