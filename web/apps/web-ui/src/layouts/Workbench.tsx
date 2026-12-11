import { ArtifactPreviewContext } from "@/components/agent/ArtifactPreviewContext";
import { ArtifactPreviewPanel } from "@/components/agent/ArtifactPreviewPanel";
import { WorkbenchDock, type MobileTab } from "@/components/agent/WorkbenchDock";
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type RefObject } from "react";
import { FaceCommandError, FaceFeature, SDKError, TransportError, type ArtifactRef, type FaceConversationSettingsResult, type FaceSDKState } from "@half-pi/face-web-sdk";
import { ActivityPanel, PendingView } from "../features/activity/ActivityPanel";
import { HandPickerSheet } from "../features/activity/HandPickerSheet";
import type { ActivityTarget } from "../features/activity/activityModel";
import { HandsView } from "../features/activity/HandsView";
import { ChatComposer } from "../features/chat/ChatComposer";
import { ComposerModelControls } from "../features/chat/ComposerModelControls";
import { useComposerAttachments } from "../features/chat/useComposerAttachments";
import { SettingsView, type SettingsSection } from "../features/settings/SettingsView";
import { MessageTimeline } from "../features/chat/MessageTimeline";
import { StatusBanners } from "../features/chat/StatusBanners";
import { WorkspaceHeader } from "../features/chat/WorkspaceHeader";
import { ConversationNav } from "../features/conversations/ConversationNav";
import { useFaceState, useSDK } from "../sdk/SDKProvider";
import { can, displayText, errorCode, pendingApprovals, ready, supports, usageContextWindow } from "../sdk/presentation";
import { replaceConversationLocation } from "../sdk/conversationLocation";
import { useUIPrefs } from "../sdk/uiPrefs";
import { useViewportLayout } from "./useViewportLayout";

