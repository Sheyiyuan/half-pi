package tools

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

// MaxObservationHashBytes 是先读后写守卫计算完整摘要的最大文件大小。
const MaxObservationHashBytes = 16 << 20

const binaryProbeBytes = 8 << 10

func canonicalFilePath(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return filepath.Clean(absolute)
	}
	return resolved
}

func fileDigest(content []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(content))
}

func fileObservation(path string, info os.FileInfo, content []byte) executor.FileObservation {
	obs := executor.FileObservation{CanonicalPath: path, Size: info.Size(), MtimeUnixNs: info.ModTime().UnixNano()}
	if obs.Size > MaxObservationHashBytes {
		obs.HashSkipped = true
	} else {
		obs.SHA256 = fileDigest(content)
	}
	return obs
}

func observationData(obs executor.FileObservation) map[string]any {
	return map[string]any{
		"canonical_path": obs.CanonicalPath, "sha256": obs.SHA256, "size": obs.Size,
		"mtime_unix_ns": obs.MtimeUnixNs, "hash_skipped": obs.HashSkipped,
	}
}

// isBinary 检查前缀，忽略采样边界处尚未读取完整的 UTF-8 字符。
func isBinary(sample []byte, partial bool) bool {
	controls := 0
	length := len(sample)
	for len(sample) > 0 {
		if partial && !utf8.FullRune(sample) {
			break
		}
		r, size := utf8.DecodeRune(sample)
		if r == 0 || r == utf8.RuneError && size == 1 {
			return true
		}
		if r < ' ' && r != '\n' && r != '\r' && r != '\t' && r != '\f' || r >= 0x7f && r <= 0x9f {
			controls++
		}
		sample = sample[size:]
	}
	return controls*10 > length
}
