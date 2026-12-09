package agentcore

import (
	"bytes"
	"container/list"
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

const (
	localFileNode       = "local"
	maxObservedFileKeys = 512
)

type observedFileKey struct {
	node string
	path string
}

type observedFile struct {
	key observedFileKey
	obs executor.FileObservation
}

type observedFileTable struct {
	entries    map[observedFileKey]*list.Element
	lru        list.List
	generation uint64
}

// PrepareFileWriteGuard 将会话观测绑定到即将审批的文件写入参数。
func (c *Core) PrepareFileWriteGuard(targetNode, tool string, rawArgs json.RawMessage) (json.RawMessage, error) {
	if tool != "edit_file" && tool != "write_file" {
		return rawArgs, nil
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("解析文件写入参数: %w", err)
	}
	var path string
	if len(args["path"]) == 0 || json.Unmarshal(args["path"], &path) != nil || path == "" {
		return nil, fmt.Errorf("path 必须是非空字符串")
	}
	delete(args, "expected_sha256")
	delete(args, "require_not_exists")
	key := observedFileKey{node: targetNode, path: filepath.Clean(path)}
	c.stateMu.Lock()
	element := c.observedFiles.entries[key]
	var obs executor.FileObservation
	if element != nil {
		c.observedFiles.lru.MoveToFront(element)
		obs = element.Value.(observedFile).obs
	}
	c.stateMu.Unlock()

	if element == nil {
		if tool == "edit_file" {
			return nil, fmt.Errorf("修改文件前必须先调用 read_file 读取该文件")
		}
		args["require_not_exists"] = json.RawMessage("true")
	} else if obs.HashSkipped || obs.SHA256 == "" {
		if tool == "edit_file" {
			return nil, fmt.Errorf("文件超过 16 MiB 完整摘要上限，拒绝整文件 edit_file")
		}
		return nil, fmt.Errorf("文件超过 16 MiB 完整摘要上限，拒绝覆写")
	} else {
		args["expected_sha256"], _ = json.Marshal(obs.SHA256)
	}
	return json.Marshal(args)
}

// RecordFileObservation 按设备登记请求路径及其规范路径的文件指纹。
func (c *Core) RecordFileObservation(targetNode, requestedPath string, obs executor.FileObservation) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.observedFiles.record(targetNode, requestedPath, obs)
}

// FileObservationRecorder 返回在当前观测代内有效的结果登记函数。
func (c *Core) FileObservationRecorder() func(string, string, executor.FileObservation) {
	c.stateMu.RLock()
	generation := c.observedFiles.generation
	c.stateMu.RUnlock()
	return func(targetNode, requestedPath string, obs executor.FileObservation) {
		c.stateMu.Lock()
		defer c.stateMu.Unlock()
		if c.observedFiles.generation == generation {
			c.observedFiles.record(targetNode, requestedPath, obs)
		}
	}
}

func (t *observedFileTable) record(targetNode, requestedPath string, obs executor.FileObservation) {
	if obs.CanonicalPath == "" {
		return
	}
	if t.entries == nil {
		t.entries = make(map[observedFileKey]*list.Element)
	}
	canonical := filepath.Clean(obs.CanonicalPath)
	// 从任一已知别名写入时，刷新同一文件的所有别名。
	for _, element := range t.entries {
		entry := element.Value.(observedFile)
		if entry.key.node == targetNode && filepath.Clean(entry.obs.CanonicalPath) == canonical {
			element.Value = observedFile{key: entry.key, obs: obs}
		}
	}
	for _, path := range []string{requestedPath, canonical} {
		if path == "" {
			continue
		}
		key := observedFileKey{node: targetNode, path: filepath.Clean(path)}
		entry := observedFile{key: key, obs: obs}
		if element := t.entries[key]; element != nil {
			element.Value = entry
			t.lru.MoveToFront(element)
		} else {
			t.entries[key] = t.lru.PushFront(entry)
		}
	}
	for len(t.entries) > maxObservedFileKeys {
		oldest := t.lru.Back()
		delete(t.entries, oldest.Value.(observedFile).key)
		t.lru.Remove(oldest)
	}
}

// ClearObservedFiles 清空会话文件观测，后续写入需要重新读取文件。
func (c *Core) ClearObservedFiles() {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.observedFiles.clear()
}

func (t *observedFileTable) clear() {
	clear(t.entries)
	t.lru.Init()
	t.generation++
}

// ObserveActiveSummary 在提交新压缩摘要后使旧文件观测失效。
func (c *Core) ObserveActiveSummary(summaryID string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.observeActiveSummaryLocked(summaryID)
}

func (c *Core) observeActiveSummaryLocked(summaryID string) {
	if summaryID != "" && c.lastActiveSummaryID != summaryID {
		c.observedFiles.clear()
		c.lastActiveSummaryID = summaryID
	}
}

func fileObservationTool(name string) bool {
	return name == "read_file" || name == "edit_file" || name == "write_file"
}

func filePathArgument(raw json.RawMessage) string {
	var args struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(raw, &args)
	return args.Path
}

// bindFileInvocation keeps lifecycle transformations from retargeting an approved freshness check.
func bindFileInvocation(name string, raw json.RawMessage) func(executor.Invocation) error {
	return func(transformed executor.Invocation) error {
		if !fileObservationTool(name) && !fileObservationTool(transformed.Tool) {
			return nil
		}
		if transformed.Tool != name {
			return fmt.Errorf("工具变换不能改变文件观测调用的工具")
		}
		var before, after map[string]json.RawMessage
		_ = json.Unmarshal(raw, &before)
		_ = json.Unmarshal(transformed.Args, &after)
		if filePathArgument(raw) != filePathArgument(transformed.Args) ||
			!bytes.Equal(before["workspace_instructions"], after["workspace_instructions"]) ||
			!bytes.Equal(before["expected_sha256"], after["expected_sha256"]) ||
			!bytes.Equal(before["require_not_exists"], after["require_not_exists"]) {
			return fmt.Errorf("工具变换不能改变已绑定的文件路径或写入守卫")
		}
		return nil
	}
}
