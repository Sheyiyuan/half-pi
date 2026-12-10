package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
)

func TestFaceAPICORS(t *testing.T) {
	const allowed = "https://web.example.com"
	for _, tc := range []struct {
		name      string
		method    string
		origin    string
		allowlist []string
		status    int
		matched   bool
	}{
		{"OpenAPI", http.MethodGet, allowed, []string{allowed}, http.StatusOK, true},
		{"normalized OpenAPI", http.MethodGet, allowed, []string{"https://WEB.EXAMPLE.COM:443"}, http.StatusOK, true},
		{"unallowed OpenAPI", http.MethodGet, "https://other.example.com", []string{allowed}, http.StatusOK, false},
		{"no Origin", http.MethodGet, "", []string{allowed}, http.StatusOK, false},
		{"preflight", http.MethodOptions, allowed, []string{allowed}, http.StatusNoContent, true},
		{"different scheme", http.MethodOptions, "http://web.example.com", []string{allowed}, http.StatusForbidden, false},
		{"different port", http.MethodOptions, allowed + ":5173", []string{allowed}, http.StatusForbidden, false},
		{"different host", http.MethodOptions, allowed + ".other.example.com", []string{allowed}, http.StatusForbidden, false},
		{"path", http.MethodOptions, allowed + "/", []string{allowed}, http.StatusForbidden, false},
		{"multiple origins", http.MethodOptions, allowed + ", " + allowed, []string{allowed}, http.StatusForbidden, false},
		{"missing Origin", http.MethodOptions, "", []string{allowed}, http.StatusForbidden, false},
		{"CORS disabled", http.MethodOptions, allowed, nil, http.StatusForbidden, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, err := newFaceHTTPGateway(hub.New()).routes(config.ServerConfig{CORSAllowedOrigins: tc.allowlist})
			if err != nil {
				t.Fatal(err)
			}
			path := facehttp.OpenAPIPath
			if tc.method == http.MethodOptions {
				path, _ = facehttp.CommandPath(protocol.TypeFaceCapabilitiesGet)
			}
			request := httptest.NewRequest(tc.method, path, nil)
			if tc.origin != "" {
				request.Header.Set("Origin", tc.origin)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.status {
				t.Fatalf("status = %d, want %d", response.Code, tc.status)
			}
			var origin, vary string
			if tc.matched {
				origin = tc.origin
			}
			if len(tc.allowlist) > 0 {
				vary = "Origin"
			}
			checkFaceAPIHeaders(t, response.Header(), origin, vary, "no-store")
			if tc.status == http.StatusNoContent {
				checkWebHeaders(t, response.Header(), map[string]string{
					"Access-Control-Allow-Methods": "GET, POST, OPTIONS",
					"Access-Control-Allow-Headers": "Authorization, Content-Type, Half-Pi-Session-ID, Accept",
					"Access-Control-Max-Age":       "600",
				})
			}
		})
	}
}

