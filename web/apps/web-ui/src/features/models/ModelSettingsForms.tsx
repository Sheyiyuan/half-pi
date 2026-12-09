import { useId, useRef, useState, type FormEvent } from "react";
import type {
  FaceDiscoveredModel, FaceModelUpsert, FaceProviderAdapter, FaceProviderModelsResult, FaceProviderUpsert,
  FaceReasoningEffort, FaceReasoningLevel, FaceSDKState,
} from "@half-pi/face-web-sdk";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { displayText } from "../../sdk/presentation";
import { formatContextK, parseContextTier, reasoningLabels, reasoningLevels } from "./modelPresentation";

type Catalog = NonNullable<FaceSDKState["modelCatalog"]>;
type OfficialCatalog = NonNullable<Catalog["presets"]>;
const providerAdapters: readonly FaceProviderAdapter[] = ["deepseek", "openai", "anthropic", "gemini"];
const customPreset = "__custom__";
const autoEffort = "__auto__";
const formClass = "min-w-0 rounded-lg border border-border bg-card p-3 shadow-xs";
const gridClass = "my-3 grid grid-cols-2 gap-x-3 gap-y-2.5 max-sm:grid-cols-1";
const fieldClass = "grid min-w-0 content-start gap-1 text-sm";
const wideFieldClass = `${fieldClass} col-span-full`;
const toggleClass = "flex items-center gap-2 text-sm";
const triggerClass = "w-full [&>span:first-child]:truncate";

interface FormProps<T> {
  disabled: boolean;
  onSave: (input: T) => Promise<void>;
  onCancel: () => void;
}

export function ProviderForm({ provider, presets, disabled, onSave, onCancel }: FormProps<Omit<FaceProviderUpsert, "request_id">> & {
  provider?: Catalog["providers"][number];
  presets?: OfficialCatalog;
}) {
  const initialAdapter = provider?.adapter ?? "deepseek";
  const [adapter, setAdapter] = useState<FaceProviderAdapter | "">(initialAdapter === "scripted" ? "" : initialAdapter);
  const officialProviders = presets?.providers ?? [];
  const [baseURL, setBaseURL] = useState(provider?.base_url ??
    officialProviders.find(preset => preset.adapter === initialAdapter)?.base_url ?? "");
  const matchingPreset = officialProviders.find(preset => preset.adapter === adapter && preset.base_url === baseURL.trim());
  const [name, setName] = useState(provider?.name ?? "");
  const [clearKey, setClearKey] = useState(false);
  const [hasKeyInput, setHasKeyInput] = useState(false);
  const keyInput = useRef<HTMLInputElement>(null);
  const fieldId = useId();
  const helpId = `${fieldId}-key-help`;
  const needsKey = provider?.api_key_set && provider.base_url !== baseURL.trim() && !clearKey;
  const missingKey = needsKey && !hasKeyInput;

  function eraseKey() {
    if (keyInput.current) keyInput.current.value = "";
    setHasKeyInput(false);
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const apiKey = clearKey ? undefined : keyInput.current?.value || undefined;
    eraseKey();
    if (disabled || !adapter || (needsKey && !apiKey)) return;
    void onSave({
      name: name.trim(), adapter, base_url: baseURL.trim(),
      ...(apiKey ? { api_key: apiKey } : {}),
      ...(clearKey ? { clear_api_key: true } : {}),
    });
  }

  function changeAdapter(next: FaceProviderAdapter) {
    const preset = officialProviders.find(item => item.adapter === next && item.name === name) ??
      officialProviders.find(item => item.adapter === next);
    if (!baseURL.trim() || (!provider && matchingPreset)) setBaseURL(preset?.base_url ?? "");
    setAdapter(next);
  }

  return <form className={formClass} aria-label={provider ? "编辑提供商" : "添加提供商"} onSubmit={submit}>
    <fieldset className="min-w-0" disabled={disabled}>
      <legend className="font-semibold">{provider ? "编辑提供商" : "添加提供商"}</legend>
      {!provider && officialProviders.length > 0 && <div className="mt-2 flex flex-wrap items-center gap-1.5">
        {officialProviders.map(preset => <Button key={preset.name} variant="quiet" size="sm" onClick={() => {
          setName(preset.name);
          setAdapter(preset.adapter);
          setBaseURL(preset.base_url);
        }}>{displayText(preset.display_name)}</Button>)}
      </div>}
      <div className={gridClass}>
        <div className={fieldClass}>
          <label htmlFor={`${fieldId}-name`}>提供商名称</label>
          <Input id={`${fieldId}-name`} name="name" value={name} onChange={event => setName(event.currentTarget.value)}
            readOnly={Boolean(provider)} required />
        </div>
        <div className={fieldClass}>
          <label htmlFor={`${fieldId}-adapter`}>适配器</label>
          <Select value={adapter} required disabled={disabled} onValueChange={value => changeAdapter(value as FaceProviderAdapter)}>
            <SelectTrigger id={`${fieldId}-adapter`} className={triggerClass}><SelectValue placeholder="选择适配器" /></SelectTrigger>
            <SelectContent>
              {providerAdapters.map(value => <SelectItem key={value} value={value}>{value}</SelectItem>)}
            </SelectContent>
          </Select>
        </div>
        <div className={wideFieldClass}>
          <label htmlFor={`${fieldId}-url`}>API 地址</label>
          <Input id={`${fieldId}-url`} type="text" inputMode="url" value={baseURL}
            onChange={event => setBaseURL(event.currentTarget.value)} required />
        </div>
        <div className={wideFieldClass}>
          <label htmlFor={`${fieldId}-key`}>API 密钥</label>
          <Input id={`${fieldId}-key`} type="password" autoComplete="new-password" ref={keyInput} disabled={disabled || clearKey}
            aria-describedby={helpId} onChange={event => setHasKeyInput(event.currentTarget.value.length > 0)} />
          <div id={helpId} className="text-xs text-muted-foreground">
            <span>密钥仅单向写入 Mind，保存后不可回读</span>
            {matchingPreset?.env_key && <p>环境变量 <code>{displayText(matchingPreset.env_key)}</code></p>}
            {missingKey && <p className="text-hp-warning" role="status">更改提供商地址时需重新填写或清除密钥</p>}
          </div>
        </div>
        {provider?.api_key_set && <div className={`${toggleClass} col-span-full`}>
          <Switch id={`${fieldId}-clear-key`} checked={clearKey} disabled={disabled} onCheckedChange={checked => {
            if (checked) eraseKey();
            setClearKey(checked);
          }} />
          <label htmlFor={`${fieldId}-clear-key`}>清除已保存密钥</label>
        </div>}
      </div>
      <FormActions disabled={!adapter || Boolean(missingKey)} onCancel={onCancel} />
    </fieldset>
  </form>;
}

