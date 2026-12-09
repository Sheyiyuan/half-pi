import { FaceFeature } from "@half-pi/face-web-sdk";
import { UsageBreakdown } from "@/components/agent/CacheUsagePill";
import { useFaceState } from "@/sdk/SDKProvider";
import { can, supports, usageContextWindow } from "@/sdk/presentation";

export function UsageSettingsSection() {
  const state = useFaceState();
  if (!supports(state, FaceFeature.ChatUsage) || !can(state, "face:sessions:read")) {
    return <p className="text-sm text-hp-text-secondary">当前 Mind 或身份未提供对话用量（chat_usage.v1）。</p>;
  }
  const { id, isDraftNew } = state.selection;
  const usage = !isDraftNew ? state.timelines[id]?.usage : undefined;
  return usage && usage.turns > 0
    ? <UsageBreakdown usage={usage} contextWindow={usageContextWindow(state, id)} showHitProgress />
    : <p className="text-sm text-hp-text-secondary">当前对话暂无 Token 用量，Mind 提供本轮统计后将在此显示。</p>;
}
