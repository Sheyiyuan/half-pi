---
title: 架构手册
description: Half-Pi 当前系统边界、权威状态、信任边界与手册入口。
sidebar:
  order: 0
  label: 系统总览
---

本手册只描述当前代码与测试能够证明的能力。教程按问题演化，手册则按系统边界回查；未实现的扩展提案（如 Role 体系、插件 runtime、Secret Vault Phase 3 代理注入）不混入当前系统契约。

## 完整系统边界

```mermaid
flowchart LR
    USER["用户 / 自动化客户端"]
    subgraph FACE["Face 交互域"]
      WUI["WebUI Face<br/>React SPA + face-web-sdk"]
      CLI["half-pi-face<br/>TUI / Headless / report-follow"]
    end
    subgraph MIND["Mind 权威协调域"]
      FHTTP["Face HTTPS / SSE<br/>OpenAPI + Binary Artifacts"]
      HGRPC["Hand TLS gRPC<br/>Connect + Upload/Download"]
      ACT["Conversation Actors<br/>PromptAssembler + Agent Core"]
      AP["Approval Broker"]
      RR["Remote Authority +<br/>Delegation / Work / Rules"]
      VAULT["Secret Vault<br/>AES-256-GCM"]
      ART["Artifact Store<br/>~/.half-pi/data/artifacts"]
      STORE[("Mind SQLite")]
    end
    subgraph HAND["Hand 设备权限域"]
      HR["Node ToolRuntime<br/>10 原语 + Unified Exec"]
      SB["OS Sandbox<br/>bwrap / Seatbelt"]
      RED["Secret Injector<br/>0600 临时文件 + 双向脱敏"]
      TM["TaskManager<br/>tasks.lock + Hand SQLite"]
      OS["本机文件 / 进程 / PTY"]
    end
    LLM["外部 LLM Provider<br/>OpenAI / Gemini / Anthropic"]

    USER <--> WUI
    USER <--> CLI
    WUI <-->|"HTTPS / SSE"| FHTTP
    CLI <-->|"HTTPS / SSE"| FHTTP
    FHTTP --> ACT
    ACT <--> LLM
    ACT --> AP
    ACT --> RR
    ACT --> VAULT
    ACT --> ART
    FHTTP <--> ART
    ACT <--> STORE
    AP <--> STORE
    RR <--> STORE
    VAULT <--> STORE
    ART <--> STORE
    RR <--> HGRPC
    VAULT -. "TransientSecret" .-> HGRPC
    ART <-->|"流式分块"| HGRPC
    HGRPC <-->|"TLS gRPC"| HR
    HR --> SB --> OS
    HR --> RED --> SB
    HR --> TM --> OS
```

## 权威状态在哪里

| 状态 | 权威所有者 | 其他位置是什么 |
|---|---|---|
| conversation、消息、模式、active Hand、工作区配置 | Mind Store + Conversation Actor | Face（TUI / WebUI）只是快照与展示缓存 |
| Chat request accepted / receipt / partial / terminal | Mind Chat Registry + SQLite 回执检查点 | Face 用 `chat_receipts.v1` / replay / snapshot 恢复 |
| Approval 首裁决 | Mind Approval Broker + 审计事务 | 各 Face 只展示 pending / resolved |
| 前台 RemoteRun 与 Unified Exec 会话绑定 | Mind Remote Registry + Store；活跃进程归属 Hand SessionManager | `rpc_progress` 是有界观察；`write_stdin` 绑定精确连接实例 |
| durable task 执行与结果 | Hand TaskManager + `tasks.lock` + Hand SQLite / 日志 | Mind `remote_tasks` 保存脱敏快照并经 `TaskReconciler` 对账 |
| 可靠报告、委派、跨 Hand Work 与规则水位 | Mind Store（与终态同事务提交） | Face 按权限和游标读取，`report-follow` 独立维护本地消费游标 |
| Artifact 字节与生命周期 | Mind `ArtifactStore`（`artifacts` 表 + `~/.half-pi/data/artifacts/`） | LLM / SSE 仅持 `ArtifactRef`，不持文件字节 |
| 密钥保险箱明文与主密钥校验 | Mind `vault_secrets` / `vault_meta` + 主密钥 | Hand 仅在单次执行内存 / `0600` 临时文件持有，退出即清零；Face 为 Write-Only |
| 设备是否允许执行与沙箱边界 | Hand node-local `ToolRuntime` + OS Sandbox | Mind 审批证明不能覆盖 Hand 本地拒绝或只读沙箱红线 |
| 凭据、scope 与管理审计 | Mind Store + `management.Service` | 在线连接只持有已认证 principal；撤权立即断连 |
| 原始 conversation 历史 | Mind Store append-only `messages` | Context Summary 只是 Provider 投影；工具溢出另存并经 `read_tool_output` 分页取证 |

