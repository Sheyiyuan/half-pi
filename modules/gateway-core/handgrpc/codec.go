package handgrpc

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/handgrpc/internal/wire"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

// 控制消息的字段与进程内类型对应。线上只发送 Protobuf；此处的 JSON
// 用来适配进程内 Envelope，并为工具参数保留精确的数值表示。
func encodeMind(env protocol.Envelope) (*wire.MindMessage, error) {
	switch env.Type {
	case protocol.TypeRPC:
		msg, err := encodeRun(env)
		return &wire.MindMessage{Body: &wire.MindMessage_Run{Run: msg}}, err
	case protocol.TypeRPCCancel:
		msg, err := decodePayload[wire.RunCancel](env)
		return &wire.MindMessage{Body: &wire.MindMessage_RunCancel{RunCancel: msg}}, err
	case protocol.TypeHandInfoReq:
		msg, err := decodePayload[wire.DeviceInfoRequest](env)
		return &wire.MindMessage{Body: &wire.MindMessage_DeviceInfoRequest{DeviceInfoRequest: msg}}, err
	case protocol.TypeTaskStatusReq:
		msg, err := decodePayload[wire.TaskRequest](env)
		return &wire.MindMessage{Body: &wire.MindMessage_TaskStatusRequest{TaskStatusRequest: msg}}, err
	case protocol.TypeTaskLogReq:
		msg, err := decodePayload[wire.TaskLogRequest](env)
		return &wire.MindMessage{Body: &wire.MindMessage_TaskLogRequest{TaskLogRequest: msg}}, err
	case protocol.TypeTaskResultReq:
		msg, err := decodePayload[wire.TaskRequest](env)
		return &wire.MindMessage{Body: &wire.MindMessage_TaskResultRequest{TaskResultRequest: msg}}, err
	case protocol.TypeTaskCancel:
		msg, err := decodePayload[wire.TaskCancel](env)
		return &wire.MindMessage{Body: &wire.MindMessage_TaskCancel{TaskCancel: msg}}, err
	case protocol.TypeError:
		msg, err := decodePayload[wire.RequestError](env)
		return &wire.MindMessage{Body: &wire.MindMessage_Error{Error: msg}}, err
	default:
		return nil, fmt.Errorf("unsupported Mind message type %q", env.Type)
	}
}

func decodeMind(msg *wire.MindMessage) (protocol.Envelope, error) {
	switch body := msg.GetBody().(type) {
	case *wire.MindMessage_Run:
		env, err := decodeRun(body.Run)
		if err != nil {
			clearMindMessageSecrets(msg)
		}
		return env, err
	case *wire.MindMessage_RunCancel:
		return newEnvelope(protocol.TypeRPCCancel, "", body.RunCancel)
	case *wire.MindMessage_DeviceInfoRequest:
		return newEnvelope(protocol.TypeHandInfoReq, body.DeviceInfoRequest.GetId(), body.DeviceInfoRequest)
	case *wire.MindMessage_TaskStatusRequest:
		return newEnvelope(protocol.TypeTaskStatusReq, body.TaskStatusRequest.GetId(), body.TaskStatusRequest)
	case *wire.MindMessage_TaskLogRequest:
		return newEnvelope(protocol.TypeTaskLogReq, body.TaskLogRequest.GetId(), body.TaskLogRequest)
	case *wire.MindMessage_TaskResultRequest:
		return newEnvelope(protocol.TypeTaskResultReq, body.TaskResultRequest.GetId(), body.TaskResultRequest)
	case *wire.MindMessage_TaskCancel:
		return newEnvelope(protocol.TypeTaskCancel, body.TaskCancel.GetId(), body.TaskCancel)
	case *wire.MindMessage_Error:
		return newEnvelope(protocol.TypeError, body.Error.GetMsgId(), body.Error)
	default:
		return protocol.Envelope{}, fmt.Errorf("unexpected Mind stream message")
	}
}

