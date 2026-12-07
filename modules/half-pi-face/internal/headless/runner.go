// Package headless 实现 stdin/stdout JSONL Agent Face。
package headless

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-face/internal/client"
)

const maxInputLineBytes = 10 << 20

type inputLine struct {
	data []byte
	err  error
}

type incoming struct {
	env protocol.Envelope
	err error
}

type detailQuery struct {
	conversation        string
	operation           protocol.FaceOperation
	output              protocol.FaceToolOutputRead
	outputList          protocol.FaceToolOutputList
	delegation          string
	delegations         protocol.FaceDelegationList
	ruleAnalysis        protocol.FaceRuleAnalysisSet
	workID              string
	workTasks           [2]string
	workList            protocol.FaceWorkList
	expectedWorkVersion int64
	accepted            bool
	accept              []string
}

type negotiatedDetails struct {
	delegations             bool
	reports                 bool
	ruleReports             bool
	ruleAnalysis            bool
	work                    bool
	workControl             bool
	workCancel              bool
	delegationApprovals     bool
	delegationApprovalState bool
}

type workResultFields struct {
	ID            json.RawMessage `json:"work_id"`
	Items         json.RawMessage `json:"works"`
	State         json.RawMessage `json:"control_state"`
	Allowed       json.RawMessage `json:"control_allowed"`
	CancelAllowed json.RawMessage `json:"cancel_allowed"`
}

// Run 将 JSONL command 转发到 Mind，并把正式入站 envelope 输出为 JSONL。
func Run(ctx context.Context, conn client.Connection, input io.Reader, output io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if conn == nil || input == nil || output == nil {
		return fmt.Errorf("Headless Face streams and connection are required")
	}
	defer conn.Close()
	encoder := json.NewEncoder(output)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(conn.RegisteredEnvelope()); err != nil {
		return fmt.Errorf("write registered message: %w", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	lines := scanLines(runCtx, input)
	messages := readMessages(runCtx, conn)
	detailRequests := make(map[string]detailQuery)
	var negotiated negotiatedDetails
	lineNumber := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case line, ok := <-lines:
			if !ok {
				return nil
			}
			lineNumber++
			if line.err != nil {
				return fmt.Errorf("read command line %d: %w", lineNumber, line.err)
			}
			if len(bytes.TrimSpace(line.data)) == 0 {
				continue
			}
			env, err := decodeCommand(line.data)
			if err != nil {
				return fmt.Errorf("command line %d: %w", lineNumber, err)
			}
			if requestID, detail, tracked := pendingDetailQuery(env); tracked {
				if _, pending := detailRequests[requestID]; pending || len(detailRequests) >= 256 {
					return fmt.Errorf("command line %d: detail request is duplicate or exceeds the in-flight limit", lineNumber)
				}
				detailRequests[requestID] = detail
			}
			if err := conn.Send(env); err != nil {
				return fmt.Errorf("send command line %d: %w", lineNumber, err)
			}
		case message := <-messages:
			if message.err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("read Mind message: %w", message.err)
			}
			if !protocol.IsFaceServerMessageType(message.env.Type) {
				return fmt.Errorf("Mind sent invalid Face message type %q", message.env.Type)
			}
			if err := protocol.ValidateFacePayload(message.env.Type, message.env.Payload); err != nil {
				return fmt.Errorf("Mind sent invalid Face payload: %w", err)
			}
			if err := validateDetailResponse(message.env, detailRequests, &negotiated); err != nil {
				return err
			}
			if err := encoder.Encode(message.env); err != nil {
				return fmt.Errorf("write Mind message: %w", err)
			}
		}
	}
}

