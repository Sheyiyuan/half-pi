# 已归档设计文档

本目录保存已经完成、被后续设计取代或仅用于追溯决策的文档。它们不是当前实施入口；现行协议、接入指南和运维说明见 [`docs/README.md`](../README.md)。

## 归档目录

| 文档 | 归档原因 |
|---|---|
| [`architecture.md`](architecture.md) | 早期完整系统架构，后续由各专项协议和实现演进 |
| [`mind-service-mode.md`](mind-service-mode.md) | Mind 服务模式设计已经落地 |
| [`provider-adapter.md`](provider-adapter.md) | Provider/Model 适配器设计已经落地 |
| [`skill-design.md`](skill-design.md) | Skill 文件系统与加载机制设计已经落地 |
| [`skill-session-memory-design.md`](skill-session-memory-design.md) | Skill、会话和记忆的早期总体设计；部分工作区集成仍由当前路线图跟踪 |
| [`remote-execution.md`](remote-execution.md) | Mind → Hand MVP 设计，已被闭环架构取代 |
| [`mind-hand-mvp-followups.md`](mind-hand-mvp-followups.md) | MVP 设计债清单已经收口 |
| [`remote-execution-implementation-plan.md`](remote-execution-implementation-plan.md) | 远程执行 Phase 0-5 实施与验收已经完成 |
| [`face-core-closure-plan.md`](face-core-closure-plan.md) | Face wire、身份与加密收口实施已经完成 |
| [`next-development-plan.md`](next-development-plan.md) | Face Alpha P0-P4 与远程执行 R0-R3 收尾已经完成 |
| [`face-tui-design.md`](face-tui-design.md) | 全屏 Face TUI 的 T1-T4 产品与实施规格已经落地 |
| [`face-streaming-protocol.md`](face-streaming-protocol.md) | Face revision 2 流式传输、背压、恢复和终态语义已经落地 |
| [`remote-execution-closed-loop.md`](remote-execution-closed-loop.md) | Mind → Hand 闭环、进度流和持久化任务已经落地 |
| [`mind-management-cli.md`](mind-management-cli.md) | Mind 本地管理 CLI、在线 IPC、离线 Store 与状态锁已经落地 |
| [`lifecycle-hooks-and-security-audit.md`](lifecycle-hooks-and-security-audit.md) | 统一 Lifecycle、ToolRuntime、隔离 Reviewer、安全审计和插件前置契约已经落地 |
| [`context-compaction.md`](context-compaction.md) | 会话级手动/自动 Compact、存储、Actor 编排和 Face 协议已经落地 |
| [`role-design.md`](role-design.md) | 早期 Role 综合设计提案，现已拆分为 [`../role-product.md`](../role-product.md) 与 [`../role-architecture.md`](../role-architecture.md) |
| [`super-agent-roadmap.md`](super-agent-roadmap.md) | Super-agent A–E 阶段总路线图，五个阶段均已落地验收 |
| [`super-agent-phase-a.md`](super-agent-phase-a.md) | Super-agent A 阶段（恢复基础、历史投影/分页、Chat 回执、Hand 任务目录锁与原子提交）已经落地 |
| [`super-agent-phase-b.md`](super-agent-phase-b.md) | Super-agent B 阶段（任务终态报告、后台对账、Face 报告查询、审批过期/中断报告）已经落地 |
| [`super-agent-phase-c.md`](super-agent-phase-c.md) | Super-agent C 阶段（统一会话工具目录、绑定设备执行、大输出预算/分页召回、报告上下文）已经落地 |
| [`super-agent-phase-d.md`](super-agent-phase-d.md) | Super-agent D 阶段（单设备只读委派、调度恢复、跨 Hand 只读 Work、接管/取消与显式审批）已经落地 |
| [`super-agent-phase-e.md`](super-agent-phase-e.md) | Super-agent E 阶段（任务失败规则报告、显式授权自动分析与 `report-follow` 入口）已经落地 |
| [`progress-phase1.md`](progress-phase1.md) | Phase 1 各模块已完成明细快照；现网代码认知由 AOCI（`aoci.code.txt`）与 [`wiki/`](../../wiki/) 维护，不再手工双写 |

归档文档中的阶段性限制和未来时态应按其历史时间点理解；当前能力声明以活动文档和仓库代码为准。Windows ConPTY、macOS PTY 等尚未完成的发布环境验收继续由 [`AGENTS.md`](../../AGENTS.md) 跟踪，不会使已完成的实施规格重新成为活动文档。
