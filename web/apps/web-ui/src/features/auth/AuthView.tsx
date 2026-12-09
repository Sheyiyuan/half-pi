import { ArrowRight, Eye, EyeOff } from "lucide-react";
import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import type { ConnectCredentials } from "@half-pi/face-web-sdk";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { BrandLogo } from "../../components/BrandLogo";
import { ThemeButton } from "../../components/Theme";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import {
  clearLastServerAndLabel, clearSavedCredentials, isCredentialInvalidCode, loadLastServerAndLabel,
  loadSavedCredentials, saveCredentials,
} from "../../sdk/credentialStorage";
import { errorCode, errorMessage } from "../../sdk/presentation";

export function AuthView() {
  const sdk = useSDK();
  const { notice } = useFaceState();
  const [savedCredentials, setSavedCredentials] = useState<ConnectCredentials | null>(() =>
    isCredentialInvalidCode(notice?.code) ? null : loadSavedCredentials());
  const [hint] = useState(loadLastServerAndLabel);
  const [serverUrl, setServerUrl] = useState(() =>
    savedCredentials?.serverUrl ?? hint?.serverUrl ?? (/^https?:$/.test(window.location.protocol) ? window.location.origin : ""));
  const [label, setLabel] = useState(savedCredentials?.label ?? hint?.label ?? "");
  const [remember, setRemember] = useState(true);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState(notice?.code);
  const [autoConnecting, setAutoConnecting] = useState(savedCredentials !== null);
  const autoStartedRef = useRef(false);
  const attemptIdRef = useRef(0);
  const mountedRef = useRef(false);
  const connecting = busy || autoConnecting;

  const autoConnect = useCallback(async (credentials: ConnectCredentials) => {
    const attemptId = ++attemptIdRef.current;
    const isCurrent = () => mountedRef.current && attemptIdRef.current === attemptId;
    setServerUrl(credentials.serverUrl);
    setLabel(credentials.label);
    setFailure(undefined);
    setAutoConnecting(true);
    try {
      await sdk.connect(credentials);
    } catch (error) {
      if (!isCurrent()) return;
      const code = sdk.getState().notice?.code === "principal_changed" ? "principal_changed" : errorCode(error);
      if (isCredentialInvalidCode(code)) {
        clearSavedCredentials();
        setSavedCredentials(null);
      }
      setFailure(code);
    } finally {
      if (isCurrent()) setAutoConnecting(false);
    }
  }, [sdk]);

  useEffect(() => {
    mountedRef.current = true;
    if (savedCredentials && !autoStartedRef.current) {
      autoStartedRef.current = true;
      void autoConnect(savedCredentials);
    }
    return () => { mountedRef.current = false; };
  }, [autoConnect, savedCredentials]);

  function forgetSavedCredentials() {
    clearSavedCredentials();
    setSavedCredentials(null);
    setFailure(undefined);
  }

  function cancelAutoConnect() {
    attemptIdRef.current++;
    forgetSavedCredentials();
    setAutoConnecting(false);
    void sdk.disconnect().catch(() => {});
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (connecting) return;
    const form = event.currentTarget;
    const tokenInput = form.elements.namedItem("token") as HTMLInputElement;
    const keyInput = form.elements.namedItem("application-key") as HTMLInputElement;
    const credentials = {
      serverUrl: serverUrl.trim(), label: label.trim(), token: tokenInput.value, applicationKey: keyInput.value,
    };
    tokenInput.value = "";
    keyInput.value = "";
    setFailure(undefined);
    setBusy(true);
    try {
      await sdk.connect(credentials);
      // The SDK can open the workbench before connect settles, and logout can happen in that interval.
      if (sdk.getState().authenticated) {
        if (remember) {
          saveCredentials(credentials);
        } else {
          clearSavedCredentials();
          clearLastServerAndLabel();
        }
      }
    } catch (error) {
      const code = sdk.getState().notice?.code === "principal_changed" ? "principal_changed" : errorCode(error);
      if (isCredentialInvalidCode(code)) {
        clearSavedCredentials();
        setSavedCredentials(null);
      }
      setFailure(code);
    } finally {
      setBusy(false);
    }
  }

  return <main className="grid min-h-dvh place-items-center bg-background px-4 py-16 text-foreground">
    <ThemeButton className="absolute end-[max(16px,env(safe-area-inset-right))] top-[max(16px,env(safe-area-inset-top))]" />
    <section className={cn("w-full max-w-[420px] rounded-lg p-[clamp(20px,5vw,32px)]",
      "border border-border bg-card text-card-foreground shadow-md")} aria-labelledby="login-title">
      <div className="flex items-center gap-3 font-semibold"><BrandLogo size={42} /><span>Half-Pi · 半派</span></div>
      <h1 id="login-title" className="mt-3.5 mb-5 text-2xl font-semibold">登录工作台</h1>
      {autoConnecting && <p className="mb-3.5 rounded-md border border-border bg-hp-accent-soft px-3 py-2 text-sm text-foreground" role="status">
        正在使用已保存凭据连接…
      </p>}
      <form onSubmit={submit} autoComplete="off" method="post" className="grid grid-cols-1 gap-3.5" aria-busy={connecting}>
        <div className="grid min-w-0 gap-1">
          <label htmlFor="server-url" className="font-medium">Mind 服务地址 <span lang="en" className="ms-1 text-xs text-muted-foreground">Server URL</span></label>
          <Input id="server-url" name="server-url" type="text" inputMode="url" autoComplete="off"
            className="min-h-11" autoCapitalize="none" spellCheck={false} placeholder="https://mind.example.com:15707"
            value={serverUrl} onChange={event => setServerUrl(event.target.value)} disabled={connecting}
            aria-describedby="server-url-hint" />
          <p id="server-url-hint" className="text-[0.88em] text-hp-text-secondary">由 Mind 托管时可使用当前地址。独立部署时，请填写 Mind 的 HTTPS 地址，并在 Mind 中允许此页面的来源（CORS）。</p>
        </div>
        <div className="grid min-w-0 gap-1">
          <label htmlFor="face-label" className="font-medium">标签 <span lang="en" className="ms-1 text-xs text-muted-foreground">Label</span></label>
          <Input id="face-label" name="label" className="min-h-11" autoComplete="off" autoCapitalize="none" spellCheck={false}
            value={label} onChange={event => setLabel(event.target.value)} disabled={connecting} required />
        </div>
        <SecretField id="token" label="Token" disabled={connecting} autoConnecting={autoConnecting} />
        <SecretField id="application-key" label="应用密钥" disabled={connecting} autoConnecting={autoConnecting} />
        <div>
          <label htmlFor="remember-credentials" className={cn("flex min-h-11 items-center gap-2.5 font-medium",
            connecting ? "cursor-default text-hp-text-secondary" : "cursor-pointer")}>
            <input id="remember-credentials" type="checkbox" checked={remember} disabled={connecting}
              onChange={event => setRemember(event.target.checked)} aria-describedby="remember-credentials-hint"
              className="size-4 shrink-0 rounded accent-primary focus-visible:shadow-[var(--hp-focus-ring)]" />
            在此浏览器记住凭据
          </label>
          <p id="remember-credentials-hint" className="text-[0.88em] text-hp-text-secondary">
            刷新或重开页面自动重连；点击退出登录或凭据失效时立即清除。公共设备请取消勾选。
          </p>
        </div>
        {failure && !connecting && <p className="text-sm text-destructive" role="alert">{errorMessage(failure)}</p>}
        <Button variant="primary" size="lg" className="mt-0.5 justify-between px-3" type="submit" disabled={connecting}>
          {busy ? "正在登录…" : "登录"}<ArrowRight size={17} aria-hidden="true" />
        </Button>
      </form>
      {autoConnecting && <Button variant="outline" size="lg" className="mt-3 w-full" onClick={cancelAutoConnect}>
        取消并清除已保存凭据
      </Button>}
      {savedCredentials && failure && !connecting && <div className="mt-3 flex flex-wrap gap-2">
        <Button variant="outline" size="lg" className="flex-1" onClick={() => void autoConnect(savedCredentials)}>重试连接</Button>
        <Button variant="outline" size="lg" className="flex-1" onClick={forgetSavedCredentials}>清除已保存凭据</Button>
      </div>}
    </section>
  </main>;
}

function SecretField({ id, label, disabled, autoConnecting }: { id: string; label: string; disabled: boolean; autoConnecting: boolean }) {
  const [visible, setVisible] = useState(false);
  const action = visible ? "隐藏" : "显示";
  return <div className="grid min-w-0 gap-1">
    <label htmlFor={id} className="font-medium">{label}</label>
    <div className="relative flex min-w-0 items-center">
      <Input id={id} name={id} type={visible ? "text" : "password"} autoComplete="off"
        className="min-h-11 pe-12" autoCapitalize="none" spellCheck={false} disabled={disabled}
        placeholder={autoConnecting ? "已使用保存的凭据" : undefined} required />
      <Button variant="ghost" size="icon" className="absolute end-0.5" aria-label={action + label} title={action + label}
        disabled={disabled} onClick={() => setVisible(value => !value)}>
        {visible ? <EyeOff size={17} aria-hidden /> : <Eye size={17} aria-hidden />}
      </Button>
    </div>
  </div>;
}
