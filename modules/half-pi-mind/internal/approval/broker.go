package approval

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
)

const (
	defaultTTL          = 2 * time.Minute
	terminalRetention   = 10 * time.Minute
	maxTerminal         = 256
	maxActorIDBytes     = 128
	maxActorLabelBytes  = 64
	maxActorSourceBytes = 32
)

// Config 配置进程级审批 Broker。
type Config struct {
	Auditor Auditor
	TTL     time.Duration
	Now     func() time.Time
}

type entry struct {
	request       protocol.ApprovalRequest
	meta          corelifecycle.Meta
	status        Status
	resolution    Resolution
	confirmResult Resolution
	createdAt     time.Time
	completedAt   time.Time
	done          chan struct{}
}

// Broker 是审批请求、裁决、过期和审计的唯一进程级权威。
type Broker struct {
	mu         sync.Mutex
	entries    map[string]*entry
	auditor    Auditor
	ttl        time.Duration
	now        func() time.Time
	closed     bool
	fallback   FallbackResolver
	retries    map[string]invalidationRetry
	retryTimer *time.Timer

	observerMu sync.RWMutex
	observerID uint64
	observers  map[uint64]changeSubscriber
}

type changeSubscriber struct {
	requested func(Observation)
	finished  func(Observation, Status, Resolution)
}

// New 创建审批 Broker。
func New(config Config) (*Broker, error) {
	if config.Auditor == nil {
		return nil, fmt.Errorf("approval auditor is required")
	}
	if config.TTL < 0 {
		return nil, fmt.Errorf("approval TTL must not be negative")
	}
	if config.TTL == 0 {
		config.TTL = defaultTTL
	}
	if config.Now == nil {
		config.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Broker{
		entries: make(map[string]*entry), auditor: config.Auditor,
		ttl: config.TTL, now: config.Now, observers: make(map[uint64]changeSubscriber),
	}, nil
}

// Subscribe 注册审批请求和终态观察者，并返回幂等取消函数。
func (b *Broker) Subscribe(requested func(protocol.ApprovalRequest), finished func(protocol.ApprovalRequest, Status, Resolution)) func() {
	return b.subscribe(func(observation Observation) {
		if requested != nil {
			requested(observation.Request)
		}
	}, func(observation Observation, status Status, resolution Resolution) {
		if finished != nil {
			finished(observation.Request, status, resolution)
		}
	})
}

// SubscribeLifecycle 注册携带统一 trace/span 的审批观察者。
func (b *Broker) SubscribeLifecycle(requested func(Observation), finished func(Observation, Status, Resolution)) func() {
	return b.subscribe(requested, finished)
}

func (b *Broker) subscribe(requested func(Observation), finished func(Observation, Status, Resolution)) func() {
	b.observerMu.Lock()
	b.observerID++
	id := b.observerID
	b.observers[id] = changeSubscriber{requested: requested, finished: finished}
	b.observerMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			b.observerMu.Lock()
			delete(b.observers, id)
			b.observerMu.Unlock()
		})
	}
}

// SetFallbackResolver 设置 REPL 等本地裁决适配器。
func (b *Broker) SetFallbackResolver(resolver FallbackResolver) {
	b.mu.Lock()
	b.fallback = resolver
	b.mu.Unlock()
}

