import type { FaceReasoningLevel } from "@half-pi/face-web-sdk";

export const reasoningLabels: Record<FaceReasoningLevel, string> = {
  none: "关闭", low: "低", medium: "中", high: "高", xhigh: "极高", max: "最高",
};
export const reasoningLevels = Object.keys(reasoningLabels) as FaceReasoningLevel[];

export function availableReasoningLevels(model: { reasoning_levels: readonly FaceReasoningLevel[] }) {
  return model.reasoning_levels.length ? model.reasoning_levels : reasoningLevels;
}

export function formatContextK(tokens: number): string {
  if (tokens <= 0) return "—";
  if (tokens >= 1048576 && tokens % 1048576 === 0) return `${tokens / 1048576}M`;
  if (tokens >= 1000000 && tokens % 10000 === 0) return `${tokens / 1000000}M`;
  if (tokens >= 1000 && tokens % 1000 === 0) return `${tokens / 1000}K`;
  if (tokens >= 1024 && tokens % 1024 === 0) return `${tokens / 1024}K`;
  return `${(tokens / 1000).toLocaleString("zh-CN", { maximumFractionDigits: 1 })}K`;
}

const binaryK = new Set([16, 32, 64, 128, 256, 512]);

export function parseContextTier(raw: string): number | undefined {
  const match = /^(\d+)(?:\.(\d+))?\s*([KM])?$/i.exec(raw.trim());
  if (!match) return undefined;
  const whole = Number(match[1]);
  const fraction = match[2] ?? "";
  const unit = match[3]?.toUpperCase();
  const decimalPlaces = unit === "M" ? 6 : unit === "K" ? 3 : 0;
  if (fraction.length > decimalPlaces) return undefined;
  let tokens = whole * 10 ** decimalPlaces + Number(fraction.padEnd(decimalPlaces, "0"));
  if (!fraction) {
    if (unit === "K" && binaryK.has(whole)) tokens = whole * 1024;
    if (unit === "M") tokens = whole * 1048576;
  }
  return Number.isSafeInteger(tokens) && tokens > 0 ? tokens : undefined;
}
