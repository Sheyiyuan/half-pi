import { ClipboardList, MessageSquare, Monitor, Settings2 } from "lucide-react";
import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type RefObject } from "react";
import { FaceCommandError, FaceFeature, type FaceConversationSettingsResult, type FaceSDKState } from "@half-pi/face-web-sdk";
import { ActivityPanel, PendingView } from "../features/activity/ActivityPanel";
import { HandPickerSheet } from "../features/activity/HandPickerSheet";
import type { ActivityTarget } from "../features/activity/activityModel";
import { HandsView } from "../features/activity/HandsView";
import { ChatComposer } from "../features/chat/ChatComposer";
import { ComposerModelControls } from "../features/chat/ComposerModelControls";
import { ModelSettingsView } from "../features/models/ModelSettingsView";
import { MessageTimeline } from "../features/chat/MessageTimeline";
import { StatusBanners } from "../features/chat/StatusBanners";
import { WorkspaceHeader } from "../features/chat/WorkspaceHeader";
import { ConversationNav } from "../features/conversations/ConversationNav";
import { useFaceState, useSDK } from "../sdk/SDKProvider";
import { can, displayText, errorCode, pendingApprovals, ready, supports } from "../sdk/presentation";
import { replaceConversationLocation } from "../sdk/conversationLocation";
import { FocusTrap } from "./FocusTrap";
import { useViewportLayout } from "./useViewportLayout";

type MobileTab = "conversations" | "pending" | "hands";

