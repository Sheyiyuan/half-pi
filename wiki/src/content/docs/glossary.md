---
title: 术语表
description: Half-Pi 教程与架构手册中的核心中文、英文术语和项目名词。
sidebar:
  label: 术语表
---

术语按英文名或项目符号排序。首次阅读不必记忆，可从教程和架构手册中的链接回查。

## A–C

**AAD（Additional Authenticated Data，附加认证数据）** 参与 AEAD 完整性校验但不加密的元数据。Half-Pi 在密钥保险箱中用 `(secret_id, name, version)` 作为 AES-256-GCM 的 AAD 防止密文跨行替换；历史 `wss/` 兼容层也将 Envelope 头绑定进 AAD。

**Abort Partial Retention（中断部分保留）** Chat 在中途被取消或中断时，保留已完成的工具结果与已投递的 assistant 局部正文，并将 partial 内容与 `cancelled` 回执同事务提交，按能力协商向 Face 投影 `aborted` 状态。

**Actor（参与者模型中的状态所有者）** 串行处理属于同一对象的写操作。Half-Pi 每个 conversation 有独立 Actor。

**Admission（准入）** 副作用执行前，对身份、参数、策略、审批和必需审计作出的接纳决定。

**Agent** 能在目标、观察与动作之间循环的系统。语言模型只是其中负责生成候选下一步的一部分。

**Approval（审批）** 用户对一份绑定 request、run、目标 Hand、tool、密钥句柄（如有）与参数摘要的具体敏感动作作出的裁决。

**Artifact / Artifact Transfer（产物与文件传输）** Hand ↔ Mind ↔ Face 之间控制面与数据面分离的双向文件传输机制（`artifacts.v1`）。控制面仅流转轻量的 `ArtifactRef` 元数据与一次性 `TransferTicket`；数据面通过 Hand gRPC `UploadArtifact` / `DownloadArtifact` 与 Face 二进制 HTTP 端点传输字节，文件本体不进入 LLM 上下文。

**Blind Injection（盲注入）** 密钥保险箱的核心执行模式：LLM 只看到密钥元数据清单并在 `exec_command` 中传递逻辑句柄（如 `vault:github_token`），Mind 在审批通过后解密并经 TLS gRPC 的独立瞬时字段 `TransientSecret` 下发至 Hand 注入子进程，明文绝不进入 LLM 请求、消息历史或审计表。

**CAS（Compare-and-Swap，比较并交换）** 只有当前版本仍符合预期才提交变更的并发控制方式。Compact 用它避免旧摘要覆盖新上下文。

**Catalog（工具目录）** 工具名称、Schema、元注解（`ToolAnnotations`）与版本的可查询集合。

**Chat** 一次被 Mind 接纳并最终达到 `succeeded`、`failed`、`cancelled` 或 `timed_out` 的 conversation 操作，不等同于某次 HTTP/SSE 连接。

**Context Summary（上下文摘要）** 覆盖旧消息前缀的版本化模型视图投影；不删除或改写原始消息。

**Conversation** 用户可持续恢复的一段对话；拥有独立 Actor、session 状态、默认 Hand 与消息历史。

## D–H

**Delegation（只读委派）** Super-agent D 阶段能力（`delegations.v1`）：由父 Chat 持久接纳、按 Hand 与全局配额领取的隔离上下文只读 Worker，可在授权范围内检查任务状态、结果与有界日志，支持详细证据单次审批（`delegation_approvals.v1`）与持久取消。

**Digest（摘要）** 对规范数据计算的 SHA-256 等固定长度值，用于证明审批与实际参数对应、校验先读后写文件新鲜度，不用于恢复原文。

**Detail mode（详情模式）** Face 订阅协商的 `transparent` 或 `summary` 视图。模式在工具、run 或 task admission 时冻结，不能把既有摘要历史升级为透明原文。

**Display projection（展示投影）** 面向用户的版本化参数或结果视图，经过 schema/中央规则的 `show`、`mask`、`hide`、`preview` 处理；它不替代冻结调用摘要，也不进入安全审计表。

**Doom-Loop Guard（死循环熔断）** Agent Runtime P0 保护机制，基于稳定进度指纹检测模型陷入重复无效工具调用循环，并经完整 assistant delivery 管线安全收束。

**Durable task（持久化后台任务）** 在 Hand 网络断开后仍可继续，并由 Hand 本地 SQLite（受 `tasks.lock` 独占保护）与受限日志文件保存状态的任务；对应 `exec_command(durable=true)`。

**Envelope（信封）** Headless JSONL 与历史 `wss/` 兼容层使用的统一消息外壳。生产网络已迁移至 Hand TLS gRPC（Protobuf）与 Face HTTPS/SSE 直接传输类型化消息。

