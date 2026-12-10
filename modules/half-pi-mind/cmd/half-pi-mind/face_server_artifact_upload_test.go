package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func testFaceArtifactUpload(t *testing.T, handler http.Handler, db *store.Store, origin string) {
	t.Helper()
	const conversation, filename = "download-conversation", "input.png"
	data := []byte("\x89PNG\r\n\x1a\nattachment bytes")
	credential := func(label string, scopes ...protocol.FaceScope) *store.FaceCredential {
		t.Helper()
		c, err := db.AddFaceToken(label, scopes)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	owner := credential("upload-owner", protocol.FaceScopeChat, protocol.FaceScopeSessionsWrite, protocol.FaceScopeSessionsRead)
	chatOnly := credential("upload-chat", protocol.FaceScopeChat)
	writeOnly := credential("upload-write", protocol.FaceScopeSessionsWrite)
	upload := func(credential *store.FaceCredential, bearer bool, path, conv, name, mediaType string, body io.Reader, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, body)
		req.ContentLength = -1
		req.Header.Set("Content-Type", mediaType)
		req.Header.Set(facehttp.ArtifactConversationIDHeader, conv)
		req.Header.Set(facehttp.ArtifactFilenameHeader, name)
		if credential != nil {
			if bearer {
				req.Header.Set("Authorization", "Bearer "+credential.Token)
			} else {
				req.SetBasicAuth(credential.Label, credential.Token+"."+credential.ApplicationKey)
			}
		}
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != want {
			t.Fatalf("POST %s with %s: status %d, want %d, body %s", path, mediaType, resp.Code, want, resp.Body)
		}
		return resp
	}
	const octets = "application/octet-stream"
	path := facehttp.ArtifactUploadPath
	for _, tc := range []struct {
		name, path, conversation, filename, mediaType string
		credential                                    *store.FaceCredential
		body                                          []byte
		status                                        int
	}{
		{"unauthenticated", path, conversation, filename, octets, nil, data, http.StatusUnauthorized},
		{"chat-only", path, conversation, filename, octets, chatOnly, data, http.StatusForbidden},
		{"write-only", path, conversation, filename, octets, writeOnly, data, http.StatusForbidden},
		{"foreign-conversation", path, "other-group-conversation", filename, octets, owner, data, http.StatusNotFound},
		{"missing-conversation", path, "", filename, octets, owner, data, http.StatusBadRequest},
		{"missing-filename", path, conversation, "", octets, owner, data, http.StatusBadRequest},
		{"query-credentials", path + "?token=value", conversation, filename, octets, owner, data, http.StatusBadRequest},
		{"unsupported-media-type", path, conversation, filename, "image/png", owner, data, http.StatusUnsupportedMediaType},
		{"octet-limit", path, conversation, filename, octets, owner, make([]byte, 1025), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upload(tc.credential, true, tc.path, tc.conversation, tc.filename, tc.mediaType, bytes.NewReader(tc.body), tc.status)
		})
	}

	assertRef := func(response *httptest.ResponseRecorder) {
		t.Helper()
		var ref protocol.ArtifactRef
		if err := json.NewDecoder(response.Body).Decode(&ref); err != nil {
			t.Fatal(err)
		}
		if ref.ConversationID != conversation || ref.Filename != filename || ref.Direction != protocol.ArtifactFaceToHand ||
			ref.MediaType != "image/png" || !ref.Previewable || ref.SizeBytes != int64(len(data)) || ref.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
			t.Fatalf("upload response = %+v", ref)
		}
		req := httptest.NewRequest(http.MethodGet, path+"/"+ref.ArtifactID, nil)
		req.Header.Set("Authorization", "Bearer "+owner.Token)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK || !bytes.Equal(resp.Body.Bytes(), data) {
			t.Fatalf("re-download upload = %d, %q", resp.Code, resp.Body)
		}
	}
	assertRef(upload(owner, true, path, conversation, "../"+filename, octets, bytes.NewReader(data), http.StatusCreated))
	form := func(data []byte, duplicate bool) (*bytes.Buffer, string) {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		file, err := writer.CreateFormFile("file", filename)
		if err == nil {
			_, err = file.Write(data)
		}
		if err == nil && duplicate {
			err = writer.WriteField("conversation_id", conversation)
		}
		if err == nil {
			err = writer.WriteField("conversation_id", conversation)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		return &body, writer.FormDataContentType()
	}
	body, contentType := form(data, false)
	assertRef(upload(owner, false, path, "", "", contentType, body, http.StatusCreated))
	body, contentType = form(data, true)
	upload(owner, true, path, "", "", contentType, body, http.StatusBadRequest)
	body, contentType = form(make([]byte, 1025), false)
	upload(owner, true, path, "", "", contentType, body, http.StatusRequestEntityTooLarge)
	body, contentType = form(make([]byte, 2*multipartArtifactOverhead), false)
	upload(owner, true, path, "", "", contentType, body, http.StatusRequestEntityTooLarge)

	preflight := httptest.NewRequest(http.MethodOptions, path, nil)
	preflight.Header.Set("Origin", origin)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, preflight)
	allowHeaders := response.Header().Get("Access-Control-Allow-Headers")
	if response.Code != http.StatusNoContent || !strings.Contains(allowHeaders, facehttp.ArtifactConversationIDHeader) ||
		!strings.Contains(allowHeaders, facehttp.ArtifactFilenameHeader) {
		t.Fatalf("upload preflight = %d, %v", response.Code, response.Header())
	}
}
