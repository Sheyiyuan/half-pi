---
title: 内容覆盖矩阵
description: 已实现子系统在问题驱动教程与当前架构手册中的双重覆盖。
sidebar:
  order: 9
---

此矩阵用于防止「代码已实现但架构手册或教程没有解释」，或「文档提到能力却没有落地入口」。教程现已扩展至第 1–25 章，覆盖核心循环、三端通信、运行时鲁棒性、OS 级沙箱、Super-agent A–E 以及 Artifact / 密钥保险箱，所有条目均指向真实可访问的页面。

| 已实现子系统 | 教程 | 架构手册 |
|---|---|---|
| Agent Core / 工具循环 / Runtime P0 鲁棒性（Doom-Loop、Abort Partial、Idle Watchdog） | [2 · Agent 循环](../../tutorial/02-agent-loop/)、[21 · 运行时鲁棒性](../../tutorial/21-runtime-robustness/) | [half-pi-mind](../half-pi-mind/)、[状态机](../state-machines/) |
| PromptAssembler / 静态前缀与尾部 XML / Prompt Cache / `chat_usage.v1` | [2 · Agent 循环](../../tutorial/02-agent-loop/)、[20 · 上下文压缩](../../tutorial/20-context-compaction/)、[21 · 运行时鲁棒性](../../tutorial/21-runtime-robustness/) | [half-pi-mind](../half-pi-mind/) |
| LLM Adapters（OpenAI 兼容 / Gemini / Anthropic / 实时发现 `models.v1`） | [3 · 模型适配](../../tutorial/03-model-providers/) | [half-pi-mind](../half-pi-mind/)、[WebUI Face](../web-face/) |
| 10 核心对内原语 / Unified Exec（`exec_command`/`write_stdin`）/ `hand_id` 路由 | [4 · 工具](../../tutorial/04-tools/)、[12 · Hand 守门](../../tutorial/12-hand-guard/) | [half-pi-core](../half-pi-core/)、[half-pi-hand](../half-pi-hand/) |
| ToolRuntime / 参数与目标冻结 / 先读后写 + SHA-256 守卫 | [5](../../tutorial/05-registration-is-not-safety/)、[6](../../tutorial/06-tool-runtime/) | [half-pi-core](../half-pi-core/)、[half-pi-hand](../half-pi-hand/) |
| 安全策略（四模式 / Shell Token 词法解析 / AI Reviewer） | [6 · 审批与 ToolRuntime](../../tutorial/06-tool-runtime/) | [half-pi-core](../half-pi-core/)、[half-pi-mind](../half-pi-mind/) |
| Hand OS 级沙箱 Phase 5b（`bwrap` / Seatbelt / `sandbox_escalate`） | [12 · Hand 守门](../../tutorial/12-hand-guard/)、[22 · Hand OS 级沙箱](../../tutorial/22-os-sandbox/) | [half-pi-core](../half-pi-core/)、[half-pi-hand](../half-pi-hand/) |
| EventBus / Lifecycle / Outbox | [7](../../tutorial/07-observability/)、[19](../../tutorial/19-lifecycle-audit/) | [half-pi-core](../half-pi-core/)、[状态机](../state-machines/) |
| 工具透明可见性 / `summary` / `transparent` | [7](../../tutorial/07-observability/)、[14](../../tutorial/14-mind-service-actors/)、[15](../../tutorial/15-face-protocol/)、[17](../../tutorial/17-face-clients/) | [half-pi-core](../half-pi-core/)、[half-pi-face](../half-pi-face/)、[half-pi-mind](../half-pi-mind/) |
| Store / session / message | [8 · 持久化](../../tutorial/08-persistence/) | [half-pi-mind](../half-pi-mind/) |
| Skill Store / `SessionGroup` 隔离 / `view_skill` | [9 · Skill](../../tutorial/09-skills/) | [half-pi-mind](../half-pi-mind/) |
| 三端、五个 Go module 与 `web/` 工作区 | [10 · 三端拆分](../../tutorial/10-face-mind-hand/) | [系统总览](../)、[五个 module 与 Web 工作区](../modules/) |
| Gateway 传输（Hand TLS gRPC / Face HTTPS + SSE / Hub） | [11 · Gateway 安全](../../tutorial/11-gateway-security/) | [gateway-core](../gateway-core/) |
| Hand node runtime / `tasks.lock` / durable task | [12 · Hand 守门](../../tutorial/12-hand-guard/)、[13 · 远程任务](../../tutorial/13-remote-jobs/)、[23 · Super-agent](../../tutorial/23-super-agent/) | [half-pi-hand](../half-pi-hand/)、[状态机](../state-machines/) |
| Mind service / Conversation Actor / `chat_steer.v1` | [14 · Mind 与 Actor](../../tutorial/14-mind-service-actors/) | [half-pi-mind](../half-pi-mind/) |
| Face Gateway / snapshot / `chat_receipts.v1` / replay | [15 · Face 协议](../../tutorial/15-face-protocol/)、[23 · Super-agent](../../tutorial/23-super-agent/) | [half-pi-mind](../half-pi-mind/)、[状态机](../state-machines/) |
| Approval Broker / 异步审批 | [16 · 异步审批](../../tutorial/16-async-approval/) | [half-pi-mind](../half-pi-mind/)、[状态机](../state-machines/) |
| 原生 Face 客户端（Headless JSONL / `report-follow` / 全屏 TUI） | [17 · Face 客户端](../../tutorial/17-face-clients/)、[23 · Super-agent](../../tutorial/23-super-agent/) | [half-pi-face](../half-pi-face/) |
| WebUI Face & `@half-pi/face-web-sdk`（纯静态 SPA / CORS / `web_dir`） | [17 · Face 客户端](../../tutorial/17-face-clients/) | [WebUI Face 与 Web SDK](../web-face/)、[五个 module 与 Web 工作区](../modules/) |
| Super-agent A–E（可靠报告 / 溢出分页 / Delegation / 跨 Hand Work / 规则分析） | [13 · 远程任务](../../tutorial/13-remote-jobs/)、[23 · Super-agent](../../tutorial/23-super-agent/) | [half-pi-mind](../half-pi-mind/)、[状态机](../state-machines/) |
| Artifact 双向文件传输（`artifacts.v1` / gRPC 分块流 / 二进制 HTTP） | [24 · Artifact 与密钥保险箱](../../tutorial/24-artifacts-and-vault/) | [gateway-core](../gateway-core/)、[half-pi-mind](../half-pi-mind/)、[half-pi-hand](../half-pi-hand/)、[状态机](../state-machines/) |
| Mind 密钥保险箱与盲注入（`secrets.v1` / `TransientSecret` / 双向脱敏） | [24 · Artifact 与密钥保险箱](../../tutorial/24-artifacts-and-vault/) | [half-pi-mind](../half-pi-mind/)、[half-pi-hand](../half-pi-hand/)、[状态机](../state-machines/) |
| Management CLI / IPC / 平台安全 | [18 · 运维与跨平台](../../tutorial/18-operations/) | [half-pi-mind](../half-pi-mind/) |
| Compact / Context Summary / 热前缀复用 | [20 · 上下文压缩](../../tutorial/20-context-compaction/) | [half-pi-mind](../half-pi-mind/)、[状态机](../state-machines/) |
| 真实进程 E2E | [25 · 毕业章](../../tutorial/21-graduation/) | [五个 module 与 Web 工作区](../modules/) |
