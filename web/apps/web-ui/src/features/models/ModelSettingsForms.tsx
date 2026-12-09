import { useId, useRef, useState, type FormEvent } from "react";
import type {
  FaceModelUpsert, FaceProviderAdapter, FaceProviderUpsert, FaceReasoningEffort, FaceReasoningLevel, FaceSDKState,
} from "@half-pi/face-web-sdk";
import { displayText } from "../../sdk/presentation";
import { formatContextK, parseContextTier, reasoningLabels, reasoningLevels } from "./modelPresentation";

import { modelPresets, providerPresets } from "./modelPresets";

type Catalog = NonNullable<FaceSDKState["modelCatalog"]>;
const adapters = Object.keys(providerPresets) as FaceProviderAdapter[];

interface FormProps<T> {
  disabled: boolean;
  onSave: (input: T) => Promise<void>;
  onCancel: () => void;
}

export function ProviderForm({ provider, disabled, onSave, onCancel }: FormProps<Omit<FaceProviderUpsert, "request_id">> & {
  provider?: Catalog["providers"][number];
}) {
  const [adapter, setAdapter] = useState<FaceProviderAdapter | "">(provider?.adapter === "scripted" ? "" : provider?.adapter ?? "deepseek");
  const [baseURL, setBaseURL] = useState(provider?.base_url ?? providerPresets.deepseek.baseURL);
  const [name, setName] = useState(provider?.name ?? "");
  const [clearKey, setClearKey] = useState(false);
  const [hasKeyInput, setHasKeyInput] = useState(false);
  const keyInput = useRef<HTMLInputElement>(null);
  const helpId = useId();
  const missingKey = provider?.api_key_set && provider.base_url !== baseURL.trim() && !hasKeyInput && !clearKey;

  function eraseKey() {
    if (keyInput.current) keyInput.current.value = "";
    setHasKeyInput(false);
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (disabled || !adapter || missingKey) return;
    const apiKey = clearKey ? undefined : keyInput.current?.value || undefined;
    eraseKey();
    void onSave({
      name: name.trim(), adapter, base_url: baseURL.trim(),
      ...(apiKey ? { api_key: apiKey } : {}),
      ...(clearKey ? { clear_api_key: true } : {}),
    });
  }

  return <form className="model-edit-form" aria-label={provider ? "编辑提供商" : "添加提供商"} onSubmit={submit}>
    <fieldset disabled={disabled}>
      <legend>{provider ? "编辑提供商" : "添加提供商"}</legend>
      {!provider && <div className="model-record-actions">
        {adapters.map(value => <button key={value} type="button" className="button quiet" onClick={() => {
          setName(value);
          setAdapter(value);
          setBaseURL(providerPresets[value].baseURL);
        }}>{providerPresets[value].label}</button>)}
      </div>}
      <div className="model-form-grid">
        <label>提供商名称
          <input name="name" value={name} onChange={event => setName(event.currentTarget.value)} readOnly={Boolean(provider)} required />
        </label>
        <label>适配器
          <select value={adapter} required onChange={event => {
            const next = event.currentTarget.value as FaceProviderAdapter;
            if (!provider && (!baseURL || baseURL === providerPresets[adapter || "deepseek"].baseURL)) setBaseURL(providerPresets[next].baseURL);
            setAdapter(next);
          }}>
            {!adapter && <option value="" disabled>选择适配器</option>}
            {adapters.map(value => <option key={value} value={value}>{value}</option>)}
          </select>
        </label>
        <label className="model-form-wide">API 地址
          <input type="text" inputMode="url" value={baseURL} onChange={event => setBaseURL(event.currentTarget.value)} required />
        </label>
        <label className="model-form-wide">API 密钥
          <input type="password" autoComplete="new-password" ref={keyInput} disabled={clearKey} aria-describedby={helpId}
            onChange={event => setHasKeyInput(event.currentTarget.value.length > 0)} />
        </label>
        <div id={helpId} className="model-field-help model-form-wide">
          <span>密钥仅单向写入 Mind，保存后不可回读</span>
          {missingKey && <p className="model-key-hint" role="status">更改提供商地址时需重新填写或清除密钥</p>}
        </div>
        {provider?.api_key_set && <label className="model-check model-form-wide">
          <input type="checkbox" checked={clearKey} onChange={event => {
            if (event.currentTarget.checked) eraseKey();
            setClearKey(event.currentTarget.checked);
          }} />清除已保存密钥
        </label>}
      </div>
      <FormActions disabled={!adapter || Boolean(missingKey)} onCancel={onCancel} />
    </fieldset>
  </form>;
}

