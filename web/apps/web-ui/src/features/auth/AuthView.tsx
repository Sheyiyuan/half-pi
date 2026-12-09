import { ArrowRight, Eye, EyeOff } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { BrandLogo } from "../../components/BrandLogo";
import { ThemeButton } from "../../components/Theme";
import { useFaceState, useSDK } from "../../sdk/SDKProvider";
import { errorCode, errorMessage } from "../../sdk/presentation";

export function AuthView() {
  const sdk = useSDK();
  const { notice } = useFaceState();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string>();

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const form = event.currentTarget;
    const server = form.elements.namedItem("server-url") as HTMLInputElement;
    const label = form.elements.namedItem("label") as HTMLInputElement;
    const token = form.elements.namedItem("token") as HTMLInputElement;
    const key = form.elements.namedItem("application-key") as HTMLInputElement;
    const credentials = { serverUrl: server.value, label: label.value.trim(), token: token.value, applicationKey: key.value };
    label.value = "";
    token.value = "";
    key.value = "";
    setFailure(undefined);
    setBusy(true);
    try {
      await sdk.connect(credentials);
    } catch (error) {
      setFailure(sdk.getState().notice?.code === "principal_changed" ? "principal_changed" : errorCode(error));
    } finally {
      setBusy(false);
    }
  }

  const code = failure ?? notice?.code;
  return <main className="grid min-h-dvh place-items-center bg-background px-4 py-16 text-foreground">
    <ThemeButton className="absolute end-[max(16px,env(safe-area-inset-right))] top-[max(16px,env(safe-area-inset-top))]" />
    <section className={cn("w-full max-w-[420px] rounded-lg p-[clamp(20px,5vw,32px)]",
      "border border-border bg-card text-card-foreground shadow-md")} aria-labelledby="login-title">
      <div className="flex items-center gap-3 font-semibold"><BrandLogo size={42} /><span>Half-Pi · 半派</span></div>
      <h1 id="login-title" className="mt-3.5 mb-5 text-2xl font-semibold">登录工作台</h1>
      <form onSubmit={submit} autoComplete="off" method="post" className="grid grid-cols-1 gap-3.5" aria-busy={busy}>
        <div className="grid min-w-0 gap-1">
          <label htmlFor="server-url" className="font-medium">Mind 服务地址 <span lang="en" className="ms-1 text-xs text-muted-foreground">Server URL</span></label>
          <Input id="server-url" name="server-url" type="text" inputMode="url" autoComplete="off"
            className="min-h-11" autoCapitalize="none" spellCheck={false} placeholder="https://mind.example.com:15707"
            defaultValue={/^https?:$/.test(window.location.protocol) ? window.location.origin : ""}
            aria-describedby="server-url-hint" />
          <p id="server-url-hint" className="text-[0.88em] text-hp-text-secondary">由 Mind 托管时可使用当前地址。独立部署时，请填写 Mind 的 HTTPS 地址，并在 Mind 中允许此页面的来源（CORS）。</p>
        </div>
        <div className="grid min-w-0 gap-1">
          <label htmlFor="face-label" className="font-medium">标签 <span lang="en" className="ms-1 text-xs text-muted-foreground">Label</span></label>
          <Input id="face-label" name="label" className="min-h-11" autoComplete="off" autoCapitalize="none" spellCheck={false} required />
        </div>
        <SecretField id="token" label="Token" />
        <SecretField id="application-key" label="应用密钥" />
        {code && !busy && <p className="text-sm text-destructive" role="alert">{errorMessage(code)}</p>}
        <Button variant="primary" size="lg" className="mt-0.5 justify-between px-3" type="submit" disabled={busy}>
          {busy ? "正在登录…" : "登录"}<ArrowRight size={17} aria-hidden="true" />
        </Button>
      </form>
    </section>
  </main>;
}

function SecretField({ id, label }: { id: string; label: string }) {
  const [visible, setVisible] = useState(false);
  const action = visible ? "隐藏" : "显示";
  return <div className="grid min-w-0 gap-1">
    <label htmlFor={id} className="font-medium">{label}</label>
    <div className="relative flex min-w-0 items-center">
      <Input id={id} name={id} type={visible ? "text" : "password"} autoComplete="off"
        className="min-h-11 pe-12" autoCapitalize="none" spellCheck={false} required />
      <Button variant="ghost" size="icon" className="absolute end-0.5" aria-label={action + label} title={action + label}
        onClick={() => setVisible(value => !value)}>
        {visible ? <EyeOff size={17} aria-hidden /> : <Eye size={17} aria-hidden />}
      </Button>
    </div>
  </div>;
}
