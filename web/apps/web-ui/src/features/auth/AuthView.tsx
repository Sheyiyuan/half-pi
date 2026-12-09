import { ArrowRight, Eye, EyeOff } from "lucide-react";
import { useState, type FormEvent } from "react";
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
    const pending = sdk.connect({ serverUrl: server.value, label: label.value.trim(), token: token.value, applicationKey: key.value });
    label.value = "";
    token.value = "";
    key.value = "";
    setFailure(undefined);
    setBusy(true);
    try {
      await pending;
    } catch (error) {
      setFailure(sdk.getState().notice?.code === "principal_changed" ? "principal_changed" : errorCode(error));
    } finally {
      setBusy(false);
    }
  }

  const code = failure ?? notice?.code;
  return <main className="auth-screen">
    <div className="auth-theme"><ThemeButton /></div>
    <section className="auth-card" aria-labelledby="login-title">
      <div className="auth-brand"><BrandLogo size={42} /><span>Half-Pi · 半派</span></div>
      <h1 id="login-title">登录工作台</h1>
      <form onSubmit={submit} autoComplete="off" method="post" className="auth-form" aria-busy={busy}>
        <label htmlFor="server-url">Mind 服务地址 <span lang="en">Server URL</span></label>
        <input id="server-url" name="server-url" type="text" inputMode="url" autoComplete="off"
          autoCapitalize="none" spellCheck={false} placeholder="https://mind.example.com:15707"
          defaultValue={/^https?:$/.test(window.location.protocol) ? window.location.origin : ""}
          aria-describedby="server-url-hint" />
        <p id="server-url-hint" className="auth-hint">由 Mind 托管时可使用当前地址。独立部署时，请填写 Mind 的 HTTPS 地址，并在 Mind 中允许此页面的来源（CORS）。</p>
        <label htmlFor="face-label">标签 <span lang="en">Label</span></label>
        <input id="face-label" name="label" autoComplete="off" autoCapitalize="none" spellCheck={false} required />
        <SecretField id="token" label="Token" />
        <SecretField id="application-key" label="应用密钥" />
        {code && !busy && <p className="form-error" role="alert">{errorMessage(code)}</p>}
        <button className="button primary auth-submit" type="submit" disabled={busy}>
          {busy ? "正在登录…" : "登录"}<ArrowRight size={17} aria-hidden="true" />
        </button>
      </form>
    </section>
  </main>;
}

function SecretField({ id, label }: { id: string; label: string }) {
  const [visible, setVisible] = useState(false);
  const action = visible ? "隐藏" : "显示";
  return <>
    <label htmlFor={id}>{label}</label>
    <div className="secret-field">
      <input id={id} name={id} type={visible ? "text" : "password"} autoComplete="off"
        autoCapitalize="none" spellCheck={false} required />
      <button className="icon-button" type="button" aria-label={action + label} title={action + label}
        onClick={() => setVisible(value => !value)}>
        {visible ? <EyeOff size={17} /> : <Eye size={17} />}
      </button>
    </div>
  </>;
}
