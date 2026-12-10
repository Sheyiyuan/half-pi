import type { FaceConversationSettingsResult, FaceReasoningEffort, FaceSDKState } from "@half-pi/face-web-sdk";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { displayText } from "../../sdk/presentation";
import { availableReasoningLevels, formatContextK, reasoningLabels } from "../models/modelPresentation";

const defaultSelection = "__default__";
const modelValuePrefix = "model:";
const controlsClass = "flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-xs text-hp-text-secondary";
const pill = "min-h-7 max-w-full gap-1 rounded-full border-transparent bg-hp-sidebar px-2.5 py-0.5 text-xs font-normal text-hp-text-secondary tabular-nums hover:not-disabled:bg-hp-surface-hover hover:not-disabled:text-foreground [&>span]:truncate [&>svg]:size-3.5";
const field = "flex min-w-0 max-w-full items-center gap-1 whitespace-nowrap";

const contextPresets = [32768, 65536, 131072, 262144, 524288, 1048576];
const defaults: FaceConversationSettingsResult = { model_id: "", reasoning_effort: "", context_window: 0 };

export function ComposerModelControls({ catalog, settings = defaults, disabled, onChange, onOpenModels }: {
  catalog: NonNullable<FaceSDKState["modelCatalog"]>;
  settings?: FaceConversationSettingsResult;
  disabled: boolean;
  onChange: (settings: Partial<FaceConversationSettingsResult>) => void;
  onOpenModels: (modelId?: string) => void;
}) {
  if (!catalog.models.length) return <div className={`${controlsClass} px-1`}>
    <span>尚未配置可用模型</span>
    <Button variant="quiet" size="sm" className="min-h-7 rounded-full px-2.5 text-xs text-hp-accent-text" aria-haspopup="dialog" onClick={() => onOpenModels()}>前往模型配置</Button>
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

  return <div className={controlsClass}>
    <div className={field}>
      <Select value={selected ? modelValuePrefix + selected.id : defaultSelection} disabled={disabled}
        onValueChange={value => changeModel(value === defaultSelection ? "" : value.slice(modelValuePrefix.length))}>
        <SelectTrigger className={pill} aria-label="模型"><SelectValue /></SelectTrigger>
        <SelectContent>
          <SelectItem value={defaultSelection}>默认{defaultModel && ` · ${displayText(defaultModel.name)}`}</SelectItem>
          {catalog.models.map(model => <SelectItem key={model.id} value={modelValuePrefix + model.id}>{displayText(model.name)}</SelectItem>)}
        </SelectContent>
      </Select>
    </div>
    {effective?.supports_reasoning && <div className={field}>
      <span className="text-[11px] text-hp-text-muted">思考</span>
      <Select value={compatibleEffort || defaultSelection} disabled={disabled}
        onValueChange={value => onChange({ reasoning_effort: value === defaultSelection ? "" : value as FaceReasoningEffort })}>
        <SelectTrigger className={pill} aria-label="思考强度"><SelectValue /></SelectTrigger>
        <SelectContent>
          <SelectItem value={defaultSelection}>
            默认 ({effective.default_reasoning_effort ? reasoningLabels[effective.default_reasoning_effort] : "模型自动"})
          </SelectItem>
          {levels.map(level => <SelectItem key={level} value={level}>{reasoningLabels[level]}</SelectItem>)}
        </SelectContent>
      </Select>
    </div>}
    {effective && !effective.supports_reasoning && (catalog.can_manage && !disabled ?
      <Button variant="quiet" size="sm" className="min-h-7 rounded-full px-2.5 text-xs" aria-haspopup="dialog"
        onClick={() => onOpenModels(effective.id)}>思考: 未启用</Button> :
      <span className="px-1 text-[11px] text-hp-text-muted">不支持思考</span>)}
    {contextWindow > 0 && <div className={field}>
      <span className="text-[11px] text-hp-text-muted">上下文</span>
      <Select value={String(context)} disabled={disabled} onValueChange={value => onChange({ context_window: Number(value) })}>
        <SelectTrigger className={pill} aria-label="上下文大小"><SelectValue /></SelectTrigger>
        <SelectContent>
          <SelectItem value="0">默认 ({formatContextK(contextWindow)})</SelectItem>
          {contexts.map(size => <SelectItem key={size} value={String(size)}>{formatContextK(size)}</SelectItem>)}
        </SelectContent>
      </Select>
    </div>}
  </div>;
}
