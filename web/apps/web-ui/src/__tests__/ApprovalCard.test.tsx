import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FaceFeature, FaceCommandError, type FaceResult } from "@half-pi/face-web-sdk";
import { expect, test, vi } from "vitest";
import { App } from "../App";
import { ApprovalCard } from "../features/approvals/ApprovalCard";
import { PendingView } from "../features/activity/ActivityPanel";
import { SDKProvider } from "../sdk/SDKProvider";
import { access, deferred, projectedArgs, sdkFixture, phaseOnline } from "./fixture";

const request = {
  approval_id: "approval-1", conversation_id: "conv-1", tool: "exec_command", reason: "命令需要单次审批",
  args_digest: "sha256:args", expires_at: "2099-01-01T00:00:00Z", args: projectedArgs(),
  scan_warnings: ["包含受限字段"], projection_version: "tool-display.v1",
};
const scopes = access(["face:sessions:read", "face:tasks:read", "face:approve"], [FaceFeature.DelegationApprovals]);
const cards = { "approval-1": { request, conversationId: "conv-1", submitting: false } };

test("手机待处理直接打开审批，焦点安全、按一次锁定并由 Mind 确认", async () => {
  const user = userEvent.setup();
  const { sdk, patch } = sdkFixture({ ...phaseOnline, capabilities: scopes, approvals: cards, approvalConversationIds: ["conv-1", "older"] });
  const reply = deferred<FaceResult>();
  sdk.approvals.resolve = vi.fn(() => reply.promise);
  render(<SDKProvider sdk={sdk}><PendingView onOpen={vi.fn()} /></SDKProvider>);
  expect(screen.getByText(/已同步当前及最近/)).toBeInTheDocument();
  const button = screen.getByRole("button", { name: /exec_command.*待单次审批/ });
  const pane = button.closest<HTMLElement>("[data-scroll-anchor]")!;
  pane.scrollTop = 58;
  await user.click(button);
  const sheet = screen.getByRole("dialog", { name: "审批详情" });
  const allow = within(sheet).getByRole("button", { name: "仅允许本次" });
  expect(within(sheet).getByRole("heading", { name: "待单次审批" })).toHaveFocus();
  expect(allow).not.toHaveFocus();
  await user.click(allow);
  expect(allow).toBeDisabled();
  expect(within(sheet).getByRole("button", { name: "拒绝本次" })).toBeDisabled();
  expect(within(sheet).getByText("等待 Mind 确认…")).toBeInTheDocument();
  await user.click(allow);
  expect(sdk.approvals.resolve).toHaveBeenCalledExactlyOnceWith("approval-1", "allow_once");
  await act(async () => {
    patch({ approvals: { "approval-1": { ...cards["approval-1"], resolution: {
      approval_id: "approval-1", decision: "allow_once", actor: "user-1",
    } } } });
    reply.resolve({ request_id: "resolve-1", status: "succeeded" });
  });
  expect(within(sheet).getByText("已允许")).toBeInTheDocument();
  expect(within(sheet).getByText("裁决者 user-1")).toBeInTheDocument();
  expect(allow).not.toBeInTheDocument();
  await user.click(within(sheet).getByRole("button", { name: "关闭审批详情" }));
  expect(pane.scrollTop).toBe(58);
});

test("手机活动抽屉内的审批层单独处理 Escape 并恢复焦点", async () => {
  const width = window.innerWidth;
  window.innerWidth = 390;
  const user = userEvent.setup();
  const { sdk } = sdkFixture({ ...phaseOnline, capabilities: scopes, approvals: cards, approvalConversationIds: ["conv-1"] });
  const resolve = vi.spyOn(sdk.approvals, "resolve");
  try {
    render(<App sdk={sdk} />);
    await user.click(screen.getByRole("button", { name: /^发布检查/ }));
    const openActivity = screen.getByRole("button", { name: "活动 1 项待审批" });
    await user.click(openActivity);
    const drawer = screen.getByRole("dialog", { name: "会话活动" });
    const row = within(drawer).getByRole("button", { name: /exec_command.*待单次审批/ });
    await user.click(row);
    const sheet = screen.getByRole("dialog", { name: "审批详情" });
    expect(within(sheet).getByRole("heading", { name: "待单次审批" })).toHaveFocus();
    await user.keyboard("{Enter}{Escape}");
    expect(resolve).not.toHaveBeenCalled();
    expect(sheet).not.toBeInTheDocument();
    expect(drawer).toBeInTheDocument();
    await waitFor(() => expect(row).toHaveFocus());
    await user.keyboard("{Escape}");
    await waitFor(() => expect(openActivity).toHaveFocus());
  } finally {
    window.innerWidth = width;
  }
});

