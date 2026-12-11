import { utf8Bytes, type Infer } from "./schema.js";
import { parseArtifactRef, validArtifactID, validArtifactRef, validChatArtifactIDs } from "./artifacts.js";
import * as p from "./wire.js";
import type { CommandType, DomainEvent, ResultOperation } from "./validators.js";

const projection = "tool-display.v1";
const digest = (value: string | undefined) => !!value && /^sha256:[a-f0-9]{64}$/.test(value);
const hasID = (value?: string, max = 128) =>
  !!value?.trim() && utf8Bytes(value) <= max && !/[\u0000-\u001f\u007f-\u009f]/.test(value);
const unique = <T>(items: T[]) => new Set(items).size === items.length;
const ascending = <T>(items: T[], before: (a: T, b: T) => boolean) =>
  items.every((item, i) => i === 0 || before(items[i - 1]!, item));
const orderTime = (a: string, b: string) => {
  const milliseconds = Date.parse(a) - Date.parse(b);
  if (milliseconds !== 0) return milliseconds;
  // Go timestamps can differ within the same JavaScript millisecond.
  const fraction = (value: string) => (value.match(/\.(\d+)/)?.[1] ?? "").padEnd(9, "0").slice(3);
  return compare(fraction(a), fraction(b));
};
const compare = (a: string, b: string) => a < b ? -1 : a > b ? 1 : 0;
const toolOrder = (a: p.ToolHistoryProjection, b: p.ToolHistoryProjection) =>
  (orderTime(a.created_at, b.created_at) || a.ordinal - b.ordinal || compare(a.request_id, b.request_id)) < 0;
const msgOrder = (messages: p.FaceMessage[]) =>
  messages.every(m => m.id > 0 && (!m.aborted || m.role === "assistant") && (m.reasoning_content === undefined ||
    (m.role === "assistant" && utf8Bytes(m.reasoning_content) <= p.MAX_REASONING_BYTES))) && ascending(messages, (a, b) => a.seq < b.seq);

function validCapabilities(v: p.FaceCapabilitiesResult): boolean {
  const f = p.FaceFeature;
  const required: [string, string[]][] = [
    [f.DelegationApprovals, [f.Delegations]], [f.DelegationApprovalState, [f.DelegationApprovals]],
    [f.Work, [f.Reports]], [f.WorkControl, [f.Work]], [f.WorkCancel, [f.WorkControl]],
    [f.RuleReports, [f.Reports]], [f.RuleAnalysis, [f.RuleReports, f.Delegations]],
  ];
  const limits = v.limits;
  const thinking = v.features.includes(f.ChatThinking);
  return (v.revision === 3 || v.revision === 4) && v.identity.scopes.length > 0 && unique(v.identity.scopes) &&
    unique(v.features) && required.every(([feature, deps]) =>
      !v.features.includes(feature) || deps.every(dep => v.features.includes(dep))) &&
    limits.max_chat_content_bytes === 256 * 1024 && limits.max_chat_delta_bytes === 4096 &&
    limits.max_chat_stream_bytes === p.MAX_CHAT_STREAM_BYTES + (thinking ? p.MAX_THINKING_STREAM_BYTES : 0) &&
    limits.max_chat_stream_chunks === (thinking ? p.MAX_THINKING_STREAM_CHUNKS : p.MAX_CHAT_STREAM_CHUNKS) &&
    limits.max_message_list_limit === 500 && limits.max_tool_args_bytes === 256 * 1024 &&
    limits.max_tool_output_bytes === 2 ** 20 &&
    (limits.max_artifact_bytes === undefined || v.features.includes(f.Artifacts));
}

function validReceipt(v: p.ChatReceiptGetResult): boolean {
  if (v.state === "terminal") {
    const r = v.result;
    return !!r && r.request_id === v.target_request_id && r.chat_id === v.chat_id &&
      !!r.conversation_id && r.data === undefined &&
      (r.status === "succeeded" ? !!v.history_seq && !r.error && !r.error_code : !!r.error && !!r.error_code);
  }
  if (v.result) return false;
  if (v.state === "history_committed") return !!v.history_seq;
  if (v.state === "expired") return true;
  return !v.history_seq && (v.state !== "unknown" || !v.chat_id);
}

function validRun(v: p.RemoteRunSummary, activeOnly = false): boolean {
  const terminal = ["succeeded", "failed", "rejected", "cancelled", "timed_out", "lost"].includes(v.status);
  return (!activeOnly || !terminal) && terminal === !!v.finished_at &&
    (!v.finished_at || orderTime(v.finished_at, v.created_at) >= 0);
}

function validTask(v: p.TaskSummary): boolean {
  const terminal = !["pending", "running"].includes(v.status);
  const code = terminal && v.status !== "succeeded" ? "task_" + v.status : undefined;
  return terminal === !!v.finished_at && v.error_code === code && (!!code || !v.error) &&
    orderTime(v.updated_at, v.created_at) >= 0 && (!v.started_at || orderTime(v.started_at, v.created_at) >= 0) &&
    (!v.finished_at || (orderTime(v.finished_at, v.started_at ?? v.created_at) >= 0 &&
      orderTime(v.updated_at, v.finished_at) >= 0));
}

