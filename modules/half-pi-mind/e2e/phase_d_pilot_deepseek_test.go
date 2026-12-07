//go:build !windows

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const pilotDeepSeekURL = "https://api.deepseek.com/chat/completions"
const pilotDeepSeekID = "deepseek-flash"

type pilotProviderFailure string

const (
	pilotProviderDNS        pilotProviderFailure = "dns"
	pilotProviderTimeout    pilotProviderFailure = "timeout"
	pilotProviderConnection pilotProviderFailure = "tls_or_connection"
)

func (f pilotProviderFailure) Error() string {
	return "provider transport failure: " + string(f)
}

type pilotDeepSeekStage struct {
	name string
	args map[string]any
}

func newPilotDeepSeekModel(t *testing.T, trials []pilotTrial) *pilotModel {
	t.Helper()
	line, err := bufio.NewReaderSize(os.Stdin, 4096).ReadSlice('\n')
	key := strings.TrimSpace(string(line))
	if (err != nil && err != io.EOF) || key == "" || len(key) > 1024 || strings.ContainsAny(key, " \r\n\t") {
		t.Fatal("read the DeepSeek API key as one line on stdin")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{Transport: transport, Timeout: 12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(transport.CloseIdleConnections)
	m := &pilotModel{observed: make(map[string][]pilotRound)}
	byID := make(map[string]pilotTrial, len(trials))
	workerEvidence := make(map[string]string, len(trials))
	for _, trial := range trials {
		byID[trial.id] = trial
		if trial.arm == "worker" {
			workerEvidence[trial.id] = pilotWorkerEvidence(t, trial)
		}
	}
	seen := make(map[string]bool)
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			http.Error(w, "unknown pilot model endpoint", http.StatusNotFound)
			return
		}
		var input struct {
			Model    string `json:"model"`
			Stream   bool   `json:"stream"`
			Messages []struct {
				Role      string          `json:"role"`
				Content   string          `json:"content"`
				ToolID    string          `json:"tool_call_id,omitempty"`
				ToolCalls json.RawMessage `json:"tool_calls,omitempty"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&input); err != nil || len(input.Messages) == 0 {
			http.Error(w, "invalid pilot model request", http.StatusBadRequest)
			return
		}
		last := input.Messages[len(input.Messages)-1]
		m.mu.Lock()
		trial, ok := byID[m.activeTrial]
		stageID := trial.id + "/" + input.Model + "/" + last.Role
		duplicate := seen[stageID]
		seen[stageID] = true
		m.mu.Unlock()
		if !ok || duplicate || (last.Role != "user" && last.Role != "tool") ||
			(input.Model != pilotParentModel && (input.Model != pilotWorkerModel || trial.arm != "worker")) ||
			(input.Model == pilotParentModel && last.Role == "user" && last.Content != trial.prompt) ||
			(input.Model == pilotWorkerModel && last.Role == "user" && !strings.Contains(last.Content, trial.taskID)) {
			http.Error(w, "unexpected pilot model stage", http.StatusBadRequest)
			return
		}
		if last.Role == "tool" && ((trial.arm == "direct" && !pilotDirectEvidence(last.Content, trial.device.credential.Label, trial.answer)) ||
			(input.Model == pilotWorkerModel && last.Content != workerEvidence[trial.id])) {
			http.Error(w, "pilot received evidence from an unexpected source", http.StatusBadRequest)
			return
		}
		var permitted pilotDeepSeekStage
		if last.Role == "user" {
			permitted = pilotDeepSeekTool(trial, input.Model)
		}
		body := map[string]any{"model": pilotDeepSeekID, "messages": input.Messages,
			"stream": false, "thinking": map[string]string{"type": "disabled"}, "temperature": 0, "max_tokens": 384}
		if permitted.name != "" {
			body["tools"] = []any{map[string]any{"type": "function", "function": map[string]any{
				"name": permitted.name, "description": "Perform the one authorized pilot evidence action using exactly the schema values.",
				"parameters": pilotDeepSeekSchema(permitted.args),
			}}}
			body["tool_choice"] = map[string]any{"type": "function", "function": map[string]string{"name": permitted.name}}
		} else if input.Model == pilotWorkerModel {
			body["response_format"] = map[string]string{"type": "json_object"}
		}
		payload, err := json.Marshal(body)
		if err != nil {
			http.Error(w, "could not encode pilot provider request", http.StatusBadRequest)
			return
		}
		message, round, err := callPilotDeepSeek(r, client, key, payload, permitted)
		if round.UsageSource != "" {
			round.Model = input.Model + "/" + pilotDeepSeekID
			m.mu.Lock()
			m.observed[trial.id] = append(m.observed[trial.id], round)
			m.mu.Unlock()
		}
		if err != nil {
			t.Logf("pilot provider %s: %v", stageID, err)
			http.Error(w, "pilot provider did not return an authorized result", http.StatusBadGateway)
			return
		}
		writePilotDeepSeekResponse(w, input.Stream, message, round)
	}))
	t.Cleanup(m.server.Close)
	return m
}

func pilotDeepSeekTool(trial pilotTrial, model string) pilotDeepSeekStage {
	if model == pilotWorkerModel {
		return pilotDeepSeekStage{"read_task_log", map[string]any{"task_id": trial.taskID, "offset": float64(0), "limit": float64(2048)}}
	}
	if trial.arm == "worker" {
		return pilotDeepSeekStage{"delegate", map[string]any{"brief": trial.prompt}}
	}
	return pilotDeepSeekStage{"use_hand", map[string]any{
		"hand_id": trial.device.credential.Label, "tool": "exec_command", "confirm": true,
		"args": map[string]any{"command": "cat build-result.txt"},
	}}
}

func pilotDeepSeekSchema(args map[string]any) map[string]any {
	properties := make(map[string]any, len(args))
	required := make([]string, 0, len(args))
	for name, value := range args {
		required = append(required, name)
		switch v := value.(type) {
		case map[string]any:
			properties[name] = pilotDeepSeekSchema(v)
		case string:
			properties[name] = map[string]any{"type": "string", "enum": []any{v}}
		case bool:
			properties[name] = map[string]any{"type": "boolean", "enum": []any{v}}
		case float64:
			properties[name] = map[string]any{"type": "integer", "enum": []any{v}}
		}
	}
	slices.Sort(required)
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

func callPilotDeepSeek(r *http.Request, client *http.Client, key string, payload []byte, allowed pilotDeepSeekStage) (map[string]any, pilotRound, error) {
	var round pilotRound
	upstream, err := http.NewRequestWithContext(r.Context(), http.MethodPost, pilotDeepSeekURL, bytes.NewReader(payload))
	if err != nil {
		return nil, round, fmt.Errorf("could not create provider request")
	}
	upstream.Header.Set("Authorization", "Bearer "+key)
	upstream.Header.Set("Content-Type", "application/json")
	response, err := client.Do(upstream)
	if err != nil {
		return nil, round, classifyPilotProviderFailure(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, round, fmt.Errorf("provider returned HTTP %d", response.StatusCode)
	}
	var result struct {
		Choices []struct {
			Message json.RawMessage `json:"message"`
		} `json:"choices"`
		Usage struct {
			Input  int `json:"prompt_tokens"`
			Output int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result); err != nil {
		var networkError net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &networkError) {
			return nil, round, classifyPilotProviderFailure(err)
		}
		return nil, round, fmt.Errorf("provider returned an invalid response or usage")
	}
	if len(result.Choices) != 1 || result.Usage.Input <= 0 || result.Usage.Output <= 0 {
		return nil, round, fmt.Errorf("provider returned an invalid response or usage")
	}
	message := result.Choices[0].Message
	round = pilotRound{RequestBytes: len(payload), ResponseMessageBytes: len(message), InputTokens: result.Usage.Input,
		OutputTokens: result.Usage.Output, UsageSource: "deepseek_reported"}
	validated, err := validatePilotDeepSeekMessage(message, allowed)
	return validated, round, err
}

func classifyPilotProviderFailure(err error) pilotProviderFailure {
	var networkError net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &networkError) && networkError.Timeout() {
		return pilotProviderTimeout
	}
	var dnsError *net.DNSError
	if errors.As(err, &dnsError) {
		return pilotProviderDNS
	}
	return pilotProviderConnection
}

func validatePilotDeepSeekMessage(data []byte, allowed pilotDeepSeekStage) (map[string]any, error) {
	var message struct {
		Content   string `json:"content"`
		ToolCalls []struct {
			ID       string `json:"id"`
			Type     string `json:"type"`
			Function struct {
				Name string `json:"name"`
				Args string `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal(data, &message); err != nil {
		return nil, fmt.Errorf("provider returned an invalid message")
	}
	if allowed.name == "" && len(message.ToolCalls) == 0 && message.Content != "" {
		return map[string]any{"content": message.Content}, nil
	}
	if allowed.name == "" || len(message.ToolCalls) != 1 {
		return nil, fmt.Errorf("provider did not select the one permitted action")
	}
	call := message.ToolCalls[0]
	var args map[string]any
	if call.Type != "function" || call.Function.Name != allowed.name ||
		json.Unmarshal([]byte(call.Function.Args), &args) != nil || !reflect.DeepEqual(args, allowed.args) {
		return nil, fmt.Errorf("provider returned an action outside the pilot grant")
	}
	// 重建动作，仅将本测试指定的只读工具、设备和参数送入 Mind。
	canonical, _ := json.Marshal(allowed.args)
	return map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "pilot-" + allowed.name, "type": "function",
		"function": map[string]string{"name": allowed.name, "arguments": string(canonical)}}}}, nil
}

