import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { CircleAlert, RefreshCw, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useFaceState } from "../../sdk/SDKProvider";
import { errorMessage } from "../../sdk/presentation";

const banner = "flex min-w-0 items-center gap-2 border-b border-border px-3.5 py-1 text-[13px] max-md:gap-1.5 max-md:px-2 max-md:text-xs [&>svg]:shrink-0 [&>span]:min-w-0 [&>span]:flex-1";

export function StatusBanners({ issue, dismissIssue }: { issue?: string; dismissIssue: () => void }) {
  const state = useFaceState();
  const [dismissed, setDismissed] = useState<typeof state.notice>();
  const [scopeChanged, setScopeChanged] = useState(false);
  const scopes = state.capabilities?.identity.scopes;
  const previousScopes = useRef(scopes);
  useEffect(() => {
    if (!scopes) return;
    if (previousScopes.current?.some(scope => !scopes.includes(scope))) setScopeChanged(true);
    previousScopes.current = scopes;
  }, [scopes]);
  const reconnecting = state.mindStatus === "reconnecting" ||
    (state.lastSyncedAt !== undefined && state.mindStatus !== "ready");
  const notice = state.notice;
  const sdkCode = notice !== dismissed && (!notice?.conversationId || notice.conversationId === state.selection.id)
    ? notice?.code : undefined;
  const code = issue ?? (reconnecting && sdkCode === "upstream_unavailable" ? undefined : sdkCode) ??
    (scopeChanged ? "scope_changed" : undefined);

  return <div className="shrink-0" aria-live="polite">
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
        setScopeChanged(false);
      }}><X size={16} /></Button>
    </div>}
  </div>;
}
