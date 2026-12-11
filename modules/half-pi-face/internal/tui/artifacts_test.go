package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-face/internal/client"
)

type fakeArtifactDownloader struct {
	gotArtifactID string
	gotTargetPath string
	gotExpected   string
	result        client.ArtifactDownloadResult
	err           error
}

func (f *fakeArtifactDownloader) DownloadArtifactToFile(_ context.Context, artifactID, targetPath, expectedSHA256 string) (client.ArtifactDownloadResult, error) {
	f.gotArtifactID = artifactID
	f.gotTargetPath = targetPath
	f.gotExpected = expectedSHA256
	return f.result, f.err
}

func TestCapabilitiesIncludeArtifactsFeature(t *testing.T) {
	model, connection := readyModel(t)
	model.idSource = sequenceIDSource(t, "cap-req")
	cmd, err := model.requestCapabilities()
	if err != nil {
		t.Fatalf("requestCapabilities failed: %v", err)
	}
	runCommand(t, cmd)
	if len(connection.sent) != 1 {
		t.Fatalf("expected 1 sent envelope, got %d", len(connection.sent))
	}
	payload, err := protocol.DecodePayload[protocol.FaceCapabilitiesGet](&connection.sent[0])
	if err != nil {
		t.Fatalf("decode capabilities request: %v", err)
	}
	if !slices.Contains(payload.AcceptFeatures, string(protocol.FaceFeatureArtifacts)) {
		t.Fatalf("AcceptFeatures %v does not contain %s", payload.AcceptFeatures, protocol.FaceFeatureArtifacts)
	}

	model.features[protocol.FaceFeatureArtifacts] = struct{}{}
	model.idSource = sequenceIDSource(t, "sub-req")
	subCmd, err := model.requestSubscribe("conv-1", "")
	if err != nil {
		t.Fatalf("requestSubscribe failed: %v", err)
	}
	runCommand(t, subCmd)
	subPayload, err := protocol.DecodePayload[protocol.FaceSubscribe](&connection.sent[1])
	if err != nil {
		t.Fatalf("decode subscribe request: %v", err)
	}
	if !slices.Contains(subPayload.EventTypes, protocol.FaceEventArtifactReady) {
		t.Fatalf("subscribe EventTypes %v does not contain %s", subPayload.EventTypes, protocol.FaceEventArtifactReady)
	}
}

func TestArtifactListCommandAndResult(t *testing.T) {
	model, connection := readyModel(t)
	model.features[protocol.FaceFeatureArtifacts] = struct{}{}
	model.activeID = "conv-1"
	model.conversations["conv-1"] = newConversation("conv-1")
	model.idSource = sequenceIDSource(t, "art-list-1")

	model.composer.SetValue("/artifact list")
	cmd, err := model.submitComposer()
	if err != nil {
		t.Fatalf("submitComposer(/artifact list) failed: %v", err)
	}
	runCommand(t, cmd)
	if len(connection.sent) != 1 || connection.sent[0].Type != protocol.TypeFaceArtifactList {
		t.Fatalf("expected %s, got %+v", protocol.TypeFaceArtifactList, connection.sent)
	}

	future := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	resEnv, err := protocol.NewEnvelope("art-list-1", protocol.TypeFaceResult, protocol.FaceResult{
		RequestID:      "art-list-1",
		ConversationID: "conv-1",
		Status:         protocol.FaceResultSucceeded,
		Data: resultData(t, protocol.FaceArtifactListResult{
			Artifacts: []protocol.ArtifactRef{
				{
					ArtifactID:     "art_01abcdefghijklmnop",
					ConversationID: "conv-1",
					Direction:      protocol.ArtifactHandToFace,
					Filename:       "chart.png",
					MediaType:      "image/png",
					SizeBytes:      2048,
					SHA256:         strings.Repeat("a", 64),
					Previewable:    true,
					CreatedAt:      time.Now().UTC().Format(time.RFC3339),
					ExpiresAt:      future,
				},
			},
		}),
	})
	if err != nil {
		t.Fatalf("build result envelope: %v", err)
	}
	model.applyEnvelope(*resEnv)

	notice := model.conversations["conv-1"].Notice
	for _, want := range []string{"art_01abcdefghi...", "chart.png", "Hand→Face", "2.0 KiB", "image/png"} {
		if !strings.Contains(notice, want) {
			t.Fatalf("artifact list notice %q missing %q", notice, want)
		}
	}
}

