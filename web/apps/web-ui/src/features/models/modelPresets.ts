import type { FaceModelUpsert, FaceProviderAdapter } from "@half-pi/face-web-sdk";

type ModelPreset = Required<Pick<FaceModelUpsert,
  "id" | "name" | "context_window" | "context_window_options" | "max_tokens" |
  "supports_reasoning" | "reasoning_levels" | "default_reasoning_effort"
>>;

export const providerPresets = {
  deepseek: { label: "DeepSeek", baseURL: "https://api.deepseek.com" },
  openai: { label: "OpenAI", baseURL: "https://api.openai.com/v1" },
  anthropic: { label: "Anthropic", baseURL: "https://api.anthropic.com" },
  gemini: { label: "Gemini", baseURL: "https://generativelanguage.googleapis.com/v1beta" },
} satisfies Record<FaceProviderAdapter, { label: string; baseURL: string }>;

function preset(
  name: string, context_window: number, context_window_options: number[], max_tokens: number,
  reasoning_levels: ModelPreset["reasoning_levels"], default_reasoning_effort: ModelPreset["default_reasoning_effort"],
): ModelPreset {
  return { id: name, name, context_window, context_window_options, max_tokens, supports_reasoning: true,
    reasoning_levels, default_reasoning_effort };
}

const deepseekFlash = preset("deepseek-flash", 384000, [65536, 131072, 262144, 384000], 8192, ["none", "low", "high", "max"], "high");
const geminiTiers = [131072, 262144, 524288, 1048576];

export const modelPresets: Record<FaceProviderAdapter, readonly ModelPreset[]> = {
  deepseek: [
    preset("deepseek-chat", 131072, [32768, 65536, 131072], 8192, ["none", "low", "high", "max"], ""),
    preset("deepseek-reasoner", 131072, [32768, 65536, 131072], 65536, ["low", "high", "max"], "high"),
    deepseekFlash,
    { ...deepseekFlash, id: "ds-v4-flash" },
  ],
  openai: [
    preset("gpt-5.4", 1050000, [128000, 272000, 1050000], 128000, ["none", "low", "medium", "high", "xhigh"], "medium"),
    preset("gpt-5.4-mini", 400000, [64000, 128000, 272000, 400000], 64000, ["none", "low", "medium", "high"], "medium"),
    preset("o3", 200000, [64000, 128000, 200000], 100000, ["low", "medium", "high"], "medium"),
  ],
  anthropic: [
    preset("claude-opus-4-6", 1000000, [200000, 1000000], 128000, ["none", "low", "medium", "high", "max"], "high"),
    preset("claude-sonnet-4-6", 1000000, [200000, 1000000], 64000, ["none", "low", "medium", "high", "max"], "medium"),
  ],
  gemini: [
    preset("gemini-3.1-pro-preview", 1048576, geminiTiers, 65536, ["low", "medium", "high", "xhigh"], "high"),
    preset("gemini-2.5-pro", 1048576, geminiTiers, 65536, ["low", "medium", "high"], "medium"),
    preset("gemini-2.5-flash", 1048576, geminiTiers, 65536, ["none", "low", "medium", "high"], "medium"),
  ],
};
