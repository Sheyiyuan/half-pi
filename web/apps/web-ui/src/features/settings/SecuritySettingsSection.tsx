import { FaceFeature, type FaceSecurityMode } from "@half-pi/face-web-sdk";
import { Button } from "@/components/ui/button";
import { useFaceState, useSDK } from "@/sdk/SDKProvider";
import { can, ready, securityModeLabel, securityModes, supports } from "@/sdk/presentation";
import { useOperation } from "@/sdk/useOperation";

const descriptions: Record<FaceSecurityMode, string> = {
  strict: "拒绝风险操作，采用最严格的工具执行策略。",
  normal: "阻止高风险操作，常见敏感操作需要你确认。",
  review: "将需要复核的操作交给独立 AI 审查，必要时由你确认。",
  yolo: "自动放行一般操作，硬性拒绝和强制审批仍然生效。",
};

export function SecuritySettingsSection() {
  const sdk = useSDK();
  const state = useFaceState();
  const global = state.workspaceSettings;
  const { id, isDraftNew } = state.selection;
  const conversation = !isDraftNew && state.conversations.find(item => item.conversation_id === id);
  const mode = state.conversationSettings[id]?.mode || (conversation ? conversation.mode : undefined);
  const canChangeConversation = supports(state, FaceFeature.Models) && can(state, "face:sessions:write") &&
    can(state, "face:chat");
  const streaming = Boolean(state.timelines[id]?.stream);
  const operation = useOperation();
  const disabled = operation.busy || !ready(state);
  return <div className="grid gap-6">
    <section className="grid gap-2" aria-labelledby="global-mode">
      <h3 id="global-mode" className="font-semibold">全局新对话默认安全模式</h3>
      {!supports(state, FaceFeature.Settings) ?
        <p className="text-sm text-hp-text-secondary">当前 Mind 未启用全局设置（settings.v1）。</p> : <>
          {!global && <p className="text-sm text-hp-text-secondary">正在等待全局设置同步…</p>}
          <div className="grid gap-2 sm:grid-cols-2">
            {securityModes.map(value => <Button key={value} variant={global?.default_mode === value ? "outline" : "default"}
              aria-pressed={global?.default_mode === value} disabled={disabled || !global?.can_manage}
              className="h-auto min-w-0 flex-col items-start justify-start gap-1 whitespace-normal p-3 text-start aria-pressed:border-hp-accent aria-pressed:bg-hp-accent-soft"
              onClick={() => void operation.run(() => sdk.settings.update(value))}>
              <span className="font-semibold">{value === "yolo" ? "自动放行" : securityModeLabel(value)}</span>
              <span className="text-xs font-normal text-hp-text-secondary">{descriptions[value]}</span>
            </Button>)}
          </div>
          {global?.can_manage === false &&
            <p className="text-sm text-hp-text-secondary">修改全局默认模式需要 face:models:manage 权限</p>}
        </>}
    </section>
    {conversation && <section className="grid gap-2 border-t border-border pt-4" aria-labelledby="conversation-mode">
      <h3 id="conversation-mode" className="font-semibold">当前对话安全模式</h3>
      <p className="text-sm text-hp-text-secondary">当前模式 <strong>{securityModeLabel(mode)}</strong></p>
      <div role="group" aria-label="切换当前对话安全模式" className="flex flex-wrap gap-1.5">
        {securityModes.map(value => <Button key={value} size="sm" variant={value === mode ? "primary" : "default"}
          disabled={disabled || streaming || !canChangeConversation} aria-pressed={value === mode}
          onClick={() => void operation.run(() => sdk.models.setConversationSettings(id, { mode: value }))}>
          {securityModeLabel(value)}
        </Button>)}
      </div>
      {!canChangeConversation ? <p className="text-sm text-hp-text-secondary">修改当前模式需要 models.v1、face:sessions:write 和 face:chat。</p> :
        streaming && <p className="text-sm text-hp-text-secondary">回复结束后可修改安全模式。</p>}
    </section>}
    {operation.issue && <p className="text-sm text-hp-danger" role="alert">{operation.issue}</p>}
  </div>;
}
