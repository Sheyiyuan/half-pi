package main

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/facegateway"
)

const (
	multipartArtifactOverhead = 64 << 10
	faceArtifactReadTimeout   = 5 * time.Minute
)

func (g *faceHTTPGateway) uploadArtifact(w http.ResponseWriter, r *http.Request) {
	label, token, key, ok := facehttp.ReadCredentials(r)
	if !ok || g.backend == nil {
		faceHTTPUnauthorized(w)
		return
	}
	limit, err := g.backend.ArtifactUploadLimit(label, token, key)
	if err != nil {
		writeArtifactUploadError(w, err)
		return
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/octet-stream" && contentType != "multipart/form-data" {
		http.Error(w, "expected an octet stream or multipart form", http.StatusUnsupportedMediaType)
		return
	}
	bodyLimit := limit
	if contentType == "multipart/form-data" {
		bodyLimit += multipartArtifactOverhead
	}
	if r.ContentLength > bodyLimit {
		writeArtifactUploadError(w, artifact.ErrQuotaExceeded)
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(faceArtifactReadTimeout))
	r.Body = http.MaxBytesReader(w, r.Body, bodyLimit)

	var conversationID, filename string
	var body io.Reader
	switch contentType {
	case "application/octet-stream":
		conversationID = r.Header.Get(facehttp.ArtifactConversationIDHeader)
		filename = r.Header.Get(facehttp.ArtifactFilenameHeader)
		body = r.Body
	case "multipart/form-data":
		// 文件部分留在磁盘，支持 conversation_id 和 file 的任意顺序。
		if err := r.ParseMultipartForm(0); err != nil {
			var sizeErr *http.MaxBytesError
			if errors.As(err, &sizeErr) || errors.Is(err, multipart.ErrMessageTooLarge) {
				writeArtifactUploadError(w, err)
			} else {
				writeArtifactUploadError(w, artifact.ErrInvalid)
			}
			return
		}
		form := r.MultipartForm
		defer form.RemoveAll()
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			writeArtifactUploadError(w, err)
			return
		}
		if len(form.Value) != 1 || len(form.Value["conversation_id"]) != 1 || len(form.File) != 1 || len(form.File["file"]) != 1 {
			writeArtifactUploadError(w, artifact.ErrInvalid)
			return
		}
		conversationID = form.Value["conversation_id"][0]
		file := form.File["file"][0]
		if file.Size > limit {
			writeArtifactUploadError(w, artifact.ErrQuotaExceeded)
			return
		}
		filename = file.Filename
		opened, err := file.Open()
		if err != nil {
			writeArtifactUploadError(w, err)
			return
		}
		defer opened.Close()
		body = opened
	}

	ref, err := g.backend.UploadArtifact(r.Context(), label, token, key, conversationID, filename, body)
	if err != nil {
		writeArtifactUploadError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(ref)
}

func writeArtifactUploadError(w http.ResponseWriter, err error) {
	var sizeErr *http.MaxBytesError
	switch {
	case errors.Is(err, facegateway.ErrArtifactUnauthenticated):
		faceHTTPUnauthorized(w)
	case errors.Is(err, facegateway.ErrArtifactForbidden):
		http.Error(w, "artifact upload scopes are required", http.StatusForbidden)
	case errors.Is(err, artifact.ErrNotFound):
		http.Error(w, "conversation was not found", http.StatusNotFound)
	case errors.Is(err, artifact.ErrInvalid):
		http.Error(w, "invalid artifact upload", http.StatusBadRequest)
	case errors.Is(err, artifact.ErrQuotaExceeded), errors.As(err, &sizeErr), errors.Is(err, multipart.ErrMessageTooLarge):
		http.Error(w, "artifact size or quota exceeded", http.StatusRequestEntityTooLarge)
	default:
		http.Error(w, "artifact upload failed", http.StatusInternalServerError)
	}
}
