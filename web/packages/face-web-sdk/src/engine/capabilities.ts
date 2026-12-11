import { FaceFeature as F } from "../protocol/wire.js";

export const MIND_ALWAYS_ON_FEATURES = Object.freeze([
  F.ChatStream, F.ChatStreamResume, F.RunProgress, F.MessagePaging,
] as const);

export const WEB_OPT_IN_FEATURES = Object.freeze([
  F.Models, F.ChatThinking, F.ChatUsage, F.ChatSteer, F.Projects, F.Settings,
  F.HistoryPaging, F.ChatReceipts, F.ChatCorrelation, F.ChatAbortRetention, F.ContextCompaction,
  F.ToolVisibility, F.HandSelection, F.HandSandbox, F.HandsManage, F.Secrets, F.PathCompletion, F.SkillReferences,
  F.ToolResultBlocks, F.TaskResults, F.Reports, F.ToolOutput, F.Artifacts, F.Delegations,
  F.DelegationApprovals, F.DelegationApprovalState, F.Work, F.WorkControl, F.WorkCancel,
] as const);

export function requestedFeatures(extensions: readonly string[]): string[] {
  const alwaysOn = new Set<string>(MIND_ALWAYS_ON_FEATURES);
  return [...new Set([...WEB_OPT_IN_FEATURES, ...extensions])].filter(feature => !alwaysOn.has(feature));
}
