package facehttp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func TestReadCredentials(t *testing.T) {
	token := strings.Repeat("a", 32)
	key := strings.Repeat("b", 32)
	for _, test := range []struct {
		name   string
		header string
		label  string
		token  string
		key    string
	}{
		{name: "bearer", header: "Bearer " + token, token: token},
		{name: "bearer scheme case", header: "bEaReR  " + token, token: token},
		{name: "basic", header: "Basic " + base64.StdEncoding.EncodeToString([]byte("face:"+token+"."+key)), label: "face", token: token, key: key},
		{name: "missing"},
		{name: "missing bearer token", header: "Bearer"},
		{name: "bearer extra data", header: "Bearer " + token + "." + key},
		{name: "invalid bearer token", header: "Bearer " + strings.Repeat("z", 32)},
		{name: "basic missing key", header: "Basic " + base64.StdEncoding.EncodeToString([]byte("face:"+token))},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, EventsPath, nil)
			request.Header.Set("Authorization", test.header)
			label, token, key, ok := ReadCredentials(request)
			if ok != (test.token != "") || label != test.label || token != test.token || key != test.key {
				t.Fatal("unexpected credentials")
			}
			var wantBearer string
			if test.key == "" {
				wantBearer = test.token
			}
			bearer, ok := ReadBearerToken(request)
			if bearer != wantBearer || ok != (wantBearer != "") {
				t.Fatal("unexpected Bearer token")
			}
		})
	}
}

func TestHTTPSFaceConnection(t *testing.T) {
	token := strings.Repeat("a", 32)
	t.Run("Bearer", func(t *testing.T) {
		testHTTPSFaceConnection(t, Credentials{Token: token})
	})
	t.Run("Basic", func(t *testing.T) {
		testHTTPSFaceConnection(t, Credentials{Label: "face", Token: token, ApplicationKey: strings.Repeat("b", 32)})
	})
}

func testHTTPSFaceConnection(t *testing.T, creds Credentials) {
	t.Helper()
	response := Session{SessionID: "stream", ClientID: "face", ServerID: "mind"}
	ready, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	body.WriteString(": heartbeat\n\n")
	if err := WriteEvent(&body, protocol.TypeRegistered, ready); err != nil {
		t.Fatal(err)
	}
	if err := WriteEvent(&body, protocol.TypeFaceAccepted, json.RawMessage(`{"request_id":"chat-id","operation":"chat"}`)); err != nil {
		t.Fatal(err)
	}
	var posted bool
	network := &http.Client{Transport: fixtureTransport(func(request *http.Request) (*http.Response, error) {
		label, token, key, ok := ReadCredentials(request)
		if !ok || label != creds.Label || token != creds.Token || key != creds.ApplicationKey || request.URL.Scheme != "https" {
			t.Fatal("invalid outbound authentication")
		}
		switch request.URL.Path {
		case EventsPath:
			if request.Method != http.MethodGet || request.Header.Get("Accept") != EventStreamContentType {
				t.Fatal("invalid events request")
			}
			headers := make(http.Header)
			headers.Set("Content-Type", EventStreamContentType+"; charset=utf-8")
			headers.Set(SessionHeader, response.SessionID)
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(&body)}, nil
		case "/api/v1/chat":
			payload, err := io.ReadAll(request.Body)
			if err != nil || string(payload) != `{"request_id":"chat-id","content":"hello"}` {
				t.Fatalf("invalid command payload: %s, %v", payload, err)
			}
			if request.Method != http.MethodPost || request.Header.Get(SessionHeader) != response.SessionID || request.Header.Get("Content-Type") != "application/json" {
				t.Fatal("invalid command HTTP metadata")
			}
			posted = true
			return &http.Response{StatusCode: http.StatusAccepted, Body: http.NoBody}, nil
		default:
			t.Fatalf("unexpected HTTP request: %s", request.URL.Path)
			return nil, nil
		}
	})}
	client, err := Dial(context.Background(), network, "https://mind.example", creds)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	registered := client.RegisteredEnvelope()
	if registered.Type != protocol.TypeRegistered || registered.Seq != 1 || registered.SessionID != response.SessionID || registered.To != response.ClientID {
		t.Fatalf("local ready envelope = %+v", registered)
	}
	err = client.Send(protocol.Envelope{
		MsgID: "local-only", Type: protocol.TypeFaceChat, Payload: json.RawMessage(`{"request_id":"chat-id","content":"hello"}`),
	})
	if err != nil || !posted {
		t.Fatalf("post: sent=%t, err=%v", posted, err)
	}
	accepted, err := client.Read()
	if err != nil || accepted.Type != protocol.TypeFaceAccepted || accepted.Seq != 2 || accepted.From != "mind" || accepted.To != "face" {
		t.Fatalf("local reply envelope = %+v, %v", accepted, err)
	}
}

