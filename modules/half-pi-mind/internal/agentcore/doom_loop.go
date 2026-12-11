package agentcore

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

const (
	defaultDoomLoopWarningThreshold        = 3
	defaultDoomLoopCriticalThreshold       = 4
	defaultDoomLoopCircuitBreakerThreshold = 5
	defaultDoomLoopWindowSize              = 16
)

// DoomLoopConfig 控制单轮工具循环中重复空转检测的阈值与窗口大小。
type DoomLoopConfig struct {
	WarningThreshold        int // 连续无进展达到该次数时在工具结果中附加提醒，默认 3
	CriticalThreshold       int // 连续无进展达到该次数时拦截工具派发并返回结构化提示，默认 4
	CircuitBreakerThreshold int // 连续无进展达到该次数时熔断本轮工具循环，默认 5
	WindowSize              int // 有界历史窗口长度，默认 16
}

func (cfg DoomLoopConfig) normalized() DoomLoopConfig {
	out := cfg
	if out.WarningThreshold <= 0 {
		out.WarningThreshold = defaultDoomLoopWarningThreshold
	}
	if out.CriticalThreshold <= out.WarningThreshold {
		out.CriticalThreshold = out.WarningThreshold + 1
	}
	if out.CircuitBreakerThreshold <= out.CriticalThreshold {
		out.CircuitBreakerThreshold = out.CriticalThreshold + 1
	}
	minWindow := max(defaultDoomLoopWindowSize, out.CircuitBreakerThreshold*2+2)
	if out.WindowSize < minWindow {
		out.WindowSize = minWindow
	}
	return out
}

type doomLoopAction int

const (
	doomLoopActionAllow doomLoopAction = iota
	doomLoopActionWarning
	doomLoopActionCritical
	doomLoopActionCircuitBreaker
)

type doomLoopDetector string

const (
	doomLoopDetectorNone          doomLoopDetector = ""
	doomLoopDetectorGenericRepeat doomLoopDetector = "generic_repeat"
	doomLoopDetectorPingPong      doomLoopDetector = "ping_pong"
)

type doomLoopDecision struct {
	Action   doomLoopAction
	Detector doomLoopDetector
	ToolName string
	Count    int
}

type doomLoopCallKey struct {
	toolName   string
	argsDigest [sha256.Size]byte
}

type doomLoopOutcome struct {
	success      bool
	resultDigest [sha256.Size]byte
	blocked      bool
}

type doomLoopRecord struct {
	key     doomLoopCallKey
	outcome doomLoopOutcome
}

type doomLoopGuard struct {
	cfg    DoomLoopConfig
	window []doomLoopRecord
}

func newDoomLoopGuard(cfg DoomLoopConfig) *doomLoopGuard {
	norm := cfg.normalized()
	return &doomLoopGuard{
		cfg:    norm,
		window: make([]doomLoopRecord, 0, norm.WindowSize),
	}
}

func (g *doomLoopGuard) Reset() {
	g.window = g.window[:0]
}

func (g *doomLoopGuard) mayWarnNext() bool {
	return len(g.window) >= g.cfg.WarningThreshold-1
}

// BeforeDispatch 在真正调用 ToolRuntime/Hand 前判断是否应拦截或熔断重复空转调用。
func (g *doomLoopGuard) BeforeDispatch(toolName string, cleanArgs json.RawMessage) doomLoopDecision {
	key := makeDoomLoopCallKey(toolName, cleanArgs)

	// 1. 检查 genericRepeat：末尾连续同 (toolName, canonicalArgsDigest) 且无进展。
	genericLevel := g.genericRepeatTailLen(key) + 1
	// 2. 检查 pingPong：末尾 A <-> B 交替且无进展。
	pingPongLevel := g.projectedPingPongLevel(key)

	detector := doomLoopDetectorNone
	level := 0
	if genericLevel >= pingPongLevel {
		detector, level = doomLoopDetectorGenericRepeat, genericLevel
	} else {
		detector, level = doomLoopDetectorPingPong, pingPongLevel
	}

	if level >= g.cfg.CircuitBreakerThreshold {
		return doomLoopDecision{
			Action:   doomLoopActionCircuitBreaker,
			Detector: detector,
			ToolName: toolName,
			Count:    level,
		}
	}
	if level >= g.cfg.CriticalThreshold {
		g.appendRecord(doomLoopRecord{
			key:     key,
			outcome: doomLoopOutcome{blocked: true},
		})
		return doomLoopDecision{
			Action:   doomLoopActionCritical,
			Detector: detector,
			ToolName: toolName,
			Count:    level,
		}
	}
	return doomLoopDecision{Action: doomLoopActionAllow}
}

// AfterDispatch 在工具执行完成后记录结果指纹，并在达到 warning 阈值时返回提醒决策。
func (g *doomLoopGuard) AfterDispatch(toolName string, cleanArgs json.RawMessage, result *executor.ToolResult) doomLoopDecision {
	key := makeDoomLoopCallKey(toolName, cleanArgs)
	outcome := doomLoopOutcome{
		success:      result != nil && result.Success,
		resultDigest: doomLoopResultFingerprint(result),
	}
	g.appendRecord(doomLoopRecord{key: key, outcome: outcome})

	genericLevel := g.genericRepeatTailLen(key)
	pingPongLevel := pingPongLevelOf(g.window)

	detector := doomLoopDetectorNone
	level := 0
	if genericLevel >= pingPongLevel {
		detector, level = doomLoopDetectorGenericRepeat, genericLevel
	} else {
		detector, level = doomLoopDetectorPingPong, pingPongLevel
	}

	if level >= g.cfg.WarningThreshold {
		return doomLoopDecision{
			Action:   doomLoopActionWarning,
			Detector: detector,
			ToolName: toolName,
			Count:    level,
		}
	}
	return doomLoopDecision{Action: doomLoopActionAllow}
}

