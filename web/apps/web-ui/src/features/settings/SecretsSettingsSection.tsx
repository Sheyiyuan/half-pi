import { useCallback, useEffect, useId, useRef, useState, type FormEvent } from "react";
import {
  FaceFeature,
  MAX_FACE_SECRET_VALUE_BYTES,
  MIN_FACE_SECRET_VALUE_BYTES,
  type FaceSecretKind,
  type FaceSecretMeta,
} from "@half-pi/face-web-sdk";
import {
  CheckCircle2,
  Eye,
  EyeOff,
  FileKey2,
  KeyRound,
  Plus,
  RefreshCw,
  RotateCcw,
  ShieldAlert,
  ShieldCheck,
  Terminal,
  Trash2,
  XCircle,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { cn } from "@/lib/utils";
import { useFaceState, useSDK } from "@/sdk/SDKProvider";
import { can, displayText, errorCode, errorMessage, ready, relativeTimestamp, supports } from "@/sdk/presentation";
import { useOperation } from "@/sdk/useOperation";

const SECRET_NAME_PATTERN = /^[a-z][a-z0-9_-]{1,63}$/;
const HAND_LABEL_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const encoder = new TextEncoder();

function utf8Length(value: string): number {
  return encoder.encode(value).byteLength;
}

function formatSecretTime(iso: string): string {
  const relative = relativeTimestamp(iso);
  const parsed = new Date(iso);
  if (Number.isNaN(parsed.getTime())) return displayText(iso);
  const absolute = parsed.toISOString().slice(0, 16).replace("T", " ") + " UTC";
  return relative ? `${relative} (${absolute})` : absolute;
}

type FormMode =
  | { readonly kind: "create" }
  | { readonly kind: "rotate"; readonly target: FaceSecretMeta };

type VerifyOutcome =
  | { readonly status: "matched" }
  | { readonly status: "unmatched" }
  | { readonly status: "error"; readonly message: string };

export function SecretsSettingsSection() {
  const sdk = useSDK();
  const state = useFaceState();
  const listOp = useOperation();
  const mutateOp = useOperation();

  const featureSupported = supports(state, FaceFeature.Secrets);
  const hasManageScope = can(state, "face:secrets:manage");
  const canManage = featureSupported && hasManageScope;
  const canListHandCreds = supports(state, FaceFeature.HandsManage) && can(state, "face:hands:manage");
  const isReady = ready(state);

  const [secrets, setSecrets] = useState<readonly FaceSecretMeta[]>();
  const [registeredHandLabels, setRegisteredHandLabels] = useState<readonly string[]>([]);
  const [formMode, setFormMode] = useState<FormMode>();
  const [verifyingName, setVerifyingName] = useState<string>();
  const [verifyOutcomes, setVerifyOutcomes] = useState<ReadonlyMap<string, VerifyOutcome>>(new Map());
  const [confirmDeleteName, setConfirmDeleteName] = useState<string>();
  const requestSeq = useRef(0);

  const refreshSecrets = useCallback(async () => {
    if (!canManage || !isReady) return undefined;
    const seq = ++requestSeq.current;
    return listOp.run(async () => {
      const result = await sdk.secrets.list();
      if (seq === requestSeq.current) {
        setSecrets(result.secrets);
      }
      return result;
    });
  }, [canManage, isReady, listOp, sdk.secrets]);

  useEffect(() => {
    if (!canManage) {
      requestSeq.current++;
      setSecrets(undefined);
      setRegisteredHandLabels([]);
      setFormMode(undefined);
      setVerifyingName(undefined);
      setVerifyOutcomes(new Map());
      setConfirmDeleteName(undefined);
      return;
    }
    if (!isReady) return;
    let active = true;
    const seq = ++requestSeq.current;
    void listOp.run(async () => {
      const result = await sdk.secrets.list();
      if (active && seq === requestSeq.current) {
        setSecrets(result.secrets);
      }
      return result;
    });
    if (canListHandCreds) {
      void sdk.hands.listCredentials().then(
        res => {
          if (active) setRegisteredHandLabels(res.credentials.map(item => item.label));
        },
        () => {},
      );
    }
    return () => { active = false; };
  }, [canManage, canListHandCreds, isReady, state.connectionGeneration]);

  const busy = listOp.busy || mutateOp.busy;
  const disabled = busy || !isReady;

  const knownHands = [...new Set([
    ...Object.keys(state.hands).filter(id => Boolean(state.hands[id])),
    ...registeredHandLabels,
    ...(secrets ?? []).flatMap(item => item.allowed_hands),
  ])].sort((a, b) => a.localeCompare(b));

  const sortedSecrets = [...(secrets ?? [])].sort((a, b) => a.name.localeCompare(b.name));

  function clearVerifyOutcome(name: string) {
    setVerifyOutcomes(prev => {
      if (!prev.has(name)) return prev;
      const next = new Map(prev);
      next.delete(name);
      return next;
    });
  }

  async function handleDeleteSecret(name: string) {
    const removed = await mutateOp.run(() => sdk.secrets.delete(name));
    if (!removed) return;
    setConfirmDeleteName(undefined);
    if (verifyingName === name) setVerifyingName(undefined);
    clearVerifyOutcome(name);
    if (formMode?.kind === "rotate" && formMode.target.name === name) {
      setFormMode(undefined);
    }
    await refreshSecrets();
  }

  return <div className="grid min-w-0 gap-4 tabular-nums">
    <div role="note" aria-label="密钥保险箱安全边界"
      className="flex items-start gap-2.5 rounded-lg border border-hp-border-subtle bg-hp-sidebar px-3.5 py-2.5 text-xs leading-relaxed text-hp-text-secondary wrap-anywhere">
      <ShieldAlert size={16} className="mt-0.5 shrink-0 text-hp-accent-text" aria-hidden="true" />
      <p className="m-0">
        密钥明文加密存储在 Mind 保险箱，对 AI 上下文与日志不可见，保存后永不回显；高危凭据建议保持「每次调用需人工确认」。
      </p>
    </div>

    {!canManage ? (
      <p role="note" className="rounded-md border border-hp-border-subtle bg-card px-3.5 py-3 text-sm text-hp-text-secondary wrap-anywhere">
        {!featureSupported
          ? <>当前 Mind 未启用密钥保险箱（<code>secrets.v1</code>）。</>
          : <>当前身份没有管理密钥保险箱的权限（需要 <code>face:secrets:manage</code>）。</>}
      </p>
    ) : <>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="text-sm font-semibold text-foreground">已存储密钥</h3>
          {secrets !== undefined && (
            <Badge variant="secondary">共 {sortedSecrets.length} 项</Badge>
          )}
        </div>
        <div className="flex items-center gap-1.5">
          <Button
            variant={formMode?.kind === "create" ? "default" : "primary"}
            size="sm"
            disabled={disabled}
            aria-expanded={formMode?.kind === "create"}
            onClick={() => setFormMode(current => current?.kind === "create" ? undefined : { kind: "create" })}
          >
            <Plus size={15} aria-hidden="true" />新增密钥
          </Button>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="刷新密钥列表"
            title="刷新密钥列表"
            disabled={disabled}
            onClick={() => void refreshSecrets()}
          >
            <RefreshCw size={15} className={cn(listOp.busy && "animate-spin")} aria-hidden="true" />
          </Button>
        </div>
      </div>

      {formMode && (
        <SecretUpsertForm
          key={formMode.kind === "rotate" ? `rotate:${formMode.target.name}:${formMode.target.version}` : "create"}
          rotating={formMode.kind === "rotate" ? formMode.target : undefined}
          knownHands={knownHands}
          disabled={disabled}
          onSave={async input => {
            const saved = await mutateOp.run(
              () => sdk.secrets.upsert(input),
              code => code === "conflict"
                ? "密钥版本发生并发冲突，请刷新列表后重试。"
                : code === "invalid_request" || code === "invalid_command"
                  ? "Mind 拒绝了提交的密钥参数，请检查名称、长度与授权设备。"
                  : errorMessage(code),
            );
            if (!saved) return false;
            clearVerifyOutcome(input.name);
            setFormMode(undefined);
            await refreshSecrets();
            return true;
          }}
          onCancel={() => setFormMode(undefined)}
        />
      )}

      {(listOp.issue || mutateOp.issue) && (
        <p className="text-sm text-hp-danger" role="alert">{mutateOp.issue ?? listOp.issue}</p>
      )}

      {secrets === undefined && listOp.busy ? (
        <p role="status" className="rounded-lg border border-dashed border-hp-border-subtle px-3 py-4 text-sm text-hp-text-secondary">
          正在加载密钥保险箱…
        </p>
      ) : sortedSecrets.length === 0 ? (
        <p className="rounded-lg border border-dashed border-hp-border-subtle px-3 py-4 text-sm text-hp-text-secondary">
          保险箱中暂无已存储的密钥。点击上方「新增密钥」单向加密写入凭据。
        </p>
      ) : (
        <ul aria-label="密钥列表" className="grid list-none gap-2.5 p-0">
          {sortedSecrets.map(secret => {
            const safeName = displayText(secret.name);
            const isVerifying = verifyingName === secret.name;
            const isConfirmingDelete = confirmDeleteName === secret.name;
            const isRotating = formMode?.kind === "rotate" && formMode.target.name === secret.name;
            const outcome = verifyOutcomes.get(secret.name);

            return <li key={secret.id}
              className="grid min-w-0 gap-2.5 rounded-lg border border-border bg-card p-3.5 shadow-xs wrap-anywhere">
              <div className="flex min-w-0 flex-wrap items-start justify-between gap-2">
                <div className="grid min-w-0 flex-1 basis-[16rem] gap-1.5">
                  <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                    <KeyRound size={15} className="shrink-0 text-hp-accent-text" aria-hidden="true" />
                    <h4 className="font-mono text-sm font-semibold text-foreground">{safeName}</h4>
                    <Badge variant="outline" className="font-mono text-[11px]">
                      vault:{safeName}
                    </Badge>
                    <Badge variant="secondary">
                      {secret.kind === "file"
                        ? <><FileKey2 size={11} className="me-1" aria-hidden="true" />临时文件</>
                        : <><Terminal size={11} className="me-1" aria-hidden="true" />环境变量</>}
                    </Badge>
                    <Badge variant={secret.require_confirm ? "accent" : "warning"}>
                      {secret.require_confirm ? "每次需人工确认" : "允许自动审批"}
                    </Badge>
                    <Badge variant="secondary" className="font-mono">
                      v{secret.version}
                    </Badge>
                  </div>

                  <p className={cn("m-0 text-xs", secret.description ? "text-foreground" : "text-hp-text-muted")}>
                    {secret.description ? displayText(secret.description) : "未填写用途说明"}
                  </p>

                  <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-hp-text-secondary">
                    <span className="inline-flex flex-wrap items-center gap-1">
                      <span className="text-hp-text-muted">可用设备：</span>
                      {secret.allowed_hands.length === 0 ? (
                        <span>任意已授权 Hand</span>
                      ) : (
                        secret.allowed_hands.map(hand => (
                          <code key={hand} className="rounded bg-hp-code px-1.5 py-0.5 font-mono text-[11px] text-foreground">
                            {displayText(hand)}
                          </code>
                        ))
                      )}
                    </span>
                    <time dateTime={secret.updated_at} title={displayText(secret.updated_at)} className="text-hp-text-muted">
                      更新于 {formatSecretTime(secret.updated_at)}
                    </time>
                  </div>
                </div>

                <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                  <Button
                    variant={isRotating ? "outline" : "quiet"}
                    size="sm"
                    aria-pressed={isRotating}
                    aria-label={`轮换更新 ${safeName}`}
                    disabled={disabled}
                    onClick={() => setFormMode(isRotating ? undefined : { kind: "rotate", target: secret })}
                  >
                    <RotateCcw size={13.5} aria-hidden="true" />轮换更新
                  </Button>
                  <Button
                    variant={isVerifying ? "outline" : "quiet"}
                    size="sm"
                    aria-expanded={isVerifying}
                    aria-label={`核验 ${safeName}`}
                    disabled={!isReady}
                    onClick={() => {
                      if (isVerifying) {
                        setVerifyingName(undefined);
                      } else {
                        setConfirmDeleteName(undefined);
                        setVerifyingName(secret.name);
                      }
                    }}
                  >
                    <ShieldCheck size={13.5} aria-hidden="true" />核验
                  </Button>
                  {!isConfirmingDelete && (
                    <Button
                      variant="destructive"
                      size="sm"
                      aria-label={`删除 ${safeName}`}
                      disabled={disabled}
                      onClick={() => {
                        setVerifyingName(undefined);
                        setConfirmDeleteName(secret.name);
                      }}
                    >
                      <Trash2 size={13.5} aria-hidden="true" />删除
                    </Button>
                  )}
                </div>
              </div>

              {outcome && !isVerifying && (
                <VerifyOutcomeBanner outcome={outcome} onDismiss={() => clearVerifyOutcome(secret.name)} />
              )}

              {isVerifying && (
                <SecretVerifyInlineForm
                  secretName={secret.name}
                  isReady={isReady}
                  outcome={outcome}
                  onOutcome={next => setVerifyOutcomes(prev => new Map(prev).set(secret.name, next))}
                  onClose={() => setVerifyingName(undefined)}
                />
              )}

              {isConfirmingDelete && (
                <div role="region" aria-label={`确认删除 ${safeName}`}
                  className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-hp-danger/50 bg-hp-danger-soft px-3 py-2 text-xs text-hp-danger">
                  <p className="m-0 font-medium">
                    确认从保险箱永久删除 <code className="font-mono">vault:{safeName}</code>？删除后引用该句柄的命令将无法执行。
                  </p>
                  <div className="flex items-center gap-1.5">
                    <Button
                      variant="destructive"
                      size="sm"
                      disabled={disabled}
                      onClick={() => void handleDeleteSecret(secret.name)}
                    >
                      确认删除
                    </Button>
                    <Button
                      variant="quiet"
                      size="sm"
                      disabled={mutateOp.busy}
                      onClick={() => setConfirmDeleteName(undefined)}
                    >
                      取消
                    </Button>
                  </div>
                </div>
              )}
            </li>;
          })}
        </ul>
      )}
    </>}
  </div>;
}

function SecretUpsertForm({
  rotating,
  knownHands,
  disabled,
  onSave,
  onCancel,
}: {
  rotating?: FaceSecretMeta;
  knownHands: readonly string[];
  disabled: boolean;
  onSave: (input: {
    name: string;
    description?: string;
    kind: FaceSecretKind;
    value: string;
    allowed_hands: string[];
    require_confirm: boolean;
  }) => Promise<boolean>;
  onCancel: () => void;
}) {
  const fieldId = useId();
  const [name, setName] = useState(rotating?.name ?? "");
  const [kind, setKind] = useState<FaceSecretKind>(rotating?.kind ?? "env");
  const [description, setDescription] = useState(rotating?.description ?? "");
  const [selectedHands, setSelectedHands] = useState<readonly string[]>(rotating?.allowed_hands ?? []);
  const [customHand, setCustomHand] = useState("");
  const [requireConfirm, setRequireConfirm] = useState(rotating?.require_confirm ?? true);
  const [showValue, setShowValue] = useState(false);
  const [valueBytes, setValueBytes] = useState(0);
  const [issue, setIssue] = useState<string>();

  // Uncontrolled DOM ref: secret plaintext never enters React state, SDK state, or Web Storage.
  const valueInputRef = useRef<HTMLInputElement>(null);

  const wipeSecretInput = useCallback(() => {
    if (valueInputRef.current) {
      valueInputRef.current.value = "";
    }
    setValueBytes(0);
    setShowValue(false);
  }, []);

  useEffect(() => () => {
    if (valueInputRef.current) {
      valueInputRef.current.value = "";
    }
  }, []);

  const allHandChoices = [...new Set([...knownHands, ...selectedHands])].sort((a, b) => a.localeCompare(b));
  const trimmedName = rotating ? rotating.name : name.trim();

  function toggleHand(handId: string) {
    setSelectedHands(prev =>
      prev.includes(handId) ? prev.filter(item => item !== handId) : [...prev, handId]);
  }

  function handleAddCustomHand() {
    const trimmed = customHand.trim();
    if (!trimmed) return;
    if (!HAND_LABEL_PATTERN.test(trimmed)) {
      setIssue("设备名称需以字母或数字开头，仅支持字母、数字、点、下划线和连字符（1–64 字符）。");
      return;
    }
    if (!selectedHands.includes(trimmed)) {
      setSelectedHands(prev => [...prev, trimmed]);
    }
    setCustomHand("");
    setIssue(undefined);
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setIssue(undefined);

    if (!rotating && !SECRET_NAME_PATTERN.test(trimmedName)) {
      setIssue("密钥名称需匹配 ^[a-z][a-z0-9_-]{1,63}$（以小写字母开头，仅含小写字母、数字、_ 或 -，长度 2–64 字符）。");
      return;
    }

    const trimmedDesc = description.trim();
    if (utf8Length(trimmedDesc) > 1024) {
      setIssue("用途说明不能超过 1024 字节。");
      return;
    }

    const rawValue = valueInputRef.current?.value ?? "";
    const bytes = utf8Length(rawValue);
    if (bytes < MIN_FACE_SECRET_VALUE_BYTES) {
      wipeSecretInput();
      setIssue(`密钥明文至少需要 ${MIN_FACE_SECRET_VALUE_BYTES} 字节（过短的值无法保证安全输出脱敏）。`);
      return;
    }
    if (bytes > MAX_FACE_SECRET_VALUE_BYTES) {
      wipeSecretInput();
      setIssue("密钥明文超过 1 MiB 上限。");
      return;
    }

    // Wipe plaintext from the DOM input immediately upon submission.
    wipeSecretInput();

    await onSave({
      name: trimmedName,
      description: trimmedDesc || undefined,
      kind,
      value: rawValue,
      allowed_hands: [...selectedHands],
      require_confirm: requireConfirm,
    });
  }

  function handleCancel() {
    wipeSecretInput();
    onCancel();
  }

  const formLabel = rotating ? `轮换更新 ${displayText(rotating.name)}` : "新增密钥";
  const valueHelpId = `${fieldId}-value-help`;
  const descHelpId = `${fieldId}-desc-help`;

  return <form
    noValidate
    aria-label={formLabel}
    onSubmit={event => void handleSubmit(event)}
    className="grid min-w-0 gap-3.5 rounded-lg border border-border bg-card p-4 shadow-xs"
  >
    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hp-border-subtle pb-2.5">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="text-sm font-semibold text-foreground">
          {rotating ? `轮换更新密钥 · ${displayText(rotating.name)}` : "新增保险箱密钥"}
        </h3>
        {trimmedName && SECRET_NAME_PATTERN.test(trimmedName) && (
          <Badge variant="outline" className="font-mono text-[11px]">
            vault:{displayText(trimmedName)}
          </Badge>
        )}
      </div>
      {rotating && (
        <Badge variant="secondary" className="font-mono">
          当前 v{rotating.version} → v{rotating.version + 1}
        </Badge>
      )}
    </div>

    <div className="grid gap-3 sm:grid-cols-2">
      <div className="grid content-start gap-1 text-sm">
        <label htmlFor={`${fieldId}-name`} className="font-medium">密钥名称</label>
        <Input
          id={`${fieldId}-name`}
          aria-label="密钥名称"
          className="font-mono"
          placeholder="例如 github_token 或 deploy-ssh-key"
          value={rotating ? rotating.name : name}
          readOnly={Boolean(rotating)}
          disabled={disabled}
          pattern="^[a-z][a-z0-9_-]{1,63}$"
          autoComplete="off"
          spellCheck={false}
          onChange={event => {
            if (rotating) return;
            setName(event.currentTarget.value);
            if (issue) setIssue(undefined);
          }}
        />
        <p className="m-0 text-[11.5px] text-hp-text-muted">
          {rotating
            ? "轮换更新保持句柄名称不变，保存后版本号自动递增。"
            : "小写字母开头，仅含 a-z、0-9、_ 与 -（2–64 字符）。"}
        </p>
      </div>

      <div className="grid content-start gap-1 text-sm">
        <span className="font-medium" id={`${fieldId}-kind-label`}>密钥类型</span>
        <div role="group" aria-labelledby={`${fieldId}-kind-label`} className="grid grid-cols-2 gap-1.5">
          <Button
            variant={kind === "env" ? "outline" : "default"}
            size="sm"
            disabled={disabled}
            aria-pressed={kind === "env"}
            className="justify-start aria-pressed:border-hp-accent aria-pressed:bg-hp-accent-soft"
            onClick={() => setKind("env")}
          >
            <Terminal size={14} aria-hidden="true" />环境变量
          </Button>
          <Button
            variant={kind === "file" ? "outline" : "default"}
            size="sm"
            disabled={disabled}
            aria-pressed={kind === "file"}
            className="justify-start aria-pressed:border-hp-accent aria-pressed:bg-hp-accent-soft"
            onClick={() => setKind("file")}
          >
            <FileKey2 size={14} aria-hidden="true" />临时文件
          </Button>
        </div>
        <p className="m-0 text-[11.5px] text-hp-text-muted">
          {kind === "env"
            ? "直接注入单次命令子进程环境变量，双向脱敏输出。"
            : "执行期写入受限 0600 临时文件并注入路径变量，退出即覆写销毁。"}
        </p>
      </div>

      <div className="col-span-full grid content-start gap-1 text-sm">
        <label htmlFor={`${fieldId}-desc`} className="font-medium">用途说明</label>
        <Input
          id={`${fieldId}-desc`}
          aria-label="用途说明"
          aria-describedby={descHelpId}
          placeholder="例如：GitHub CLI 与发布流水线访问令牌"
          value={description}
          disabled={disabled}
          onChange={event => {
            setDescription(event.currentTarget.value);
            if (issue) setIssue(undefined);
          }}
        />
        <p id={descHelpId} className="m-0 text-[11.5px] text-hp-text-muted">
          展示给人类管理员与 AI 用于判断适用场景；请勿在用途说明中填写任何密钥明文。
        </p>
      </div>

      <div className="col-span-full grid content-start gap-1 text-sm">
        <label htmlFor={`${fieldId}-value`} className="font-medium">
          {rotating ? "新密钥明文" : "密钥明文"}
        </label>
        <div className="flex items-center gap-1.5">
          <Input
            id={`${fieldId}-value`}
            ref={valueInputRef}
            aria-label="密钥明文"
            aria-describedby={valueHelpId}
            type={showValue ? "text" : "password"}
            className="font-mono"
            placeholder="输入密钥值（至少 6 字节，保存后永不回显）"
            disabled={disabled}
            autoComplete="new-password"
            spellCheck={false}
            onChange={event => {
              setValueBytes(utf8Length(event.currentTarget.value));
              if (issue) setIssue(undefined);
            }}
          />
          <Button
            variant="default"
            size="icon"
            disabled={disabled}
            aria-label={showValue ? "隐藏密钥明文" : "显示密钥明文"}
            title={showValue ? "隐藏密钥明文" : "显示密钥明文"}
            aria-pressed={showValue}
            onClick={() => setShowValue(v => !v)}
          >
            {showValue ? <EyeOff size={16} aria-hidden="true" /> : <Eye size={16} aria-hidden="true" />}
          </Button>
        </div>
        <p id={valueHelpId} className={cn(
          "m-0 text-[11.5px]",
          valueBytes > 0 && valueBytes < MIN_FACE_SECRET_VALUE_BYTES ? "text-hp-warning" : "text-hp-text-muted",
        )}>
          单向加密写入，至少 {MIN_FACE_SECRET_VALUE_BYTES} 字节
          {valueBytes > 0 ? `（当前 ${valueBytes} 字节）` : ""}
          ；提交或取消后立即从浏览器内存清空。
        </p>
      </div>

      <div className="col-span-full grid content-start gap-1.5 text-sm">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="font-medium">允许使用的 Hand 设备</span>
          <div className="flex items-center gap-1.5">
            <Badge variant="secondary">
              {selectedHands.length === 0 ? "任意已授权 Hand" : `仅限 ${selectedHands.length} 台指定设备`}
            </Badge>
            {selectedHands.length > 0 && (
              <Button variant="quiet" size="sm" disabled={disabled} onClick={() => setSelectedHands([])}>
                允许全部设备
              </Button>
            )}
          </div>
        </div>

        {allHandChoices.length > 0 && (
          <div role="group" aria-label="可选 Hand 设备" className="flex flex-wrap gap-1.5">
            {allHandChoices.map(handId => {
              const checked = selectedHands.includes(handId);
              return <Button
                key={handId}
                variant={checked ? "outline" : "default"}
                size="sm"
                disabled={disabled}
                aria-pressed={checked}
                className="font-mono text-xs aria-pressed:border-hp-accent aria-pressed:bg-hp-accent-soft"
                onClick={() => toggleHand(handId)}
              >
                {displayText(handId)}
              </Button>;
            })}
          </div>
        )}

        <div className="flex flex-wrap items-center gap-1.5">
          <Input
            id={`${fieldId}-custom-hand`}
            aria-label="自定义允许的 Hand ID"
            placeholder="输入指定 Hand ID（留空则不限制设备）"
            className="max-w-xs font-mono text-xs"
            value={customHand}
            disabled={disabled}
            onKeyDown={event => {
              if (event.key === "Enter") {
                event.preventDefault();
                handleAddCustomHand();
              }
            }}
            onChange={event => {
              setCustomHand(event.currentTarget.value);
              if (issue) setIssue(undefined);
            }}
          />
          <Button variant="default" size="sm" disabled={disabled || !customHand.trim()} onClick={handleAddCustomHand}>
            添加设备限制
          </Button>
        </div>
      </div>

      <div className="col-span-full flex items-start gap-2.5 rounded-md border border-hp-border-subtle bg-hp-sidebar p-2.5 text-sm">
        <Switch
          id={`${fieldId}-confirm`}
          checked={requireConfirm}
          disabled={disabled}
          onCheckedChange={setRequireConfirm}
        />
        <div className="grid gap-0.5">
          <label htmlFor={`${fieldId}-confirm`} className="cursor-pointer font-medium">
            每次调用需人工确认
          </label>
          <p className="m-0 text-xs text-hp-text-secondary">
            {requireConfirm
              ? "即使对话处于标准或 AI 复核模式，注入此密钥的命令仍强制弹窗由你确认。"
              : "允许按会话安全策略自动或由 AI Reviewer 审批（命中环境变量打印/外带特征时仍会升级为人工确认）。"}
          </p>
        </div>
      </div>
    </div>

    {issue && <p className="m-0 text-xs text-hp-danger" role="alert">{issue}</p>}

    <div className="flex flex-wrap items-center gap-1.5 pt-1">
      <Button type="submit" variant="primary" disabled={disabled}>
        {rotating ? "保存新密钥" : "保存密钥"}
      </Button>
      <Button variant="quiet" disabled={disabled} onClick={handleCancel}>
        取消
      </Button>
    </div>
  </form>;
}

function SecretVerifyInlineForm({
  secretName,
  isReady,
  outcome,
  onOutcome,
  onClose,
}: {
  secretName: string;
  isReady: boolean;
  outcome?: VerifyOutcome;
  onOutcome: (outcome: VerifyOutcome) => void;
  onClose: () => void;
}) {
  const sdk = useSDK();
  const fieldId = useId();
  const [busy, setBusy] = useState(false);
  const [showCandidate, setShowCandidate] = useState(false);
  const [localIssue, setLocalIssue] = useState<string>();
  const candidateRef = useRef<HTMLInputElement>(null);
  const safeName = displayText(secretName);

  const wipeCandidate = useCallback(() => {
    if (candidateRef.current) {
      candidateRef.current.value = "";
    }
    setShowCandidate(false);
  }, []);

  useEffect(() => () => {
    if (candidateRef.current) {
      candidateRef.current.value = "";
    }
  }, []);

  async function handleVerify(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !isReady) return;
    setLocalIssue(undefined);

    const candidate = candidateRef.current?.value ?? "";
    // Immediately clear the candidate input right upon submit!
    wipeCandidate();

    if (!candidate) {
      setLocalIssue("请输入待核验的候选值。");
      return;
    }
    if (utf8Length(candidate) > MAX_FACE_SECRET_VALUE_BYTES) {
      setLocalIssue("候选值超过 1 MiB 上限。");
      return;
    }

    setBusy(true);
    try {
      const result = await sdk.secrets.verify({ name: secretName, candidate });
      onOutcome(result.matched ? { status: "matched" } : { status: "unmatched" });
    } catch (error) {
      const code = errorCode(error);
      onOutcome({
        status: "error",
        message: code === "rate_limited"
          ? "核验过于频繁，请稍后再试。"
          : errorMessage(code),
      });
    } finally {
      setBusy(false);
    }
  }

  return <form
    noValidate
    aria-label={`核验密钥 ${safeName}`}
    onSubmit={event => void handleVerify(event)}
    className="grid gap-2 rounded-md border border-hp-border-subtle bg-hp-sidebar p-3 text-xs"
  >
    <div className="flex flex-wrap items-center justify-between gap-2">
      <label htmlFor={`${fieldId}-candidate`} className="font-medium text-foreground">
        核验候选值（服务端恒定时间比对，不解密不回显）
      </label>
      <Button
        variant="quiet"
        size="sm"
        disabled={busy}
        onClick={() => {
          wipeCandidate();
          onClose();
        }}
      >
        收起
      </Button>
    </div>

    <div className="flex flex-wrap items-center gap-1.5">
      <div className="flex min-w-[200px] flex-1 items-center gap-1.5">
        <Input
          id={`${fieldId}-candidate`}
          ref={candidateRef}
          aria-label={`候选密钥值 ${safeName}`}
          type={showCandidate ? "text" : "password"}
          className="font-mono text-xs"
          placeholder="输入待比对的候选值，提交后立即清空"
          disabled={busy || !isReady}
          autoComplete="off"
          spellCheck={false}
          onChange={() => {
            if (localIssue) setLocalIssue(undefined);
          }}
        />
        <Button
          variant="default"
          size="icon"
          disabled={busy || !isReady}
          aria-label={showCandidate ? "隐藏候选值" : "显示候选值"}
          title={showCandidate ? "隐藏候选值" : "显示候选值"}
          aria-pressed={showCandidate}
          onClick={() => setShowCandidate(v => !v)}
        >
          {showCandidate ? <EyeOff size={15} aria-hidden="true" /> : <Eye size={15} aria-hidden="true" />}
        </Button>
      </div>
      <Button type="submit" variant="primary" size="sm" disabled={busy || !isReady}>
        开始核验
      </Button>
    </div>

    {localIssue && <p className="m-0 text-hp-danger" role="alert">{localIssue}</p>}
    {outcome && <VerifyOutcomeBanner outcome={outcome} />}
  </form>;
}

