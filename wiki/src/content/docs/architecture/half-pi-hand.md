---
title: half-pi-hand
description: TLS gRPC 客户端、节点 ToolRuntime、OS 级沙箱 Phase 5b、盲注入脱敏、Artifact 流式读写与 durable task。
sidebar:
  order: 5
---

Hand 把 Agent 能力延伸到一台具体设备，同时始终保留这台设备的最终拒绝权。它不加载 conversation，也不自行决定用户目标，仅主动连接 Mind（无需暴露任何入站监听端口）。

```mermaid
flowchart TD
    GRPC["TLS gRPC 客户端<br/>Connect 双向流 + Upload/DownloadArtifact"] --> RPC["RPC 验签 / deadline / 审批摘要复核"]
    RPC --> RT["node-local ToolRuntime<br/>10 原语 + 先读后写 SHA-256"]
    RT --> AUTH["Hand Authorizer<br/>allow/deny + 策略 + 只读模式红线"]
    AUTH --> SEC["TransientSecret 注入器<br/>0600 临时文件 + 双向流式脱敏"]
    AUTH --> SB["OS Sandbox (Phase 5b)<br/>Linux bwrap / macOS Seatbelt / Win 边界"]
    SEC --> SB
    SB --> UEX["Unified Exec SessionManager<br/>32 会话 LRU + PTY (连接实例绑定)"]
    SB --> FS["受限工作区文件 / 非阻塞常规文件打开"]
    RPC --> TM["TaskManager<br/>tasks.lock + Hand SQLite + 日志"]
    TM --> OS["本机进程树 (PGID / Job Object)"]
    UEX --> OS
```

## TLS gRPC 连接与身份

- Hand 使用独立 `token` + `application_key` 与可选 `ca_file` 主动连接 Mind 的 `grpcs://<host>:15708`，通过 `Connect` 双向流完成注册、上报 `HandInfo`（OS/架构/工作区/沙箱能力/工具列表）与收发 RPC。
- 断线后按指数退避重连（`1s → 2s → 4s → … → max_backoff`，默认 `60s`）；连接恢复不自动重跑前台 RPC，而是配合 Mind 对账持久后台任务。

## 节点运行时与 Unified Exec

- 每条入站 RPC 在 `handleRPC` 校验 payload、超时 deadline、一次性审批摘要与参数绑定后，进入 node-local `executor.ToolRuntime` 与 Hand Authorizer。Mind 的外部准入只是输入证据之一，绝不能覆盖 Hand 本地的工具 allow/deny、路径越界检查或只读沙箱红线。
- **Unified Exec 会话表**：每台 Hand 维护有界活跃会话（默认最多 32 个，空闲超时自动回收与 LRU 淘汰）。`exec_command` 在 `yield_time_ms` 内退出则直接返回；超时仍在运行则返回 `session_id` 供 `write_stdin` 交互。`write_stdin` 严格绑定精确的 Hand 连接实例，防止重连后旧会话泄漏输入。
- **文件安全加固**：跨平台采用非阻塞常规文件打开（防 FIFO 竞争阻塞）；`edit_file` / `write_file` 在原子落盘前复核 `expected_sha256` 防止覆盖外部修改，并保持原文件权限。

## OS 级沙箱（Phase 5b）

Hand 默认采用 `mode = "auto"`、`allow_network = true`（显式指定不可用模式时 fail closed）：

- **Linux (`bwrap`)**：隔离挂载与命名空间、隔离 Unix socket、遮蔽工作区内外敏感子目录（如 `~/.ssh`、`.env` 等），禁止以受保护目录或其子目录作为工作区；子进程显式清洗环境变量，绝不透传 Hand 连接令牌或应用层密钥。
- **macOS (Seatbelt)**：基于 `sandbox-exec` 限制文件系统读写，并对 `extra_ro_paths` 规范化路径强制禁止写入。
- **Windows**：以受限工作区边界配合 Job Object 进程树清理（Unix 使用进程组 PGID 清理）。
- **只读模式与单次提权**：`read-only` 模式下直接拒绝 `write_file`、`edit_file` 与 `fetch_artifact`；携带 `sandbox_escalate: true` 的提权命令强制关闭 stdin、拒绝 `tty` 并等待退出，不会返回可供 `write_stdin` 复用的会话。

## 密钥盲注入与双向输出脱敏

- 密钥明文通过 `hand.proto` 的独立瞬时字段 `TransientSecret` 传入（不进入参数 JSON 或 Hand 日志），Hand 再次校验 `env_name` 白名单并硬拒绝 `PATH`、`LD_PRELOAD`、`DYLD_INSERT_LIBRARIES`、`NODE_OPTIONS`、`PYTHONPATH` 等高危变量。
- `secret_files` 优先写入内存文件系统（如 Linux `/dev/shm`）或 `0700` 临时目录下的 `0600` 文件；进程退出或取消后通过原文件描述符覆写零字节并安全删除目录项；原生文件工具自动屏蔽活跃密钥目录与文件别名。
- 注入密钥的前台命令禁止 `tty: true`、关闭 stdin（仅允许空 `chars` 轮询），`durable: true` 任务仅经 `cmd.Env` 传递而绝不落入 Hand SQLite。
- Hand 在发出 `rpc_progress` 与 `RunResult` 前对原文、trimmed、Base64 / URL-safe Base64 与 Percent-Encoding 形式执行跨分块滑动窗口流式掩码（替换为 `***REDACTED:<secret_name>***`），退出后立即清零明文切片。

## Artifact 流式读写

- `publish_file` 校验工作区路径、常规文件与大小上限，流式计算 SHA-256 并通过独立 gRPC `UploadArtifact` 以 `<= 256 KiB` 分块上传至 Mind，完成后仅在 `RunResult` 中返回轻量 `ResultBlock{kind:"artifact"}`。
- `fetch_artifact` 通过独立 gRPC `DownloadArtifact` 将 Face 上传或跨 Hand 中转的产物落盘至受限工作区（`read-only` 模式下拒绝）。

## Durable task（持久化后台任务）

- `TaskManager` 在初始化与恢复 SQLite 前独占 `tasks.dir` 下的 `tasks.lock`，SQLite 关闭后释放（防止多实例并发损坏状态）。
- Hand SQLite 保存不含原始参数与密钥明文的元数据，持久化 `hand_principal_id` 实现主体绑定；输出写入受限日志文件供分页读取。
- 同一条件写入原子提交任务终态与结构化结果（或不可用原因）；网络断开期间任务继续执行，Hand 进程重启则将遗留非终态任务收束为 `lost`，绝不自动重跑。

## 失败语义

| 情况 | Hand 行为 |
|---|---|
| 未知 / 禁止工具或 `read-only` 下写操作 | RPC rejected，不产生副作用 |
| 审批摘要、主体绑定或 `expected_sha256` 不匹配 | fail closed |
| `LD_PRELOAD` 等高危 env 或带密钥 `tty: true` | 硬拒绝 |
| 前台连接断开 | 当前前台 RPC 按取消 / deadline 收束，旧会话不再接受 `write_stdin` |
| durable task 运行中网络断开 | 本机继续执行，重连后供 Mind 对账查询 |
| Hand 进程重启 | 遗留非终态 durable task 标 `lost` |

证据入口：[`hand/hand_exec.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-hand/internal/hand/hand_exec.go)、[`taskmanager/manager.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-hand/internal/taskmanager/manager.go)、[`taskmanager/manager_test.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-hand/internal/taskmanager/manager_test.go)。
