// Package facehttp 定义 Face 的 HTTPS command 和 SSE 事件契约。
package facehttp

import (
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

const apiPrefix = "/api/v1/"

const (
	// EventsPath 是认证后建立 Face 事件流的地址。
	EventsPath = apiPrefix + "events"
	// ArtifactUploadPath 是认证后向会话上传文件的地址。
	ArtifactUploadPath = apiPrefix + "artifacts"
	// ArtifactDownloadPattern 是认证后下载会话产物的路径模板。
	ArtifactDownloadPattern = ArtifactUploadPath + "/{artifact_id}"
	// ArtifactConversationIDHeader 指定二进制上传所属的会话。
	ArtifactConversationIDHeader = "X-Conversation-ID"
	// ArtifactFilenameHeader 指定二进制上传的文件名。
	ArtifactFilenameHeader = "X-Filename"
	// OpenAPIPath 是 OpenAPI 文档的地址。
	OpenAPIPath = apiPrefix + "openapi.json"
	// SessionHeader 把 POST 请求绑定到同一主体的事件流。
	SessionHeader = "Half-Pi-Session-ID"
	// EventStreamContentType 是 SSE 响应的媒体类型。
	EventStreamContentType = "text/event-stream"
	// MaxPayloadBytes 是单条 HTTP command 或 SSE 事件的 JSON 上限。
	MaxPayloadBytes = 7 << 20
)

// Session 是事件流就绪后发送的连接元数据。
type Session struct {
	SessionID string `json:"session_id"`
	ClientID  string `json:"client_id"`
	ServerID  string `json:"server_id"`
}

// ParseServerURL 校验 HTTPS 服务根地址。
func ParseServerURL(value string) (*url.URL, error) {
	server, err := url.Parse(value)
	if err != nil || server.Scheme != "https" || server.Hostname() == "" {
		return nil, fmt.Errorf("server.url must be an absolute https:// URL")
	}
	if server.User != nil {
		return nil, fmt.Errorf("server.url must not contain user info")
	}
	if (server.Path != "" && server.Path != "/") || server.RawPath != "" || server.RawQuery != "" || server.ForceQuery || server.Fragment != "" {
		return nil, fmt.Errorf("server.url must identify the service root without a query or fragment")
	}
	return server, nil
}

// CommandPath 返回现有 Face command 对应的 POST 路径。
func CommandPath(typ string) (string, bool) {
	if !protocol.IsFaceCommandType(typ) {
		return "", false
	}
	return apiPrefix + strings.ReplaceAll(strings.TrimPrefix(typ, "face."), ".", "/"), true
}

// CommandType 返回 POST 路径对应的 Face command。
func CommandType(path string) (string, bool) {
	name, ok := strings.CutPrefix(path, apiPrefix)
	if !ok {
		return "", false
	}
	typ := "face." + strings.ReplaceAll(name, "/", ".")
	canonical, ok := CommandPath(typ)
	if !ok || canonical != path {
		return "", false
	}
	return typ, true
}

// ReadBearerToken 从 HTTP Authorization 头读取 Face token。
func ReadBearerToken(request *http.Request) (token string, ok bool) {
	scheme, token, found := strings.Cut(request.Header.Get("Authorization"), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimLeft(token, " ")
	if !validSecret(token) {
		return "", false
	}
	return token, true
}

// ReadCredentials 从 HTTP Authorization 头读取凭据。Bearer 只返回 token，Basic 同时返回 label 和 application key。
func ReadCredentials(request *http.Request) (label, token, applicationKey string, ok bool) {
	if token, ok := ReadBearerToken(request); ok {
		return "", token, "", true
	}
	label, password, authenticated := request.BasicAuth()
	token, applicationKey, hasBoth := strings.Cut(password, ".")
	if !authenticated || label == "" || len(label) > 64 || !hasBoth || !validSecret(token) || !validSecret(applicationKey) {
		return "", "", "", false
	}
	return label, token, applicationKey, true
}

func validSecret(raw string) bool {
	if len(raw) != 32 {
		return false
	}
	decoded, err := hex.DecodeString(raw)
	return err == nil && hex.EncodeToString(decoded) == raw
}
