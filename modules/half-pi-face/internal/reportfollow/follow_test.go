package reportfollow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/facehttp"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-face/internal/client"
)

const testServer = "https://localhost:15707"

type fixtureDial func(context.Context) (client.Connection, error)

func (f fixtureDial) Connect(ctx context.Context) (client.Connection, error) { return f(ctx) }

type fixtureConnection struct {
	t      *testing.T
	frames chan protocol.Envelope
	closed chan struct{}
	once   sync.Once
	handle func(protocol.Envelope) error
}

func newFixtureConnection(t *testing.T) *fixtureConnection {
	t.Helper()
	c := &fixtureConnection{t: t, frames: make(chan protocol.Envelope, 32), closed: make(chan struct{})}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func (c *fixtureConnection) RegisteredEnvelope() protocol.Envelope { return protocol.Envelope{} }

func (c *fixtureConnection) Send(env protocol.Envelope) error { return c.handle(env) }

func (c *fixtureConnection) Read() (protocol.Envelope, error) {
	select {
	case env := <-c.frames:
		return env, nil
	case <-c.closed:
		return protocol.Envelope{}, io.EOF
	}
}

func (c *fixtureConnection) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *fixtureConnection) push(typ string, value any) {
	c.t.Helper()
	env, err := protocol.NewEnvelope("", typ, value)
	if err != nil {
		c.t.Fatal(err)
	}
	select {
	case c.frames <- *env:
	case <-c.closed:
		c.t.Fatal("connection closed before the fixture could send a message")
	}
}

func (c *fixtureConnection) accept(operation protocol.FaceOperation, requestID, conversationID string) {
	c.push(protocol.TypeFaceAccepted, protocol.FaceAccepted{
		RequestID: requestID, ConversationID: conversationID, Operation: operation,
	})
}

func (c *fixtureConnection) answer(requestID, conversationID string, value any) {
	c.t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		c.t.Fatal(err)
	}
	c.push(protocol.TypeFaceResult, protocol.FaceResult{
		RequestID: requestID, ConversationID: conversationID, Status: protocol.FaceResultSucceeded, Data: data,
	})
}

func (c *fixtureConnection) negotiate(principal string, features []protocol.FaceFeature, query func(protocol.FaceReportList) error) {
	c.t.Helper()
	step := 0
	c.handle = func(env protocol.Envelope) error {
		step++
		switch env.Type {
		case protocol.TypeFaceCapabilitiesGet:
			if step != 1 {
				c.t.Fatal("expected capability negotiation first")
			}
			req, _ := protocol.DecodePayload[protocol.FaceCapabilitiesGet](&env)
			for _, feature := range []protocol.FaceFeature{protocol.FaceFeatureReports, protocol.FaceFeatureDelegations, protocol.FaceFeatureRuleReports, protocol.FaceFeatureRuleAnalysis} {
				if !slices.Contains(req.AcceptFeatures, string(feature)) {
					c.t.Fatalf("missing requested capability %s", feature)
				}
			}
			c.accept(protocol.FaceOperationCapabilitiesGet, req.RequestID, "")
			c.answer(req.RequestID, "", protocol.FaceCapabilitiesResult{
				Revision: protocol.FaceProtocolRevision, Features: features,
				Identity: protocol.FaceIdentity{
					ID: principal, Label: "face", Profile: protocol.FaceProfileObserver,
					Scopes: []protocol.FaceScope{protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead, protocol.FaceScopeApprove},
				},
				Limits: protocol.FaceProtocolLimits{
					MaxChatContentBytes: protocol.MaxFaceChatContentBytes, MaxChatDeltaBytes: protocol.MaxFaceChatDeltaBytes,
					MaxChatStreamBytes: protocol.MaxFaceChatStreamBytes, MaxChatStreamChunks: protocol.MaxFaceChatStreamChunks,
					MaxMessageListLimit: protocol.MaxFaceMessageListLimit, MaxToolArgsBytes: protocol.MaxFaceToolArgsBytes,
					MaxToolOutputBytes: protocol.MaxFaceToolOutputBytes,
				},
			})
		case protocol.TypeFaceSubscribe:
			if step != 2 {
				c.t.Fatal("expected subscribe after negotiation")
			}
			req, _ := protocol.DecodePayload[protocol.FaceSubscribe](&env)
			if !slices.Equal(req.ConversationIDs, []string{"conversation"}) ||
				!slices.Equal(req.EventTypes, []protocol.FaceEventType{protocol.FaceEventReportChanged}) ||
				req.DetailMode != protocol.FaceDetailModeSummary {
				c.t.Fatalf("unexpected subscription %+v", req)
			}
			c.accept(protocol.FaceOperationSubscribe, req.RequestID, "")
		case protocol.TypeFaceReportList:
			if step < 3 {
				c.t.Fatal("expected subscribe before fetching reports")
			}
			req, _ := protocol.DecodePayload[protocol.FaceReportList](&env)
			if req.ConversationID != "conversation" || req.Before != "" || req.Limit != pageLimit {
				c.t.Fatalf("unexpected list request %+v", req)
			}
			return query(req)
		default:
			c.t.Fatalf("unexpected command %s", env.Type)
		}
		return nil
	}
}

