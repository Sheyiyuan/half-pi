import { useState } from "react";
import { FaceFeature } from "@half-pi/face-web-sdk";
import { Plus } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useFaceState, useSDK } from "@/sdk/SDKProvider";
import { can, displayText, ready, securityModeLabel, supports } from "@/sdk/presentation";
import { useOperation } from "@/sdk/useOperation";
import { ProjectForm } from "./ProjectForm";

export function ProjectsSettingsSection() {
  const sdk = useSDK();
  const state = useFaceState();
  const operation = useOperation();
  const [editing, setEditing] = useState<{ id?: string }>();
  const [deleting, setDeleting] = useState<string>();
  if (!supports(state, FaceFeature.Projects)) return <p className="text-sm text-hp-text-secondary">
    当前 Mind 未启用项目管理（projects.v1）。
  </p>;
  const canWrite = can(state, "face:sessions:write");
  const disabled = operation.busy || !ready(state);
  const project = state.projects.find(item => item.id === editing?.id);
  const models = supports(state, FaceFeature.Models) ? state.modelCatalog?.models ?? [] : [];
  const onlineHands = can(state, "face:hands:read")
    ? Object.values(state.hands).flatMap(hand => hand?.connected ? [hand.hand_id] : []) : [];

  return <div className="grid gap-3">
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
  </div>;
}