export function ModelForm({ model, providers, presets, initialDraft, discoveredByProvider, onDiscoverModels, disabled, onSave, onCancel }: FormProps<Omit<FaceModelUpsert, "request_id">> & {
  model?: Catalog["models"][number];
  providers: Catalog["providers"];
  presets?: OfficialCatalog;
  initialDraft?: FaceDiscoveredModel;
  discoveredByProvider?: ReadonlyMap<string, FaceProviderModelsResult>;
  onDiscoverModels?: (providerName: string) => Promise<FaceProviderModelsResult | undefined>;
}) {
  const initial = model ?? initialDraft;
  const [providerName, setProviderName] = useState(initial?.provider ?? providers[0]?.name ?? "");
  const [presetId, setPresetId] = useState("");
  const [id, setId] = useState(initial?.id ?? "");
  const [name, setName] = useState(initial?.name ?? "");
  const [window, setWindow] = useState(model?.context_window.toString() ?? tokenInput(initialDraft?.context_window));
  const [maxTokens, setMaxTokens] = useState(model?.max_tokens.toString() ?? tokenInput(initialDraft?.max_tokens));
  const [tierInput, setTierInput] = useState(initial?.context_window_options?.join(", ") ?? "");
  const [supportsReasoning, setSupportsReasoning] = useState(initial?.supports_reasoning ?? false);
  const [levels, setLevels] = useState<readonly FaceReasoningLevel[]>(initial?.reasoning_levels ?? []);
  const [defaultEffort, setDefaultEffort] = useState<FaceReasoningEffort>(initial?.default_reasoning_effort ?? "");
  const [makeDefault, setMakeDefault] = useState(false);
  const fieldId = useId();
  const tierHelpId = `${fieldId}-tier-help`;

  const selectedProvider = providers.find(provider => provider.name === providerName);
  const canDiscover = Boolean(onDiscoverModels && selectedProvider?.api_key_set);
  const officialModels = presets?.models.filter(item => item.provider === selectedProvider?.adapter || item.provider === providerName) ?? [];
  const officialIDs = new Set(officialModels.map(item => item.id));
  const discovery = discoveredByProvider?.get(providerName);
  const liveModels = discovery?.models.filter(item => !officialIDs.has(item.id)) ?? [];
  const contextWindow = Number(window);
  const tiers = tierInput.trim() ? tierInput.split(/[,，]/).map(parseContextTier) : [];
  const validTiers = tiers.filter((size): size is number => size !== undefined).sort((a, b) => a - b);
  const tierError = tiers.length > 16 ? "最多可填写 16 个档位" :
    validTiers.length !== tiers.length ? "请输入有效档位，例如 64K、272000 或 1.05M，并用逗号分隔" :
    new Set(validTiers).size !== tiers.length ? "上下文档位不能重复" :
    contextWindow > 0 && validTiers.some(size => size > contextWindow) ? "档位不能超过上下文大小" : "";

  function fillPreset(nextId: string) {
    setPresetId(nextId);
    const preset = [...officialModels, ...liveModels].find(item => presetValue(item) === nextId);
    if (!preset) return;
    setId(preset.id);
    setName(preset.name);
    setWindow(tokenInput(preset.context_window));
    setMaxTokens(tokenInput(preset.max_tokens));
    setTierInput((preset.context_window_options ?? []).join(", "));
    setSupportsReasoning(preset.supports_reasoning);
    setLevels(preset.reasoning_levels ?? []);
    setDefaultEffort(preset.default_reasoning_effort ?? "");
  }

  function toggleLevel(level: FaceReasoningLevel, checked: boolean) {
    const next = checked ? [...levels, level] : levels.filter(item => item !== level);
    setLevels(next);
    if (defaultEffort && !next.includes(defaultEffort)) setDefaultEffort("");
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (disabled || !providerName || tierError) return;
    const fields = new FormData(event.currentTarget);
    void onSave({
      id: id.trim(), name: name.trim(), provider: providerName,
      capabilities: model ? [...model.capabilities] : undefined,
      context_window: contextWindow, context_window_options: validTiers,
      max_tokens: Number(maxTokens), temperature: Number(fields.get("temperature")),
      supports_reasoning: supportsReasoning,
      reasoning_levels: supportsReasoning ? [...levels] : undefined,
      default_reasoning_effort: supportsReasoning ? defaultEffort : undefined,
      set_default: makeDefault,
    });
  }

  return <form className={formClass} aria-label={model ? "编辑模型" : "添加模型"} onSubmit={submit}>
    <fieldset className="min-w-0" disabled={disabled}>
      <legend className="font-semibold">{model ? "编辑模型" : "添加模型"}</legend>
      <div className={gridClass}>
        <div className={fieldClass}>
          <label htmlFor={`${fieldId}-provider`}>提供商</label>
          <Select name="provider" value={providerName} required disabled={disabled} onValueChange={value => {
            setProviderName(value);
            setPresetId("");
          }}>
            <SelectTrigger id={`${fieldId}-provider`} className={triggerClass}><SelectValue /></SelectTrigger>
            <SelectContent>
              {providers.map(provider => <SelectItem key={provider.name} value={provider.name}>{displayText(provider.name)}</SelectItem>)}
            </SelectContent>
          </Select>
        </div>
        {!model && (officialModels.length > 0 || canDiscover) && <div className={fieldClass}>
          <label htmlFor={`${fieldId}-preset`}>从预设填充</label>
          <div className="flex flex-wrap items-center gap-1.5">
            <Select value={presetId || customPreset} disabled={disabled} onValueChange={value => fillPreset(value === customPreset ? "" : value)}>
              <SelectTrigger id={`${fieldId}-preset`} className={`${triggerClass} min-w-0 flex-1`}><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value={customPreset}>自定义模型（手动填写）</SelectItem>
                {officialModels.map(preset => <SelectItem key={presetValue(preset)} value={presetValue(preset)}>
                  {displayText(preset.display_name)} · {displayText(preset.id)}
                </SelectItem>)}
                {liveModels.map(preset => <SelectItem key={presetValue(preset)} value={presetValue(preset)}>
                  实时 · {displayText(preset.display_name)} · {displayText(preset.id)}
                </SelectItem>)}
              </SelectContent>
            </Select>
            {onDiscoverModels && <Button variant="quiet" size="sm" disabled={disabled || !canDiscover}
              onClick={() => void onDiscoverModels(providerName)}>从提供商实时拉取</Button>}
          </div>
          {discovery && <Badge variant="secondary" role="status">已实时拉取 {discovery.models.length} 个模型</Badge>}
        </div>}
        <div className={fieldClass}>
          <label htmlFor={`${fieldId}-model-id`}>模型 ID</label>
          <Input id={`${fieldId}-model-id`} name="id" value={id} onChange={event => setId(event.currentTarget.value)} readOnly={Boolean(model)} required />
        </div>
        <div className={fieldClass}>
          <label htmlFor={`${fieldId}-name`}>模型名称</label>
          <Input id={`${fieldId}-name`} name="name" value={name} onChange={event => setName(event.currentTarget.value)} required />
        </div>
        <div className={fieldClass}>
          <label htmlFor={`${fieldId}-window`}>上下文大小</label>
          <Input id={`${fieldId}-window`} type="number" name="context_window" min={0} step={1} value={window}
            onChange={event => setWindow(event.currentTarget.value)} placeholder="0" />
        </div>
        <div className={fieldClass}>
          <label htmlFor={`${fieldId}-max-tokens`}>最大输出 Token</label>
          <Input id={`${fieldId}-max-tokens`} type="number" name="max_tokens" min={0} step={1} value={maxTokens}
            onChange={event => setMaxTokens(event.currentTarget.value)} placeholder="0" />
        </div>
        <div className={wideFieldClass}>
          <label htmlFor={`${fieldId}-tiers`}>上下文上限（Mind 压缩预算）</label>
          <Input id={`${fieldId}-tiers`} placeholder="64K, 128K, 256K, 1M" value={tierInput}
            onChange={event => setTierInput(event.currentTarget.value)} aria-invalid={Boolean(tierError)} aria-describedby={tierHelpId} />
          <div id={tierHelpId} className="flex flex-wrap items-center gap-1.5" aria-live="polite">
            <p className="basis-full text-xs text-hp-text-secondary">Mind 在对话中使用所选档位作为上下文压缩预算。</p>
            {tierError ? <Badge variant="danger" className="max-w-full whitespace-normal">{tierError}</Badge> :
              validTiers.map(size => <Badge variant="secondary" key={size}>{formatContextK(size)}</Badge>)}
          </div>
        </div>
        <div className={fieldClass}>
          <label htmlFor={`${fieldId}-temperature`}>温度</label>
          <Input id={`${fieldId}-temperature`} type="number" name="temperature" min={0} step="any" defaultValue={model?.temperature} placeholder="0" />
        </div>
        <div className={toggleClass}>
          <Switch id={`${fieldId}-reasoning`} checked={supportsReasoning} disabled={disabled} onCheckedChange={setSupportsReasoning} />
          <label htmlFor={`${fieldId}-reasoning`}>支持思考</label>
        </div>
        <div className={toggleClass}>
          <Switch id={`${fieldId}-default`} checked={makeDefault} disabled={disabled} onCheckedChange={setMakeDefault} />
          <label htmlFor={`${fieldId}-default`}>设为默认模型</label>
        </div>
        {supportsReasoning && <>
          <fieldset className="col-span-full flex min-w-0 flex-wrap gap-x-3 gap-y-1 text-sm">
            <legend>思考强度</legend>
            {reasoningLevels.map(level => <div key={level} className={toggleClass}>
              <Switch id={`${fieldId}-level-${level}`} checked={levels.includes(level)} disabled={disabled}
                onCheckedChange={checked => toggleLevel(level, checked)} />
              <label htmlFor={`${fieldId}-level-${level}`}>{reasoningLabels[level]}</label>
            </div>)}
          </fieldset>
          <div className={fieldClass}>
            <label htmlFor={`${fieldId}-effort`}>默认思考强度</label>
            <Select value={defaultEffort || autoEffort} disabled={disabled}
              onValueChange={value => setDefaultEffort(value === autoEffort ? "" : value as FaceReasoningLevel)}>
              <SelectTrigger id={`${fieldId}-effort`} className={triggerClass}><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value={autoEffort}>模型自动</SelectItem>
                {(levels.length ? levels : reasoningLevels).map(level => <SelectItem key={level} value={level}>{reasoningLabels[level]}</SelectItem>)}
              </SelectContent>
            </Select>
          </div>
        </>}
      </div>
      <FormActions onCancel={onCancel} disabled={Boolean(tierError)} />
    </fieldset>
  </form>;
}

function presetValue(preset: Pick<FaceDiscoveredModel, "provider" | "id">) {
  return JSON.stringify([preset.provider, preset.id]);
}

function tokenInput(value = 0) {
  return value > 0 ? String(value) : "";
}

function FormActions({ onCancel, disabled }: { onCancel: () => void; disabled?: boolean }) {
  return <div className="flex flex-wrap items-center gap-1.5">
    <Button type="submit" variant="primary" disabled={disabled}>保存</Button>
    <Button variant="quiet" onClick={onCancel}>取消</Button>
  </div>;
}
