---
title: half-pi-mind
description: PromptAssembler、Agent Runtime 鲁棒性、Conversation、Approval、Super-agent A–E、Artifact 中转、密钥保险箱与 Face Gateway。
sidebar:
  order: 4
---

Mind 是 Half-Pi 的智能与权威协调中心。它管理模型请求、会话状态、审批、多设备调度、可靠报告、跨设备委派与文件/密钥中转；它不拥有目标设备的最终执行许可，也不承担 Face 的具体渲染。

```mermaid
flowchart TD
    FG["Face Gateway (HTTPS/SSE)"] --> CM["Conversation Manager"] --> ACT["Conversation Actor"]
    ACT --> PA["PromptAssembler + Agent Core"]
    PA <--> LLM["LLM Adapters + Idle Watchdog"]
    PA --> SK["Skill Store"]
    PA --> LC["Lifecycle + Authorizer"]
    LC --> AP["Approval Broker"]
    PA --> RE["Remote Authority / TaskReconciler"]
    PA --> SA["Super-agent<br/>Reports · Delegation · Work · Rules"]
    PA --> VAULT["Secret Vault (AES-256-GCM)"]
    PA --> ART["Artifact Service / Store"]
    FG <--> ART
    ACT --> CO["Compact Engine"]
    CM --> ST[("SQLite Store")]
    AP --> ST
    RE --> ST
    SA --> ST
    VAULT --> ST
    ART --> ST
    CO --> ST
    MG["Management Service (CLI / IPC)"] --> ST
    MG --> FG
```

## PromptAssembler 与 Prompt Cache

`agentcore` 移除了硬编码人设，通过 `PromptAssembler` 按固定段序确定性组装静态前缀（接入 `soul.md`、信任层级说明、精简工具原则、当前 `SessionGroup` 可见 Skill 索引），保证整个会话期间 `request.System` 100% 字节不可变：

- 动态或低信任内容——`<runtime_context>`（模式、默认 Hand、可用密钥元数据 `<available_secrets>`）、工作区 `AGENTS.md`（受字节预算约束）、本轮 `@path` / `/skill` 引用与 `<session_reports trust="untrusted_data">`——全部下沉至消息流尾部以增量 XML 块注入，并随对应轮次的历史投影冻结。
- `internal/compact` 维持原始消息 append-only，生成版本化 Context Summary（CAS 原子提交），并在条件允许时复用热前缀避免压缩冷启动重算；压缩完成后自动清空会话 `observedFiles` 观测表。

## Agent Core、Provider 与 P0 鲁棒性

Core 驱动统一 LLM 适配器（OpenAI 兼容、Gemini、Anthropic，及确定性测试用 `ScriptedProvider`）与工具循环，并内置三项运行时 P0 保护：

- **Doom-Loop Guard**：基于稳定进度指纹检测模型陷入重复无效调用循环，触发后经完整 assistant delivery 管线安全终止。
- **Abort Partial Retention**：Chat 中途取消或中断时保留已完成工具结果与已投递局部正文，将 partial 与 `cancelled` 回执同事务提交，并按能力协商向 Face 投影 `aborted`。
- **流式 Idle Watchdog**：在 OpenAI / Anthropic / Gemini 流式响应长时间无新数据时触发空闲超时保护，避免 Actor 永久挂起。

## Conversation、Store 与 Approval

- `Conversation Manager` 为每段会话恢复独立 Actor，用 mutation lease 串行化 Chat、Steer（`chat_steer.v1`）与 Compact。
- SQLite 持久化保存 `session_groups`、`sessions`、`messages`、`approval_audits`、`security_decisions`、`lifecycle_outbox`、`remote_runs` / `remote_tasks`、`artifacts`、`vault_secrets` / `vault_meta`、委派/Work/规则报告及凭据与 `management_audits`。
- 进程级 `Approval Broker` 由 REPL 与所有 Face 共用，同一审批对象绑定 `request_id`、`run_id`、`target_hand_id`、`tool`、密钥句柄版本与 `args_digest`，首个合法裁决持久化成功后唤醒执行；重启恢复时未决 pending 统一收束为 `cancelled`。

## Super-agent A–E（可靠恢复、汇报、委派与规则分析）

