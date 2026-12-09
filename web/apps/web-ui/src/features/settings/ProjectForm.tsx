import { useId, useRef, useState, type FormEvent } from "react";
import type { FaceProjectUpsert, FaceProjectWorkspace, FaceSDKState, FaceSecurityMode } from "@half-pi/face-web-sdk";
import { Plus } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { displayText, securityModeLabel, securityModes } from "@/sdk/presentation";

type WorkspaceRow = FaceProjectWorkspace & { key: number };
type ProjectInput = Omit<FaceProjectUpsert, "request_id">;
const field = "grid min-w-0 gap-1 text-sm";
const selectStyle = "min-h-[34px] w-full rounded-md border border-hp-border-strong bg-card px-2 text-card-foreground focus-visible:shadow-[var(--hp-focus-ring)] max-md:min-h-11";

export function ProjectForm({ project, models, onlineHands, disabled, onSave, onCancel }: {
  project?: FaceSDKState["projects"][number];
  models: NonNullable<FaceSDKState["modelCatalog"]>["models"];
  onlineHands: readonly string[];
  disabled: boolean;
  onSave: (project: ProjectInput) => Promise<void>;
  onCancel: () => void;
}) {
  const suggestions = useId();
  const [rows, setRows] = useState<WorkspaceRow[]>(() =>
    project?.workspaces.map((workspace, key) => ({ ...workspace, key })) ?? []);
  const nextKey = useRef(rows.length);
  const [defaultHand, setDefaultHand] = useState(project?.default_hand_id ?? "");
  const [issue, setIssue] = useState<string>();
  const defaultModel = project?.default_model_id ?? "";
  const hands = [...new Set([...rows.map(row => row.hand_id.trim()), ...onlineHands, defaultHand].filter(Boolean))];

  function updateRow(key: number, patch: Partial<FaceProjectWorkspace>) {
    setRows(previous => previous.map(row => row.key === key ? { ...row, ...patch } : row));
    setIssue(undefined);
  }

  function moveRow(index: number, offset: number) {
    const next = [...rows];
    const target = index + offset;
    [next[index], next[target]] = [next[target]!, next[index]!];
    setRows(next);
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (disabled) return;
    const fields = new FormData(event.currentTarget);
    const name = String(fields.get("name") ?? "").trim();
    if (!name) { setIssue("请填写项目名称。"); return; }
    const workspaces = rows.map(row => ({
      hand_id: row.hand_id.trim(),
      work_dir: row.work_dir.trim(),
      label: row.label?.trim() || undefined,
    }));
    if (workspaces.some(row => !row.hand_id || !row.work_dir)) {
      setIssue("请填写每一行的 Hand ID 和工作目录。");
      return;
    }
    if (new Set(workspaces.map(row => JSON.stringify([row.hand_id, row.work_dir]))).size !== workspaces.length) {
      setIssue("同一 Hand 下的工作目录不能重复。");
      return;
    }
    setIssue(undefined);
    void onSave({
      ...(project && { id: project.id }), name,
      description: String(fields.get("description") ?? "").trim(),
      default_hand_id: defaultHand,
      default_mode: (fields.get("mode") ?? "") as FaceSecurityMode | "",
      default_model_id: String(fields.get("model") ?? ""),
      workspaces,
    });
  }

  return <form aria-label={project ? "编辑项目" : "新建项目"} onSubmit={submit} className="rounded-lg border border-border bg-card p-4">
    <fieldset disabled={disabled} className="grid min-w-0 gap-3">
      <legend className="mb-2 font-semibold">{project ? "编辑项目" : "新建项目"}</legend>
      <label className={field}>项目名称<Input name="name" defaultValue={project?.name} required onChange={() => setIssue(undefined)} /></label>
      <label className={field}>项目简介<Textarea name="description" defaultValue={project?.description} rows={2} /></label>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className={field}>默认安全模式
          <select className={selectStyle} name="mode" defaultValue={project?.default_mode ?? ""}>
            <option value="">不指定</option>
            {securityModes.map(mode => <option key={mode} value={mode}>{securityModeLabel(mode)}</option>)}
          </select>
        </label>
        <label className={field}>默认模型
          <select className={selectStyle} name="model" defaultValue={defaultModel}>
            <option value="">不指定</option>
            {defaultModel && !models.some(model => model.id === defaultModel) && <option value={defaultModel}>{displayText(defaultModel)}</option>}
            {models.map(model => <option key={model.id} value={model.id}>{displayText(model.name)}</option>)}
          </select>
        </label>
      </div>
      <div className="grid gap-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h4 className="text-sm font-semibold">工作目录</h4>
          <Button size="sm" onClick={() => {
            const key = nextKey.current++;
            setRows(previous => [...previous, { key, hand_id: "", work_dir: "" }]);
            setIssue(undefined);
          }}><Plus size={15} aria-hidden="true" />添加 Hand 与目录</Button>
        </div>
        <datalist id={suggestions}>
          {onlineHands.map(hand => <option key={hand} value={hand} />)}
        </datalist>
        {rows.map((row, index) => <div key={row.key} role="group" aria-label={`工作目录 ${index + 1}`}
          className="grid min-w-0 gap-2 rounded-md border border-border bg-hp-sidebar p-2.5">
          <div className="grid gap-2 sm:grid-cols-[1fr_1.5fr_1fr]">
            <label className={field}>Hand ID<Input list={suggestions} value={row.hand_id}
              onChange={event => updateRow(row.key, { hand_id: event.currentTarget.value })} required /></label>
            <label className={field}>工作目录<Input value={row.work_dir}
              onChange={event => updateRow(row.key, { work_dir: event.currentTarget.value })} required /></label>
            <label className={field}>标签<Input value={row.label ?? ""}
              onChange={event => updateRow(row.key, { label: event.currentTarget.value })} /></label>
          </div>
          <div className="flex flex-wrap gap-1">
            <Button variant="quiet" size="sm" disabled={index === 0} onClick={() => moveRow(index, -1)}>上移</Button>
            <Button variant="quiet" size="sm" disabled={index === rows.length - 1} onClick={() => moveRow(index, 1)}>下移</Button>
            <Button variant="quiet" size="sm" onClick={() => {
              setRows(previous => previous.filter(item => item.key !== row.key));
              setIssue(undefined);
            }}>移除</Button>
          </div>
        </div>)}
      </div>
      <label className={field}>默认 Hand
        <select className={selectStyle} value={defaultHand} onChange={event => setDefaultHand(event.currentTarget.value)}>
          <option value="">不指定</option>
          {hands.map(hand => <option key={hand} value={hand}>{displayText(hand)}</option>)}
        </select>
      </label>
      {issue && <p className="text-sm text-hp-danger" role="alert">{issue}</p>}
      <div className="flex gap-2">
        <Button variant="primary" type="submit">保存项目</Button>
        <Button variant="quiet" onClick={onCancel}>取消</Button>
      </div>
    </fieldset>
  </form>;
}
