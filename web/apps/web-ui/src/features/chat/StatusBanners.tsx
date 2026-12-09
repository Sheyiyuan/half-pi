import { CircleAlert, RefreshCw, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { errorCode, errorMessage } from "../../sdk/presentation";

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

  return <div className="banners" aria-live="polite">
    {standby && <div className="banner warning">
      <CircleAlert size={16} aria-hidden="true" />
      <span>另一个标签页正在使用当前会话</span>
      <button type="button" className="button quiet" onClick={() => void claim()} disabled={claiming}>
        {claiming ? "正在接管…" : "在此标签页接管"}
      </button>
    </div>}
    {occupied && <div className="banner warning">
      <CircleAlert size={16} aria-hidden="true" />
      <span>{errorMessage("client_occupied")}</span>
      <button type="button" className="button quiet" onClick={() => void claim()} disabled={claiming}>
        {claiming ? "正在连接…" : "重新连接"}
      </button>
    </div>}
    {reconnecting && <div className="banner warning">
      <RefreshCw size={16} aria-hidden="true" />
      <span>正在重新连接 Mind。草稿和可读内容已保留。
        <span className="sync-time">上次同步 {state.lastSyncedAt === undefined ? "尚未同步" :
          <time dateTime={new Date(state.lastSyncedAt).toISOString()}>{new Date(state.lastSyncedAt).toLocaleTimeString("zh-CN")}</time>}
        </span>
      </span>
    </div>}
    {code && <div className="banner notice">
      <CircleAlert size={16} aria-hidden="true" /><span>{errorMessage(code)}</span>
      <button type="button" className="icon-button" aria-label="关闭通知" onClick={() => {
        dismissIssue();
        setDismissed(notice);
        setClaimError(undefined);
        setScopeChanged(false);
      }}><X size={16} /></button>
    </div>}
  </div>;
}
