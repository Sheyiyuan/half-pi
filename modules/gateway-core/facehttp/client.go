package facehttp

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

const requestTimeout = 10 * time.Second

// Credentials 是 Face HTTPS 请求使用的长期凭据。仅设 Token 时使用 Bearer。设置 ApplicationKey 时使用旧版 Basic。
type Credentials struct {
	Label          string
	Token          string
	ApplicationKey string
}

// StatusError 表示 Mind 拒绝了 HTTP 请求。
type StatusError struct {
	StatusCode int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("Face HTTP request failed with status %d", e.StatusCode)
}

// IsPermanentConnectionError 判断自动重试能否解决连接错误。
func IsPermanentConnectionError(err error) bool {
	var certError *tls.CertificateVerificationError
	if errors.As(err, &certError) {
		return true
	}
	var status *StatusError
	if !errors.As(err, &status) {
		return false
	}
	switch status.StatusCode {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUpgradeRequired:
		return true
	default:
		return false
	}
}

// NewHTTPClient 创建验证服务证书且拒绝重定向的 Face HTTP 客户端。
func NewHTTPClient(caFile string) (*http.Client, error) {
	var roots *x509.CertPool
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read Face TLS CA file: %w", err)
		}
		roots, err = x509.SystemCertPool()
		if err != nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("Face TLS CA file does not contain a PEM certificate")
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

// Client 持有一条已认证的 Face 事件流，并通过 HTTPS 发送 command。
type Client struct {
	server         *url.URL
	httpClient     *http.Client
	label          string
	token          []byte
	applicationKey []byte
	ctx            context.Context
	cancel         context.CancelFunc
	body           io.ReadCloser
	events         *EventReader
	local          *protocol.Session
	registered     protocol.Envelope
	writeMu        sync.Mutex
	closeOnce      sync.Once
	closeErr       error
}

