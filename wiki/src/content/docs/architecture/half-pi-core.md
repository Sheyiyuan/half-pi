---
title: half-pi-core
description: 10 个核心对内原语、Unified Exec、ToolRuntime、OS 沙箱、安全策略、Lifecycle 与 EventBus 契约。
sidebar:
  order: 3
---

`half-pi-core` 是 Mind 与 Hand 共享的执行地基。它原则上保持零外部依赖（唯一经过审查的例外是生成 unified diff 的纯 Go 库 `github.com/hexops/gotextdiff`），避免任一进程复制或削弱生产工具准入链。

## ToolRuntime 与 10 个核心对内原语

```mermaid
flowchart LR
    I["Invocation"] --> TR["Transformer + target_hand_id 解析"] --> SV["Schema 校验"]
    SV --> F["FrozenInvocation + canonical args_digest"]
    F --> G["Guards (含先读后写检查)"] --> A["Authorizer"] --> AU["Admission audit"]
    AU --> E["一次性 Execute"] --> RT["Result transformer"] --> TA["Terminal audit"]
```

`executor.ToolRuntime` 是生产工具执行的唯一入口，不存在 `SkipChecks` 旁路。Catalog 解析工具、维护不可变快照与 `ToolAnnotations`（`Group` / `WorkspaceBound` / `ReadOnly` / `Destructive` / `Idempotent`）。外部远程执行经一次性 `PreparedExternal` 绑定 run、目标 Hand、工具、规范化参数摘要与后台标志。

Half-Pi 将默认对内工具收敛为 **10 个静态核心对内原语**（会话期间顶层 Schema 100% 静态以保护 Prompt Cache）：

| 类别 | 工具 | 核心职责 |
|---|---|---|
| **Unified Exec**（2） | `exec_command`、`write_stdin` | 跨平台统一命令、交互式 PTY（`tty: true` + `yield_time_ms` 返回 `session_id`）与持久后台任务（`durable: true`）；支持 `sandbox_escalate`、`justification` 及 `secrets`/`secret_files` 句柄注入 |
| **受控文件与搜索**（5） | `read_file`、`edit_file`、`write_file`、`grep`、`list_files` | 分段读取与 SHA-256 指纹登记、精确/批量原子编辑与 unified diff、合并正则与 `.gitignore` 搜索、结构化目录列举 |
| **Mind 内核控制面**（3） | `hand`、`read_tool_output`、`view_skill` | 设备与后台任务统一控制面、溢出工具输出分页取证、受 `SessionGroup` 隔离的 Skill 全文读取 |

- 工作环境工具（前 7 个）统一支持可选 `hand_id` 路由，并在审批前冻结 `target_hand_id`；纯服务模式下绝不静默回退到 Mind 宿主机。
- 委派启用时额外挂载 `delegate_task`；Artifact 启用时挂载 `publish_file` / `fetch_artifact`；`use_hand` 保留为自定义 Hand 扩展工具的隐藏兜底。

### 强制先读后写守卫（Read-Before-Write）

- `read_file` 读取文件（`<= 16 MiB`）时返回 `{ canonical_path, sha256, size, mtime_unix_ns }`，Mind 会话 Actor 登记至 `observedFiles[(hand_id, canonical_path)]`。
- `edit_file` 与覆盖/追加已有文件的 `write_file` 必须先经本会话观测，否则在审批前直接拒绝；通过后 Mind 随 RPC 附带 `expected_sha256`，Hand 落盘前复核磁盘文件指纹防并发篡改，并在写入后返回 `post_sha256` 刷新观测。
- 触发上下文压缩（Compact）折叠历史后自动清空 `observedFiles`，防止基于摘要盲改。

## OS 级沙箱（`sandbox/`）

`sandbox/` 提供跨平台三档隔离契约（`read-only`、`workspace-write`、`danger-full-access`，Hand 默认 `mode=auto`、`allow_network=true`，显式模式不可用时 fail closed）：

- **Linux**：基于 `bubblewrap`（`bwrap`）实现挂载、进程与 Unix socket 隔离，遮蔽敏感目录并清理子进程凭据环境变量。
- **macOS**：基于原生 Seatbelt（`sandbox-exec`）生成配置，并对 `extra_ro_paths` 强制写保护。
- **Windows**：基于受限工作区边界与 Job Object 进程树清理。
- **单次提权闭环**：命令携带 `sandbox_escalate: true` 与 `justification` 时强制进入人工提权审批，且提权执行关闭 stdin、拒绝 `tty` 并等待退出，不产生可交互的 `write_stdin` 会话。`read-only` 模式下原生文件写入工具（`write_file`、`edit_file`、`fetch_artifact`）在接纳阶段直接拒绝。

## 安全策略（`security/`）

- **四模式**：`strict`、`normal`、`review`、`yolo`（`trust` / `ai_review` 仅作读取兼容别名，持久化统一写 `review`）。
- **纯 Go Shell Token 词法解析与前缀匹配**：按 `Deny > Ask > Allow` 匹配规范化 Token 前缀；检测到命令替换（`$(...)`/反引号）、进程替换（`<(...)`）、花括号展开、复合链（`&&`/`||`/`;`/`|`）、重定向或未闭合引号时，自动禁用前缀放行并降级为人工确认。
- 硬编码黑名单与 strict hard deny 不可被 Reviewer 或用户审批覆盖；`DefaultConfirm` 工具在 `review` 模式下由无工具 AI Reviewer 裁决，在 `yolo` 下放行，但带 `require_confirm` 密钥或高危披露命令（`env`/`printenv`/`echo`/`base64` 等）仍强制人工确认。

## Lifecycle 与工具展示投影

Message、Model、Assistant、Tool、Security、Approval、Chat 共享 Meta / Phase / Outcome。四类 Hook 能力严格分离：Guard 单调收紧；Transformer 改变准入前输入或交付结果；Observer 异步有界且 fail open；Auditor 按阶段决定是否 fail closed。

`PropertySchema.Display` 定义用户展示投影（`show` / `mask` / `hide` / `preview`），仅作用于展示面，不替代安全裁决或安全审计：中央高置信字段名规则可将 `show`/`preview` 收紧为 `mask`，显式 `hide` 不可放宽；参数与结果按连接冻结的 `summary` / `transparent` 视图交付，不进入审批与安全审计表。

## EventBus

EventBus 负责进程内观察与 `ConsoleWriter` / JSONL `FileWriter`。`PublishSync` 保障 REPL 输出顺序，但不承担 Guard、领域权威状态或必需审计。

## 失败语义速查

| 组件 | 失败策略 |
|---|---|
| Guard 超时 / panic | fail closed |
| 无 Authorizer | deny |
| 显式 OS 沙箱不可用 | fail closed |
| 先读后写未观测或 SHA-256 冲突 | 拒绝写入，提示重新 `read_file` |
| Observer 满 / panic | fail open，不改变业务事实 |
| Admission audit 失败 | 不执行副作用 |
| Terminal audit 失败 | 保留执行事实，交付状态单独表达 |

源码与行为测试入口：[`executor/runtime.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-core/executor/runtime.go)、[`tools/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/half-pi-core/tools)、[`sandbox/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/half-pi-core/sandbox)、[`security/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/half-pi-core/security)、[`lifecycle/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/half-pi-core/lifecycle)。
