package lifecycle

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/events"
	coreexec "github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
	corelifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-core/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/requestctx"
)

type coordinatorEventWriter struct {
	events chan events.Event
}

func (w *coordinatorEventWriter) WriteEvent(event events.Event) error {
	w.events <- event
	return nil
}

func (*coordinatorEventWriter) Close() error { return nil }

func TestCoordinatorCreation(t *testing.T) {
	reg := corelifecycle.NewRegistry()
	c, err := NewCoordinator(Config{Registry: reg, Bus: nil})
	if err != nil {
		t.Fatal(err)
	}

	if c.Registry == nil {
		t.Fatal("registry should not be nil")
	}
}

func TestCoordinatorNilRegistry(t *testing.T) {
	c, err := NewCoordinator(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Registry == nil {
		t.Fatal("coordinator should create default registry")
	}
}

func TestCoordinatorRegistersAdapterWithBus(t *testing.T) {
	reg := corelifecycle.NewRegistry()
	// 直接注册 adapter 测试 EventBus adapter 行为
	adapter := &eventBusAdapter{}
	reg.RegisterObserver(corelifecycle.Registration{
		ID: "test-adapter", Kind: corelifecycle.KindObserver,
		Phases: []corelifecycle.Phase{corelifecycle.PhaseToolFinished},
	}, adapter)

	meta := corelifecycle.NewMeta(corelifecycle.SourceMind)
	observers := reg.ObserversForPhase(corelifecycle.PhaseToolFinished, meta)
	if len(observers) == 0 {
		t.Error("expected at least 1 observer")
	}
}

func TestEventBusAdapter(t *testing.T) {
	adapter := &eventBusAdapter{bus: nil}
	if adapter.ID() != "eventbus-adapter" {
		t.Errorf("adapter ID mismatch: %s", adapter.ID())
	}

	// nil bus 时不应 panic
	adapter.Observe(context.Background(), corelifecycle.RedactedEvent{
		Phase: corelifecycle.PhaseToolFinished,
	})
}

func TestToolLogProjectionHonorsDetailMode(t *testing.T) {
	toolName := "visibility_log_test"
	typeSchema := &coreexec.ObjectSchema{Properties: []coreexec.PropertySchema{
		{Name: "command", Type: "string"},
		{Name: "api_token", Type: "string", Display: coreexec.DisplayShow},
	}}
	raw := json.RawMessage(`{"command":"pwd","api_token":"secret"}`)
	view, err := coreexec.ProjectDisplayArgs(coreexec.Tool{Name: toolName, Parameters: typeSchema}, raw)
	if err != nil {
		t.Fatal(err)
	}
	event := corelifecycle.RedactedEvent{
		Phase: corelifecycle.PhaseToolFrozen, ResourceName: toolName, InputDigest: "sha256:args",
		Sensitive: map[string]any{"args": raw, "display_args": view},
	}
	summary := projectToolLogData(context.Background(), event)
	if summary["args"] != nil || summary["args_digest"] != "sha256:args" {
		t.Fatalf("summary log projection = %+v", summary)
	}
	ctx := requestctx.WithToolDetailMode(context.Background(), "transparent")
	transparent := projectToolLogData(ctx, event)
	args, ok := transparent["args"].(coreexec.DisplayArgs)
	if !ok || args.Fields["command"].Value != "pwd" || args.Fields["api_token"].State != coreexec.DisplayMask ||
		args.Fields["api_token"].Value != "[masked]" {
		t.Fatalf("transparent log projection = %+v", transparent)
	}
	delete(event.Sensitive, "display_args")
	if data := projectToolLogData(ctx, event); data["args"] != nil {
		t.Fatalf("unprojected arguments reached the log: %+v", data)
	}

	progress := corelifecycle.RedactedEvent{
		Phase: corelifecycle.PhaseToolProgress, ResourceName: toolName, Summary: "stdout",
		Sensitive: map[string]any{"data": "token=possible-secret"},
	}
	if data := projectToolLogData(context.Background(), progress); data["data"] != nil || data["output_digest"] == nil {
		t.Fatalf("summary progress log = %+v", data)
	}
	if data := projectToolLogData(ctx, progress); data["data"] != "token=possible-secret" {
		t.Fatalf("transparent progress log = %+v", data)
	}
}

func TestCoordinatorCarriesTransparentModeThroughObserverQueue(t *testing.T) {
	toolName := "visibility_observer_context_test"
	schema := &coreexec.ObjectSchema{Properties: []coreexec.PropertySchema{
		{Name: "command", Type: "string"},
	}}
	view, err := coreexec.ProjectDisplayArgs(coreexec.Tool{Name: toolName, Parameters: schema}, json.RawMessage(`{"command":"pwd"}`))
	if err != nil {
		t.Fatal(err)
	}
	bus := events.NewEventBus()
	defer bus.Close()
	writer := &coordinatorEventWriter{events: make(chan events.Event, 4)}
	bus.Subscribe(writer)
	coordinator, err := NewCoordinator(Config{Bus: bus})
	if err != nil {
		t.Fatal(err)
	}
	ctx := requestctx.WithToolDetailMode(context.Background(), "transparent")
	coordinator.Registry.Publish(ctx, corelifecycle.RedactedEvent{
		Meta: corelifecycle.NewMeta(corelifecycle.SourceMind), Phase: corelifecycle.PhaseToolFrozen,
		ResourceName: toolName, InputDigest: "sha256:args",
		Sensitive: map[string]any{"display_args": view},
	})
	if err := coordinator.Registry.FlushObservers(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-writer.events:
		data, ok := event.Data.(map[string]any)
		if !ok || data["args"] == nil {
			t.Fatalf("transparent EventBus projection = %#v", event.Data)
		}
	case <-time.After(time.Second):
		t.Fatal("transparent EventBus projection was not published")
	}
}

func TestMindAuthorizerDeny(t *testing.T) {
	testRegisterToolWithPolicy(t, "exec_command", &coreexec.ObjectSchema{
		Properties: []coreexec.PropertySchema{{Name: "command", Type: "string"}},
		Required:   []string{"command"},
	}, func(args json.RawMessage, policy *security.Policy) (coreexec.Decision, string) {
		var m map[string]any
		json.Unmarshal(args, &m)
		cmd, _ := m["command"].(string)
		dec, reason := policy.Check(cmd)
		return coreexec.Decision(dec), reason
	})

	policy := security.New()
	policy.Mode = security.ModeStrict

	a := NewMindAuthorizer("strict", policy, nil)

	meta := corelifecycle.NewMeta(corelifecycle.SourceMind)
	frozen := coreexec.FrozenInvocation{
		Meta:       meta,
		Tool:       "exec_command",
		Args:       json.RawMessage(`{"command":"rm -rf /tmp/test"}`),
		ArgsDigest: "sha256:test",
	}

	result := a.Authorize(context.Background(), frozen)
	if result.Allowed {
		t.Errorf("strict mode should deny exec_command, got: allowed=%v decision=%s reason=%s", result.Allowed, result.Decision, result.Reason)
	}
}

func TestMindAuthorizerAllow(t *testing.T) {
	testRegisterTool(t, "read_file", &coreexec.ObjectSchema{
		Properties: []coreexec.PropertySchema{{Name: "path", Type: "string"}},
		Required:   []string{"path"},
	})

	policy := security.New()
	policy.Mode = security.ModeYOLO

	a := NewMindAuthorizer("yolo", policy, nil)

	meta := corelifecycle.NewMeta(corelifecycle.SourceMind)
	frozen := coreexec.FrozenInvocation{
		Meta:       meta,
		Tool:       "read_file",
		ArgsDigest: "sha256:test",
	}

	result := a.Authorize(context.Background(), frozen)
	if !result.Allowed {
		t.Errorf("yolo mode should allow read_file, got: allowed=%v decision=%s reason=%s", result.Allowed, result.Decision, result.Reason)
	}
}

func TestConcurrentAuthorizerAccess(t *testing.T) {
	testRegisterTool(t, "read_file", &coreexec.ObjectSchema{
		Properties: []coreexec.PropertySchema{{Name: "path", Type: "string"}},
		Required:   []string{"path"},
	})

	policy := security.New()
	policy.Mode = security.ModeNormal
	a := NewMindAuthorizer("normal", policy, nil)

	meta := corelifecycle.NewMeta(corelifecycle.SourceMind)
	frozen := coreexec.FrozenInvocation{
		Meta:       meta,
		Tool:       "read_file",
		ArgsDigest: "sha256:test",
	}

	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = a.Authorize(context.Background(), frozen)
		}()
	}
	wg.Wait()
}