func TestArtifactSaveAsyncAndErrors(t *testing.T) {
	model, _ := readyModel(t)
	model.features[protocol.FaceFeatureArtifacts] = struct{}{}
	model.activeID = "conv-1"
	conv := newConversation("conv-1")
	sha := strings.Repeat("b", 64)
	conv.Artifacts["art_01save123"] = protocol.ArtifactRef{
		ArtifactID: "art_01save123",
		Filename:   "data.csv",
		SizeBytes:  1536,
		SHA256:     sha,
	}
	model.conversations["conv-1"] = conv

	downloader := &fakeArtifactDownloader{
		result: client.ArtifactDownloadResult{
			ArtifactID: "art_01save123",
			Filename:   "data.csv",
			Path:       "/tmp/data.csv",
			SizeBytes:  1536,
			SHA256:     sha,
		},
	}
	model.artifactDownloader = downloader

	model.composer.SetValue("/artifact save art_01save123 /tmp/data.csv")
	cmd, err := model.submitComposer()
	if err != nil {
		t.Fatalf("submitComposer(/artifact save) failed: %v", err)
	}
	if cmd == nil {
		t.Fatal("expected async download tea.Cmd")
	}
	msg := cmd()
	if downloader.gotArtifactID != "art_01save123" || downloader.gotTargetPath != "/tmp/data.csv" || downloader.gotExpected != sha {
		t.Fatalf("unexpected downloader args: id=%q path=%q sha=%q", downloader.gotArtifactID, downloader.gotTargetPath, downloader.gotExpected)
	}
	model.Update(msg)
	if !strings.Contains(conv.Notice, "已保存 data.csv (1.5 KiB) -> /tmp/data.csv (sha256: bbbbbbbbbbbb...)") {
		t.Fatalf("unexpected success notice: %q", conv.Notice)
	}

	errCases := []struct {
		err  error
		want string
	}{
		{client.ErrArtifactGone, "已过期"},
		{client.ErrArtifactForbidden, "无权限"},
		{fmt.Errorf("wrap: %w", client.ErrArtifactExists), "已存在"},
	}
	for _, tc := range errCases {
		downloader.err = tc.err
		model.composer.SetValue("/artifact save art_01save123")
		cmd, err := model.submitComposer()
		if err != nil {
			t.Fatalf("submitComposer failed: %v", err)
		}
		model.Update(cmd())
		if !strings.Contains(conv.Notice, tc.want) {
			t.Fatalf("error %v: expected notice containing %q, got %q", tc.err, tc.want, conv.Notice)
		}
	}
}

func TestArtifactUnavailableAndCompletionAndReadyEvent(t *testing.T) {
	model, _ := readyModel(t)
	model.composer.SetValue("/artifact list")
	if _, err := model.submitComposer(); err == nil || !strings.Contains(err.Error(), "conversation") {
		t.Fatalf("expected no-conversation error, got %v", err)
	}

	model.activeID = "conv-1"
	model.conversations["conv-1"] = newConversation("conv-1")
	model.composer.SetValue("/artifact list")
	if _, err := model.submitComposer(); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("expected feature-unavailable error, got %v", err)
	}

	model.features[protocol.FaceFeatureArtifacts] = struct{}{}
	eventEnv, err := protocol.NewEnvelope("", protocol.TypeFaceEvent, protocol.FaceEvent{
		EventSeq:       1,
		ConversationID: "conv-1",
		Type:           protocol.FaceEventArtifactReady,
		Source:         "artifact",
		Level:          protocol.FaceEventLevelInfo,
		Message:        "Artifact ready",
		Data: resultData(t, protocol.ArtifactRef{
			ArtifactID:     "art_01ready",
			ConversationID: "conv-1",
			Direction:      protocol.ArtifactHandToFace,
			Filename:       "output.log",
			MediaType:      "text/plain",
			SizeBytes:      512,
			SHA256:         strings.Repeat("c", 64),
			Previewable:    false,
			CreatedAt:      time.Now().UTC().Format(time.RFC3339),
			ExpiresAt:      time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		}),
		Timestamp: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("build event envelope: %v", err)
	}
	model.applyEnvelope(*eventEnv)
	if _, ok := model.conversations["conv-1"].Artifacts["art_01ready"]; !ok {
		t.Fatal("expected artifact.ready event to cache artifact")
	}

	cmdCompletions := model.commands.Complete(model, "/art")
	if len(cmdCompletions) == 0 || cmdCompletions[0].Label != "/artifact" {
		t.Fatalf("expected /artifact completion, got %+v", cmdCompletions)
	}
	actionCompletions := model.commands.Complete(model, "/artifact ")
	if len(actionCompletions) != 2 || actionCompletions[0].Label != "list" || actionCompletions[1].Label != "save" {
		t.Fatalf("expected list/save completions, got %+v", actionCompletions)
	}
	idCompletions := model.commands.Complete(model, "/artifact save art_")
	if len(idCompletions) != 1 || idCompletions[0].Insert != "art_01ready" {
		t.Fatalf("expected art_01ready completion, got %+v", idCompletions)
	}
}
