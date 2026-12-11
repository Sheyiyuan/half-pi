// Package lifecycle 提供 Mind 生命周期协调、安全审核和 EventBus 适配。
package lifecycle

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	coreexec "github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/tools"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

const defaultPolicyVersion = "v1"

// Approver 是审批流程的抽象。
type Approver interface {
	Confirm(ctx context.Context, request approval.Request) approval.Resolution
}

// MindAuthorizer 组合确定性策略、独立 Reviewer 和 Approval Broker。
type MindAuthorizer struct {
	mu             sync.Mutex
	policy         *security.Policy
	mode           string
	approver       Approver
	reviewer       Reviewer
	autoAllow      map[authorizationKey]bool
	autoDeny       map[authorizationKey]bool
	policyVersion  string
	reviewObserver ReviewObserver
	catalog        *coreexec.Catalog
	vault          *vault.Service
}

// ReviewObserver 接收独立 Reviewer 的脱敏生命周期事实。
// security.decision 的必需审计失败通过 error 让 Authorizer fail closed。
type ReviewObserver func(context.Context, corelifecycle.Phase, coreexec.FrozenInvocation, ReviewVerdict, error) error

type authorizationKey struct {
	GroupID    string
	Tool       string
	TargetNode string
	Policy     string
	Catalog    coreexec.CatalogVersion
	Definition string
}

// NewMindAuthorizer 创建 Mind 侧授权器。
func NewMindAuthorizer(mode string, policy *security.Policy, approver Approver) *MindAuthorizer {
	if policy == nil {
		policy = security.New()
	}
	return &MindAuthorizer{
		mode: mode, policy: policy.Clone(), approver: approver,
		autoAllow: make(map[authorizationKey]bool), autoDeny: make(map[authorizationKey]bool),
		policyVersion: defaultPolicyVersion,
	}
}

// SetMode 原子更新安全模式及其策略路由。
func (a *MindAuthorizer) SetMode(mode string, policy *security.Policy) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mode = canonicalMode(mode)
	if policy == nil {
		policy = security.New()
	}
	a.policy = policy.Clone()
}

// SetApprover 更新用户审批 Broker。
func (a *MindAuthorizer) SetApprover(approver Approver) {
	a.mu.Lock()
	a.approver = approver
	a.mu.Unlock()
}

// SetReviewer 更新独立 AI Reviewer；nil 表示审核候选必须交给用户。
func (a *MindAuthorizer) SetReviewer(reviewer Reviewer) {
	a.mu.Lock()
	a.reviewer = reviewer
	a.mu.Unlock()
}

// SetReviewObserver 设置 Reviewer 生命周期观察器。
func (a *MindAuthorizer) SetReviewObserver(observer ReviewObserver) {
	a.mu.Lock()
	a.reviewObserver = observer
	a.mu.Unlock()
}

// SetCatalog 设置会话工具目录，目录替换时废弃原有会话裁决。
func (a *MindAuthorizer) SetCatalog(catalog *coreexec.Catalog) {
	a.mu.Lock()
	if a.catalog != catalog {
		clear(a.autoAllow)
		clear(a.autoDeny)
	}
	a.catalog = catalog
	a.mu.Unlock()
}

// SetVault 绑定保险箱服务实例，用于执行前密钥元数据校验与强制确认。
func (a *MindAuthorizer) SetVault(v *vault.Service) {
	a.mu.Lock()
	a.vault = v
	a.mu.Unlock()
}

