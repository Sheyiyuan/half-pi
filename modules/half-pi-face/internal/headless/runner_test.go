package headless

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

type fakeConnection struct {
	ready     protocol.Envelope
	reads     chan incoming
	sent      chan protocol.Envelope
	closed    chan struct{}
	closeOnce sync.Once
}

func newFakeConnection(t *testing.T) *fakeConnection {
	t.Helper()
	ready, err := protocol.NewEnvelope("registered-1", protocol.TypeRegistered, protocol.Registered{
		ProtocolVersion: protocol.ProtocolVersion, ClientID: "face-1", ServerID: "mind",
		SessionID: "session-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	ready.SessionID, ready.From, ready.To, ready.Seq = "session-1", "mind", "face-1", 1
	return &fakeConnection{
		ready: *ready, reads: make(chan incoming, 4), sent: make(chan protocol.Envelope, 4),
		closed: make(chan struct{}),
	}
}

func (c *fakeConnection) RegisteredEnvelope() protocol.Envelope { return c.ready }
func (c *fakeConnection) Send(env protocol.Envelope) error {
	c.sent <- env
	return nil
}
func (c *fakeConnection) Read() (protocol.Envelope, error) {
	select {
	case result := <-c.reads:
		return result.env, result.err
	case <-c.closed:
		return protocol.Envelope{}, io.EOF
	}
}
func (c *fakeConnection) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

type lineWriter struct {
	mu     sync.Mutex
	buffer bytes.Buffer
	lines  chan []byte
}

func newLineWriter() *lineWriter { return &lineWriter{lines: make(chan []byte, 8)} }

func (w *lineWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	written, _ := w.buffer.Write(data)
	for {
		line, err := w.buffer.ReadBytes('\n')
		if err != nil {
			if len(line) > 0 {
				_, _ = w.buffer.Write(line)
			}
			break
		}
		w.lines <- append([]byte(nil), line...)
	}
	return written, nil
}

func nextOutput(t *testing.T, output *lineWriter) protocol.Envelope {
	t.Helper()
	select {
	case line := <-output.lines:
		env, err := protocol.StrictDecode[protocol.Envelope](line)
		if err != nil {
			t.Fatal(err)
		}
		return env
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for Headless output")
		return protocol.Envelope{}
	}
}

func TestRunEmitsRegisteredAndForwardsValidatedMessages(t *testing.T) {
	conn := newFakeConnection(t)
	inputReader, inputWriter := io.Pipe()
	defer inputReader.Close()
	output := newLineWriter()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, conn, inputReader, output) }()
	if ready := nextOutput(t, output); ready.Type != protocol.TypeRegistered || ready.Seq != 1 {
		t.Fatalf("ready = %+v", ready)
	}

	command, err := protocol.NewEnvelope("msg-chat", protocol.TypeFaceChat, protocol.FaceChat{
		RequestID: "request-chat", ConversationID: "conversation-1", Content: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(command)
	if _, err := inputWriter.Write(append(encoded, '\n')); err != nil {
		t.Fatal(err)
	}
	select {
	case sent := <-conn.sent:
		if sent.Type != protocol.TypeFaceChat || sent.SessionID != "" || sent.Seq != 0 {
			t.Fatalf("sent = %+v", sent)
		}
	case <-time.After(time.Second):
		t.Fatal("command was not forwarded")
	}

	accepted, _ := protocol.NewEnvelope("accepted-1", protocol.TypeFaceAccepted, protocol.FaceAccepted{
		RequestID: "request-chat", ConversationID: "conversation-1", Operation: protocol.FaceOperationChat,
	})
	accepted.SessionID, accepted.From, accepted.To, accepted.Seq = "session-1", "mind", "face-1", 2
	conn.reads <- incoming{env: *accepted}
	if got := nextOutput(t, output); got.Type != protocol.TypeFaceAccepted || got.Seq != 2 {
		t.Fatalf("accepted output = %+v", got)
	}
	cancel()
	_ = inputWriter.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Headless runner did not stop")
	}
}

func TestRunRejectsInvalidInputWithoutEchoingIt(t *testing.T) {
	conn := newFakeConnection(t)
	secret := "do-not-echo-this-secret"
	input := bytes.NewBufferString(`{"type":"face.result","payload":{"request_id":"` + secret + `","status":"succeeded"}}` + "\n")
	output := newLineWriter()
	err := Run(context.Background(), conn, input, output)
	if err == nil {
		t.Fatalf("Run error = %v", err)
	}
	if bytes.Contains([]byte(err.Error()), []byte(secret)) {
		t.Fatalf("error leaked input payload: %v", err)
	}
	if ready := nextOutput(t, output); ready.Type != protocol.TypeRegistered {
		t.Fatalf("ready = %+v", ready)
	}
	select {
	case env := <-conn.sent:
		t.Fatalf("invalid input was sent: %+v", env)
	default:
	}
}

func TestDecodeCommandRejectsConnectionFields(t *testing.T) {
	_, err := decodeCommand([]byte(`{
		"msg_id":"msg-1","type":"face.conversation.list","session_id":"forged",
		"payload":{"request_id":"request-1"}
	}`))
	if err == nil {
		t.Fatal("decodeCommand accepted forged connection fields")
	}
}

func TestRunValidatesNestedReportResultBeforeOutput(t *testing.T) {
	conn := newFakeConnection(t)
	inputReader, inputWriter := io.Pipe()
	defer inputReader.Close()
	defer inputWriter.Close()
	output := newLineWriter()
	done := make(chan error, 1)
	go func() { done <- Run(t.Context(), conn, inputReader, output) }()
	if got := nextOutput(t, output); got.Type != protocol.TypeRegistered {
		t.Fatalf("registered = %s", got.Type)
	}
	query := protocol.FaceReportList{RequestID: "query", ConversationID: "conversation"}
	command, err := protocol.NewEnvelope("list-reports", protocol.TypeFaceReportList, query)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(inputWriter).Encode(command); err != nil {
		t.Fatal(err)
	}
	select {
	case sent := <-conn.sent:
		if sent.Type != protocol.TypeFaceReportList {
			t.Fatalf("forwarded %s", sent.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("report command was not forwarded")
	}
	accepted, err := protocol.NewEnvelope("accepted", protocol.TypeFaceAccepted, protocol.FaceAccepted{
		RequestID: query.RequestID, ConversationID: query.ConversationID, Operation: protocol.FaceOperationReportList,
	})
	if err != nil {
		t.Fatal(err)
	}
	conn.reads <- incoming{env: *accepted}
	if got := nextOutput(t, output); got.Type != protocol.TypeFaceAccepted {
		t.Fatalf("accepted = %s", got.Type)
	}
	badResult, err := protocol.NewEnvelope("bad-result", protocol.TypeFaceResult, protocol.FaceResult{
		RequestID: query.RequestID, ConversationID: query.ConversationID, Status: protocol.FaceResultSucceeded,
		Data: json.RawMessage(`{"reports":[],"unexpected":true}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	conn.reads <- incoming{env: *badResult}
	select {
	case runErr := <-done:
		if runErr == nil || !strings.Contains(runErr.Error(), "invalid report result data") {
			t.Fatalf("Run error = %v", runErr)
		}
	case <-time.After(time.Second):
		t.Fatal("Headless did not reject nested result")
	}
	select {
	case line := <-output.lines:
		t.Fatalf("invalid report result was written: %s", line)
	default:
	}
}

func TestToolOutputDetailResultRejectsUncorrelatedEvidenceAndMalformedPage(t *testing.T) {
	const outputID = "11111111111111111111111111111111"
	detail := detailQuery{
		operation: protocol.FaceOperationToolOutputRead,
		output:    protocol.FaceToolOutputRead{OutputID: outputID, Offset: 2, Limit: 2},
	}
	page := protocol.ToolOutputPage{
		OutputID: outputID, Status: protocol.ToolOutputAvailable, Offset: 2, NextOffset: 4, TotalBytes: 4,
		Details: "ab", Digest: "sha256:" + strings.Repeat("f", 64), EOF: true,
	}
	for _, target := range []struct {
		name  string
		page  protocol.ToolOutputPage
		valid bool
	}{
		{"valid", page, true},
		{"other ID", protocol.ToolOutputPage{OutputID: strings.Repeat("2", 32), Status: protocol.ToolOutputUnsupported, EOF: true}, false},
		{"malformed cursor", protocol.ToolOutputPage{OutputID: outputID, Status: protocol.ToolOutputAvailable,
			Offset: 2, NextOffset: 1, Details: "ab", TotalBytes: 4, Digest: page.Digest}, false},
	} {
		t.Run(target.name, func(t *testing.T) {
			raw, err := json.Marshal(target.page)
			if err != nil {
				t.Fatal(err)
			}
			if err := validateDetailResult(raw, detail); (err == nil) != target.valid {
				t.Fatalf("validateDetailResult = %v", err)
			}
		})
	}
}

func TestDelegationDetailRequiresBoundIDAndNegotiatedReports(t *testing.T) {
	stamp := time.Unix(1, 0).UTC()
	record := protocol.FaceDelegation{DelegationID: "actual", ParentChatID: "parent", HandID: "hand",
		Status: protocol.FaceDelegationQueued, Version: 1, CreatedAt: stamp}
	recordData, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	tracked := detailQuery{operation: protocol.FaceOperationDelegationGet, delegation: "requested"}
	if err := validateDetailResult(recordData, tracked); err == nil {
		t.Fatal("Headless accepted a different delegation ID")
	}
	tracked.delegation = record.DelegationID
	if err := validateDetailResult(recordData, tracked); err != nil {
		t.Fatal(err)
	}
	page := protocol.FaceReportListResult{NewerCursor: "report", Reports: []protocol.FaceReport{{
		ReportID: "report", SubjectID: "actual", SubjectKind: protocol.FaceReportSubjectDelegation,
		ReportKind: protocol.FaceReportKindDelegationTerminal, Outcome: protocol.FaceReportOutcomeSucceeded,
		CreatedAt: stamp, FinishedAt: stamp, Evidence: []protocol.FaceReportEvidenceRef{},
	}}}
	data, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	reportQuery := detailQuery{operation: protocol.FaceOperationReportList}
	negotiated := negotiatedDetails{reports: true}
	if err := negotiated.validateResult(data, reportQuery); err == nil {
		t.Fatal("reports-only Headless accepted a delegation report")
	}
	negotiated.delegations = true
	if err := negotiated.validateResult(data, reportQuery); err != nil {
		t.Fatal(err)
	}
}

func TestHeadlessRequiresDelegationApprovalNegotiation(t *testing.T) {
	now := time.Now().UTC()
	item := protocol.FaceDelegation{DelegationID: "delegation", ParentChatID: "chat", HandID: "hand",
		Status: protocol.FaceDelegationAwaitingApproval, ApprovalID: "approval", Version: 2, CreatedAt: now, StartedAt: &now}
	data, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	approval := protocol.ApprovalRequest{ApprovalID: "approval", ConversationID: "conversation", RequestID: "chat",
		Tool: "read_task_log", Reason: "inspect", ArgsDigest: "sha256:" + strings.Repeat("a", 64), ExpiresAt: now.Add(time.Minute),
		Delegation: &protocol.DelegationApprovalBinding{DelegationID: "delegation", HandID: "hand", Step: 1, PolicyVersion: "worker-v1"}}
	snapshot, err := protocol.NewEnvelope("snapshot", protocol.TypeFaceSnapshot, protocol.FaceSnapshot{
		RequestID: "snapshot", Snapshot: protocol.ConversationSnapshot{PendingApprovals: []protocol.ApprovalSummary{approval}},
	})
	if err != nil {
		t.Fatal(err)
	}
	check := func(flags negotiatedDetails, wantError bool) {
		t.Helper()
		if err := flags.validateResult(data, detailQuery{operation: protocol.FaceOperationDelegationGet}); (err != nil) != wantError {
			t.Fatalf("delegation result check = %v, want error %v", err, wantError)
		}
		if err := validateDetailResponse(*snapshot, nil, &flags); (err != nil) != wantError {
			t.Fatalf("pending approval check = %v, want error %v", err, wantError)
		}
	}
	check(negotiatedDetails{delegations: true}, true)
	check(negotiatedDetails{delegations: true, delegationApprovals: true}, false)
	item.ApprovalID, item.ApprovalGranted = "", true
	data, err = json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	flags := negotiatedDetails{delegations: true, delegationApprovals: true}
	query := detailQuery{operation: protocol.FaceOperationDelegationGet}
	if err := flags.validateResult(data, query); err == nil {
		t.Fatal("Headless accepted unnegotiated approval grant state")
	}
	flags.delegationApprovalState = true
	if err := flags.validateResult(data, query); err != nil {
		t.Fatalf("negotiated approval grant state: %v", err)
	}
}