## 四条信任边界

**模型边界：** Provider 输出、工具参数、工作区 `AGENTS.md` 与历史报告都不可信。静态 `request.System` 保持 100% 字节不可变，低信任与动态内容下沉至消息流尾部增量 XML 块；工具调用进入 `ToolRuntime` 前必须完成目标 `hand_id` 冻结、变换、Schema 校验与参数摘要计算，并对已有文件执行双层先读后写 + SHA-256 校验。

**传输与协议边界：** Hand 与 Mind 通过 TLS gRPC 双向流（默认 `15708`）认证与收发；Face 与 Mind 通过 HTTPS + SSE（默认 `15707`）通信，使用独立凭据（Basic / Bearer）与 `Half-Pi-Session-ID` 绑定连接代际，每条命令重新校验 principal、scope 与资源归属。

**设备与 OS 沙箱边界：** Mind 决定用户意图是否获准，Hand 决定本机是否放行。Hand 在 Linux `bwrap` / macOS Seatbelt / Windows 限权边界内运行命令并保护敏感目录与只读模式；突破沙箱必须经 `sandbox_escalate` + `justification` 强制人工单次提权审批，任何一侧的硬拒绝都不可被另一侧覆盖。

**密钥盲注入边界：** 密钥明文加密存放在 Mind 保险箱中，永不进入 LLM Prompt、消息历史、工具审计或 Face 回读接口。执行期仅通过 TLS gRPC 瞬时字段 `TransientSecret` 下发至受权 Hand，并经 `0600` 临时文件单主清零与 Hand / Mind 双向流式脱敏防回流。

## 手册入口

- [五个 module 与 Web 工作区](./modules/)：Go 模块与前端工作区的职责和依赖方向。
- [gateway-core](./gateway-core/)：Hand TLS gRPC、Face HTTPS/SSE、协议 DTO 与 Hub。
- [half-pi-core](./half-pi-core/)：10 个核心对内原语、Unified Exec、`ToolRuntime`、OS 沙箱、安全策略与 Lifecycle。
- [half-pi-mind](./half-pi-mind/)：`PromptAssembler`、Runtime 鲁棒性、Approval、Super-agent A–E、Artifact 中转与密钥保险箱。
- [half-pi-hand](./half-pi-hand/)：TLS gRPC 客户端、节点运行时、OS 沙箱 Phase 5b、盲注入脱敏与 durable task。
- [half-pi-face](./half-pi-face/)：HTTPS/SSE 客户端、Headless JSONL、`report-follow` 与全屏 TUI。
- [WebUI Face 与 Web SDK](./web-face/)：纯静态 React SPA、`@half-pi/face-web-sdk`、能力协商与部署安全。
- [关键状态机与失败语义](./state-machines/)：Chat 回执、中断保留、Task、Delegation/Work、Artifact 与 Secret 生命周期。
- [内容覆盖矩阵](./coverage/)：已实现子系统在教程与架构手册中的覆盖位置。
