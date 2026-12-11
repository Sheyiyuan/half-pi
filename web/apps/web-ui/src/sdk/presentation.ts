import { TransportError, FaceCommandError, SDKError, sanitizeControlChars, type FaceScope, type FaceSDKState, type FaceSecurityMode } from "@half-pi/face-web-sdk";

export const can = (state: FaceSDKState, scope: FaceScope) =>
  state.capabilities?.identity.scopes.includes(scope) === true;

export const supports = (state: FaceSDKState, feature: string) => state.capabilities?.features.includes(feature) === true;

export const ready = (state: FaceSDKState) => state.authenticated && state.mindStatus === "ready";

export const displayText = (text: string) =>
  sanitizeControlChars(text).replace(/[\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g, "");

export function errorCode(error: unknown): string {
  return error instanceof TransportError || error instanceof FaceCommandError || error instanceof SDKError
    ? error.code : "upstream_unavailable";
}

const errors = new Map([
  ["unauthorized", "登录已失效或未获授权，请检查凭据后重新登录。"],
  ["principal_changed", "登录身份已变更，请重新登录。"],
  ["principal_drift", "登录身份已变更，请重新登录。"],
  ["invalid_credentials", "凭据无效，请检查访问令牌。"],
  ["invalid_server_url", "请输入 Mind 的 HTTP 或 HTTPS 根地址，例如 https://mind.example.com:15707。"],
  ["upstream_unavailable", "无法连接 Mind。请检查服务地址和 HTTPS 证书是否受信任。独立部署时，请在 Mind 配置 cors_allowed_origins。"],
  ["upstream_busy", "Mind 正忙，请稍后重试。"],
  ["conversation_not_found", "无法打开此对话，请从最近对话中选择。"],
  ["forbidden", "当前身份没有权限执行此操作。"],
  ["not_permitted", "当前身份没有权限执行此操作。"],
  ["scope_changed", "会话权限已更新，可见内容和操作已同步。"],
  ["not_ready", "正在同步会话，请稍后重试。"],
  ["feature_unavailable", "当前 Mind 未启用此功能。"],
  ["operation_pending", "当前操作正在等待确认，请稍后重试。"],
  ["command_timeout", "等待 Mind 确认超时，请查看当前状态后重试。"],
  ["disconnected", "连接已中断，请在重连后重试。"],
  ["conflict", "当前配置存在冲突。请检查默认模型和正在使用的提供商或模型。"],
  ["invalid_request", "Mind 拒绝了提交的设置，请检查填写内容。"],
  ["hand_not_found", "未找到指定的 Hand 设备凭据，可能已被移除。"],
  ["busy", "对话正在运行，请在回复结束后重试。"],
  ["rate_limited", "核验过于频繁，请稍后再试。"],
  ["chat_outcome_unconfirmed", "发送结果待确认。重连后将自动查询回执。"],
  ["chat_receipt_interrupted", "上一次对话已中断。请检查历史和草稿，再决定是否发送。"],
  ["invalid_command", "提交内容无效或超过 Mind 的限制。"],
  ["artifact_too_large", "文件超过 Mind 允许的大小或存储配额上限。"],
  ["artifact_not_found", "无法访问所选附件，请移除后重新上传。"],
  ["artifact_gone", "附件已过期或已删除，请移除后重新上传。"],
  ["internal_error", "Mind 处理请求时发生错误。"],
  ["timeout", "等待 Mind 完成对话超时。"],
  ["context_limit", "对话超过了模型的上下文限制。"],
]);

export function errorMessage(code: string): string {
  return errors.get(code) ?? (code.startsWith("chat_receipt")
    ? "无法确认上一次发送。请检查历史和草稿，再决定是否发送。"
    : "操作未能完成，请查看当前状态后重试。");
}

export function pendingApprovals(state: FaceSDKState, id?: string) {
  if (!can(state, "face:approve")) return [];
  return Object.values(state.approvals).flatMap(card =>
    card?.request && !card.resolution && (id === undefined || id === card.conversationId)
      ? [card.request] : []);
}

const relativeTime = new Intl.RelativeTimeFormat("zh-CN", { numeric: "auto" });

export function relativeTimestamp(value: string): string {
  const seconds = Math.round((Date.parse(value) - Date.now()) / 1000);
  if (!Number.isFinite(seconds)) return "";
  if (Math.abs(seconds) < 60) return "刚刚";
  if (Math.abs(seconds) < 3600) return relativeTime.format(Math.round(seconds / 60), "minute");
  if (Math.abs(seconds) < 86400) return relativeTime.format(Math.round(seconds / 3600), "hour");
  if (Math.abs(seconds) < 604800) return relativeTime.format(Math.round(seconds / 86400), "day");
  return new Date(value).toLocaleDateString("zh-CN", { month: "numeric", day: "numeric" });
}

export const securityModes = ["strict", "normal", "review", "yolo"] as const satisfies readonly FaceSecurityMode[];

export function securityModeLabel(mode?: string): string {
  switch (mode) {
    case "strict": return "严格";
    case "normal": return "标准";
    case "review": return "AI 复核";
    case "yolo": return "放行";
    default: return "未指定";
  }
}

export function formatTokenCount(tokens: number): string {
  if (tokens > 0 && tokens % 1048576 === 0) return `${tokens / 1048576}M`;
  const divisor = tokens >= 1_000_000 ? 1_000_000 : tokens >= 1_000 ? 1_000 : 1;
  const count = (tokens / divisor).toLocaleString("zh-CN", { maximumFractionDigits: 1 });
  return count + (divisor === 1_000_000 ? "M" : divisor === 1_000 ? "K" : "");
}

export function cacheHitPercent(cacheReadTokens: number, inputTokens: number): number {
  return inputTokens > 0 ? Math.min(100, Math.max(0, 100 * cacheReadTokens / inputTokens)) : 0;
}

export function projectNameById(state: Pick<FaceSDKState, "projects">, id?: string): string | undefined {
  const project = state.projects.find(item => item.id === id);
  return project && displayText(project.name);
}

const byteSizeFormat = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 1 });

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 ** 2) return `${byteSizeFormat.format(bytes / 1024)} KiB`;
  return `${byteSizeFormat.format(bytes / 1024 ** 2)} MiB`;
}

export function usageContextWindow(state: FaceSDKState, id: string): number {
  const measured = state.timelines[id]?.usage?.last_turn.context_window;
  if (measured && measured > 0) return measured;
  const settings = state.conversationSettings[id];
  if (settings?.context_window && settings.context_window > 0) return settings.context_window;
  const catalog = state.modelCatalog;
  return catalog?.models.find(model => model.id === (settings?.model_id || catalog.default_model_id))?.context_window ?? 0;
}