func pendingDetailQuery(env protocol.Envelope) (string, detailQuery, bool) {
	switch env.Type {
	case protocol.TypeFaceCapabilitiesGet:
		query, _ := protocol.DecodePayload[protocol.FaceCapabilitiesGet](&env)
		return query.RequestID, detailQuery{operation: protocol.FaceOperationCapabilitiesGet, accept: query.AcceptFeatures}, true
	case protocol.TypeFaceReportList:
		query, _ := protocol.DecodePayload[protocol.FaceReportList](&env)
		return query.RequestID, detailQuery{conversation: query.ConversationID, operation: protocol.FaceOperationReportList}, true
	case protocol.TypeFaceDelegationList:
		query, _ := protocol.DecodePayload[protocol.FaceDelegationList](&env)
		return query.RequestID, detailQuery{conversation: query.ConversationID, operation: protocol.FaceOperationDelegationList, delegations: query}, true
	case protocol.TypeFaceDelegationGet:
		query, _ := protocol.DecodePayload[protocol.FaceDelegationGet](&env)
		return query.RequestID, detailQuery{conversation: query.ConversationID, operation: protocol.FaceOperationDelegationGet, delegation: query.DelegationID}, true
	case protocol.TypeFaceDelegationCancel:
		query, _ := protocol.DecodePayload[protocol.FaceDelegationCancel](&env)
		return query.RequestID, detailQuery{conversation: query.ConversationID, operation: protocol.FaceOperationDelegationCancel, delegation: query.DelegationID}, true
	case protocol.TypeFaceRuleAnalysisSet:
		query, _ := protocol.DecodePayload[protocol.FaceRuleAnalysisSet](&env)
		return query.RequestID, detailQuery{conversation: query.ConversationID, operation: protocol.FaceOperationRuleAnalysisSet, ruleAnalysis: query}, true
	case protocol.TypeFaceWorkCreate:
		query, _ := protocol.DecodePayload[protocol.FaceWorkCreate](&env)
		return query.RequestID, detailQuery{conversation: query.ConversationID, operation: protocol.FaceOperationWorkCreate,
			workTasks: [2]string{query.FailedTaskID, query.BaselineTaskID}}, true
	case protocol.TypeFaceWorkGet:
		query, _ := protocol.DecodePayload[protocol.FaceWorkGet](&env)
		return query.RequestID, detailQuery{conversation: query.ConversationID, operation: protocol.FaceOperationWorkGet, workID: query.WorkID}, true
	case protocol.TypeFaceWorkTakeover, protocol.TypeFaceWorkResume, protocol.TypeFaceWorkCancel:
		query, _ := protocol.DecodePayload[protocol.FaceWorkControl](&env)
		operation := protocol.FaceOperationWorkTakeover
		switch env.Type {
		case protocol.TypeFaceWorkResume:
			operation = protocol.FaceOperationWorkResume
		case protocol.TypeFaceWorkCancel:
			operation = protocol.FaceOperationWorkCancel
		}
		return query.RequestID, detailQuery{conversation: query.ConversationID, operation: operation, workID: query.WorkID,
			expectedWorkVersion: query.ExpectedVersion}, true
	case protocol.TypeFaceWorkList:
		query, _ := protocol.DecodePayload[protocol.FaceWorkList](&env)
		return query.RequestID, detailQuery{conversation: query.ConversationID, operation: protocol.FaceOperationWorkList, workList: query}, true
	case protocol.TypeFaceToolOutputRead:
		query, _ := protocol.DecodePayload[protocol.FaceToolOutputRead](&env)
		return query.RequestID, detailQuery{
			conversation: query.ConversationID, operation: protocol.FaceOperationToolOutputRead, output: query,
		}, true
	case protocol.TypeFaceToolOutputList:
		query, _ := protocol.DecodePayload[protocol.FaceToolOutputList](&env)
		return query.RequestID, detailQuery{
			conversation: query.ConversationID, operation: protocol.FaceOperationToolOutputList, outputList: query,
		}, true
	default:
		return "", detailQuery{}, false
	}
}

