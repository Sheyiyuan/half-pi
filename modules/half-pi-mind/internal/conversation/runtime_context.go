package conversation

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/agentcore"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/executor/local"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

func runtimeContextProvider(db *store.Store, sessionID string, bridge *local.RemoteBridge, vaultSvc *vault.Service, allowLocalFallback bool, workDir string) func(context.Context) agentcore.RuntimeContextSnapshot {
	return func(ctx context.Context) agentcore.RuntimeContextSnapshot {
		snapshot, handPrincipalID := runtimeHandContext(ctx, bridge, allowLocalFallback, workDir)
		if vaultSvc != nil {
			var (
				metas []vault.SecretMeta
				err   error
			)
			switch {
			case handPrincipalID != "":
				metas, err = vaultSvc.ListForHand(snapshot.ActiveHandID, handPrincipalID)
			case snapshot.ActiveHandID == "":
				metas, err = vaultSvc.ListGlobal()
			}
			if err == nil && len(metas) > 0 {
				snapshot.AvailableSecrets = make([]agentcore.RuntimeSecret, 0, len(metas))
				for _, m := range metas {
					snapshot.AvailableSecrets = append(snapshot.AvailableSecrets, agentcore.RuntimeSecret{
						Name:        m.Name,
						Kind:        m.Kind,
						Description: m.Description,
					})
				}
			}
		}
		session, err := db.GetSession(sessionID)
		if err != nil || session == nil {
			return snapshot
		}
		snapshot.ActiveWorkspaceDir = strings.TrimSpace(session.ActiveWorkspaceDir)
		if session.ProjectID == "" {
			return snapshot
		}
		project, err := db.GetProject(ctx, session.ProjectID)
		if err != nil || project == nil {
			return snapshot
		}
		snapshot.ProjectID = project.ID
		snapshot.ProjectName = project.Name
		snapshot.ProjectDefaultHandID = project.DefaultHandID
		snapshot.ProjectWorkspaces = make([]agentcore.RuntimeProjectWorkspace, 0, len(project.Workspaces))
		for _, workspace := range project.Workspaces {
			status := "offline"
			if bridge != nil && bridge.Hub != nil && bridge.Hub.PeerByType(hub.PeerHand, workspace.HandID) != nil {
				status = "online"
			}
			snapshot.ProjectWorkspaces = append(snapshot.ProjectWorkspaces, agentcore.RuntimeProjectWorkspace{
				HandID:  workspace.HandID,
				Status:  status,
				WorkDir: workspace.WorkDir,
				Label:   workspace.Label,
			})
		}
		return snapshot
	}
}

func runtimeHandContext(ctx context.Context, bridge *local.RemoteBridge, allowLocalFallback bool, workDir string) (agentcore.RuntimeContextSnapshot, string) {
	handID := bridge.ActiveHand()
	if handID == "" {
		if !allowLocalFallback || len(bridge.Hub.PeersByType(hub.PeerHand)) > 0 {
			return agentcore.RuntimeContextSnapshot{HandStatus: "none"}, ""
		}
		snapshot := agentcore.RuntimeContextSnapshot{
			ActiveHandID: "local", HandStatus: "local", OS: runtime.GOOS, Arch: runtime.GOARCH, WorkDir: workDir,
		}
		if workDir != "" {
			snapshot.WorkspaceInstructions = tools.ReadWorkspaceInstructions(workDir)
		}
		return snapshot, ""
	}
	snapshot := agentcore.RuntimeContextSnapshot{ActiveHandID: handID, HandStatus: "offline"}
	peer := bridge.Hub.PeerByType(hub.PeerHand, handID)
	if peer == nil {
		return snapshot, ""
	}
	snapshot.HandStatus = "online"
	if peer.Info != nil {
		snapshot.OS, snapshot.Arch, snapshot.WorkDir = peer.Info.OS, peer.Info.Arch, peer.Info.WorkDir
		snapshot.Sandbox = formatHandSandbox(peer.Info.Sandbox)
	}
	query, cancel := context.WithTimeout(requestctx.WithAuxiliary(ctx), 2*time.Second)
	defer cancel()
	info, err := bridge.Authority.GetHandInfo(query, handID)
	if err == nil {
		if snapshot.WorkDir == "" && strings.TrimSpace(info.WorkDir) != "" {
			snapshot.WorkDir = info.WorkDir
		}
		if info.WorkDir == snapshot.WorkDir {
			snapshot.CustomTools = local.CustomHandToolNames(info.Tools)
			if advertisesWorkspaceInstructions(info.Tools) {
				result := local.ExecuteWorkspaceToolOnHand(query, bridge, local.HandCallOptions{
					Tool: "read_file", HandID: handID, TimeoutMs: 2000, Purpose: "读取工作区 AGENTS.md",
					Args: map[string]any{"path": "AGENTS.md", "workspace_instructions": true},
				})
				if view, ok := result.Data.(local.RemoteRunView); ok && result.Success && view.Status == protocol.RunSucceeded && !view.Truncated {
					_, snapshot.WorkspaceInstructions, _ = strings.Cut(result.Output, "\n")
				}
			}
		}
	}
	if bridge.Hub.PeerByType(hub.PeerHand, handID) != peer {
		// 快照仅采纳同一认证连接返回的工作区和工具。
		return agentcore.RuntimeContextSnapshot{ActiveHandID: handID, HandStatus: "offline"}, ""
	}
	return snapshot, peer.PrincipalID
}

func advertisesWorkspaceInstructions(tools []protocol.ToolInfo) bool {
	for _, tool := range tools {
		if tool.Name == "read_file" {
			properties, _ := tool.Parameters["properties"].(map[string]any)
			_, ok := properties["workspace_instructions"]
			return ok
		}
	}
	return false
}

func formatHandSandbox(info *protocol.SandboxInfo) string {
	if info == nil || strings.TrimSpace(info.Mode) == "" {
		return ""
	}
	backend := strings.TrimSpace(info.Backend)
	if backend == "" {
		backend = "none"
	}
	if !info.Available || backend == "none" {
		return fmt.Sprintf("%s (%s)", info.Mode, backend)
	}
	net := "off"
	if info.AllowNetwork {
		net = "on"
	}
	return fmt.Sprintf("%s (%s, net=%s)", info.Mode, backend, net)
}