func doomLoopResultFingerprint(result *executor.ToolResult) [sha256.Size]byte {
	if result == nil {
		return sha256.Sum256(nil)
	}
	if result.ProgressDigest != "" {
		return sha256.Sum256([]byte(result.ProgressDigest))
	}
	encoded, _ := json.Marshal(struct {
		Output string
		Error  string
		Blocks []executor.ResultBlock
	}{result.Output, result.Error, result.Blocks})
	return sha256.Sum256(encoded)
}

func (g *doomLoopGuard) appendRecord(rec doomLoopRecord) {
	if len(g.window) >= g.cfg.WindowSize {
		copy(g.window, g.window[1:])
		g.window[len(g.window)-1] = rec
		return
	}
	g.window = append(g.window, rec)
}

func (g *doomLoopGuard) genericRepeatTailLen(key doomLoopCallKey) int {
	n := len(g.window)
	if n == 0 {
		return 0
	}
	var baseline doomLoopOutcome
	hasBaseline := false
	count := 0
	for i := n - 1; i >= 0; i-- {
		rec := g.window[i]
		if rec.key != key {
			break
		}
		if !rec.outcome.blocked {
			if !hasBaseline {
				baseline = rec.outcome
				hasBaseline = true
			} else if rec.outcome.success != baseline.success || rec.outcome.resultDigest != baseline.resultDigest {
				break
			}
		}
		count++
	}
	if !hasBaseline {
		return 0
	}
	return count
}

func (g *doomLoopGuard) projectedPingPongLevel(nextKey doomLoopCallKey) int {
	n := len(g.window)
	if n < 3 {
		return 0
	}
	if nextKey != g.window[n-2].key || nextKey == g.window[n-1].key {
		return 0
	}
	projected := make([]doomLoopRecord, n+1)
	copy(projected, g.window)
	projected[n] = doomLoopRecord{
		key:     nextKey,
		outcome: doomLoopOutcome{blocked: true},
	}
	return pingPongLevelOf(projected)
}

func pingPongLevelOf(records []doomLoopRecord) int {
	n := len(records)
	if n < 4 {
		return 0
	}
	key1 := records[n-1].key
	key0 := records[n-2].key
	if key0 == key1 {
		return 0
	}
	var base0, base1 doomLoopOutcome
	hasBase0, hasBase1 := false, false
	tail := 0
	for i := n - 1; i >= 0; i-- {
		rec := records[i]
		isSlot1 := (n-1-i)%2 == 0
		if isSlot1 {
			if rec.key != key1 {
				break
			}
			if !rec.outcome.blocked {
				if !hasBase1 {
					base1 = rec.outcome
					hasBase1 = true
				} else if rec.outcome.success != base1.success || rec.outcome.resultDigest != base1.resultDigest {
					break
				}
			}
		} else {
			if rec.key != key0 {
				break
			}
			if !rec.outcome.blocked {
				if !hasBase0 {
					base0 = rec.outcome
					hasBase0 = true
				} else if rec.outcome.success != base0.success || rec.outcome.resultDigest != base0.resultDigest {
					break
				}
			}
		}
		tail++
	}
	if tail < 4 || !hasBase0 || !hasBase1 {
		return 0
	}
	// A, B, A, B (tail=4) 对应 level=3；后续 A (tail=5) -> 4；B (tail=6) -> 5。
	return tail - 1
}

func makeDoomLoopCallKey(toolName string, cleanArgs json.RawMessage) doomLoopCallKey {
	return doomLoopCallKey{
		toolName:   toolName,
		argsDigest: sha256.Sum256(canonicalArgsJSON(cleanArgs)),
	}
}

func canonicalArgsJSON(raw json.RawMessage) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return []byte("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		return trimmed
	}
	canonical, err := json.Marshal(parsed)
	if err != nil {
		return trimmed
	}
	return canonical
}

func doomLoopWarningNotice(decision doomLoopDecision) string {
	return fmt.Sprintf("\n[doom_loop_guard: warning (%s, repeat=%d) — tool %q is repeating without observable progress; change strategy or summarize findings for the user.]",
		decision.Detector, decision.Count, decision.ToolName)
}

func doomLoopCriticalError(decision doomLoopDecision) string {
	return fmt.Sprintf("[doom_loop_guard: critical (%s, repeat=%d)] repeated call to %q was blocked before execution because no progress was detected; try a different approach or summarize your findings for the user.",
		decision.Detector, decision.Count, decision.ToolName)
}

func doomLoopCircuitBreakerSummary(decision doomLoopDecision) string {
	return fmt.Sprintf("Stopped tool execution (doom-loop circuit breaker: %s on tool %q after %d stalled attempts) to prevent infinite looping without progress. Please review the previous results or provide further guidance.",
		decision.Detector, decision.ToolName, decision.Count)
}
