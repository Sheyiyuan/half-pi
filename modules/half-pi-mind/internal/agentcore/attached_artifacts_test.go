package agentcore

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/modelregistry"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func encodeTestPNG(t *testing.T, w, h int, noisy bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	if noisy {
		rng := rand.New(rand.NewPCG(42, 99))
		for i := 0; i < len(img.Pix); i += 4 {
			v := rng.Uint32()
			img.Pix[i] = uint8(v)
			img.Pix[i+1] = uint8(v >> 8)
			img.Pix[i+2] = uint8(v >> 16)
			img.Pix[i+3] = 255
		}
	} else {
		for y := range h {
			for x := range w {
				img.SetNRGBA(x, y, color.NRGBA{R: 120, G: 180, B: 240, A: 200})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newVisionArtifactTestEnv(t *testing.T) (*store.Store, string, *artifact.Service, string) {
	t.Helper()
	db, sessionID := newContextTestStore(t)
	dir := t.TempDir()
	svc, err := artifact.New(t.Context(), db, filepath.Join(dir, "artifacts"), artifact.Options{GCInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	return db, sessionID, svc, filepath.Join(dir, "work")
}

func TestProjectAttachedArtifactsVisionGatingAndPassthrough(t *testing.T) {
	_, convID, svc, workDir := newVisionArtifactTestEnv(t)
	const principalID, reqID = "face:tester", "req-1"

	pngBytes := encodeTestPNG(t, 64, 48, false)
	imgRef, err := svc.UploadFromFace(t.Context(), convID, principalID, "diagram.png", bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatal(err)
	}
	csvRef, err := svc.UploadFromFace(t.Context(), convID, principalID, "data.csv", strings.NewReader("a,b\n1,2\n"))
	if err != nil {
		t.Fatal(err)
	}

	makeCtx := func() context.Context {
		ctx := requestctx.WithRequestID(t.Context(), reqID)
		ctx = requestctx.WithPrincipalID(ctx, principalID)
		return WithAttachedArtifacts(ctx, []protocol.ArtifactRef{imgRef, csvRef})
	}

	// 1. 支持视觉的模型：同时保留 XML 元数据并附加原样 PNG base64，跳过非图片 CSV。
	visionCore, err := New(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	visionCore.SetArtifactService(svc, workDir)
	visionCore.SetModelIdentity("anthropic", "claude-sonnet-5-5")

	msgs := []llm.Message{{Role: llm.RoleUser, Content: "inspect this", RequestID: reqID}}
	if err := visionCore.projectAttachedArtifacts(makeCtx(), msgs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msgs[0].ContextBlocks, "<attached_artifacts>") || !strings.Contains(msgs[0].ContextBlocks, imgRef.ArtifactID) {
		t.Fatalf("missing XML metadata: %q", msgs[0].ContextBlocks)
	}
	if len(msgs[0].Images) != 1 {
		t.Fatalf("images len = %d, want 1", len(msgs[0].Images))
	}
	gotImg := msgs[0].Images[0]
	if gotImg.MediaType != "image/png" || gotImg.Filename != "diagram.png" {
		t.Fatalf("image metadata = %+v", gotImg)
	}
	decoded, err := base64.StdEncoding.DecodeString(gotImg.Base64Data)
	if err != nil || !bytes.Equal(decoded, pngBytes) {
		t.Fatalf("small PNG should be sent as-is without re-encoding (err=%v, len=%d vs %d)", err, len(decoded), len(pngBytes))
	}

	// 2. 不支持视觉的模型：只保留 XML 元数据，不附加 Images。
	textCore, err := New(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	textCore.SetArtifactService(svc, workDir)
	textCore.SetModelIdentity("deepseek", "deepseek-chat")

	textMsgs := []llm.Message{{Role: llm.RoleUser, Content: "inspect this", RequestID: reqID}}
	if err := textCore.projectAttachedArtifacts(makeCtx(), textMsgs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(textMsgs[0].ContextBlocks, "<attached_artifacts>") {
		t.Fatalf("missing XML metadata on non-vision model: %q", textMsgs[0].ContextBlocks)
	}
	if len(textMsgs[0].Images) != 0 {
		t.Fatalf("non-vision model received %d images, want 0", len(textMsgs[0].Images))
	}
}

func TestPrepareVisionImageDownscalesLargePNGWithoutMutatingDisk(t *testing.T) {
	_, convID, svc, workDir := newVisionArtifactTestEnv(t)
	const principalID, reqID = "face:tester", "req-large"

	// 构造 > 4 MiB 的高分辨率噪点 PNG（2400x1600 随机像素不可压缩，约 11 MiB）。
	largePNG := encodeTestPNG(t, 2400, 1600, true)
	if int64(len(largePNG)) <= visionDirectPassthroughBytes {
		t.Fatalf("expected test PNG > 4 MiB, got %d bytes", len(largePNG))
	}
	ref, err := svc.UploadFromFace(t.Context(), convID, principalID, "background.png", bytes.NewReader(largePNG))
	if err != nil {
		t.Fatal(err)
	}

	core, err := New(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	core.SetArtifactService(svc, workDir)
	core.SetModelIdentity("openai", "gpt-4o")

	ctx := requestctx.WithRequestID(t.Context(), reqID)
	ctx = requestctx.WithPrincipalID(ctx, principalID)
	ctx = WithAttachedArtifacts(ctx, []protocol.ArtifactRef{ref})

	msgs := []llm.Message{{Role: llm.RoleUser, Content: "describe background", RequestID: reqID}}
	if err := core.projectAttachedArtifacts(ctx, msgs); err != nil {
		t.Fatal(err)
	}
	if len(msgs[0].Images) != 1 {
		t.Fatalf("images len = %d, want 1", len(msgs[0].Images))
	}
	img := msgs[0].Images[0]
	if img.MediaType != "image/jpeg" {
		t.Fatalf("downscaled media_type = %q, want image/jpeg", img.MediaType)
	}
	scaledBytes, err := base64.StdEncoding.DecodeString(img.Base64Data)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(scaledBytes)) > visionDirectPassthroughBytes {
		t.Fatalf("downscaled JPEG size = %d bytes, expected <= 4 MiB", len(scaledBytes))
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(scaledBytes))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width > visionMaxDimension || cfg.Height > visionMaxDimension {
		t.Fatalf("downscaled dimensions = %dx%d, want <= %d", cfg.Width, cfg.Height, visionMaxDimension)
	}

	// 验证磁盘上的原始 .blob 保持无损不变。
	dl, record, err := svc.OpenForConversation(t.Context(), convID, principalID, ref.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	defer dl.Close()
	if record.SizeBytes != int64(len(largePNG)) || record.MediaType != "image/png" {
		t.Fatalf("stored artifact mutated: size=%d media=%s", record.SizeBytes, record.MediaType)
	}
}

func TestPrepareVisionImageRejectsSpoofedMediaType(t *testing.T) {
	if _, _, ok := prepareVisionImage([]byte("not actually a png"), "image/png"); ok {
		t.Fatal("expected spoofed PNG to be rejected")
	}
	if _, _, ok := prepareVisionImage([]byte("<svg></svg>"), "image/svg+xml"); ok {
		t.Fatal("expected SVG to be rejected")
	}
}

type visionRecordingProvider struct {
	requests []*llm.LLMRequest
}

func (p *visionRecordingProvider) Chat(_ context.Context, req *llm.LLMRequest) (*llm.LLMResponse, error) {
	copied := *req
	copied.Messages = cloneMessages(req.Messages)
	p.requests = append(p.requests, &copied)
	return &llm.LLMResponse{Content: "I see the image."}, nil
}

func TestChatWithVisionAttachmentNotPersistedAndSingleTurnOnly(t *testing.T) {
	db, convID, svc, workDir := newVisionArtifactTestEnv(t)
	const principalID = "face:tester"

	pngBytes := encodeTestPNG(t, 32, 32, false)
	ref, err := svc.UploadFromFace(t.Context(), convID, principalID, "shot.png", bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatal(err)
	}

	provider := &visionRecordingProvider{}
	core, err := New(provider, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStore(db, convID); err != nil {
		t.Fatal(err)
	}
	core.SetArtifactService(svc, workDir)
	core.SetModelIdentity("gemini", "gemini-4-carbon")

	ctx := requestctx.WithRequestID(t.Context(), "req-turn-1")
	ctx = requestctx.WithPrincipalID(ctx, principalID)
	ctx = WithAttachedArtifacts(ctx, []protocol.ArtifactRef{ref})

	reply, err := core.Chat(ctx, "what is this?")
	if err != nil || reply != "I see the image." {
		t.Fatalf("turn 1 = %q, %v", reply, err)
	}
	if len(provider.requests) != 1 || len(provider.requests[0].Messages) != 1 || len(provider.requests[0].Messages[0].Images) != 1 {
		t.Fatalf("turn 1 provider request did not carry image: %+v", provider.requests)
	}

	// 验证 SQLite messages 表不持久化图片数据或附件上下文块。
	persisted, err := db.GetMessages(convID)
	if err != nil || len(persisted) < 2 {
		t.Fatalf("persisted messages = %+v, %v", persisted, err)
	}
	if strings.Contains(persisted[0].Content, "<attached_artifacts>") || strings.Contains(persisted[0].ContextBlocks, "<attached_artifacts>") {
		t.Fatalf("persisted user message leaked attachment metadata: %+v", persisted[0])
	}

	// 第二轮无附件请求，不应再携带历史图片。
	ctx2 := requestctx.WithRequestID(t.Context(), "req-turn-2")
	ctx2 = requestctx.WithPrincipalID(ctx2, principalID)
	if _, err := core.Chat(ctx2, "follow up"); err != nil {
		t.Fatal(err)
	}
	if len(provider.requests) != 2 {
		t.Fatalf("requests len = %d, want 2", len(provider.requests))
	}
	for _, msg := range provider.requests[1].Messages {
		if len(msg.Images) != 0 {
			t.Fatalf("later turn carried stale images: %+v", msg)
		}
	}
}

func TestModelSupportsVisionFromResolvedContext(t *testing.T) {
	core, err := New(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), chatModelKey{}, chatModel{
		resolution: modelregistry.Resolved{
			Model:          protocol.FaceModelView{ID: "custom", Capabilities: []string{"vision"}},
			SupportsVision: true,
		},
	})
	if !core.modelSupportsVision(ctx) {
		t.Fatal("expected modelSupportsVision=true from resolved context")
	}
}
