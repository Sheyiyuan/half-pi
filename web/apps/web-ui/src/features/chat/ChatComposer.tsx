import { PromptComposer, type ComposerAttachment, type PromptComposerProps } from "@/components/agent/PromptComposer";
import type { FaceSessionUsage } from "@half-pi/face-web-sdk";
import { CacheUsagePill } from "@/components/agent/CacheUsagePill";
import { Slot } from "../../extensions/slots";

export type { ComposerAttachment };

export interface ComposerProps extends PromptComposerProps {
  conversationId: string;
  isDraft: boolean;
  readOnlyNotice?: string;
  usage?: FaceSessionUsage;
  contextWindow?: number;
  onOpenUsage?: () => void;
}

export function ChatComposer({ conversationId, isDraft, readOnlyNotice, usage, contextWindow, onOpenUsage, controls, ...composer }: ComposerProps) {
  const pill = usage && usage.turns > 0
    ? <CacheUsagePill usage={usage} contextWindow={contextWindow} onOpenUsage={onOpenUsage} />
    : undefined;
  return <footer className="shrink-0 pt-1 pb-4 max-md:pb-2.5 in-data-[keyboard=true]:max-md:pb-[max(8px,env(safe-area-inset-bottom))]">
    <div className="chat-width">
      <Slot name="composer-above" context={{ conversationId, isDraft }} />
      {!composer.canChat &&
        <p className="rounded-xl border border-border bg-card px-3.5 py-2.5 text-sm text-hp-text-secondary shadow-xs">
          {readOnlyNotice ?? "只读模式 · 当前身份没有发送消息的权限"}
        </p>}
      {!composer.canChat && pill && <div className="flex min-w-0 items-center justify-end px-1 pt-1.5">{pill}</div>}
      <PromptComposer {...composer} controls={controls} footerAccessory={pill} />
    </div>
  </footer>;
}