export function ModelForm({ model, providers, disabled, onSave, onCancel }: FormProps<Omit<FaceModelUpsert, "request_id">> & {
  model?: Catalog["models"][number];
  providers: Catalog["providers"];
}) {
  const [providerName, setProviderName] = useState(model?.provider ?? providers[0]?.name ?? "");
  const [presetId, setPresetId] = useState("");
  const [id, setId] = useState(model?.id ?? "");
  const [name, setName] = useState(model?.name ?? "");
  const [window, setWindow] = useState(model?.context_window?.toString() ?? "");
  const [maxTokens, setMaxTokens] = useState(model?.max_tokens?.toString() ?? "");
  const [tierInput, setTierInput] = useState(model?.context_window_options?.join(", ") ?? "");
  const [supportsReasoning, setSupportsReasoning] = useState(model?.supports_reasoning ?? false);
  const [levels, setLevels] = useState<readonly FaceReasoningLevel[]>(model?.reasoning_levels ?? []);
  const [defaultEffort, setDefaultEffort] = useState<FaceReasoningEffort>(model?.default_reasoning_effort ?? "");
  const tierHelpId = useId();

  const adapter = providers.find(provider => provider.name === providerName)?.adapter;
  const presets = adapter && adapter !== "scripted" ? modelPresets[adapter] : [];
  const contextWindow = Number(window);
  const tiers = tierInput.trim() ? tierInput.split(/[,，]/).map(parseContextTier) : [];
  const validTiers = tiers.filter((size): size is number => size !== undefined).sort((a, b) => a - b);
  const tierError = tiers.length > 16 ? "最多可填写 16 个档位" :
    validTiers.length !== tiers.length ? "请输入有效档位，例如 64K、272000 或 1.05M，并用逗号分隔" :
    new Set(validTiers).size !== tiers.length ? "上下文档位不能重复" :
    contextWindow > 0 && validTiers.some(size => size > contextWindow) ? "档位不能超过上下文大小" : "";

  function fillPreset(nextId: string) {
    setPresetId(nextId);
    const preset = presets.find(item => item.id === nextId);
    if (!preset) return;
    setId(preset.id);
    setName(preset.name);
    setWindow(String(preset.context_window));
    setMaxTokens(String(preset.max_tokens));
    setTierInput(preset.context_window_options.join(", "));
    setSupportsReasoning(preset.supports_reasoning);
    setLevels(preset.reasoning_levels);
    setDefaultEffort(preset.default_reasoning_effort);
  }

  function toggleLevel(level: FaceReasoningLevel, checked: boolean) {
    const next = checked ? [...levels, level] : levels.filter(item => item !== level);
    setLevels(next);
    if (defaultEffort && next.length && !next.includes(defaultEffort)) setDefaultEffort("");
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (disabled || tierError) return;
    const fields = new FormData(event.currentTarget);
    void onSave({
      id: id.trim(), name: name.trim(), provider: providerName,
      capabilities: model ? [...model.capabilities] : undefined,
      context_window: contextWindow, context_window_options: validTiers,
      max_tokens: Number(maxTokens), temperature: Number(fields.get("temperature")),
      supports_reasoning: supportsReasoning,
      reasoning_levels: supportsReasoning ? [...levels] : undefined,
      default_reasoning_effort: supportsReasoning ? defaultEffort : undefined,
      set_default: fields.has("set_default"),
    });
  }

  return <form className="model-edit-form" aria-label={model ? "编辑模型" : "添加模型"} onSubmit={submit}>
    <fieldset disabled={disabled}>
      <legend>{model ? "编辑模型" : "添加模型"}</legend>
      <div className="model-form-grid">
        <label>提供商<select name="provider" value={providerName} required onChange={event => {
          setProviderName(event.currentTarget.value);
          setPresetId("");
        }}>
          {providers.map(provider => <option key={provider.name} value={provider.name}>{displayText(provider.name)}</option>)}
        </select></label>
        {!model && <label>从预设填充
          <select value={presetId} onChange={event => fillPreset(event.currentTarget.value)}>
            <option value="">自定义模型（手动填写）</option>
            {presets.map(preset => <option key={preset.id} value={preset.id}>{preset.id}</option>)}
          </select>
        </label>}
        <label>模型 ID<input name="id" value={id} onChange={event => setId(event.currentTarget.value)} readOnly={Boolean(model)} required /></label>
        <label>模型名称<input name="name" value={name} onChange={event => setName(event.currentTarget.value)} required /></label>
        <label>上下文大小<input type="number" name="context_window" min={0} step={1} value={window}
          onChange={event => setWindow(event.currentTarget.value)} placeholder="0" /></label>
        <label>最大输出 Token<input type="number" name="max_tokens" min={0} step={1} value={maxTokens}
          onChange={event => setMaxTokens(event.currentTarget.value)} placeholder="0" /></label>
        <label className="model-form-wide">可选上下文档位
          <input placeholder="64K, 128K, 256K, 384K" value={tierInput} onChange={event => setTierInput(event.currentTarget.value)}
            aria-invalid={Boolean(tierError)} aria-describedby={tierHelpId} />
        </label>
        <div id={tierHelpId} className="model-badges model-form-wide" aria-live="polite">
          {tierError ? <span className="model-badge" data-tone="error">{tierError}</span> :
            validTiers.map(size => <span className="model-badge" key={size}>{formatContextK(size)}</span>)}
        </div>
        <label>温度<input type="number" name="temperature" min={0} step="any" defaultValue={model?.temperature} placeholder="0" /></label>
        <label className="model-check">
          <input type="checkbox" checked={supportsReasoning} onChange={event => setSupportsReasoning(event.currentTarget.checked)} />支持思考
        </label>
        <label className="model-check"><input name="set_default" type="checkbox" />设为默认模型</label>
        {supportsReasoning && <>
          <fieldset className="model-levels model-form-wide">
            <legend>思考强度</legend>
            {reasoningLevels.map(level => <label key={level} className="model-check">
              <input type="checkbox" checked={levels.includes(level)}
                onChange={event => toggleLevel(level, event.currentTarget.checked)} />{reasoningLabels[level]}
            </label>)}
          </fieldset>
          <label>默认思考强度
            <select value={defaultEffort} onChange={event => setDefaultEffort(event.currentTarget.value as FaceReasoningEffort)}>
              <option value="">模型自动</option>
              {(levels.length ? levels : reasoningLevels).map(level => <option key={level} value={level}>{reasoningLabels[level]}</option>)}
            </select>
          </label>
        </>}
      </div>
      <FormActions onCancel={onCancel} disabled={Boolean(tierError)} />
    </fieldset>
  </form>;
}

function FormActions({ onCancel, disabled }: { onCancel: () => void; disabled?: boolean }) {
  return <div className="model-record-actions">
    <button type="submit" className="button primary" disabled={disabled}>保存</button>
    <button type="button" className="button quiet" onClick={onCancel}>取消</button>
  </div>;
}
