package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
)

// CheckDelegationEvidence 复核正在运行的委派和当前持久授权。
func (s *Store) CheckDelegationEvidence(ctx context.Context, record delegation.Record) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin delegation evidence check: %w", err)
	}
	defer tx.Rollback()
	current, err := readDelegationTx(ctx, tx, record.ID)
	if err != nil {
		return err
	}
	if current.Status != delegation.StatusRunning || !current.CancelRequestedAt.IsZero() {
		return context.Canceled
	}
	if current.Parent != record.Parent || current.DetailMode != record.DetailMode || current.Grant.HandID != record.Grant.HandID ||
		current.Grant.WorkspaceDigest != record.Grant.WorkspaceDigest || !slices.Equal(current.Grant.TaskIDs, record.Grant.TaskIDs) ||
		(current.WorkOrigin == nil) != (record.WorkOrigin == nil) ||
		current.WorkOrigin != nil && *current.WorkOrigin != *record.WorkOrigin {
		return delegation.ErrForbidden
	}
	return verifyDelegationClaim(ctx, tx, current)
}

func prepareDelegationResult(ctx context.Context, tx *sql.Tx, record delegation.Record, outcome delegation.Outcome) (string, delegation.Outcome, error) {
	if record.WorkOrigin != nil && outcome.Status == delegation.StatusSucceeded &&
		(outcome.Result == nil || !slices.ContainsFunc(outcome.Result.Evidence, func(ref delegation.EvidenceRef) bool {
			return ref.Kind == delegation.EvidenceLog
		})) {
		return "", discardDelegationResult(outcome, delegation.ReasonEvidenceUnavailable), nil
	}
	if outcome.Result == nil {
		return "", outcome, nil
	}
	result := *outcome.Result
	var claimErr error
	if record.WorkOrigin != nil {
		// 接管阻断新读取，已经取得的结论仍须按原绑定和当前权限提交。
		claimErr = verifyWorkDelegation(ctx, tx, record, true)
	} else {
		claimErr = verifyDelegationClaim(ctx, tx, record)
	}
	if claimErr != nil {
		if errors.Is(claimErr, delegation.ErrForbidden) {
			return "", discardDelegationResult(outcome, delegation.ReasonPermissionRevoked), nil
		}
		return "", outcome, claimErr
	}
	if err := validateDelegationResult(ctx, tx, record, result); err != nil {
		if errors.Is(err, delegation.ErrInvalid) || errors.Is(err, delegation.ErrEvidenceUnavailable) {
			return "", discardDelegationResult(outcome, delegation.ReasonEvidenceUnavailable), nil
		}
		return "", outcome, err
	}
	summary := security.RedactSensitiveText(result.Summary)
	if summary.Unsafe || len(summary.Text) > delegation.MaxConclusionBytes {
		return "", discardDelegationResult(outcome, delegation.ReasonEvidenceUnavailable), nil
	}
	result.Summary = summary.Text
	encoded, err := json.Marshal(result)
	if err != nil {
		return "", outcome, fmt.Errorf("encode delegation result: %w", err)
	}
	outcome.Result = &result
	return string(encoded), outcome, nil
}

func discardDelegationResult(outcome delegation.Outcome, cause delegation.Reason) delegation.Outcome {
	if outcome.Status == delegation.StatusCancelled || outcome.Status == delegation.StatusInterrupted {
		outcome.Result = nil
		return outcome
	}
	return delegation.Outcome{Status: delegation.StatusFailed, Reason: cause}
}

func validateDelegationResult(ctx context.Context, tx *sql.Tx, record delegation.Record, result delegation.Result) error {
	if len(result.Summary) > delegation.MaxConclusionBytes || !utf8.ValidString(result.Summary) ||
		len(result.ReadEvidence) > record.Request.Budget.EvidenceReads || len(result.Evidence) > len(result.ReadEvidence) {
		return delegation.ErrInvalid
	}
	for _, ref := range result.Evidence {
		if !slices.Contains(result.ReadEvidence, ref) {
			return delegation.ErrInvalid
		}
	}
	for _, ref := range result.ReadEvidence {
		if !slices.Contains(record.Grant.TaskIDs, ref.TaskID) || !validReportEvidenceID(ref.TaskID) || !validDelegationResultRef(ref) {
			return delegation.ErrInvalid
		}
		if record.RuleOrigin != nil && (ref.Kind == delegation.EvidenceLog ||
			ref.Kind == delegation.EvidenceResult && !record.RuleOrigin.AllowResult) {
			return delegation.ErrInvalid
		}
		if ref.Kind == delegation.EvidenceStatus {
			continue
		}
		var detail protocol.FaceDetailMode
		var workspace, contract string
		err := tx.QueryRowContext(ctx, `SELECT detail_mode, workspace_digest, contract_digest FROM remote_tasks
			WHERE task_id = ? AND session_id = ? AND hand_id = ?`, ref.TaskID, record.Parent.ConversationID, record.Grant.HandID).
			Scan(&detail, &workspace, &contract)
		if err != nil {
			return fmt.Errorf("verify detailed delegation evidence: %w", err)
		}
		if detail != protocol.FaceDetailModeTransparent || record.DetailMode != protocol.FaceDetailModeTransparent ||
			workspace != record.Grant.WorkspaceDigest || !isDelegationDigest(contract) {
			return delegation.ErrEvidenceUnavailable
		}
	}
	return nil
}

func validDelegationResultRef(ref delegation.EvidenceRef) bool {
	switch ref.Kind {
	case delegation.EvidenceStatus, delegation.EvidenceResult:
		return ref.Offset == 0 && ref.Limit == 0
	case delegation.EvidenceLog:
		return ref.Offset >= 0 && ref.Limit > 0 && ref.Limit <= delegation.MaxLogReadBytes
	default:
		return false
	}
}

func delegationResultReferences(refs []delegation.EvidenceRef) []reports.EvidenceRef {
	var evidence []reports.EvidenceRef
	for _, ref := range refs {
		var kind reports.EvidenceKind
		switch ref.Kind {
		case delegation.EvidenceStatus:
			kind = reports.EvidenceTaskStatus
		case delegation.EvidenceResult:
			kind = reports.EvidenceTaskResult
		case delegation.EvidenceLog:
			kind = reports.EvidenceTaskLog
		}
		item := reports.EvidenceRef{Kind: kind, ID: ref.TaskID}
		if !slices.Contains(evidence, item) {
			evidence = append(evidence, item)
		}
		if len(evidence) == 2 {
			break
		}
	}
	return evidence
}
