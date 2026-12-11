package remoteexec

import (
	"fmt"
	"unicode/utf8"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/security"
)

type runSecretRedaction struct {
	matcher *security.SecretRedactor
	stdout  *security.StreamRedactor
	stderr  *security.StreamRedactor
}

// BindSecretRedactor 在派发前为指定 run 和已认证的 Hand 连接安装输出脱敏器。
func (r *Registry) BindSecretRedactor(runID, handID, connectionID string, matcher *security.SecretRedactor) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	run, err := r.runFromPeerLocked(runID, handID, connectionID)
	if err != nil {
		return err
	}
	if connectionID == "" || run.ConnectionID != connectionID || matcher.MaxPatternLen() == 0 || run.redaction != nil ||
		(run.Status != protocol.RunCreated && run.Status != protocol.RunApproved) ||
		(run.Tool != "exec_command" && run.Tool != "write_stdin") {
		return fmt.Errorf("run %q cannot bind a secret redactor", runID)
	}
	run.redaction = &runSecretRedaction{matcher: matcher, stdout: matcher.NewStream(), stderr: matcher.NewStream()}
	return nil
}

func (r *runSecretRedaction) progress(kind protocol.ProgressKind, data string) string {
	stream := r.stdout
	if kind == protocol.ProgressStderr {
		stream = r.stderr
	}
	data = stream.Write(data)
	end := protocol.MaxRPCProgressChunkBytes
	if len(data) <= end {
		return data
	}
	for !utf8.RuneStart(data[end]) {
		end--
	}
	return data[:end]
}

func (r *runSecretRedaction) result(result *protocol.RPCResult) {
	redact := r.matcher.RedactString
	result.Output = redact(result.Output)
	result.Error = redact(result.Error)
	// Mind 只用已脱敏结果计算进度摘要。
	result.ProgressDigest = ""
	if result.ExecSession != nil && redact(result.ExecSession.ID) != result.ExecSession.ID {
		result.ExecSession = nil
	}
	if len(result.Blocks) == 0 {
		return
	}
	blocks := make([]protocol.ToolResultBlock, 0, len(result.Blocks))
	for _, block := range result.Blocks {
		if block.Kind == protocol.ToolResultBlockArtifact || block.Kind == protocol.ToolResultBlockFileObservation {
			continue
		}
		block.Title = redact(block.Title)
		block.Content = redact(block.Content)
		block.Bytes = len(block.Content)
		if len(block.Warnings) > 0 {
			warnings := make([]string, len(block.Warnings))
			for i, warning := range block.Warnings {
				warnings[i] = redact(warning)
			}
			block.Warnings = warnings
		}
		blocks = append(blocks, block)
	}
	result.Blocks = blocks
}