func validateDetailResponse(env protocol.Envelope, pending map[string]detailQuery, negotiated *negotiatedDetails) error {
	switch env.Type {
	case protocol.TypeFaceAccepted:
		accepted, _ := protocol.DecodePayload[protocol.FaceAccepted](&env)
		detail, expected := pending[accepted.RequestID]
		control := workControlOperation(accepted.Operation)
		if (expected || delegationOperation(accepted.Operation) || accepted.Operation == protocol.FaceOperationReportList ||
			accepted.Operation == protocol.FaceOperationRuleAnalysisSet ||
			accepted.Operation == protocol.FaceOperationWorkCreate || accepted.Operation == protocol.FaceOperationWorkGet || control ||
			accepted.Operation == protocol.FaceOperationToolOutputRead || accepted.Operation == protocol.FaceOperationToolOutputList) &&
			(!expected || accepted.Operation != detail.operation || detail.conversation != accepted.ConversationID) {
			return fmt.Errorf("Mind sent an uncorrelated detail acceptance")
		}
		if control {
			if !negotiated.workControl || accepted.Operation == protocol.FaceOperationWorkCancel && !negotiated.workCancel || detail.accepted {
				return fmt.Errorf("Mind sent an unnegotiated or repeated work control acceptance")
			}
			detail.accepted = true
			pending[accepted.RequestID] = detail
		}
	case protocol.TypeFaceResult:
		result, _ := protocol.DecodePayload[protocol.FaceResult](&env)
		detail, expected := pending[result.RequestID]
		if !expected {
			var fields workResultFields
			if len(result.Data) != 0 && json.Unmarshal(result.Data, &fields) == nil && (fields.ID != nil || fields.Items != nil) {
				return fmt.Errorf("Mind sent an uncorrelated work result")
			}
			return nil
		}
		if result.ConversationID != detail.conversation {
			return fmt.Errorf("Mind sent an uncorrelated detail result")
		}
		if workControlOperation(detail.operation) && !detail.accepted {
			return fmt.Errorf("Mind sent a work control result before acceptance")
		}
		if result.Status == protocol.FaceResultSucceeded {
			if err := validateDetailResult(result.Data, detail); err != nil {
				return err
			}
			if err := negotiated.validateResult(result.Data, detail); err != nil {
				return err
			}
		} else if len(result.Data) != 0 && (workControlOperation(detail.operation) ||
			detail.operation == protocol.FaceOperationWorkCreate || detail.operation == protocol.FaceOperationWorkGet) {
			return fmt.Errorf("Mind sent work data with a failed result")
		}
		delete(pending, result.RequestID)
	case protocol.TypeFaceError:
		failure, _ := protocol.DecodePayload[protocol.FaceError](&env)
		if detail, expected := pending[failure.RequestID]; expected {
			if detail.conversation != failure.ConversationID {
				return fmt.Errorf("Mind sent an uncorrelated detail error")
			}
			delete(pending, failure.RequestID)
		}
	case protocol.TypeFaceSnapshot:
		if !negotiated.delegationApprovals {
			snapshot, _ := protocol.DecodePayload[protocol.FaceSnapshot](&env)
			for _, item := range snapshot.Snapshot.PendingApprovals {
				if item.Delegation != nil {
					return fmt.Errorf("Mind sent an unnegotiated delegation approval in a snapshot")
				}
			}
		}
	case protocol.TypeFaceEvent:
		event, _ := protocol.DecodePayload[protocol.FaceEvent](&env)
		switch event.Type {
		case protocol.FaceEventDelegationChanged:
			if !negotiated.delegations {
				return fmt.Errorf("Mind sent an unnegotiated delegation event")
			}
		case protocol.FaceEventReportChanged:
			data, _ := protocol.StrictDecode[protocol.FaceReportChangedEventData](event.Data)
			if data.SubjectKind == protocol.FaceReportSubjectDelegation && (!negotiated.reports || !negotiated.delegations) {
				return fmt.Errorf("Mind sent an unnegotiated delegation report event")
			}
			if data.SubjectKind == protocol.FaceReportSubjectRuleTrigger && !negotiated.ruleReports {
				return fmt.Errorf("Mind sent an unnegotiated rule report event")
			}
			if data.SubjectKind == protocol.FaceReportSubjectWork && !negotiated.work {
				return fmt.Errorf("Mind sent an unnegotiated work report event")
			}
		case protocol.FaceEventApprovalRequested:
			data, _ := protocol.StrictDecode[protocol.ApprovalRequestedEventData](event.Data)
			if data.Delegation != nil && !negotiated.delegationApprovals {
				return fmt.Errorf("Mind sent an unnegotiated delegation approval event")
			}
		case protocol.FaceEventApprovalResolved:
			data, _ := protocol.StrictDecode[protocol.ApprovalResolvedEventData](event.Data)
			if data.Delegation != nil && !negotiated.delegationApprovals {
				return fmt.Errorf("Mind sent an unnegotiated delegation approval event")
			}
		}
	}
	return nil
}

