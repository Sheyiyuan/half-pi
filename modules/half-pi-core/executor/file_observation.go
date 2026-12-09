package executor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
)

// NewFileObservationBlock 将文件指纹编码为内部结果块。
func NewFileObservationBlock(obs FileObservation) ResultBlock {
	content, _ := json.Marshal(obs)
	return ResultBlock{Kind: ResultBlockFileObservation, Content: string(content)}
}

// ParseFileObservationBlock 校验内部结果块并读取文件指纹。
func ParseFileObservationBlock(block ResultBlock) (FileObservation, bool) {
	var obs FileObservation
	if block.Kind != ResultBlockFileObservation || block.Truncated || block.Title != "" || len(block.Warnings) != 0 ||
		len(block.Content) > MaxResultBlockBytes || json.Unmarshal([]byte(block.Content), &obs) != nil ||
		obs.CanonicalPath == "" || strings.ContainsRune(obs.CanonicalPath, 0) || obs.Size < 0 {
		return FileObservation{}, false
	}
	// Mind 和 Hand 可能运行在不同平台，两种绝对路径格式都可接收。
	path := obs.CanonicalPath
	if !filepath.IsAbs(path) && !strings.HasPrefix(path, "/") && !strings.HasPrefix(path, `\\`) &&
		!(len(path) >= 3 && path[1] == ':' && (path[2] == '/' || path[2] == '\\')) {
		return FileObservation{}, false
	}
	if obs.HashSkipped {
		return obs, obs.SHA256 == ""
	}
	digest, ok := strings.CutPrefix(obs.SHA256, "sha256:")
	decoded, err := hex.DecodeString(digest)
	return obs, ok && err == nil && len(decoded) == sha256.Size && digest == strings.ToLower(digest)
}

// StripInternalBlocks 移除内部结果块并返回其中有效的文件指纹。
func StripInternalBlocks(blocks []ResultBlock) ([]ResultBlock, []FileObservation) {
	var observations []FileObservation
	var visible []ResultBlock
	for _, block := range blocks {
		if block.Kind != ResultBlockFileObservation {
			visible = append(visible, block)
		} else if obs, ok := ParseFileObservationBlock(block); ok {
			observations = append(observations, obs)
		}
	}
	return visible, observations
}
