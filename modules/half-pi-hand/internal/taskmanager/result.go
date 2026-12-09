package taskmanager

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

func prepareResult(id string, blocks []executor.ResultBlock) (string, string) {
	blocks, _ = executor.StripInternalBlocks(blocks)
	projected := make([]protocol.ToolResultBlock, 0, len(blocks))
	for _, block := range blocks {
		projected = append(projected, protocol.ToolResultBlock{
			Kind: protocol.ToolResultBlockKind(block.Kind), Title: block.Title, Content: block.Content,
			Bytes: len(block.Content), Truncated: block.Truncated, Warnings: block.Warnings,
		})
	}
	if err := protocol.ValidateTaskResultResp(protocol.TaskResultResp{ID: "store", TaskID: id, Blocks: projected}); err != nil {
		return "[]", err.Error()
	}
	encoded, err := json.Marshal(projected)
	if err != nil {
		return "[]", fmt.Sprintf("encode task result: %v", err)
	}
	return string(encoded), ""
}

// ResultBlocks 返回 Hand 权威保留的后台任务结构化结果。
func (m *Manager) ResultBlocks(id string) ([]protocol.ToolResultBlock, error) {
	if !taskIDPattern.MatchString(id) {
		return nil, sql.ErrNoRows
	}
	var encoded []byte
	var retained int
	var resultErr string
	var status protocol.TaskStatus
	err := m.db.QueryRow(`SELECT status, result_blocks, details_retained, result_error FROM tasks WHERE id = ?`, id).
		Scan(&status, &encoded, &retained, &resultErr)
	if err != nil {
		return nil, err
	}
	if !protocol.IsTerminalTaskStatus(status) || retained == 0 || resultErr != "" {
		return nil, ErrResultUnavailable
	}
	var blocks []protocol.ToolResultBlock
	if err := json.Unmarshal(encoded, &blocks); err != nil {
		return nil, fmt.Errorf("decode task result: %w", err)
	}
	if err := protocol.ValidateTaskResultResp(protocol.TaskResultResp{ID: "read", TaskID: id, Blocks: blocks}); err != nil {
		return nil, fmt.Errorf("validate task result: %w", err)
	}
	return blocks, nil
}