func validateDetailResult(data json.RawMessage, detail detailQuery) error {
	if err := protocol.ValidateFaceResultData(detail.operation, data); err != nil {
		if detail.operation == protocol.FaceOperationReportList {
			return fmt.Errorf("Mind sent invalid report result data: %w", err)
		}
		return fmt.Errorf("Mind sent invalid %s result data: %w", detail.operation, err)
	}
	switch detail.operation {
	case protocol.FaceOperationDelegationList:
		page, _ := protocol.StrictDecode[protocol.FaceDelegationListResult](data)
		limit := detail.delegations.Limit
		if limit == 0 {
			limit = protocol.DefaultFaceDelegationListLimit
		}
		if len(page.Delegations) > limit || page.NextCursor != "" && page.NextCursor == detail.delegations.Cursor {
			return fmt.Errorf("Mind sent an uncorrelated delegation page")
		}
		for _, delegation := range page.Delegations {
			if detail.delegations.ParentChatID != "" && delegation.ParentChatID != detail.delegations.ParentChatID {
				return fmt.Errorf("Mind sent a delegation for an unrelated parent Chat")
			}
		}
	case protocol.FaceOperationDelegationGet, protocol.FaceOperationDelegationCancel:
		delegation, _ := protocol.StrictDecode[protocol.FaceDelegation](data)
		if delegation.DelegationID != detail.delegation {
			return fmt.Errorf("Mind sent an uncorrelated delegation result")
		}
	case protocol.FaceOperationRuleAnalysisSet:
		grant, _ := protocol.StrictDecode[protocol.FaceRuleAnalysisSetResult](data)
		request := detail.ruleAnalysis
		if grant.RuleID != request.RuleID || grant.Revision != request.ExpectedRevision+1 || grant.Enabled != request.Enabled ||
			grant.AllowResult != request.AllowResult || grant.Enabled && (request.ExpiresAt == nil || grant.ExpiresAt.UnixMilli() != request.ExpiresAt.UnixMilli()) {
			return fmt.Errorf("Mind sent an uncorrelated rule analysis grant")
		}
	case protocol.FaceOperationWorkCreate:
		item, _ := protocol.StrictDecode[protocol.FaceWork](data)
		if item.Steps[0].TaskID != detail.workTasks[0] || item.Steps[1].TaskID != detail.workTasks[1] {
			return fmt.Errorf("Mind returned a work result for different tasks")
		}
	case protocol.FaceOperationWorkGet, protocol.FaceOperationWorkTakeover, protocol.FaceOperationWorkResume, protocol.FaceOperationWorkCancel:
		item, _ := protocol.StrictDecode[protocol.FaceWork](data)
		if item.WorkID != detail.workID || item.Version < detail.expectedWorkVersion {
			return fmt.Errorf("Mind sent an uncorrelated work result")
		}
	case protocol.FaceOperationWorkList:
		page, _ := protocol.StrictDecode[protocol.FaceWorkListResult](data)
		limit := detail.workList.Limit
		if limit == 0 {
			limit = protocol.DefaultFaceWorkListLimit
		}
		if len(page.Works) > limit || slices.ContainsFunc(page.Works, func(item protocol.FaceWork) bool {
			return item.WorkID == detail.workList.Before
		}) {
			return fmt.Errorf("Mind sent an uncorrelated work page")
		}
	}
	if detail.operation == protocol.FaceOperationToolOutputRead {
		var page protocol.ToolOutputPage
		if err := json.Unmarshal(data, &page); err != nil {
			return fmt.Errorf("decode tool output page: %w", err)
		}
		limit := detail.output.Limit
		if limit == 0 {
			limit = 4096
		}
		if page.OutputID != detail.output.OutputID ||
			page.Status == protocol.ToolOutputAvailable && (page.Offset != detail.output.Offset || len(page.Details) > limit) {
			return fmt.Errorf("Mind sent an uncorrelated tool output page")
		}
	}
	if detail.operation == protocol.FaceOperationToolOutputList {
		var page protocol.FaceToolOutputListResult
		if err := json.Unmarshal(data, &page); err != nil {
			return fmt.Errorf("decode tool output list: %w", err)
		}
		limit := detail.outputList.Limit
		if limit == 0 {
			limit = 32
		}
		if len(page.Outputs) > limit || (len(page.Outputs) > 0 && detail.outputList.BeforeSeq != 0 &&
			page.Outputs[0].MessageSeq >= detail.outputList.BeforeSeq) {
			return fmt.Errorf("Mind sent an uncorrelated tool output list")
		}
	}
	return nil
}

