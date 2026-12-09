package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

func (s *Store) migrateLLMModelOptions() error {
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	addedEffort, err := ensureModelColumn(ctx, tx, "default_reasoning_effort", "TEXT NOT NULL DEFAULT ''")
	if err != nil {
		return err
	}
	addedContext, err := ensureModelColumn(ctx, tx, "context_window_options_json", "TEXT NOT NULL DEFAULT '[]'")
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE llm_models SET context_window = 1000000,
		context_window_options_json = CASE
			WHEN CASE WHEN json_valid(context_window_options_json) THEN json(context_window_options_json) END IN ('[]', '[65536,131072,262144,384000]')
			THEN '[65536,131072,262144,512000,1000000]' ELSE context_window_options_json END
		WHERE context_window = 384000 AND
			(lower(id) IN ('deepseek-flash', 'deepseek-v4-flash', 'ds-v4-flash')
			OR lower(name) IN ('deepseek-flash', 'deepseek-v4-flash', 'ds-v4-flash'))`); err != nil {
		return fmt.Errorf("repair DeepSeek Flash context window: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE llm_models SET max_tokens = 393216
		WHERE max_tokens IN (8192, 65536)
		AND provider IN (SELECT name FROM llm_providers WHERE lower(adapter) = 'deepseek')
		AND (lower(id) IN ('ds-v4-flash', 'deepseek-flash', 'deepseek-v4-flash', 'deepseek-v4-pro')
			OR lower(name) IN ('ds-v4-flash', 'deepseek-flash', 'deepseek-v4-flash', 'deepseek-v4-pro'))`); err != nil {
		return fmt.Errorf("repair DeepSeek max_tokens: %w", err)
	}
	if addedEffort || addedContext {
		if err := backfillLLMModelOptions(ctx, tx, addedEffort); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func ensureModelColumn(ctx context.Context, tx *sql.Tx, name, definition string) (bool, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pragma_table_info('llm_models') WHERE name = ?)`, name).Scan(&exists); err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, "ALTER TABLE llm_models ADD COLUMN "+name+" "+definition); err != nil {
		return false, fmt.Errorf("add %s: %w", name, err)
	}
	return true, nil
}

func backfillLLMModelOptions(ctx context.Context, tx *sql.Tx, addedEffort bool) error {
	rows, err := tx.QueryContext(ctx, `SELECT m.id, m.name, p.adapter, m.context_window,
		m.supports_reasoning, m.reasoning_levels_json, m.default_reasoning_effort, m.context_window_options_json
		FROM llm_models m JOIN llm_providers p ON p.name = m.provider
		WHERE (m.supports_reasoning = 0 AND m.reasoning_levels_json = '[]') OR m.context_window_options_json = '[]'`)
	if err != nil {
		return err
	}
	defer rows.Close()

	type update struct {
		id, levels, effort, options string
		supports                    bool
	}
	var updates []update
	for rows.Next() {
		var u update
		var name, adapter string
		var window int
		if err := rows.Scan(&u.id, &name, &adapter, &window, &u.supports, &u.levels, &u.effort, &u.options); err != nil {
			return err
		}
		preset := legacyModelOptions(adapter, u.id, name)
		if len(preset.levels) == 0 {
			continue
		}
		if addedEffort && !u.supports && u.levels == "[]" {
			levels, err := json.Marshal(preset.levels)
			if err != nil {
				return err
			}
			u.supports, u.levels, u.effort = true, string(levels), preset.effort
		}
		if u.options == "[]" {
			tiers := make([]int, 0, len(preset.contexts))
			for _, size := range preset.contexts {
				if window == 0 || size <= window {
					tiers = append(tiers, size)
				}
			}
			options, err := json.Marshal(tiers)
			if err != nil {
				return err
			}
			u.options = string(options)
		}
		updates = append(updates, u)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, u := range updates {
		if _, err := tx.ExecContext(ctx, `UPDATE llm_models SET supports_reasoning = ?, reasoning_levels_json = ?,
			default_reasoning_effort = ?, context_window_options_json = ? WHERE id = ?`,
			u.supports, u.levels, u.effort, u.options, u.id); err != nil {
			return err
		}
	}
	return nil
}

type legacyModelPreset struct {
	levels   []string
	effort   string
	contexts []int
}

// 旧目录只按模型族补齐能力和档位，保留原有上下文上限与输出预算。
func legacyModelOptions(adapter, id, name string) legacyModelPreset {
	id, name = strings.ToLower(id), strings.ToLower(name)
	is := func(prefix string) bool {
		return strings.HasPrefix(name, prefix) || strings.HasPrefix(id, prefix)
	}
	standard := []string{"low", "medium", "high"}
	toggle := []string{"none", "low", "medium", "high"}
	switch {
	case is("deepseek-reasoner"):
		return legacyModelPreset{[]string{"low", "high", "max"}, "high", []int{32768, 65536, 131072}}
	case is("deepseek-flash"), is("deepseek-v4-flash"), is("ds-v4-flash"), is("deepseek-v4-pro"):
		return legacyModelPreset{[]string{"none", "low", "high", "max"}, "high", []int{65536, 131072, 262144, 512000, 1000000}}
	case adapter == "deepseek", is("deepseek-"), is("ds-"):
		return legacyModelPreset{[]string{"none", "low", "high", "max"}, "", []int{32768, 65536, 131072}}
	}
	switch adapter {
	case "openai":
		switch {
		case is("gpt-5.4-mini"):
			return legacyModelPreset{toggle, "medium", []int{64000, 128000, 272000, 400000}}
		case is("gpt-6.2"), is("gpt-6-astra"):
			return legacyModelPreset{[]string{"low", "medium", "high", "xhigh", "max"}, "medium", []int{128000, 272000, 1050000}}
		case is("gpt-6"):
			return legacyModelPreset{[]string{"none", "low", "medium", "high", "xhigh", "max"}, "medium", []int{128000, 272000, 1050000}}
		case is("gpt-5.4"):
			return legacyModelPreset{[]string{"none", "low", "medium", "high", "xhigh"}, "medium", []int{128000, 272000, 1050000}}
		case is("gpt-5.2"), is("gpt-5.3"):
			return legacyModelPreset{[]string{"none", "low", "medium", "high", "xhigh"}, "medium", []int{64000, 128000, 272000, 400000}}
		case is("gpt-5.1"):
			return legacyModelPreset{toggle, "medium", []int{64000, 128000, 272000, 400000}}
		case is("gpt-5"):
			return legacyModelPreset{standard, "medium", []int{64000, 128000, 272000, 400000}}
		case is("o1"), is("o3"), is("o4"):
			return legacyModelPreset{standard, "medium", []int{64000, 128000, 200000}}
		}
	case "anthropic":
		switch {
		case is("claude-opus-5"):
			return legacyModelPreset{[]string{"low", "medium", "high", "xhigh", "max"}, "medium", []int{200000, 1000000}}
		case is("claude-sonnet-5"):
			return legacyModelPreset{[]string{"none", "low", "medium", "high", "max"}, "high", []int{200000, 1000000}}
		case is("claude-haiku-5"):
			return legacyModelPreset{toggle, "medium", []int{200000, 1000000}}
		case is("claude-fable-5"):
			return legacyModelPreset{[]string{"low", "medium", "high", "xhigh", "max"}, "high", []int{200000, 1000000}}
		case is("claude-opus-4-6"):
			return legacyModelPreset{[]string{"none", "low", "medium", "high", "max"}, "high", []int{200000, 1000000}}
		case is("claude-sonnet-4-6"):
			return legacyModelPreset{[]string{"none", "low", "medium", "high", "max"}, "medium", []int{200000, 1000000}}
		case is("claude-3-7"), is("claude-4"), is("claude-sonnet-4"), is("claude-opus-4"):
			return legacyModelPreset{toggle, "", []int{64000, 128000, 200000, 1000000}}
		}
	case "gemini":
		contexts := []int{131072, 262144, 524288, 1048576}
		switch {
		case is("gemini-2.5-flash"):
			return legacyModelPreset{toggle, "medium", contexts}
		case is("gemini-2.5"):
			return legacyModelPreset{standard, "medium", contexts}
		case is("gemini-3"), is("gemini-4"):
			return legacyModelPreset{[]string{"low", "medium", "high", "xhigh"}, "high", contexts}
		}
	}
	return legacyModelPreset{}
}
