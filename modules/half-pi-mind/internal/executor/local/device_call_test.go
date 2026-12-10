package local

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/testhand"
)

func TestDeviceCallRevalidatesConnectionAndWorkspaceWithoutSecondHandInfo(t *testing.T) {
	for _, test := range []struct {
		name           string
		disconnectPeer bool
		mutateWorkDir  string
		want           string
	}{
		{name: "peer disconnected before dispatch", disconnectPeer: true, want: "device_connection_changed"},
		{name: "workspace changed before dispatch", mutateWorkDir: "/other", want: "device_workspace_changed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := hub.New()
			enableTestHandshake(h)
			runs := remoteexec.NewRegistry()
			authority := remoteexec.NewAuthority(h, runs, nil)
			h.OnMessage(authority.HandleHandMessage)
			h.OnDisconnect(authority.HandleHandDisconnect)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upgrader := websocket.Upgrader{}
				if conn, err := upgrader.Upgrade(w, r, nil); err == nil {
					_ = h.ServeWS(conn)
				}
			}))
			t.Cleanup(srv.Close)
			hand, err := wss.NewClient("ws" + strings.TrimPrefix(srv.URL, "http")).ConnectAndRegister(testHandCredentials("bound-hand"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = hand.Conn.Close() })
			_ = hand.Conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			waitForTestHand(t, h, "bound-hand")

			// 在审批阶段模拟连接断开或工作区变更，验证 RevalidateDeviceTool 无需二次 HandInfoReq 即可拦截。
			basePrepare := testRemotePreparer(nil)
			bridge := &RemoteBridge{
				Hub: h, Authority: authority, Runs: runs, ActiveHand: func() string { return "bound-hand" },
				PrepareRemote: func(ctx context.Context, inv executor.Invocation, def executor.Tool, digestFn executor.ExternalDigestFunc) (*executor.PreparedExternal, executor.Result) {
					prepared, terminal := basePrepare(ctx, inv, def, digestFn)
					if test.disconnectPeer {
						_ = hand.Conn.Close()
						deadline := time.Now().Add(time.Second)
						for h.PeerByType(hub.PeerHand, "bound-hand") != nil && time.Now().Before(deadline) {
							time.Sleep(5 * time.Millisecond)
						}
					}
					if test.mutateWorkDir != "" {
						if peer := h.PeerByType(hub.PeerHand, "bound-hand"); peer != nil && peer.Info != nil {
							peer.Info.WorkDir = test.mutateWorkDir
						}
					}
					return prepared, terminal
				},
			}
			result := make(chan *executor.ToolResult, 1)
			go func() {
				result <- executeDeviceTool(context.Background(), bridge, HandCallOptions{
					Tool: "bound_tool", Args: map[string]any{"value": "one"},
				})
			}()
			// 仅应收到一次 HandInfoReq（连接级缓存），不再发送第二次 HandInfoReq。
			replyWithContract(t, hand, testhand.Workspace, "string")
			select {
			case got := <-result:
				failure, ok := got.Data.(DeviceCallFailure)
				if !ok || failure.Code != test.want || got.Success {
					t.Fatalf("tool result = %+v, want %s", got, test.want)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("device binding did not reject the changed connection/workspace")
			}
			if !test.disconnectPeer {
				_ = hand.Conn.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
				if message, err := hand.Read(); err == nil {
					t.Fatalf("unexpected message after binding failure: %s", message.Type)
				}
			}
		})
	}
}

