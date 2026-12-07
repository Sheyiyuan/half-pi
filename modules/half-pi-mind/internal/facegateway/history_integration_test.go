package facegateway

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

const (
	historyConversation = "conv-history"
	legacyToolOutput    = "legacy-private-tool-output"
	internalToolOutput  = "internal-private-tool-output"
	projectedToolOutput = "visible-tool-output"
)

func TestEncryptedFaceHistoryProjectionAndPaging(t *testing.T) {
	fixture := newGatewayFixture(t, 32)
	groupID := fixture.conversations.GroupID()
	for _, conversationID := range []string{historyConversation, "other-conversation"} {
		if err := fixture.store.CreateSessionNamed(groupID, conversationID, "History"); err != nil {
			t.Fatal(err)
		}
	}
	messages := seedFaceHistory(t, fixture.store)
	operator, err := fixture.store.AddFaceToken("history-operator", []protocol.FaceScope{protocol.FaceScopeSessionsRead})
	if err != nil {
		t.Fatal(err)
	}
	observer, err := fixture.store.AddFaceToken("history-observer", []protocol.FaceScope{
		protocol.FaceScopeSessionsRead, protocol.FaceScopeHandsRead, protocol.FaceScopeRunsRead, protocol.FaceScopeTasksRead,
	})
	if err != nil {
		t.Fatal(err)
	}
	url := startGatewayWireServer(t, fixture)
	face := connectWireFace(t, url, operator.Label, operator.Token, operator.ApplicationKey)
	legacy := historySnapshot(t, face)
	if legacy.History != nil || legacy.Messages[0].Seq <= 1 {
		t.Fatalf("legacy snapshot pagination = %+v, first sequence = %d", legacy.History, legacy.Messages[0].Seq)
	}
	negotiateHistoryPaging(t, face)
	snapshot := historySnapshot(t, face)
	if snapshot.History == nil || snapshot.History.NextBeforeSeq == 0 || snapshot.History.ToolNextCursor == "" ||
		snapshot.Messages[len(snapshot.Messages)-1].Seq != len(messages) {
		t.Fatalf("snapshot did not return both continuation positions: %+v", snapshot.History)
	}
	if latest := snapshot.ToolHistory[len(snapshot.ToolHistory)-1]; latest.Result == nil || latest.Result.Stdout != projectedToolOutput {
		t.Fatalf("transparent history dropped its approved projection: %+v", latest)
	}
	seenMessages := make(map[int]bool)
	var checkedPreview, checkedEmpty bool
	checkMessages := func(rows []protocol.FaceMessage) {
		for _, row := range rows {
			if seenMessages[row.Seq] || !utf8.ValidString(row.Content) || row.Role == "tool" && row.Content != protocol.FaceToolHistorySummary {
				t.Fatalf("invalid history row %d (%s)", row.Seq, row.Role)
			}
			seenMessages[row.Seq] = true
			if row.Seq == len(messages)-1 {
				checkedPreview = len(row.Content) < len(messages[row.Seq-1].Content) && strings.HasSuffix(row.Content, "[Message truncated for history]")
			}
			if row.Seq == 2 {
				checkedEmpty = row.Content == ""
			}
		}
	}
	checkMessages(snapshot.Messages)
	for next := snapshot.History.NextBeforeSeq; next > 0; {
		page := historyCommand[protocol.ConversationMessagesResult](t, face, protocol.TypeFaceConversationMessages, protocol.FaceOperationConversationMessages,
			protocol.FaceConversationMessages{RequestID: "history-page", ConversationID: historyConversation, BeforeSeq: next, Limit: protocol.MaxFaceMessageListLimit})
		if len(page.Messages) == 0 || page.Messages[len(page.Messages)-1].Seq != next-1 {
			t.Fatalf("message page skipped sequence %d", next-1)
		}
		checkMessages(page.Messages)
		next = page.NextBeforeSeq
	}
	if len(seenMessages) != len(messages) || !checkedPreview || !checkedEmpty {
		t.Fatalf("paged %d of %d messages, preview=%t, empty assistant=%t", len(seenMessages), len(messages), checkedPreview, checkedEmpty)
	}

	checkTools := func(records []protocol.ToolHistoryProjection, seen map[string]bool) {
		for _, tool := range records {
			if seen[tool.RequestID] || tool.DetailMode == protocol.FaceDetailModeSummary && (tool.Args != nil || tool.Result != nil) {
				t.Fatalf("duplicate tool or leaked summary projection: %+v", tool)
			}
			seen[tool.RequestID] = true
		}
	}
	seenTools := make(map[string]bool)
	checkTools(snapshot.ToolHistory, seenTools)
	for cursor := snapshot.History.ToolNextCursor; cursor != ""; {
		page := historyCommand[protocol.ConversationToolHistoryResult](t, face, protocol.TypeFaceConversationToolHistory, protocol.FaceOperationConversationToolHistory,
			protocol.FaceConversationToolHistory{RequestID: "history-tools", ConversationID: historyConversation, Cursor: cursor, Limit: 7})
		checkTools(page.ToolHistory, seenTools)
		cursor = page.NextCursor
	}
	if len(seenTools) != 23 {
		t.Fatalf("paged %d tools, want 23", len(seenTools))
	}
	if err := face.SendPayload("foreign-cursor", protocol.TypeFaceConversationToolHistory, protocol.FaceConversationToolHistory{
		RequestID: "foreign-cursor", ConversationID: "other-conversation", Cursor: snapshot.History.ToolNextCursor,
	}); err != nil {
		t.Fatal(err)
	}
	if _, failure, err := wss.ReadPayload[protocol.FaceError](face); err != nil || failure.Code != protocol.FaceErrorInvalidRequest {
		t.Fatalf("foreign cursor error = %+v, %v", failure, err)
	}
	_ = face.Conn.Close()
	for deadline := time.Now().Add(time.Second); fixture.hub.PeerByType(hub.PeerFace, operator.Label) != nil; {
		if time.Now().After(deadline) {
			t.Fatal("operator connection remained registered after disconnect")
		}
		time.Sleep(time.Millisecond)
	}

	for _, credential := range []*store.FaceCredential{operator, observer} {
		lower := connectWireFace(t, url, credential.Label, credential.Token, credential.ApplicationKey)
		negotiateHistoryPaging(t, lower)
		if err := lower.SendPayload("summary", protocol.TypeFaceSubscribe, protocol.FaceSubscribe{
			RequestID: "summary", ConversationIDs: []string{historyConversation}, DetailMode: protocol.FaceDetailModeSummary,
		}); err != nil {
			t.Fatal(err)
		}
		if _, accepted, err := wss.ReadPayload[protocol.FaceAccepted](lower); err != nil || accepted.Operation != protocol.FaceOperationSubscribe {
			t.Fatalf("summary subscribe = %+v, %v", accepted, err)
		}
		summary := historySnapshot(t, lower)
		page := historyCommand[protocol.ConversationToolHistoryResult](t, lower, protocol.TypeFaceConversationToolHistory, protocol.FaceOperationConversationToolHistory,
			protocol.FaceConversationToolHistory{RequestID: "summary-page", ConversationID: historyConversation, Cursor: summary.History.ToolNextCursor})
		for _, list := range [][]protocol.ToolHistoryProjection{summary.ToolHistory, page.ToolHistory} {
			for _, tool := range list {
				if tool.Args != nil || tool.Result != nil {
					t.Fatalf("summary history leaked details to %s: %+v", credential.Label, tool)
				}
			}
		}
		_ = lower.Conn.Close()
	}
}