// Authorize 实现 executor.Authorizer。
func (a *MindAuthorizer) Authorize(ctx context.Context, frozen coreexec.FrozenInvocation) (authorization coreexec.Authorization) {
	a.mu.Lock()
	mode := canonicalMode(a.mode)
	policy := a.policy.Clone()
	approver := a.approver
	reviewer := a.reviewer
	reviewObserver := a.reviewObserver
	policyVersion := a.policyVersion
	authorizerCatalog := a.catalog
	vaultSvc := a.vault
	catalog := authorizerCatalog
	if catalog == nil {
		catalog = coreexec.DefaultCatalog()
	}
	version := catalog.Version()
	key := authorizationKey{GroupID: frozen.Meta.GroupID, Tool: frozen.Tool, TargetNode: frozen.TargetNode,
		Policy: policyVersion, Catalog: version, Definition: frozen.DefinitionDigest}
	autoAllow, autoDeny := a.autoAllow[key], a.autoDeny[key]
	a.mu.Unlock()
	defer func() {
		if authorization.PolicyVersion == "" {
			authorization.PolicyVersion = policyVersion
		}
	}()

	if frozen.CatalogVersion.Digest != "" && (!frozen.FromCatalog(catalog) || frozen.CatalogVersion != version) {
		return denyAuthorization("tool catalog changed; start a new tool call", "tool_catalog_changed")
	}
	tool, found := frozen.PolicyDefinition()
	if frozen.CatalogVersion.Digest == "" {
		tool, found = catalog.Find(frozen.Tool)
	}
	if !found && frozen.TargetNode != "" && (frozen.Tool == "exec_cmd" || frozen.Tool == "exec_ps") {
		// 旧版 Windows 命令仍须通过 Mind 的统一命令策略。
		tool, found = catalog.Find("exec_command")
	}
	if frozen.Tool == delegation.ToolName {
		if frozen.TargetNode != "" {
			// Hand 可以广告同名工具，按远端独有工具的策略审批。
			found = false
		} else if !delegation.HasCall(ctx) {
			return denyAuthorization("delegation requires explicit authorization for this Chat call", "delegation_not_authorized")
		}
	}
	decision, reason := coreexec.DecisionDeny, "unknown tool: "+frozen.Tool
	defaultConfirm := found && tool.DefaultConfirm
	if found {
		// 发布工具的默认确认与来源敏感性独立，后者在 review 模式也要求人工裁决。
		policyTool := tool
		if frozen.Tool == "publish_file" {
			policyTool.DefaultConfirm = false
		}
		decision, reason = policyTool.CheckWithPolicy(frozen.Args, policy)
	}
	remoteUnknown := !found && frozen.TargetNode != ""
	if !found && !remoteUnknown {
		return denyAuthorization(reason, "unknown_tool")
	}
	if decision == coreexec.DecisionDeny && !remoteUnknown {
		return denyAuthorization(reason, "deterministic_deny")
	}
	if remoteUnknown && !frozen.ForceUserApproval {
		return denyAuthorization("Mind cannot verify a remote-only tool without explicit approval", "unknown_remote_tool")
	}

	// Transformer 可以更改参数，因此对冻结后的 sandbox_escalate 与 tty 再执行一次强制审批判定。
	sandboxEscalate, escalateJustification := tools.IsSandboxEscalateCommand(frozen.Tool, frozen.Args)
	if sandboxEscalate {
		decision = coreexec.DecisionConfirm
		if escalateJustification != "" {
			reason = "sandbox escalation requested: " + escalateJustification
		} else {
			reason = "sandbox escalation requested"
		}
	}
	tty := tools.IsTTYCommand(frozen.Tool, frozen.Args)
	targetSandboxed := requestctx.TargetHandSandboxed(ctx)
	ttyForceUser := false
	if tty {
		if frozen.Background != nil {
			return denyAuthorization(tools.DurableTTYError, "durable_tty")
		}
		if !targetSandboxed {
			ttyForceUser = true
			if !sandboxEscalate {
				decision, reason = coreexec.DecisionConfirm, tools.InteractiveExecWarning
			}
		} else if !sandboxEscalate {
			// 目标 Hand 已启用有效 OS 沙箱时，tty 不再触发过渡期强制人工审批，回退到常规命令策略评估。
			cmdDecision, cmdReason := evaluateSandboxedTTYCommand(frozen.Args, policy)
			if cmdDecision == coreexec.DecisionDeny {
				return denyAuthorization(cmdReason, "deterministic_deny")
			}
			decision, reason = cmdDecision, cmdReason
		}
	}
	sensitivePublication := mode == "review" && frozen.Tool == "publish_file" && decision == coreexec.DecisionConfirm
	hasSecrets, secretReason, secretErrCode, secretErrMsg := evaluateSecretAccess(ctx, frozen, vaultSvc)
	if secretErrCode != "" {
		return denyAuthorization(secretErrMsg, secretErrCode)
	}
	secretForceUser := secretReason != ""
	if secretForceUser {
		decision = coreexec.DecisionConfirm
		if reason != "" {
			reason += ". " + secretReason
		} else {
			reason = secretReason
		}
	}
	hardForceUser := frozen.ForceUserApproval || sandboxEscalate || ttyForceUser || sensitivePublication || secretForceUser
	needsUser := hardForceUser
	reasonCode := "policy_allow"
	if reason == "" && hardForceUser {
		reason = "tool requires explicit user approval"
	}

	switch mode {
	case "strict":
		if decision != coreexec.DecisionAllow || defaultConfirm || remoteUnknown {
			return denyAuthorization(reason, "strict_deny")
		}
	case "normal":
		needsUser = hardForceUser || defaultConfirm || decision == coreexec.DecisionConfirm || remoteUnknown
		if needsUser && reason == "" {
			reason = "tool requires user approval"
		}
		reasonCode = "normal_policy"
	case "review":
		if !needsUser && (hasSecrets || reviewCandidate(found, tool, frozen.Args, policy, tty && targetSandboxed && !sandboxEscalate)) {
			metadata := reviewerMetadata(reviewer, policyVersion)
			_ = notifyReview(reviewObserver, ctx, corelifecycle.PhaseSecurityReviewRequested, frozen, metadata, nil)
			verdict, err := reviewSafely(ctx, reviewer, frozen, metadata, catalog)
			if err != nil {
				_ = notifyReview(reviewObserver, ctx, corelifecycle.PhaseSecurityReviewFailed, frozen, verdict, err)
			} else {
				_ = notifyReview(reviewObserver, ctx, corelifecycle.PhaseSecurityReviewResolved, frozen, verdict, nil)
			}
			if auditErr := notifyReview(reviewObserver, ctx, corelifecycle.PhaseSecurityDecision, frozen, verdict, err); auditErr != nil {
				return denyAuthorization("security review audit failed", "audit_admission_failed")
			}
			if err != nil || verdict.Decision == ReviewRequireUser {
				needsUser = true
				reasonCode = "review_require_user"
				if verdict.Summary != "" {
					reason = verdict.Summary
				} else if reason == "" {
					reason = "independent security review requires user approval"
				}
			} else {
				return coreexec.Authorization{Allowed: true, Decision: "allow", ReasonCode: verdict.ReasonCode}
			}
		}
	case "yolo":
		// Hard deny was already applied; explicit confirmation and interactive TTY remain mandatory.
	}

	if !needsUser {
		return coreexec.Authorization{Allowed: true, Decision: "allow", ReasonCode: reasonCode}
	}
	if autoDeny {
		return denyAuthorization(reason, "session_deny")
	}
	// Review mode still reviews every new frozen Action; session allow only removes
	// repeated user prompts after the reviewer has requested escalation.
	if autoAllow && !hardForceUser && !hasSecrets {
		return coreexec.Authorization{Allowed: true, Decision: "allow", ReasonCode: "session_allow"}
	}
	if approver == nil {
		return denyAuthorization(reason, "approval_unavailable")
	}
	if requestctx.Auxiliary(ctx) || requestctx.Source(ctx) == "face_completion" {
		return denyAuthorization("auxiliary execution cannot request user approval", "completion_approval_required")
	}

	approvalRequest := approval.Request{
		Meta:           frozen.Meta,
		ConversationID: frozen.Meta.ConversationID,
		RequestID:      frozen.Meta.RequestID,
		RunID:          frozen.RunID,
		TargetNode:     frozen.TargetNode,
		Tool:           frozen.Tool,
		Reason:         reason,
		ArgsDigest:     frozenAuthorizationDigest(frozen),
	}
	if requestctx.ToolDetailMode(ctx) == string(protocol.FaceDetailModeTransparent) {
		displayTool, hasDefinition := frozen.Definition()
		if !hasDefinition {
			displayTool = tool
		}
		if view, err := coreexec.ProjectDisplayArgs(displayTool, frozen.Args); err == nil {
			approvalRequest.Args = approvalToolArgsView(view)
			approvalRequest.ProjectionVersion = view.ProjectionVersion
			approvalRequest.ScanWarnings = append([]string(nil), view.Warnings...)
		}
	}
	resolution := approver.Confirm(ctx, approvalRequest)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.catalog != authorizerCatalog || catalog.Version() != version || canonicalMode(a.mode) != mode {
		return denyAuthorization("tool contract or security mode changed; start a new tool call", "tool_catalog_changed")
	}
	result := coreexec.Authorization{
		Allowed: false, Reason: reason, ReasonCode: "user_denied",
		Decision: "require_approval", ApprovalID: resolution.ApprovalID,
		ApprovalDecision: string(resolution.Decision), ApprovalActorID: resolution.Actor.ID,
		ApprovalActorSource: resolution.Actor.Source,
	}
	switch {
	case resolution.Decision == protocol.FaceApprovalAllowOnce:
		result.Allowed = true
		result.ReasonCode = "user_allow_once"
	case resolution.Decision == protocol.FaceApprovalAllowSession:
		if !hardForceUser && !hasSecrets {
			a.autoAllow[key] = true
		}
		result.Allowed = true
		result.ReasonCode = "user_allow_session"
	case resolution.Decision == protocol.FaceApprovalDenySession:
		a.autoDeny[key] = true
	case resolution.Status == approval.StatusExpired:
		result.ReasonCode = "approval_expired"
		result.Reason = "审批已超时过期 (approval_expired)"
	}
	return result
}