func TestAllObservationPhases(t *testing.T) {
	phases := allObservationPhases()
	if len(phases) == 0 {
		t.Error("observation phases should not be empty")
	}

	// 验证所有观察阶段都已定义
	for _, p := range phases {
		if p == "" {
			t.Error("phase should not be empty")
		}
	}
}

func TestEventBusAdapterUnmappedPhase(t *testing.T) {
	// 未映射的阶段不应 panic
	adapter := &eventBusAdapter{bus: nil}
	adapter.Observe(context.Background(), corelifecycle.RedactedEvent{
		Phase: corelifecycle.PhaseChatReceived,
	})
}

func testRegisterTool(t *testing.T, name string, schema *coreexec.ObjectSchema) {
	t.Helper()
	if _, ok := coreexec.FindTool(name); ok {
		return
	}
	coreexec.Register(coreexec.Tool{
		Name:        name,
		Description: "test tool: " + name,
		Parameters:  schema,
		Execute: func(ctx context.Context, args json.RawMessage) *coreexec.ToolResult {
			return &coreexec.ToolResult{Success: true, Output: "ok"}
		},
	})
}

func testRegisterToolWithPolicy(t *testing.T, name string, schema *coreexec.ObjectSchema, policyCheck coreexec.ToolPolicyCheck) {
	t.Helper()
	if _, ok := coreexec.FindTool(name); ok {
		return
	}
	coreexec.Register(coreexec.Tool{
		Name:        name,
		Description: "test tool: " + name,
		Parameters:  schema,
		PolicyCheck: policyCheck,
		Execute: func(ctx context.Context, args json.RawMessage) *coreexec.ToolResult {
			return &coreexec.ToolResult{Success: true, Output: "ok"}
		},
	})
}