// Confirm 注册审批并等待 Face 或本地适配器给出首个合法裁决。
func (b *Broker) Confirm(ctx context.Context, request Request) Resolution {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return Resolution{}
	}
	if request.ConversationID == "" || request.Tool == "" || request.Reason == "" || request.ArgsDigest == "" ||
		len(request.Reason) > protocol.MaxFaceApprovalReasonBytes {
		return Resolution{}
	}
	issuedAt := time.Now()
	now := b.now()
	faceRequest := protocol.ApprovalRequest{
		ApprovalID: protocol.MustNewMsgID(), ConversationID: request.ConversationID,
		RequestID: request.RequestID, RunID: request.RunID, TargetNode: request.TargetNode, Tool: request.Tool,
		Reason: request.Reason, ArgsDigest: request.ArgsDigest, Args: request.Args,
		ProjectionVersion: request.ProjectionVersion, ScanWarnings: append([]string(nil), request.ScanWarnings...),
		ExpiresAt: now.Add(b.ttl),
	}
	if binding := request.Delegation; binding != (DelegationBinding{}) {
		if binding.ID == "" || binding.HandID == "" || binding.Step <= 0 || binding.PolicyVersion == "" ||
			request.RunID != "" || request.RequestID == "" || request.Meta.PrincipalID == "" || request.Meta.GroupID == "" {
			return Resolution{}
		}
		faceRequest.Delegation = &protocol.DelegationApprovalBinding{
			DelegationID: binding.ID, HandID: binding.HandID, Step: binding.Step, PolicyVersion: binding.PolicyVersion,
		}
	}
	if request.Args != nil {
		faceRequest.ArgsBytes = request.Args.Bytes
		faceRequest.ArgsTruncated = request.Args.Truncated
	}
	meta := request.Meta
	if meta.TraceID == "" || meta.SpanID == "" {
		meta = corelifecycle.NewMeta(corelifecycle.SourceMind).
			WithConversation(request.ConversationID).WithRequest(request.RequestID).WithNode("mind")
	} else {
		meta = meta.ChildMeta(corelifecycle.SourceMind).
			WithConversation(request.ConversationID).WithRequest(request.RequestID)
	}
	record := AuditRecord{Request: faceRequest, Meta: meta, Status: StatusPending, CreatedAt: now, Delegation: request.Delegation}
	item := &entry{request: faceRequest, meta: meta, status: StatusPending, createdAt: now, done: make(chan struct{})}
	b.mu.Lock()
	if b.closed || ctx.Err() != nil {
		b.mu.Unlock()
		return Resolution{}
	}
	if err := b.auditor.CreateApproval(record); err != nil {
		b.mu.Unlock()
		return Resolution{}
	}
	b.pruneLocked(now)
	b.entries[faceRequest.ApprovalID] = item
	fallback := b.fallback
	b.mu.Unlock()
	b.notifyRequested(faceRequest, meta)

	type fallbackResult struct {
		actor    Actor
		decision protocol.FaceApprovalDecision
		reason   string
		ok       bool
	}
	fallbackCtx, cancelFallback := context.WithCancel(ctx)
	defer cancelFallback()
	var fallbackResults <-chan fallbackResult
	if fallback != nil {
		results := make(chan fallbackResult, 1)
		fallbackResults = results
		go func() {
			actor, decision, reason, ok := fallback(fallbackCtx, faceRequest)
			results <- fallbackResult{actor: actor, decision: decision, reason: reason, ok: ok}
		}()
	}

	timer := time.NewTimer(b.ttl - time.Since(issuedAt))
	defer timer.Stop()
	for {
		select {
		case <-item.done:
			cancelFallback()
			goto finished
		case <-ctx.Done():
			cancelFallback()
			b.finishPending(item, ctx)
			goto finished
		case <-timer.C:
			if remaining := b.expirePending(item); remaining > 0 {
				timer.Reset(remaining)
				continue
			}
			cancelFallback()
			goto finished
		case result := <-fallbackResults:
			fallbackResults = nil
			if ctx.Err() != nil {
				cancelFallback()
				b.finishPending(item, ctx)
				goto finished
			}
			if result.ok {
				_, _ = b.Resolve(faceRequest.ApprovalID, result.actor, result.decision, result.reason, ResolveHooks{})
			}
		}
	}

finished:
	<-item.done
	b.mu.Lock()
	resolution := item.confirmResult
	if item.request.Delegation != nil {
		resolution.Status = item.status
		resolution.ExpiresAt = item.request.ExpiresAt
	}
	b.mu.Unlock()
	return resolution
}