func (c *fixtureConnection) page(req protocol.FaceReportList, more bool, reports ...protocol.FaceReport) {
	page := protocol.FaceReportListResult{Reports: append([]protocol.FaceReport{}, reports...), HasMore: more}
	if len(reports) > 0 {
		page.NewerCursor = reports[len(reports)-1].ReportID
		if more && req.After == "" {
			page.OlderCursor = reports[0].ReportID
		}
	}
	c.accept(protocol.FaceOperationReportList, req.RequestID, req.ConversationID)
	c.answer(req.RequestID, req.ConversationID, page)
}

func (c *fixtureConnection) hint(seq int64, report protocol.FaceReport) {
	c.t.Helper()
	data, err := json.Marshal(protocol.FaceReportChangedEventData{ReportID: report.ReportID, SubjectKind: report.SubjectKind})
	if err != nil {
		c.t.Fatal(err)
	}
	c.push(protocol.TypeFaceEvent, protocol.FaceEvent{
		ConversationID: "conversation", EventSeq: seq, Type: protocol.FaceEventReportChanged,
		Source: "report", Message: "Conversation report available", Level: protocol.FaceEventLevelInfo, Data: data, Timestamp: time.Now(),
	})
}

func testReport(id string, subject protocol.FaceReportSubjectKind, kind protocol.FaceReportKind, outcome protocol.FaceReportOutcome) protocol.FaceReport {
	return protocol.FaceReport{
		ReportID: id, SubjectID: "subject-" + id, SubjectKind: subject, ReportKind: kind, Outcome: outcome,
		Evidence: []protocol.FaceReportEvidenceRef{}, CreatedAt: time.Now(), FinishedAt: time.Now(),
	}
}

func taskReport(id string) protocol.FaceReport {
	return testReport(id, protocol.FaceReportSubjectTask, protocol.FaceReportKindTaskTerminal, protocol.FaceReportOutcomeSucceeded)
}

func testFollower(t *testing.T, path string, connector client.Connector, output, logs io.Writer) *follower {
	t.Helper()
	saved, err := loadCheckpoint(path, testServer, "conversation")
	if err != nil {
		t.Fatal(err)
	}
	return &follower{connector: connector, saved: saved, path: path, output: output, logs: logs, poll: time.Millisecond, backoff: time.Millisecond}
}

func reportIDs(t *testing.T, jsonl string) []string {
	t.Helper()
	var ids []string
	for _, line := range strings.Split(strings.TrimSuffix(jsonl, "\n"), "\n") {
		var value summary
		if err := json.Unmarshal([]byte(line), &value); err != nil || value.ConversationID != "conversation" || strings.Contains(line, "evidence") {
			t.Fatalf("invalid report summary %q: %v", line, err)
		}
		ids = append(ids, value.ReportID)
	}
	return ids
}