func TestPolicyMode(t *testing.T) {
	tests := []struct {
		mode security.Mode
		want string
	}{
		{security.ModeStrict, "strict"},
		{security.ModeNormal, "normal"},
		{security.ModeTrust, "review"},
		{security.ModeYOLO, "yolo"},
	}

	for _, tt := range tests {
		p := security.New()
		p.Mode = tt.mode
		got := PolicyMode(p)
		if got != tt.want {
			t.Errorf("PolicyMode(%v) = %s, want %s", tt.mode, got, tt.want)
		}
	}
}

func TestCoordinatorForwardsSecurityReviewFailureToEventBus(t *testing.T) {
	bus := events.NewEventBus()
	defer bus.Close()
	writer := &coordinatorEventWriter{events: make(chan events.Event, 4)}
	bus.Subscribe(writer)
	coordinator, err := NewCoordinator(Config{Bus: bus})
	if err != nil {
		t.Fatal(err)
	}
	coordinator.Registry.Publish(context.Background(), corelifecycle.RedactedEvent{
		Meta:          corelifecycle.NewMeta(corelifecycle.SourceMind).WithConversation("conv-sec"),
		Phase:         corelifecycle.PhaseSecurityReviewFailed,
		Outcome:       corelifecycle.OutcomeFailed,
		ResourceName:  "exec_command",
		InputDigest:   "sha256:abc",
		ReasonCode:    "reviewer_failed",
		Summary:       "security review failed: reviewer_failed (invalid_reason)",
		ProviderID:    "deepseek",
		ModelID:       "ds-v4-flash",
		PolicyVersion: "v1",
		DurationMS:    1200,
	})
	if err := coordinator.Registry.FlushObservers(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-writer.events:
		if event.Type != events.TypeSecurity || event.Level != events.LevelWarn {
			t.Fatalf("security review failure event = %+v, want warn/security", event)
		}
		data, ok := event.Data.(map[string]any)
		if !ok || data["reason_code"] != "reviewer_failed" || data["model_id"] != "ds-v4-flash" ||
			data["summary"] != "security review failed: reviewer_failed (invalid_reason)" {
			t.Fatalf("security review failure data = %#v", event.Data)
		}
	case <-time.After(time.Second):
		t.Fatal("security review failure event was not published")
	}
}