| 阶段 | 核心机制 |
|---|---|
| **A · 恢复基础** | `chat_receipts.v1` 持久回执（与最终 assistant 消息检查点同事务提交）；`history_pagination.v1` 4 MiB 预算分页；Hand `tasks.lock` 与取消回查对账 |
| **B · 可靠汇报** | `TaskReconciler`（默认每 5s 补查）与手动查询将已确认的任务终态、审批过期或中断事实与唯一报告同事务提交，经 `reports.v1` 按权限展示 |
| **C · 设备执行与上下文预算** | 工具调用与路径补全共用设备执行服务，派发前复核连接与工作区；模型工具结果按单条/整批预算截断，溢出脱敏落盘并经 `read_tool_output` / `tool_output.v1` 分页取证 |
| **D · 单设备只读委派与跨 Hand Work** | `delegations.v1` 隔离上下文只读 Worker（支持 `delegation_approvals.v1` 详细证据单次审批）；`work.v1` / `work_control.v1` / `work_cancel.v1` 编排跨 Hand 失败诊断与成功对照，支持持久接管、交还与永久取消 |
| **E · 规则报告与只读分析** | 任务失败规则同事务写入触发记录、规则报告（`rule_reports.v1`）与处理水位；支持显式授权的只读分析（`rule_analysis.v1`）与 Face `report-follow` 游标消费 |

## Artifact 中转（`internal/artifact/`）

Mind 担任 Hand ↔ Face 文件中转中心：

- 控制面在 `publish_file` 派发前预登记 `artifacts`（`status=uploading`）并签发 5 分钟有效的一次性内存 `TransferTicket`，执行完成后向 Face 推送轻量 `ArtifactRef` 与 `artifact.ready` 事件（文件字节绝不进入 LLM 上下文或 SQLite `messages`）。
- 数据面将文件原子落盘于 `~/.half-pi/data/artifacts/<ab>/<artifact_id>.blob`（`0700`/`0600`），按内容嗅探校正 MIME，支持 Hand → Face 下载、Face → Hand 上传、跨 Hand 中转、多模态看图与 UTF-8 文本审查，并由后台 GC 按 TTL 与总配额回收。

## 密钥保险箱（`internal/vault/`）

- 使用 AES-256-GCM 加密存储于 `vault_secrets`（每条独立 96-bit Nonce，AAD 绑定 `(secret_id, name, version)`），并通过 `vault_meta` 认证主密钥（`HALF_PI_VAULT_KEY` 或 `0600` `~/.half-pi/run/vault.key`）；主密钥校验失败严格 fail closed。
- 配置了主密钥或存在保险箱记录时，Mind 自动禁用未隔离的本机工具，强制通过远程 Hand 执行。
- 管理入口严格 Write-Only：`half-pi-mind secret set|list|verify|remove`（stdin 静默读入）与 Face `secrets.v1`（`face:secrets:manage` scope + 限流恒定时间 `verify`），绝不暴露为 LLM 工具，也绝不回读明文。
- 执行期经审批绑定密钥 ID 与版本，派发前解密装入 gRPC `TransientSecret` 并在返回后执行 Mind 二次兜底输出脱敏与内存清零。

## Face Gateway、模型管理与本地 CLI

- Face Gateway 按 principal / scope / ownership 路由命令，支撑 `models.v1`（实时模型发现与连通性测试）、`hands_manage.v1`（远程 Hand 凭据管理）、`projects.v1`、`settings.v1`、`chat_thinking.v1`、`chat_usage.v1`、`chat_steer.v1`、`artifacts.v1`、`secrets.v1` 等能力协商；每连接独立有界队列与单调 `event_seq`，慢 Face 单独断连。
- Mind HTTP 服务可选开启精确 CORS 白名单（`server.cors_allowed_origins`）与同源静态托管（`server.web_dir`）。
- 本地管理 CLI（`config` / `face` / `hand` / `secret` / `work cancel` / `status` / `peers` / `ready`）在线走本地 IPC（Unix socket / Windows named pipe + DACL），离线经 OS 状态锁直接打开 Store，与 REPL `/face`、`/hand`、`/peers` 共用同一 `management.Service` 与 `management_audits`。

## 证据入口

- 核心与会话：[`agentcore/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/half-pi-mind/internal/agentcore)、[`conversation/manager_test.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/conversation/manager_test.go)
- Face Gateway 与 Super-agent：[`facegateway/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/half-pi-mind/internal/facegateway)、[`delegation/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/half-pi-mind/internal/delegation)、[`work/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/half-pi-mind/internal/work)、[`rules/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/half-pi-mind/internal/rules)
- Artifact、Vault 与 Compact：[`artifact/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/half-pi-mind/internal/artifact)、[`vault/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/half-pi-mind/internal/vault)、[`compact/engine_test.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/compact/engine_test.go)