**EventBus（事件总线）** 进程内尽力观察通道，不承担安全 Guard 或权威业务状态。

**Face** 用户或自动化客户端的无状态交互端。当前实现包括纯静态 React WebUI（`@half-pi/face-web-sdk` + `web-ui`）、全屏 Bubble Tea TUI、Headless JSONL 与 `report-follow`。

**Face HTTPS/SSE** Face 与 Mind 之间的现行生产传输协议（`gateway-core/facehttp`）：通过 `GET /api/v1/events` 建立 SSE 事件流（HTTP Basic / Bearer 鉴权并返回 `Half-Pi-Session-ID`），通过 `POST /api/v1/*` 发送命令，并经独立二进制端点读写 Artifact；OpenAPI 契约发布在 `/api/v1/openapi.json`。

**Fail closed（失败关闭）** 依赖或检查失败时拒绝继续，而不是扩大权限。例如 admission audit 失败、显式沙箱不可用或保险箱主密钥校验失败时均拒绝放行。

**Fail open（失败开放）** 非关键观察失败时业务继续。例如普通 Observer 队列满不会改变工具结果。

**FrozenInvocation（冻结调用）** 完成变换、目标 `target_hand_id` 解析与 Schema 校验后，不再允许替换工具或参数的调用事实，带有规范化参数摘要。

**Guard（守卫）** Lifecycle 中只能保持或收紧裁决的同步 Hook。

**Hand** 位于目标设备的轻量执行进程，经 TLS gRPC 主动连接 Mind，拥有 node-local `ToolRuntime`、OS 级沙箱与本机最终拒绝权。

**Headless Face** 通过 stdin / stdout JSONL 使用正式 Face 协议的非图形客户端，适合脚本、CI 测试与其他 Agent 接入。

**Hub** Mind 内管理已认证 Face / Hand peer 主体、在线连接代际、即时撤权和消息分发的 Gateway 组件。

## L–R

**Lifecycle（生命周期）** Message、Model、Assistant、Tool、Security、Approval 与 Chat 共用的 Meta、Phase、Outcome 和 Hook 契约。

**LLM（Large Language Model，语言模型）** 根据输入生成文字或结构化工具调用的模型，不是完整 Agent。

**Mind** Half-Pi 的智能与协调状态中心，持有模型、PromptAssembler、conversation、审批、远程执行权威、Super-agent 委派/Work、Artifact 中转、密钥保险箱、Gateway 与 SQLite Store。

**Observer（观察者）** 接收隔离事件视图的异步、有界 Hook，不能改变业务事实。

**OS Sandbox（OS 级沙箱）** Hand 侧内核级执行隔离边界（Phase 5b）：Linux 使用 `bubblewrap`（`bwrap`）命名空间隔离，macOS 使用原生 Seatbelt（`sandbox-exec`），Windows 使用受限工作区边界与 Job Object。支持 `read-only`、`workspace-write`、`danger-full-access`（默认 `mode=auto`）及 `sandbox_escalate` + `justification` 单次人工提权闭环。

**Outbox（事务发件箱）** 与业务 / 审计事实同事务写入、随后由 dispatcher 可靠投递的记录。

**Principal（主体）** 认证后绑定到连接的稳定凭据身份；不是可复用的显示 label。Face 每条命令与 Hand 后台任务都会核验 principal 归属。

**Progress（进度）** 有界、可能丢失的运行观察，不代表 terminal status。

**PromptAssembler / Prompt Cache** Mind 的有序模块化提示词装配器：按固定段序确定性组装静态前缀（接入 `soul.md`）并保证整个会话期间 `request.System` 100% 字节不可变，将 `<runtime_context>`、工作区 `AGENTS.md`、本轮 `@path`/`/skill` 与 `<session_reports trust="untrusted_data">` 移至消息流尾部增量 XML 块并随历史冻结，从而最大化 LLM Prompt Cache 命中率。

**Provider（模型提供商适配器）** 把统一模型请求翻译为具体服务协议并还原统一响应（支持 OpenAI 兼容、Gemini、Anthropic，及流式 Idle Watchdog）。

**Read-Before-Write Guard（先读后写守卫）** Mind 会话级观测表 + Hand 落盘前 SHA-256 新鲜度校验的双层机制：对已有文件执行 `edit_file` 或覆写/追加 `write_file` 前必须先经本会话 `read_file` 观测，且磁盘文件未被外部并发篡改；Compact 折叠历史后自动清空观测表。

**Receipt（回执）** `chat_receipts.v1` 提供的持久 Chat 状态查询结果（活跃、中断、已提交历史、已提交终态、过期、未知），用于在断线重连或进程重启后可靠对账。

