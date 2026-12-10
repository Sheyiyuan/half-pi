package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/test/bufconn"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/conversation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/dispatcher"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/facegateway"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/management"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func TestFaceArtifactDownload(t *testing.T) {
	ctx := context.Background()
	db, err := store.New(filepath.Join(t.TempDir(), "mind.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	workDir := t.TempDir()
	group, err := db.UpsertGroup(workDir)
	if err != nil {
		t.Fatal(err)
	}
	foreignGroup, err := db.UpsertGroup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSession(group.ID, "download-conversation"); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSession(foreignGroup.ID, "other-group-conversation"); err != nil {
		t.Fatal(err)
	}
	addFace := func(label string, scope protocol.FaceScope) *store.FaceCredential {
		t.Helper()
		credential, err := db.AddFaceToken(label, []protocol.FaceScope{scope})
		if err != nil {
			t.Fatal(err)
		}
		return credential
	}
	owner := addFace("download-owner", protocol.FaceScopeSessionsRead)
	other := addFace("download-other", protocol.FaceScopeSessionsRead)
	noScope := addFace("download-no-scope", protocol.FaceScopeChat)
	artifacts, err := artifact.New(ctx, db, t.TempDir(), artifact.Options{GCInterval: -1, MaxFileBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(artifacts.Close)
	publish := func(name, displayName, conv string, data []byte) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(workDir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
		result, err := artifacts.PublishLocal(ctx, artifact.Binding{
			ConversationID: conv, PrincipalID: strconv.FormatInt(owner.ID, 10), Path: name, DisplayName: displayName,
		}, workDir)
		if err != nil {
			t.Fatal(err)
		}
		return result.ArtifactID
	}
	bitmap := []byte("\x89PNG\r\n\x1a\nimage content for download")
	const displayName = `图表 "final".png`
	bitmapID := publish("plot.png", displayName, "download-conversation", bitmap)
	activeData := []byte("<!DOCTYPE html><html><body>report</body></html>")
	activeID := publish("report.html", "", "download-conversation", activeData)
	foreignID := publish("plot.png", "", "other-group-conversation", bitmap)
	expiredID := publish("old.png", "", "download-conversation", bitmap)
	if err := db.MarkArtifactExpired(ctx, expiredID, time.Now().Add(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}

	h := hub.New()
	authority := remoteexec.NewAuthority(h, remoteexec.NewRegistry(db), nil)
	t.Cleanup(func() { _ = authority.Close() })
	tasks := remoteexec.NewTaskService(authority, db)
	broker, err := approval.New(approval.Config{Auditor: db})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = broker.Close() })
	manager, err := conversation.NewManager(conversation.Config{
		GroupID: group.ID, Provider: llm.NewScriptedProvider(), Store: db,
		Authority: authority, Tasks: tasks, Approvals: broker,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close(ctx) })
	face, err := facegateway.New(facegateway.Config{
		Hub: h, Store: db, Conversations: manager, Approvals: broker, Authority: authority, Tasks: tasks, Artifacts: artifacts,
	})
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://face.example"
	gateway := newFaceHTTPGateway(h)
	gateway.backend = face
	handler, err := gateway.routes(config.ServerConfig{CORSAllowedOrigins: []string{origin}})
	if err != nil {
		t.Fatal(err)
	}
	download := func(id string, credential *store.FaceCredential, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/artifacts/"+id, nil)
		if credential != nil {
			req.SetBasicAuth(credential.Label, credential.Token+"."+credential.ApplicationKey)
		}
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	for _, tc := range []struct {
		name, id   string
		credential *store.FaceCredential
		status     int
	}{
		{"no-basic-auth", bitmapID, nil, http.StatusUnauthorized},
		{"query-parameter", bitmapID + "?token=unused", owner, http.StatusBadRequest},
		{"bare-query", bitmapID + "?", owner, http.StatusBadRequest},
		{"malformed-id", "art_bad-name", owner, http.StatusBadRequest},
		{"unowned-artifact", bitmapID, other, http.StatusNotFound},
		{"unowned-conversation", foreignID, owner, http.StatusNotFound},
		{"missing-scope", bitmapID, noScope, http.StatusForbidden},
		{"expired", expiredID, owner, http.StatusGone},
		{"expired-hidden-from-non-owner", expiredID, other, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := download(tc.id, tc.credential, nil); got.Code != tc.status {
				t.Fatalf("status = %d, want %d, body %q", got.Code, tc.status, got.Body.String())
			}
		})
	}
	wrongKey := *owner
	wrongKey.ApplicationKey = other.ApplicationKey
	if got := download(bitmapID, &wrongKey, nil); got.Code != http.StatusUnauthorized || got.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("wrong key response = %d, headers %v", got.Code, got.Header())
	}
	response := download(bitmapID, owner, map[string]string{"Origin": origin})
	digest := fmt.Sprintf("%x", sha256.Sum256(bitmap))
	etag := strconv.Quote(digest)
	if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), bitmap) {
		t.Fatalf("download = %d %q", response.Code, response.Body.Bytes())
	}
	for header, expected := range map[string]string{
		"Content-Type": "image/png", "Content-Length": strconv.Itoa(len(bitmap)),
		"Cache-Control": "private, no-store", "X-Content-Type-Options": "nosniff",
		"Content-Security-Policy": "default-src 'none'; sandbox", "ETag": etag, "X-Artifact-SHA256": digest,
		"Access-Control-Allow-Origin": origin, "Access-Control-Expose-Headers": "Content-Disposition, Content-Length, ETag, X-Artifact-SHA256",
	} {
		if actual := response.Header().Get(header); actual != expected {
			t.Errorf("%s = %q, want %q", header, actual, expected)
		}
	}
	disposition := response.Header().Get("Content-Disposition")
	mediaType, params, err := mime.ParseMediaType(disposition)
	if err != nil || mediaType != "attachment" || params["filename"] != displayName || !strings.Contains(disposition, `filename="`) {
		t.Fatalf("disposition = %q, parsed %q %v, %v", disposition, mediaType, params, err)
	}
	partial := download(bitmapID, owner, map[string]string{"Range": "bytes=2-5", "If-Range": etag})
	if partial.Code != http.StatusPartialContent || !bytes.Equal(partial.Body.Bytes(), bitmap[2:6]) {
		t.Fatalf("partial download = %d %q", partial.Code, partial.Body.Bytes())
	}
	if got := download(bitmapID, owner, map[string]string{"If-None-Match": etag}); got.Code != http.StatusNotModified || got.Body.Len() != 0 {
		t.Fatalf("conditional download = %d %q", got.Code, got.Body.Bytes())
	}
	if got := download(activeID, owner, nil); got.Code != http.StatusOK || got.Header().Get("Content-Type") != "application/octet-stream" || !bytes.Equal(got.Body.Bytes(), activeData) {
		t.Fatalf("active-format attachment = %d %v %q", got.Code, got.Header(), got.Body.Bytes())
	}
	if err := artifacts.Delete(ctx, bitmapID); err != nil {
		t.Fatal(err)
	}
	if got := download(bitmapID, owner, nil); got.Code != http.StatusGone {
		t.Fatalf("deleted download = %d", got.Code)
	}
	t.Run("upload", func(t *testing.T) { testFaceArtifactUpload(t, handler, db, origin) })
	dispatcher.Install(h, db, authority, face)
	t.Run("bearer-sessions", func(t *testing.T) {
		testFaceBearerSessions(t, handler, face, management.New(db, h, management.Runtime{Mode: "test"}), owner, other, activeID)
	})
	if got := download(activeID, owner, nil); got.Code != http.StatusUnauthorized {
		t.Fatalf("revoked credential download = %d", got.Code)
	}
}

