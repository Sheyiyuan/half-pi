// Package reportfollow 通过正式 Face 连接跟随会话的持久报告。
package reportfollow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/wss"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-face/internal/client"
)

const (
	pollInterval = 5 * time.Second
	minBackoff   = 250 * time.Millisecond
	maxBackoff   = 10 * time.Second
	pageLimit    = protocol.DefaultFaceReportListLimit
)

type follower struct {
	connector client.Connector
	path      string
	saved     checkpoint
	output    io.Writer
	logs      io.Writer
	poll      time.Duration
	backoff   time.Duration
}

// Run 订阅指定会话并将已授权的报告摘要写为 JSONL。
func Run(ctx context.Context, connector client.Connector, serverURL, conversationID, cursorPath string, output, logs io.Writer) error {
	if conversationID == "" || cursorPath == "" {
		return fmt.Errorf("report-follow mode requires --conversation and --cursor-file")
	}
	saved, err := loadCheckpoint(cursorPath, serverURL, conversationID)
	if err != nil {
		return err
	}
	query, err := protocol.NewEnvelope("", protocol.TypeFaceReportList, protocol.FaceReportList{
		RequestID: "report-follow", ConversationID: conversationID, After: saved.ReportID,
	})
	if err != nil {
		return err
	}
	if err := protocol.ValidateFacePayload(query.Type, query.Payload); err != nil {
		return fmt.Errorf("invalid report conversation or checkpoint: %w", err)
	}
	f := &follower{
		connector: connector, path: cursorPath, saved: saved, output: output, logs: logs,
		poll: pollInterval, backoff: minBackoff,
	}
	return f.run(ctx)
}

func (f *follower) run(ctx context.Context) error {
	for ctx.Err() == nil {
		conn, err := f.connector.Connect(ctx)
		if err != nil {
			var handshake *wss.HandshakeError
			if errors.As(err, &handshake) && handshake.Permanent() {
				return err
			}
		} else {
			err = f.follow(ctx, conn)
			var reconnect reconnectError
			if ctx.Err() == nil && !errors.As(err, &reconnect) {
				return err
			}
		}
		timer := time.NewTimer(f.backoff)
		select {
		case <-timer.C:
			f.backoff = min(f.backoff*2, maxBackoff)
		case <-ctx.Done():
			timer.Stop()
		}
	}
	return nil
}

func (f *follower) follow(ctx context.Context, conn client.Connection) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer func() {
		if stopClose() {
			_ = conn.Close()
		}
	}()
	s := newSession(ctx, conn, f.saved.ConversationID)
	capabilities, err := f.subscribe(ctx, s)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(f.poll)
	defer ticker.Stop()
	for {
		more, err := f.pullPage(ctx, s, capabilities.Features)
		if err != nil {
			return err
		}
		f.backoff = minBackoff
		if more && ctx.Err() == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case reply, ok := <-s.replies:
			if !ok {
				return s.readErr
			}
			if reply.Type == protocol.TypeFaceError {
				fail, _ := protocol.DecodePayload[protocol.FaceError](&reply)
				return fmt.Errorf("report follow connection refused (%s)", fail.Code)
			}
			return fmt.Errorf("unsolicited response on report connection")
		case <-s.hints:
		case <-ticker.C:
		}
	}
}

func (f *follower) subscribe(ctx context.Context, s *session) (protocol.FaceCapabilitiesResult, error) {
	meta := s.nextMeta("")
	raw, err := s.command(ctx, protocol.TypeFaceCapabilitiesGet, protocol.FaceOperationCapabilitiesGet, meta, protocol.FaceCapabilitiesGet{
		RequestID: meta.RequestID,
		AcceptFeatures: []string{
			string(protocol.FaceFeatureReports), string(protocol.FaceFeatureDelegations),
			string(protocol.FaceFeatureRuleReports), string(protocol.FaceFeatureRuleAnalysis),
		},
	})
	if err != nil {
		return protocol.FaceCapabilitiesResult{}, err
	}
	capabilities, _ := protocol.StrictDecode[protocol.FaceCapabilitiesResult](raw)
	identity := capabilities.Identity
	if f.saved.PrincipalID != "" && identity.ID != f.saved.PrincipalID {
		return protocol.FaceCapabilitiesResult{}, fmt.Errorf("report checkpoint belongs to another Face principal")
	}
	f.saved.PrincipalID = identity.ID
	if !slices.Contains(capabilities.Features, protocol.FaceFeatureReports) {
		return protocol.FaceCapabilitiesResult{}, fmt.Errorf("Mind does not support reports.v1")
	}
	if !slices.Contains(identity.Scopes, protocol.FaceScopeSessionsRead) ||
		(!slices.Contains(identity.Scopes, protocol.FaceScopeTasksRead) && !slices.Contains(identity.Scopes, protocol.FaceScopeApprove)) {
		return protocol.FaceCapabilitiesResult{}, fmt.Errorf("Face principal lacks the required report read scopes")
	}
	meta = s.nextMeta("")
	_, err = s.command(ctx, protocol.TypeFaceSubscribe, protocol.FaceOperationSubscribe, meta, protocol.FaceSubscribe{
		RequestID: meta.RequestID, ConversationIDs: []string{f.saved.ConversationID},
		EventTypes: []protocol.FaceEventType{protocol.FaceEventReportChanged}, DetailMode: protocol.FaceDetailModeSummary,
	})
	return capabilities, err
}

