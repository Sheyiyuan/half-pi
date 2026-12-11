import { useCallback, useEffect, useRef, useState } from "react";
import {
  FaceFeature,
  type FaceHandAddResult,
  type FaceHandCredentialSummary,
  type FaceSDKState,
} from "@half-pi/face-web-sdk";
import { AlertTriangle, Check, Copy, KeyRound, Monitor, Plus, RefreshCw, Trash2 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { describeSandbox, SandboxBadge } from "@/features/activity/SandboxBadge";
import { cn } from "@/lib/utils";
import { useFaceState, useSDK } from "@/sdk/SDKProvider";
import { can, displayText, errorMessage, ready, relativeTimestamp, supports } from "@/sdk/presentation";
import { useOperation } from "@/sdk/useOperation";

const DEFAULT_HAND_URL = "grpcs://127.0.0.1:15708";
const HAND_LABEL_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;

type LiveHand = NonNullable<FaceSDKState["hands"][string]>;

interface HandRowItem {
  readonly id?: number;
  readonly label: string;
  readonly createdAt?: string;
  readonly online: boolean;
  readonly live?: LiveHand;
}

function shellArg(value: string): string {
  return /^[A-Za-z0-9._:/@-]+$/.test(value) ? value : `'${value.replaceAll("'", "'\\''")}'`;
}

function formatConfigToml(secret: FaceHandAddResult, fallbackHandUrl?: string): string {
  const url = displayText(secret.hand_url || fallbackHandUrl || DEFAULT_HAND_URL);
  const label = displayText(secret.label);
  const token = displayText(secret.token);
  const appKey = displayText(secret.application_key);
  return [
    "[server]",
    `url = ${JSON.stringify(url)}`,
    `token = ${JSON.stringify(token)}`,
    `application_key = ${JSON.stringify(appKey)}`,
    "",
    "[hand]",
    `id = ${JSON.stringify(label)}`,
  ].join("\n");
}

function formatCliCommand(secret: FaceHandAddResult, fallbackHandUrl?: string): string {
  const url = displayText(secret.hand_url || fallbackHandUrl || DEFAULT_HAND_URL);
  const label = displayText(secret.label);
  const token = displayText(secret.token);
  const appKey = displayText(secret.application_key);
  return [
    "half-pi-hand",
    "--server", shellArg(url),
    "--id", shellArg(label),
    "--token", shellArg(token),
    "--application-key", shellArg(appKey),
  ].join(" ");
}

function formatCreatedTime(iso: string): string {
  const relative = relativeTimestamp(iso);
  const parsed = new Date(iso);
  if (Number.isNaN(parsed.getTime())) return displayText(iso);
  const absolute = parsed.toISOString().slice(0, 16).replace("T", " ") + " UTC";
  return relative ? `${relative} (${absolute})` : absolute;
}

export function HandsSettingsSection() {
  const sdk = useSDK();
  const state = useFaceState();
  const listOp = useOperation();
  const mutateOp = useOperation();
  const detailOp = useOperation();

  const featureSupported = supports(state, FaceFeature.HandsManage);
  const hasManageScope = can(state, "face:hands:manage");
  const canManage = featureSupported && hasManageScope;
  const canReadHands = can(state, "face:hands:read");
  const isReady = ready(state);

  const [credentials, setCredentials] = useState<readonly FaceHandCredentialSummary[]>();
  const [handUrl, setHandUrl] = useState<string>();
  const [labelInput, setLabelInput] = useState("");
  const [labelIssue, setLabelIssue] = useState<string>();
  // Ephemeral one-time secret: held ONLY in React memory, never persisted to Web Storage or SDK state.
  const [createdSecret, setCreatedSecret] = useState<FaceHandAddResult>();
  const [confirmRemoveId, setConfirmRemoveId] = useState<number>();
  const [inspectedLabel, setInspectedLabel] = useState<string>();
  const requestSeq = useRef(0);

  const refreshCredentials = useCallback(async () => {
    if (!canManage || !isReady) return undefined;
    const seq = ++requestSeq.current;
    return listOp.run(async () => {
      const result = await sdk.hands.listCredentials();
      if (seq === requestSeq.current) {
        setCredentials(result.credentials);
        if (result.hand_url) setHandUrl(result.hand_url);
      }
      return result;
    });
  }, [canManage, isReady, listOp, sdk.hands]);

  useEffect(() => {
    if (!canManage) {
      requestSeq.current++;
      setCredentials(undefined);
      setHandUrl(undefined);
      setCreatedSecret(undefined);
      setConfirmRemoveId(undefined);
      return;
    }
    if (!isReady) return;
    let active = true;
    const seq = ++requestSeq.current;
    void listOp.run(async () => {
      const result = await sdk.hands.listCredentials();
      if (active && seq === requestSeq.current) {
        setCredentials(result.credentials);
        if (result.hand_url) setHandUrl(result.hand_url);
      }
      return result;
    });
    return () => { active = false; };
  }, [canManage, isReady, state.connectionGeneration]);

  const busy = listOp.busy || mutateOp.busy;
  const disabled = busy || !isReady;

  const rows: HandRowItem[] = canManage
    ? (credentials ?? []).map(cred => {
        const live = canReadHands ? state.hands[cred.label] : undefined;
        const online = live ? live.connected === true : cred.connected;
        return {
          id: cred.id,
          label: cred.label,
          createdAt: cred.created_at,
          online,
          live,
        };
      })
    : canReadHands
      ? Object.values(state.hands).flatMap(hand => hand ? [{
          label: hand.hand_id,
          online: hand.connected === true,
          live: hand,
        }] : [])
      : [];

  const sortedRows = [...rows].sort((a, b) =>
    Number(b.online) - Number(a.online) || a.label.localeCompare(b.label));

  async function handleAddHand(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setLabelIssue(undefined);
    const trimmed = labelInput.trim();
    if (!trimmed) {
      setLabelIssue("请输入设备名称（Label）。");
      return;
    }
    if (!HAND_LABEL_PATTERN.test(trimmed)) {
      setLabelIssue("设备名称需以字母或数字开头，仅支持字母、数字、点、下划线和连字符（1–64 字符）。");
      return;
    }
    const created = await mutateOp.run(
      () => sdk.hands.add(trimmed),
      code => code === "conflict"
        ? "已存在同名设备（Label 冲突），请更换名称后重试。"
        : code === "invalid_request" || code === "invalid_command"
          ? "设备名称格式无效，请检查后重试。"
          : errorMessage(code),
    );
    if (!created) return;
    setCreatedSecret(created);
    if (created.hand_url) setHandUrl(created.hand_url);
    setLabelInput("");
    setConfirmRemoveId(undefined);
    await refreshCredentials();
  }

  async function handleRemoveHand(id: number, label: string) {
    const removed = await mutateOp.run(() => sdk.hands.remove({ id }));
    if (!removed) return;
    setConfirmRemoveId(undefined);
    if (inspectedLabel === label) setInspectedLabel(undefined);
    if (createdSecret?.id === id) setCreatedSecret(undefined);
    await refreshCredentials();
  }

  async function toggleInspect(label: string) {
    if (inspectedLabel === label) {
      setInspectedLabel(undefined);
      return;
    }
    setInspectedLabel(label);
    if (canReadHands && isReady) {
      await detailOp.run(() => sdk.hands.get(label));
    }
  }

  if (!canManage && !canReadHands) {
    return <p className="text-sm text-hp-text-secondary">
      当前身份没有查看或管理设备的权限（需要 <code>face:hands:read</code> 或 <code>face:hands:manage</code>）。
    </p>;
  }

  const onlineCount = sortedRows.filter(item => item.online).length;

  return <div className="grid min-w-0 gap-4 tabular-nums">
    {!canManage && (
      <p role="note" className="rounded-md border border-hp-border-subtle bg-hp-sidebar px-3 py-2 text-xs text-hp-text-secondary wrap-anywhere">
        {!featureSupported
          ? <>当前 Mind 未启用设备凭据管理（<code>hands_manage.v1</code>），当前仅展示只读设备状态。</>
          : <>当前身份仅可查看已同步设备，添加或移除设备凭据需要 <code>face:hands:manage</code> 权限。</>}
      </p>
    )}

    {canManage && (
      <form aria-label="添加 Hand" onSubmit={event => void handleAddHand(event)}
        className="grid gap-2.5 rounded-lg border border-border bg-card p-3.5 shadow-xs">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="grid gap-0.5">
            <h3 className="text-sm font-semibold text-foreground">添加 Hand 设备</h3>
            <p className="text-xs text-hp-text-secondary">
              为远程或本地执行节点签发独立接入凭据（Token + Application Key）。
            </p>
          </div>
          {handUrl && (
            <Badge variant="secondary" className="max-w-full font-mono text-[11px] whitespace-normal wrap-anywhere">
              Hand gRPC · {displayText(handUrl)}
            </Badge>
          )}
        </div>
        <div className="flex flex-wrap items-start gap-2">
          <div className="min-w-[200px] flex-1">
            <label htmlFor="hp-hand-label-input" className="sr-only">设备名称</label>
            <Input
              id="hp-hand-label-input"
              aria-label="设备名称"
              placeholder="输入设备名称，例如 macbook-pro 或 gpu-node-01"
              value={labelInput}
              disabled={disabled || Boolean(createdSecret)}
              aria-invalid={Boolean(labelIssue) || undefined}
              onChange={event => {
                setLabelInput(event.target.value);
                if (labelIssue) setLabelIssue(undefined);
              }}
            />
          </div>
          <Button type="submit" variant="primary" disabled={disabled || Boolean(createdSecret)}>
            <Plus size={16} aria-hidden="true" />添加 Hand
          </Button>
        </div>
        <p className="text-[11.5px] text-hp-text-muted">
          {createdSecret
            ? "请先保存并关闭下方一次性凭据卡片，再继续添加新设备。"
            : "名称需以字母或数字开头，支持字母、数字、点（.）、下划线（_）与连字符（-），最长 64 字符。"}
        </p>
        {labelIssue && <p className="text-xs text-hp-danger" role="alert">{labelIssue}</p>}
      </form>
    )}

    {createdSecret && (
      <OneTimeCredentialCard
        secret={createdSecret}
        fallbackHandUrl={handUrl}
        onDismiss={() => setCreatedSecret(undefined)}
      />
    )}

    {(listOp.issue || mutateOp.issue) && (
      <p className="text-sm text-hp-danger" role="alert">{mutateOp.issue ?? listOp.issue}</p>
    )}

    <section aria-label="已注册设备" className="grid min-w-0 gap-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="text-sm font-semibold text-foreground">
            {canManage ? "已注册设备凭据" : "已同步设备"}
          </h3>
          {(canManage ? credentials !== undefined : true) && (
            <Badge variant="secondary">
              共 {sortedRows.length} 台 · {onlineCount} 在线
            </Badge>
          )}
        </div>
        {canManage && (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="刷新设备列表"
            title="刷新设备列表"
            disabled={disabled}
            onClick={() => void refreshCredentials()}
          >
            <RefreshCw size={15} className={cn(listOp.busy && "animate-spin")} aria-hidden="true" />
          </Button>
        )}
      </div>

      {canManage && credentials === undefined && listOp.busy ? (
        <p role="status" className="rounded-lg border border-dashed border-hp-border-subtle px-3 py-4 text-sm text-hp-text-secondary">
          正在加载已注册设备…
        </p>
      ) : sortedRows.length === 0 ? (
        <p className="rounded-lg border border-dashed border-hp-border-subtle px-3 py-4 text-sm text-hp-text-secondary">
          {canManage ? "暂无已注册的 Hand 设备。可在上方输入设备名称并生成接入凭据。" : "暂无已同步的 Hand 设备。"}
        </p>
      ) : (
        <ul aria-label="设备列表" className="grid list-none gap-2.5 p-0">
          {sortedRows.map(item => {
            const safeLabel = displayText(item.label);
            const live = item.live;
            const expanded = item.online && inspectedLabel === item.label;
            const confirmingRemove = canManage && item.id !== undefined && confirmRemoveId === item.id;

            return <li key={item.id !== undefined ? `cred-${item.id}` : `hand-${item.label}`}
              className="grid min-w-0 gap-2.5 rounded-lg border border-border bg-card p-3.5 shadow-xs wrap-anywhere">
              <div className="flex min-w-0 flex-wrap items-start justify-between gap-2">
                <div className="grid min-w-0 flex-1 basis-[14rem] gap-1.5">
                  <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                    <Monitor size={15} className={cn("shrink-0", item.online ? "text-hp-accent-text" : "text-hp-text-muted")} aria-hidden="true" />
                    <h4 className="text-sm font-semibold text-foreground">{safeLabel}</h4>
                    <Badge variant={item.online ? "success" : "warning"}>
                      {item.online ? "在线" : "离线"}
                    </Badge>
                    {item.online && live?.sandbox && <SandboxBadge sandbox={live.sandbox} />}
                  </div>

                  <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-hp-text-secondary">
                    {live && (
                      <span>{displayText(`${live.os} / ${live.arch}`)}</span>
                    )}
                    {live?.work_dir && (
                      <code
                        className="max-w-full truncate rounded bg-hp-code px-1.5 py-0.5 font-mono text-[11.5px] text-hp-text-secondary"
                        title={displayText(live.work_dir)}
                      >
                        {displayText(live.work_dir)}
                      </code>
                    )}
                    {item.createdAt && (
                      <time dateTime={item.createdAt} title={displayText(item.createdAt)} className="text-hp-text-muted">
                        创建于 {formatCreatedTime(item.createdAt)}
                      </time>
                    )}
                  </div>
                </div>

                <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                  {item.online && canReadHands && (
                    <Button
                      variant="quiet"
                      size="sm"
                      aria-expanded={expanded}
                      aria-label={`${expanded ? "收起详情" : "查看详情"} ${safeLabel}`}
                      disabled={!isReady || detailOp.busy}
                      onClick={() => void toggleInspect(item.label)}
                    >
                      {expanded ? "收起详情" : "查看详情"}
                    </Button>
                  )}
                  {canManage && item.id !== undefined && !confirmingRemove && (
                    <Button
                      variant="destructive"
                      size="sm"
                      aria-label={`移除 ${safeLabel}`}
                      disabled={disabled}
                      onClick={() => setConfirmRemoveId(item.id)}
                    >
                      <Trash2 size={13.5} aria-hidden="true" />移除
                    </Button>
                  )}
                </div>
              </div>

              {confirmingRemove && item.id !== undefined && (
                <div role="region" aria-label={`确认移除 ${safeLabel}`}
                  className={cn(
                    "flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2 text-xs",
                    item.online
                      ? "border-hp-danger/50 bg-hp-danger-soft text-hp-danger"
                      : "border-border bg-hp-sidebar text-hp-text-secondary",
                  )}>
                  <p className="font-medium">
                    {item.online
                      ? "该设备当前在线，移除后将立即断开连接并撤销凭据"
                      : "确认移除该设备并永久撤销其接入凭据？"}
                  </p>
                  <div className="flex items-center gap-1.5">
                    <Button
                      variant="destructive"
                      size="sm"
                      disabled={disabled}
                      onClick={() => void handleRemoveHand(item.id!, item.label)}
                    >
                      确认移除
                    </Button>
                    <Button
                      variant="quiet"
                      size="sm"
                      disabled={mutateOp.busy}
                      onClick={() => setConfirmRemoveId(undefined)}
                    >
                      取消
                    </Button>
                  </div>
                </div>
              )}

              {expanded && (
                <div className="grid gap-2 border-t border-hp-border-subtle pt-2.5 text-xs">
                  {detailOp.busy && <p role="status" className="text-hp-text-secondary">正在读取设备能力…</p>}
                  {detailOp.issue && <p role="alert" className="text-hp-danger">{detailOp.issue}</p>}
                  <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1">
                    <dt className="text-hp-text-muted">主机名</dt>
                    <dd className="text-foreground">{live?.hostname ? displayText(live.hostname) : "—"}</dd>
                    <dt className="text-hp-text-muted">平台</dt>
                    <dd className="text-foreground">{live ? displayText(`${live.os} / ${live.arch}`) : "—"}</dd>
                    <dt className="text-hp-text-muted">工作目录</dt>
                    <dd className="text-foreground">
                      {live?.work_dir
                        ? <code className="rounded bg-hp-code px-1 py-0.5 font-mono">{displayText(live.work_dir)}</code>
                        : "当前投影未提供"}
                    </dd>
                    {live?.sandbox && <>
                      <dt className="text-hp-text-muted">OS 沙箱</dt>
                      <dd className="text-foreground">{describeSandbox(live.sandbox).detail}</dd>
                    </>}
                  </dl>
                  <div className="grid gap-1">
                    <h5 className="font-semibold text-hp-text-secondary">已公布工具</h5>
                    {live?.tools?.length ? (
                      <ul aria-label={`${safeLabel} 已公布工具`} className="grid list-none gap-1 rounded-md bg-hp-sidebar p-2">
                        {live.tools.map(tool => (
                          <li key={tool.name} className="text-hp-text-secondary">
                            <code className="font-mono font-medium text-foreground">{displayText(tool.name)}</code>
                            {tool.description && <> · {displayText(tool.description)}</>}
                          </li>
                        ))}
                      </ul>
                    ) : (
                      <p className="text-hp-text-muted">暂无可见工具。</p>
                    )}
                  </div>
                </div>
              )}
            </li>;
          })}
        </ul>
      )}
    </section>
  </div>;
}

function OneTimeCredentialCard({
  secret,
  fallbackHandUrl,
  onDismiss,
}: {
  secret: FaceHandAddResult;
  fallbackHandUrl?: string;
  onDismiss: () => void;
}) {
  const safeLabel = displayText(secret.label);
  const safeToken = displayText(secret.token);
  const safeAppKey = displayText(secret.application_key);
  const configToml = formatConfigToml(secret, fallbackHandUrl);
  const cliCommand = formatCliCommand(secret, fallbackHandUrl);

  return <section
    aria-label="一次性设备凭据"
    className="grid min-w-0 gap-3 rounded-lg border border-hp-warning bg-card p-4 shadow-sm"
  >
    <div className="flex flex-wrap items-center gap-2">
      <KeyRound size={16} className="shrink-0 text-hp-warning" aria-hidden="true" />
      <h3 className="text-sm font-semibold text-foreground">
        设备「{safeLabel}」接入凭据已生成
      </h3>
      <Badge variant="warning">一次性秘密</Badge>
    </div>

    <div role="alert" className="flex items-start gap-2 rounded-md bg-hp-warning-soft px-3 py-2 text-xs font-medium text-hp-warning">
      <AlertTriangle size={15} className="mt-0.5 shrink-0" aria-hidden="true" />
      <span>凭据仅展示一次，关闭后无法再次查看，请立即保存。</span>
    </div>

    <div className="grid gap-2.5 text-xs">
      <SecretFieldRow label="Token" copyLabel="复制 Token" value={safeToken} />
      <SecretFieldRow label="Application Key" copyLabel="复制 Application Key" value={safeAppKey} />

      <div className="grid gap-1">
        <div className="flex items-center justify-between gap-2">
          <span className="font-medium text-hp-text-secondary">
            配置文件片段（<code>~/.half-pi/hand/config.toml</code>）
          </span>
          <CopySnippetButton label="复制 config.toml" value={configToml} />
        </div>
        <pre className="m-0 overflow-x-auto rounded-md border border-hp-border-subtle bg-hp-code p-2.5 font-mono text-[11.5px] leading-relaxed text-foreground">
          <code>{configToml}</code>
        </pre>
      </div>

      <div className="grid gap-1">
        <div className="flex items-center justify-between gap-2">
          <span className="font-medium text-hp-text-secondary">CLI 启动命令</span>
          <CopySnippetButton label="复制 CLI 命令" value={cliCommand} />
        </div>
        <pre className="m-0 overflow-x-auto rounded-md border border-hp-border-subtle bg-hp-code p-2.5 font-mono text-[11.5px] leading-relaxed text-foreground">
          <code>{cliCommand}</code>
        </pre>
      </div>
    </div>

    <div className="flex justify-end border-t border-hp-border-subtle pt-2.5">
      <Button variant="primary" size="sm" onClick={onDismiss}>
        我已保存，关闭凭据
      </Button>
    </div>
  </section>;
}

function SecretFieldRow({ label, copyLabel, value }: { label: string; copyLabel: string; value: string }) {
  return <div className="grid gap-1">
    <div className="flex items-center justify-between gap-2">
      <span className="font-medium text-hp-text-secondary">{label}</span>
      <CopySnippetButton label={copyLabel} value={value} />
    </div>
    <code className="block overflow-x-auto rounded-md border border-hp-border-subtle bg-hp-code px-2.5 py-1.5 font-mono text-[12px] text-foreground select-all">
      {value}
    </code>
  </div>;
}

function CopySnippetButton({ label, value }: { label: string; value: string }) {
  const [status, setStatus] = useState<"idle" | "copied" | "failed">("idle");

  function handleCopy() {
    const clipboard = navigator.clipboard;
    if (!clipboard) {
      setStatus("failed");
      return;
    }
    void clipboard.writeText(value).then(
      () => setStatus("copied"),
      () => setStatus("failed"),
    );
  }

  return <span className="inline-flex items-center gap-1.5">
    {status !== "idle" && (
      <span role="status" className={cn("text-[11px]", status === "copied" ? "text-hp-success" : "text-hp-danger")}>
        {status === "copied" ? "已复制" : "无法复制"}
      </span>
    )}
    <Button variant="quiet" size="sm" aria-label={label} onClick={handleCopy} className="h-7 px-2 text-xs">
      {status === "copied" ? <Check size={13} aria-hidden="true" /> : <Copy size={13} aria-hidden="true" />}
      <span>{label}</span>
    </Button>
  </span>;
}
