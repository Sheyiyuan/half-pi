package taskmanager

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/executor"
)

func (m *Manager) storeResult(id string, blocks []executor.ResultBlock) error {
	projected := make([]protocol.ToolResultBlock, 0, len(blocks))
	for _, block := range blocks {
		projected = append(projected, protocol.ToolResultBlock{
			Kind: protocol.ToolResultBlockKind(block.Kind), Title: block.Title, Content: block.Content,
			Bytes: len(block.Content), Truncated: block.Truncated, Warnings: append([]string(nil), block.Warnings...),
		})
	}
	if err := protocol.ValidateTaskResultResp(protocol.TaskResultResp{ID: "store", TaskID: id, Blocks: projected}); err != nil {
		_, _ = m.db.Exec(`UPDATE tasks SET result_error = ? WHERE id = ?`, err.Error(), id)
		return err
	}
	encoded, err := json.Marshal(projected)
	if err != nil {
		_, _ = m.db.Exec(`UPDATE tasks SET result_error = ? WHERE id = ?`, err.Error(), id)
		return fmt.Errorf("encode task result: %w", err)
	}
	_, err = m.db.Exec(`UPDATE tasks SET result_blocks = ?, result_error = '' WHERE id = ?`, encoded, id)
	if err != nil {
		return fmt.Errorf("store task result: %w", err)
	}
	return nil
}

// ResultBlocks 返回 Hand 权威保留的后台任务结构化结果。
func (m *Manager) ResultBlocks(id string) ([]protocol.ToolResultBlock, error) {
	if !taskIDPattern.MatchString(id) {
		return nil, sql.ErrNoRows
	}
	var encoded []byte
	var retained int
	var resultErr string
	err := m.db.QueryRow(`SELECT result_blocks, details_retained, result_error FROM tasks WHERE id = ?`, id).
		Scan(&encoded, &retained, &resultErr)
	if err != nil {
		return nil, err
	}
	if retained == 0 || resultErr != "" {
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