func approvalToolArgsView(view coreexec.DisplayArgs) *protocol.ToolArgsView {
	fields := make(map[string]protocol.ToolFieldView, len(view.Fields))
	for name, field := range view.Fields {
		fields[name] = protocol.ToolFieldView{
			State: protocol.ToolDisplayState(field.State), Value: field.Value, Preview: field.Preview,
			Bytes: field.Bytes, Truncated: field.Truncated,
		}
	}
	return &protocol.ToolArgsView{
		ProjectionVersion: view.ProjectionVersion, Fields: fields, Bytes: view.Bytes,
		Truncated: view.Truncated, Warnings: append([]string(nil), view.Warnings...),
	}
}

func frozenAuthorizationDigest(frozen coreexec.FrozenInvocation) string {
	if frozen.ApprovalDigest != "" {
		return frozen.ApprovalDigest
	}
	return frozen.ArgsDigest
}

func notifyReview(observer ReviewObserver, ctx context.Context, phase corelifecycle.Phase, frozen coreexec.FrozenInvocation, verdict ReviewVerdict, err error) error {
	if observer != nil {
		return observer(ctx, phase, frozen, verdict, err)
	}
	return nil
}

func evaluateSandboxedTTYCommand(args []byte, policy *security.Policy) (coreexec.Decision, string) {
	var p struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return coreexec.DecisionDeny, fmt.Sprintf("failed to parse args: %v", err)
	}
	if p.Command == "" {
		return coreexec.DecisionDeny, "command cannot be empty"
	}
	decision, reason := policy.Check(p.Command)
	switch decision {
	case security.Deny:
		return coreexec.DecisionDeny, "blocked by security policy: " + reason
	case security.NeedApproval:
		return coreexec.DecisionConfirm, "requires approval: " + reason
	default:
		return coreexec.DecisionAllow, ""
	}
}

