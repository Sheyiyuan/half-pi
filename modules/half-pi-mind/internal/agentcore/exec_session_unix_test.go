//go:build !windows

package agentcore

import (
	"context"
	"database/sql"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/executor/local"
	mindlifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestUnifiedExecRoutesAndAuditsInteractiveInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	dbPath := filepath.Join(t.TempDir(), "audit.db")
	db, err := store.New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	server := hub.New()
	t.Cleanup(server.Close)
	server.OnHandshake(func(peer hub.PeerKey) (hub.Authentication, error) {
		return hub.Authentication{Token: workspaceTestToken, ApplicationKey: workspaceTestKey, PrincipalID: peer.Label}, nil
	})
	runs := remoteexec.NewRegistry()
	authority := remoteexec.NewAuthority(server, runs, nil)
	server.OnMessage(authority.HandleHandMessage)
	bridge := &local.RemoteBridge{Hub: server, Authority: authority, Runs: runs}
	core, err := New(&stubLLM{}, local.New(bridge))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.CloseLifecycle(context.Background()) })
	approver := &fileGuardApprover{}
	core.SetApprover(approver)
	bridge.PrepareRemote = core.PrepareRemoteTool
	coordinator, err := mindlifecycle.NewCoordinator(mindlifecycle.Config{Auditor: mindlifecycle.NewStoreAuditor(db)})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetLifecycleRegistry(coordinator.Registry); err != nil {
		t.Fatal(err)
	}

	const node = "unified-exec-device"
	sessions := tools.NewSessionManager(tools.SessionManagerConfig{})
	t.Cleanup(sessions.Close)
	transport := &fileGuardTransport{ctx: ctx, incoming: make(chan protocol.Envelope, 2),
		workspace: t.TempDir(), node: node, sessions: sessions}
	for _, name := range []string{"exec_command", "write_stdin"} {
		tool, _ := core.Catalog().Find(name)
		transport.tools = append(transport.tools, protocol.ToolInfo{Name: name, Description: tool.Description, Parameters: tool.SchemaParameters()})
	}
	connectWorkspaceTransport(t, ctx, server, "linux", transport)

	start := core.ExecuteTool(ctx, "exec_command", fileGuardArgs(t, map[string]any{
		"command": `printf 'ready\n'; IFS= read -r line; printf 'received:%s\n' "$line"`,
		"hand_id": node, "yield_time_ms": 300,
	}))
	match := regexp.MustCompile(`session_id=([a-f0-9]{32}) running=true`).FindStringSubmatch(start.Output)
	if !start.Success || len(match) != 2 || !strings.Contains(start.Output, "ready") {
		t.Fatalf("remote start = %+v", start)
	}
	if approver.calls != 1 {
		t.Fatalf("compound command prompted %d times, want 1", approver.calls)
	}

	const input = "input-audit-fixture"
	write := func(chars string) *executor.ToolResult {
		return core.ExecuteTool(ctx, "write_stdin", fileGuardArgs(t, map[string]any{
			"session_id": match[1], "chars": chars, "hand_id": node, "yield_time_ms": 300,
		}))
	}
	result := write(input + "\n")
	output := result.Output
	for attempt := 0; result.Success && strings.Contains(result.Output, "running=true") && attempt < 3; attempt++ {
		result = write("")
		output += result.Output
	}
	if !result.Success || !strings.Contains(output, "received:"+input) || !strings.Contains(result.Output, "running=false exit_code=0") {
		t.Fatalf("remote interactive output = %q, last result = %+v", output, result)
	}

	readDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer readDB.Close()
	var count int
	if err := readDB.QueryRow(`SELECT COUNT(*) FROM security_decisions WHERE resource_name = 'write_stdin' AND
		target_node = ? AND decision = 'allow' AND length(input_digest) = 64 AND instr(details_redacted, ?) = 0`,
		node, input).Scan(&count); err != nil || count == 0 {
		t.Fatalf("redacted stdin audit count = %d, %v", count, err)
	}
}
