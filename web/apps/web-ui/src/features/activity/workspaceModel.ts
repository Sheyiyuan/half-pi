import { FaceFeature, type FaceSDKState } from "@half-pi/face-web-sdk";
import { can, displayText, supports } from "../../sdk/presentation";

export interface ProjectWorkspaceEntry {
  readonly key: string;
  readonly projectId: string;
  readonly projectName: string;
  readonly workspaceLabel?: string;
  readonly handId: string;
  readonly workDir?: string;
  readonly online: boolean;
  readonly osArch?: string;
}

export interface HandWorkspaceEntry {
  readonly handId: string;
  readonly workDir?: string;
  readonly hostname?: string;
  readonly osArch?: string;
  readonly online: boolean;
}

export interface ActiveWorkspaceSummary {
  readonly kind: "project" | "hand" | "none";
  readonly projectId?: string;
  readonly projectName?: string;
  readonly workspaceKey?: string;
  readonly workspaceLabel?: string;
  readonly handId?: string;
  readonly workDir?: string;
  readonly compactDir?: string;
  readonly online: boolean;
  readonly primaryLabel: string;
  readonly secondaryHint?: string;
  readonly statusLabel: "在线" | "离线" | "未选择";
  readonly tooltip: string;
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
    if (project.workspaces.length > 0) {
      project.workspaces.forEach((row, index) => {
        const handId = row.hand_id.trim();
        if (!handId) return;
        const hand = canReadHands ? state.hands[handId] : undefined;
        const workDir = row.work_dir.trim()
          ? displayText(row.work_dir.trim())
          : hand?.work_dir ? displayText(hand.work_dir) : undefined;
        entries.push({
          key: `${project.id}:${index}:${handId}:${row.work_dir}`,
          projectId: project.id,
          projectName,
          workspaceLabel: row.label ? displayText(row.label) : undefined,
          handId,
          workDir,
          online: hand?.connected === true,
          osArch: hand ? displayText(`${hand.os} / ${hand.arch}`) : undefined,
        });
      });
    } else if (project.default_hand_id?.trim()) {
      const handId = project.default_hand_id.trim();
      const hand = canReadHands ? state.hands[handId] : undefined;
      entries.push({
        key: `${project.id}:default:${handId}`,
        projectId: project.id,
        projectName,
        handId,
        workDir: hand?.work_dir ? displayText(hand.work_dir) : undefined,
        online: hand?.connected === true,
        osArch: hand ? displayText(`${hand.os} / ${hand.arch}`) : undefined,
      });
    }
  }
  return entries;
}

export function listHandWorkspaces(state: FaceSDKState): HandWorkspaceEntry[] {
  if (!can(state, "face:hands:read")) return [];
  const conversationId = state.selection.isDraftNew ? undefined : state.selection.id;
  const selected = can(state, "face:sessions:read")
    ? state.conversations.find(item => item.conversation_id === conversationId)?.active_hand
    : undefined;
  const ids = new Set<string>();
  for (const [id, hand] of Object.entries(state.hands)) {
    if (hand) ids.add(id);
  }
  if (selected) ids.add(selected);
  if (can(state, "face:tasks:read")) {
    for (const task of Object.values(state.tasks)) {
      if (task?.hand_id) ids.add(task.hand_id);
    }
  }
  return [...ids]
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
      };
    });
}

export function resolveActiveWorkspace(
  state: FaceSDKState,
  options: { draftProjectId?: string; preferredWorkspaceKey?: string } = {},
): ActiveWorkspaceSummary {
  const { id, isDraftNew } = state.selection;
  const canReadSessions = can(state, "face:sessions:read");
  const canReadHands = can(state, "face:hands:read");
  const conversation = canReadSessions && !isDraftNew
    ? state.conversations.find(item => item.conversation_id === id)
    : undefined;
  const activeHand = canReadHands && conversation?.active_hand ? conversation.active_hand : undefined;
  const projectId = resolveConversationProjectId(state, options.draftProjectId);
  const projectWorkspaces = listProjectWorkspaces(state);

  if (projectId) {
    const candidates = projectWorkspaces.filter(item => item.projectId === projectId);
    const project = state.projects.find(item => item.id === projectId);
    const activeWorkspaceDir = !isDraftNew ? state.conversationSettings[id]?.active_workspace_dir || undefined : undefined;
    let matched: ProjectWorkspaceEntry | undefined;
    if (activeHand) {
      matched = candidates.find(item => item.handId === activeHand && item.key === options.preferredWorkspaceKey)
        ?? (activeWorkspaceDir ? candidates.find(item => item.handId === activeHand && item.workDir === activeWorkspaceDir) : undefined)
        ?? candidates.find(item => item.handId === activeHand);
    } else if (isDraftNew) {
      matched = candidates.find(item => item.key === options.preferredWorkspaceKey)
        ?? (project?.default_hand_id ? candidates.find(item => item.handId === project.default_hand_id) : undefined)
        ?? candidates[0];
    }
    if (matched) {
      const compactDir = compactWorkDir(matched.workDir);
      const statusLabel = matched.online ? "在线" : "离线";
      const safeHand = displayText(matched.handId);
      return {
        kind: "project",
        projectId: matched.projectId,
        projectName: matched.projectName,
        workspaceKey: matched.key,
        workspaceLabel: matched.workspaceLabel,
        handId: matched.handId,
        workDir: matched.workDir,
        compactDir,
        online: matched.online,
        primaryLabel: matched.projectName,
        secondaryHint: compactDir ?? safeHand,
        statusLabel,
        tooltip: `切换工作区 · ${matched.projectName} (${safeHand}${matched.workDir ? ` · ${matched.workDir}` : ""} · ${statusLabel})`,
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
    return {
      kind: "hand",
      handId: activeHand,
      workDir,
      compactDir,
      online,
      primaryLabel: safeHand,
      secondaryHint: compactDir,
      statusLabel,
      tooltip: `切换工作区 · ${safeHand}${workDir ? ` · ${workDir}` : ""} · ${statusLabel}`,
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