func TestFollowCatchesUpAfterDisconnectAndMissedHint(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "cursor.json")
	var output, logs bytes.Buffer
	first, second := newFixtureConnection(t), newFixtureConnection(t)
	features := []protocol.FaceFeature{protocol.FaceFeatureReports}
	first.negotiate("principal", features, func(req protocol.FaceReportList) error {
		switch req.After {
		case "":
			first.page(req, true, taskReport("latest"))
			first.hint(1, taskReport("latest"))
			first.hint(2, taskReport("latest"))
			return nil
		case "latest":
			return io.ErrClosedPipe
		default:
			t.Fatalf("first connection queried cursor %q", req.After)
			return nil
		}
	})
	second.negotiate("principal", features, func(req protocol.FaceReportList) error {
		switch req.After {
		case "latest":
			second.page(req, true, taskReport("missed"))
		case "missed":
			second.page(req, false, taskReport("caught-up"))
		case "caught-up":
			second.page(req, false, taskReport("poll-only"))
		case "poll-only":
			cancel()
			return io.ErrClosedPipe
		default:
			t.Fatalf("reconnected with cursor %q", req.After)
		}
		return nil
	})
	connections := 0
	connector := fixtureDial(func(context.Context) (client.Connection, error) {
		connections++
		switch connections {
		case 1:
			return first, nil
		case 2:
			return second, nil
		default:
			t.Fatalf("unexpected reconnect %d", connections)
			return nil, io.EOF
		}
	})
	if err := testFollower(t, path, connector, &output, &logs).run(ctx); err != nil {
		t.Fatal(err)
	}
	if got := reportIDs(t, output.String()); !slices.Equal(got, []string{"latest", "missed", "caught-up", "poll-only"}) {
		t.Fatalf("reports %v", got)
	}
	saved, err := loadCheckpoint(path, testServer, "conversation")
	if err != nil || saved.PrincipalID != "principal" || saved.ReportID != "poll-only" || logs.Len() != 0 {
		t.Fatalf("checkpoint %+v, logs %q, error %v", saved, &logs, err)
	}
}

func TestFollowExplainsGapAndStopsOnRevocation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "cursor.json")
	var output, logs bytes.Buffer
	conn := newFixtureConnection(t)
	conn.negotiate("principal", []protocol.FaceFeature{protocol.FaceFeatureReports}, func(req protocol.FaceReportList) error {
		switch req.After {
		case "expired-anchor":
			conn.accept(protocol.FaceOperationReportList, req.RequestID, req.ConversationID)
			conn.push(protocol.TypeFaceResult, protocol.FaceResult{
				RequestID: req.RequestID, ConversationID: req.ConversationID, Status: protocol.FaceResultFailed,
				ErrorCode: protocol.FaceErrorInvalidRequest, Error: "invalid report cursor",
			})
		case "":
			report := testReport("approval", protocol.FaceReportSubjectApproval, protocol.FaceReportKindApprovalActionRequired, protocol.FaceReportOutcomeExpired)
			report.NeedsAction = true
			report.Evidence = []protocol.FaceReportEvidenceRef{{Kind: protocol.FaceReportEvidenceChat, ID: "evidence-id"}}
			conn.page(req, true, report)
		case "approval":
			conn.push(protocol.TypeFaceError, protocol.FaceError{
				RequestID: req.RequestID, ConversationID: req.ConversationID,
				Code: protocol.FaceErrorForbidden, Message: "report subject scope is required",
			})
		default:
			t.Fatalf("unexpected report anchor %q", req.After)
		}
		return nil
	})
	f := testFollower(t, path, fixtureDial(func(context.Context) (client.Connection, error) { return conn, nil }), &output, &logs)
	f.saved.PrincipalID, f.saved.ReportID = "principal", "expired-anchor"
	if err := saveCheckpoint(path, f.saved); err != nil {
		t.Fatal(err)
	}
	var commandErr *commandError
	if err := f.run(ctx); !errors.As(err, &commandErr) || commandErr.code != protocol.FaceErrorForbidden {
		t.Fatalf("expected terminal authorization error, got %v", err)
	}
	if got := reportIDs(t, output.String()); !slices.Equal(got, []string{"approval"}) ||
		!strings.Contains(output.String(), "\"needs_action\":true") || strings.Count(logs.String(), "gap") != 1 {
		t.Fatalf("reports %q, logs %q", &output, &logs)
	}
}

func TestFollowRejectsCheckpointIdentityChanges(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "cursor.json")
	saved, err := loadCheckpoint(path, testServer, "conversation")
	if err != nil {
		t.Fatal(err)
	}
	saved.PrincipalID, saved.ReportID = "principal", "previous-report"
	if err := saveCheckpoint(path, saved); err != nil {
		t.Fatal(err)
	}
	for _, binding := range []struct{ server, conversation string }{
		{"https://other", "conversation"}, {testServer, "another-conversation"},
	} {
		if _, err := loadCheckpoint(path, binding.server, binding.conversation); err == nil {
			t.Fatal("accepted unrelated checkpoint binding")
		}
	}
	conn := newFixtureConnection(t)
	conn.negotiate("recreated-principal", []protocol.FaceFeature{protocol.FaceFeatureReports}, func(protocol.FaceReportList) error {
		t.Fatal("queried reports using a checkpoint belonging to another principal")
		return nil
	})
	if err := Run(ctx, fixtureDial(func(context.Context) (client.Connection, error) { return conn, nil }),
		testServer, "conversation", path, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "another Face principal") {
		t.Fatalf("expected terminal principal mismatch, got %v", err)
	}
	if err := Run(ctx, fixtureDial(func(context.Context) (client.Connection, error) {
		return nil, &facehttp.StatusError{StatusCode: http.StatusUnauthorized}
	}), testServer, "conversation", path, io.Discard, io.Discard); err == nil {
		t.Fatal("retrying authentication after credential revocation")
	}
}

