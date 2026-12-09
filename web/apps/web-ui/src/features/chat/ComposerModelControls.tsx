import type { FaceConversationSettingsResult, FaceReasoningEffort, FaceSDKState } from "@half-pi/face-web-sdk";
import { displayText } from "../../sdk/presentation";
import { availableReasoningLevels, formatContextK, reasoningLabels } from "../models/modelPresentation";

const contextPresets = [32768, 65536, 131072, 262144, 524288, 1048576];
const defaults: FaceConversationSettingsResult = { model_id: "", reasoning_effort: "", context_window: 0 };

export function ComposerModelControls({ catalog, settings = defaults, disabled, onChange, onOpenModels }: {
  catalog: NonNullable<FaceSDKState["modelCatalog"]>;
  settings?: FaceConversationSettingsResult;
  disabled: boolean;
  onChange: (settings: Partial<FaceConversationSettingsResult>) => void;
  onOpenModels: (modelId?: string) => void;
}) {
  if (!catalog.models.length) return <div className="composer-controls composer-model-empty">
    <span>尚未配置可用模型</span>
    <button type="button" className="button quiet" aria-haspopup="dialog" onClick={() => onOpenModels()}>前往模型配置</button>
  </div>;

  const modelById = (id: string) => catalog.models.find(model => model.id === id);
  const defaultModel = modelById(catalog.default_model_id);
  const selected = modelById(settings.model_id);
  const effective = selected ?? defaultModel;
  const levels = effective ? availableReasoningLevels(effective) : [];
  const contextWindow = effective?.context_window ?? 0;
  const context = settings.context_window > 0 && settings.context_window < contextWindow ? settings.context_window : 0;
  const configuredContexts = effective?.context_window_options;
  const tiers = configuredContexts?.length ? configuredContexts : contextPresets;
  const contexts = [...new Set([...tiers, context])].filter(size => size > 0 && size < contextWindow).sort((a, b) => a - b);
  const effort = settings.reasoning_effort;
  const compatibleEffort = effort && levels.includes(effort) ? effort : "";

  function changeModel(model_id: string) {
    const next = modelById(model_id) ?? defaultModel;
    const resetEffort = effort && (!next?.supports_reasoning || !availableReasoningLevels(next).includes(effort));
    const resetContext = settings.context_window && (!next?.context_window || settings.context_window >= next.context_window);
    onChange({
      model_id,
      ...(resetEffort ? { reasoning_effort: "" } : {}),
      ...(resetContext ? { context_window: 0 } : {}),
    });
  }

  return <div className="composer-controls">
    <label>模型
      <select aria-label="模型" value={selected?.id ?? ""} disabled={disabled} onChange={event => changeModel(event.currentTarget.value)}>
        <option value="">默认{defaultModel && ` · ${displayText(defaultModel.name)}`}</option>
        {catalog.models.map(model => <option key={model.id} value={model.id}>{displayText(model.name)}</option>)}
      </select>
    </label>
    {effective?.supports_reasoning && <label>思考强度
      <select aria-label="思考强度" value={compatibleEffort} disabled={disabled}
        onChange={event => onChange({ reasoning_effort: event.currentTarget.value as FaceReasoningEffort })}>
        <option value="">默认 ({effective.default_reasoning_effort ? reasoningLabels[effective.default_reasoning_effort] : "模型自动"})</option>
        {levels.map(level => <option key={level} value={level}>{reasoningLabels[level]}</option>)}
      </select>
    </label>}
    {effective && !effective.supports_reasoning && (catalog.can_manage && !disabled ?
      <button type="button" className="button quiet composer-reasoning-settings" aria-haspopup="dialog"
        onClick={() => onOpenModels(effective.id)}>思考: 未启用</button> :
      <span className="composer-reasoning-unavailable">不支持思考</span>)}
    {contextWindow > 0 && <label>上下文
      <select aria-label="上下文大小" value={context} disabled={disabled}
        onChange={event => onChange({ context_window: Number(event.currentTarget.value) })}>
        <option value={0}>默认 ({formatContextK(contextWindow)})</option>
        {contexts.map(size => <option key={size} value={size}>{formatContextK(size)}</option>)}
      </select>
    </label>}
  </div>;
}