test("透明投影呈现四类字段，校验元数据默认折叠，摘要模式保留摘要信息", () => {
  const { sdk, patch } = sdkFixture({ ...phaseOnline, capabilities: scopes, approvals: cards });
  render(<SDKProvider sdk={sdk}><ApprovalCard approvalId="approval-1" conversationId="conv-1" /></SDKProvider>);
  expect(screen.getByText("src/main.go")).toBeInTheDocument();
  expect(screen.getByText("[masked]")).toBeInTheDocument();
  expect(screen.getByText("已隐藏")).toBeInTheDocument();
  expect(screen.getByText("前缀")).toBeInTheDocument();
  expect(screen.getByText("已截断 · 原长 500 B")).toBeInTheDocument();
  expect(screen.getByText("包含受限字段").closest("details")).toBeNull();
  const metadata = screen.getByText("校验元数据").closest("details")!;
  expect(metadata).not.toHaveAttribute("open");
  expect(metadata).toContainElement(screen.getByText("tool-display.v1"));
  expect(metadata).toContainElement(screen.getByText("sha256:args"));
  expect(metadata).toContainElement(screen.getByText("复制参数摘要"));
  expect(screen.queryByText(/secret-/)).not.toBeInTheDocument();
  act(() => patch({ detailMode: "summary" }));
  expect(screen.getByText("摘要模式：服务端已省略原始参数")).toBeInTheDocument();
  expect(screen.getByText("sha256:args")).toBeVisible();
  expect(screen.getByText("命令需要单次审批")).toBeInTheDocument();
  expect(screen.queryByText("校验元数据")).not.toBeInTheDocument();
  expect(screen.queryByRole("heading", { name: "参数" })).not.toBeInTheDocument();
  expect(screen.queryByText("src/main.go")).not.toBeInTheDocument();
  act(() => patch({ capabilities: access(["face:sessions:read"]) }));
  expect(screen.queryByRole("button", { name: "仅允许本次" })).not.toBeInTheDocument();
  expect(screen.queryByText("sha256:args")).not.toBeInTheDocument();
});

test("委派目标、权威过期与另一端裁决使用只读状态", async () => {
  const other = { ...request, delegation: { delegation_id: "delegate", hand_id: "hand-b", step: 1, policy_version: "v1" } };
  const { sdk, patch } = sdkFixture({ ...phaseOnline, capabilities: scopes, approvals: {
    "approval-1": { request: other, conversationId: "conv-1", submitting: false },
  } });
  sdk.approvals.resolve = vi.fn().mockRejectedValue(new FaceCommandError("approval_expired"));
  render(<SDKProvider sdk={sdk}><ApprovalCard approvalId="approval-1" conversationId="conv-1" /></SDKProvider>);
  expect(screen.getByRole("heading", { name: "委派证据单次审批" })).toBeInTheDocument();
  expect(screen.getByText("hand-b")).toBeInTheDocument();
  await userEvent.click(screen.getByRole("button", { name: "拒绝本次" }));
  expect(await screen.findByText("已过期")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "仅允许本次" })).not.toBeInTheDocument();
  act(() => patch({ approvals: { "approval-1": { ...cards["approval-1"], resolution: {
    approval_id: "approval-1", decision: "deny_once", actor: "repl-user",
  } } } }));
  expect(screen.getByText("已由另一端裁决")).toBeInTheDocument();
  expect(screen.getByText("裁决者 repl-user")).toBeInTheDocument();
});

test("展示审批目标设备且不重复显示目标 Hand", () => {
  const remoteRequest = {
    ...request,
    run_id: "run-1",
    target_node: "macbook-pro",
    args: {
      ...projectedArgs(),
      fields: { ...projectedArgs().fields, hand_id: { state: "show" as const, value: "macbook-pro" } },
    },
  };
  const { sdk } = sdkFixture({
    ...phaseOnline,
    capabilities: scopes,
    approvals: { "approval-1": { request: remoteRequest, conversationId: "conv-1", submitting: false } },
  });
  render(<SDKProvider sdk={sdk}><ApprovalCard approvalId="approval-1" conversationId="conv-1" /></SDKProvider>);
  const targetTerm = screen.getByText("目标设备");
  expect(targetTerm).toBeInTheDocument();
  expect(targetTerm.nextElementSibling).toHaveTextContent("macbook-pro");
  expect(screen.queryByText("目标 Hand")).not.toBeInTheDocument();
  expect(screen.queryByText("申请沙箱提权")).not.toBeInTheDocument();
});

