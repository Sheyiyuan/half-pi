package remoteexec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
)

const deviceInfoTimeout = 2 * time.Second

var (
	// ErrDeviceConnectionChanged 表示原认证连接已无法承接调用。
	ErrDeviceConnectionChanged = errors.New("device_connection_changed")
	// ErrDeviceWorkspaceChanged 表示 Hand 工作区与调用绑定的工作区不符。
	ErrDeviceWorkspaceChanged = errors.New("device_workspace_changed")
	// ErrDeviceContractChanged 表示 Hand 工具契约已经变化或无效。
	ErrDeviceContractChanged = errors.New("device_contract_changed")
	// ErrDeviceInfoUnavailable 表示无法验证当前连接上的工具契约。
	ErrDeviceInfoUnavailable = errors.New("device_info_unavailable")
)

// DeviceToolBinding 将单次调用绑定到已认证连接、工作区及当前工具定义。
type DeviceToolBinding struct {
	peer      *hub.Peer
	name      string
	workspace string
	digest    [sha256.Size]byte
}

// Digests 返回可持久化的工作区和工具契约摘要。
func (b DeviceToolBinding) Digests() (workspace, contract string) {
	return lifecycle.HashString(b.workspace), "sha256:" + hex.EncodeToString(b.digest[:])
}

type taskEvidenceBindingKey struct{}

// WithTaskEvidenceBinding 将证据查询固定到验证过的 Hand 连接。
func WithTaskEvidenceBinding(ctx context.Context, binding DeviceToolBinding) context.Context {
	return context.WithValue(ctx, taskEvidenceBindingKey{}, binding.peer)
}

// BindDeviceTool 获取目标连接的动态契约。没有公开该工具时返回空定义，保留显式调用的兼容语义。
func (a *Authority) BindDeviceTool(ctx context.Context, peer *hub.Peer, name string) (DeviceToolBinding, *protocol.ToolInfo, error) {
	if peer == nil {
		return DeviceToolBinding{}, nil, ErrHandOffline
	}
	if a.Hub.PeerByType(hub.PeerHand, peer.ID) != peer {
		return DeviceToolBinding{}, nil, ErrDeviceConnectionChanged
	}
	query, cancel := context.WithTimeout(ctx, deviceInfoTimeout)
	defer cancel()
	info, err := a.handInfoForPeer(query, peer)
	if err != nil {
		if a.Hub.PeerByType(hub.PeerHand, peer.ID) != peer {
			return DeviceToolBinding{}, nil, ErrDeviceConnectionChanged
		}
		return DeviceToolBinding{}, nil, fmt.Errorf("%w: %w", ErrDeviceInfoUnavailable, err)
	}
	if peer.Info == nil || strings.TrimSpace(info.WorkDir) == "" || info.WorkDir != peer.Info.WorkDir {
		return DeviceToolBinding{}, nil, ErrDeviceWorkspaceChanged
	}
	var tool *protocol.ToolInfo
	for i := range info.Tools {
		if info.Tools[i].Name != name {
			continue
		}
		if tool != nil || info.Tools[i].Parameters == nil {
			return DeviceToolBinding{}, nil, ErrDeviceContractChanged
		}
		tool = &info.Tools[i]
	}
	contract, err := json.Marshal(tool)
	if err != nil {
		return DeviceToolBinding{}, nil, fmt.Errorf("%w: %w", ErrDeviceContractChanged, err)
	}
	return DeviceToolBinding{peer: peer, name: name, workspace: info.WorkDir, digest: sha256.Sum256(contract)}, tool, nil
}

// RevalidateDeviceTool 在派发前重新查询原连接并核对已绑定的工具契约。
func (a *Authority) RevalidateDeviceTool(ctx context.Context, binding DeviceToolBinding) error {
	current, _, err := a.BindDeviceTool(ctx, binding.peer, binding.name)
	if err != nil {
		return err
	}
	if current.workspace != binding.workspace {
		return ErrDeviceWorkspaceChanged
	}
	if current.digest != binding.digest {
		return ErrDeviceContractChanged
	}
	return nil
}