// Dial 建立已认证的 HTTPS Face 事件流并读取就绪消息。
func Dial(ctx context.Context, httpClient *http.Client, serverURL string, credentials Credentials) (*Client, error) {
	if httpClient == nil {
		return nil, fmt.Errorf("Face HTTP client is required")
	}
	server, err := ParseServerURL(serverURL)
	if err != nil {
		return nil, err
	}
	if !validSecret(credentials.Token) || (credentials.ApplicationKey != "" &&
		(credentials.Label == "" || len(credentials.Label) > 64 || !validSecret(credentials.ApplicationKey))) {
		return nil, fmt.Errorf("valid Face credentials are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	request, err := newRequest(ctx, http.MethodGet, server, EventsPath, nil)
	if err != nil {
		cancel()
		return nil, err
	}
	setAuthorization(request, credentials.Label, credentials.Token, credentials.ApplicationKey)
	request.Header.Set("Accept", EventStreamContentType)
	timer := time.AfterFunc(requestTimeout, cancel)
	defer timer.Stop()
	response, err := httpClient.Do(request)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("open Face event stream: %w", err)
	}
	client, err := readSession(response, credentials, server, httpClient, ctx, cancel)
	if err != nil {
		cancel()
		_ = response.Body.Close()
		return nil, err
	}
	return client, nil
}

func readSession(response *http.Response, credentials Credentials, server *url.URL, httpClient *http.Client, ctx context.Context, cancel context.CancelFunc) (*Client, error) {
	if response.StatusCode != http.StatusOK {
		return nil, &StatusError{StatusCode: response.StatusCode}
	}
	contentType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || contentType != EventStreamContentType {
		return nil, fmt.Errorf("Mind did not return a Face event stream")
	}
	sessionID := response.Header.Get(SessionHeader)
	if len(sessionID) == 0 || len(sessionID) > 128 {
		return nil, fmt.Errorf("Face event stream is missing a valid session header")
	}
	events := NewEventReader(response.Body)
	typ, payload, err := events.Read()
	if err != nil {
		return nil, fmt.Errorf("read Face ready event: %w", err)
	}
	ready, err := protocol.StrictDecode[Session](payload)
	if err != nil || typ != protocol.TypeRegistered || ready.SessionID != sessionID ||
		ready.ServerID == "" || ready.ClientID == "" || len(ready.ClientID) > 64 ||
		(credentials.ApplicationKey != "" && ready.ClientID != credentials.Label) {
		return nil, fmt.Errorf("invalid Mind Face ready event")
	}
	local, err := protocol.NewSession(ready.ServerID, ready.ClientID, ready.SessionID)
	if err != nil {
		return nil, err
	}
	registered, err := protocol.NewEnvelope("", protocol.TypeRegistered, protocol.Registered{
		ProtocolVersion: protocol.ProtocolVersion, ClientID: ready.ClientID, ServerID: ready.ServerID, SessionID: ready.SessionID,
	})
	if err != nil {
		return nil, err
	}
	stamped, err := local.Stamp(*registered)
	if err != nil {
		return nil, err
	}
	return &Client{
		server: server, httpClient: httpClient, label: credentials.Label, ctx: ctx, cancel: cancel,
		token: []byte(credentials.Token), applicationKey: []byte(credentials.ApplicationKey),
		body: response.Body, events: events, local: local, registered: stamped,
	}, nil
}

// RegisteredEnvelope 返回供本地 Face 客户端使用的就绪消息。
func (client *Client) RegisteredEnvelope() protocol.Envelope { return client.registered }

// Send 将本地 command 的 JSON payload 发送到 HTTPS 操作路径。
func (client *Client) Send(env protocol.Envelope) error {
	return client.SendContext(client.ctx, env)
}

// SendContext 使用调用方上下文发送本地 command，连接关闭时同时取消请求。
func (client *Client) SendContext(ctx context.Context, env protocol.Envelope) error {
	path, ok := CommandPath(env.Type)
	if !ok || len(env.Payload) > MaxPayloadBytes {
		return fmt.Errorf("invalid Face command")
	}
	client.writeMu.Lock()
	defer client.writeMu.Unlock()
	if err := client.ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	stop := context.AfterFunc(client.ctx, cancel)
	defer stop()
	if err := ctx.Err(); err != nil {
		return err
	}
	request, err := newRequest(ctx, http.MethodPost, client.server, path, bytes.NewReader(env.Payload))
	if err != nil {
		return err
	}
	setAuthorization(request, client.label, string(client.token), string(client.applicationKey))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(SessionHeader, client.local.SessionID)
	response, err := client.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("send Face command: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		return &StatusError{StatusCode: response.StatusCode}
	}
	return nil
}

// Read 返回一条 SSE 消息及本地 Face 客户端所用的连接字段。
func (client *Client) Read() (protocol.Envelope, error) {
	typ, payload, err := client.events.Read()
	if err != nil {
		return protocol.Envelope{}, err
	}
	if !protocol.IsFaceServerMessageType(typ) {
		return protocol.Envelope{}, fmt.Errorf("unexpected Face SSE message type %q", typ)
	}
	return client.local.Stamp(protocol.Envelope{Type: typ, Payload: payload})
}

// Close 结束活动事件流及在途请求，清零连接所持有的秘密。
func (client *Client) Close() error {
	client.closeOnce.Do(func() {
		client.cancel()
		client.closeErr = client.body.Close()
		client.writeMu.Lock()
		clear(client.token)
		clear(client.applicationKey)
		client.writeMu.Unlock()
		client.httpClient.CloseIdleConnections()
	})
	return client.closeErr
}

func newRequest(ctx context.Context, method string, server *url.URL, path string, body io.Reader) (*http.Request, error) {
	endpoint := *server
	endpoint.Path = path
	request, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return nil, fmt.Errorf("create Face HTTPS request: %w", err)
	}
	return request, nil
}

func setAuthorization(request *http.Request, label, token, applicationKey string) {
	if applicationKey == "" {
		request.Header.Set("Authorization", "Bearer "+token)
		return
	}
	request.SetBasicAuth(label, token+"."+applicationKey)
}
