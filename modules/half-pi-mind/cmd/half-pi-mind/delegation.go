package main

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/events"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/compact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	mindlifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

type delegationAdmission struct {
	evidence delegationEvidence
	mu       sync.RWMutex
	stopped  bool
}

func (a *delegationAdmission) allowed(ctx context.Context, conversationID, principalID string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return !a.stopped && a.evidence.allowed(ctx, conversationID, principalID)
}

func (a *delegationAdmission) AdmitDelegation(ctx context.Context, input delegation.Admission) (delegation.Record, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.stopped || !a.evidence.allowed(ctx, input.Parent.ConversationID, input.Parent.PrincipalID) {
		return delegation.Record{}, delegation.ErrForbidden
	}
	return a.evidence.store.AdmitDelegation(ctx, input)
}

func (a *delegationAdmission) stop() {
	a.mu.Lock()
	a.stopped = true
	a.mu.Unlock()
}

func configuredDelegationWorker(cfg *config.Config, evidence delegationEvidence, bus *events.EventBus, broker *approval.Broker) (delegation.Worker, func(context.Context) error, error) {
	if !cfg.Delegation.Enabled {
		return nil, nil, nil
	}
	model, err := cfg.ResolveModel(cfg.Delegation.Model)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve delegation model: %w", err)
	}
	var provider llm.Provider
	if model.Adapter == "scripted" {
		provider, err = llm.NewScriptedProviderFromFile(model.ScriptPath)
	} else {
		provider, err = llm.New(model.Adapter, model.Endpoint, model.APIKey, model.Name)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("initialize delegation model: %w", err)
	}
	coordinator, err := mindlifecycle.NewCoordinator(mindlifecycle.Config{Bus: bus, Auditor: mindlifecycle.NewStoreAuditor(evidence.store)})
	if err != nil {
		return nil, nil, fmt.Errorf("initialize delegation lifecycle: %w", err)
	}
	trace := func(_ context.Context, event delegation.WorkerEvent) {
		bus.Publish(events.New("", "mind", events.LevelInfo, events.TypeDelegationWorker, event.Kind).WithData(event))
	}
	var worker delegation.Worker
	if cfg.Delegation.ApproveDetails {
		worker = delegation.NewApprovalGatedWorker(provider, evidence, trace, coordinator.Registry, compact.TokenEstimator{}, delegation.EvidenceApproval{Broker: broker})
	} else {
		worker = delegation.NewReadOnlyWorker(provider, evidence, trace, coordinator.Registry, compact.TokenEstimator{})
	}
	return evidence.pin(worker), coordinator.Registry.CloseObservers, nil
}

type delegationChildren struct {
	store     *store.Store
	authority *remoteexec.Authority
	tasks     *remoteexec.TaskService
}

// Observe 读取已绑定 run 或后台任务的权威状态。发送失败或失联仍需对账。
func (c delegationChildren) Observe(ctx context.Context, record delegation.Record, step delegation.Step) (delegation.ChildState, error) {
	run, err := c.ownedRun(ctx, record, step.RunID)
	if err != nil {
		return delegation.ChildUnknown, err
	}
	if run.SentAt.IsZero() || step.TaskID == "" {
		return delegationRunState(run), nil
	}
	task, err := c.ownedTask(ctx, record, step.TaskID)
	if err != nil {
		return delegation.ChildUnknown, err
	}
	if !task.ConfirmedTerminal() {
		task, err = c.tasks.Get(ctx, record.Parent.ConversationID, step.TaskID)
		if err != nil {
			return delegation.ChildUnknown, err
		}
	}
	return delegationTaskState(task), nil
}

// Cancel 仅取消已关联的子项，以提交后的状态确认操作是否已经停止。
func (c delegationChildren) Cancel(ctx context.Context, record delegation.Record, step delegation.Step) (delegation.ChildState, error) {
	run, err := c.ownedRun(ctx, record, step.RunID)
	if err != nil {
		return delegation.ChildUnknown, err
	}
	if run.SentAt.IsZero() {
		return delegation.ChildStopped, nil
	}
	if step.TaskID == "" {
		if state := delegationRunState(run); state != delegation.ChildActive {
			return state, nil
		}
		_, cancelErr := c.authority.CancelRun(ctx, record.Parent.ConversationID, step.RunID, "delegation stopped")
		current, readErr := c.ownedRun(ctx, record, step.RunID)
		if readErr != nil {
			return delegation.ChildUnknown, errors.Join(cancelErr, readErr)
		}
		state := delegationRunState(current)
		if state == delegation.ChildStopped {
			return state, nil
		}
		return state, cancelErr
	}
	task, err := c.ownedTask(ctx, record, step.TaskID)
	if err != nil {
		return delegation.ChildUnknown, err
	}
	if task.ConfirmedTerminal() {
		return delegationTaskState(task), nil
	}
	_, cancelErr := c.tasks.Cancel(ctx, record.Parent.ConversationID, step.TaskID, "delegation stopped")
	current, readErr := c.ownedTask(ctx, record, step.TaskID)
	if readErr != nil {
		return delegation.ChildUnknown, errors.Join(cancelErr, readErr)
	}
	state := delegationTaskState(current)
	if state == delegation.ChildStopped {
		return state, nil
	}
	return state, cancelErr
}

func (c delegationChildren) ownedRun(ctx context.Context, record delegation.Record, id string) (store.RemoteRunRecord, error) {
	run, err := c.store.GetRemoteRunContext(ctx, id)
	if err == nil && (run.SessionID != record.Parent.ConversationID || run.HandID != record.Grant.HandID) {
		return store.RemoteRunRecord{}, delegation.ErrForbidden
	}
	return run, err
}

func (c delegationChildren) ownedTask(ctx context.Context, record delegation.Record, id string) (remoteexec.Task, error) {
	task, err := c.store.GetRemoteTaskContext(ctx, id)
	if err == nil && (task.SessionID != record.Parent.ConversationID || task.HandID != record.Grant.HandID) {
		return remoteexec.Task{}, delegation.ErrForbidden
	}
	return task, err
}

func delegationRunState(run store.RemoteRunRecord) delegation.ChildState {
	if run.SentAt.IsZero() {
		return delegation.ChildStopped
	}
	switch run.Status {
	case protocol.RunSucceeded, protocol.RunFailed, protocol.RunRejected, protocol.RunCancelled:
		return delegation.ChildStopped
	case protocol.RunLost, protocol.RunTimedOut:
		return delegation.ChildUnknown
	default:
		return delegation.ChildActive
	}
}

func delegationTaskState(task remoteexec.Task) delegation.ChildState {
	if !task.ConfirmedTerminal() {
		if task.Stale {
			return delegation.ChildUnknown
		}
		return delegation.ChildActive
	}
	if task.Status == protocol.TaskLost && task.TerminalSource != remoteexec.TaskObservationNotAdmitted {
		return delegation.ChildUnknown
	}
	return delegation.ChildStopped
}
