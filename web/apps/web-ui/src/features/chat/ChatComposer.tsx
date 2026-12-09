import { PromptComposer, type PromptComposerProps } from "@/components/agent/PromptComposer";
import { Slot } from "../../extensions/slots";

export interface ComposerProps extends PromptComposerProps {
  conversationId: string;
  isDraft: boolean;
  readOnlyNotice?: string;
}

export function ChatComposer({ conversationId, isDraft, readOnlyNotice, ...composer }: ComposerProps) {
  return <footer className="shrink-0 pt-1 pb-3 max-md:pb-2 in-data-[keyboard=true]:max-md:pb-[max(8px,env(safe-area-inset-bottom))]">
    <div className="chat-width">
      <Slot name="composer-above" context={{ conversationId, isDraft }} />
      {!composer.canChat &&
        <p className="rounded-md border border-border bg-hp-sidebar p-2.5 text-sm text-hp-text-secondary">
          {readOnlyNotice ?? "只读模式 · 当前身份没有发送消息的权限"}
        </p>}
      <PromptComposer {...composer} />
    </div>
  </footer>;
}
