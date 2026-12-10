package main

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/facegateway"
)

func (g *faceHTTPGateway) downloadArtifact(w http.ResponseWriter, r *http.Request) {
	label, token, key, ok := facehttp.ReadCredentials(r)
	if !ok {
		faceHTTPUnauthorized(w)
		return
	}
	artifactID := r.PathValue("artifact_id")
	if !protocol.ValidArtifactID(artifactID) {
		http.Error(w, "invalid artifact ID", http.StatusBadRequest)
		return
	}
	if g.backend == nil {
		http.NotFound(w, r)
		return
	}
	file, ref, err := g.backend.OpenArtifact(r.Context(), label, token, key, artifactID)
	switch {
	case errors.Is(err, facegateway.ErrArtifactUnauthenticated):
		faceHTTPUnauthorized(w)
		return
	case errors.Is(err, facegateway.ErrArtifactForbidden):
		http.Error(w, "artifact scope is required", http.StatusForbidden)
		return
	case errors.Is(err, artifact.ErrNotFound):
		http.NotFound(w, r)
		return
	case errors.Is(err, artifact.ErrGone):
		http.Error(w, "artifact is no longer available", http.StatusGone)
		return
	case err != nil:
		http.Error(w, "artifact download failed", http.StatusInternalServerError)
		return
	}
	defer file.Close()

	headers := w.Header()
	headers.Set("Content-Type", artifactDownloadMediaType(ref))
	headers.Set("Content-Disposition", artifactContentDisposition(ref.Filename))
	headers.Set("ETag", strconv.Quote(ref.SHA256))
	headers.Set("X-Artifact-SHA256", ref.SHA256)
	createdAt, _ := time.Parse(time.RFC3339Nano, ref.CreatedAt)
	http.ServeContent(w, r, ref.Filename, createdAt, file)
}

func artifactDownloadMediaType(ref protocol.ArtifactRef) string {
	if ref.Previewable {
		switch ref.MediaType {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
			return ref.MediaType
		}
	}
	return "application/octet-stream"
}

func artifactContentDisposition(name string) string {
	fallback := strings.Map(func(char rune) rune {
		if char < ' ' || char > '~' || char == '"' || char == '%' {
			return '_'
		}
		return char
	}, name)
	encoded := strings.ReplaceAll(url.QueryEscape(name), "+", "%20")
	return "attachment; filename=" + strconv.Quote(fallback) + "; filename*=UTF-8''" + encoded
}
