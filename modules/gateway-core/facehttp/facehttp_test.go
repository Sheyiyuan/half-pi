package facehttp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func TestHTTPSFaceConnection(t *testing.T) {
	creds := Credentials{Label: "face", Token: strings.Repeat("a", 32), ApplicationKey: strings.Repeat("b", 32)}
	response := Session{SessionID: "stream", ClientID: creds.Label, ServerID: "mind"}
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
	if registered.Type != protocol.TypeRegistered || registered.Seq != 1 || registered.SessionID != response.SessionID {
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

func TestOpenAPICommandAndEventRoutes(t *testing.T) {
	var spec struct {
		OpenAPI string                     `json:"openapi"`
		Paths   map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(OpenAPI(), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.OpenAPI != "3.1.0" || len(spec.Paths) != len(commandPayloads)+2 {
		t.Fatalf("invalid OpenAPI path list: %v", spec.Paths)
	}
	for typ := range commandPayloads {
		path, ok := CommandPath(typ)
		if command, known := CommandType(path); !ok || !known || command != typ || len(spec.Paths[path]) == 0 {
			t.Fatalf("invalid Face command mapping: %q -> %q -> %q", typ, path, command)
		}
	}
	for _, path := range []string{EventsPath, OpenAPIPath, "/api/v1/chat.stop", "/api/v1/chat.cancel", "/api/v1/chat/", "/ws"} {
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
