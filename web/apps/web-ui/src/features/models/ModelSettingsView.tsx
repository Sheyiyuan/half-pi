import { Plus, RefreshCw, X } from "lucide-react";
import { useId, useRef, useState, type KeyboardEvent } from "react";
import type { FaceModelUpsert, FaceProviderTestResult, FaceProviderUpsert, FaceSDKState } from "@half-pi/face-web-sdk";
import { FocusTrap } from "../../layouts/FocusTrap";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { displayText, ready } from "../../sdk/presentation";
import { useOperation } from "../../sdk/useOperation";
import { ModelForm, ProviderForm } from "./ModelSettingsForms";
import { formatContextK } from "./modelPresentation";

type Tab = "models" | "providers";
type Catalog = NonNullable<FaceSDKState["modelCatalog"]>;
const tabs = { models: "模型", providers: "提供商" } as const;

export function ModelSettingsView({ onClose, initialEditModelId }: { onClose: () => void; initialEditModelId?: string }) {
  const sdk = useSDK();
  const state = useFaceState();
  const catalog = state.modelCatalog;
  const canManage = catalog?.can_manage === true;
  const operation = useOperation();
  const disabled = operation.busy || !ready(state);
  const [tab, setTab] = useState<Tab>("models");
  const [editing, setEditing] = useState<{ tab: Tab; id?: string } | undefined>(
    initialEditModelId ? { tab: "models", id: initialEditModelId } : undefined,
  );
  const [probes, setProbes] = useState<ReadonlyMap<string, FaceProviderTestResult>>(new Map());
  const tabId = useId();
  const tabButtons = useRef<Partial<Record<Tab, HTMLButtonElement | null>>>({});

  function selectTab(next: Tab) {
    if (tab === next) return;
    setEditing(undefined);
    setTab(next);
  }

  function navigateTabs(event: KeyboardEvent) {
    const key = event.key;
    if (key !== "ArrowLeft" && key !== "ArrowRight" && key !== "Home" && key !== "End") return;
    event.preventDefault();
    const next = key === "Home" ? "models" : key === "End" ? "providers" : tab === "models" ? "providers" : "models";
    selectTab(next);
    tabButtons.current[next]?.focus();
  }

  async function saveModel(input: Omit<FaceModelUpsert, "request_id">) {
    if (await operation.run(() => sdk.models.upsertModel(input))) setEditing(undefined);
  }

  async function saveProvider(input: Omit<FaceProviderUpsert, "request_id">) {
    const saved = await operation.run(() => sdk.models.upsertProvider(input));
    if (saved) {
      forgetProbe(saved.name);
      setEditing(undefined);
    }
  }

  function forgetProbe(name: string) {
    setProbes(previous => {
      const next = new Map(previous);
      next.delete(name);
      return next;
    });
  }

  async function testProvider(name: string) {
    forgetProbe(name);
    const result = await operation.run(() => sdk.models.testProvider(name));
    if (result) setProbes(previous => new Map(previous).set(name, result));
  }

  const title = "模型与提供商配置";
  const editModel = editing?.tab === "models" && catalog?.models.find(item => item.id === editing.id);
  const editProvider = editing?.tab === "providers" && catalog?.providers.find(item => item.name === editing.id);

  return <FocusTrap label={title} onClose={onClose} className="model-settings-dialog">
    <header className="panel-header model-settings-header">
      <h2>{title}</h2>
      <button type="button" className="icon-button" aria-label="刷新模型目录" title="刷新模型目录" disabled={disabled}
        onClick={() => void operation.run(sdk.models.refresh)}><RefreshCw size={17} aria-hidden="true" /></button>
      <button type="button" className="icon-button" aria-label="关闭模型配置" title="关闭模型配置" data-initial-focus
        onClick={onClose}><X size={19} aria-hidden="true" /></button>
    </header>
    <div className="model-settings-scroll">
      {catalog && !canManage && <p className="model-read-only">当前身份仅可查看模型目录，修改配置需要 <code>face:models:manage</code> 权限</p>}
      {operation.issue && <p className="form-error" role="alert">{operation.issue}</p>}
      <div className="activity-tabs model-tabs" role="tablist" aria-label="配置类别" onKeyDown={navigateTabs}>
        {(Object.keys(tabs) as Tab[]).map(item => <button type="button" key={item} role="tab"
          ref={element => { tabButtons.current[item] = element; }}
          aria-selected={item === tab} tabIndex={item === tab ? 0 : -1} id={`${tabId}-${item}`}
          aria-controls={`${tabId}-panel`} onClick={() => selectTab(item)}>{tabs[item]}</button>)}
      </div>
      <div role="tabpanel" id={`${tabId}-panel`} aria-labelledby={`${tabId}-${tab}`} className="model-tab-panel">
        {!catalog ? <p className="panel-empty">正在等待模型目录同步…</p> : tab === "models" ? <>
          {canManage && <div className="model-tab-actions">
            {catalog.providers.length ? <button type="button" className="button" disabled={disabled}
              aria-expanded={editing?.tab === "models" && editing.id === undefined}
              onClick={() => setEditing(editing?.tab === "models" && editing.id === undefined ? undefined : { tab: "models" })}>
              <Plus size={16} aria-hidden="true" />添加模型
            </button> : <><p>请先添加提供商</p><button type="button" className="button" onClick={() => selectTab("providers")}>前往提供商</button></>}
          </div>}
          {canManage && editing?.tab === "models" && (!editing.id || editModel) && catalog.providers.length > 0 &&
            <ModelForm key={editing.id ?? ""} model={editModel || undefined} providers={catalog.providers} disabled={disabled}
              onSave={saveModel} onCancel={() => setEditing(undefined)} />}
          {!catalog.models.length && <p className="panel-empty">暂无已配置的模型</p>}
          <ul className="model-records" aria-label="模型列表">
            {catalog.models.map(model => <li key={model.id} className="model-record">
              <div className="model-record-heading"><h3>{displayText(model.name)}</h3>
                <div className="model-badges">
                  {model.is_default && <span className="model-badge" data-tone="accent">默认</span>}
                  {model.supports_reasoning && <span className="model-badge">支持思考</span>}
                </div>
              </div>
              <dl className="model-record-fields">
                <div><dt>模型 ID</dt><dd><code>{displayText(model.id)}</code></dd></div>
                <div><dt>提供商</dt><dd>{displayText(model.provider)}</dd></div>
                <div><dt>上下文</dt><dd>{formatContextK(model.context_window)}</dd></div>
                <div><dt>最大输出</dt><dd>{model.max_tokens ? model.max_tokens.toLocaleString("zh-CN") : "—"}</dd></div>
              </dl>
              {canManage && <div className="model-record-actions">
                {!model.is_default && <button type="button" className="button quiet" disabled={disabled}
                  onClick={() => void operation.run(() => sdk.models.setDefaultModel(model.id))}>设为默认</button>}
                <button type="button" className="button quiet" disabled={disabled}
                  onClick={() => setEditing({ tab: "models", id: model.id })}>编辑</button>
                <button type="button" className="button quiet model-delete" disabled={disabled || model.is_default}
                  title={model.is_default ? "请先切换默认模型" : undefined}
                  onClick={() => void operation.run(async () => {
                    await sdk.models.deleteModel(model.id);
                    if (editing?.tab === "models" && editing.id === model.id) setEditing(undefined);
                  })}>删除</button>
              </div>}
            </li>)}
          </ul>
        </> : <>
          {canManage && <div className="model-tab-actions">
            <button type="button" className="button" disabled={disabled}
              aria-expanded={editing?.tab === "providers" && editing.id === undefined}
              onClick={() => setEditing(editing?.tab === "providers" && editing.id === undefined ? undefined : { tab: "providers" })}>
              <Plus size={16} aria-hidden="true" />添加提供商
            </button>
          </div>}
          {canManage && editing?.tab === "providers" && <ProviderForm key={editing.id ?? ""} provider={editProvider || undefined}
            disabled={disabled} onSave={saveProvider} onCancel={() => setEditing(undefined)} />}
          {!catalog.providers.length && <p className="panel-empty">暂无已配置的提供商</p>}
          <ul className="model-records" aria-label="提供商列表">
            {catalog.providers.map(provider => <ProviderRecord key={provider.name} provider={provider} canManage={canManage}
              disabled={disabled} probe={probes.get(provider.name)} onTest={() => void testProvider(provider.name)}
              onEdit={() => setEditing({ tab: "providers", id: provider.name })}
              onDelete={() => void operation.run(async () => {
                await sdk.models.deleteProvider(provider.name);
                forgetProbe(provider.name);
                if (editing?.tab === "providers" && editing.id === provider.name) setEditing(undefined);
              })} />)}
          </ul>
        </>}
      </div>
    </div>
  </FocusTrap>;
}