func TestFaceAPIBrowserSession(t *testing.T) {
	const origin = "http://localhost:5173"
	const token, key = "11111111111111111111111111111111", "22222222222222222222222222222222"
	h := hub.New()
	h.OnHandshake(func(hub.PeerKey) (hub.Authentication, error) {
		return hub.Authentication{Token: token, ApplicationKey: key, PrincipalID: "browser"}, nil
	})
	gateway := newFaceHTTPGateway(h)
	handler, err := gateway.routes(config.ServerConfig{CORSAllowedOrigins: []string{origin}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gateway.close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	request := httptest.NewRequestWithContext(ctx, http.MethodGet, facehttp.EventsPath, nil)
	request.SetBasicAuth("browser", token+"."+key)
	request.Header.Set("Origin", origin)
	stream := &webSSERecorder{ResponseRecorder: httptest.NewRecorder()}
	command := httptest.NewRecorder()
	stream.onFlush = func() {
		defer cancel()
		path, _ := facehttp.CommandPath(protocol.TypeFaceCapabilitiesGet)
		post := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(`{"request_id":"cors-test"}`))
		post.SetBasicAuth("browser", token+"."+key)
		post.Header.Set("Origin", origin)
		post.Header.Set("Content-Type", "application/json")
		post.Header.Set(facehttp.SessionHeader, stream.Header().Get(facehttp.SessionHeader))
		handler.ServeHTTP(command, post)
	}
	handler.ServeHTTP(stream, request)

	if stream.Code != http.StatusOK || !stream.Flushed || stream.Header().Get(facehttp.SessionHeader) == "" {
		t.Fatalf("events status = %d, flushed = %t, headers = %v", stream.Code, stream.Flushed, stream.Header())
	}
	checkFaceAPIHeaders(t, stream.Header(), origin, "Origin", "no-cache, no-store, no-transform")
	checkWebHeaders(t, stream.Header(), map[string]string{"Content-Type": facehttp.EventStreamContentType})
	if command.Code != http.StatusAccepted {
		t.Fatalf("command status = %d", command.Code)
	}
	checkFaceAPIHeaders(t, command.Header(), origin, "Origin", "no-store")
}

type webSSERecorder struct {
	*httptest.ResponseRecorder
	onFlush func()
}

// SetWriteDeadline 满足 SSE 对内存响应写入器的期限接口。
func (*webSSERecorder) SetWriteDeadline(time.Time) error { return nil }

// Flush 在首条事件写入后验证同一会话能接纳命令。
func (r *webSSERecorder) Flush() {
	r.ResponseRecorder.Flush()
	r.onFlush()
}

func TestWebStaticRoutes(t *testing.T) {
	const index = "<!doctype html><title>Half-Pi</title>"
	const script = "console.log('Half-Pi');"
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"index.html": index, "assets/app.js": script} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	handler, err := newFaceHTTPGateway(hub.New()).routes(config.ServerConfig{WebDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path, cache, body string
		status                    int
		html                      bool
	}{
		{http.MethodGet, "/", "no-cache", index, http.StatusOK, true},
		{http.MethodGet, "/index.html", "no-cache", index, http.StatusOK, true},
		{http.MethodHead, "/", "no-cache", "", http.StatusOK, true},
		{http.MethodGet, "/assets/app.js", "public, max-age=31536000, immutable", script, http.StatusOK, false},
		{http.MethodGet, "/assets/missing.js", "no-cache", index, http.StatusOK, true},
		{http.MethodGet, "/conversations/abc", "no-cache", index, http.StatusOK, true},
		{http.MethodGet, "/assets/../index.html", "", "", http.StatusBadRequest, false},
		{http.MethodGet, "/%2e%2e/index.html", "", "", http.StatusBadRequest, false},
		{http.MethodGet, "/assets%5c..%5cindex.html", "", "", http.StatusBadRequest, false},
		{http.MethodPost, "/conversations/abc", "", "", http.StatusMethodNotAllowed, false},
		{http.MethodGet, "/api/v1", "no-store", "", http.StatusMethodNotAllowed, false},
		{http.MethodGet, "/api/v1/unknown", "no-store", "", http.StatusMethodNotAllowed, false},
		{http.MethodGet, facehttp.OpenAPIPath, "no-store", "", http.StatusOK, false},
		{http.MethodGet, facehttp.EventsPath, "no-store", "", http.StatusUnauthorized, false},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(tc.method, tc.path, nil))
			if response.Code != tc.status {
				t.Fatalf("status = %d, want %d", response.Code, tc.status)
			}
			checkWebHeaders(t, response.Header(), map[string]string{"Cache-Control": tc.cache})
			if tc.body != "" || tc.method == http.MethodHead {
				if body := response.Body.String(); body != tc.body {
					t.Errorf("body = %q, want %q", body, tc.body)
				}
			}
			if tc.html {
				checkWebHeaders(t, response.Header(), map[string]string{
					"Content-Type":            "text/html; charset=utf-8",
					"Content-Security-Policy": "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; frame-src 'self' blob:; connect-src 'self' https: http://127.0.0.1:* http://localhost:*; font-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'self'",
					"X-Content-Type-Options":  "nosniff",
					"Referrer-Policy":         "no-referrer",
				})
			}
			if tc.cache == "no-store" {
				checkFaceAPIHeaders(t, response.Header(), "", "", "no-store")
				checkWebHeaders(t, response.Header(), map[string]string{"Content-Security-Policy": ""})
			}
		})
	}
}

func TestStartHubServerRejectsInvalidWebDir(t *testing.T) {
	dir := t.TempDir()
	for _, webDir := range []string{filepath.Join(dir, "missing"), dir} {
		cfg := config.ServerConfig{Host: "127.0.0.1", WebDir: webDir}
		_, err := startHubServer(cfg, hub.New(), nil, hubArtifactServices{})
		if err == nil || !strings.Contains(err.Error(), "server.web_dir") {
			t.Fatalf("startHubServer with WebDir %q = %v", webDir, err)
		}
	}
}

func checkFaceAPIHeaders(t *testing.T, headers http.Header, origin, vary, cache string) {
	t.Helper()
	var exposed string
	if origin != "" {
		exposed = facehttp.SessionHeader
	}
	checkWebHeaders(t, headers, map[string]string{
		"Access-Control-Allow-Origin":   origin,
		"Access-Control-Expose-Headers": exposed,
		"Vary":                          vary,
		"Cache-Control":                 cache,
		"X-Content-Type-Options":        "nosniff",
	})
}

func checkWebHeaders(t *testing.T, headers http.Header, want map[string]string) {
	t.Helper()
	for key, value := range want {
		if got := headers.Get(key); got != value {
			t.Errorf("%s = %q, want %q", key, got, value)
		}
	}
}