func reviewCandidate(found bool, tool coreexec.Tool, args []byte, policy *security.Policy, sandboxedTTY bool) bool {
	if !found {
		return false
	}
	if tool.DefaultConfirm {
		return true
	}
	if sandboxedTTY {
		decision, _ := evaluateSandboxedTTYCommand(args, policy.WithMode(security.ModeNormal))
		return decision == coreexec.DecisionConfirm
	}
	if tool.PolicyCheck == nil {
		return false
	}
	decision, _ := tool.PolicyCheck(args, policy.WithMode(security.ModeNormal))
	return decision == coreexec.DecisionConfirm
}

func reviewSafely(ctx context.Context, reviewer Reviewer, frozen coreexec.FrozenInvocation, metadata ReviewVerdict, catalog *coreexec.Catalog) (verdict ReviewVerdict, err error) {
	started := time.Now()
	policyVersion := metadata.PolicyVersion
	defer func() {
		if verdict.ProviderID == "" {
			verdict.ProviderID = metadata.ProviderID
		}
		if verdict.ModelID == "" {
			verdict.ModelID = metadata.ModelID
		}
		if verdict.Profile == "" {
			verdict.Profile = metadata.Profile
		}
		if verdict.DurationMS == 0 {
			verdict.DurationMS = time.Since(started).Milliseconds()
		}
	}()
	if reviewer == nil {
		return requireUserVerdict(policyVersion, "reviewer_unavailable"), fmt.Errorf("reviewer unavailable")
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			verdict = requireUserVerdict(policyVersion, "reviewer_panic")
			err = fmt.Errorf("reviewer panic: %v", recovered)
		}
	}()
	request := NewReviewRequest(frozen, policyVersion, catalog)
	if request.PurposeIncomplete {
		return ReviewVerdict{
			SchemaVersion: 1, Decision: ReviewRequireUser, ReasonCode: "ambiguous_intent",
			Summary: "this action has incomplete purpose information and requires direct user approval", PolicyVersion: policyVersion,
		}, nil
	}
	if !request.ProjectionComplete {
		return ReviewVerdict{
			SchemaVersion: 1, Decision: ReviewRequireUser, ReasonCode: "sensitive_argument",
			Summary: "this action contains fields that require direct user approval", PolicyVersion: policyVersion,
		}, nil
	}
	verdict, err = reviewer.Review(ctx, request)
	if err != nil {
		failed := requireUserVerdict(policyVersion, "reviewer_failed")
		failed.ProviderID, failed.ModelID, failed.Profile = verdict.ProviderID, verdict.ModelID, verdict.Profile
		failed.DurationMS, failed.FailureCode = verdict.DurationMS, verdict.FailureCode
		return failed, err
	}
	if validationErr := validateReviewVerdict(verdict, policyVersion); validationErr != nil {
		failed := requireUserVerdict(policyVersion, "reviewer_failed")
		failed.ProviderID, failed.ModelID, failed.Profile = verdict.ProviderID, verdict.ModelID, verdict.Profile
		failed.DurationMS, failed.FailureCode = verdict.DurationMS, "malformed_verdict"
		return failed, validationErr
	}
	return verdict, nil
}