function ProviderRecord({ provider, canManage, disabled, probe, onTest, onEdit, onDelete }: {
  provider: Catalog["providers"][number];
  canManage: boolean;
  disabled: boolean;
  probe?: FaceProviderTestResult;
  onTest: () => void;
  onEdit: () => void;
  onDelete: () => void;
}) {
  return <li className="model-record">
    <div className="model-record-heading"><h3>{displayText(provider.name)}</h3>
      <div className="model-badges">
        <span className="model-badge">{provider.adapter}</span>
        <span className="model-badge" data-tone={provider.api_key_set ? "success" : undefined}>
          {provider.api_key_set ? "已设置密钥" : "未设置密钥"}
        </span>
      </div>
    </div>
    <p className="provider-address"><code>{displayText(provider.base_url)}</code></p>
    <div className="model-record-actions">
      <button type="button" className="button quiet" disabled={disabled || !canManage} onClick={onTest}>测试连通</button>
      {canManage && <>
        <button type="button" className="button quiet" disabled={disabled} onClick={onEdit}>编辑</button>
        <button type="button" className="button quiet model-delete" disabled={disabled} onClick={onDelete}>删除</button>
      </>}
      {probe && <span className="model-badge" role="status" data-tone={probe.ok ? "success" : "error"}>
        {probe.ok ? `连通正常 · ${probe.latency_ms} ms` : displayText(probe.message)}
      </span>}
    </div>
  </li>;
}
