import { FaceFeature, type FaceSDKState, type SandboxInfo } from "@half-pi/face-web-sdk";
import { useEffect, useMemo } from "react";
import { can, displayText, supports } from "../../sdk/presentation";
import { useUIPrefs } from "../../sdk/uiPrefs";
import { describeSandbox } from "./SandboxBadge";

export interface ProjectWorkspaceBinding {
  readonly key: string;
  readonly handId: string;
  readonly workDir?: string;
  readonly label?: string;
  readonly online: boolean;
  readonly isDefault: boolean;
}

export interface ProjectWorkspaceEntry {
  readonly projectId: string;
  readonly projectName: string;
  readonly description?: string;
  readonly defaultHandId?: string;
  readonly bindings: readonly ProjectWorkspaceBinding[];
  readonly distinctHandCount: number;
  readonly onlineHandCount: number;
  readonly hasOnlineHand: boolean;
  readonly targetHandId: string;
  readonly targetWorkDir?: string;
}

export interface HandWorkspaceEntry {
  readonly handId: string;
  readonly workDir?: string;
  readonly hostname?: string;
  readonly osArch?: string;
  readonly online: boolean;
  readonly sandbox?: SandboxInfo;
}

export interface ActiveWorkspaceSummary {
  readonly kind: "project" | "hand" | "none";
  readonly projectId?: string;
  readonly projectName?: string;
  readonly handId?: string;
  readonly workDir?: string;
  readonly compactDir?: string;
  readonly distinctHandCount?: number;
  readonly online: boolean;
  readonly primaryLabel: string;
  readonly secondaryHint?: string;
  readonly statusLabel: "在线" | "离线" | "未选择";
  readonly tooltip: string;
}

const emptyHiddenSet: ReadonlySet<string> = new Set();

export function useHiddenDefaultWorkspaces(state: FaceSDKState) {
  const { prefs: { hiddenDefaultWorkspaces }, updatePrefs } = useUIPrefs();
  const canReadHands = can(state, "face:hands:read");

  useEffect(() => {
    if (!canReadHands || hiddenDefaultWorkspaces.length === 0) return;
    const remaining = hiddenDefaultWorkspaces.filter(id => state.hands[id]?.connected !== true);
    if (remaining.length !== hiddenDefaultWorkspaces.length) {
      updatePrefs({ hiddenDefaultWorkspaces: remaining });
    }
  }, [canReadHands, hiddenDefaultWorkspaces, state.hands, updatePrefs]);

  const hiddenHandIds = useMemo(
    () => (hiddenDefaultWorkspaces.length > 0 ? new Set(hiddenDefaultWorkspaces) : emptyHiddenSet),
    [hiddenDefaultWorkspaces],
  );

  function hideDefaultWorkspace(handId: string) {
    const trimmed = handId.trim();
    if (!trimmed || state.hands[trimmed]?.connected === true || hiddenHandIds.has(trimmed)) return;
    updatePrefs({ hiddenDefaultWorkspaces: [...hiddenDefaultWorkspaces, trimmed] });
  }

  return { hiddenHandIds, hideDefaultWorkspace };
}

export function compactWorkDir(raw?: string): string | undefined {
  if (!raw) return undefined;
  const clean = displayText(raw).trim();
  if (!clean) return undefined;
  const trimmed = clean.length > 1 && /[\\/]$/.test(clean) && !/^[a-zA-Z]:\\$/.test(clean)
    ? clean.replace(/[\\/]+$/, "")
    : clean;
  if (trimmed.length <= 20) return trimmed;
  const parts = trimmed.split(/[\\/]+/).filter(Boolean);
  if (parts.length >= 2) {
    const tailTwo = `…/${parts.slice(-2).join("/")}`;
    if (tailTwo.length <= 24) return tailTwo;
  }
  const last = parts.at(-1);
  return last ? (last.length <= 22 ? `…/${last}` : `…/${last.slice(0, 19)}…`) : `${trimmed.slice(0, 19)}…`;
}

export function resolveConversationProjectId(state: FaceSDKState, draftProjectId?: string): string | undefined {
  if (!supports(state, FaceFeature.Projects) || !can(state, "face:sessions:read")) return undefined;
  const { id, isDraftNew } = state.selection;
  if (isDraftNew) {
    return draftProjectId && state.projects.some(item => item.id === draftProjectId) ? draftProjectId : undefined;
  }
  const settings = state.conversationSettings[id];
  const conversation = state.conversations.find(item => item.conversation_id === id);
  const raw = settings && "project_id" in settings ? settings.project_id : conversation?.project_id;
  return raw && state.projects.some(item => item.id === raw) ? raw : undefined;
}