func delegationOperation(operation protocol.FaceOperation) bool {
	switch operation {
	case protocol.FaceOperationDelegationList, protocol.FaceOperationDelegationGet, protocol.FaceOperationDelegationCancel:
		return true
	default:
		return false
	}
}

func workControlOperation(operation protocol.FaceOperation) bool {
	switch operation {
	case protocol.FaceOperationWorkTakeover, protocol.FaceOperationWorkResume, protocol.FaceOperationWorkCancel, protocol.FaceOperationWorkList:
		return true
	default:
		return false
	}
}

func (n *negotiatedDetails) validateResult(data json.RawMessage, detail detailQuery) error {
	switch detail.operation {
	case protocol.FaceOperationCapabilitiesGet:
		caps, _ := protocol.StrictDecode[protocol.FaceCapabilitiesResult](data)
		n.delegations = (n.delegations || slices.Contains(detail.accept, string(protocol.FaceFeatureDelegations))) && slices.Contains(caps.Features, protocol.FaceFeatureDelegations)
		n.reports = (n.reports || slices.Contains(detail.accept, string(protocol.FaceFeatureReports))) && slices.Contains(caps.Features, protocol.FaceFeatureReports)
		n.ruleReports = n.reports && (n.ruleReports || slices.Contains(detail.accept, string(protocol.FaceFeatureRuleReports))) && slices.Contains(caps.Features, protocol.FaceFeatureRuleReports)
		n.ruleAnalysis = n.ruleReports && n.delegations && (n.ruleAnalysis || slices.Contains(detail.accept, string(protocol.FaceFeatureRuleAnalysis))) && slices.Contains(caps.Features, protocol.FaceFeatureRuleAnalysis)
		n.work = n.reports && (n.work || slices.Contains(detail.accept, string(protocol.FaceFeatureWork))) && slices.Contains(caps.Features, protocol.FaceFeatureWork)
		n.workControl = n.work && (n.workControl || slices.Contains(detail.accept, string(protocol.FaceFeatureWorkControl))) && slices.Contains(caps.Features, protocol.FaceFeatureWorkControl)
		n.workCancel = n.workControl && (n.workCancel || slices.Contains(detail.accept, string(protocol.FaceFeatureWorkCancel))) && slices.Contains(caps.Features, protocol.FaceFeatureWorkCancel)
		n.delegationApprovals = n.delegations && (n.delegationApprovals || slices.Contains(detail.accept, string(protocol.FaceFeatureDelegationApprovals))) && slices.Contains(caps.Features, protocol.FaceFeatureDelegationApprovals)
		n.delegationApprovalState = n.delegationApprovals && (n.delegationApprovalState || slices.Contains(detail.accept, string(protocol.FaceFeatureDelegationApprovalState))) && slices.Contains(caps.Features, protocol.FaceFeatureDelegationApprovalState)
	case protocol.FaceOperationReportList:
		page, _ := protocol.StrictDecode[protocol.FaceReportListResult](data)
		for _, report := range page.Reports {
			if report.SubjectKind == protocol.FaceReportSubjectDelegation && (!n.reports || !n.delegations) {
				return fmt.Errorf("Mind sent an unnegotiated delegation report")
			}
			if report.SubjectKind == protocol.FaceReportSubjectRuleTrigger && !n.ruleReports {
				return fmt.Errorf("Mind sent an unnegotiated rule report")
			}
			if report.SubjectKind == protocol.FaceReportSubjectWork && !n.work {
				return fmt.Errorf("Mind sent an unnegotiated work report")
			}
			if report.SubjectKind == protocol.FaceReportSubjectWork && report.Outcome == protocol.FaceReportOutcomeCancelled && !n.workCancel {
				return fmt.Errorf("Mind sent an unnegotiated work cancellation report")
			}
		}
	case protocol.FaceOperationDelegationList:
		if !n.delegations {
			return fmt.Errorf("Mind sent an unnegotiated delegation result")
		}
		page, _ := protocol.StrictDecode[protocol.FaceDelegationListResult](data)
		for _, item := range page.Delegations {
			if err := n.validateDelegationFeatures(item); err != nil {
				return err
			}
		}
	case protocol.FaceOperationDelegationGet, protocol.FaceOperationDelegationCancel:
		if !n.delegations {
			return fmt.Errorf("Mind sent an unnegotiated delegation result")
		}
		item, _ := protocol.StrictDecode[protocol.FaceDelegation](data)
		return n.validateDelegationFeatures(item)
	case protocol.FaceOperationRuleAnalysisSet:
		if !n.ruleAnalysis {
			return fmt.Errorf("Mind sent an unnegotiated rule analysis result")
		}
	case protocol.FaceOperationWorkCreate, protocol.FaceOperationWorkGet, protocol.FaceOperationWorkTakeover,
		protocol.FaceOperationWorkResume, protocol.FaceOperationWorkCancel:
		if !n.work || workControlOperation(detail.operation) && !n.workControl || detail.operation == protocol.FaceOperationWorkCancel && !n.workCancel {
			return fmt.Errorf("Mind sent an unnegotiated work result")
		}
		if !n.workCancel {
			var fields workResultFields
			if err := json.Unmarshal(data, &fields); err != nil {
				return fmt.Errorf("decode work control fields: %w", err)
			}
			if !n.workControl && (fields.State != nil || fields.Allowed != nil) {
				return fmt.Errorf("Mind sent unnegotiated work control fields")
			}
			item, _ := protocol.StrictDecode[protocol.FaceWork](data)
			if fields.CancelAllowed != nil || item.UsesCancellation() {
				return fmt.Errorf("Mind sent unnegotiated work cancellation fields")
			}
		}
	case protocol.FaceOperationWorkList:
		if !n.workControl {
			return fmt.Errorf("Mind sent an unnegotiated work control result")
		}
		if !n.workCancel {
			page, _ := protocol.StrictDecode[protocol.FaceWorkListResult](data)
			if slices.ContainsFunc(page.Works, protocol.FaceWork.UsesCancellation) {
				return fmt.Errorf("Mind sent an unnegotiated work cancellation projection")
			}
		}
	}
	return nil
}

