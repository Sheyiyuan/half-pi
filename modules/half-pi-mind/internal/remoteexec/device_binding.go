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

var emptyToolContractDigest = sha256.Sum256([]byte("null"))

type cachedHandInfo struct {
	workDir     string
	tools       map[string]*protocol.ToolInfo
	toolDigests map[string][sha256.Size]byte
	invalid     map[string]bool
}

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

func (a *Authority) evictHandInfo(peer *hub.Peer) {
	if peer == nil {
		return
	}
	a.handInfoMu.Lock()
	delete(a.handInfoCache, peer)
	a.handInfoMu.Unlock()
}

func (a *Authority) evictHandInfoByID(handID string, keep *hub.Peer) {
	if handID == "" {
		return
	}
	a.handInfoMu.Lock()
	for cachedPeer := range a.handInfoCache {
		if cachedPeer != keep && cachedPeer.ID == handID {
			delete(a.handInfoCache, cachedPeer)
		}
	}
	a.handInfoMu.Unlock()
}

func (a *Authority) cachedHandInfo(peer *hub.Peer) (*cachedHandInfo, bool) {
	a.handInfoMu.RLock()
	entry, ok := a.handInfoCache[peer]
	a.handInfoMu.RUnlock()
	return entry, ok
}

func (a *Authority) storeHandInfo(peer *hub.Peer, entry *cachedHandInfo) {
	a.handInfoMu.Lock()
	if a.handInfoCache == nil {
		a.handInfoCache = make(map[*hub.Peer]*cachedHandInfo)
	}
	for cachedPeer := range a.handInfoCache {
		if cachedPeer != peer && cachedPeer.ID == peer.ID {
			delete(a.handInfoCache, cachedPeer)
		}
	}
	a.handInfoCache[peer] = entry
	a.handInfoMu.Unlock()
}

func buildCachedHandInfo(info protocol.HandInfoResp) *cachedHandInfo {
	entry := &cachedHandInfo{
		workDir:     info.WorkDir,
		tools:       make(map[string]*protocol.ToolInfo, len(info.Tools)),
		toolDigests: make(map[string][sha256.Size]byte, len(info.Tools)),
		invalid:     make(map[string]bool),
	}
	for i := range info.Tools {
		tool := info.Tools[i]
		name := tool.Name
		if _, exists := entry.tools[name]; exists || entry.invalid[name] || tool.Parameters == nil {
			delete(entry.tools, name)
			delete(entry.toolDigests, name)
			entry.invalid[name] = true
			continue
		}
		contract, err := json.Marshal(&tool)
		if err != nil {
			entry.invalid[name] = true
			continue
		}
		entry.tools[name] = &tool
		entry.toolDigests[name] = sha256.Sum256(contract)
	}
	return entry
}

// BindDeviceTool 按认证连接缓存目标 Hand 的动态契约，避免每次远程工具派发都重复查询与哈希。
// 没有公开该工具时返回空定义，保留显式调用的兼容语义。
func (a *Authority) BindDeviceTool(ctx context.Context, peer *hub.Peer, name string) (DeviceToolBinding, *protocol.ToolInfo, error) {
	if peer == nil {
		return DeviceToolBinding{}, nil, ErrHandOffline
	}
	if a.Hub.PeerByType(hub.PeerHand, peer.ID) != peer {
		a.evictHandInfo(peer)
		return DeviceToolBinding{}, nil, ErrDeviceConnectionChanged
	}
	entry, ok := a.cachedHandInfo(peer)
	if !ok {
		query, cancel := context.WithTimeout(ctx, deviceInfoTimeout)
		defer cancel()
		info, err := a.handInfoForPeer(query, peer)
		if err != nil {
			if a.Hub.PeerByType(hub.PeerHand, peer.ID) != peer {
				a.evictHandInfo(peer)
				return DeviceToolBinding{}, nil, ErrDeviceConnectionChanged
			}
			return DeviceToolBinding{}, nil, fmt.Errorf("%w: %w", ErrDeviceInfoUnavailable, err)
		}
		if peer.Info == nil || strings.TrimSpace(info.WorkDir) == "" || info.WorkDir != peer.Info.WorkDir {
			return DeviceToolBinding{}, nil, ErrDeviceWorkspaceChanged
		}
		entry = buildCachedHandInfo(info)
		a.storeHandInfo(peer, entry)
	}
	if peer.Info == nil || strings.TrimSpace(entry.workDir) == "" || entry.workDir != peer.Info.WorkDir {
		a.evictHandInfo(peer)
		return DeviceToolBinding{}, nil, ErrDeviceWorkspaceChanged
	}
	if entry.invalid[name] {
		return DeviceToolBinding{}, nil, ErrDeviceContractChanged
	}
	tool := entry.tools[name]
	digest := emptyToolContractDigest
	if tool != nil {
		digest = entry.toolDigests[name]
	}
	return DeviceToolBinding{peer: peer, name: name, workspace: entry.workDir, digest: digest}, tool, nil
}

// RevalidateDeviceTool 在派发前核对原认证连接和工作区是否一致，不再重复发起 HandInfoReq 或重新哈希全量 schema。
func (a *Authority) RevalidateDeviceTool(_ context.Context, binding DeviceToolBinding) error {
	if binding.peer == nil {
		return ErrHandOffline
	}
	if a.Hub.PeerByType(hub.PeerHand, binding.peer.ID) != binding.peer {
		a.evictHandInfo(binding.peer)
		return ErrDeviceConnectionChanged
	}
	if binding.peer.Info == nil || strings.TrimSpace(binding.workspace) == "" || binding.peer.Info.WorkDir != binding.workspace {
		a.evictHandInfo(binding.peer)
		return ErrDeviceWorkspaceChanged
	}
	return nil
}
