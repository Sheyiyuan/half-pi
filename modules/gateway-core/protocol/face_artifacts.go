package protocol

import (
	"fmt"
	"mime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// FaceArtifactScope 是列出、查询、下载和删除会话产物所需的权限。Mind 还须核验会话归属。
	FaceArtifactScope = FaceScopeSessionsRead
	// TypeFaceArtifactList 按会话分页列出可用产物。
	TypeFaceArtifactList = "face.artifact.list"
	// TypeFaceArtifactGet 查询会话产物的元数据和状态。
	TypeFaceArtifactGet = "face.artifact.get"
	// TypeFaceArtifactDelete 提前删除会话产物。
	TypeFaceArtifactDelete = "face.artifact.delete"
	// FaceOperationArtifactList 标识产物列表命令的接纳及结果。
	FaceOperationArtifactList FaceOperation = "artifact.list"
	// FaceOperationArtifactGet 标识产物查询命令的接纳及结果。
	FaceOperationArtifactGet FaceOperation = "artifact.get"
	// FaceOperationArtifactDelete 标识产物删除命令的接纳及结果。
	FaceOperationArtifactDelete FaceOperation = "artifact.delete"
	// FaceEventArtifactReady 表示会话产物已经提交，可以下载。
	FaceEventArtifactReady FaceEventType = "artifact.ready"
	// FaceErrorArtifactNotFound 对未知与不可访问的产物使用同一错误。
	FaceErrorArtifactNotFound FaceErrorCode = "artifact_not_found"
	// MaxFaceArtifactListLimit 限制每页返回的产物数量。
	MaxFaceArtifactListLimit = 128
	// MaxFaceChatArtifactIDs 限制单次 Chat 引用的唯一产物数量。
	MaxFaceChatArtifactIDs = 16

	// MaxArtifactIDBytes 限制产物标识的字节数。
	MaxArtifactIDBytes   = 128
	maxArtifactTextBytes = 1024
)

// ArtifactDirection 标识产物的传输方向。
type ArtifactDirection string

const (
	// ArtifactHandToFace 表示工作区文件交付给 Face。
	ArtifactHandToFace ArtifactDirection = "hand_to_face"
	// ArtifactFaceToHand 表示 Face 文件投递到工作区。
	ArtifactFaceToHand ArtifactDirection = "face_to_hand"
)

// ArtifactStatus 标识已提交产物当前的可用状态。
type ArtifactStatus string

const (
	// ArtifactReady 表示产物可下载。
	ArtifactReady ArtifactStatus = "ready"
	// ArtifactExpired 表示产物已过期。
	ArtifactExpired ArtifactStatus = "expired"
	// ArtifactDeleted 表示产物已删除。
	ArtifactDeleted ArtifactStatus = "deleted"
)

// ArtifactRef 是已提交产物的会话元数据。
type ArtifactRef struct {
	ArtifactID     string            `json:"artifact_id"`
	ConversationID string            `json:"conversation_id"`
	Direction      ArtifactDirection `json:"direction"`
	Filename       string            `json:"filename"`
	Title          string            `json:"title,omitempty"`
	MediaType      string            `json:"media_type"`
	SizeBytes      int64             `json:"size_bytes"`
	SHA256         string            `json:"sha256"`
	HandID         string            `json:"hand_id,omitempty"`
	RunID          string            `json:"run_id,omitempty"`
	Previewable    bool              `json:"previewable"`
	CreatedAt      string            `json:"created_at"`
	ExpiresAt      string            `json:"expires_at"`
}

// UnmarshalJSON 解码产物元数据并校验零值字段是否实际存在。
func (ref *ArtifactRef) UnmarshalJSON(data []byte) error {
	type artifactRef ArtifactRef
	var value struct {
		artifactRef
		SizeBytes   *int64 `json:"size_bytes"`
		Previewable *bool  `json:"previewable"`
	}
	if err := decodeFacePayload(data, &value); err != nil {
		return err
	}
	if value.SizeBytes == nil || value.Previewable == nil {
		return fmt.Errorf("size_bytes and previewable are required")
	}
	*ref = ArtifactRef(value.artifactRef)
	ref.SizeBytes = *value.SizeBytes
	ref.Previewable = *value.Previewable
	return nil
}

// ArtifactPublication 是 Hand 回传的上传回执。Mind 按已提交记录生成 Face 的 ArtifactRef。
type ArtifactPublication struct {
	ArtifactID string `json:"artifact_id"`
	Filename   string `json:"filename"`
	MediaType  string `json:"media_type"`
	SizeBytes  int64  `json:"size_bytes"`
	SHA256     string `json:"sha256"`
}

// FaceArtifactList 请求从不透明游标继续分页读取本会话可用产物。
type FaceArtifactList struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	Cursor         string `json:"cursor,omitempty"`
	Limit          int    `json:"limit,omitempty"`
}

// FaceArtifactGet 查询本会话内单个产物。
type FaceArtifactGet struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	ArtifactID     string `json:"artifact_id"`
}

// FaceArtifactDelete 请求提前删除本会话内单个产物。
type FaceArtifactDelete FaceArtifactGet