type reviewerMetadataProvider interface {
	Metadata() ReviewVerdict
}

func reviewerMetadata(reviewer Reviewer, policyVersion string) ReviewVerdict {
	metadata := ReviewVerdict{SchemaVersion: 1, PolicyVersion: policyVersion}
	if provider, ok := reviewer.(reviewerMetadataProvider); ok {
		provided := provider.Metadata()
		if provided.PolicyVersion != "" {
			metadata.PolicyVersion = provided.PolicyVersion
		}
		metadata.ProviderID = provided.ProviderID
		metadata.ModelID = provided.ModelID
		metadata.Profile = provided.Profile
	}
	return metadata
}

func evaluateSecretAccess(ctx context.Context, frozen coreexec.FrozenInvocation, vaultSvc *vault.Service) (hasSecrets bool, reason, errCode, errMsg string) {
	refs, err := tools.ExtractExecSecretRefs(frozen.Tool, frozen.Args)
	if err != nil {
		return false, "", "invalid_secret_args", err.Error()
	}
	if len(refs) == 0 {
		return false, "", "", ""
	}
	if frozen.TargetNode == "" {
		return true, "", "local_secret_unsupported", "vault secret references require remote Hand execution"
	}
	if vaultSvc == nil {
		return true, "", "vault_unavailable", "secret vault is unavailable"
	}
	confirmHandles, err := vaultSvc.BindDispatchAuthorization(ctx, frozen.TargetNode, refs)
	if err != nil {
		return true, "", "secret_access_denied", err.Error()
	}
	if len(confirmHandles) != 0 {
		reason = "secret access requires explicit approval: " + strings.Join(confirmHandles, ", ")
	}
	var command struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(frozen.Args, &command); err != nil {
		return true, "", "invalid_secret_args", err.Error()
	}
	envNames := make([]string, 0, len(refs))
	for _, ref := range refs {
		envNames = append(envNames, ref.EnvName)
	}
	if security.ExecSecretDisclosure(command.Command, envNames) {
		const disclosure = "command may disclose an injected secret"
		if reason == "" {
			reason = disclosure
		} else {
			reason += ". " + disclosure
		}
	}
	return true, reason, "", ""
}

func denyAuthorization(reason, code string) coreexec.Authorization {
	if reason == "" {
		reason = code
	}
	return coreexec.Authorization{Allowed: false, Reason: reason, ReasonCode: code, Decision: "deny"}
}

func canonicalMode(mode string) string {
	if mode == "trust" || mode == "ai_review" {
		return "review"
	}
	return mode
}

// PolicyMode 从 security.Policy 导出 mode 字符串。
func PolicyMode(policy *security.Policy) string {
	if policy == nil {
		return "normal"
	}
	switch policy.Mode {
	case security.ModeStrict:
		return "strict"
	case security.ModeTrust:
		return "review"
	case security.ModeYOLO:
		return "yolo"
	default:
		return "normal"
	}
}
