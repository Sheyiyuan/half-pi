package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestVersionDoesNotRequireConfig(t *testing.T) {
	var output, logs bytes.Buffer
	if err := run(context.Background(), []string{"--version"}, bytes.NewReader(nil), &output, &logs); err != nil {
		t.Fatal(err)
	}
	if output.String() != "half-pi-face version dev\n" || logs.Len() != 0 {
		t.Fatalf("output=%q logs=%q", output.String(), logs.String())
	}
}

func TestTUIModeRejectsNonTerminalBeforeDial(t *testing.T) {
	path := filepath.Join(t.TempDir(), "face.toml")
	content := `[server]
url = "https://127.0.0.1:1"
token = "00112233445566778899aabbccddeeff"

[face]
mode = "tui"
`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	var output, logs bytes.Buffer
	err := run(context.Background(), []string{"--config", path}, bytes.NewReader(nil), &output, &logs)
	if err == nil || !strings.Contains(err.Error(), "--mode headless") {
		t.Fatalf("non-terminal TUI error = %v", err)
	}
}

func TestHeadlessUsesBearerWithLegacyConfig(t *testing.T) {
	const token = "00112233445566778899aabbccddeeff"
	const sessionID = "stream"
	commandPath, _ := facehttp.CommandPath(protocol.TypeFaceCapabilitiesGet)
	posted := make(chan struct{}, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("request must authenticate with the Face token")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == facehttp.EventsPath:
			w.Header().Set("Content-Type", facehttp.EventStreamContentType)
			w.Header().Set(facehttp.SessionHeader, sessionID)
			ready := json.RawMessage(`{"session_id":"stream","client_id":"registered-face","server_id":"mind"}`)
			if err := facehttp.WriteEvent(w, protocol.TypeRegistered, ready); err != nil {
				t.Error(err)
				return
			}
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case r.Method == http.MethodPost && r.URL.Path == commandPath:
			if r.Header.Get(facehttp.SessionHeader) != sessionID {
				t.Error("command must be bound to the registered SSE session")
			}
			posted <- struct{}{}
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	caPath := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "face.toml")
	content := `[server]
token = "` + token + `"
application_key = "ffeeddccbbaa99887766554433221100"

[face]
id = "old-face"
mode = "headless"
`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	args := []string{"--config", path, "--server", server.URL, "--tls-ca-file", caPath, "--mode", "headless"}
	input := strings.NewReader(`{"type":"face.capabilities.get","payload":{"request_id":"capabilities"}}` + "\n")
	var output, logs bytes.Buffer
	if err := run(ctx, args, input, &output, &logs); err != nil {
		t.Fatal(err)
	}
	select {
	case <-posted:
	default:
		t.Fatal("headless CLI did not send its command")
	}
	var ready protocol.Envelope
	if err := json.Unmarshal(output.Bytes(), &ready); err != nil || ready.Type != protocol.TypeRegistered || ready.To != "registered-face" {
		t.Fatalf("registered envelope = %+v, %v", ready, err)
	}
}