func (n *negotiatedDetails) validateDelegationFeatures(item protocol.FaceDelegation) error {
	if item.Origin == protocol.FaceDelegationOriginRuleTrigger && !n.ruleAnalysis {
		return fmt.Errorf("Mind sent an unnegotiated rule delegation")
	}
	if !n.delegationApprovals && (item.Status == protocol.FaceDelegationAwaitingApproval || item.ApprovalID != "") {
		return fmt.Errorf("Mind sent an unnegotiated delegation approval result")
	}
	if item.ApprovalGranted && !n.delegationApprovalState {
		return fmt.Errorf("Mind sent an unnegotiated delegation approval grant state")
	}
	return nil
}

func decodeCommand(line []byte) (protocol.Envelope, error) {
	env, err := protocol.StrictDecode[protocol.Envelope](line)
	if err != nil {
		return protocol.Envelope{}, fmt.Errorf("decode Face command: %w", err)
	}
	if env.SessionID != "" || env.From != "" || env.To != "" || env.Seq != 0 {
		return protocol.Envelope{}, fmt.Errorf("connection fields are assigned by the Face client")
	}
	if !protocol.IsFaceCommandType(env.Type) {
		return protocol.Envelope{}, fmt.Errorf("invalid Face command type %q", env.Type)
	}
	if err := protocol.ValidateFacePayload(env.Type, env.Payload); err != nil {
		return protocol.Envelope{}, err
	}
	return env, nil
}

func scanLines(ctx context.Context, input io.Reader) <-chan inputLine {
	result := make(chan inputLine, 1)
	go func() {
		defer close(result)
		scanner := bufio.NewScanner(input)
		scanner.Buffer(make([]byte, 64*1024), maxInputLineBytes)
		for scanner.Scan() {
			line := append([]byte(nil), scanner.Bytes()...)
			select {
			case result <- inputLine{data: line}:
			case <-ctx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil {
			select {
			case result <- inputLine{err: err}:
			case <-ctx.Done():
			}
		}
	}()
	return result
}

func readMessages(ctx context.Context, conn client.Connection) <-chan incoming {
	result := make(chan incoming, 1)
	go func() {
		for {
			env, err := conn.Read()
			select {
			case result <- incoming{env: env, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return result
}
