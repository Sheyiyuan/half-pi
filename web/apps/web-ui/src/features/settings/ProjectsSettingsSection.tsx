import { useState } from "react";
import { FaceFeature } from "@half-pi/face-web-sdk";
import { Monitor, Plus } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { listHandWorkspaces, useHiddenDefaultWorkspaces } from "@/features/activity/workspaceModel";
import { useFaceState, useSDK } from "@/sdk/SDKProvider";
import { can, displayText, ready, securityModeLabel, supports } from "@/sdk/presentation";
import { useOperation } from "@/sdk/useOperation";
import { ProjectForm } from "./ProjectForm";

export function ProjectsSettingsSection() {
  const sdk = useSDK();
  const state = useFaceState();
  const operation = useOperation();
  const { hiddenHandIds, hideDefaultWorkspace } = useHiddenDefaultWorkspaces(state);
  const [editing, setEditing] = useState<{ id?: string }>();
  const [deleting, setDeleting] = useState<string>();
  const projectsSupported = supports(state, FaceFeature.Projects);
  const canReadHands = can(state, "face:hands:read");

  if (!projectsSupported && !canReadHands) {
    return <p className="text-sm text-hp-text-secondary">
      当前 Mind 未启用项目管理（projects.v1）。
    </p>;
  }

  const canWrite = can(state, "face:sessions:write");
  const disabled = operation.busy || !ready(state);
  const project = state.projects.find(item => item.id === editing?.id);
  const models = supports(state, FaceFeature.Models) ? state.modelCatalog?.models ?? [] : [];
  const onlineHands = canReadHands
    ? Object.values(state.hands).flatMap(hand => hand?.connected ? [hand.hand_id] : []) : [];
  const defaultWorkspaces = listHandWorkspaces(state, { hiddenHandIds });

  return <div className="grid gap-5">
    {projectsSupported ? <div className="grid gap-3">
      {canWrite && <Button className="justify-self-start" disabled={disabled} onClick={() => {
        setDeleting(undefined);
        setEditing({});
      }}><Plus size={16} aria-hidden="true" />新建项目</Button>}
      {operation.issue && <p className="text-sm text-hp-danger" role="alert">{operation.issue}</p>}
      {canWrite && editing && (!editing.id || project) && <ProjectForm key={editing.id ?? "new"} project={project}
        onlineHands={onlineHands} models={models} disabled={disabled} onCancel={() => setEditing(undefined)}
        onSave={async input => {
          if (await operation.run(() => sdk.projects.upsert(input))) setEditing(undefined);
        }} />}
      {!state.projects.length && <p className="text-sm text-hp-text-secondary">{can(state, "face:sessions:read")
        ? "暂无项目。" : "查看项目需要 face:sessions:read 权限。"}</p>}
      <ul className="grid list-none gap-2" aria-label="项目列表">
        {state.projects.map(item => <li key={item.id} className="grid gap-2 rounded-lg border border-border bg-card p-3 wrap-anywhere">
          <h3 className="font-semibold">{displayText(item.name)}</h3>
          {item.description && <p className="whitespace-pre-wrap text-sm text-hp-text-secondary">{displayText(item.description)}</p>}
          {item.workspaces.length > 0 && <ul aria-label="绑定的工作目录" className="flex list-none flex-wrap gap-1.5">
            {item.workspaces.map((row, index) => <li key={index} className="min-w-0">
              <Badge variant="secondary" className="max-w-full whitespace-normal wrap-anywhere">
                {displayText(row.hand_id)} : {displayText(row.work_dir)}{row.label && ` [${displayText(row.label)}]`}
              </Badge>
            </li>)}
          </ul>}
          <dl className="flex flex-wrap gap-x-4 gap-y-1 text-xs [&>div]:flex [&>div]:gap-1.5 [&_dt]:text-hp-text-secondary">
            <div><dt>默认 Hand</dt><dd>{displayText(item.default_hand_id || "不指定")}</dd></div>
            <div><dt>默认安全模式</dt><dd>{securityModeLabel(item.default_mode)}</dd></div>
            <div><dt>默认模型</dt><dd>{displayText(item.default_model_id || "不指定")}</dd></div>
          </dl>
          {canWrite && (deleting === item.id ?
            <div className="flex flex-wrap items-center gap-2">
              <p className="text-sm text-hp-text-secondary">删除后，已有对话将移至未归类。</p>
              <Button variant="destructive" size="sm" disabled={disabled} onClick={() => void operation.run(async () => {
                await sdk.projects.delete(item.id);
                setDeleting(undefined);
                if (editing?.id === item.id) setEditing(undefined);
              })}>确认删除</Button>
              <Button variant="quiet" size="sm" onClick={() => setDeleting(undefined)}>取消删除</Button>
            </div> :
            <div className="flex gap-1.5">
              <Button variant="quiet" size="sm" disabled={disabled} onClick={() => setEditing({ id: item.id })}>编辑</Button>
              <Button variant="destructive" size="sm" disabled={disabled} onClick={() => setDeleting(item.id)}>删除</Button>
            </div>)}
        </li>)}
      </ul>
    </div> : <p className="text-sm text-hp-text-secondary">
      当前 Mind 未启用项目管理（projects.v1）。
    </p>}

    {canReadHands && <section aria-label="设备默认工作区（自动创建）" className="grid gap-2.5 border-t border-hp-border-subtle pt-4">
      <div className="grid gap-0.5">
        <h3 className="text-sm font-semibold text-foreground">设备默认工作区（自动创建）</h3>
        <p className="text-xs text-hp-text-secondary">
          每台接入的 Hand 自动提供默认工作区，由设备上报信息决定且不可修改。离线默认工作区可手动移除，设备重新上线后将自动恢复。
        </p>
      </div>
      {defaultWorkspaces.length === 0 ? <p className="text-sm text-hp-text-secondary">暂无可见的设备默认工作区。</p> :
        <ul aria-label="设备默认工作区列表" className="grid list-none gap-2 p-0">
          {defaultWorkspaces.map(entry => {
            const safeHand = displayText(entry.handId);
            return <li key={entry.handId}
              className="flex min-w-0 flex-wrap items-center justify-between gap-3 rounded-lg border border-border bg-hp-sidebar/60 p-3 wrap-anywhere">
              <div className="grid min-w-0 flex-1 basis-[14rem] gap-1">
                <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                  <Monitor size={15} className="shrink-0 text-hp-text-secondary" aria-hidden="true" />
                  <strong className="text-sm font-semibold text-foreground">{safeHand}</strong>
                  <Badge variant={entry.online ? "success" : "warning"}>{entry.online ? "在线" : "离线"}</Badge>
                  <Badge variant="secondary">设备默认 · 不可修改</Badge>
                </div>
                <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-xs text-hp-text-secondary">
                  <code className="max-w-full truncate rounded bg-hp-code px-1.5 py-0.5 text-[11.5px] text-hp-text-secondary"
                    title={entry.workDir ?? "默认工作目录"}>
                    {entry.workDir ?? "默认工作目录"}
                  </code>
                  {entry.osArch && <span>{entry.osArch}</span>}
                  {entry.hostname && <span className="text-hp-text-muted">主机 {entry.hostname}</span>}
                </div>
              </div>
              <div className="flex shrink-0 items-center gap-2">
                {entry.online ? (
                  <span className="text-xs text-hp-text-muted">设备在线，不可移除</span>
                ) : (
                  <Button variant="quiet" size="sm" aria-label={`移除默认工作区 ${safeHand}`}
                    onClick={() => hideDefaultWorkspace(entry.handId)}>
                    移除
                  </Button>
                )}
              </div>
            </li>;
          })}
        </ul>}
    </section>}
  </div>;
}
