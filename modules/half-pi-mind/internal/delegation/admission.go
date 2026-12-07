// Package delegation 管理 Mind 内单设备只读委派的接纳契约。
package delegation

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

const (
	// ToolName 标识由可信父 Chat 显式授权的委派接纳工具。
	ToolName = "delegate"
	// MaxBriefBytes 限制委派描述的 UTF-8 字节数。
	MaxBriefBytes = 4 << 10
	maxTaskIDs    = 8
)

var (
	// ErrNotFound 表示当前父 Chat 没有可读的委派。
	ErrNotFound = errors.New("delegation not found")
	// ErrConflict 表示同一个接纳键已经绑定另一份意图。
	ErrConflict = errors.New("delegation request conflict")
	// ErrParentQuota 表示本次 Chat 的委派授权已经使用。
	ErrParentQuota = errors.New("delegation already admitted for this Chat")
	// ErrForbidden 表示当前父 Chat 缺少委派授权或证据权限。
	ErrForbidden = errors.New("delegation forbidden")
	// ErrInvalid 表示委派描述、证据或预算不符合接纳契约。
	ErrInvalid = errors.New("invalid delegation request")
)

// Status 表示持久委派的生命周期状态。
type Status string

// StatusQueued 表示委派与接纳审计已经提交，等待调度。
const StatusQueued Status = "queued"

// Parent 保存持久父 Chat 关联与宿主分配的调用序号。
type Parent struct {
	ConversationID string
	GroupID        string
	ChatID         string
	RequestID      string
	PrincipalID    string
	CallSeq        int
}

// Grant 保存可信入口为本次父 Chat 固定的 Hand、登记工作区摘要和已有任务。
type Grant struct {
	HandID          string
	WorkspaceDigest string
	TaskIDs         []string
}

// Budget 限制模型请求、证据读取、执行时间及累计 token。零值使用试点默认上限。
type Budget struct {
	ModelRequests int `json:"model_requests,omitempty"`
	EvidenceReads int `json:"evidence_reads,omitempty"`
	TimeoutMS     int `json:"timeout_ms,omitempty"`
	Tokens        int `json:"tokens,omitempty"`
}

// Request 包含模型可以为已获准委派提供的描述与预算。
type Request struct {
	Brief  string `json:"brief"`
	Budget Budget `json:"budget,omitempty"`
}

// Admission 是提交前已规范化且绑定到宿主调用的委派数据。
type Admission struct {
	Parent         Parent
	Grant          Grant
	Request        Request
	IntentDigest   string
	CatalogVersion executor.CatalogVersion
	DetailMode     protocol.FaceDetailMode
	Meta           corelifecycle.Meta
	WorkOrigin     *WorkOrigin
}

// ApprovalState 标识当前委派审批的持久裁决状态。
type ApprovalState string

const (
	// ApprovalPending 表示审批尚未裁决。
	ApprovalPending ApprovalState = "pending"
	// ApprovalGranted 表示审批已获得单次批准。
	ApprovalGranted ApprovalState = "granted"
)

// Record 是同事务保存接纳和审计后可恢复的委派记录。
type Record struct {
	ID                string
	Status            Status
	Sequence          int64
	Version           int64
	Parent            Parent
	Grant             Grant
	Request           Request
	IntentDigest      string
	CatalogVersion    executor.CatalogVersion
	DetailMode        protocol.FaceDetailMode
	CreatedAt         time.Time
	StartedAt         time.Time
	CancelRequestedAt time.Time
	FinishedAt        time.Time
	Reason            Reason
	ReportID          string
	ApprovalID        string
	ApprovalExpiresAt time.Time
	ApprovalState     ApprovalState
	Result            *Result
	RuleOrigin        *RuleOrigin
	WorkOrigin        *WorkOrigin
}

// RuleOrigin 保存规则触发的来源和被冻结的证据授权上限。
type RuleOrigin struct {
	RuleID, TriggerID, SourceReportID string
	RuleRevision, GrantRevision       int64
	AllowResult                       bool
}

// WorkOrigin 绑定一次委派与同一工作的唯一一次步骤尝试。
type WorkOrigin struct {
	WorkID    string
	AttemptID string
	Step      int
}

// Repository 为首次接纳和幂等重放提供同一个原子提交入口。
type Repository interface {
	AdmitDelegation(context.Context, Admission) (Record, error)
}

// Service 校验当前 Chat 授权并接纳只读委派。
type Service struct {
	repository Repository
}

// NewService 创建使用持久接纳入口的委派服务。
func NewService(repository Repository) *Service {
	return &Service{repository: repository}
}

type grantKey struct{}
type callKey struct{}

type grantedAdmission struct {
	service     *Service
	grant       Grant
	principalID string
	chatID      string
	requestID   string
}

type callBinding struct {
	sequence int
	version  executor.CatalogVersion
}

// WithGrant 绑定入口复核后的用户授权，并隔离调用者后续对任务列表的修改。
func WithGrant(ctx context.Context, service *Service, grant Grant) context.Context {
	principalID, chatID := requestctx.PrincipalID(ctx), requestctx.RequestID(ctx)
	requestID := requestctx.FaceChatCheckpoint(ctx)
	if service == nil || service.repository == nil || !grant.valid() || requestctx.Source(ctx) != corelifecycle.SourceFace ||
		principalID == "" || chatID == "" || requestID == "" {
		return context.WithValue(ctx, grantKey{}, grantedAdmission{})
	}
	grant.TaskIDs = slices.Clone(grant.TaskIDs)
	slices.Sort(grant.TaskIDs)
	grant.TaskIDs = slices.Compact(grant.TaskIDs)
	return context.WithValue(ctx, grantKey{}, grantedAdmission{
		service: service, grant: grant, principalID: principalID, chatID: chatID, requestID: requestID,
	})
}

