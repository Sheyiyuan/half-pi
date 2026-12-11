package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-face/internal/client"
)

type artifactDownloadResultMsg struct {
	generation     uint64
	conversationID string
	artifactID     string
	result         client.ArtifactDownloadResult
	err            error
}

func (m *Model) artifactsAvailable() bool {
	return m.activeID != "" && m.hasFeature(protocol.FaceFeatureArtifacts) && m.hasScope(protocol.FaceArtifactScope)
}

func (m *Model) getArtifactDownloader() client.ArtifactDownloader {
	if m.artifactDownloader != nil {
		return m.artifactDownloader
	}
	downloader, ok := m.connector.(client.ArtifactDownloader)
	if !ok {
		return nil
	}
	return downloader
}

func (m *Model) requestArtifactList(cursor string) (tea.Cmd, error) {
	if m.activeID == "" {
		return nil, fmt.Errorf("no persisted conversation is open")
	}
	if !m.hasFeature(protocol.FaceFeatureArtifacts) {
		return nil, fmt.Errorf("artifacts are unavailable on this Mind server")
	}
	if !m.hasScope(protocol.FaceArtifactScope) {
		return nil, fmt.Errorf("session read permission is required")
	}
	requestID, err := m.nextRequestID()
	if err != nil {
		return nil, err
	}
	return m.sendRequest(requestID, protocol.TypeFaceArtifactList,
		protocol.FaceArtifactList{RequestID: requestID, ConversationID: m.activeID, Cursor: cursor},
		pendingRequest{Operation: protocol.FaceOperationArtifactList, ConversationID: m.activeID})
}

func (m *Model) saveArtifact(artifactID, targetPath string) (tea.Cmd, error) {
	if m.activeID == "" {
		return nil, fmt.Errorf("no persisted conversation is open")
	}
	if !m.hasFeature(protocol.FaceFeatureArtifacts) {
		return nil, fmt.Errorf("artifacts are unavailable on this Mind server")
	}
	if !m.hasScope(protocol.FaceArtifactScope) {
		return nil, fmt.Errorf("session read permission is required")
	}
	downloader := m.getArtifactDownloader()
	if downloader == nil {
		return nil, fmt.Errorf("artifact downloader is unavailable")
	}
	resolvedID, expectedSHA256, err := m.resolveArtifactRef(artifactID)
	if err != nil {
		return nil, err
	}
	if !protocol.ValidArtifactID(resolvedID) {
		return nil, fmt.Errorf("invalid artifact ID %q", artifactID)
	}
	m.status = fmt.Sprintf("Downloading %s...", resolvedID)
	return downloadArtifactCmd(m.ctx, downloader, m.generation, m.activeID, resolvedID, targetPath, expectedSHA256), nil
}

func (m *Model) resolveArtifactRef(query string) (string, string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", "", fmt.Errorf("artifact ID is required")
	}
	conversation := m.activeConversation()
	if conversation == nil {
		return query, "", nil
	}
	if ref, ok := conversation.Artifacts[query]; ok {
		return ref.ArtifactID, ref.SHA256, nil
	}
	var matches []protocol.ArtifactRef
	for _, ref := range conversation.Artifacts {
		if strings.HasPrefix(ref.ArtifactID, query) {
			matches = append(matches, ref)
		}
	}
	if len(matches) == 1 {
		return matches[0].ArtifactID, matches[0].SHA256, nil
	}
	if len(matches) > 1 {
		return "", "", fmt.Errorf("ambiguous artifact ID prefix %q (%d matches)", query, len(matches))
	}
	return query, "", nil
}

func downloadArtifactCmd(
	ctx context.Context,
	downloader client.ArtifactDownloader,
	generation uint64,
	conversationID, artifactID, targetPath, expectedSHA256 string,
) tea.Cmd {
	return func() tea.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		result, err := downloader.DownloadArtifactToFile(ctx, artifactID, targetPath, expectedSHA256)
		return artifactDownloadResultMsg{
			generation:     generation,
			conversationID: conversationID,
			artifactID:     artifactID,
			result:         result,
			err:            err,
		}
	}
}

func (m *Model) applyArtifactListResult(conversationID string, data protocol.FaceArtifactListResult) {
	conversation := m.conversations[conversationID]
	if conversation == nil {
		return
	}
	if conversation.Artifacts == nil {
		conversation.Artifacts = make(map[string]protocol.ArtifactRef)
	}
	conversation.ArtifactOrder = conversation.ArtifactOrder[:0]
	for _, item := range data.Artifacts {
		clean := sanitizeArtifactRef(item)
		conversation.Artifacts[clean.ArtifactID] = clean
		conversation.ArtifactOrder = append(conversation.ArtifactOrder, clean.ArtifactID)
	}
	conversation.Notice = formatArtifactListNotice(data.Artifacts, data.NextCursor)
	m.status = fmt.Sprintf("Loaded %d artifact(s)", len(data.Artifacts))
}