function validArgs(args: p.ToolArgsView): boolean {
  return args.projection_version === projection && Object.entries(args.fields).every(([name, f]) => {
    if (!name) return false;
    switch (f.state) {
      case "show": return !f.preview && !f.truncated;
      case "mask": return f.value === "[masked]" && !f.preview && !f.truncated;
      case "hide": return f.value == null && !f.preview && !f.truncated;
      case "preview": return f.value == null;
    }
  });
}

function sameWarnings(a?: string[] | null, b?: string[] | null): boolean {
  return (a?.length ?? 0) === (b?.length ?? 0) && (a ?? []).every((warning, i) => warning === b?.[i]);
}

type ArgsProjection = Pick<p.ToolHistoryProjection, "args" | "projection_version" | "args_bytes" | "args_truncated" | "scan_warnings">;
function validArgsProjection(v: ArgsProjection, merged = false): boolean {
  if (!v.args) return true;
  const a = v.args;
  return v.projection_version === projection && validArgs(a) && (v.args_bytes ?? 0) === a.bytes &&
    (v.args_truncated ?? false) === a.truncated && (merged
      ? (a.warnings ?? []).every(w => v.scan_warnings?.includes(w)) : sameWarnings(v.scan_warnings, a.warnings));
}

function validApproval(v: p.ApprovalRequest): boolean {
  return !!v.reason.trim() && utf8Bytes(v.reason) <= 1024 && (!!v.args || !v.projection_version) && validArgsProjection(v) &&
    (!v.target_node || (hasID(v.target_node, 512) && !!v.run_id && !v.delegation)) &&
    (!v.delegation || (hasID(v.request_id) && digest(v.args_digest) && validBinding(v.delegation)));
}

function validBinding(v: p.DelegationApprovalBinding): boolean {
  return hasID(v.delegation_id) && hasID(v.hand_id) && hasID(v.policy_version, 64) && v.step > 0;
}

function validBlocks(blocks: p.ToolResultBlock[]): boolean {
  return blocks.length <= 8 && blocks.every(b => {
    const size = utf8Bytes(b.content);
    if (b.bytes < size || b.bytes > 2 ** 20 || (b.bytes > size && !b.truncated) ||
      utf8Bytes(b.title ?? "") > 1024 || b.warnings?.some(w => !w || utf8Bytes(w) > 1024)) return false;
    if (b.kind === "diff") return true;
    if (b.kind === "artifact") return !b.truncated && !!parseArtifactRef(b.content);
    try {
      return validCandidates(JSON.parse(b.content));
    } catch {
      return false;
    }
  });
}

type OutputProjection = Pick<p.ToolHistoryProjection, "result" | "projection_version" | "output_digest" | "output_bytes" | "truncated" | "scan_warnings">;
function validOutputProjection(v: OutputProjection, merged = false): boolean {
  if ((v.output_bytes ?? 0) > 0 && !v.output_digest) return false;
  if (!v.result) return true;
  const r = v.result;
  const blocks = r.blocks ?? [];
  return v.projection_version === projection && r.digest === v.output_digest && digest(r.digest) &&
    r.output_bytes === (v.output_bytes ?? 0) && r.output_bytes >= r.stdout_bytes + r.stderr_bytes &&
    r.truncated === (v.truncated ?? false) && validBlocks(blocks) &&
    utf8Bytes(r.stdout ?? "") + utf8Bytes(r.stderr ?? "") + blocks.reduce((n, b) => n + utf8Bytes(b.content), 0) <= 2 ** 20 &&
    (merged ? (r.warnings ?? []).every(w => v.scan_warnings?.includes(w)) : sameWarnings(v.scan_warnings, r.warnings));
}

function validTool(v: p.ToolHistoryProjection): boolean {
  return v.complete === !!v.completed_at && (!v.result || v.complete) &&
    (!!v.args || !!v.result || !v.projection_version) && validArgsProjection(v, true) && validOutputProjection(v, true);
}

function validUsage(v: p.FaceUsage): boolean {
  return v.cache_read_tokens <= v.input_tokens &&
    (v.cache_write_tokens ?? 0) <= v.input_tokens - v.cache_read_tokens;
}

function validSessionUsage(last: p.FaceUsage, cumulative: p.FaceUsage): boolean {
  return validUsage(last) && validUsage(cumulative) &&
    cumulative.input_tokens >= last.input_tokens && cumulative.output_tokens >= last.output_tokens &&
    cumulative.cache_read_tokens >= last.cache_read_tokens &&
    (cumulative.cache_write_tokens ?? 0) >= (last.cache_write_tokens ?? 0);
}