func TestDeviceCallCachesHandInfoPerConnectionAndRefreshesOnReconnect(t *testing.T) {
	h := hub.New()
	enableTestHandshake(h)
	runs := remoteexec.NewRegistry()
	authority := remoteexec.NewAuthority(h, runs, nil)
	h.OnMessage(authority.HandleHandMessage)
	h.OnConnect(authority.HandleHandConnect)
	h.OnDisconnect(authority.HandleHandDisconnect)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		if conn, err := upgrader.Upgrade(w, r, nil); err == nil {
			_ = h.ServeWS(conn)
		}
	}))
	t.Cleanup(srv.Close)

	connectHand := func() (*wss.SessionConn, *hub.Peer) {
		t.Helper()
		hand, err := wss.NewClient("ws" + strings.TrimPrefix(srv.URL, "http")).ConnectAndRegister(testHandCredentials("cached-hand"))
		if err != nil {
			t.Fatal(err)
		}
		_ = hand.Conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		waitForTestHand(t, h, "cached-hand")
		return hand, h.PeerByType(hub.PeerHand, "cached-hand")
	}

	hand1, peer1 := connectHand()
	defer hand1.Conn.Close()

	// 第一次 BindDeviceTool 发送一次 HandInfoReq；第二次命中连接缓存，不再发网络请求。
	type bindOutcome struct {
		binding remoteexec.DeviceToolBinding
		tool    *protocol.ToolInfo
		err     error
	}
	ch := make(chan bindOutcome, 1)
	go func() {
		b, tool, err := authority.BindDeviceTool(context.Background(), peer1, "bound_tool")
		ch <- bindOutcome{b, tool, err}
	}()
	replyWithContract(t, hand1, testhand.Workspace, "string")
	first := <-ch
	if first.err != nil || first.tool == nil {
		t.Fatalf("first BindDeviceTool = %+v, %v", first.tool, first.err)
	}

	secondBinding, secondTool, err := authority.BindDeviceTool(context.Background(), peer1, "bound_tool")
	if err != nil || secondTool == nil {
		t.Fatalf("second BindDeviceTool (cached) = %+v, %v", secondTool, err)
	}
	if err := authority.RevalidateDeviceTool(context.Background(), secondBinding); err != nil {
		t.Fatalf("RevalidateDeviceTool on same peer failed: %v", err)
	}

	// 断开旧连接并重连新连接后，缓存失效并重新拉取新的工具契约。
	_ = hand1.Conn.Close()
	deadline := time.Now().Add(time.Second)
	for h.PeerByType(hub.PeerHand, "cached-hand") != nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := authority.RevalidateDeviceTool(context.Background(), first.binding); err != remoteexec.ErrDeviceConnectionChanged {
		t.Fatalf("RevalidateDeviceTool after disconnect = %v, want ErrDeviceConnectionChanged", err)
	}

	hand2, peer2 := connectHand()
	defer hand2.Conn.Close()
	go func() {
		b, tool, err := authority.BindDeviceTool(context.Background(), peer2, "bound_tool")
		ch <- bindOutcome{b, tool, err}
	}()
	replyWithContract(t, hand2, testhand.Workspace, "number")
	reconnected := <-ch
	if reconnected.err != nil || reconnected.tool == nil {
		t.Fatalf("reconnected BindDeviceTool = %+v, %v", reconnected.tool, reconnected.err)
	}
	props := reconnected.tool.Parameters["properties"].(map[string]any)
	if props["value"].(map[string]any)["type"] != "number" {
		t.Fatalf("reconnected tool schema was not refreshed: %+v", reconnected.tool.Parameters)
	}
}

func replyWithContract(t *testing.T, hand *wss.SessionConn, workspace, valueType string) {
	t.Helper()
	env, err := hand.Read()
	if err != nil || env.Type != protocol.TypeHandInfoReq {
		t.Fatalf("wanted Hand info query, got %s: %v", env.Type, err)
	}
	request, err := protocol.DecodePayload[protocol.HandInfoReq](&env)
	if err != nil {
		t.Fatal(err)
	}
	if err := hand.SendPayload(env.MsgID, protocol.TypeHandInfoResp, protocol.HandInfoResp{
		ID: request.ID, WorkDir: workspace, Tools: []protocol.ToolInfo{{
			Name: "bound_tool", Parameters: map[string]any{
				"type": "object", "properties": map[string]any{"value": map[string]any{"type": valueType}},
				"required": []string{"value"},
			},
		}},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceToolDefinitionKeepsDifferentSchemasSeparate(t *testing.T) {
	local := executor.Tool{Name: "shared", Parameters: &executor.ObjectSchema{
		Required: []string{"local"}, Properties: []executor.PropertySchema{{Name: "local", Type: "string"}},
	}}
	bridge := &RemoteBridge{FindLocalTool: func(string) (executor.Tool, bool) { return local, true }}
	schema := map[string]any{
		"type": "object", "required": []string{"remote"},
		"properties": map[string]any{"remote": map[string]any{"type": "number"}},
	}
	tool, knownContract, err := remoteToolDefinition(bridge, "shared", &protocol.ToolInfo{Name: "shared", Parameters: schema})
	if err != nil || knownContract || len(tool.Parameters.Properties) != 1 || tool.Parameters.Properties[0].Name != "remote" ||
		tool.Parameters.Properties[0].Review != executor.ReviewRequireUser {
		t.Fatalf("remote definition = %+v, equivalent = %t, err = %v", tool.Parameters, knownContract, err)
	}
}