export function listProjectWorkspaces(state: FaceSDKState): ProjectWorkspaceEntry[] {
  if (!supports(state, FaceFeature.Projects) || !can(state, "face:sessions:read")) return [];
  const canReadHands = can(state, "face:hands:read");
  const entries: ProjectWorkspaceEntry[] = [];

  for (const project of state.projects) {
    const projectName = displayText(project.name) || displayText(project.id);
    const defaultHandId = project.default_hand_id?.trim() || undefined;
    const bindings: ProjectWorkspaceBinding[] = [];
    let defaultMarked = false;

    project.workspaces.forEach((row, index) => {
      const handId = row.hand_id.trim();
      if (!handId) return;
      const hand = canReadHands ? state.hands[handId] : undefined;
      const workDir = row.work_dir.trim()
        ? displayText(row.work_dir.trim())
        : hand?.work_dir?.trim() ? displayText(hand.work_dir.trim()) : undefined;
      const isDefault = Boolean(defaultHandId && handId === defaultHandId && !defaultMarked);
      if (isDefault) defaultMarked = true;
      bindings.push({
        key: `${project.id}:${index}:${handId}:${row.work_dir}`,
        handId,
        workDir,
        label: row.label ? displayText(row.label) : undefined,
        online: hand?.connected === true,
        isDefault,
      });
    });

    if (defaultHandId && !bindings.some(item => item.handId === defaultHandId)) {
      const hand = canReadHands ? state.hands[defaultHandId] : undefined;
      bindings.unshift({
        key: `${project.id}:default:${defaultHandId}`,
        handId: defaultHandId,
        workDir: hand?.work_dir?.trim() ? displayText(hand.work_dir.trim()) : undefined,
        online: hand?.connected === true,
        isDefault: true,
      });
    }

    if (bindings.length === 0) continue;

    const distinctHands = new Set(bindings.map(item => item.handId));
    const onlineHands = new Set(bindings.filter(item => item.online).map(item => item.handId));
    const defaultOnlineBinding = defaultHandId
      ? bindings.find(item => item.handId === defaultHandId && item.online)
      : undefined;
    const firstOnlineBinding = bindings.find(item => item.online);
    const defaultAnyBinding = defaultHandId
      ? bindings.find(item => item.handId === defaultHandId)
      : undefined;
    const target = defaultOnlineBinding ?? firstOnlineBinding ?? defaultAnyBinding ?? bindings[0]!;

    entries.push({
      projectId: project.id,
      projectName,
      description: project.description ? displayText(project.description) : undefined,
      defaultHandId,
      bindings,
      distinctHandCount: distinctHands.size,
      onlineHandCount: onlineHands.size,
      hasOnlineHand: onlineHands.size > 0,
      targetHandId: target.handId,
      targetWorkDir: target.workDir,
    });
  }

  return entries;
}

export function listHandWorkspaces(
  state: FaceSDKState,
  options: { hiddenHandIds?: ReadonlySet<string> } = {},
): HandWorkspaceEntry[] {
  if (!can(state, "face:hands:read")) return [];
  const ids = new Set<string>();
  for (const [id, hand] of Object.entries(state.hands)) {
    if (hand) ids.add(id);
  }
  if (can(state, "face:sessions:read")) {
    for (const conversation of state.conversations) {
      if (conversation.active_hand) ids.add(conversation.active_hand);
    }
  }
  if (can(state, "face:tasks:read")) {
    for (const task of Object.values(state.tasks)) {
      if (task?.hand_id) ids.add(task.hand_id);
    }
  }

  const hidden = options.hiddenHandIds;
  return [...ids]
    .filter(handId => state.hands[handId]?.connected === true || !hidden?.has(handId))
    .sort((a, b) => Number(Boolean(state.hands[b]?.connected)) - Number(Boolean(state.hands[a]?.connected)) || a.localeCompare(b))
    .map(handId => {
      const hand = state.hands[handId];
      const workDir = hand?.work_dir?.trim() ? displayText(hand.work_dir.trim()) : undefined;
      return {
        handId,
        workDir,
        hostname: hand?.hostname ? displayText(hand.hostname) : undefined,
        osArch: hand ? displayText(`${hand.os} / ${hand.arch}`) : undefined,
        online: hand?.connected === true,
        sandbox: hand?.sandbox,
      };
    });
}