export function validSnapshot(v: p.ConversationSnapshot): boolean {
  const terminalTasks = v.tasks.filter(t => t.finished_at).length;
  return validOptionalLabel(v.project_id) && (!v.usage || validSessionUsage(v.usage.last_turn, v.usage.cumulative)) &&
    msgOrder(v.messages) && v.task_history_limit <= 500 && terminalTasks <= v.task_history_limit &&
    (!v.task_history_truncated || !v.task_history_limit || terminalTasks === v.task_history_limit) &&
    v.pending_approvals.every(a => a.conversation_id === v.conversation_id && validApproval(a)) &&
    v.active_runs.every(r => validRun(r, true)) &&
    v.tasks.every(t => t.conversation_id === v.conversation_id && validTask(t)) &&
    (v.tool_history ?? []).every(validTool) && ascending(v.tool_history ?? [], (a, b) => orderTime(a.created_at, b.created_at) <= 0) &&
    (!v.history?.tool_next_cursor || !!v.tool_history?.length) &&
    (!v.history?.next_before_seq || v.history.next_before_seq === v.messages[0]?.seq);
}

function validWork(v: p.FaceWork): boolean {
  const [first, second] = v.steps;
  if (!hasID(v.work_id) || v.steps.length !== 2 || !first || !second ||
    first.hand_id === second.hand_id || first.task_id === second.task_id) return false;
  const terminal = v.status !== "queued" && v.status !== "running";
  if (terminal ? !hasID(v.report_id) || !!v.control_state || !!v.control_allowed || !!v.cancel_allowed :
    !!v.report_id || (v.control_state === "cancelling" && (!!v.control_allowed || !!v.cancel_allowed))) return false;
  return v.steps.every((s, i) => s.ordinal === i + 1 && hasID(s.hand_id) && hasID(s.task_id, 512) &&
    (!s.attempt_id || hasID(s.attempt_id)) && utf8Bytes(s.conclusion ?? "") <= 1024 && (s.evidence?.length ?? 0) <= 8 &&
    (s.evidence ?? []).every(e => e.id === s.task_id && ["task_status", "task_log", "task_result"].includes(e.kind)));
}

const terminalDelegation = ["succeeded", "failed", "cancelled", "interrupted"];
function validDelegation(v: p.FaceDelegation): boolean {
  const terminal = terminalDelegation.includes(v.status);
  const awaiting = v.status === "awaiting_approval";
  const origin = v.origin === "rule_trigger"
    ? !v.parent_chat_id && hasID(v.trigger_id) && hasID(v.source_report_id) && !awaiting && !v.approval_id && !v.approval_granted
    : hasID(v.parent_chat_id) && !v.trigger_id && !v.source_report_id;
  return origin && hasID(v.delegation_id) && hasID(v.hand_id) &&
    (v.status === "queued" ? !v.started_at && !v.cancel_requested_at : terminal || !!v.started_at) &&
    [v.started_at, v.cancel_requested_at, v.finished_at].every(t => !t || orderTime(t, v.created_at) >= 0) &&
    (terminal ? !!v.finished_at && /^[a-z_]{1,64}$/.test(v.reason ?? "") && hasID(v.report_id) &&
      (v.status !== "cancelled" || !!v.cancel_requested_at)
      : !v.finished_at && !v.reason && !v.conclusion && !v.report_id && !v.evidence?.length && !v.needs_action) &&
    (!v.approval_id || (awaiting && hasID(v.approval_id))) &&
    (!v.approval_granted || (awaiting && !v.approval_id && !v.cancel_requested_at)) &&
    utf8Bytes(v.conclusion ?? "") <= 4096 && !/[\u0000-\u0008\u000b-\u001f\u007f-\u009f]/.test(v.conclusion ?? "") &&
    (v.evidence?.length ?? 0) <= 8 && (v.evidence ?? []).every(e => hasID(e.id, 512)) &&
    unique((v.evidence ?? []).map(e => JSON.stringify([e.id, e.kind])));
}

function validReport(v: p.FaceReport): boolean {
  if (!hasID(v.report_id) || !hasID(v.subject_id) || v.evidence.length > 4 ||
    !v.evidence.every(e => hasID(e.id, 512))) return false;
  switch (v.subject_kind) {
    case "task":
      return v.report_kind === "task_terminal" && ["succeeded", "failed", "cancelled", "timed_out", "lost", "start_not_admitted"].includes(v.outcome) &&
        v.evidence.every(e => e.id === v.subject_id && (e.kind === "task_log" || e.kind === "task_result"));
    case "approval":
      return v.report_kind === "approval_action_required" && v.needs_action &&
        (v.outcome === "expired" || v.outcome === "interrupted") && v.evidence.every(e => e.kind === "chat" || e.kind === "run");
    case "delegation":
      return v.report_kind === "delegation_terminal" && terminalDelegation.includes(v.outcome);
    case "rule_trigger":
      return v.report_kind === "rule_match" && v.outcome === "failed" && v.evidence.length === 1 && v.evidence[0]?.kind === "task_status";
    case "work":
      return v.report_kind === "work_terminal" && terminalDelegation.includes(v.outcome) &&
        v.evidence.length <= 2 && v.evidence.every(e => e.kind === "task_status");
  }
}