func encodeHand(env protocol.Envelope) (*wire.HandMessage, error) {
	switch env.Type {
	case protocol.TypeRPCAccepted:
		msg, err := decodePayload[wire.RunAccepted](env)
		return &wire.HandMessage{Body: &wire.HandMessage_RunAccepted{RunAccepted: msg}}, err
	case protocol.TypeRPCRejected:
		msg, err := decodePayload[wire.RunRejected](env)
		return &wire.HandMessage{Body: &wire.HandMessage_RunRejected{RunRejected: msg}}, err
	case protocol.TypeRPCProgress:
		msg, err := decodePayload[wire.RunProgress](env)
		return &wire.HandMessage{Body: &wire.HandMessage_RunProgress{RunProgress: msg}}, err
	case protocol.TypeRPCResult:
		msg, err := decodePayload[wire.RunResult](env)
		return &wire.HandMessage{Body: &wire.HandMessage_RunResult{RunResult: msg}}, err
	case protocol.TypeRPCCancelResult:
		msg, err := decodePayload[wire.RunCancelResult](env)
		return &wire.HandMessage{Body: &wire.HandMessage_RunCancelResult{RunCancelResult: msg}}, err
	case protocol.TypeHandInfoResp:
		msg, err := encodeDeviceInfo(env)
		return &wire.HandMessage{Body: &wire.HandMessage_DeviceInfoResult{DeviceInfoResult: msg}}, err
	case protocol.TypeTaskStatusResp:
		msg, err := decodePayload[wire.TaskStatusResult](env)
		return &wire.HandMessage{Body: &wire.HandMessage_TaskStatusResult{TaskStatusResult: msg}}, err
	case protocol.TypeTaskLogResp:
		msg, err := decodePayload[wire.TaskLogResult](env)
		return &wire.HandMessage{Body: &wire.HandMessage_TaskLogResult{TaskLogResult: msg}}, err
	case protocol.TypeTaskResultResp:
		msg, err := decodePayload[wire.TaskResult](env)
		return &wire.HandMessage{Body: &wire.HandMessage_TaskResult{TaskResult: msg}}, err
	case protocol.TypeTaskCancelResult:
		msg, err := decodePayload[wire.TaskCancelResult](env)
		return &wire.HandMessage{Body: &wire.HandMessage_TaskCancelResult{TaskCancelResult: msg}}, err
	case protocol.TypeHandEvent:
		msg, err := decodePayload[wire.HandEvent](env)
		return &wire.HandMessage{Body: &wire.HandMessage_Event{Event: msg}}, err
	case protocol.TypeError:
		msg, err := decodePayload[wire.RequestError](env)
		return &wire.HandMessage{Body: &wire.HandMessage_Error{Error: msg}}, err
	default:
		return nil, fmt.Errorf("unsupported Hand message type %q", env.Type)
	}
}

func decodeHand(msg *wire.HandMessage) (protocol.Envelope, error) {
	switch body := msg.GetBody().(type) {
	case *wire.HandMessage_RunAccepted:
		return newEnvelope(protocol.TypeRPCAccepted, "", body.RunAccepted)
	case *wire.HandMessage_RunRejected:
		return newEnvelope(protocol.TypeRPCRejected, "", body.RunRejected)
	case *wire.HandMessage_RunProgress:
		return newEnvelope(protocol.TypeRPCProgress, "", body.RunProgress)
	case *wire.HandMessage_RunResult:
		return newEnvelope(protocol.TypeRPCResult, "", body.RunResult)
	case *wire.HandMessage_RunCancelResult:
		return newEnvelope(protocol.TypeRPCCancelResult, "", body.RunCancelResult)
	case *wire.HandMessage_DeviceInfoResult:
		return decodeDeviceInfo(body.DeviceInfoResult)
	case *wire.HandMessage_TaskStatusResult:
		return newEnvelope(protocol.TypeTaskStatusResp, body.TaskStatusResult.GetId(), body.TaskStatusResult)
	case *wire.HandMessage_TaskLogResult:
		return decodeTaskLog(body.TaskLogResult)
	case *wire.HandMessage_TaskResult:
		return decodeTaskResult(body.TaskResult)
	case *wire.HandMessage_TaskCancelResult:
		return newEnvelope(protocol.TypeTaskCancelResult, body.TaskCancelResult.GetId(), body.TaskCancelResult)
	case *wire.HandMessage_Event:
		return newEnvelope(protocol.TypeHandEvent, "", body.Event)
	case *wire.HandMessage_Error:
		return newEnvelope(protocol.TypeError, body.Error.GetMsgId(), body.Error)
	default:
		return protocol.Envelope{}, fmt.Errorf("unexpected Hand stream message")
	}
}

func decodeTaskLog(msg *wire.TaskLogResult) (protocol.Envelope, error) {
	data := msg.GetData()
	if data == nil {
		data = []byte{}
	}
	return newEnvelope(protocol.TypeTaskLogResp, msg.GetId(), protocol.TaskLogResp{
		ID: msg.GetId(), TaskID: msg.GetTaskId(), Offset: msg.GetOffset(), NextOffset: msg.GetNextOffset(),
		Data: data, EOF: msg.GetEof(), Truncated: msg.GetTruncated(),
	})
}

func decodeTaskResult(msg *wire.TaskResult) (protocol.Envelope, error) {
	// Protobuf 不区分空列表与缺失字段。成功响应中的 blocks 即使为空也应存在。
	blocks := msg.GetBlocks()
	if blocks == nil {
		blocks = []*wire.ResultBlock{}
	}
	return newEnvelope(protocol.TypeTaskResultResp, msg.GetId(), struct {
		ID     string              `json:"id"`
		TaskID string              `json:"task_id"`
		Blocks []*wire.ResultBlock `json:"blocks"`
	}{ID: msg.GetId(), TaskID: msg.GetTaskId(), Blocks: blocks})
}

func decodePayload[T any](env protocol.Envelope) (*T, error) {
	msg, err := protocol.DecodePayload[*T](&env)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, fmt.Errorf("%s payload must be an object", env.Type)
	}
	return msg, nil
}