export function resolveActiveWorkspace(
  state: FaceSDKState,
  options: { draftProjectId?: string; draftHandId?: string } = {},
): ActiveWorkspaceSummary {
  const { id, isDraftNew } = state.selection;
  const canReadSessions = can(state, "face:sessions:read");
  const canReadHands = can(state, "face:hands:read");
  const conversation = canReadSessions && !isDraftNew
    ? state.conversations.find(item => item.conversation_id === id)
    : undefined;
  const projectId = resolveConversationProjectId(state, options.draftProjectId);
  const draftHand = isDraftNew && !projectId && options.draftHandId?.trim()
    ? options.draftHandId.trim()
    : undefined;
  const activeHand = canReadHands
    ? (isDraftNew ? draftHand : conversation?.active_hand || undefined)
    : undefined;
  const projectWorkspaces = listProjectWorkspaces(state);

  if (projectId) {
    const projectEntry = projectWorkspaces.find(item => item.projectId === projectId);
    if (projectEntry && (!activeHand || projectEntry.bindings.some(item => item.handId === activeHand))) {
      const activeWorkspaceDir = !isDraftNew ? state.conversationSettings[id]?.active_workspace_dir || undefined : undefined;
      const matchedBinding = activeHand
        ? (activeWorkspaceDir
          ? projectEntry.bindings.find(item => item.handId === activeHand && item.workDir === activeWorkspaceDir)
          : undefined) ?? projectEntry.bindings.find(item => item.handId === activeHand)
        : undefined;
      const effectiveHand = matchedBinding?.handId ?? projectEntry.targetHandId;
      const effectiveDir = matchedBinding?.workDir ?? projectEntry.targetWorkDir;
      const compactDir = compactWorkDir(effectiveDir);
      const online = activeHand ? state.hands[activeHand]?.connected === true : projectEntry.hasOnlineHand;
      const statusLabel = online ? "在线" : "离线";
      const safeHand = displayText(effectiveHand);
      const baseHint = compactDir ?? safeHand;
      const secondaryHint = projectEntry.distinctHandCount > 1
        ? `${baseHint} · ${projectEntry.distinctHandCount} 设备`
        : baseHint;
      const bindingsTooltip = projectEntry.bindings
        .map(b => `${displayText(b.handId)}${b.workDir ? `:${b.workDir}` : ""}`)
        .join(", ");
      return {
        kind: "project",
        projectId: projectEntry.projectId,
        projectName: projectEntry.projectName,
        handId: effectiveHand,
        workDir: effectiveDir,
        compactDir,
        distinctHandCount: projectEntry.distinctHandCount,
        online,
        primaryLabel: projectEntry.projectName,
        secondaryHint,
        statusLabel,
        tooltip: `切换工作区 · ${projectEntry.projectName} (${bindingsTooltip} · ${statusLabel})`,
      };
    }
  }

  if (activeHand) {
    const hand = state.hands[activeHand];
    const online = hand?.connected === true;
    const statusLabel = online ? "在线" : "离线";
    const safeHand = displayText(activeHand);
    const workDir = hand?.work_dir?.trim() ? displayText(hand.work_dir.trim()) : undefined;
    const compactDir = compactWorkDir(workDir);
    const sandboxHint = hand?.sandbox ? describeSandbox(hand.sandbox).label : undefined;
    const secondaryHint = compactDir ?? sandboxHint;
    const tooltipParts = [
      "切换工作区",
      safeHand,
      ...(workDir ? [workDir] : []),
      ...(sandboxHint ? [sandboxHint] : []),
      statusLabel,
    ];
    return {
      kind: "hand",
      handId: activeHand,
      workDir,
      compactDir,
      online,
      primaryLabel: safeHand,
      secondaryHint,
      statusLabel,
      tooltip: tooltipParts.join(" · "),
    };
  }

  return {
    kind: "none",
    online: false,
    primaryLabel: "未选工作区",
    statusLabel: "未选择",
    tooltip: "切换工作区 · 未选择",
  };
}