test("沙箱提权审批突出显示申请沙箱提权徽章与提权理由", () => {
  const escalatedRequest = {
    ...request,
    args: {
      projection_version: "tool-display.v1",
      bytes: 180,
      truncated: false,
      warnings: null,
      fields: {
        cmd: { state: "show" as const, value: "apt-get update" },
        sandbox_escalate: { state: "show" as const, value: true },
        justification: { state: "show" as const, value: "需要访问系统包管理器安装构建依赖" },
      },
    },
  };
  const { sdk, patch } = sdkFixture({
    ...phaseOnline,
    capabilities: scopes,
    approvals: { "approval-1": { request: escalatedRequest, conversationId: "conv-1", submitting: false } },
  });
  render(<SDKProvider sdk={sdk}><ApprovalCard approvalId="approval-1" conversationId="conv-1" /></SDKProvider>);
  expect(screen.getByText("申请沙箱提权")).toBeVisible();
  const note = screen.getByRole("note", { name: "沙箱提权说明" });
  expect(note).toHaveTextContent("此命令申请绕过 OS 沙箱执行");
  expect(note).toHaveTextContent("提权理由：需要访问系统包管理器安装构建依赖");

  // Summary mode hides raw args and does not leak escalation fields.
  act(() => patch({ detailMode: "summary" }));
  expect(screen.queryByText("申请沙箱提权")).not.toBeInTheDocument();
  expect(screen.queryByRole("note", { name: "沙箱提权说明" })).not.toBeInTheDocument();
});

test.each([undefined, false, "true"])("普通审批理由不能触发沙箱提权标记 (%s)", value => {
  const { sdk } = sdkFixture({
    ...phaseOnline,
    capabilities: scopes,
    approvals: { "approval-1": { conversationId: "conv-1", submitting: false, request: {
      ...request,
      args: {
        projection_version: "tool-display.v1", bytes: 50, truncated: false, warnings: null,
        fields: {
          justification: { state: "show", value: "Explain a regular command" },
          ...(value !== undefined ? { sandbox_escalate: { state: "show" as const, value } } : {}),
        },
      },
    } } },
  });
  render(<SDKProvider sdk={sdk}><ApprovalCard approvalId="approval-1" conversationId="conv-1" /></SDKProvider>);
  expect(screen.queryByText("申请沙箱提权")).not.toBeInTheDocument();
  expect(screen.queryByRole("note", { name: "沙箱提权说明" })).not.toBeInTheDocument();
  expect(screen.queryByText("高危 · 疑似探测密钥")).not.toBeInTheDocument();
  expect(screen.queryByRole("note", { name: "高危密钥探测警告" })).not.toBeInTheDocument();
});

test("疑似探测密钥审批突出显示高危徽章、红色警示框与危险边框，且可与沙箱提权并存", () => {
  const disclosureRequest = {
    ...request,
    target_node: "prod-hand",
    reason: "command may disclose an injected secret",
    scan_warnings: [],
    args: {
      projection_version: "tool-display.v1",
      bytes: 164,
      truncated: false,
      warnings: null,
      fields: {
        command: { state: "show" as const, value: "printf '%s' \"$SSH_KEY\" | cut -c1-11" },
        secrets: { state: "show" as const, value: { SSH_KEY: "vault:prod_ssh_key" } },
      },
    },
  };
  const { sdk, patch } = sdkFixture({
    ...phaseOnline,
    capabilities: scopes,
    approvals: { "approval-1": { request: disclosureRequest, conversationId: "conv-1", submitting: false } },
  });
  render(<SDKProvider sdk={sdk}><ApprovalCard approvalId="approval-1" conversationId="conv-1" /></SDKProvider>);

  const card = screen.getByRole("article", { name: "待单次审批" });
  expect(card).toHaveClass("border-s-destructive");
  expect(card).not.toHaveClass("border-s-hp-warning");
  expect(screen.getByText("高危 · 疑似探测密钥")).toBeVisible();

  const warningNote = screen.getByRole("note", { name: "高危密钥探测警告" });
  expect(warningNote).toHaveTextContent("此命令疑似直接打印、切片或读取注入的密钥");
  expect(warningNote).toHaveTextContent("批准后可能导致密钥明文或片段泄露给模型，请仔细核对下方命令后再决定。");

  expect(screen.getByText("注入密钥").nextElementSibling).toHaveTextContent("SSH_KEY ← vault:prod_ssh_key");
  expect(screen.getByText("printf '%s' \"$SSH_KEY\" | cut -c1-11")).toBeVisible();
  expect(screen.getByRole("button", { name: "仅允许本次" })).toHaveClass("border-hp-danger");
  expect(screen.queryByText("申请沙箱提权")).not.toBeInTheDocument();

  // Combined secret disclosure + sandbox escalation preserves both warnings cleanly.
  act(() => patch({
    approvals: {
      "approval-1": {
        conversationId: "conv-1",
        submitting: false,
        request: {
          ...disclosureRequest,
          reason: "secret access requires explicit approval: vault:prod_ssh_key. command may disclose an injected secret",
          args: {
            ...disclosureRequest.args,
            fields: {
              ...disclosureRequest.args.fields,
              sandbox_escalate: { state: "show" as const, value: true },
              justification: { state: "show" as const, value: "调试宿主机 SSH 连通性" },
            },
          },
        },
      },
    },
  }));
  expect(screen.getByText("高危 · 疑似探测密钥")).toBeVisible();
  expect(screen.getByRole("note", { name: "高危密钥探测警告" })).toBeVisible();
  expect(screen.getByText("申请沙箱提权")).toBeVisible();
  expect(screen.getByRole("note", { name: "沙箱提权说明" })).toHaveTextContent("提权理由：调试宿主机 SSH 连通性");
});