func (f *follower) pullPage(ctx context.Context, s *session, features []protocol.FaceFeature) (bool, error) {
	meta := s.nextMeta(f.saved.ConversationID)
	after := f.saved.ReportID
	raw, err := s.command(ctx, protocol.TypeFaceReportList, protocol.FaceOperationReportList, meta, protocol.FaceReportList{
		RequestID: meta.RequestID, ConversationID: meta.ConversationID, After: after, Limit: pageLimit,
	})
	var failure *commandError
	if after != "" && errors.As(err, &failure) && failure.accepted && failure.code == protocol.FaceErrorInvalidRequest {
		if _, err := fmt.Fprintln(f.logs, "report follow gap. Reading the latest page after checkpoint invalidation."); err != nil {
			return false, fmt.Errorf("write report gap notification: %w", err)
		}
		f.saved.ReportID = ""
		return true, nil
	}
	if err != nil {
		return false, err
	}
	page, _ := protocol.StrictDecode[protocol.FaceReportListResult](raw)
	if len(page.Reports) > pageLimit || after != "" && page.OlderCursor != "" {
		return false, fmt.Errorf("invalid report page for the requested direction or limit")
	}
	for _, report := range page.Reports {
		if report.ReportID == after {
			return false, fmt.Errorf("report page repeated its checkpoint")
		}
		if report.SubjectKind == protocol.FaceReportSubjectDelegation && !slices.Contains(features, protocol.FaceFeatureDelegations) ||
			report.SubjectKind == protocol.FaceReportSubjectRuleTrigger && !slices.Contains(features, protocol.FaceFeatureRuleReports) {
			return false, fmt.Errorf("report page includes a subject without a negotiated feature")
		}
	}
	for _, report := range page.Reports {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := f.emit(report); err != nil {
			return false, err
		}
	}
	return after != "" && page.HasMore, nil
}

type summary struct {
	ReportID       string                         `json:"report_id"`
	ConversationID string                         `json:"conversation_id"`
	SubjectID      string                         `json:"subject_id"`
	SubjectKind    protocol.FaceReportSubjectKind `json:"subject_kind"`
	ReportKind     protocol.FaceReportKind        `json:"report_kind"`
	Outcome        protocol.FaceReportOutcome     `json:"outcome"`
	NeedsAction    bool                           `json:"needs_action"`
	CreatedAt      time.Time                      `json:"created_at"`
	FinishedAt     time.Time                      `json:"finished_at"`
}

func (f *follower) emit(report protocol.FaceReport) error {
	record := summary{
		ReportID: report.ReportID, ConversationID: f.saved.ConversationID, SubjectID: report.SubjectID,
		SubjectKind: report.SubjectKind, ReportKind: report.ReportKind, Outcome: report.Outcome,
		NeedsAction: report.NeedsAction, CreatedAt: report.CreatedAt, FinishedAt: report.FinishedAt,
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode report summary: %w", err)
	}
	raw = append(raw, '\n')
	n, err := f.output.Write(raw)
	if err != nil {
		return fmt.Errorf("write report summary: %w", err)
	}
	if n != len(raw) {
		return fmt.Errorf("write report summary: %w", io.ErrShortWrite)
	}
	next := f.saved
	next.ReportID = report.ReportID
	if err := saveCheckpoint(f.path, next); err != nil {
		return err
	}
	f.saved = next
	return nil
}