func testFaceBearerSessions(t *testing.T, handler http.Handler, face *facegateway.Gateway, admin *management.Service, owner, other *store.FaceCredential, artifactID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	listener := bufconn.Listen(64 << 10)
	server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: handler}}
	server.StartTLS()
	t.Cleanup(server.Close)
	httpClient := server.Client()
	transport := httpClient.Transport.(*http.Transport)
	transport.DisableKeepAlives = true
	transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return listener.DialContext(ctx)
	}
	const baseURL = "https://example.com"
	credentials := facehttp.Credentials{Token: owner.Token}
	dial := func() (*facehttp.Client, protocol.Registered) {
		t.Helper()
		client, err := facehttp.Dial(ctx, httpClient, baseURL, credentials)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Close() })
		env := client.RegisteredEnvelope()
		ready, err := protocol.DecodePayload[protocol.Registered](&env)
		if err != nil || ready.ClientID != owner.Label || ready.SessionID == "" {
			t.Fatalf("registered = %+v, %v", ready, err)
		}
		return client, ready
	}
	assertHTTP := func(method, path, token, sessionID string, want int) {
		t.Helper()
		var body io.Reader
		if method == http.MethodPost {
			body = strings.NewReader(`{"request_id":"test"}`)
		}
		request, err := http.NewRequestWithContext(ctx, method, baseURL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+token)
		if sessionID != "" {
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set(facehttp.SessionHeader, sessionID)
		}
		response, err := httpClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != want {
			t.Fatalf("%s %s status = %d, want %d", method, path, response.StatusCode, want)
		}
	}
	assertClosed := func(client *facehttp.Client) {
		t.Helper()
		if env, err := client.Read(); err == nil || ctx.Err() != nil {
			t.Fatalf("revoked stream read = %+v, %v (context: %v)", env, err, ctx.Err())
		}
	}

	first, firstReady := dial()
	second, secondReady := dial()
	if firstReady.SessionID == secondReady.SessionID {
		t.Fatal("both Face streams received the same session ID")
	}
	for i, client := range []*facehttp.Client{first, second} {
		requestID := fmt.Sprintf("subscribe-%d", i)
		command, err := protocol.NewEnvelope("", protocol.TypeFaceSubscribe, protocol.FaceSubscribe{
			RequestID: requestID, ConversationIDs: []string{"download-conversation"},
			EventTypes: []protocol.FaceEventType{protocol.FaceEventConversationChanged},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := client.Send(*command); err != nil {
			t.Fatal(err)
		}
		env, err := client.Read()
		if err != nil || env.Type != protocol.TypeFaceAccepted {
			t.Fatalf("subscribe response = %+v, %v", env, err)
		}
		accepted, err := protocol.DecodePayload[protocol.FaceAccepted](&env)
		if err != nil || accepted.RequestID != requestID {
			t.Fatalf("subscription accepted = %+v, %v", accepted, err)
		}
	}
	face.PublishConversationChanged("download-conversation")
	for _, client := range []*facehttp.Client{first, second} {
		env, err := client.Read()
		if err != nil || env.Type != protocol.TypeFaceEvent {
			t.Fatalf("conversation event = %+v, %v", env, err)
		}
		event, err := protocol.DecodePayload[protocol.FaceEvent](&env)
		if err != nil || event.Type != protocol.FaceEventConversationChanged || event.EventSeq != 1 {
			t.Fatalf("unexpected conversation event = %+v, %v", event, err)
		}
	}

	artifactPath := "/api/v1/artifacts/" + artifactID
	commandPath, _ := facehttp.CommandPath(protocol.TypeFaceCapabilitiesGet)
	assertHTTP(http.MethodGet, artifactPath, owner.Token, "", http.StatusOK)
	assertHTTP(http.MethodPost, commandPath, other.Token, firstReady.SessionID, http.StatusUnauthorized)
	updated, err := admin.UpdateFace(management.RequestMeta{RequestID: "update-bearer", Source: management.SourceIPC, Actor: "test"},
		"label", owner.Label, []protocol.FaceScope{protocol.FaceScopeChat})
	if err != nil || !updated.Disconnected {
		t.Fatalf("update Face = %+v, %v", updated, err)
	}
	assertClosed(first)
	assertClosed(second)
	assertHTTP(http.MethodPost, commandPath, owner.Token, firstReady.SessionID, http.StatusUnauthorized)
	assertHTTP(http.MethodPost, commandPath, owner.Token, secondReady.SessionID, http.StatusUnauthorized)
	assertHTTP(http.MethodGet, artifactPath, owner.Token, "", http.StatusForbidden)

	first, firstReady = dial()
	second, secondReady = dial()
	removed, err := admin.RemoveFace(management.RequestMeta{RequestID: "remove-bearer", Source: management.SourceIPC, Actor: "test"}, "label", owner.Label)
	if err != nil || removed.Label != owner.Label {
		t.Fatalf("remove Face = %+v, %v", removed, err)
	}
	assertClosed(first)
	assertClosed(second)
	assertHTTP(http.MethodPost, commandPath, owner.Token, firstReady.SessionID, http.StatusUnauthorized)
	assertHTTP(http.MethodPost, commandPath, owner.Token, secondReady.SessionID, http.StatusUnauthorized)
	assertHTTP(http.MethodGet, artifactPath, owner.Token, "", http.StatusUnauthorized)
	var status *facehttp.StatusError
	if client, err := facehttp.Dial(ctx, httpClient, baseURL, credentials); !errors.As(err, &status) || status.StatusCode != http.StatusUnauthorized {
		if client != nil {
			_ = client.Close()
		}
		t.Fatalf("revoked Face stream dial error = %v", err)
	}
}