// FaceArtifactListResult 返回可用产物，空游标表示已到末页。
type FaceArtifactListResult struct {
	Artifacts  []ArtifactRef `json:"artifacts"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

// FaceArtifactGetResult 返回产物的原始元数据与当前状态。
type FaceArtifactGetResult struct {
	Artifact ArtifactRef    `json:"artifact"`
	Status   ArtifactStatus `json:"status"`
}

// FaceArtifactDeleteResult 确认产物已删除。
type FaceArtifactDeleteResult struct {
	ArtifactID string         `json:"artifact_id"`
	Status     ArtifactStatus `json:"status"`
}

// FaceArtifactReadyEventData 是 artifact.ready 的已提交产物元数据。
type FaceArtifactReadyEventData = ArtifactRef

// ValidArtifactID 校验产物标识的路径段格式。
func ValidArtifactID(id string) bool {
	if len(id) > MaxArtifactIDBytes {
		return false
	}
	suffix, found := strings.CutPrefix(id, "art_")
	if !found || suffix == "" {
		return false
	}
	for _, char := range suffix {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9') {
			return false
		}
	}
	return true
}

// ValidateFaceChatArtifactIDs 校验单轮 Chat 的产物标识格式、数量和唯一性。
func ValidateFaceChatArtifactIDs(ids []string) error {
	if len(ids) > MaxFaceChatArtifactIDs {
		return fmt.Errorf("artifact_ids exceeds %d items", MaxFaceChatArtifactIDs)
	}
	seen := make(map[string]struct{}, len(ids))
	for i, id := range ids {
		if !ValidArtifactID(id) {
			return fmt.Errorf("invalid artifact_ids[%d]", i)
		}
		if _, duplicate := seen[id]; duplicate {
			return fmt.Errorf("artifact_ids must be unique")
		}
		seen[id] = struct{}{}
	}
	return nil
}

func validateFaceArtifactList(query FaceArtifactList) error {
	if !validFaceReportID(query.RequestID, MaxFaceReportEvidenceIDBytes) ||
		!validFaceReportID(query.ConversationID, MaxFaceReportEvidenceIDBytes) ||
		query.Cursor != "" && !validFaceReportID(query.Cursor, MaxFaceReportEvidenceIDBytes) ||
		query.Limit < 0 || query.Limit > MaxFaceArtifactListLimit {
		return fmt.Errorf("invalid artifact list query")
	}
	return nil
}

func validateFaceArtifactQuery(query FaceArtifactGet) error {
	if !validFaceReportID(query.RequestID, MaxFaceReportEvidenceIDBytes) ||
		!validFaceReportID(query.ConversationID, MaxFaceReportEvidenceIDBytes) ||
		!ValidArtifactID(query.ArtifactID) {
		return fmt.Errorf("invalid artifact query")
	}
	return nil
}

func validateFaceArtifactListResult(page FaceArtifactListResult) error {
	if page.Artifacts == nil || len(page.Artifacts) > MaxFaceArtifactListLimit ||
		page.NextCursor != "" && (len(page.Artifacts) == 0 || !validFaceReportID(page.NextCursor, MaxFaceReportEvidenceIDBytes)) {
		return fmt.Errorf("invalid artifact list page")
	}
	seen := make(map[string]struct{}, len(page.Artifacts))
	for index, artifact := range page.Artifacts {
		if err := validateArtifactRef(artifact); err != nil {
			return fmt.Errorf("artifacts[%d]: %w", index, err)
		}
		if artifact.ConversationID != page.Artifacts[0].ConversationID {
			return fmt.Errorf("artifact page mixes conversations")
		}
		if _, duplicate := seen[artifact.ArtifactID]; duplicate {
			return fmt.Errorf("duplicate artifact ID")
		}
		seen[artifact.ArtifactID] = struct{}{}
	}
	return nil
}

func validateFaceArtifactGetResult(result FaceArtifactGetResult) error {
	switch result.Status {
	case ArtifactReady, ArtifactExpired, ArtifactDeleted:
		return validateArtifactRef(result.Artifact)
	default:
		return fmt.Errorf("invalid artifact status")
	}
}

func validateArtifactRef(ref ArtifactRef) error {
	if !ValidArtifactMetadata(ref.ArtifactID, ref.Filename, ref.MediaType, ref.SizeBytes, ref.SHA256) ||
		!validFaceReportID(ref.ConversationID, MaxFaceReportEvidenceIDBytes) ||
		ref.HandID != "" && !validFaceReportID(ref.HandID, MaxFaceReportEvidenceIDBytes) ||
		ref.RunID != "" && !validFaceReportID(ref.RunID, MaxFaceReportEvidenceIDBytes) ||
		!validArtifactText(ref.Title) {
		return fmt.Errorf("invalid artifact metadata")
	}
	if ref.Direction != ArtifactHandToFace && ref.Direction != ArtifactFaceToHand {
		return fmt.Errorf("invalid artifact direction")
	}
	created, err := time.Parse(time.RFC3339Nano, ref.CreatedAt)
	if err != nil || created.IsZero() {
		return fmt.Errorf("invalid artifact created_at")
	}
	expires, err := time.Parse(time.RFC3339Nano, ref.ExpiresAt)
	if err != nil || !expires.After(created) {
		return fmt.Errorf("invalid artifact expires_at")
	}
	if ref.Previewable {
		switch ref.MediaType {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
		default:
			return fmt.Errorf("artifact media type cannot be previewed")
		}
	}
	return nil
}

// ValidArtifactMetadata 校验产物的数据传输元数据。
func ValidArtifactMetadata(id, filename, mediaType string, size int64, sha256 string) bool {
	if !ValidArtifactID(id) || size < 0 || !validArtifactSHA256(sha256) ||
		!validArtifactText(filename) || strings.TrimSpace(filename) == "" ||
		filename == "." || filename == ".." || strings.ContainsAny(filename, `/\:`) ||
		!validArtifactText(mediaType) {
		return false
	}
	media, _, err := mime.ParseMediaType(mediaType)
	return err == nil && strings.Contains(media, "/")
}

func validArtifactSHA256(digest string) bool {
	return len(digest) == 64 && validSHA256Digest("sha256:"+digest)
}

func validArtifactText(text string) bool {
	return len(text) <= maxArtifactTextBytes && utf8.ValidString(text) && strings.IndexFunc(text, unicode.IsControl) == -1
}
