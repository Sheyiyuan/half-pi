package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

var (
	// ErrArtifactUnauthorized 表示下载产物时凭据无效或已失效。
	ErrArtifactUnauthorized = errors.New("artifact download unauthorized")
	// ErrArtifactForbidden 表示当前主体无权访问目标产物。
	ErrArtifactForbidden = errors.New("artifact download forbidden")
	// ErrArtifactNotFound 表示目标产物不存在。
	ErrArtifactNotFound = errors.New("artifact not found")
	// ErrArtifactGone 表示目标产物已过期或已删除。
	ErrArtifactGone = errors.New("artifact expired or deleted")
	// ErrArtifactExists 表示目标路径已存在文件，拒绝覆盖。
	ErrArtifactExists = errors.New("target file already exists")
	// ErrArtifactDigestMismatch 表示下载内容的 SHA-256 校验失败。
	ErrArtifactDigestMismatch = errors.New("artifact SHA-256 mismatch")
)

// ArtifactDownloader 定义从 Mind 流式下载产物到本地文件的能力。
type ArtifactDownloader interface {
	DownloadArtifactToFile(ctx context.Context, artifactID, targetPath, expectedSHA256 string) (ArtifactDownloadResult, error)
}

// ArtifactDownloadResult 描述已落盘保存的产物元数据。
type ArtifactDownloadResult struct {
	ArtifactID string
	Filename   string
	Path       string
	MediaType  string
	SizeBytes  int64
	SHA256     string
}

// DownloadArtifactToFile 使用 Dialer 的配置和凭据流式下载产物并原子落盘。
func (d *Dialer) DownloadArtifactToFile(ctx context.Context, artifactID, targetPath, expectedSHA256 string) (ArtifactDownloadResult, error) {
	if d == nil {
		return ArtifactDownloadResult{}, fmt.Errorf("Face Dialer is required")
	}
	httpClient, err := facehttp.NewHTTPClient(d.caPath())
	if err != nil {
		return ArtifactDownloadResult{}, err
	}
	defer httpClient.CloseIdleConnections()
	return DownloadArtifactToFile(ctx, httpClient, d.serverURL, facehttp.Credentials{Token: d.token}, artifactID, targetPath, expectedSHA256)
}