func TestFollowNegotiatedRuleAndDelegationWithSlowOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "cursor.json")
	rule := testReport("rule-report", protocol.FaceReportSubjectRuleTrigger, protocol.FaceReportKindRuleMatch, protocol.FaceReportOutcomeFailed)
	rule.Evidence = []protocol.FaceReportEvidenceRef{{Kind: protocol.FaceReportEvidenceTaskStatus, ID: "source-task"}}
	delegation := testReport("delegation-report", protocol.FaceReportSubjectDelegation, protocol.FaceReportKindDelegationTerminal, protocol.FaceReportOutcomeSucceeded)
	conn := newFixtureConnection(t)
	conn.negotiate("principal", []protocol.FaceFeature{
		protocol.FaceFeatureReports, protocol.FaceFeatureDelegations, protocol.FaceFeatureRuleReports, protocol.FaceFeatureRuleAnalysis,
	}, func(req protocol.FaceReportList) error {
		switch req.After {
		case "":
			conn.page(req, false, rule, delegation)
			return nil
		case "delegation-report":
			cancel()
			return io.ErrClosedPipe
		default:
			t.Fatalf("unexpected report anchor %q", req.After)
			return nil
		}
	})
	var output bytes.Buffer
	sink := fixtureWriter(func(raw []byte) (int, error) {
		if output.Len() == 0 {
			for seq := range 256 {
				conn.hint(int64(seq+1), rule)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("checkpoint advanced before the output was written: %v", err)
			}
		}
		return output.Write(raw)
	})
	f := testFollower(t, path, fixtureDial(func(context.Context) (client.Connection, error) { return conn, nil }), sink, io.Discard)
	f.poll = time.Hour
	if err := f.run(ctx); err != nil {
		t.Fatal(err)
	}
	if got := reportIDs(t, output.String()); !slices.Equal(got, []string{"rule-report", "delegation-report"}) ||
		strings.Contains(output.String(), "source-task") {
		t.Fatalf("reports %q", &output)
	}
	saved, err := loadCheckpoint(path, testServer, "conversation")
	if err != nil || saved.ReportID != "delegation-report" {
		t.Fatalf("checkpoint %+v: %v", saved, err)
	}
}

type fixtureWriter func([]byte) (int, error)

func (w fixtureWriter) Write(raw []byte) (int, error) { return w(raw) }

func TestEmitPreservesCheckpointOnOutputAndSaveFailures(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cursor")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "checkpoint.json")
	var output bytes.Buffer
	f := testFollower(t, path, nil, &output, io.Discard)
	f.saved.PrincipalID = "principal"
	if err := f.emit(taskReport("previous")); err != nil {
		t.Fatal(err)
	}
	f.output = fixtureWriter(func(raw []byte) (int, error) { return len(raw) - 1, nil })
	if err := f.emit(taskReport("next")); !errors.Is(err, io.ErrShortWrite) || f.saved.ReportID != "previous" {
		t.Fatalf("short write advanced checkpoint to %q (%v)", f.saved.ReportID, err)
	}
	removed := dir + "-temporary"
	f.output = fixtureWriter(func(raw []byte) (int, error) {
		if err := os.Rename(dir, removed); err != nil {
			t.Fatal(err)
		}
		return output.Write(raw)
	})
	if err := f.emit(taskReport("next")); err == nil || f.saved.ReportID != "previous" {
		t.Fatalf("save failure advanced checkpoint to %q (%v)", f.saved.ReportID, err)
	}
	if err := os.Rename(removed, dir); err != nil {
		t.Fatal(err)
	}
	resumed := testFollower(t, path, nil, &output, io.Discard)
	if resumed.saved.ReportID != "previous" {
		t.Fatalf("saved checkpoint advanced to %q", resumed.saved.ReportID)
	}
	if err := resumed.emit(taskReport("next")); err != nil {
		t.Fatal(err)
	}
	if got := reportIDs(t, output.String()); !slices.Equal(got, []string{"previous", "next", "next"}) {
		t.Fatalf("reports %v", got)
	}
}
