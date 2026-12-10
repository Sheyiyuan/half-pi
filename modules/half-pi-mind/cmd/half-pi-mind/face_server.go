package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/facegateway"
)

const faceHTTPQueue = 32

type faceHTTPGateway struct {
	hub     *hub.Hub
	backend *facegateway.Gateway

	mu      sync.RWMutex
	streams map[string]*faceHTTPStream
	closed  bool
}

func newFaceHTTPGateway(h *hub.Hub) *faceHTTPGateway {
	return &faceHTTPGateway{hub: h, streams: make(map[string]*faceHTTPStream)}
}

func (g *faceHTTPGateway) routes(cfg config.ServerConfig) (http.Handler, error) {
	origins := make(map[string]bool, len(cfg.CORSAllowedOrigins))
	for i, origin := range cfg.CORSAllowedOrigins {
		normalized, ok := config.NormalizeCORSOrigin(origin)
		if !ok {
			return nil, fmt.Errorf("invalid server.cors_allowed_origins[%d]", i)
		}
		origins[normalized] = true
	}
	static := http.NotFoundHandler()
	if cfg.WebDir != "" {
		var err error
		static, err = newWebStaticHandler(cfg.WebDir)
		if err != nil {
			return nil, err
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET "+facehttp.EventsPath, g.events)
	mux.HandleFunc("GET "+facehttp.ArtifactDownloadPattern, g.downloadArtifact)
	mux.HandleFunc("POST "+facehttp.ArtifactUploadPath, g.uploadArtifact)
	mux.HandleFunc("GET "+facehttp.OpenAPIPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(facehttp.OpenAPI())
	})
	mux.HandleFunc("POST /api/v1/", g.command)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1" || strings.HasPrefix(r.URL.Path, "/api/v1/") {
			serveFaceAPI(w, r, mux, origins)
			return
		}
		static.ServeHTTP(w, r)
	}), nil
}