// DownloadArtifactToFile 通过认证 HTTP 请求流式下载产物，校验 SHA-256 后原子写入目标文件。
func DownloadArtifactToFile(
	ctx context.Context,
	httpClient *http.Client,
	serverURL string,
	credentials facehttp.Credentials,
	artifactID, targetPath, expectedSHA256 string,
) (ArtifactDownloadResult, error) {
	if httpClient == nil {
		return ArtifactDownloadResult{}, fmt.Errorf("Face HTTP client is required")
	}
	if !protocol.ValidArtifactID(artifactID) {
		return ArtifactDownloadResult{}, fmt.Errorf("invalid artifact ID %q", artifactID)
	}
	server, err := facehttp.ParseServerURL(serverURL)
	if err != nil {
		return ArtifactDownloadResult{}, err
	}
	if credentials.Token == "" {
		return ArtifactDownloadResult{}, fmt.Errorf("Face credentials are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	endpoint := *server
	endpoint.Path = facehttp.ArtifactUploadPath + "/" + url.PathEscape(artifactID)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return ArtifactDownloadResult{}, fmt.Errorf("create artifact download request: %w", err)
	}
	setArtifactAuthorization(request, credentials)

	response, err := httpClient.Do(request)
	if err != nil {
		return ArtifactDownloadResult{}, fmt.Errorf("download artifact: %w", err)
	}
	defer response.Body.Close()

	if err := mapArtifactStatusError(response.StatusCode); err != nil {
		return ArtifactDownloadResult{}, err
	}

	filename := parseArtifactFilename(response.Header.Get("Content-Disposition"), artifactID)
	destPath, err := resolveArtifactTargetPath(targetPath, filename)
	if err != nil {
		return ArtifactDownloadResult{}, err
	}
	if _, err := os.Stat(destPath); err == nil {
		return ArtifactDownloadResult{}, fmt.Errorf("%w: %s", ErrArtifactExists, destPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return ArtifactDownloadResult{}, fmt.Errorf("inspect target path: %w", err)
	}

	absPath, err := filepath.Abs(destPath)
	if err != nil {
		absPath = destPath
	}

	dir := filepath.Dir(destPath)
	tmpFile, err := os.CreateTemp(dir, ".half-pi-artifact-*")
	if err != nil {
		return ArtifactDownloadResult{}, fmt.Errorf("create temporary artifact file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleaned := false
	defer func() {
		if !cleaned {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmpFile, hasher), response.Body)
	if err != nil {
		return ArtifactDownloadResult{}, fmt.Errorf("stream artifact body: %w", err)
	}
	if response.ContentLength >= 0 && written != response.ContentLength {
		return ArtifactDownloadResult{}, fmt.Errorf("artifact download truncated: wrote %d of %d bytes", written, response.ContentLength)
	}

	actualSHA256 := hex.EncodeToString(hasher.Sum(nil))
	if headerSHA := normalizeSHA256(response.Header.Get("X-Artifact-SHA256")); headerSHA != "" && actualSHA256 != headerSHA {
		return ArtifactDownloadResult{}, fmt.Errorf("%w: header=%s actual=%s", ErrArtifactDigestMismatch, headerSHA, actualSHA256)
	}
	if wantSHA := normalizeSHA256(expectedSHA256); wantSHA != "" && actualSHA256 != wantSHA {
		return ArtifactDownloadResult{}, fmt.Errorf("%w: expected=%s actual=%s", ErrArtifactDigestMismatch, wantSHA, actualSHA256)
	}

	if err := tmpFile.Close(); err != nil {
		return ArtifactDownloadResult{}, fmt.Errorf("close temporary artifact file: %w", err)
	}
	if _, err := os.Stat(destPath); err == nil {
		return ArtifactDownloadResult{}, fmt.Errorf("%w: %s", ErrArtifactExists, destPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return ArtifactDownloadResult{}, fmt.Errorf("inspect target path: %w", err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return ArtifactDownloadResult{}, fmt.Errorf("save artifact file: %w", err)
	}
	cleaned = true

	mediaType := response.Header.Get("Content-Type")
	if parsedType, _, err := mime.ParseMediaType(mediaType); err == nil && parsedType != "" {
		mediaType = parsedType
	}
	return ArtifactDownloadResult{
		ArtifactID: artifactID,
		Filename:   filename,
		Path:       absPath,
		MediaType:  mediaType,
		SizeBytes:  written,
		SHA256:     actualSHA256,
	}, nil
}

func setArtifactAuthorization(request *http.Request, credentials facehttp.Credentials) {
	if credentials.ApplicationKey == "" {
		request.Header.Set("Authorization", "Bearer "+credentials.Token)
		return
	}
	request.SetBasicAuth(credentials.Label, credentials.Token+"."+credentials.ApplicationKey)
}

func mapArtifactStatusError(statusCode int) error {
	switch statusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		return ErrArtifactUnauthorized
	case http.StatusForbidden:
		return ErrArtifactForbidden
	case http.StatusNotFound:
		return ErrArtifactNotFound
	case http.StatusGone:
		return ErrArtifactGone
	default:
		return &facehttp.StatusError{StatusCode: statusCode}
	}
}

func parseArtifactFilename(contentDisposition, artifactID string) string {
	fallback := artifactID + ".bin"
	if contentDisposition == "" {
		return fallback
	}
	_, params, err := mime.ParseMediaType(contentDisposition)
	if err != nil {
		return fallback
	}
	name := sanitizeArtifactFilename(params["filename"])
	if name == "" {
		return fallback
	}
	return name
}

func sanitizeArtifactFilename(raw string) string {
	normalized := strings.ReplaceAll(raw, "\\", "/")
	base := path.Base(strings.TrimSpace(normalized))
	var builder strings.Builder
	for _, r := range base {
		if r == '/' || r == '\\' || unicode.IsControl(r) {
			continue
		}
		builder.WriteRune(r)
	}
	clean := strings.TrimSpace(builder.String())
	clean = filepath.Base(clean)
	if clean == "" || clean == "." || clean == ".." {
		return ""
	}
	return clean
}

func resolveArtifactTargetPath(targetPath, filename string) (string, error) {
	trimmed := strings.TrimSpace(targetPath)
	if trimmed == "" {
		return filename, nil
	}
	info, err := os.Stat(trimmed)
	if err == nil && info.IsDir() {
		return filepath.Join(trimmed, filename), nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect target path: %w", err)
	}
	if strings.HasSuffix(trimmed, "/") || strings.HasSuffix(trimmed, string(filepath.Separator)) {
		return "", fmt.Errorf("target directory does not exist: %s", trimmed)
	}
	return trimmed, nil
}

func normalizeSHA256(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}
