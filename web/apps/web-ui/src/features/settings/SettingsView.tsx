import { useState, type CSSProperties } from "react";
import { Box, ChartNoAxesCombined, Cpu, Folder, KeyRound, Monitor, Settings, Shield, X } from "lucide-react";
import { FaceFeature } from "@half-pi/face-web-sdk";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { cn } from "@/lib/utils";
import { can, supports } from "@/sdk/presentation";
import { useFaceState } from "@/sdk/SDKProvider";
import { ModelsSettingsPanel } from "../models/ModelSettingsView";
import { GeneralSettingsSection } from "./GeneralSettingsSection";
import { HandsSettingsSection } from "./HandsSettingsSection";
import { ProjectsSettingsSection } from "./ProjectsSettingsSection";
import { SecretsSettingsSection } from "./SecretsSettingsSection";
import { SecuritySettingsSection } from "./SecuritySettingsSection";
import { UsageSettingsSection } from "./UsageSettingsSection";

const sections = {
  general: { label: "通用与交互", Icon: Settings },
  models: { label: "模型与提供商", Icon: Cpu },
  projects: { label: "项目管理", Icon: Folder },
  hands: { label: "设备管理", Icon: Monitor },
  security: { label: "安全与默认权限", Icon: Shield },
  secrets: { label: "密钥保险箱", Icon: KeyRound },
  roles: { label: "角色 Role", Icon: Box },
  usage: { label: "用量与缓存", Icon: ChartNoAxesCombined },
} as const;

export type SettingsSection = keyof typeof sections;
const sectionIds = Object.keys(sections) as SettingsSection[];

export function SettingsView({ onClose, initialSection = "general", initialEditModelId, mobile = false, viewport }: {
  onClose: () => void;
  initialSection?: SettingsSection;
  initialEditModelId?: string;
  mobile?: boolean;
  viewport?: { height: number; top: number };
}) {
  const state = useFaceState();
  const [section, setSection] = useState(initialSection);
  const [editModelId, setEditModelId] = useState(initialEditModelId);
  const canReadModels = supports(state, FaceFeature.Models) && (can(state, "face:chat") || can(state, "face:sessions:read"));
  const viewportStyle = mobile && viewport ? {
    "--hp-viewport-height": `${viewport.height}px`,
    "--hp-viewport-top": `${viewport.top}px`,
  } as CSSProperties : undefined;

  const content = {
    general: <GeneralSettingsSection />,
    models: canReadModels ? <ModelsSettingsPanel initialEditModelId={editModelId} /> :
      <p className="text-sm text-hp-text-secondary">当前 Mind 或身份未提供模型目录（models.v1）。</p>,
    projects: <ProjectsSettingsSection />,
    hands: <HandsSettingsSection />,
    security: <SecuritySettingsSection />,
    secrets: <SecretsSettingsSection />,
    roles: <RolesPreview />,
    usage: <UsageSettingsSection />,
  };
  const close = <Button variant="ghost" size="icon" aria-label="关闭设置" data-initial-focus onClick={onClose}>
    <X size={19} aria-hidden="true" />
  </Button>;

  return <Dialog open onOpenChange={open => { if (!open) onClose(); }}>
    <DialogContent aria-label="设置" aria-describedby={undefined} style={viewportStyle}
      className={cn("flex flex-col overflow-hidden p-0", mobile
        ? "inset-x-0 top-[var(--hp-viewport-top,0px)] h-[var(--hp-viewport-height,100dvh)] max-h-none w-full translate-x-0 translate-y-0 rounded-none border-0 pb-[env(safe-area-inset-bottom)] pt-[env(safe-area-inset-top)]"
        : "h-[min(680px,calc(100dvh-48px))] max-h-none w-[min(920px,calc(100%-32px))] rounded-xl")}>
      {mobile && <header className="flex shrink-0 items-center justify-between border-b border-border px-4 py-1">
        <DialogTitle>设置</DialogTitle>{close}
      </header>}
      <Tabs value={section} orientation={mobile ? "horizontal" : "vertical"} onValueChange={value => {
        setSection(value as SettingsSection);
        setEditModelId(undefined);
      }} className={cn("min-h-0 flex-1", mobile ? "flex flex-col" : "grid grid-cols-[212px_minmax(0,1fr)]")}>
        <div className={cn("min-w-0 bg-hp-sidebar", mobile ? "shrink-0" : "overflow-auto border-e border-border px-3 py-4")}>
          {!mobile && <DialogTitle className="mb-3 px-2">设置</DialogTitle>}
          <TabsList aria-label="设置类别" className={cn(mobile
            ? "flex-nowrap gap-0.5 overflow-x-auto px-2 py-1 [scrollbar-width:thin]"
            : "-m-1 flex-col items-stretch gap-1 border-0 p-1")}>
            {sectionIds.map(id => {
              const { Icon, label } = sections[id];
              return <TabsTrigger key={id} value={id} className={cn("shrink-0 whitespace-nowrap", !mobile &&
                "rounded-md border-b-0 px-2.5 data-[state=active]:bg-hp-accent-soft")}>
                <Icon size={16} aria-hidden="true" />{label}
              </TabsTrigger>;
            })}
          </TabsList>
        </div>
        {sectionIds.map(id => <TabsContent key={id} value={id}
          className="min-h-0 flex-1 overflow-auto overscroll-contain">
          {section === id && <>
            <header className="sticky top-0 z-10 flex min-h-12 items-center justify-between gap-2 border-b border-border bg-popover px-4 py-1 sm:px-6">
              <h2 className="text-base font-semibold">{sections[id].label}</h2>{!mobile && close}
            </header>
            <div className="px-4 py-4 sm:px-6">{content[id]}</div>
          </>}
        </TabsContent>)}
      </Tabs>
    </DialogContent>
  </Dialog>;
}

function RolesPreview() {
  return <div className="grid gap-3 rounded-lg border border-border bg-hp-sidebar p-4">
    <Badge variant="secondary" className="justify-self-start">即将支持 · roles.v1</Badge>
    <p className="text-sm text-hp-text-secondary">角色将为不同任务提供独立的助理配置。</p>
    <ul className="list-disc space-y-1 ps-5 text-sm">
      <li>助理人设与指令</li>
      <li>专属默认模型与思考配置</li>
      <li>Hermes 长期记忆</li>
      <li>工具与读写职能边界</li>
    </ul>
  </div>;
}