// Resolve 原子校验并完成审批。Accepted 在持久化成功后、终态事件发布前调用。
func (b *Broker) Resolve(approvalID string, actor Actor, decision protocol.FaceApprovalDecision, reason string, hooks ResolveHooks) (Resolution, error) {
	if approvalID == "" || actor.ID == "" || actor.Source == "" || !validDecision(decision) ||
		len(actor.ID) > maxActorIDBytes || len(actor.Label) > maxActorLabelBytes || len(actor.Source) > maxActorSourceBytes ||
		len(reason) > protocol.MaxFaceApprovalReasonBytes {
		return Resolution{}, fmt.Errorf("invalid approval resolution")
	}
	b.mu.Lock()
	now := b.now()
	b.pruneLocked(now)
	item := b.entries[approvalID]
	if item == nil {
		b.mu.Unlock()
		return b.resolveMissing(approvalID, hooks.Validate)
	}
	if item.request.Delegation != nil && hooks.Validate != nil && !hooks.Validate(item.request) {
		b.mu.Unlock()
		return Resolution{}, ErrNotOwned
	}
	if item.status == StatusResolved {
		b.mu.Unlock()
		return Resolution{}, ErrConflict
	}
	if item.status == StatusExpired {
		b.mu.Unlock()
		return Resolution{}, ErrExpired
	}
	if item.status != StatusPending {
		b.mu.Unlock()
		return Resolution{}, ErrNotFound
	}
	if item.request.Delegation == nil && hooks.Validate != nil && !hooks.Validate(item.request) {
		b.mu.Unlock()
		return Resolution{}, ErrNotOwned
	}
	if item.request.Delegation != nil && decision != protocol.FaceApprovalAllowOnce && decision != protocol.FaceApprovalDenyOnce {
		b.mu.Unlock()
		return Resolution{}, ErrOnceOnly
	}
	now = b.now()
	if !now.Before(item.request.ExpiresAt) {
		finishErr := b.forceFinishLocked(item, StatusExpired, Resolution{ResolvedAt: now})
		request := item.request
		b.mu.Unlock()
		b.notifyFinished(request, item.meta, StatusExpired, Resolution{ResolvedAt: now})
		close(item.done)
		return Resolution{}, errors.Join(ErrExpired, finishErr)
	}
	resolution := Resolution{
		ApprovalID: approvalID, ConversationID: item.request.ConversationID,
		Decision: decision, Actor: actor,
		Reason: reason, ResolvedAt: now,
	}
	if err := b.finishLocked(item, StatusResolved, resolution); err != nil {
		b.mu.Unlock()
		return Resolution{}, err
	}
	request := item.request
	meta := item.meta
	accepted := hooks.Accepted == nil || hooks.Accepted(request)
	if !accepted {
		item.confirmResult = Resolution{}
	}
	b.mu.Unlock()
	b.notifyFinished(request, meta, StatusResolved, resolution)
	close(item.done)
	if !accepted {
		return resolution, ErrNotAccepted
	}
	return resolution, nil
}

// Pending 返回指定 conversation 尚可裁决的审批摘要。
func (b *Broker) Pending(conversationID string) ([]protocol.ApprovalSummary, error) {
	b.mu.Lock()
	now := b.now()
	b.pruneLocked(now)
	result := make([]protocol.ApprovalSummary, 0)
	expired := make([]*entry, 0)
	var resultErr error
	for _, item := range b.entries {
		if item.status != StatusPending || item.request.ConversationID != conversationID {
			continue
		}
		if !now.Before(item.request.ExpiresAt) {
			resultErr = errors.Join(resultErr, b.forceFinishLocked(item, StatusExpired, Resolution{ResolvedAt: now}))
			expired = append(expired, item)
			continue
		}
		result = append(result, item.request)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].ExpiresAt.Equal(result[j].ExpiresAt) {
			return result[i].ApprovalID < result[j].ApprovalID
		}
		return result[i].ExpiresAt.Before(result[j].ExpiresAt)
	})
	b.mu.Unlock()
	for _, item := range expired {
		b.notifyFinished(item.request, item.meta, StatusExpired, item.resolution)
		close(item.done)
	}
	return result, resultErr
}

// Close 取消全部仍在等待的审批。
func (b *Broker) Close() error {
	b.mu.Lock()
	now := b.now()
	b.closed = true
	result := b.stopInvalidationRetriesLocked()
	finished := make([]*entry, 0)
	for _, item := range b.entries {
		if item.status != StatusPending {
			continue
		}
		resolution := Resolution{ResolvedAt: now, CancellationCause: CancellationProcessInterrupted}
		if err := b.forceFinishLocked(item, StatusCancelled, resolution); err != nil {
			result = errors.Join(result, err)
		}
		finished = append(finished, item)
	}
	b.mu.Unlock()
	for _, item := range finished {
		b.notifyFinished(item.request, item.meta, StatusCancelled, item.resolution)
		close(item.done)
	}
	return result
}

