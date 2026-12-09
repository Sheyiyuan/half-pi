import type { ReactNode } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useTheme } from "@/components/Theme";
import { useUIPrefs } from "@/sdk/uiPrefs";

export function GeneralSettingsSection() {
  const { theme, setTheme } = useTheme();
  const { prefs, updatePrefs } = useUIPrefs();
  return <div className="grid gap-5">
    <Preference label="外观" value={theme} onChange={setTheme}
      options={[["system", "跟随系统"], ["light", "浅色"], ["dark", "深色"]]} />
    <Preference label="工作步骤显示" value={prefs.toolDisplay} onChange={toolDisplay => updatePrefs({ toolDisplay })}
      options={[["collapsed", "折叠摘要"], ["expand_active", "展开全部"], ["compact", "精简单行"]]} />
    <Preference label="思考内容显示" value={prefs.thinkingDisplay} onChange={thinkingDisplay => updatePrefs({ thinkingDisplay })}
      options={[["auto_collapse", "思考中展开·完结折叠"], ["always_collapsed", "始终折叠"],
        ["always_expanded", "始终展开"], ["hidden", "隐藏"]]} />
    <Preference label="回复期间发送消息" value={prefs.busySendBehavior} onChange={busySendBehavior => updatePrefs({ busySendBehavior })}
      options={[["followup", "排队追问"], ["interrupt", "停止并发送"], ["block", "仅编辑草稿"]]}>
      <div aria-disabled="true" className="mt-3 flex flex-wrap items-center gap-2 rounded-md border border-dashed border-border bg-hp-sidebar px-3 py-2 text-sm text-hp-text-secondary">
        <span>中途插话 (Steer)</span><Badge variant="secondary">即将支持</Badge>
      </div>
    </Preference>
  </div>;
}

function Preference<T extends string>({ label, value, options, onChange, children }: {
  label: string;
  value: T;
  options: readonly (readonly [T, string])[];
  onChange: (value: T) => void;
  children?: ReactNode;
}) {
  return <fieldset className="min-w-0 border-b border-border pb-4">
    <legend className="mb-2 text-sm font-semibold">{label}</legend>
    <div className="flex flex-wrap gap-1.5">
      {options.map(([id, title]) => <Button key={id} size="sm" variant={value === id ? "primary" : "default"}
        aria-pressed={value === id} onClick={() => onChange(id)}>{title}</Button>)}
    </div>
    {children}
  </fieldset>;
}