function VerifyOutcomeBanner({ outcome, onDismiss }: { outcome: VerifyOutcome; onDismiss?: () => void }) {
  if (outcome.status === "error") {
    return <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-hp-danger-soft px-2.5 py-1.5 text-xs text-hp-danger">
      <span>{outcome.message}</span>
      {onDismiss && <Button variant="quiet" size="sm" className="h-6 px-1.5 text-xs" onClick={onDismiss}>关闭</Button>}
    </div>;
  }

  const matched = outcome.status === "matched";
  return <div role="status" className="flex flex-wrap items-center justify-between gap-2 text-xs">
    <span className="inline-flex items-center gap-1.5">
      <Badge variant={matched ? "success" : "danger"}>
        {matched
          ? <><CheckCircle2 size={11} className="me-1" aria-hidden="true" />一致</>
          : <><XCircle size={11} className="me-1" aria-hidden="true" />不一致</>}
      </Badge>
      <span className="text-hp-text-secondary">
        {matched ? "候选值与当前保险箱记录一致。" : "候选值与当前保险箱记录不匹配。"}
      </span>
    </span>
    {onDismiss && <Button variant="quiet" size="sm" className="h-6 px-1.5 text-xs" onClick={onDismiss}>清除结果</Button>}
  </div>;
}
