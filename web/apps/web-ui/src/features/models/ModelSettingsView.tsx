import { Plus, RefreshCw, X } from "lucide-react";
import { useState } from "react";
import type { FaceModelUpsert, FaceProviderTestResult, FaceProviderUpsert, FaceSDKState } from "@half-pi/face-web-sdk";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { displayText, ready } from "../../sdk/presentation";
import { useOperation } from "../../sdk/useOperation";
import { ModelForm, ProviderForm } from "./ModelSettingsForms";
import { formatContextK } from "./modelPresentation";

type Tab = "models" | "providers";
type Catalog = NonNullable<FaceSDKState["modelCatalog"]>;
const recordClass = "min-w-0 rounded-lg border border-border bg-card p-3 shadow-xs wrap-anywhere";
const actionsClass = "flex flex-wrap items-center gap-1.5";
const emptyClass = "px-2.5 py-2 text-sm text-muted-foreground";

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

  function selectTab(next: Tab) {
    if (tab === next) return;
    setEditing(undefined);
    setTab(next);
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

  return <Dialog open onOpenChange={open => { if (!open) onClose(); }}>
    <DialogContent aria-label={title} aria-describedby={undefined}
      className="flex max-h-[calc(100dvh-24px)] w-[min(740px,calc(100%-24px))] flex-col overflow-hidden rounded-xl p-0 tabular-nums">
      <header className="flex min-h-[52px] shrink-0 items-center gap-1.5 border-b border-border px-4">
        <DialogTitle className="min-w-0 me-auto wrap-anywhere">{title}</DialogTitle>
        <Button variant="ghost" size="icon" aria-label="刷新模型目录" title="刷新模型目录" disabled={disabled}
          onClick={() => void operation.run(sdk.models.refresh)}><RefreshCw size={17} aria-hidden="true" /></Button>
        <Button variant="ghost" size="icon" aria-label="关闭模型配置" title="关闭模型配置" data-initial-focus
          onClick={onClose}><X size={19} aria-hidden="true" /></Button>
      </header>
      <div className="min-h-0 overflow-auto overscroll-contain px-4 pt-3 pb-4 max-sm:px-2.5">
        {catalog && !canManage && <p className="mb-2 rounded-md bg-hp-sidebar px-2.5 py-2 text-hp-text-secondary wrap-anywhere">
          当前身份仅可查看模型目录，修改配置需要 <code>face:models:manage</code> 权限
        </p>}
        {operation.issue && <p className="text-sm text-destructive" role="alert">{operation.issue}</p>}
        <Tabs value={tab} onValueChange={value => selectTab(value as Tab)}>
          <TabsList aria-label="配置类别" className="mb-3">
            <TabsTrigger value="models">模型</TabsTrigger>
            <TabsTrigger value="providers">提供商</TabsTrigger>
          </TabsList>
          <TabsContent value="models" className="gap-2.5 data-[state=active]:grid">
            {!catalog ? <p className={emptyClass}>正在等待模型目录同步…</p> : <>
              {canManage && <div className={actionsClass}>
                {catalog.providers.length ? <Button variant="default" disabled={disabled}
                  aria-expanded={editing?.tab === "models" && editing.id === undefined}
                  onClick={() => setEditing(editing?.tab === "models" && editing.id === undefined ? undefined : { tab: "models" })}>
                  <Plus size={16} aria-hidden="true" />添加模型
                </Button> : <>
                  <p className="text-hp-text-secondary">请先添加提供商</p>
                  <Button variant="default" onClick={() => selectTab("providers")}>前往提供商</Button>
                </>}
              </div>}
              {canManage && editing?.tab === "models" && (!editing.id || editModel) && catalog.providers.length > 0 &&
                <ModelForm key={editing.id ?? ""} model={editModel || undefined} providers={catalog.providers} disabled={disabled}
                  onSave={saveModel} onCancel={() => setEditing(undefined)} />}
              {!catalog.models.length && <p className={emptyClass}>暂无已配置的模型</p>}
              <ul className="grid list-none gap-2" aria-label="模型列表">
                {catalog.models.map(model => <li key={model.id} className={recordClass}>
                  <div className={actionsClass}>
                    <h3 className="text-sm font-semibold">{displayText(model.name)}</h3>
                    {model.is_default && <Badge variant="accent">默认</Badge>}
                    {model.supports_reasoning && <Badge variant="secondary">支持思考</Badge>}
                  </div>
                  <dl className="my-1.5 grid grid-cols-2 gap-x-3 gap-y-0.5 text-xs [&>div]:flex [&>div]:flex-wrap [&>div]:items-baseline [&>div]:gap-x-1.5 [&_dt]:text-muted-foreground">
                    <div><dt>模型 ID</dt><dd><code>{displayText(model.id)}</code></dd></div>
                    <div><dt>提供商</dt><dd>{displayText(model.provider)}</dd></div>
                    <div><dt>上下文</dt><dd>{formatContextK(model.context_window)}</dd></div>
                    <div><dt>最大输出</dt><dd>{model.max_tokens ? model.max_tokens.toLocaleString("zh-CN") : "—"}</dd></div>
                  </dl>
                  {canManage && <div className={actionsClass}>
                    {!model.is_default && <Button variant="quiet" size="sm" disabled={disabled}
                      onClick={() => void operation.run(() => sdk.models.setDefaultModel(model.id))}>设为默认</Button>}
                    <Button variant="quiet" size="sm" disabled={disabled}
                      onClick={() => setEditing({ tab: "models", id: model.id })}>编辑</Button>
                    <Button variant="destructive" size="sm" disabled={disabled || model.is_default}
                      title={model.is_default ? "请先切换默认模型" : undefined}
                      onClick={() => void operation.run(async () => {
                        await sdk.models.deleteModel(model.id);
                        if (editing?.tab === "models" && editing.id === model.id) setEditing(undefined);
                      })}>删除</Button>
                  </div>}
                </li>)}
              </ul>
            </>}
          </TabsContent>
          <TabsContent value="providers" className="gap-2.5 data-[state=active]:grid">
            {!catalog ? <p className={emptyClass}>正在等待模型目录同步…</p> : <>
              {canManage && <div className={actionsClass}>
                <Button variant="default" disabled={disabled}
                  aria-expanded={editing?.tab === "providers" && editing.id === undefined}
                  onClick={() => setEditing(editing?.tab === "providers" && editing.id === undefined ? undefined : { tab: "providers" })}>
                  <Plus size={16} aria-hidden="true" />添加提供商
                </Button>
              </div>}
              {canManage && editing?.tab === "providers" && <ProviderForm key={editing.id ?? ""} provider={editProvider || undefined}
                disabled={disabled} onSave={saveProvider} onCancel={() => setEditing(undefined)} />}
              {!catalog.providers.length && <p className={emptyClass}>暂无已配置的提供商</p>}
              <ul className="grid list-none gap-2" aria-label="提供商列表">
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
          </TabsContent>
        </Tabs>
      </div>
    </DialogContent>
  </Dialog>;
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
  return <li className={recordClass}>
    <div className={actionsClass}>
      <h3 className="text-sm font-semibold">{displayText(provider.name)}</h3>
      <Badge variant="secondary">{provider.adapter}</Badge>
      <Badge variant={provider.api_key_set ? "success" : "secondary"}>
        {provider.api_key_set ? "已设置密钥" : "未设置密钥"}
      </Badge>
    </div>
    <p className="mt-1 mb-2 text-xs text-hp-text-secondary"><code>{displayText(provider.base_url)}</code></p>
    <div className={actionsClass}>
      <Button variant="quiet" size="sm" disabled={disabled || !canManage} onClick={onTest}>测试连通</Button>
      {canManage && <>
        <Button variant="quiet" size="sm" disabled={disabled} onClick={onEdit}>编辑</Button>
        <Button variant="destructive" size="sm" disabled={disabled} onClick={onDelete}>删除</Button>
      </>}
      {probe && <Badge variant={probe.ok ? "success" : "danger"} role="status" className="max-w-full whitespace-normal wrap-anywhere">
        {probe.ok ? `连通正常 · ${probe.latency_ms} ms` : displayText(probe.message)}
      </Badge>}
    </div>
  </li>;
}
