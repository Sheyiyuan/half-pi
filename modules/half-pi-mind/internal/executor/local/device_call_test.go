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

func TestDeviceCallRevalidatesBeforeDispatch(t *testing.T) {
	for _, test := range []struct {
		name       string
		workspace  string
		secondType string
		want       string
	}{
		{name: "workspace changed", workspace: "/other", secondType: "string", want: "device_workspace_changed"},
		{name: "schema changed", workspace: testhand.Workspace, secondType: "number", want: "device_contract_changed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := hub.New()
			enableTestHandshake(h)
			runs := remoteexec.NewRegistry()
			authority := remoteexec.NewAuthority(h, runs, nil)
			h.OnMessage(authority.HandleHandMessage)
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
			bridge := &RemoteBridge{
				Hub: h, Authority: authority, Runs: runs, ActiveHand: func() string { return "bound-hand" },
				PrepareRemote: testRemotePreparer(nil),
			}
			result := make(chan *executor.ToolResult, 1)
			go func() {
				result <- executeDeviceTool(context.Background(), bridge, HandCallOptions{
					Tool: "bound_tool", Args: map[string]any{"value": "one"},
				})
			}()
			replyWithContract(t, hand, testhand.Workspace, "string")
			replyWithContract(t, hand, test.workspace, test.secondType)
			select {
			case got := <-result:
				failure, ok := got.Data.(DeviceCallFailure)
				if !ok || failure.Code != test.want || got.Success {
					t.Fatalf("tool result = %+v, want %s", got, test.want)
				}
			case <-time.After(time.Second):
				t.Fatal("device binding did not reject the changed contract")
			}
			_ = hand.Conn.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
			if message, err := hand.Read(); err == nil {
				t.Fatalf("unexpected message after binding failure: %s", message.Type)
			}
		})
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