func serveFaceAPI(w http.ResponseWriter, r *http.Request, next http.Handler, origins map[string]bool) {
	headers := w.Header()
	headers.Set("X-Content-Type-Options", "nosniff")
	artifactDownload := strings.HasPrefix(r.URL.Path, strings.TrimSuffix(facehttp.ArtifactDownloadPattern, "{artifact_id}"))
	artifactUpload := r.URL.Path == facehttp.ArtifactUploadPath
	if artifactDownload {
		headers.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		headers.Set("Cache-Control", "private, no-store")
	} else {
		headers.Set("Cache-Control", "no-store")
	}
	if len(origins) > 0 {
		headers.Add("Vary", "Origin")
		if values := r.Header.Values("Origin"); len(values) == 1 {
			if origin, ok := config.NormalizeCORSOrigin(values[0]); ok && origins[origin] {
				headers.Set("Access-Control-Allow-Origin", values[0])
				if artifactDownload {
					headers.Set("Access-Control-Expose-Headers", "Content-Disposition, Content-Length, ETag, X-Artifact-SHA256")
				} else {
					headers.Set("Access-Control-Expose-Headers", facehttp.SessionHeader)
				}
			}
		}
	}
	if (artifactDownload || artifactUpload) && (r.URL.RawQuery != "" || r.URL.ForceQuery) {
		http.Error(w, "artifact transfers do not accept query parameters", http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodOptions {
		next.ServeHTTP(w, r)
		return
	}
	if headers.Get("Access-Control-Allow-Origin") == "" {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	headers.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	allowHeaders := "Authorization, Content-Type, " + facehttp.SessionHeader + ", Accept"
	if artifactDownload {
		allowHeaders += ", Range, If-Range, If-None-Match"
	}
	if artifactUpload {
		allowHeaders += ", " + facehttp.ArtifactConversationIDHeader + ", " + facehttp.ArtifactFilenameHeader
	}
	headers.Set("Access-Control-Allow-Headers", allowHeaders)
	headers.Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}

func (g *faceHTTPGateway) events(w http.ResponseWriter, r *http.Request) {
	label, token, key, ok := facehttp.ReadCredentials(r)
	if !ok {
		faceHTTPUnauthorized(w)
		return
	}
	if label == "" {
		if g.backend == nil {
			faceHTTPUnauthorized(w)
			return
		}
		identity, err := g.backend.AuthenticateHTTP(label, token, key)
		if err != nil {
			faceHTTPUnauthorized(w)
			return
		}
		label = identity.Label
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stream := &faceHTTPStream{
		context: ctx, cancel: cancel, gateway: g, label: label,
		ready: make(chan string, 1), commands: make(chan protocol.Envelope, faceHTTPQueue),
		events: make(chan protocol.Envelope, faceHTTPQueue),
	}
	finished := make(chan error, 1)
	go func() {
		err := g.hub.ServeTransport(ctx, hub.PeerKey{Type: hub.PeerFace, Label: label}, token, key, nil, stream)
		if stream.sessionID != "" {
			g.remove(stream.sessionID)
		}
		finished <- err
	}()
	var sessionID string
	select {
	case sessionID = <-stream.ready:
	case err := <-finished:
		switch {
		case errors.Is(err, hub.ErrTransportUnauthenticated):
			faceHTTPUnauthorized(w)
		default:
			http.Error(w, "Face gateway unavailable", http.StatusServiceUnavailable)
		}
		return
	case <-ctx.Done():
		return
	}
	registered, err := json.Marshal(facehttp.Session{SessionID: sessionID, ClientID: label, ServerID: g.hub.ID})
	if err != nil {
		http.Error(w, "Face gateway unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", facehttp.EventStreamContentType)
	w.Header().Set("Cache-Control", "no-cache, no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set(facehttp.SessionHeader, sessionID)
	controller := http.NewResponseController(w)
	if err := writeFaceServerEvent(w, controller, protocol.TypeRegistered, registered); err != nil {
		return
	}
	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case ev := <-stream.events:
			if ctx.Err() != nil || writeFaceServerEvent(w, controller, ev.Type, ev.Payload) != nil {
				return
			}
		case <-heartbeat.C:
			if err := controller.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
				return
			}
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil || controller.Flush() != nil {
				return
			}
			if err := controller.SetWriteDeadline(time.Time{}); err != nil {
				return
			}
		case <-finished:
			return
		case <-ctx.Done():
			return
		}
	}
}

func writeFaceServerEvent(w http.ResponseWriter, controller *http.ResponseController, typ string, payload json.RawMessage) error {
	if err := controller.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	if err := facehttp.WriteEvent(w, typ, payload); err != nil {
		return err
	}
	if err := controller.Flush(); err != nil {
		return err
	}
	return controller.SetWriteDeadline(time.Time{})
}

func (g *faceHTTPGateway) command(w http.ResponseWriter, r *http.Request) {
	typ, ok := facehttp.CommandType(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	label, token, key, ok := facehttp.ReadCredentials(r)
	sessionID := r.Header.Get(facehttp.SessionHeader)
	if !ok {
		faceHTTPUnauthorized(w)
		return
	}
	g.mu.RLock()
	stream := g.streams[sessionID]
	g.mu.RUnlock()
	if stream == nil {
		faceHTTPUnauthorized(w)
		return
	}
	if label == "" {
		label = stream.label
	}
	if !g.hub.AuthorizeTransport(hub.PeerKey{Type: hub.PeerFace, Label: label}, token, key, sessionID) {
		faceHTTPUnauthorized(w)
		return
	}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
		return
	}
	if stream.context.Err() != nil {
		http.Error(w, "Face stream closed", http.StatusConflict)
		return
	}
	if !stream.readingBody.CompareAndSwap(false, true) {
		http.Error(w, "Face command reader busy", http.StatusServiceUnavailable)
		return
	}
	defer stream.readingBody.Store(false)
	if len(stream.commands) == cap(stream.commands) {
		http.Error(w, "Face command queue full", http.StatusServiceUnavailable)
		return
	}
	body := http.MaxBytesReader(w, r.Body, int64(facehttp.MaxPayloadBytes))
	payload, err := io.ReadAll(body)
	if err != nil {
		var exceeded *http.MaxBytesError
		if errors.As(err, &exceeded) {
			http.Error(w, "command payload too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid command body", http.StatusBadRequest)
		return
	}
	select {
	case stream.commands <- protocol.Envelope{Type: typ, Payload: payload}:
		w.WriteHeader(http.StatusAccepted)
	case <-stream.context.Done():
		http.Error(w, "Face stream closed", http.StatusConflict)
	default:
		http.Error(w, "Face command queue full", http.StatusServiceUnavailable)
	}
}

func faceHTTPUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="Half-Pi Face"`)
	w.Header().Add("WWW-Authenticate", `Basic realm="Half-Pi Face"`)
	http.Error(w, "authentication failed", http.StatusUnauthorized)
}

func (g *faceHTTPGateway) remove(sessionID string) {
	g.mu.Lock()
	delete(g.streams, sessionID)
	g.mu.Unlock()
}

func (g *faceHTTPGateway) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
	for _, stream := range g.streams {
		_ = stream.Close()
	}
}

type faceHTTPStream struct {
	context          context.Context
	cancel           context.CancelFunc
	gateway          *faceHTTPGateway
	label            string
	sessionID        string
	readingBody      atomic.Bool
	ready            chan string
	commands, events chan protocol.Envelope
}

func (s *faceHTTPStream) Ready(sessionID string) error {
	s.gateway.mu.Lock()
	defer s.gateway.mu.Unlock()
	if s.gateway.closed || s.context.Err() != nil {
		return io.ErrClosedPipe
	}
	s.gateway.streams[sessionID] = s
	s.sessionID = sessionID
	s.ready <- sessionID
	return nil
}

func (s *faceHTTPStream) Read() (protocol.Envelope, error) {
	select {
	case ev := <-s.commands:
		return ev, s.context.Err()
	case <-s.context.Done():
		return protocol.Envelope{}, s.context.Err()
	}
}

func (s *faceHTTPStream) SendContext(ctx context.Context, env protocol.Envelope) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.context.Err(); err != nil {
		return err
	}
	select {
	case s.events <- env:
		return nil
	default:
		_ = s.Close()
		return io.ErrClosedPipe
	}
}

func (s *faceHTTPStream) Close() error {
	s.cancel()
	return nil
}
