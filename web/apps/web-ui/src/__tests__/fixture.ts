import { createFaceWebSDK, FaceFeature, type FaceModelListResult, type FaceScope, type FaceSDKState, type FaceWebSDK } from "@half-pi/face-web-sdk";
import { vi } from "vitest";

export const access = (scopes: FaceScope[] = ["face:chat", "face:sessions:read", "face:sessions:write"], features: string[] = []) => ({
  revision: 4,
  identity: { id: "user-1", label: "desk", scopes, profile: "operator" as const },
  features,
  limits: {
    max_chat_content_bytes: 262144, max_chat_delta_bytes: 4096,
    max_chat_stream_bytes: features.includes(FaceFeature.ChatThinking) ? 2621440 : 2097152,
    max_chat_stream_chunks: features.includes(FaceFeature.ChatThinking) ? 4096 : 2048,
    max_message_list_limit: 500, max_tool_args_bytes: 262144, max_tool_output_bytes: 1048576,
  },
});

export function sdkFixture(initial: Partial<FaceSDKState> = {}) {
  const idle = createFaceWebSDK();
  let state = { ...idle.getState(), ...initial };
  idle.dispose();
  const listeners = new Set<() => void>();
  function patch(change: Partial<FaceSDKState>) {
    state = { ...state, ...change };
    for (const listener of listeners) listener();
  }
  const session = () => ({
    authenticated: state.authenticated, label: state.label,
    upstreamGeneration: state.upstreamGeneration, leaseEpoch: state.leaseEpoch,
  });
  const connect = vi.fn<FaceWebSDK["connect"]>(async credentials => {
    patch({ authenticated: true, label: credentials.label, serverUrl: credentials.serverUrl, mindStatus: "ready", tabStatus: "active", capabilities: access() });
    return session();
  });
  const claimActiveTab = vi.fn<FaceWebSDK["claimActiveTab"]>(async () => {
    patch({ tabStatus: "active", mindStatus: "ready" });
  });
  const select = vi.fn<FaceWebSDK["conversations"]["select"]>(async id => {
    const snapshot = {
      conversation_id: id, name: "发布检查", mode: "normal", snapshot_version: 1,
      messages: [], pending_approvals: [], active_runs: [], pending_chats: [], tasks: [], task_history_limit: 0, task_history_truncated: false,
    };
    patch({ selection: { id, isDraftNew: false }, timelines: {
      ...state.timelines, [id]: { messages: [], toolHistory: [], liveTools: [], pendingChats: [], snapshotVersion: 1 },
    } });
    return snapshot;
  });
  const sdk: FaceWebSDK = {
    ...idle, connect, claimActiveTab,
    getState: () => state,
    subscribe: listener => {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
    disconnect: vi.fn(async () => { patch({ authenticated: false }); }),
    conversations: { ...idle.conversations, select },
    chat: { ...idle.chat, updateDraft: (text, id = state.selection.id) => {
      patch({ drafts: { ...state.drafts, [id]: { ...state.drafts[id], text } } });
    }, saveScrollAnchor: vi.fn() },
  };
  return { sdk, patch, connect, select, claimActiveTab };
}

export const phaseConversation = {
  conversation_id: "conv-1", name: "发布检查", mode: "normal", message_count: 0,
  updated_at: "2026-12-08T10:19:00Z", active_hand: "hand-a",
};
export const phaseOnline = {
  authenticated: true, label: "desk", browserStatus: "connected", mindStatus: "ready", tabStatus: "active",
  detailMode: "transparent", selection: { id: phaseConversation.conversation_id, isDraftNew: false },
  conversations: [phaseConversation],
} as const;
export const phaseNow = phaseConversation.updated_at;

export function projectedArgs() {
  return {
    projection_version: "tool_args.v1", bytes: 1024, truncated: true, warnings: ["扫描提醒"],
    fields: {
      path: { state: "show", value: "src/main.go" },
      token: { state: "mask", value: "secret-mask" },
      private: { state: "hide", value: "secret-hide" },
      patch: { state: "preview", preview: "前缀", bytes: 500, value: "secret-preview" },
    },
  } as const;
}

export function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((done, fail) => { resolve = done; reject = fail; });
  return { promise, resolve, reject };
}

export const modelCatalog: FaceModelListResult = {
  can_manage: true,
  default_model_id: "reasoner",
  providers: [{ name: "desk", adapter: "deepseek", base_url: "https://api.deepseek.com", api_key_set: true, updated_at: phaseNow }],
  models: [
    {
      id: "reasoner", name: "Reasoner", provider: "desk", capabilities: ["chat"], context_window: 131072, max_tokens: 4096,
      temperature: 0.6, supports_reasoning: true, reasoning_levels: ["low", "high", "max"], default_reasoning_effort: "high",
      context_window_options: [40000, 65536, 131072], is_default: true,
    },
    {
      id: "fast", name: "Fast", provider: "desk", capabilities: ["chat"], context_window: 32768, max_tokens: 2048,
      temperature: 0.3, supports_reasoning: false, reasoning_levels: [], is_default: false,
    },
  ],
};
