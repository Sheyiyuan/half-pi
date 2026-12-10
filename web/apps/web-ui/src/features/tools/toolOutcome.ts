export type ToolOutcome = "running" | "succeeded" | "rejected" | "failed";

export interface ToolOutcomeResultLike {
  readonly stdout?: string;
  readonly stderr?: string;
  readonly blocks?: readonly { readonly content: string }[];
}

const rejectedRunHeader = /^\[run=[^\]]+\bstatus=rejected\]/;
const failedRunHeader = /^\[run=[^\]]+\bstatus=(?:failed|timed_out|cancelled|lost)\]/;
const runIdHeader = /^\[run=([^\s\]]+)/;
const rejectedErrorCategory = /^(?:user_denied|policy_denied|approval_denied|approval_expired|denied|rejected|forbidden)$/i;
const rejectedTextPattern = /操作被拒绝|拒绝执行|审批已超时过期|approval_expired|\b(?:user|operation|approval|policy|permission)[_ ]denied\b|\bexplicit authorization\b/i;

export function extractToolRunId(result?: Pick<ToolOutcomeResultLike, "stdout" | "stderr">): string | undefined {
  const text = result?.stdout || result?.stderr || "";
  return text.match(runIdHeader)?.[1];
}

export function classifyToolOutcome(input: {
  readonly complete: boolean;
  readonly success?: boolean;
  readonly errorCategory?: string;
  readonly result?: ToolOutcomeResultLike;
  readonly runStatuses?: readonly string[];
  readonly approvalDenied?: boolean;
}): ToolOutcome {
  if (!input.complete) return "running";

  const errorCategory = input.errorCategory?.trim() ?? "";
  const stdout = input.result?.stdout ?? "";
  const stderr = input.result?.stderr ?? "";

  if (
    input.approvalDenied ||
    input.runStatuses?.includes("rejected") ||
    rejectedErrorCategory.test(errorCategory) ||
    rejectedRunHeader.test(stdout) ||
    rejectedRunHeader.test(stderr)
  ) {
    return "rejected";
  }

  if (
    input.runStatuses?.some(status => status === "failed" || status === "timed_out" || status === "cancelled" || status === "lost") ||
    failedRunHeader.test(stdout) ||
    failedRunHeader.test(stderr)
  ) {
    return "failed";
  }

  if (input.success === false) {
    const blocksText = input.result?.blocks?.map(block => block.content).join("\n") ?? "";
    const combined = [errorCategory, stderr, stdout, blocksText].filter(Boolean).join("\n");
    return rejectedTextPattern.test(combined) ? "rejected" : "failed";
  }

  if (errorCategory) return "failed";
  return "succeeded";
}