function validOutputMetadata(v: p.ToolOutputReference | p.ToolOutputPage): boolean {
  return /^[a-f0-9]{32}$/.test(v.output_id) &&
    (v.status === "available" || v.status === "expired" ? digest(v.digest) : !v.total_bytes && !v.digest);
}

function validLog(v: p.TaskLogResult): boolean {
  const size = v.data.length / 4 * 3 - (v.data.endsWith("==") ? 2 : v.data.endsWith("=") ? 1 : 0);
  const bytes = v.data_bytes ?? 0;
  return bytes <= 65536 && (size === 0 || size === bytes) && digest(v.digest) && v.next_offset === v.offset + bytes;
}

const pathName = (v: string) => !!v && !/[/\\:\u0000-\u001f\u007f-\u009f]/.test(v);
const relativePath = (v: string) => v.split("/").every(part => part !== "." && part !== ".." && pathName(part));

function validCandidates(value: unknown): boolean {
  if (!Array.isArray(value) || value.length > 50 || !value.every(p.PathCandidate)) return false;
  return value.every(v => pathName(v.name) && relativePath(v.path)) && unique(value.map(v => v.path)) &&
    ascending(value, (a, b) => a.is_dir !== b.is_dir ? a.is_dir : a.name <= b.name);
}

const validSeqRange = (from: number, to: number) => from === 0 ? to === 0 : to >= from;

function validCompact(v: p.FaceCompactResult): boolean {
  if (!v.summary_id || v.from_seq !== 1 || v.to_seq < v.from_seq || !v.context_version ||
    !validSeqRange(v.retained_from_seq, v.retained_to_seq) ||
    (v.retained_from_seq > 0 && v.retained_from_seq !== v.to_seq + 1)) return false;
  const keep = [v.requested_keep_messages, v.retained_message_count, v.safety_retained_extra, v.capacity_retained_extra];
  if (v.target_tokens !== undefined || v.target_met !== undefined) {
    return v.target_tokens !== undefined && v.target_met !== undefined && keep.every(n => n === undefined);
  }
  const [requested, retained, safety, capacity] = keep;
  return !!requested && safety !== undefined && capacity !== undefined && retained === requested + safety + capacity;
}

const compactCodes = new Set([
  "compact_unavailable", "nothing_to_compact", "compact_target_unreachable", "compact_increment_too_large",
  "compact_rebase_too_large", "compact_timeout", "compact_rate_limited", "compact_provider_error",
  "compact_invalid_response", "compact_conflict", "context_limit", "compact_repair_required",
  "compact_integrity_error", "compact_unsupported_version", "internal_error",
]);

const controlRune = /[\u0000-\u001f\u007f-\u009f]/;
// Go strings.TrimSpace uses Unicode White_Space, which differs from JavaScript trim.
const edgeWhitespace = /^\p{White_Space}|\p{White_Space}$/u;
const nonWhitespace = /[^\p{White_Space}]/u;
const validModelLabel = (value: string) =>
  !!value && utf8Bytes(value) <= 256 && !edgeWhitespace.test(value) && !controlRune.test(value);
const validOptionalLabel = (value?: string) => !value || validModelLabel(value);
const validOptionalWorkspaceDir = (value?: string) =>
  !value || (nonWhitespace.test(value) && utf8Bytes(value) <= 1024 && !controlRune.test(value));
const secretNamePattern = /^[a-z][a-z0-9_-]{1,63}$/;
const validSecretName = (value: string) => secretNamePattern.test(value);
const maxSecretBase64Chars = Math.ceil(p.MAX_FACE_SECRET_VALUE_BYTES / 3) * 4;

function decodedBase64Bytes(value: string): number | undefined {
  if (!value || value.length % 4 !== 0 || value.length > maxSecretBase64Chars) return undefined;
  if (!/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/.test(value)) return undefined;
  return value.length / 4 * 3 - (value.endsWith("==") ? 2 : value.endsWith("=") ? 1 : 0);
}

function validSecretAllowedHands(hands?: string[]): boolean {
  if (!hands) return true;
  return hands.length <= 64 && hands.every(h => nonWhitespace.test(h) && !controlRune.test(h) && utf8Bytes(h) <= 256);
}

function validSecretMeta(v: p.FaceSecretMeta): boolean {
  return hasID(v.id) && validSecretName(v.name) && utf8Bytes(v.description) <= 4096 &&
    !controlRune.test(v.description) && validSecretAllowedHands(v.allowed_hands);
}