func (b *Broker) finishPending(item *entry, ctx context.Context) {
	b.mu.Lock()
	if item.status != StatusPending {
		b.mu.Unlock()
		return
	}
	resolution := Resolution{ResolvedAt: b.now()}
	if errors.Is(context.Cause(ctx), ErrProcessInterrupted) {
		resolution.CancellationCause = CancellationProcessInterrupted
	}
	_ = b.forceFinishLocked(item, StatusCancelled, resolution)
	b.mu.Unlock()
	b.notifyFinished(item.request, item.meta, StatusCancelled, item.resolution)
	close(item.done)
}

func (b *Broker) finishLocked(item *entry, status Status, resolution Resolution) error {
	if err := b.auditor.FinishApproval(item.request.ApprovalID, status, resolution); err != nil {
		return fmt.Errorf("finish approval audit: %w", err)
	}
	b.completeLocked(item, status, resolution)
	return nil
}

func (b *Broker) forceFinishLocked(item *entry, status Status, resolution Resolution) error {
	err := b.auditor.FinishApproval(item.request.ApprovalID, status, resolution)
	b.completeLocked(item, status, resolution)
	if err != nil {
		b.deferInvalidationLocked(item.request.ApprovalID, status, resolution, err)
		return fmt.Errorf("finish approval audit: %w", err)
	}
	return nil
}

func (b *Broker) completeLocked(item *entry, status Status, resolution Resolution) {
	item.status, item.resolution, item.confirmResult, item.completedAt = status, resolution, resolution, b.now()
}

func (b *Broker) resolveMissing(approvalID string, validate func(protocol.ApprovalRequest) bool) (Resolution, error) {
	record, found, err := b.auditor.LookupApproval(approvalID)
	if err != nil {
		return Resolution{}, fmt.Errorf("lookup approval audit: %w", err)
	}
	if !found || record.Status == StatusCancelled || record.Status == StatusPending {
		return Resolution{}, ErrNotFound
	}
	if record.Request.Delegation != nil && validate != nil && !validate(record.Request) {
		return Resolution{}, ErrNotOwned
	}
	if record.Status == StatusExpired {
		return Resolution{}, ErrExpired
	}
	return Resolution{}, ErrConflict
}

func (b *Broker) pruneLocked(now time.Time) {
	terminal := make([]*entry, 0)
	for id, item := range b.entries {
		if item.status == StatusPending {
			continue
		}
		if now.Sub(item.completedAt) > terminalRetention {
			delete(b.entries, id)
			continue
		}
		terminal = append(terminal, item)
	}
	if len(terminal) <= maxTerminal {
		return
	}
	sort.Slice(terminal, func(i, j int) bool { return terminal[i].completedAt.Before(terminal[j].completedAt) })
	for _, item := range terminal[:len(terminal)-maxTerminal] {
		delete(b.entries, item.request.ApprovalID)
	}
}

func (b *Broker) notifyRequested(request protocol.ApprovalRequest, meta corelifecycle.Meta) {
	for _, subscriber := range b.subscriberSnapshot() {
		if subscriber.requested != nil {
			safelyNotify(func() { subscriber.requested(Observation{Request: request, Meta: meta}) })
		}
	}
}

func (b *Broker) notifyFinished(request protocol.ApprovalRequest, meta corelifecycle.Meta, status Status, resolution Resolution) {
	for _, subscriber := range b.subscriberSnapshot() {
		if subscriber.finished != nil {
			safelyNotify(func() { subscriber.finished(Observation{Request: request, Meta: meta}, status, resolution) })
		}
	}
}

func (b *Broker) subscriberSnapshot() []changeSubscriber {
	b.observerMu.RLock()
	defer b.observerMu.RUnlock()
	ids := make([]uint64, 0, len(b.observers))
	for id := range b.observers {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	result := make([]changeSubscriber, 0, len(b.observers))
	for _, id := range ids {
		result = append(result, b.observers[id])
	}
	return result
}

func safelyNotify(notify func()) {
	defer func() { _ = recover() }()
	notify()
}

func validDecision(decision protocol.FaceApprovalDecision) bool {
	switch decision {
	case protocol.FaceApprovalAllowOnce, protocol.FaceApprovalDenyOnce,
		protocol.FaceApprovalAllowSession, protocol.FaceApprovalDenySession:
		return true
	default:
		return false
	}
}