export function Workbench({ requested }: { requested: RefObject<string | undefined> }) {
  const sdk = useSDK();
  const state = useFaceState();
  const viewport = useViewportLayout();
  const mobile = viewport.layout === "mobile";
  const [modelsDialog, setModelsDialog] = useState<{ modelId?: string }>();
  const hasModels = supports(state, FaceFeature.Models) && (can(state, "face:chat") || can(state, "face:sessions:read"));
  const [sidebar, setSidebar] = useState(true);
  const [activity, setActivity] = useState(false);
  const [handAnchor, setHandAnchor] = useState<HTMLButtonElement | null>(null);
  const [activityJump, setActivityJump] = useState<{ target: ActivityTarget; revision: number }>();
  const [mobileTab, setMobileTab] = useState<MobileTab>("conversations");
  const [mobileChat, setMobileChat] = useState(false);
  const [issue, setIssue] = useState<string>();
  const navigation = useRef(0);
  const listScroll = useRef(0);
  const { id, isDraftNew } = state.selection;
  const canRead = can(state, "face:sessions:read");
  const available = ready(state);
  const conversations = state.conversations;
  const knownConversation = !isDraftNew && canRead && state.conversations.some(item => item.conversation_id === id);
  const selectedId = knownConversation && state.timelines[id] ? id : undefined;
  const mayViewHands = can(state, "face:hands:read");
  const inChat = !mobile || (mobileTab === "conversations" && mobileChat);
  const docked = activity && viewport.layout === "wide";
  const pendingCount = pendingApprovals(state).length;
  const initialTarget = activityJump?.target.conversationId === selectedId ? activityJump?.target : undefined;

  function closeActivity() {
    setActivity(false);
    setActivityJump(undefined);
  }

  useLayoutEffect(() => {
    if (mobile) {
      setActivity(false);
      setActivityJump(undefined);
    }
  }, [mobile]);

  useLayoutEffect(() => {
    replaceConversationLocation(selectedId);
  }, [selectedId]);

  useEffect(() => {
    const target = requested.current;
    if (!target || !available) return;
    if (!canRead || !conversations.some(item => item.conversation_id === target)) {
      requested.current = undefined;
      setIssue("conversation_not_found");
      return;
    }
    requested.current = undefined;
    const attempt = ++navigation.current;
    void sdk.conversations.select(target).then(() => {
      if (attempt !== navigation.current) return;
      setMobileTab("conversations");
      setMobileChat(true);
    }).catch(error => {
      if (attempt !== navigation.current || !sdk.getState().authenticated) return;
      if (errorCode(error) === "disconnected" && !ready(sdk.getState())) requested.current = target;
      else setIssue(errorCode(error));
    });
  }, [available, canRead, conversations, requested, sdk]);

  function showChat() {
    setMobileTab("conversations");
    setMobileChat(true);
    setIssue(undefined);
  }

  function open(conversationId: string) {
    if (!canRead || !state.conversations.some(value => value.conversation_id === conversationId)) return;
    requested.current = undefined;
    const attempt = ++navigation.current;
    if (selectedId === conversationId) { showChat(); return; }
    void sdk.conversations.select(conversationId).then(() => {
      if (attempt === navigation.current) showChat();
    }).catch(error => {
      if (attempt === navigation.current) setIssue(errorCode(error));
    });
  }

  function startDraft() {
    requested.current = undefined;
    navigation.current++;
    sdk.conversations.startNewDraft();
    showChat();
  }

  function switchTab(tab: MobileTab) {
    navigation.current++;
    setActivity(false);
    setHandAnchor(null);
    setActivityJump(undefined);
    setMobileTab(tab);
  }

  function back() {
    switchTab("conversations");
    setMobileChat(false);
  }

  const style = {
    "--hp-viewport-height": `${viewport.height}px`,
    "--hp-viewport-top": `${viewport.keyboard ? viewport.top : 0}px`,
  } as CSSProperties;
  const openModels = (modelId?: string) => setModelsDialog({ modelId });
  const nav = <ConversationNav mobile={mobile} scroll={listScroll} onOpen={open} onNew={startDraft} onError={setIssue} onModels={hasModels && !mobile ? openModels : undefined} />;
  return <div className="workbench" data-layout={viewport.layout} data-keyboard={viewport.keyboard} style={style}>
    <div className="workbench-body" data-sidebar={!mobile && sidebar} data-activity={docked}>
      {!mobile && sidebar && nav}
      <main className="workspace">
        {inChat && <WorkspaceHeader key={`header:${id}`} mobile={mobile} sidebar={sidebar} activity={activity} onBack={back}
          onSidebar={() => setSidebar(value => !value)} onActivity={() => { if (activity) closeActivity(); else setActivity(true); }}
          handPickerOpen={Boolean(handAnchor)} onHands={setHandAnchor} />}
        <StatusBanners issue={issue} dismissIssue={() => setIssue(undefined)} />
        {inChat ? <MessageTimeline key={id} state={state} onError={setIssue} mobile={mobile} onRun={runId => {
          if (!selectedId) return;
          setActivityJump(previous => ({ target: { kind: "run", id: runId, conversationId: selectedId },
            revision: (previous?.revision ?? 0) + 1 }));
          setActivity(true);
        }} /> :
          mobileTab === "conversations" ? nav :
            mobileTab === "pending" ? <PendingView onOpen={open} /> : <HandsView />}
        <div hidden={!inChat}><ConnectedComposer state={state} mobile={mobile} visible={inChat} onError={setIssue}
          onOpenModels={openModels} /></div>
      </main>
      {docked && <ActivityPanel key={`${selectedId}:${activityJump?.revision ?? 0}`} conversationId={selectedId} initialTarget={initialTarget}
        onClose={closeActivity} onOpenConversation={open} />}
    </div>
    {mobile && !viewport.keyboard && <nav className="bottom-nav" data-models={hasModels} aria-label="工作台导航">
      <button type="button" aria-current={mobileTab === "conversations" ? "page" : undefined} onClick={() => switchTab("conversations")}>
        <MessageSquare size={19} />对话
      </button>
      <button type="button" aria-current={mobileTab === "pending" ? "page" : undefined} onClick={() => switchTab("pending")}>
        <span className="bottom-icon"><ClipboardList size={19} />
          {pendingCount > 0 && <span className="count-badge">{pendingCount}</span>}</span>待处理
      </button>
      <button type="button" aria-current={mobileTab === "hands" ? "page" : undefined} onClick={() => switchTab("hands")}>
        <Monitor size={19} />设备
      </button>
      {hasModels && <button type="button" aria-haspopup="dialog" onClick={() => openModels()}>
        <Settings2 size={19} aria-hidden="true" />模型配置
      </button>}
    </nav>}
    {modelsDialog && hasModels && <ModelSettingsView key={modelsDialog.modelId} initialEditModelId={modelsDialog.modelId}
      onClose={() => setModelsDialog(undefined)} />}
    {activity && !docked && <FocusTrap label="会话活动" className="activity-drawer" onClose={closeActivity}>
      <ActivityPanel key={`${selectedId}:${activityJump?.revision ?? 0}`} conversationId={selectedId} mobile={mobile}
        initialTarget={initialTarget} onClose={closeActivity} onOpenConversation={conversationId => {
          closeActivity();
          open(conversationId);
        }} />
    </FocusTrap>}
    {handAnchor && mayViewHands && <HandPickerSheet mobile={mobile} anchor={handAnchor} onClose={() => setHandAnchor(null)} />}
  </div>;
}