export function Workbench({ requested }: { requested: RefObject<string | undefined> }) {
  const sdk = useSDK();
  const state = useFaceState();
  const viewport = useViewportLayout();
  const mobile = viewport.layout === "mobile";
  const [settingsDialog, setSettingsDialog] = useState<{ section: SettingsSection; editModelId?: string }>();
  const [projectFilter, setProjectFilter] = useState("all");
  const [draftProject, setDraftProject] = useState<{ draftId: string; projectId: string }>();
  const [draftHand, setDraftHand] = useState<{ draftId: string; handId: string }>();
  const [sidebar, setSidebar] = useState(true);
  const [activity, setActivity] = useState(false);
  const [previewArtifact, setPreviewArtifact] = useState<{ artifact: ArtifactRef; selectionId: string; generation: number }>();
  const [handAnchor, setHandAnchor] = useState<HTMLButtonElement | null>(null);
  const [activityJump, setActivityJump] = useState<{ target: ActivityTarget; revision: number }>();
  const [mobileTab, setMobileTab] = useState<MobileTab>("conversations");
  const [mobileChat, setMobileChat] = useState(false);
  const [issue, setIssue] = useState<string>();
  const [pendingAttachmentIds, setPendingAttachmentIds] = useState<ReadonlySet<string>>();
  const navigation = useRef(0);
  const listScroll = useRef(0);
  const { id, isDraftNew } = state.selection;
  const { connectionGeneration } = state;
  const canRead = can(state, "face:sessions:read");
  const canPreview = state.authenticated && canRead && supports(state, FaceFeature.Artifacts);
  const activePreview = canPreview && previewArtifact?.selectionId === id && previewArtifact.generation === connectionGeneration
    ? previewArtifact.artifact : undefined;
  const previewView = activePreview && state.artifacts[activePreview.artifact_id];
  const currentPreview = previewView?.conversationId === activePreview?.conversation_id ? previewView : undefined;
  const projectsEnabled = canRead && supports(state, FaceFeature.Projects);
  const selectedProject = projectsEnabled && projectFilter !== "all" && projectFilter !== "unassigned"
    ? state.projects.find(project => project.id === projectFilter) : undefined;
  const activeProjectFilter = selectedProject?.id ?? (projectsEnabled && projectFilter === "unassigned" ? "unassigned" : "all");
  const draftProjectId = isDraftNew && draftProject?.draftId === id && projectsEnabled &&
    state.projects.some(project => project.id === draftProject.projectId) ? draftProject.projectId : undefined;
  const available = ready(state);
  const conversations = state.conversations;
  const knownConversation = !isDraftNew && canRead && state.conversations.some(item => item.conversation_id === id);
  const selectedId = knownConversation && state.timelines[id] ? id : undefined;
  const mayViewHands = can(state, "face:hands:read");
  const handSelectionEnabled = mayViewHands && can(state, "face:sessions:write") && supports(state, FaceFeature.HandSelection);
  const draftHandId = isDraftNew && !draftProjectId && draftHand?.draftId === id
    ? draftHand.handId : undefined;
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

  useLayoutEffect(() => {
    setPreviewArtifact(undefined);
  }, [id, isDraftNew, connectionGeneration, canPreview]);

  const openPreview = useCallback((artifact: ArtifactRef) => {
    setPreviewArtifact({ artifact, selectionId: id, generation: connectionGeneration });
  }, [id, connectionGeneration]);

  function closePreview() {
    setPreviewArtifact(undefined);
  }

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
    const draftId = sdk.conversations.startNewDraft();
    setDraftProject(selectedProject ? { draftId, projectId: selectedProject.id } : undefined);
    setDraftHand(undefined);
    showChat();
  }

  function switchTab(tab: MobileTab) {
    navigation.current++;
    closePreview();
    setActivity(false);
    setHandAnchor(null);
    setActivityJump(undefined);
    setMobileTab(tab);
  }

  function back() {
    switchTab("conversations");
    setMobileChat(false);
  }

  function openSettings(section: SettingsSection = "general", editModelId?: string) {
    setSettingsDialog({ section, editModelId });
  }

  const nav = <ConversationNav mobile={mobile} scroll={listScroll} onOpen={open} onNew={startDraft} onError={setIssue}
    onSettings={mobile ? undefined : () => openSettings()} projectFilter={activeProjectFilter} onProjectFilter={setProjectFilter} />;
  return <ArtifactPreviewContext.Provider value={canPreview ? openPreview : null}><WorkbenchDock {...viewport}
    sidebar={!mobile && sidebar ? nav : undefined}
    mobileTab={mobileTab} onMobileTab={switchTab} pendingCount={pendingCount}
    onSettings={() => openSettings()} onCloseActivity={closeActivity} onClosePreview={closePreview}
    preview={activePreview && <ArtifactPreviewPanel artifact={currentPreview?.artifact ?? activePreview}
      status={currentPreview?.status} onClose={closePreview} returnToActivity={activity} />}
    activity={activity && <ActivityPanel key={`${selectedId}:${activityJump?.revision ?? 0}`} conversationId={selectedId}
      mobile={mobile} initialTarget={initialTarget} onClose={closeActivity} onOpenConversation={conversationId => {
        if (!docked) closeActivity();
        open(conversationId);
      }} />}
    workspace={<>
        {inChat && <WorkspaceHeader key={`header:${id}`} mobile={mobile} sidebar={sidebar} activity={activity && !activePreview} onBack={back}
          onSidebar={() => setSidebar(value => !value)} onActivity={() => {
            if (activePreview) { closePreview(); setActivity(true); }
            else if (activity) closeActivity();
            else setActivity(true);
          }}
          handPickerOpen={Boolean(handAnchor)} onHands={setHandAnchor}
          draftProjectId={draftProjectId}
          draftHandId={draftHandId}
          onOpenSettings={openSettings} />}
        <StatusBanners issue={issue} dismissIssue={() => setIssue(undefined)} />
        {inChat ? <MessageTimeline key={id} state={state} onError={setIssue} mobile={mobile}
          pendingAttachmentIds={pendingAttachmentIds}
          onRun={runId => {
            if (!selectedId) return;
            closePreview();
            setActivityJump(previous => ({ target: { kind: "run", id: runId, conversationId: selectedId },
              revision: (previous?.revision ?? 0) + 1 }));
            setActivity(true);
          }} /> :
          mobileTab === "conversations" ? nav :
            mobileTab === "pending" ? <PendingView onOpen={open} /> : <HandsView onManageHands={() => openSettings("hands")} />}
        <div hidden={!inChat}><ConnectedComposer state={state} mobile={mobile} visible={inChat} onError={setIssue}
          draftProjectId={draftProjectId} draftHandId={draftHandId} onPendingArtifactsChange={setPendingAttachmentIds}
          onOpenModels={modelId => openSettings("models", modelId)}
          onOpenUsage={() => openSettings("usage")} /></div>
    </>}>
    {settingsDialog && <SettingsView initialSection={settingsDialog.section} initialEditModelId={settingsDialog.editModelId}
      mobile={mobile} viewport={{ height: viewport.height, top: viewport.keyboard ? viewport.top : 0 }}
      onClose={() => setSettingsDialog(undefined)} />}
    {handAnchor && mayViewHands && <HandPickerSheet
      mobile={mobile}
      anchor={handAnchor}
      onClose={() => setHandAnchor(null)}
      draftProjectId={draftProjectId}
      onSelectDraftProject={isDraftNew && projectsEnabled
        ? projectId => {
            setDraftProject(projectId ? { draftId: id, projectId } : undefined);
            if (projectId) setDraftHand(undefined);
          }
        : undefined}
      draftHandId={draftHandId}
      onSelectDraftHand={isDraftNew && handSelectionEnabled
        ? handId => {
            setDraftHand(handId ? { draftId: id, handId } : undefined);
            if (handId) setDraftProject(undefined);
          }
        : undefined}
      onOpenProjects={() => openSettings("projects")}
      onOpenHands={() => openSettings("hands")}
    />}
  </WorkbenchDock></ArtifactPreviewContext.Provider>;
}