func writePilotDeepSeekResponse(w http.ResponseWriter, stream bool, message map[string]any, round pilotRound) {
	usage := map[string]int{"prompt_tokens": round.InputTokens, "completion_tokens": round.OutputTokens}
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		response, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": message}}})
		usageChunk, _ := json.Marshal(map[string]any{"choices": []any{}, "usage": usage})
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", response, usageChunk)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": message}}, "usage": usage})
}

func TestDelegationPilotRejectsUnexpectedProviderActions(t *testing.T) {
	allowed := pilotDeepSeekStage{"use_hand", map[string]any{"hand_id": "assigned", "tool": "exec_command", "confirm": true,
		"args": map[string]any{"command": "cat build-result.txt"}}}
	for _, test := range []struct {
		name, tool, args string
		accept           bool
	}{
		{"fixture read", "use_hand", `{"hand_id":"assigned","tool":"exec_command","confirm":true,"args":{"command":"cat build-result.txt"}}`, true},
		{"wrong Hand", "use_hand", `{"hand_id":"other","tool":"exec_command","confirm":true,"args":{"command":"cat build-result.txt"}}`, false},
		{"different argument", "use_hand", `{"hand_id":"assigned","tool":"exec_command","confirm":true,"args":{"command":"cat other-file.txt"}}`, false},
		{"missing approval", "use_hand", `{"hand_id":"assigned","tool":"exec_command","args":{"command":"cat build-result.txt"}}`, false},
		{"different tool", "read_task_log", `{}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			message := []byte(pilotJSON(t, map[string]any{"tool_calls": []any{map[string]any{"id": "provider-call", "type": "function",
				"function": map[string]string{"name": test.tool, "arguments": test.args}}}}))
			if _, err := validatePilotDeepSeekMessage(message, allowed); (err == nil) != test.accept {
				t.Fatalf("gateway action acceptance = %t, want %t (%v)", err == nil, test.accept, err)
			}
			if _, err := validatePilotDeepSeekMessage(message, pilotDeepSeekStage{}); err == nil {
				t.Fatal("unexpected action admitted after the final read")
			}
		})
	}
}
