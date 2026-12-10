package executor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

// ArtifactPublication 是已发布文件的回执。Mind 根据持久记录补齐 Face 所需的会话和生命周期元数据。
type ArtifactPublication struct {
	ArtifactID string `json:"artifact_id"`
	Filename   string `json:"filename"`
	MediaType  string `json:"media_type"`
	SizeBytes  int64  `json:"size_bytes"`
	SHA256     string `json:"sha256"`
}

// Validate 校验文件发布回执的元数据。
func (p ArtifactPublication) Validate() error {
	if !ValidArtifactID(p.ArtifactID) {
		return fmt.Errorf("invalid artifact_id")
	}
	if !security.ValidArtifactFilename(p.Filename) {
		return fmt.Errorf("invalid artifact filename")
	}
	mediaType, _, err := mime.ParseMediaType(p.MediaType)
	if err != nil || !strings.Contains(mediaType, "/") || len(p.MediaType) > 1024 ||
		!utf8.ValidString(p.MediaType) || strings.IndexFunc(p.MediaType, unicode.IsControl) >= 0 {
		return fmt.Errorf("invalid artifact media_type")
	}
	if p.SizeBytes < 0 {
		return fmt.Errorf("invalid artifact size_bytes")
	}
	var digest [sha256.Size]byte
	if len(p.SHA256) != hex.EncodedLen(len(digest)) || p.SHA256 != strings.ToLower(p.SHA256) {
		return fmt.Errorf("invalid artifact sha256")
	}
	if _, err := hex.Decode(digest[:], []byte(p.SHA256)); err != nil {
		return fmt.Errorf("invalid artifact sha256: %w", err)
	}
	return nil
}

// ValidArtifactID 检查文件产物 ID 的格式。
func ValidArtifactID(artifactID string) bool {
	id, ok := strings.CutPrefix(artifactID, "art_")
	return ok && id != "" && len(artifactID) <= 128 && strings.IndexFunc(id, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9')
	}) < 0
}

// ParseArtifactBlock 读取并校验工具执行侧的发布回执。
func ParseArtifactBlock(block ResultBlock) (ArtifactPublication, error) {
	if block.Kind != ResultBlockArtifact || block.Truncated || !utf8.ValidString(block.Content) || len(block.Content) > MaxResultBlockBytes {
		return ArtifactPublication{}, fmt.Errorf("expected a complete artifact block")
	}
	var value struct {
		ArtifactPublication
		SizeBytes *int64 `json:"size_bytes"`
	}
	decoder := json.NewDecoder(strings.NewReader(block.Content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return ArtifactPublication{}, fmt.Errorf("decode artifact publication: %w", err)
	}
	if decoder.Decode(&struct{}{}) != io.EOF || value.SizeBytes == nil {
		return ArtifactPublication{}, fmt.Errorf("expected one artifact publication with size_bytes")
	}
	publication := value.ArtifactPublication
	publication.SizeBytes = *value.SizeBytes
	return publication, publication.Validate()
}