test("常规密钥注入审批清晰展示句柄映射，且不会误报高危探测密钥警告", () => {
  const normalVaultRequest = {
    ...request,
    target_node: "deploy-hand",
    reason: "secret access requires explicit approval: vault:deploy_token",
    scan_warnings: [],
    args: {
      projection_version: "tool-display.v1",
      bytes: 210,
      truncated: false,
      warnings: null,
      fields: {
        command: { state: "show" as const, value: "./scripts/release.sh --env prod" },
        secrets: { state: "show" as const, value: { DEPLOY_TOKEN: "vault:deploy_token" } },
        secret_files: { state: "show" as const, value: { TLS_CERT: "vault:prod_tls_cert" } },
      },
    },
  };
  const { sdk, patch } = sdkFixture({
    ...phaseOnline,
    capabilities: scopes,
    approvals: { "approval-1": { request: normalVaultRequest, conversationId: "conv-1", submitting: false } },
  });
  render(<SDKProvider sdk={sdk}><ApprovalCard approvalId="approval-1" conversationId="conv-1" /></SDKProvider>);

  const card = screen.getByRole("article", { name: "待单次审批" });
  expect(card).toHaveClass("border-s-hp-warning");
  expect(card).not.toHaveClass("border-s-destructive");
  expect(screen.queryByText("高危 · 疑似探测密钥")).not.toBeInTheDocument();
  expect(screen.queryByRole("note", { name: "高危密钥探测警告" })).not.toBeInTheDocument();

  const injectedList = screen.getByText("注入密钥").nextElementSibling!;
  expect(injectedList).toHaveTextContent("DEPLOY_TOKEN ← vault:deploy_token");
  expect(injectedList).toHaveTextContent("TLS_CERT ← vault:prod_tls_cert");
  expect(injectedList).toHaveTextContent("临时文件");
  expect(screen.getByText("./scripts/release.sh --env prod")).toBeVisible();
  expect(screen.getByRole("button", { name: "仅允许本次" })).toHaveClass("bg-primary");

  // Sandbox-escalate-only approval also stays unaffected by secret-disclosure banner.
  act(() => patch({
    approvals: {
      "approval-1": {
        conversationId: "conv-1",
        submitting: false,
        request: {
          ...request,
          reason: "sandbox escalation requested: 需要挂载宿主机目录",
          args: {
            projection_version: "tool-display.v1",
            bytes: 120,
            truncated: false,
            warnings: null,
            fields: {
              command: { state: "show" as const, value: "mount -l" },
              sandbox_escalate: { state: "show" as const, value: true },
              justification: { state: "show" as const, value: "需要挂载宿主机目录" },
            },
          },
        },
      },
    },
  }));
  expect(screen.getByRole("article", { name: "待单次审批" })).toHaveClass("border-s-hp-warning");
  expect(screen.getByText("申请沙箱提权")).toBeVisible();
  expect(screen.queryByText("高危 · 疑似探测密钥")).not.toBeInTheDocument();
  expect(screen.queryByRole("note", { name: "高危密钥探测警告" })).not.toBeInTheDocument();
  expect(screen.queryByText("注入密钥")).not.toBeInTheDocument();
});