// HasGrant 检查可信入口是否为已持久化的 Face Chat 绑定了显式委派授权。
func HasGrant(ctx context.Context) bool {
	bound, _ := ctx.Value(grantKey{}).(grantedAdmission)
	return bound.service != nil && requestctx.Source(ctx) == corelifecycle.SourceFace &&
		requestctx.PrincipalID(ctx) == bound.principalID && requestctx.RequestID(ctx) == bound.chatID &&
		requestctx.FaceChatCheckpoint(ctx) == bound.requestID
}

// WithCallSequence 绑定宿主的调用序号及与模型预检相同的工具目录版本。
func WithCallSequence(ctx context.Context, sequence int, version executor.CatalogVersion) context.Context {
	return context.WithValue(ctx, callKey{}, callBinding{sequence: sequence, version: version})
}

// HasCall 检查调用是否由有授权的父 Chat 在正式模型派发路径中生成。
func HasCall(ctx context.Context) bool {
	call, _ := ctx.Value(callKey{}).(callBinding)
	return call.sequence > 0 && validDigest(call.version.Digest) && HasGrant(ctx)
}

// Submit 读取 ToolRuntime 绑定的身份，复核权限并提交同一次接纳。
func Submit(ctx context.Context, request Request) (Record, error) {
	if !HasCall(ctx) {
		return Record{}, ErrForbidden
	}
	meta, ok := executor.LifecycleMetaFromContext(ctx)
	principalID, chatID := requestctx.PrincipalID(ctx), requestctx.RequestID(ctx)
	if !ok || meta.TraceID == "" || meta.SpanID == "" || meta.PrincipalID != principalID || meta.RequestID != chatID {
		return Record{}, ErrForbidden
	}
	access, bound, err := requestctx.CurrentAccess(ctx)
	if err != nil {
		return Record{}, fmt.Errorf("recheck delegation access: %w", err)
	}
	if !bound || access.Local || access.PrincipalID != principalID || !access.Allows(meta.ConversationID, meta.GroupID,
		protocol.FaceScopeChat, protocol.FaceScopeSessionsRead, protocol.FaceScopeTasksRead) {
		return Record{}, ErrForbidden
	}
	binding := ctx.Value(grantKey{}).(grantedAdmission)
	call := ctx.Value(callKey{}).(callBinding)
	request, err = request.normalize()
	if err != nil {
		return Record{}, err
	}
	// 工作区、目录版本和当前权限有独立快照。相同意图重放时仍使用原委派记录。
	intent, err := json.Marshal(struct {
		HandID  string   `json:"hand_id"`
		TaskIDs []string `json:"task_ids"`
		Request Request  `json:"request"`
	}{HandID: binding.grant.HandID, TaskIDs: binding.grant.TaskIDs, Request: request})
	if err != nil {
		return Record{}, fmt.Errorf("encode delegation intent: %w", err)
	}
	detailMode := access.ToolDetailMode
	if detailMode != protocol.FaceDetailModeTransparent {
		detailMode = protocol.FaceDetailModeSummary
	}
	return binding.service.repository.AdmitDelegation(ctx, Admission{
		Parent: Parent{ConversationID: meta.ConversationID, GroupID: meta.GroupID,
			ChatID: chatID, RequestID: requestctx.FaceChatCheckpoint(ctx), PrincipalID: principalID, CallSeq: call.sequence},
		Grant: binding.grant, Request: request, IntentDigest: corelifecycle.HashDigest(intent),
		CatalogVersion: call.version, DetailMode: detailMode, Meta: meta,
	})
}

func (grant Grant) valid() bool {
	if grant.HandID == "" || len(grant.HandID) > 128 || strings.TrimSpace(grant.HandID) != grant.HandID ||
		!validDigest(grant.WorkspaceDigest) || len(grant.TaskIDs) == 0 || len(grant.TaskIDs) > maxTaskIDs {
		return false
	}
	for _, id := range grant.TaskIDs {
		if len(id) != 16 || strings.ToLower(id) != id {
			return false
		}
		if _, err := hex.DecodeString(id); err != nil {
			return false
		}
	}
	return true
}

func (request Request) normalize() (Request, error) {
	if len(request.Brief) > MaxBriefBytes || !utf8.ValidString(request.Brief) || strings.ContainsRune(request.Brief, 0) {
		return Request{}, ErrInvalid
	}
	request.Brief = strings.TrimSpace(request.Brief)
	if request.Brief == "" {
		return Request{}, ErrInvalid
	}
	budget := &request.Budget
	for _, bound := range []struct {
		value *int
		limit int
	}{{&budget.ModelRequests, 4}, {&budget.EvidenceReads, 8}, {&budget.TimeoutMS, 90000}, {&budget.Tokens, 24000}} {
		if *bound.value < 0 || *bound.value > bound.limit {
			return Request{}, ErrInvalid
		}
		if *bound.value == 0 {
			*bound.value = bound.limit
		}
	}
	return request, nil
}

func validDigest(value string) bool {
	digest, found := strings.CutPrefix(value, "sha256:")
	if !found || len(digest) != 64 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}