func (m *Model) applyArtifactReadyEvent(conversation *conversationState, data protocol.FaceArtifactReadyEventData) {
	if conversation == nil || !m.hasFeature(protocol.FaceFeatureArtifacts) || !m.hasScope(protocol.FaceArtifactScope) {
		return
	}
	if conversation.Artifacts == nil {
		conversation.Artifacts = make(map[string]protocol.ArtifactRef)
	}
	clean := sanitizeArtifactRef(data)
	if _, exists := conversation.Artifacts[clean.ArtifactID]; !exists {
		conversation.ArtifactOrder = append([]string{clean.ArtifactID}, conversation.ArtifactOrder...)
	}
	conversation.Artifacts[clean.ArtifactID] = clean
	conversation.Notice = fmt.Sprintf("新产物已就绪: %s (%s) — /artifact save %s",
		clean.Filename, formatByteSize(clean.SizeBytes), clean.ArtifactID)
}

func sanitizeArtifactRef(ref protocol.ArtifactRef) protocol.ArtifactRef {
	ref.Filename = sanitizeRemoteText(ref.Filename)
	ref.Title = sanitizeRemoteText(ref.Title)
	ref.MediaType = sanitizeRemoteText(ref.MediaType)
	ref.HandID = sanitizeRemoteText(ref.HandID)
	return ref
}

func formatArtifactListNotice(artifacts []protocol.ArtifactRef, nextCursor string) string {
	if len(artifacts) == 0 {
		return "当前会话暂无可用产物 (artifacts)。"
	}
	var lines []string
	lines = append(lines, fmt.Sprintf("Artifacts (%d):", len(artifacts)))
	for _, item := range artifacts {
		clean := sanitizeArtifactRef(item)
		lines = append(lines, fmt.Sprintf("  %s  %s  %s  %s  %s  %s",
			formatArtifactShortID(clean.ArtifactID),
			clean.Filename,
			formatArtifactDirection(clean.Direction),
			formatByteSize(clean.SizeBytes),
			clean.MediaType,
			formatArtifactExpiry(clean.ExpiresAt),
		))
	}
	if nextCursor != "" {
		lines = append(lines, "  (更多产物未显示)")
	}
	lines = append(lines, "使用 /artifact save <artifact_id> [target_path] 保存到本地。")
	return strings.Join(lines, "\n")
}

func formatArtifactShortID(id string) string {
	if len(id) <= 18 {
		return id
	}
	return id[:15] + "..."
}

func formatArtifactDirection(dir protocol.ArtifactDirection) string {
	switch dir {
	case protocol.ArtifactHandToFace:
		return "Hand→Face"
	case protocol.ArtifactFaceToHand:
		return "Face→Hand"
	default:
		return string(dir)
	}
}

func formatArtifactExpiry(expiresAt string) string {
	if expiresAt == "" {
		return "ready"
	}
	parsed, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil {
		return sanitizeRemoteText(expiresAt)
	}
	if time.Now().After(parsed) {
		return "已过期"
	}
	return "有效期至 " + parsed.Local().Format("01-02 15:04")
}

func formatByteSize(size int64) string {
	switch {
	case size >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(size)/(1<<30))
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(size)/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(size)/(1<<10))
	default:
		return fmt.Sprintf("%d B", size)
	}
}

func formatArtifactDownloadSuccess(res client.ArtifactDownloadResult) string {
	prefix := res.SHA256
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}
	return fmt.Sprintf("已保存 %s (%s) -> %s (sha256: %s...)",
		sanitizeRemoteText(res.Filename), formatByteSize(res.SizeBytes), sanitizeRemoteText(res.Path), prefix)
}

func formatArtifactDownloadError(err error) string {
	switch {
	case errors.Is(err, client.ErrArtifactGone):
		return "下载失败: 产物已过期或已删除"
	case errors.Is(err, client.ErrArtifactUnauthorized), errors.Is(err, client.ErrArtifactForbidden):
		return "下载失败: 无权限访问该产物"
	case errors.Is(err, client.ErrArtifactNotFound):
		return "下载失败: 产物不存在"
	case errors.Is(err, client.ErrArtifactExists):
		return "下载失败: 目标文件已存在（未覆盖）"
	case errors.Is(err, client.ErrArtifactDigestMismatch):
		return "下载失败: SHA-256 校验失败"
	default:
		return "下载失败: " + sanitizeRemoteText(err.Error())
	}
}
