package local

import (
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
)

func TestRemoteDelegateNameKeepsHandContract(t *testing.T) {
	local, found := executor.DefaultCatalog().Find(delegation.ToolName)
	if !found {
		t.Fatal("Mind delegate tool is missing")
	}
	advertised := &protocol.ToolInfo{Name: delegation.ToolName, Parameters: local.SchemaParameters()}
	for _, target := range []*protocol.ToolInfo{nil, advertised} {
		tool, known, err := remoteToolDefinition(&RemoteBridge{}, delegation.ToolName, target)
		if err != nil || tool.Name != delegation.ToolName || tool.Execute != nil || known || !remoteNeedsConfirmation(false, false, known) {
			t.Fatalf("delegate on Hand reuses the Mind tool contract: %+v, known=%t, err=%v", tool, known, err)
		}
		if target == nil && tool.Parameters != nil || target != nil && (tool.Parameters == nil || len(tool.Parameters.Properties) != 2) {
			t.Fatalf("delegate on Hand lost its advertised parameters: %+v", tool.Parameters)
		}
	}
}
