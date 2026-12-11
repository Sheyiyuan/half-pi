import { createFaceWebSDK, FaceFeature, type FaceHandCredentialSummary, type FaceModelListResult, type FaceProject, type FaceSecretMeta, type FaceSessionUsage, type FaceScope, type FaceSDKState, type FaceWebSDK } from "@half-pi/face-web-sdk";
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
    authenticated: state.authenticated, label: state.label, serverUrl: state.serverUrl,
    upstreamGeneration: state.upstreamGeneration, leaseEpoch: 0,
  });
  const connect = vi.fn<FaceWebSDK["connect"]>(async credentials => {
    const capabilities = access();
    patch({ authenticated: true, label: capabilities.identity.label, serverUrl: credentials.serverUrl, mindStatus: "ready", capabilities });
    return session();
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
  let nextProject = 0;
  let nextDraft = 0;
  let nextCreated = 0;
  const create = vi.fn<FaceWebSDK["conversations"]["create"]>(async (options = {}) => {
    const id = `conv-new-${++nextCreated}`;
    const created = {
      conversation_id: id,
      name: options.name ?? "新对话",
      mode: "normal" as const,
      message_count: 0,
      updated_at: phaseNow,
      ...(options.activeHandId ? { active_hand: options.activeHandId } : {}),
      ...(options.projectId ? { project_id: options.projectId } : {}),
    };
    patch({ conversations: [...state.conversations, created] });
    return created;
  });
  const startNewDraft = vi.fn<FaceWebSDK["conversations"]["startNewDraft"]>(() => {
    const id = `draft-${++nextDraft}`;
    patch({ selection: { id, isDraftNew: true }, drafts: { ...state.drafts, [id]: { text: "" } } });
    return id;
  });
  const projects = {
    refresh: vi.fn<FaceWebSDK["projects"]["refresh"]>(async () => state.projects.map(project => ({ ...project, workspaces: [...project.workspaces] }))),
    upsert: vi.fn<FaceWebSDK["projects"]["upsert"]>(async input => {
      const existing = state.projects.find(item => item.id === input.id);
      const project: FaceProject = {
        ...input, id: input.id ?? `project-${++nextProject}`, workspaces: input.workspaces ?? [],
        created_at: existing?.created_at ?? phaseNow, updated_at: phaseNow,
      };
      patch({ projects: existing ? state.projects.map(item => item.id === existing.id ? project : item) : [...state.projects, project] });
      return project;
    }),
    delete: vi.fn<FaceWebSDK["projects"]["delete"]>(async id => {
      patch({ projects: state.projects.filter(item => item.id !== id) });
    }),
  };
  const settings = {
    refresh: vi.fn<FaceWebSDK["settings"]["refresh"]>(async () => state.workspaceSettings ?? { default_mode: "normal", can_manage: false }),
    update: vi.fn<FaceWebSDK["settings"]["update"]>(async input => {
      const settingsPatch = typeof input === "string" ? { default_mode: input } : input;
      const current = state.workspaceSettings ?? { default_mode: "normal", can_manage: true };
      const result = { ...current, ...settingsPatch };
      patch({ workspaceSettings: result });
      return result;
    }),
  };
  const setConversationSettings = vi.fn<FaceWebSDK["models"]["setConversationSettings"]>(async (id, settings) => {
    const result = { model_id: "", reasoning_effort: "" as const, context_window: 0, ...state.conversationSettings[id], ...settings };
    patch({ conversationSettings: { ...state.conversationSettings, [id]: result } });
    return result;
  });
  let nextHandCred = 10;
  let handCredentials: FaceHandCredentialSummary[] | undefined;
  const currentHandCredentials = (): FaceHandCredentialSummary[] => {
    if (handCredentials) return handCredentials;
    return Object.values(state.hands).flatMap((hand, index) => hand ? [{
      id: index + 1,
      label: hand.hand_id,
      created_at: phaseNow,
      connected: hand.connected === true,
    }] : []);
  };
  const hands: FaceWebSDK["hands"] = {
    ...idle.hands,
    select: vi.fn<FaceWebSDK["hands"]["select"]>(async (conversationId, handId) => {
      patch({
        conversations: state.conversations.map(item =>
          item.conversation_id === conversationId ? { ...item, active_hand: handId } : item,
        ),
      });
      return { conversation_id: conversationId, active_hand: handId };
    }),
    listCredentials: vi.fn<FaceWebSDK["hands"]["listCredentials"]>(async () => ({
      credentials: currentHandCredentials(),
      hand_url: "grpcs://127.0.0.1:15708",
    })),
    add: vi.fn<FaceWebSDK["hands"]["add"]>(async label => {
      const id = ++nextHandCred;
      const entry: FaceHandCredentialSummary = { id, label, created_at: phaseNow, connected: false };
      handCredentials = [...currentHandCredentials(), entry];
      return {
        id,
        label,
        token: "a".repeat(32),
        application_key: "c".repeat(32),
        created_at: phaseNow,
        hand_url: "grpcs://127.0.0.1:15708",
      };
    }),
    remove: vi.fn<FaceWebSDK["hands"]["remove"]>(async target => {
      const list = currentHandCredentials();
      const found = list.find(item => (target.id !== undefined && item.id === target.id) || (target.label && item.label === target.label));
      const label = found?.label ?? target.label ?? "unknown";
      const id = found?.id ?? target.id ?? 1;
      const wasConnected = Boolean(state.hands[label]?.connected || found?.connected);
      handCredentials = list.filter(item => item.id !== id);
      if (state.hands[label]) {
        const nextHands = { ...state.hands };
        delete nextHands[label];
        patch({ hands: nextHands });
      }
      return { id, label, disconnected: wasConnected };
    }),
  };
  let nextSecret = 0;
  let storedSecrets: FaceSecretMeta[] = [];
  const secretValues = new Map<string, string>();
  const secrets: FaceWebSDK["secrets"] = {
    list: vi.fn<FaceWebSDK["secrets"]["list"]>(async () => ({
      secrets: storedSecrets.map(item => ({ ...item, allowed_hands: [...item.allowed_hands] })),
    })),
    upsert: vi.fn<FaceWebSDK["secrets"]["upsert"]>(async input => {
      const existing = storedSecrets.find(item => item.name === input.name);
      const saved: FaceSecretMeta = {
        id: existing?.id ?? `sec_fixture_${++nextSecret}`,
        name: input.name,
        description: input.description?.trim() ?? "",
        kind: input.kind,
        version: existing ? existing.version + 1 : 1,
        allowed_hands: [...(input.allowed_hands ?? [])],
        require_confirm: input.require_confirm ?? true,
        created_at: existing?.created_at ?? phaseNow,
        updated_at: phaseNow,
      };
      storedSecrets = existing
        ? storedSecrets.map(item => item.name === input.name ? saved : item)
        : [...storedSecrets, saved];
      secretValues.set(input.name, input.value ?? input.value_base64 ?? "");
      return { secret: saved };
    }),
    verify: vi.fn<FaceWebSDK["secrets"]["verify"]>(async input => ({
      name: input.name,
      matched: secretValues.get(input.name) === (input.candidate ?? input.candidate_base64 ?? ""),
    })),
    delete: vi.fn<FaceWebSDK["secrets"]["delete"]>(async name => {
      const existed = storedSecrets.some(item => item.name === name);
      storedSecrets = storedSecrets.filter(item => item.name !== name);
      secretValues.delete(name);
      return { name, deleted: existed };
    }),
  };
  const sdk: FaceWebSDK = {
    ...idle, connect,
    getState: () => state,
    subscribe: listener => {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
    disconnect: vi.fn(async () => { patch({ authenticated: false }); }),
    conversations: { ...idle.conversations, create, select, startNewDraft },
    projects, settings, hands, secrets,
    models: { ...idle.models, setConversationSettings },
    chat: { ...idle.chat, steer: vi.fn(async (_text, id = state.selection.id) => ({
      conversation_id: id, target_request_id: state.timelines[id]?.stream?.requestId ?? "chat", steer_id: "steer", accepted: true,
    })), updateDraft: (text, id = state.selection.id) => {
      patch({ drafts: { ...state.drafts, [id]: { ...state.drafts[id], text } } });
    }, saveScrollAnchor: vi.fn() },
  };
  return { sdk, patch, connect, select, projects, settings, hands, secrets, startNewDraft, setConversationSettings };
}

export const phaseConversation = {
  conversation_id: "conv-1", name: "发布检查", mode: "normal", message_count: 0,
  updated_at: "2026-12-08T10:19:00Z", active_hand: "hand-a",
};
export const phaseOnline = {
  authenticated: true, label: "desk", browserStatus: "connected", mindStatus: "ready",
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
  presets: {
    updated_at: "2026-12-08",
    providers: [
      { name: "deepseek", display_name: "DeepSeek", adapter: "deepseek", base_url: "https://api.deepseek.com", env_key: "LLM_DEEPSEEK_API_KEY" },
      { name: "openai", display_name: "OpenAI", adapter: "openai", base_url: "https://api.openai.com/v1", env_key: "LLM_OPENAI_API_KEY" },
      { name: "anthropic", display_name: "Anthropic", adapter: "anthropic", base_url: "https://api.anthropic.com", env_key: "LLM_ANTHROPIC_API_KEY" },
      { name: "gemini", display_name: "Gemini", adapter: "gemini", base_url: "https://generativelanguage.googleapis.com/v1beta", env_key: "LLM_GEMINI_API_KEY" },
    ],
    models: [
      {
        id: "ds-v4-flash", name: "deepseek-flash", display_name: "DeepSeek Flash", provider: "deepseek",
        context_window: 384000, max_tokens: 8192, context_window_options: [65536, 131072, 262144, 384000],
        supports_reasoning: true, reasoning_levels: ["none", "low", "high", "max"], default_reasoning_effort: "high",
      },
      {
        id: "gpt-5.4", name: "GPT-5.4", display_name: "GPT-5.4", provider: "openai",
        context_window: 1050000, max_tokens: 128000, context_window_options: [128000, 272000, 1050000],
        supports_reasoning: true, reasoning_levels: ["low", "medium", "high", "xhigh"], default_reasoning_effort: "medium",
      },
      {
        id: "claude-sonnet-4-6", name: "Claude Sonnet 4.6", display_name: "Claude Sonnet 4.6", provider: "anthropic",
        context_window: 1000000, max_tokens: 64000, context_window_options: [200000, 1000000],
        supports_reasoning: true, reasoning_levels: ["low", "medium", "high"], default_reasoning_effort: "medium",
      },
      {
        id: "gemini-2.5-pro", name: "Gemini 2.5 Pro", display_name: "Gemini 2.5 Pro", provider: "gemini",
        context_window: 1048576, max_tokens: 65536, context_window_options: [131072, 262144, 1048576],
        supports_reasoning: true, reasoning_levels: ["low", "medium", "high"], default_reasoning_effort: "high",
      },
    ],
  },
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

export const emptyTimeline: NonNullable<FaceSDKState["timelines"][string]> = {
  messages: [], toolHistory: [], liveTools: [], pendingChats: [], snapshotVersion: 1,
};

export const usageFixture: FaceSessionUsage = {
  last_turn: { input_tokens: 18200, cache_read_tokens: 17108, cache_write_tokens: 204, output_tokens: 800, context_window: 1048576 },
  cumulative: { input_tokens: 30000, cache_read_tokens: 18000, output_tokens: 1300 },
  turns: 2,
};

export const projectFixture: FaceProject = {
  id: "release-project", name: "发布项目", description: "验证发布配置",
  workspaces: [{ hand_id: "hand-a", work_dir: "/work/release", label: "主目录" }],
  default_hand_id: "hand-a", default_mode: "strict", default_model_id: "reasoner",
  created_at: phaseNow, updated_at: phaseNow,
};
