import type { SandboxInfo } from "@half-pi/face-web-sdk";
import { Shield, ShieldOff } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";

export interface SandboxDisplay {
  readonly active: boolean;
  readonly label: string;
  readonly detail: string;
  readonly variant: "secondary" | "warning";
}

export function describeSandbox(sandbox: SandboxInfo): SandboxDisplay {
  if (!sandbox.available || sandbox.mode === "danger-full-access") {
    const detail = sandbox.mode === "danger-full-access"
      ? "未启用 OS 沙箱 (danger-full-access)"
      : `未启用 OS 沙箱 (${sandbox.backend})`;
    return {
      active: false,
      label: "无沙箱",
      detail,
      variant: "warning",
    };
  }
  const modeLabel = sandbox.mode === "read-only" ? "只读" : sandbox.mode;
  const networkHint = sandbox.allow_network ? "" : " · 断网";
  const networkDetail = sandbox.allow_network ? "允许联网" : "断网";
  return {
    active: true,
    label: `沙箱: ${modeLabel}${networkHint}`,
    detail: `OS 沙箱 · ${sandbox.mode} (${sandbox.backend}, ${networkDetail})`,
    variant: "secondary",
  };
}

export function SandboxBadge({ sandbox, className }: {
  sandbox?: SandboxInfo;
  className?: string;
}) {
  if (!sandbox) return null;
  const info = describeSandbox(sandbox);
  const Icon = info.active ? Shield : ShieldOff;
  return <Badge variant={info.variant} title={info.detail} className={cn("gap-1 font-medium", className)}>
    <Icon size={11} className="shrink-0" aria-hidden="true" />
    <span>{info.label}</span>
  </Badge>;
}