func seedFaceHistory(t *testing.T, db *store.Store) []store.Message {
	t.Helper()
	messages := []store.Message{{Role: "tool", Content: legacyToolOutput, ToolID: "legacy"}, {Role: "assistant", Content: ""}}
	for range 60 {
		messages = append(messages, store.Message{Role: "assistant", Content: "earlier response"})
	}
	large := strings.Repeat("界\x01", 160_000)
	for range 4 {
		messages = append(messages, store.Message{Role: "assistant", Content: large})
	}
	messages = append(messages, store.Message{Role: "assistant", Content: strings.Repeat("界", 1_600_000)})
	messages = append(messages, store.Message{Role: "tool", Content: internalToolOutput, RequestID: "tool-22", ToolID: "current"})
	for index := range messages {
		messages[index].Seq = index + 1
	}
	if err := db.AppendMessages(historyConversation, 0, messages); err != nil {
		t.Fatal(err)
	}
	created := time.UnixMilli(1760000000000)
	digest := fmt.Sprintf("sha256:%064x", 1)
	for index := range 23 {
		record := store.ToolDisplayProjection{
			ConversationID: historyConversation, RequestID: fmt.Sprintf("tool-%02d", index), Ordinal: 1,
			Tool: "read_file", DetailMode: protocol.FaceDetailModeSummary, ArgsDigest: "sha256:args", CreatedAt: created,
		}
		if index%2 == 0 {
			record.DetailMode = protocol.FaceDetailModeTransparent
			record.ProjectionVersion = protocol.FaceToolDisplayProjectionVersion
			record.Args = &protocol.ToolArgsView{ProjectionVersion: record.ProjectionVersion, Fields: map[string]protocol.ToolFieldView{}, Warnings: []string{}}
		}
		if err := db.CreateToolDisplayProjection(record); err != nil {
			t.Fatal(err)
		}
		var output *protocol.ToolOutputView
		outputBytes := 0
		if record.Args != nil {
			outputBytes = len(projectedToolOutput)
			output = &protocol.ToolOutputView{Stdout: projectedToolOutput, StdoutBytes: outputBytes, OutputBytes: outputBytes,
				Digest: digest, Warnings: []string{}}
		}
		if err := db.CompleteToolDisplayProjection(historyConversation, record.RequestID, 1, output, true,
			record.ProjectionVersion, []string{}, outputBytes, digest, false, "", created.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	return messages
}

func negotiateHistoryPaging(t *testing.T, face *wss.SessionConn) {
	t.Helper()
	capabilities := historyCommand[protocol.FaceCapabilitiesResult](t, face, protocol.TypeFaceCapabilitiesGet, protocol.FaceOperationCapabilitiesGet,
		protocol.FaceCapabilitiesGet{RequestID: "history-capabilities", AcceptFeatures: []string{string(protocol.FaceFeatureHistoryPaging)}})
	for _, feature := range capabilities.Features {
		if feature == protocol.FaceFeatureHistoryPaging {
			return
		}
	}
	t.Fatal("history paging capability was not negotiated")
}

func historySnapshot(t *testing.T, face *wss.SessionConn) protocol.ConversationSnapshot {
	t.Helper()
	historyAccept(t, face, protocol.TypeFaceConversationSnapshot, protocol.FaceOperationConversationSnapshot,
		protocol.FaceConversationSnapshot{RequestID: "history-snapshot", ConversationID: historyConversation})
	env, snapshot, err := wss.ReadPayload[protocol.FaceSnapshot](face)
	if err != nil || env.Type != protocol.TypeFaceSnapshot {
		t.Fatalf("read history snapshot, envelope %s: %v", env.Type, err)
	}
	checkHistoryFrame(t, env)
	return snapshot.Snapshot
}

func historyCommand[T any](t *testing.T, face *wss.SessionConn, typ string, op protocol.FaceOperation, payload any) T {
	t.Helper()
	historyAccept(t, face, typ, op, payload)
	env, result, err := wss.ReadPayload[protocol.FaceResult](face)
	if err != nil || env.Type != protocol.TypeFaceResult || result.Status != protocol.FaceResultSucceeded {
		t.Fatalf("%s result: %s %s, %v", op, result.Status, result.Error, err)
	}
	if err := protocol.ValidateFaceResultData(op, result.Data); err != nil {
		t.Fatal(err)
	}
	checkHistoryFrame(t, env)
	value, err := protocol.StrictDecode[T](result.Data)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func historyAccept(t *testing.T, face *wss.SessionConn, typ string, op protocol.FaceOperation, payload any) {
	t.Helper()
	if err := face.Conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := face.SendPayload("history-request", typ, payload); err != nil {
		t.Fatal(err)
	}
	env, accepted, err := wss.ReadPayload[protocol.FaceAccepted](face)
	if err != nil || env.Type != protocol.TypeFaceAccepted || accepted.Operation != op {
		t.Fatalf("%s accepted = %s %+v, %v", op, env.Type, accepted, err)
	}
}

func checkHistoryFrame(t *testing.T, env protocol.Envelope) {
	t.Helper()
	if len(env.Payload) > faceHistoryBudget || bytes.Contains(env.Payload, []byte(legacyToolOutput)) || bytes.Contains(env.Payload, []byte(internalToolOutput)) {
		t.Fatalf("history frame has %d bytes or leaked internal tool content", len(env.Payload))
	}
}