function ConnectedComposer({ state, mobile, visible, onError, onOpenModels }: {
  state: FaceSDKState;
  mobile: boolean;
  visible: boolean;
  onOpenModels: (modelId?: string) => void;
  onError: (code: string) => void;
}) {
  const sdk = useSDK();
  const { id, isDraftNew } = state.selection;
  const stream = state.timelines[id]?.stream;
  const draft = state.drafts[id];
  const [draftSettings, setDraftSettings] = useState<FaceConversationSettingsResult>();
  const [settingsSaving, setSettingsSaving] = useState<ReadonlySet<string>>(new Set());
  const saving = useRef(new Set<string>());
  const [submitting, setSubmitting] = useState<ReadonlySet<string>>(new Set());
  const submitted = useRef<{ id: string; initialDraft: boolean; requestId?: string; nextIdentical?: string } | null>(null);
  const usable = ready(state);
  const hasChat = can(state, "face:chat");
  const canChat = hasChat && (!isDraftNew || can(state, "face:sessions:write"));
  const readOnlyNotice = !state.capabilities ? "正在等待当前身份权限同步…" :
    hasChat && !canChat ? "当前身份没有创建对话的权限。请打开已有对话。" : undefined;

  useLayoutEffect(() => {
    const request = stream?.request;
    const local = submitted.current;
    if (!request || !local || (local.id !== id && !local.initialDraft)) return;
    if (local.requestId === request.request_id) return;
    local.id = id;
    local.requestId = request.request_id;
    if (sdk.getState().drafts[id]?.text === request.content) sdk.chat.updateDraft("", id);
  }, [id, sdk, stream?.request]);

  useLayoutEffect(() => {
    setDraftSettings(undefined);
  }, [id, isDraftNew]);

  async function changeSettings(patch: Partial<FaceConversationSettingsResult>) {
    if (isDraftNew) {
      setDraftSettings(previous => ({ model_id: "", reasoning_effort: "", context_window: 0, ...previous, ...patch }));
      return;
    }
    if (saving.current.has(id)) return;
    saving.current.add(id);
    setSettingsSaving(new Set(saving.current));
    try {
      await execute(() => sdk.models.setConversationSettings(id, patch));
    } finally {
      saving.current.delete(id);
      setSettingsSaving(new Set(saving.current));
    }
  }

  async function execute(action: () => Promise<unknown>) {
    try { await action(); } catch (error) {
      if (sdk.getState().authenticated && !(error instanceof FaceCommandError && error.chatResult)) onError(errorCode(error));
    }
  }

  async function send() {
    if (submitting.has(id) || saving.current.has(id)) return;
    const local = { id, initialDraft: isDraftNew, nextIdentical: undefined as string | undefined };
    submitted.current = local;
    setSubmitting(previous => new Set(previous).add(id));
    try {
      await execute(() => isDraftNew && draftSettings ? sdk.chat.send(undefined, { settings: draftSettings }) : sdk.chat.send());
    } finally {
      const current = sdk.getState();
      if (local.nextIdentical && can(current, "face:chat") && current.drafts[local.id]?.text === "") {
        sdk.chat.updateDraft(local.nextIdentical, local.id);
      }
      if (submitted.current === local && !current.timelines[local.id]?.stream) submitted.current = null;
      setSubmitting(previous => {
        const next = new Set(previous);
        next.delete(id);
        return next;
      });
    }
  }

  const preparing = submitting.has(id) || Boolean(submitted.current?.initialDraft && !stream &&
    !submitted.current.requestId && !isDraftNew && submitting.has(submitted.current.id));
  const catalog = supports(state, FaceFeature.Models) ? state.modelCatalog : undefined;
  const savingSettings = settingsSaving.has(id);
  return <ChatComposer key={id} conversationId={id} isDraft={isDraftNew} mobile={mobile} visible={visible} text={draft?.text ?? ""}
    recoveryText={draft?.recoveryText && displayText(draft.recoveryText)} canChat={canChat}
    readOnlyNotice={readOnlyNotice} available={usable}
    sending={preparing || savingSettings} active={Boolean(stream)}
    controls={catalog && <ComposerModelControls catalog={catalog}
      settings={isDraftNew ? draftSettings : state.conversationSettings[id]}
      disabled={Boolean(stream) || !usable || !can(state, "face:sessions:write") || preparing || savingSettings}
      onChange={patch => void changeSettings(patch)} onOpenModels={onOpenModels} />} canStop={usable && stream?.phase === "streaming"}
    stopping={stream?.cancelling} onChange={text => {
      const local = submitted.current;
      if (local?.id === id && stream?.request) {
        local.nextIdentical = text === stream.request.content ? text : undefined;
      }
      sdk.chat.updateDraft(text, id);
    }} onSend={() => void send()} onStop={() => void execute(() => sdk.chat.cancel(id))} />;
}