**RemoteRun（远程运行）** Mind 对一次发往 Hand 的前台 RPC 建立的状态与审计对象。

**Replay（请求重放）** 用相同 principal、request ID 和 payload 取回已有接纳或终态；不是再次执行动作。

**Report / Rule Report（可靠报告与规则报告）** Super-agent B/E 阶段产物：Mind 将已确认的任务终态、审批过期或中断事实与唯一报告同事务提交（`reports.v1`）；规则引擎可按任务失败规则自动生成规则报告（`rule_reports.v1`）并触发受权只读分析（`rule_analysis.v1`），外部消费者可通过 Face `report-follow` 按持久游标消费 JSONL。

**Reviewer（安全复核模型）** 与主 Agent 隔离、无工具，只能返回 `allow` 或 `require_user` 的独立模型请求（支持工作区动态配置 `review_model_id`）。

## S–W

**Scope（权限范围）** Face principal 可执行的命令集合（如 `observer` / `operator` profile 或显式 scope，含 `face:secrets:manage` 等）；每条 command 都重新校验。

**Secret Vault（密钥保险箱）** Mind 侧加密凭据存储（`vault_secrets` + `vault_meta` 主密钥校验，AES-256-GCM 加密）。仅支持 CLI/IPC 与 Face `secrets.v1` Write-Only 管理（永不回读明文），通过 Hand `TransientSecret` 句柄盲注入、`0600` 临时文件隔离清零与双向流式输出脱敏保护凭据。

**SessionGroup（会话组）** 工作区、Soul、默认安全模式、`review_model_id` 与 Skill 可见性的隔离边界，可包含多个 session。

**Snapshot（快照）** Mind 为 Face 合并的 conversation、消息、审批、run、task 与工作状态的当前权威视图。

**Summary（摘要视图）** 工具详情的最小展示形式，只含工具、状态、长度、digest、稳定错误类别和告警，不含原始参数或结果正文。

**Terminal state（终态）** 状态机不再接受普通进展的结果，如 `succeeded`、`failed`、`cancelled`、`timed_out` 或 `lost`。

**TLS gRPC (`handgrpc`)** Hand 与 Mind 之间的现行生产传输协议（默认端口 `15708`），基于一条双向流 `Connect` 完成注册、RPC 派发、取消、进度与结果回传，并附带独立的 `UploadArtifact` / `DownloadArtifact` 流式 RPC。

**Tool（工具）** 向模型描述、由系统实现的结构化动作。Half-Pi 默认收敛为 10 个核心对内原语；注册并不等于获准执行。

**Tool history projection（工具历史投影）** Store 为已接纳工具调用保存的版本化展示记录，供 `snapshot.tool_history` 恢复；透明记录可降级为 summary，旧历史不回填透明详情。

**ToolRuntime** Half-Pi 生产工具调用唯一入口，负责变换、Schema、目标与参数冻结、Guard、授权、审计、执行与结果交付。

**Transformer（变换器）** Lifecycle 中在规定阶段改变调用或交付内容的 Hook；不能绕过强制确认或 hard deny。

**Transparent（透明视图）** 工具详情展示模式，返回经过展示策略处理的参数、progress 和可靠终态，可能包含用户自己传入的秘密；不等于安全审计原文。

**TUI（Terminal User Interface，终端用户界面）** Half-Pi Face 的 Bubble Tea 全屏工作台。

**Unified Exec（统一进程执行）** Codex 风格的跨平台进程与交互终端模型：`exec_command` 在 `yield_time_ms` 内结束则直出，未结束则返回 `session_id` 进入交互观察态；后续通过 `write_stdin` 发送输入、`Ctrl-C` 或拉取增量输出，不复用共享 Bash 壳。

**WebUI Face** 基于纯静态 React 19 SPA（`web/apps/web-ui`）与框架无关纯 TypeScript SDK（`@half-pi/face-web-sdk`）的浏览器端 Face，零 BFF 直连 Mind HTTPS/SSE，支持桌面/移动端响应式布局、多标签页协调与同源或 CORS 部署。

**Wire contract（线上契约）** 跨进程消息的类型、字段、顺序、能力协商标志与验证规则。

**Work（跨 Hand 工作）** Super-agent D 阶段跨设备只读编排（`work.v1` / `work_control.v1` / `work_cancel.v1`）：把失败诊断与成功对照等步骤分发给多台 Hand 上的单设备 Worker，支持持久接管、显式交还、原发起主体或本地管理永久取消，终态与汇总报告同事务提交。

**Writer** EventBus 的展示输出端，例如 `ConsoleWriter` 与 JSONL `FileWriter`。