function validProviderBaseURL(value: string): boolean {
  if (utf8Bytes(value) > 2048 || /[\u0000-\u001f\u007f?#]/.test(value) || /%(?![0-9a-f]{2})/i.test(value)) return false;
  const authority = /^https?:\/\/([^/]+)/i.exec(value)?.[1];
  if (!authority || authority.includes("@")) return false;
  // Check Go's URL authority syntax without sending the address through browser normalization.
  const hostCharacters = /^[a-z0-9!$&'()*+,;=<>".~_:\[\]\u0080-\u{10ffff}-]*$/iu;
  const host = /^([^:[\]]+|\[[^\]]+\])(?::[0-9]*)?$/.exec(authority)?.[1];
  if (!host) return false;
  const ipv6 = host.startsWith("[");
  const [address = "", zone] = ipv6 ? host.slice(1, -1).split(/%25(.*)/s, 2) : [host];
  if (!hostCharacters.test(address.replace(/%(?:25|[89a-f][0-9a-f])/gi, ""))) return false;
  if (!ipv6) return true;
  if (zone !== undefined) {
    if (!zone || !hostCharacters.test(zone.replace(/%[0-9a-f]{2}/gi, ""))) return false;
    for (const [, hex] of zone.matchAll(/%([0-9a-f]{2})/gi)) {
      const char = String.fromCharCode(Number.parseInt(hex!, 16));
      if (char !== " " && char !== "%" && !hostCharacters.test(char)) return false;
    }
  }
  try {
    return Boolean(new URL(`http://[${address}]`).hostname);
  } catch {
    return false;
  }
}

function validModelFields(v: Omit<p.FaceModelUpsert, "request_id">): boolean {
  const capabilities = v.capabilities ?? [];
  const levels = v.reasoning_levels ?? [];
  const temperature = v.temperature ?? 0;
  const effort = v.default_reasoning_effort;
  const tiers = v.context_window_options ?? [];
  const window = v.context_window ?? 0;
  return validModelLabel(v.id) && validModelLabel(v.name) && validModelLabel(v.provider) &&
    temperature >= 0 && temperature <= (2 - 2 ** -23) * 2 ** 127 &&
    capabilities.length <= 64 && capabilities.every(validModelLabel) &&
    (!levels.length || (v.supports_reasoning === true && unique(levels))) &&
    (!effort || (v.supports_reasoning === true && (!levels.length || levels.includes(effort)))) &&
    tiers.length <= 16 && unique(tiers) && (window === 0 || tiers.every(size => size <= window));
}

function validProjectFields(v: Omit<p.FaceProjectUpsert, "request_id">): boolean {
  const defaultHand = v.default_hand_id ?? "";
  const workspaces = v.workspaces ?? [];
  if (!validOptionalLabel(v.id) || !nonWhitespace.test(v.name) || utf8Bytes(v.name) > 128 ||
    controlRune.test(v.name) || utf8Bytes(v.description ?? "") > 1024 || workspaces.length > 64 ||
    utf8Bytes(defaultHand) > 128 || controlRune.test(defaultHand) || !validOptionalLabel(v.default_model_id)) return false;
  const seen = new Set<string>();
  for (const { hand_id, work_dir, label = "" } of workspaces) {
    const key = JSON.stringify([hand_id, work_dir]);
    if (!nonWhitespace.test(hand_id) || utf8Bytes(hand_id) > 128 || controlRune.test(hand_id) ||
      !nonWhitespace.test(work_dir) || utf8Bytes(work_dir) > 1024 || controlRune.test(work_dir) ||
      utf8Bytes(label) > 128 || controlRune.test(label) || seen.has(key)) return false;
    seen.add(key);
  }
  return true;
}

function validProject(v: p.FaceProject): boolean {
  const zeroTime = "0001-01-01T00:00:00Z";
  return validModelLabel(v.id) && orderTime(v.created_at, zeroTime) !== 0 &&
    orderTime(v.updated_at, zeroTime) !== 0 && validProjectFields(v);
}

type CommandChecks = { [K in CommandType]?: (data: Infer<(typeof p.commandSchemas)[K]>) => boolean };
const commandChecks: CommandChecks = {
  "face.chat": v => !v.artifact_ids || validChatArtifactIDs(v.artifact_ids),
  "face.artifact.list": v => hasID(v.request_id, 512) && hasID(v.conversation_id, 512) &&
    (!v.cursor || hasID(v.cursor, 512)) && (v.limit ?? 0) <= 128,
  "face.artifact.get": validArtifactQuery,
  "face.artifact.delete": validArtifactQuery,
  "face.chat.steer": v => hasID(v.steer_id) && (!v.target_request_id || hasID(v.target_request_id)) &&
    nonWhitespace.test(v.content) && utf8Bytes(v.content) <= 256 * 1024,
  "face.provider.upsert": v => {
    const apiKey = v.api_key ?? "";
    return validModelLabel(v.name) && validProviderBaseURL(v.base_url) && utf8Bytes(apiKey) <= 8192 &&
      !controlRune.test(apiKey) && (!apiKey || (!edgeWhitespace.test(apiKey) && !v.clear_api_key));
  },
  "face.provider.delete": v => validModelLabel(v.name),
  "face.provider.models": v => validModelLabel(v.name),
  "face.provider.test": v => validModelLabel(v.name) && validOptionalLabel(v.model_id),
  "face.model.upsert": validModelFields,
  "face.model.delete": v => validModelLabel(v.id),
  "face.model.default.set": v => validModelLabel(v.model_id),
  "face.project.upsert": validProjectFields,
  "face.project.delete": v => validModelLabel(v.id),
  "face.hand.add": v => nonWhitespace.test(v.label) && !controlRune.test(v.label) && utf8Bytes(v.label) <= 256,
  "face.hand.remove": v => ((v.id ?? 0) > 0 || (v.label !== undefined && nonWhitespace.test(v.label))) &&
    (!v.label || (!controlRune.test(v.label) && utf8Bytes(v.label) <= 256)),
  "face.secret.upsert": v => {
    if (!validSecretName(v.name) || utf8Bytes(v.description ?? "") > 1024 ||
      controlRune.test(v.description ?? "") || !validSecretAllowedHands(v.allowed_hands)) return false;
    const hasValue = (v.value ?? "") !== "";
    const hasBase64 = (v.value_base64 ?? "") !== "";
    if (hasValue === hasBase64) return false;
    const bytes = hasValue ? utf8Bytes(v.value!) : decodedBase64Bytes(v.value_base64!);
    return bytes !== undefined && bytes >= p.MIN_FACE_SECRET_VALUE_BYTES && bytes <= p.MAX_FACE_SECRET_VALUE_BYTES;
  },
  "face.secret.verify": v => {
    if (!validSecretName(v.name)) return false;
    const hasCandidate = (v.candidate ?? "") !== "";
    const hasBase64 = (v.candidate_base64 ?? "") !== "";
    if (hasCandidate === hasBase64) return false;
    const bytes = hasCandidate ? utf8Bytes(v.candidate!) : decodedBase64Bytes(v.candidate_base64!);
    return bytes !== undefined && bytes >= 1 && bytes <= p.MAX_FACE_SECRET_VALUE_BYTES;
  },
  "face.secret.delete": v => validSecretName(v.name),
  "face.settings.set": v =>
    (v.default_mode !== undefined || v.review_model_id !== undefined) && validOptionalLabel(v.review_model_id),
  "face.conversation.create": v => validOptionalLabel(v.project_id),
  "face.conversation.settings.set": v =>
    (v.model_id !== undefined || v.reasoning_effort !== undefined || v.context_window !== undefined ||
      v.mode !== undefined || v.project_id !== undefined || v.active_workspace_dir !== undefined) &&
    validOptionalLabel(v.model_id) && validOptionalLabel(v.project_id) && validOptionalWorkspaceDir(v.active_workspace_dir),
};

function validArtifactQuery(v: p.FaceArtifactGet): boolean {
  return hasID(v.request_id, 512) && hasID(v.conversation_id, 512) && validArtifactID(v.artifact_id);
}

export function validCommandData(type: CommandType, data: unknown): boolean {
  const check = commandChecks[type] as ((value: unknown) => boolean) | undefined;
  return check?.(data) ?? true;
}

function validProviderView(v: p.FaceProviderView): boolean {
  return validModelLabel(v.name) && orderTime(v.updated_at, "0001-01-01T00:00:00Z") !== 0;
}

function validOfficialCatalog(v: p.FaceOfficialCatalog): boolean {
  const providers = new Set(v.providers.map(p => p.name));
  return nonWhitespace.test(v.updated_at) && providers.size === v.providers.length &&
    v.providers.every(p => validModelLabel(p.name) && validModelLabel(p.display_name) &&
      validProviderBaseURL(p.base_url) && validModelLabel(p.env_key)) &&
    unique(v.models.map(m => m.id)) && v.models.every(m =>
      validModelLabel(m.display_name) && providers.has(m.provider) && validModelFields(m));
}

function validModelCatalog(v: p.FaceModelListResult): boolean {
  const defaults = v.models.filter(model => model.is_default);
  return (!v.presets || validOfficialCatalog(v.presets)) &&
    v.providers.every(validProviderView) && v.models.every(validModelFields) &&
    defaults.length === (v.models.length ? 1 : 0) && (defaults[0]?.id ?? "") === v.default_model_id;
}

function validChatStream(v: p.ChatStreamGetResult): boolean {
  let textBytes = 0;
  let thinkingBytes = 0;
  return v.last_seq <= p.MAX_THINKING_STREAM_CHUNKS && v.terminal === !!v.status &&
    v.responses.every((response, i) => {
      const thinking = utf8Bytes(response.thinking ?? "");
      thinkingBytes += thinking;
      textBytes += utf8Bytes(response.content);
      return response.response_index === i + 1 && thinking <= p.MAX_REASONING_BYTES &&
        thinkingBytes <= p.MAX_THINKING_STREAM_BYTES && textBytes <= p.MAX_CHAT_STREAM_BYTES;
    });
}

type Checks = { [K in ResultOperation]?: (data: Infer<(typeof p.resultSchemas)[K]>) => boolean };
const checks: Checks = {
  "artifact.list": v => v.artifacts.length <= 128 &&
    (!v.next_cursor || (!!v.artifacts.length && hasID(v.next_cursor, 512))) &&
    unique(v.artifacts.map(a => a.artifact_id)) &&
    v.artifacts.every(a => a.conversation_id === v.artifacts[0]?.conversation_id && validArtifactRef(a)),
  "artifact.get": v => validArtifactRef(v.artifact),
  "artifact.delete": v => validArtifactID(v.artifact_id),
  "capabilities.get": validCapabilities,
  "chat.receipt.get": validReceipt,
  "chat.stream.get": validChatStream,
  "chat.steer": v => hasID(v.steer_id) && hasID(v.target_request_id) && (!v.applied || v.accepted),
  "model.list": validModelCatalog,
  "model.upsert": validModelFields,
  "model.default.set": validModelFields,
  "provider.upsert": validProviderView,
  "provider.models": v => validModelLabel(v.provider) && v.models.length <= 200 && unique(v.models.map(m => m.id)) &&
    v.models.every(m => validModelLabel(m.display_name) && m.provider === v.provider && validModelFields(m)),
  "provider.test": v => !!v.message && utf8Bytes(v.message) <= 1024,
  "project.list": v => v.projects.every(validProject),
  "project.upsert": validProject,
  "settings.get": v => validOptionalLabel(v.review_model_id),
  "settings.set": v => validOptionalLabel(v.review_model_id),
  "conversation.list": v => v.conversations.every(c => validOptionalLabel(c.project_id)),
  "conversation.create": v => validOptionalLabel(v.conversation.project_id),
  "conversation.rename": v => validOptionalLabel(v.conversation.project_id),
  "conversation.settings.set": v =>
    validOptionalLabel(v.model_id) && validOptionalLabel(v.project_id) && validOptionalWorkspaceDir(v.active_workspace_dir),
  "conversation.messages": v => v.messages.length <= 500 && msgOrder(v.messages) &&
    (v.has_more ? !!v.next_before_seq && v.next_before_seq === v.messages[0]?.seq : !v.next_before_seq),
  "conversation.tool_history": v => v.tool_history.length <= 128 && (!v.next_cursor || !!v.tool_history.length) &&
    v.tool_history.every(validTool) && ascending(v.tool_history, toolOrder),
  "conversation.compact": validCompact,
  "conversation.compact.status": v => v.compression_ratio >= 0 && v.context_message_count <= v.message_count &&
    (v.summary_id ? v.covered_from_seq === 1 && v.covered_to_seq >= 1 && v.summary_bytes > 0 : !v.covered_from_seq && !v.covered_to_seq) &&
    validSeqRange(v.compressible_from_seq, v.compressible_to_seq) && validSeqRange(v.retained_from_seq, v.retained_to_seq) &&
    (v.pending || (!v.pending_attempt && !v.pending_not_before)) && (!v.blocker || compactCodes.has(v.blocker)) &&
    !!v.warnings && v.warnings.every(w => ["shared_summary_model", "summary_node_count_high", "summary_storage_high"].includes(w)) &&
    ascending(v.warnings, (a, b) => a < b),
  "hand.list": v => v.hands.every(h => h.connected),
  "hand.get": v => v.hand.connected,
  "hand.credentials.list": v => unique(v.credentials.map(c => c.id)) &&
    v.credentials.every(c => nonWhitespace.test(c.label) && !controlRune.test(c.label)),
  "hand.add": v => nonWhitespace.test(v.label) && !controlRune.test(v.label),
  "hand.remove": v => nonWhitespace.test(v.label) && !controlRune.test(v.label),
  "secret.list": v => unique(v.secrets.map(s => s.id)) && unique(v.secrets.map(s => s.name)) &&
    v.secrets.every(validSecretMeta),
  "secret.upsert": v => validSecretMeta(v.secret),
  "secret.verify": v => validSecretName(v.name),
  "secret.delete": v => validSecretName(v.name),
  "run.get": v => validRun(v.run),
  "task.get": v => validTask(v.task),
  "task.list": v => v.tasks.length <= 200 && v.tasks.every(validTask) &&
    ascending(v.tasks, (a, b) => (orderTime(a.updated_at, b.updated_at) || compare(a.task_id, b.task_id)) > 0),
  "task.cancel": v => validTask(v.task),
  "task.log": validLog,
  "task.result": v => validBlocks(v.blocks),
  "path.complete": v => (!v.directory || relativePath(v.directory)) && validCandidates(v.candidates),
  "skill.list": v => v.skills.every(s => utf8Bytes(s.name) <= 256 && utf8Bytes(s.description) <= 4096 && digest(s.digest)) &&
    ascending(v.skills, (a, b) => a.name < b.name),
  "report.list": v => v.reports.length <= 128 && v.reports.every(validReport) && unique(v.reports.map(r => r.report_id)) &&
    (v.reports.length ? v.newer_cursor === v.reports.at(-1)?.report_id &&
      (!v.older_cursor || (v.has_more && v.older_cursor === v.reports[0]?.report_id)) : !v.newer_cursor && !v.older_cursor && !v.has_more),
  "delegation.get": validDelegation,
  "delegation.cancel": v => validDelegation(v) && (!!v.cancel_requested_at || terminalDelegation.includes(v.status)),
  "delegation.list": v => v.delegations.length <= 50 && (!v.next_cursor || (!!v.delegations.length && hasID(v.next_cursor, 512))) &&
    v.delegations.every(validDelegation) && unique(v.delegations.map(d => d.delegation_id)),
  "work.get": validWork,
  "work.create": validWork,
  "work.takeover": validWork,
  "work.resume": validWork,
  "work.cancel": v => validWork(v) && (!!v.report_id || v.control_state === "cancelling"),
  "work.list": v => v.works.length <= 20 && (!v.next_before || v.next_before === v.works.at(-1)?.work_id) &&
    unique(v.works.map(w => w.work_id)) && v.works.every(w => validWork(w) && w.steps.every(s => !s.conclusion && !s.evidence?.length)),
  "tool_output.list": v => v.outputs.length <= 64 && v.outputs.every(o => o.message_seq > 0 && validOutputMetadata(o)) &&
    ascending(v.outputs, (a, b) => a.message_seq > b.message_seq) &&
    (!v.next_before_seq || v.next_before_seq === v.outputs.at(-1)?.message_seq),
  "tool_output.read": v => validOutputMetadata(v) && (v.status === "available"
    ? v.next_offset <= v.total_bytes && utf8Bytes(v.data ?? "") <= 16384 &&
      v.next_offset - v.offset === utf8Bytes(v.data ?? "") && v.eof === (v.next_offset === v.total_bytes) &&
      (v.eof || v.next_offset > v.offset)
    : !v.offset && !v.next_offset && !v.data && v.eof),
  "rule.analysis.set": v => hasID(v.rule_id) && (v.enabled ? !!v.expires_at : !v.expires_at && !v.allow_result),
};

export function validResult(operation: ResultOperation, data: unknown): boolean {
  // The caller has already matched the payload against this operation's structural schema.
  const check = checks[operation] as ((value: unknown) => boolean) | undefined;
  return check?.(data) ?? true;
}

export function validDomainEvent(event: DomainEvent): boolean {
  switch (event.type) {
    case "artifact.ready":
      return event.data.conversation_id === event.conversation_id && validArtifactRef(event.data);
    case "approval.requested":
      return validApproval(event.data) && event.data.request_id === event.request_id &&
        event.data.conversation_id === event.conversation_id;
    case "approval.resolved":
      return !event.data.delegation || (["allow_once", "deny_once"].includes(event.data.decision) && validBinding(event.data.delegation));
    case "chat.tool_called":
      return (!!event.data.args || !event.data.projection_version) && validArgsProjection(event.data);
    case "chat.tool_completed":
      return (!!event.data.result || !event.data.projection_version) && validOutputProjection(event.data);
    case "chat.steered":
      return event.data.conversation_id === event.conversation_id && hasID(event.data.steer_id) &&
        nonWhitespace.test(event.data.content) && utf8Bytes(event.data.content) <= 256 * 1024 &&
        orderTime(event.data.applied_at, "0001-01-01T00:00:00Z") !== 0;
    case "chat.usage":
      return event.data.turns > 0 && validSessionUsage(event.data.turn, event.data.cumulative);
    case "conversation.changed":
    case "task.changed":
      return event.data.conversation_id === event.conversation_id && (event.type !== "task.changed" || validTask(event.data));
    case "report.changed": return hasID(event.data.report_id);
    case "delegation.changed": return hasID(event.data.delegation_id);
    case "compact.started":
    case "compact.completed":
      return event.data.from_seq === 1 && event.data.to_seq >= 1 && digest(event.data.source_digest) &&
        (event.type === "compact.started" ? event.data.attempt > 0 :
          !!event.data.summary_id && event.data.summary_bytes > 0 && event.data.context_version > 0);
    case "compact.failed": {
      const v = event.data;
      const hasRange = v.from_seq !== undefined || v.to_seq !== undefined || !!v.source_digest;
      return compactCodes.has(v.reason) && (!hasRange || (v.from_seq === 1 && (v.to_seq ?? 0) >= 1 && digest(v.source_digest))) &&
        (v.retry_scheduled ? v.reason === "compact_rate_limited" && v.pending_attempt !== undefined && (v.retry_not_before ?? 0) > 0
          : v.pending_attempt === undefined && v.retry_not_before === undefined);
    }
    default: return true;
  }
}