func newEnvelope(typ, id string, payload any) (protocol.Envelope, error) {
	env, err := protocol.NewEnvelope(id, typ, payload)
	if err != nil {
		return protocol.Envelope{}, err
	}
	return *env, nil
}

type runPayload struct {
	RunID      string                  `json:"run_id"`
	Tool       string                  `json:"tool"`
	Args       json.RawMessage         `json:"args"`
	DeadlineAt int64                   `json:"deadline_at"`
	Approval   *wire.Approval          `json:"approval,omitempty"`
	Background *wire.BackgroundOptions `json:"background,omitempty"`
}

func encodeRun(env protocol.Envelope) (*wire.Run, error) {
	body, err := decodePayload[runPayload](env)
	if err != nil {
		return nil, err
	}
	if len(body.Args) != 0 && !json.Valid(body.Args) {
		return nil, fmt.Errorf("tool arguments are not valid JSON")
	}
	var secrets []*wire.TransientSecret
	if len(env.TransientSecrets) > 0 {
		secrets = make([]*wire.TransientSecret, 0, len(env.TransientSecrets))
		for _, s := range env.TransientSecrets {
			secrets = append(secrets, &wire.TransientSecret{
				EnvName:    s.EnvName,
				SecretName: s.SecretName,
				Kind:       s.Kind,
				Value:      bytes.Clone(s.Value),
			})
		}
	}
	return &wire.Run{
		RunId: body.RunID, Tool: body.Tool, ArgsJson: body.Args,
		DeadlineAt: body.DeadlineAt, Approval: body.Approval, Background: body.Background,
		TransientSecrets: secrets,
	}, nil
}

func clearMindMessageSecrets(msg *wire.MindMessage) {
	for _, secret := range msg.GetRun().GetTransientSecrets() {
		clear(secret.Value)
		secret.Value = nil
	}
}

func decodeRun(msg *wire.Run) (protocol.Envelope, error) {
	if args := msg.GetArgsJson(); len(args) != 0 && !json.Valid(args) {
		return protocol.Envelope{}, fmt.Errorf("tool arguments are not valid JSON")
	}
	env, err := newEnvelope(protocol.TypeRPC, "", runPayload{
		RunID: msg.GetRunId(), Tool: msg.GetTool(), Args: msg.GetArgsJson(),
		DeadlineAt: msg.GetDeadlineAt(), Approval: msg.GetApproval(), Background: msg.GetBackground(),
	})
	if err != nil {
		return protocol.Envelope{}, err
	}
	if wireSecrets := msg.GetTransientSecrets(); len(wireSecrets) > 0 {
		env.TransientSecrets = make([]protocol.TransientSecret, 0, len(wireSecrets))
		for _, s := range wireSecrets {
			env.TransientSecrets = append(env.TransientSecrets, protocol.TransientSecret{
				EnvName:    s.GetEnvName(),
				SecretName: s.GetSecretName(),
				Kind:       s.GetKind(),
				Value:      s.GetValue(),
			})
		}
	}
	return env, nil
}

func encodeDeviceInfo(env protocol.Envelope) (*wire.DeviceInfoResult, error) {
	msg, err := decodePayload[protocol.HandInfoResp](env)
	if err != nil {
		return nil, err
	}
	result := &wire.DeviceInfoResult{Id: msg.ID, Os: msg.OS, Host: msg.Host, WorkDir: msg.WorkDir}
	for _, tool := range msg.Tools {
		if tool.Parameters == nil {
			return nil, fmt.Errorf("missing parameter schema for tool %q", tool.Name)
		}
		parameters, err := json.Marshal(tool.Parameters)
		if err != nil {
			return nil, fmt.Errorf("encode schema for tool %q: %w", tool.Name, err)
		}
		result.Tools = append(result.Tools, &wire.ToolInfo{
			Name: tool.Name, Description: tool.Description, ParametersJson: parameters,
		})
	}
	return result, nil
}

func decodeDeviceInfo(msg *wire.DeviceInfoResult) (protocol.Envelope, error) {
	result := protocol.HandInfoResp{
		ID: msg.GetId(), OS: msg.GetOs(), Host: msg.GetHost(), WorkDir: msg.GetWorkDir(),
		Tools: make([]protocol.ToolInfo, 0, len(msg.GetTools())),
	}
	for _, tool := range msg.GetTools() {
		parameters, err := jsonObject(tool.GetParametersJson())
		if err != nil {
			return protocol.Envelope{}, fmt.Errorf("invalid tool parameter schema: %w", err)
		}
		result.Tools = append(result.Tools, protocol.ToolInfo{
			Name: tool.GetName(), Description: tool.GetDescription(), Parameters: parameters,
		})
	}
	return newEnvelope(protocol.TypeHandInfoResp, result.ID, result)
}

func jsonObject(raw []byte) (map[string]any, error) {
	value, err := protocol.StrictDecode[map[string]any](raw)
	if err != nil {
		return nil, err
	}
	if value == nil {
		return nil, fmt.Errorf("expected a JSON object")
	}
	return value, nil
}
