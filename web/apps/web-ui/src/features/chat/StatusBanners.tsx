import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { CircleAlert, RefreshCw, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { errorCode, errorMessage } from "../../sdk/presentation";

const banner = "flex min-w-0 items-center gap-2 border-b border-border px-3.5 py-1 text-[13px] max-md:gap-1.5 max-md:px-2 max-md:text-xs [&>svg]:shrink-0 [&>span]:min-w-0 [&>span]:flex-1";

export function StatusBanners({ issue, dismissIssue }: { issue?: string; dismissIssue: () => void }) {
  const state = useFaceState();
  const sdk = useSDK();
  const [claiming, setClaiming] = useState(false);
  const [claimError, setClaimError] = useState<string>();
  const [dismissed, setDismissed] = useState<typeof state.notice>();
  const [scopeChanged, setScopeChanged] = useState(false);
  const scopes = state.capabilities?.identity.scopes;
  const previousScopes = useRef(scopes);
  useEffect(() => {
    if (!scopes) return;
    if (previousScopes.current?.some(scope => !scopes.includes(scope))) setScopeChanged(true);
    previousScopes.current = scopes;
  }, [scopes]);
  const standby = state.tabStatus === "standby" || state.tabStatus === "superseded";
  const reconnecting = state.tabStatus === "active" && (state.mindStatus === "reconnecting" ||
    (state.lastSyncedAt !== undefined && state.mindStatus !== "ready"));
  const occupied = state.tabStatus === "inactive" && state.notice?.code === "client_occupied";
  const notice = state.notice;
  const sdkCode = notice !== dismissed && (!notice?.conversationId || notice.conversationId === state.selection.id)
    ? notice?.code : undefined;
  const code = issue ?? (standby ? claimError : undefined) ??
    (sdkCode === "tab_not_active" || (occupied && sdkCode === "client_occupied") || (reconnecting && sdkCode === "upstream_unavailable") ? undefined : sdkCode) ??
    (scopeChanged ? "scope_changed" : undefined);

  async function claim() {
    setClaiming(true);
    setClaimError(undefined);
    try { await sdk.claimActiveTab(); } catch (error) { setClaimError(errorCode(error)); }
    finally { setClaiming(false); }
  }

  return <div className="shrink-0" aria-live="polite">
    {standby && <div className={cn(banner, "bg-hp-warning-soft text-hp-warning")}>
      <CircleAlert size={16} aria-hidden="true" />
      <span>另一个标签页正在使用当前会话</span>
      <Button variant="quiet" size="sm" className="text-xs whitespace-normal" onClick={() => void claim()} disabled={claiming}>
        {claiming ? "正在接管…" : "在此标签页接管"}
      </Button>
    </div>}
    {occupied && <div className={cn(banner, "bg-hp-warning-soft text-hp-warning")}>
      <CircleAlert size={16} aria-hidden="true" />
      <span>{errorMessage("client_occupied")}</span>
      <Button variant="quiet" size="sm" className="text-xs whitespace-normal" onClick={() => void claim()} disabled={claiming}>
        {claiming ? "正在连接…" : "重新连接"}
      </Button>
    </div>}
    {reconnecting && <div className={cn(banner, "bg-hp-warning-soft text-hp-warning")}>
      <RefreshCw size={16} aria-hidden="true" />
      <span>正在重新连接 Mind。草稿和可读内容已保留。
        <span className="ms-2 inline-block tabular-nums">上次同步 {state.lastSyncedAt === undefined ? "尚未同步" :
          <time dateTime={new Date(state.lastSyncedAt).toISOString()}>{new Date(state.lastSyncedAt).toLocaleTimeString("zh-CN")}</time>}
        </span>
      </span>
    </div>}
    {code && <div className={cn(banner, "bg-hp-accent-soft text-foreground")}>
      <CircleAlert size={16} aria-hidden="true" /><span>{errorMessage(code)}</span>
      <Button variant="quiet" size="icon" aria-label="关闭通知" onClick={() => {
        dismissIssue();
        setDismissed(notice);
        setClaimError(undefined);
        setScopeChanged(false);
      }}><X size={16} /></Button>
    </div>}
  </div>;
}