type ComposerSettings = Pick<FaceConversationSettingsResult, "model_id" | "reasoning_effort" | "context_window">;
type QueuedMessage = {
  text: string;
  artifactIds?: readonly string[];
  mode: "followup" | "interrupt";
  requestId: string;
  phase: "waiting" | "ready" | "paused";
};

function ConnectedComposer({ state, mobile, visible, onError, onOpenModels, onOpenUsage, draftProjectId, draftHandId, onPendingArtifactsChange }: {
  state: FaceSDKState;
  mobile: boolean;
  visible: boolean;
  onOpenModels: (modelId?: string) => void;
  onOpenUsage: () => void;
  draftProjectId?: string;
  draftHandId?: string;
  onPendingArtifactsChange?: (ids: ReadonlySet<string>) => void;
  onError: (code: string) => void;
}) {
  const sdk = useSDK();
  const { id, isDraftNew } = state.selection;
  const timeline = state.timelines[id];
  const stream = timeline?.stream;
  const draft = state.drafts[id];
  const [draftSettings, setDraftSettings] = useState<ComposerSettings>();
  const { prefs: { busySendBehavior } } = useUIPrefs();
  const [queues, setQueues] = useState<ReadonlyMap<string, QueuedMessage>>(new Map());
  const currentQueues = useRef(queues);
  const queued = queues.get(id);
  const [steering, setSteering] = useState<ReadonlySet<string>>(new Set());
  const steeringRef = useRef(new Set<string>());
  const [settingsSaving, setSettingsSaving] = useState<ReadonlySet<string>>(new Set());
  const saving = useRef(new Set<string>());
  const [submitting, setSubmitting] = useState<ReadonlySet<string>>(new Set());
  const sending = useRef(new Set<string>());
  const submitted = useRef<{
    id: string; initialDraft: boolean; requestId?: string; nextIdentical?: string;
    artifactIds?: readonly string[]; clearedArtifacts?: boolean;
  } | null>(null);
  const {
    canAttach, attachments, attachmentIssue, pendingArtifactIds, getAttachments,
    addFiles, removeAttachment, moveConversationAttachments, uploadPendingForConversation, clearSubmittedArtifacts,
  } = useComposerAttachments(sdk, state);

  useLayoutEffect(() => {
    onPendingArtifactsChange?.(pendingArtifactIds);
  }, [onPendingArtifactsChange, pendingArtifactIds]);
  const usable = ready(state);
  const hasChat = can(state, "face:chat");
  const canStop = usable && stream?.phase === "streaming";
  const canChat = hasChat && (!isDraftNew || can(state, "face:sessions:write"));
  const readOnlyNotice = !state.capabilities ? "正在等待当前身份权限同步…" :
    hasChat && !canChat ? "当前身份没有创建对话的权限。请打开已有对话。" : undefined;

  useLayoutEffect(() => {
    const request = stream?.request;
    const local = submitted.current;
    if (!request || !local || (local.id !== id && (!local.initialDraft || stream.originDraftId !== local.id))) return;
    local.id = id;
    local.initialDraft = false;
    if (local.requestId !== request.request_id) {
      local.requestId = request.request_id;
      if (sdk.getState().drafts[id]?.text === request.content) sdk.chat.updateDraft("", id);
    }
    if (stream?.phase === "streaming" && local.artifactIds?.length && !local.clearedArtifacts) {
      local.clearedArtifacts = true;
      clearSubmittedArtifacts(id, local.artifactIds);
    }
  }, [clearSubmittedArtifacts, id, sdk, stream?.phase, stream?.request]);

  useLayoutEffect(() => {
    setDraftSettings(undefined);
  }, [id, isDraftNew]);

  function setQueue(conversationId: string, message?: QueuedMessage) {
    const next = new Map(currentQueues.current);
    if (message) next.set(conversationId, message);
    else next.delete(conversationId);
    currentQueues.current = next;
    setQueues(next);
  }

  useEffect(() => {
    // Observe every queued conversation, including those that are no longer selected.
    for (const [conversationId, message] of currentQueues.current) {
      if (message.phase !== "waiting") continue;
      const timeline = state.timelines[conversationId];
      if (timeline?.stream?.requestId === message.requestId) continue;
      if (timeline?.stream) setQueue(conversationId, { ...message, phase: "paused" });
      else if (timeline?.lastChatStatus === "succeeded" || timeline?.lastChatStatus === "cancelled") {
        setQueue(conversationId, { ...message, phase: "ready" });
      } else if (usable) setQueue(conversationId, { ...message, phase: "paused" });
    }
  }, [state.timelines, usable]);

  useEffect(() => {
    // Keep a completed follow-up queued until that conversation is selected again.
    if (queued?.phase !== "ready" || isDraftNew || !usable || !canChat || stream ||
      sending.current.has(id) || saving.current.has(id) || currentQueues.current.get(id) !== queued) return;
    const current = sdk.getState();
    if (current.selection.id !== id || current.timelines[id]?.stream || !ready(current) || !can(current, "face:chat")) return;
    setQueue(id);
    void send(queued);
  });

  async function changeSettings(patch: Partial<ComposerSettings>) {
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

  async function send(message?: QueuedMessage) {
    const originId = id;
    if (sending.current.has(originId) || saving.current.has(originId)) return;
    const currentItems = message ? [] : getAttachments(originId);
    if (currentItems.some(item => item.status === "uploading" || item.status === "error")) return;
    sending.current.add(originId);
    const pendingDraftSettings = draftSettings;
    const draftText = sdk.getState().drafts[originId]?.text ?? "";
    const local = {
      id: originId, initialDraft: isDraftNew,
      nextIdentical: undefined as string | undefined,
      artifactIds: undefined as readonly string[] | undefined,
      clearedArtifacts: false,
    };
    submitted.current = local;
    setSubmitting(new Set(sending.current));
    try {
      await execute(async () => {
        if (!message && isDraftNew && (currentItems.length > 0 || draftHandId)) {
          if (!draftText.trim()) throw new SDKError("invalid_command");
          const created = await sdk.conversations.create({
            ...(draftProjectId ? { projectId: draftProjectId } : {}),
            ...(draftHandId ? { activeHandId: draftHandId } : {}),
          });
          const targetId = created.conversation_id;
          sending.current.add(targetId);
          setSubmitting(new Set(sending.current));
          local.id = targetId;
          local.initialDraft = false;
          if (currentItems.length > 0) moveConversationAttachments(originId, targetId);
          const current = sdk.getState();
          sdk.chat.updateDraft(current.drafts[originId]?.text ?? draftText, targetId);
          sdk.chat.updateDraft("", originId);
          if (current.selection.id === originId) await sdk.conversations.select(targetId);
          if (currentItems.length > 0) {
            const uploadedIds = await uploadPendingForConversation(targetId);
            if (!uploadedIds) return;
            local.artifactIds = uploadedIds;
          }
          const result = await sendTo(targetId, draftText, {
            ...(pendingDraftSettings ? { settings: pendingDraftSettings } : {}),
            ...(local.artifactIds ? { artifactIds: local.artifactIds } : {}),
          });
          if (result.status === "succeeded") {
            if (local.artifactIds && !local.clearedArtifacts) {
              local.clearedArtifacts = true;
              clearSubmittedArtifacts(targetId, local.artifactIds);
            }
            if (sdk.getState().drafts[targetId]?.text === draftText && !local.nextIdentical) {
              sdk.chat.updateDraft("", targetId);
            }
          }
          return result;
        }
        if (!message && currentItems.length > 0) {
          const uploadedIds = await uploadPendingForConversation(originId);
          if (!uploadedIds) return;
          local.artifactIds = uploadedIds;
          const result = await sendTo(originId, draftText, { artifactIds: uploadedIds });
          if (!local.clearedArtifacts && result.status === "succeeded") {
            local.clearedArtifacts = true;
            clearSubmittedArtifacts(local.id, uploadedIds);
          }
          return result;
        }
        if (isDraftNew && draftProjectId) {
          return sdk.chat.send(draftText, { projectId: draftProjectId, settings: pendingDraftSettings });
        }
        if (isDraftNew && pendingDraftSettings) return sdk.chat.send(undefined, { settings: pendingDraftSettings });
        if (!message) return sdk.chat.send();
        // SDK send(text) stages text in its draft. Preserve any newer text the user typed.
        const { text, artifactIds } = message;
        const prior = sdk.getState().drafts[originId]?.text ?? "";
        local.nextIdentical = prior === text ? prior : undefined;
        local.artifactIds = artifactIds;
        const result = artifactIds?.length ? sdk.chat.send(text, { artifactIds }) : sdk.chat.send(text);
        if (prior !== text && sdk.getState().drafts[originId]?.text === text) sdk.chat.updateDraft(prior, originId);
        return result.catch(error => {
          // A preflight rejection never dispatched the queued text. Retain it for editing.
          const current = sdk.getState();
          if (error instanceof SDKError && ["operation_pending", "invalid_command", "not_ready", "not_permitted"].includes(error.code) &&
            current.connectionGeneration === state.connectionGeneration && !currentQueues.current.has(originId)) {
            setQueue(originId, { ...message, phase: "paused" });
          }
          throw error;
        });
      });
    } finally {
      const current = sdk.getState();
      if (local.nextIdentical && can(current, "face:chat") && current.drafts[local.id]?.text === "") {
        sdk.chat.updateDraft(local.nextIdentical, local.id);
      }
      if (submitted.current === local && !current.timelines[local.id]?.stream) submitted.current = null;
      sending.current.delete(originId);
      sending.current.delete(local.id);
      setSubmitting(new Set(sending.current));
    }
  }

  function sendTo(conversationId: string, text: string, options: Parameters<typeof sdk.chat.send>[1]) {
    const currentText = sdk.getState().drafts[conversationId]?.text ?? "";
    const result = sdk.chat.send(currentText === text ? undefined : text, { ...options, conversationId });
    if (currentText !== text && sdk.getState().drafts[conversationId]?.text === text) {
      sdk.chat.updateDraft(currentText, conversationId);
    }
    return result;
  }

  async function submit() {
    const current = sdk.getState();
    if (current.selection.id !== id || !canChat || !ready(current) || steeringRef.current.has(id)) return;
    const active = current.timelines[id]?.stream;
    if (!active) {
      const message = currentQueues.current.get(id);
      if (!message || message.phase === "paused") await send();
      return;
    }
    const currentItems = getAttachments(id);
    if (currentItems.some(item => item.status === "uploading" || item.status === "error")) return;
    const effectiveBehavior = busySendBehavior === "steer" && (!supports(current, FaceFeature.ChatSteer) || currentItems.length > 0)
      ? "followup" : busySendBehavior;
    if (effectiveBehavior === "block" || currentQueues.current.has(id) ||
      (effectiveBehavior !== "followup" && (active.phase !== "streaming" || active.cancelling))) return;
    const text = current.drafts[id]?.text.trim();
    if (!text) return;
    if (effectiveBehavior === "steer") {
      steeringRef.current.add(id);
      setSteering(new Set(steeringRef.current));
      sdk.chat.updateDraft("", id);
      try {
        const result = await sdk.chat.steer(text, id);
        if (!result.accepted) throw new SDKError("invalid_response");
      } catch (error) {
        const code = errorCode(error);
        if (code === "conflict" || code === "not_found" || (error instanceof TransportError && error.status === 404)) {
          // Mind's terminal event may still be in transit. Send as soon as this conversation is idle.
          setQueue(id, { text, mode: "followup", requestId: active.requestId, phase: "ready" });
        } else {
          const latest = sdk.getState().drafts[id]?.text;
          sdk.chat.updateDraft(latest ? [text, latest].join("\n\n") : text, id);
          if (sdk.getState().authenticated) onError(code);
        }
      } finally {
        steeringRef.current.delete(id);
        setSteering(new Set(steeringRef.current));
      }
      return;
    }
    const queuedArtifactIds = currentItems.flatMap(item => item.artifactId ? [item.artifactId] : []);
    const message: QueuedMessage = {
      text, ...(queuedArtifactIds.length ? { artifactIds: queuedArtifactIds } : {}),
      mode: effectiveBehavior, requestId: active.requestId, phase: "waiting",
    };
    setQueue(id, message);
    if (queuedArtifactIds.length) clearSubmittedArtifacts(id, queuedArtifactIds);
    sdk.chat.updateDraft("", id);
    if (effectiveBehavior === "interrupt") await execute(async () => {
      try {
        await sdk.chat.cancel(id);
      } catch (error) {
        const stream = sdk.getState().timelines[id]?.stream;
        if (currentQueues.current.get(id) === message && stream?.requestId === message.requestId && !stream.cancelling) {
          setQueue(id, { ...message, phase: "paused" });
        }
        throw error;
      }
    });
  }

  function editQueue() {
    const message = currentQueues.current.get(id);
    if (!message) return;
    const draft = sdk.getState().drafts[id]?.text;
    setQueue(id);
    sdk.chat.updateDraft(draft ? [message.text, draft].join("\n\n") : message.text, id);
  }

  const preparing = submitting.has(id) || Boolean(stream?.originDraftId && submitting.has(stream.originDraftId));
  const catalog = supports(state, FaceFeature.Models) ? state.modelCatalog : undefined;
  const savingSettings = settingsSaving.has(id);
  return <ChatComposer key={id} conversationId={id} isDraft={isDraftNew} mobile={mobile} visible={visible} text={draft?.text ?? ""}
    recoveryText={draft?.recoveryText && displayText(draft.recoveryText)} canChat={canChat}
    readOnlyNotice={readOnlyNotice} available={usable}
    canAttach={canAttach} attachments={attachments} attachmentIssue={attachmentIssue}
    onAddFiles={addFiles} onRemoveAttachment={itemId => removeAttachment(itemId, id)}
    sending={preparing || savingSettings} active={Boolean(stream)}
    queuedText={queued?.text} queuedMode={queued?.mode} queuePaused={queued?.phase === "paused"}
    busySendBehavior={busySendBehavior} steerSupported={supports(state, FaceFeature.ChatSteer)}
    steering={steering.has(id)} pendingSteers={stream?.pendingSteers} onEditQueue={editQueue} onCancelQueue={() => setQueue(id)}
    usage={supports(state, FaceFeature.ChatUsage) && can(state, "face:sessions:read") && !isDraftNew ? timeline?.usage : undefined}
    contextWindow={usageContextWindow(state, id)} onOpenUsage={onOpenUsage}
    controls={catalog && <ComposerModelControls catalog={catalog}
      settings={isDraftNew ? draftSettings : state.conversationSettings[id]}
      disabled={Boolean(stream) || !usable || !can(state, "face:sessions:write") || preparing || savingSettings}
      onChange={patch => void changeSettings(patch)} onOpenModels={onOpenModels} />} canStop={canStop}
    stopping={stream?.cancelling} onChange={text => {
      const local = submitted.current;
      if (local?.id === id && stream?.request) {
        local.nextIdentical = text === stream.request.content ? text : undefined;
      }
      sdk.chat.updateDraft(text, id);
    }} onSend={() => void submit()} onStop={() => void execute(() => sdk.chat.cancel(id))} />;
}