func TestSendContextCancellationAndCloseWipeCredentials(t *testing.T) {
	credentials := Credentials{Label: "face", Token: strings.Repeat("a", 32), ApplicationKey: strings.Repeat("b", 32)}
	started := make(chan struct{}, 1)
	network := &http.Client{Transport: fixtureTransport(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == EventsPath {
			headers := make(http.Header)
			headers.Set("Content-Type", EventStreamContentType)
			headers.Set(SessionHeader, "session")
			body := strings.NewReader("event: registered\ndata: {\"session_id\":\"session\",\"client_id\":\"face\",\"server_id\":\"mind\"}\n\n")
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(body)}, nil
		}
		started <- struct{}{}
		<-request.Context().Done()
		return nil, request.Context().Err()
	})}
	client, err := Dial(t.Context(), network, "https://mind.example", credentials)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	env := protocol.Envelope{Type: protocol.TypeFaceCapabilitiesGet, Payload: []byte(`{}`)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- client.SendContext(ctx, env) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("send did not reach the transport")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled send: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("transport did not observe caller cancellation")
	}
	go func() { result <- client.Send(env) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("second send did not reach the transport")
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("connection closed during send: %v", err)
	}
	var zero [32]byte
	if !bytes.Equal(client.token, zero[:]) || !bytes.Equal(client.applicationKey, zero[:]) {
		t.Fatal("client still holds credentials after close")
	}
	if err := client.Send(env); !errors.Is(err, context.Canceled) {
		t.Fatalf("send after close: %v", err)
	}
}

func TestOpenAPICommandAndEventRoutes(t *testing.T) {
	var spec struct {
		OpenAPI string                     `json:"openapi"`
		Paths   map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(OpenAPI(), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.OpenAPI != "3.1.0" || len(spec.Paths) != len(commandPayloads)+4 {
		t.Fatalf("OpenAPI version = %s, path count = %d", spec.OpenAPI, len(spec.Paths))
	}
	for typ := range commandPayloads {
		path, ok := CommandPath(typ)
		if command, known := CommandType(path); !ok || !known || command != typ || len(spec.Paths[path]) == 0 {
			t.Fatalf("invalid Face command mapping: %q -> %q -> %q", typ, path, command)
		}
	}
	for _, path := range []string{EventsPath, OpenAPIPath, ArtifactUploadPath, ArtifactDownloadPattern, "/api/v1/artifacts/art_example", "/api/v1/chat.stop", "/api/v1/chat.cancel", "/api/v1/chat/", "/ws"} {
		if _, ok := CommandType(path); ok {
			t.Fatalf("command route accepted %q", path)
		}
	}
	for event := range eventPayloads {
		if !bytes.Contains(spec.Paths[EventsPath], []byte(`"`+event+`"`)) {
			t.Fatalf("OpenAPI events omit %q", event)
		}
	}
}

func TestEventReaderRejectsOversizedPayload(t *testing.T) {
	const part = "data: "
	input := "event: face.result\n" + part + strings.Repeat("a", MaxPayloadBytes) + "\n" + part + "b\n\n"
	if _, _, err := NewEventReader(strings.NewReader(input)).Read(); err == nil {
		t.Fatal("accepted an oversized multi-line SSE event")
	}
}

func TestArtifactReadySSEEnvelope(t *testing.T) {
	ref := protocol.ArtifactRef{
		ArtifactID: "art_0123456789abcdef0123456789abcdef", ConversationID: "conversation", Direction: protocol.ArtifactHandToFace,
		Filename: "report.csv", MediaType: "text/csv; charset=utf-8", SizeBytes: 18, SHA256: strings.Repeat("a", 64),
		CreatedAt: "2026-12-01T00:00:00Z", ExpiresAt: "2026-12-08T00:00:00Z",
	}
	data, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(protocol.FaceEvent{
		EventSeq: 1, ConversationID: ref.ConversationID, Type: protocol.FaceEventArtifactReady,
		Source: "artifact", Level: protocol.FaceEventLevelInfo, Message: "Artifact ready", Data: data, Timestamp: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	var stream bytes.Buffer
	if err := WriteEvent(&stream, string(protocol.FaceEventArtifactReady), data); err == nil {
		t.Fatal("domain event accepted as a top-level SSE type")
	}
	if err := WriteEvent(&stream, protocol.TypeFaceEvent, payload); err != nil {
		t.Fatal(err)
	}
	typ, received, err := NewEventReader(&stream).Read()
	if err != nil || typ != protocol.TypeFaceEvent || !bytes.Equal(payload, received) {
		t.Fatalf("received %s %s: %v", typ, received, err)
	}
	if err := protocol.ValidateFacePayload(typ, received); err != nil {
		t.Fatal(err)
	}
}

func TestOpenAPIModelOptions(t *testing.T) {
	type modelSchema struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	var spec struct {
		Paths map[string]struct {
			Post struct {
				RequestBody struct {
					Content map[string]struct {
						Schema modelSchema `json:"schema"`
					} `json:"content"`
				} `json:"requestBody"`
				Result modelSchema `json:"x-face-result-data"`
			} `json:"post"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(OpenAPI(), &spec); err != nil {
		t.Fatal(err)
	}
	path, _ := CommandPath(protocol.TypeFaceModelUpsert)
	operation := spec.Paths[path].Post
	for _, schema := range []modelSchema{operation.RequestBody.Content["application/json"].Schema, operation.Result} {
		if !bytes.Contains(schema.Properties["default_reasoning_effort"], []byte(`"max"`)) ||
			!bytes.Contains(schema.Properties["context_window_options"], []byte(`"maxItems": 16`)) {
			t.Fatalf("missing model option constraints: %+v", schema.Properties)
		}
		for _, name := range schema.Required {
			if name == "default_reasoning_effort" || name == "context_window_options" {
				t.Fatalf("%s must be optional", name)
			}
		}
	}
}
