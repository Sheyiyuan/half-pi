# Half-Pi Agent 工具套组、系统提示词与沙箱重构设计方案

> 状态：**Phase 1–5b 已全部落地验收（Linux `bwrap` / macOS Seatbelt / Windows 限权边界 + `sandbox_escalate` 提权闭环）** · 2026-12-10  
> 关联文档：[`agent-toolkit-benchmark.md`](agent-toolkit-benchmark.md) · [`face-protocol.md`](face-protocol.md) · [`device-worker.md`](device-worker.md) · [`agent-runtime-reference.md`](agent-runtime-reference.md) · [`role-architecture.md`](role-architecture.md)

---

## 1. 核心架构哲学（吸收四大 Harness 横评结论）

综合对 Claude Code、OpenAI Codex CLI（`codex-rs`）、DeepSeek Harness（DSH）与 Google Antigravity 的横评，并结合 Half-Pi **「Mind 控制面 + 多台 Hand 执行面 + 多端 Face 交互面」**的分布式架构，本方案确立五条核心原则：

1. **工具优先对内，对外胶水交给代码**：
   - **对内原语做成工具**：只有涉及 Harness 内核边界的能力——跨设备路由、沙箱执行、交互进程、审批审计、文件 Diff 投影、证据分页、受权 Skill 与隔离委派——才注册为模型工具。
   - **对外胶水交给代码 + CLI + Skill**：外部 API、Git/GitHub/Docker/K8s、数据计算、网页解析与格式转换等胶水工作，**不走 DSH“万物皆工具插件”的膨胀路线**，而是通过 Skill 文档指导模型在受沙箱保护的 `exec_command` 中用 Shell / Python / CLI 直接组合执行。
2. **极简静态工具表（保护 Prompt Cache）**：将默认 22 个碎片工具收敛至 **10 个高杠杆核心对内原语**；顶层工具 Schema 在会话期间 100% 静态，不随设备切换或状态变化动态增删。
3. **交互终端走 Codex Unified Exec 路线**：采用进程级独立受控会话（`exec_command` + `write_stdin` + `yield_time_ms`），**明确不做单壳持久 Bash**（规避 DSH `node-pty` + `printf/eval` 帧同步死锁与隐藏环境变量污染）。
4. **强制先读后写（Read-before-Write）与乐观防篡改**：修改或覆盖已有文件前必须先经本会话 `read_file` 观测，并在 Hand 落盘前校验文件摘要，杜绝盲改与静默覆盖外部变更。
5. **系统提示词去硬编码 + 静态前缀与动态尾部严格分离**：彻底移除 `chat.go` 硬编码提示词，将可变状态与不可信外部数据移出 `request.System`，把多轮 Prompt Cache 命中率从频繁击穿拉升至 90%+，同时规划 Hand 侧 OS 级沙箱以从根源消除审批疲劳。

---

## 2. 极简目标工具套组（22 → 10 个核心对内原语）

### 2.1 统一进程与交互终端（2 个，走 Codex 路线）

| 工具名 | 参数概览 | 核心职责 |
| :--- | :--- | :--- |
| `exec_command` | `command`, `cwd?`, `shell?`, `tty?`, `yield_time_ms?`, `durable?`, `task_timeout_ms?`, `sandbox_escalate?`, `justification?`, `confirm?`, `hand_id?` | 跨平台统一命令与进程启动入口（替代 Unix `exec_command` 与 Windows `exec_cmd`/`exec_ps`）。在 `yield_time_ms` 内结束直接返回输出；未结束时自动返回 `session_id` 与已产出预览，无缝进入交互或持续观察态。 |
| `write_stdin` | `session_id`, `chars?`, `yield_time_ms?`, `max_output_bytes?`, `hand_id?` | 向运行中的进程/PTY 会话写入输入、发送 `Ctrl-C`（`\x03`）或传空 `chars` 继续收取增量输出；进程退出后返回最终状态并释放槽位。 |

### 2.2 受控文件与搜索原语（5 个，统一带可选 `hand_id`）

| 工具名 | 参数概览 | 核心职责 |
| :--- | :--- | :--- |
| `read_file` | `path`, `offset?`, `limit?`, `char_offset?`, `hand_id?` | 分段读取文件（默认 `limit=200` 行，单行截断 2,000 字符，自动检测二进制文件，尾行给总行数与续读提示），并向 Mind 返回文件指纹供「先读后写」守卫登记。 |
| `edit_file` | `path`, (`old_string`+`new_string`+`replace_all?` \| `edits[]`), `hand_id?` | 精确唯一替换或同文件原子批量 `edits[]`；**强制先读后写 + 落盘前 SHA-256 新鲜度校验**；保留原文件权限并原子替换；生成 unified diff 供审批与 UI 展示。 |
| `write_file` | `path`, `content`, `append?`, `create_dirs?`, `hand_id?` | 创建新文件或覆盖/追加已有文件；新建文件直接放行，**覆盖/追加已存在文件强制先读后写 + 新鲜度校验**；保留已有权限并采用原子写。 |
| `grep` | `pattern`, `path?`, `regex?`, `case_insensitive?`, `include?`, `output_mode?`, `context_lines?`, `head_limit?`, `offset?`, `hand_id?` | 合并原 `grep` + `grep_regex`；默认 `output_mode: "files_with_matches"` 极大节省上下文；自动遵循 `.gitignore` 并跳过二进制与 `.git`/`node_modules`。 |
| `list_files` | `path?`, `recursive?`, `pattern?`, `prefix?`, `limit?`, `structured?`, `workspace_only?`, `include_hidden?`, `hand_id?` | 目录浏览与路径补全统一入口，保留既有工作区越界防护与结构化 `file_list` 结果块。 |

### 2.3 Mind 内核控制面（3 个常驻 + 1 个委派启用时挂载）

| 工具名 | 替代原工具 / 定位 | 核心职责 |
| :--- | :--- | :--- |
| `hand` | 合并原 `list_hands`、`get_hand_info`、`select_hand`、`get_hand_task`、`read_hand_task_log`、`cancel_hand_task` | 单一设备与持久后台任务控制面：`action: "list" \| "info" \| "select" \| "task_list" \| "task_log" \| "task_cancel"`。`select` 直接返回新默认 Hand 的紧凑环境摘要。 |
| `read_tool_output` | 保留 | 分页取证 Mind 侧被 32 KiB 预算截断的溢出输出（8 KiB/页，同轮保留至 64 KiB），参数与 `hand(action="task_log")` 统一对齐 `offset`/`limit`。 |
| `view_skill` | 保留并吸收 `list_skills` | 按名称加载受 `SessionGroup` 隔离的 Skill 全文；对外集成与外部 CLI 工作流全部沉淀为 Skill + 脚本，不再膨胀为内置工具。 |
| `delegate_task` | 保留（委派启用时挂载，衔接 Role 职能） | 在隔离上下文内发起只读/职能委派（常驻核心对内原语保持 10 个，启用委派时为 11 个）。 |

> **可选扩展与退场项**：
> - **退场 / 移出默认核心**：`grep_regex`（并入 `grep`）、`calculator`、`check_security`、`list_skills`、6 个碎片 Hand 工具。
> - **`web_search` / `web_fetch`**：降级为**按配置可选挂载**（仅在 Hand 沙箱禁网且确需 Mind 代查公网时开启）；有受控网络时外部检索/抓取交给代码与 CLI。
> - **`use_hand`**：退化为隐藏兜底原语，仅在目标 Hand 注册了非标准自定义扩展工具时使用，并可辅以 `hand(action="tool_schema")` 按需查看扩展工具 Schema（不破坏顶层静态工具表）。
> - **`update_plan`**：可选轻量会话进度工具（仅在需要 WebUI/TUI 实时展示步骤清单时启用）。

---

## 3. 核心机制设计

### 3.1 工作环境工具的 `hand_id` 路由与审批前冻结

1. **目标解析顺序**（适用于 `exec_command`、`write_stdin`、`read_file`、`edit_file`、`write_file`、`grep`、`list_files`）：
   - 显式传入 `hand_id`：若为 `"local"`，仅在 Mind 明确启用本地执行（`--repl` 或 `server.allow_local_tools = true`）且当前主体/Role 获准时运行本地实现；否则路由至指定 Hand。
   - 省略 `hand_id`：读取会话持久化默认设备 `bridge.ActiveHand()`。
   - **无默认 Hand 且未传 `hand_id`**：纯服务模式下**绝不静默回退到 Mind 宿主机**，直接返回结构化错误并列出当前在线 Hand 引导选择；仅本地 REPL 无在线 Hand 时允许回退 `"local"`。
2. **审批前冻结**：在 `executor.ToolRuntime` 的冻结与审批阶段之前解析出最终 `target_hand_id`，将其绑定进 `Approval`、审计记录与一次性 `PreparedExternal` 摘要。Face 审批卡明确显示目标设备名称，避免审批等待期间切换默认 Hand 造成目标漂移。
   - **摘要口径**：`PreparedExternal` 与 Hand 侧复核使用的 `args_digest` 基于剥离 `hand_id` 后的规范化 Hand 参数计算；`target_hand_id` 单独显式绑定在 `Approval` 与审计元数据中，保证 Mind/Hand 参数摘要一致且目标设备不可篡改。
3. **跨平台兼容**：Mind 统一暴露 `exec_command`，遇到旧版 Windows Hand 仅注册 `exec_cmd` / `exec_ps` 时由路由层按 `shell` 透明映射；新版 Hand 统一实现 `exec_command`（Unix 默认 `sh`/`bash`，Windows 默认 `powershell`/`cmd` + Job Object 进程树清理）。

---

### 3.2 Codex 风格 Unified Exec 交互终端与持久后台任务协同

借鉴 `openai/codex` 的 `UnifiedExecProcessManager`，将短命令、长跑进程与交互式 PTY 收束为统一模型，同时保留 Half-Pi 已落地的断线可恢复持久后台任务：

1. **交互/瞬时托管进程（默认 `durable: false`）**：
   - Hand 维护有界进程表（每台 Hand 默认最多 32 个活跃会话，满载时按 `last_used` LRU 清理最久未用的空闲会话；设默认空闲回收超时如 15 分钟）。
   - `exec_command` 按 `yield_time_ms`（默认 10,000 ms，范围 250–30,000 ms）同步等待：
     - 期限内退出 → 直接返回退出码、耗时与输出（Head+Tail 有界截断），不留残留会话。
     - 期限内仍在运行 → 返回 `session_id`、已产出文本与运行状态；模型后续通过 `write_stdin(session_id, chars, yield_time_ms)` 交互输入、发 `\x03`（Ctrl-C）或空 `chars` 继续拉取增量。
   - 当 `tty: true` 时，Unix 通过 `creack/pty`、Windows 通过 ConPTY 为**该单个进程**分配独立 PTY（绝不复用共享 Bash 壳）。
2. **持久后台任务（`durable: true`）**：
   - 用于需要跨越 Mind/Face 断线继续运行、落盘受限日志并由 Phase B 产出唯一终态报告的重型作业（长构建、训练、测试套件）。
   - 继续走 Hand SQLite `taskmanager` + `tasks.lock` + 强制确认，并由 `hand(action="task_list" | "task_log" | "task_cancel")` 统一查询、分页与对账取消。
3. **无沙箱过渡期的交互安全门禁**：
   - 在 Hand 未开启 OS 沙箱时，`tty: true` 启动交互会话强制进入人工确认，并在审批卡中明确警示：“启动交互式终端会话：在 Phase 5 OS 沙箱启用前，后续 `write_stdin` 不会按单条命令走完整的 Shell allow/deny 策略检查”。
   - 过渡期内所有 `write_stdin` 须记入无秘密审计摘要，并对非空 `chars` 至少执行黑名单规则拦截；待开启 Hand OS 沙箱后，沙箱边界覆盖整个进程树，`tty: true` 与 `write_stdin` 均被内核锁定在沙箱内，可直接安全放行。

---

### 3.3 强制先读后写（Read-before-Write）与乐观防篡改守卫

参考 Claude Code 的 Read-before-Edit 机制，针对 Half-Pi 的多设备特性升级为 **「会话级观测 + Hand 端 SHA-256 乐观锁」**：

1. **观测登记（Mind Actor 侧）**：
   - Hand 执行 `read_file` 时，在内部结果元数据中一并返回 `{ canonical_path, sha256, size, mtime_unix_ns }`（基于读取时的完整文件字节计算）。
   - **大文件哈希上限（默认 `≤ 16 MiB`）**：超过上限的大文件在 `read_file` 时跳过全文件 SHA-256 计算，避免读取前 200 行时引发 I/O 卡顿；未生成完整摘要的超大文件会被整文件 `edit_file` 与覆写型 `write_file` 明确拒绝。
   - Mind 会话 Actor 维护有界内存表 `observedFiles[(hand_id, canonical_path)] = { sha256, size, observed_seq }`。
   - 同一会话的 `write_file` / `edit_file` 成功后，Hand 返回写入后的 `post_sha256`，Mind 立即刷新观测表，确保模型连续多步编辑同一文件无需重复 `read_file`。
2. **写入前强校验（Mind + Hand 双层把关）**：
   - **`edit_file`**：
     - Mind 侧若无 `(target_hand_id, path)` 的观测记录 → **在进入审批前直接拒绝**，提示模型先调用 `read_file`。
     - 有观测记录时，Mind 在 RPC 中附带 `expected_sha256`；Hand 在读取目标文件并准备原子替换前复核当前磁盘文件 SHA-256，若不一致则中止写入并返回明确错误（“文件自上次读取后已被外部修改，请重新 `read_file`”）。
   - **`write_file`**：
     - 若文件已存在且本会话未曾 `read_file`（Mind 未传 `expected_sha256` 且标记 `require_not_exists: true`）→ Hand 检测到文件已存在即拒绝覆盖，提示先 `read_file` 查看后再决定覆写或改用 `edit_file`。
     - 新建不存在的文件 → 无需先读，直接放行并登记新文件 `post_sha256`。
     - 覆写/追加已存在且已观测的文件 → 同样校验 `expected_sha256` 防止覆盖外部并发修改。
3. **Compaction 联动**：
   - 当会话触发上下文压缩（`internal/compact`）并折叠了早期的 `read_file` 历史时，自动清空 `observedFiles`，强制模型在后续修改前重新读取最新内容，避免依赖压缩摘要盲改代码。

---

## 4. 系统提示词去硬编码与 Prompt Cache 架构

### 4.1 彻底清除当前源码中的 5 处硬伤

对照现有 [`chat.go`](../modules/half-pi-mind/internal/agentcore/chat.go#L36-L58)、[`face_references.go`](../modules/half-pi-mind/internal/agentcore/face_references.go) 与 [`report_context.go`](../modules/half-pi-mind/internal/agentcore/report_context.go)，重构目标如下：

1. **移除硬编码 `loadSoul(mode)`**：
   - 默认基础人设与原则拆为独立 Markdown 模板文件（通过 `//go:embed` 内置作为兜底，支持 `~/.half-pi/soul.md`、`session_groups.soul_path`、`sessions.soul_path` 与未来 Role 人设覆盖，真正接通仓库现有的 [`soul.md`](../modules/half-pi-mind/soul.md)）。
   - 删掉矛盾的“通过工具调用在本地执行任务”和过时的 5 步 `use_hand` 教条。
2. **引入有序模块化装配器（`PromptAssembler`）**：
   - 取代散落各处的 `system += ...`，按固定数值段顺序确定性组装静态前缀，且遵循“精炼判断导向”原则（写清先探索再提问/修改、改后验证、诚实透明、精确引用路径，不写冗长微操禁令）：
     - `000` 身份与工程准则（`soul.md` / Role 人设）
     - `100` 信任层级与安全模式静态说明（明确 `System > User > Workspace AGENTS.md > Tool Output / Session Reports`）
     - `200` 精简工具使用原则（工作环境工具默认走当前 Hand、强制先读后写、优先用代码/CLI 处理外部胶水）
     - `300` 冻结的 Role 长期记忆快照（预留位，会话中途更新不改前缀）
     - `400` 当前 `SessionGroup` 可见 Skill 摘要索引
3. **静态前缀与尾部增量块严格分离（修复 Prompt Cache 击穿与信任倒置）**：
   - **`request.System` 在整个会话期间保持 100% 字节不可变**。
   - 以下四类动态或低信任内容**全部移出 `request.System`**，改为在发给模型的消息流尾部（紧邻当轮 `user` 消息）以结构化 XML 块按需增量注入：
     - `<runtime_context>`：仅在首轮或变化时注入一次当前安全模式、`active_hand`（`status` / `os` / `arch` / `workdir` / 扩展工具）。没变化零重复字节。
     - `<workspace_instructions source="AGENTS.md">`：按字节预算（默认 ≤ 16 KiB）读取目标 Hand 工作区的 `AGENTS.md`，仅首轮或切换 Hand / 文件摘要变更时注入一次。
     - `<explicit_references>`：本轮用户显式附带的 `@path` 绑定与 `/skill` 全文，仅随本轮 `user` 消息发送。
     - `<session_reports trust="untrusted_data">`：近期任务/审批/规则报告 JSON，从最高权限的 `system` 角色降级到显式标明低信任的数据块，兼得防注入与高缓存命中率。
   - **历史投影冻结（保跨轮前缀一致）**：第 N 轮实际注入的上述尾部增量 XML 块必须随第 N 轮历史投影持久化/冻结（Face 展示层按需过滤或折叠），确保第 N+1 轮拼装历史消息时前 N 轮前缀字节完全一致，绝不击穿 Prompt Cache。
4. **Compaction 复用热前缀（吸收 DSH 实践）**：
   - 优化 `internal/compact`：在条件允许时复用当前会话原样 `system + tools + history` 前缀并在尾部追加压缩指令，避免压缩本身冷启动重算整段上下文。

---

## 5. Hand 侧 OS 级沙箱与安全策略演进规划

当前 Half-Pi 仅依赖字符串正则黑/灰名单 + 高频人工审批，用户在 `normal` 模式审批疲劳与 `yolo` 模式零隔离之间陷入两难。将 OS 级沙箱正式纳入 Hand 执行面规划：

### 5.1 三档沙箱模式（Hand 配置上限 × 会话/Role 交集）

| 沙箱模式 | 文件系统边界 | 网络边界 | 适用场景 |
| :--- | :--- | :--- | :--- |
| `read-only` | 仅允许读取工作区与系统只读库，禁止一切写入 | 默认禁网 | 纯探索、规划、只读诊断 Worker |
| `workspace-write`（推荐默认） | 仅允许读写已登记工作区与临时目录；屏蔽 `~/.ssh`、`.env`、`~/.aws` 等敏感路径 | 默认禁网（可选经本地白名单代理） | 日常开发、构建、测试与交互式 PTY |
| `danger-full-access` | 无 OS 沙箱限制，仅靠审批与策略守门 | 不限制 | 明确授权的宿主运维或容器内已隔离 Hand |

### 5.2 跨平台内核实现选型（规避业界已知坑）

- **Linux**：采用 **`bubblewrap`（`bwrap`）+ `seccomp`** 命名空间与系统调用隔离（参考 Codex CLI 实践，**不单独依赖 Landlock**，避免其无法有效隔离 Unix Domain Socket 的局限）；容器化 Hand 亦可直接以容器边界配合降权运行。
- **macOS**：采用原生 **`sandbox-exec`（Seatbelt）** 配置文件。
- **Windows**：采用**受限工作区令牌 + Job Object + 防火墙/网络策略**（参考 Codex CLI 对 Windows AppContainer 过于僵硬、会破坏 Git/编译器工具链的实测教训，不强上 AppContainer）。

### 5.3 策略引擎升级与单次提权闭环

1. **Shell Token 前缀匹配防绕过**：
   - 将 `modules/half-pi-core/security/` 从纯正则逐步升级为按 Shell Token 词法解析的前缀规则（`Deny > Ask > Allow`）。
   - 一旦检测到命令替换（`$(...)`、反引号）、进程替换（`<(...)`）、花括号展开或复合链（`&&`/`||`/`;`/`|`），**自动禁用前缀放行并降级为人工确认**，杜绝 `allow("git status")` 被 `git status && rm -rf ...` 绕过。
2. **沙箱内降噪 + `justification` 单次提权**：
   - 在 `workspace-write` 沙箱启用时，工作区内的常规构建/测试/编辑可显著降低无意义确认弹窗。
   - 当命令因沙箱限制失败（如需要联网拉依赖或写入工作区外目录）时，模型可携带 `sandbox_escalate: true` 与 `justification`（说明提权理由）重新发起调用，由 Mind 向 Face 推送一次清晰的提权审批卡，单次放行且严格审计。
   - 提权命令关闭 stdin、拒绝 `tty`，前台调用等待命令退出。提权命令不会返回可供 `write_stdin` 使用的会话。Hand 不向子进程传递连接令牌和应用层密钥。
   - 工作区内的敏感目录仍会被遮蔽。沙箱拒绝以受保护目录或其子目录作为工作区。macOS 沙箱也对 `extra_ro_paths` 中的规范化路径禁止写入。
   - 在 `read-only` 模式下，Hand 在接纳时拒绝会直接修改文件系统的内置工具，包括 `write_file`、`edit_file` 和 `fetch_artifact`。

---

## 6. 统一工具元注解（`ToolAnnotations`）

在 `modules/half-pi-core/executor` 中为 `Tool` 增加轻量元数据，统一服务于安全策略分组（`group:fs` / `group:runtime`）、Role 权限交集与 Face UI 展示：

```go
type ToolAnnotations struct {
    Group          string // "fs" | "runtime" | "hand" | "skill" | "delegation" | "plan"
    WorkspaceBound bool   // true 表示支持可选 hand_id 路由并受默认 Hand 上下文约束
    ReadOnly       bool   // 无外部状态变更
    Destructive    bool   // 可能删除、覆盖或产生不可逆副作用
    Idempotent     bool   // 同参重复调用结果等价
}
```

---

## 7. 分阶段实施路线与验收标准

| 阶段 | 状态 | 核心交付 | 验收门槛 |
| :--- | :--- | :--- | :--- |
| **Phase 1 · 提示词去硬编码与缓存止血** | ✅ 已完成 | 移除 `chat.go` 硬编码 `loadSoul`；落地 `PromptAssembler` + 接入 `soul.md`；把 `mode`、`@path`、激活 `/skill`、报告 JSON 移出 `request.System` 至尾部 user-role 增量块；支持 Compaction 热前缀复用 | 单测验证多轮对话（含切模式、附路径、新增报告）期间 `request.System` 字节 100% 稳定；报告内容不再出现在 `system` 角色中 |
| **Phase 2 · 核心工具瘦身与强制先读后写** | ✅ 已完成 | 精简至核心对内原语；`ToolAnnotations` 元注解；`grep` 合并正则并默认 `files_with_matches` + `.gitignore`；`read_file` 200 行默认 + 单行 2K 截断 + 二进制检测 + 指纹返回；`edit_file` 批量 `edits[]` + 原子写保权限；Mind+Hand 双层强制先读后写与 SHA-256 新鲜度守卫；`exec_command` 增 `cwd`/`shell` 跨平台统一 | `half-pi-core` / `gateway-core` / `half-pi-mind` / `half-pi-hand` / `half-pi-face` `-race` 全绿；覆盖未读拒绝、新建放行、外部篡改 SHA-256 冲突、Compaction 后要求重读 |
| **Phase 3 · `hand_id` 统一路由 + `<runtime_context>` / `AGENTS.md`** | ✅ 已完成 | 工作环境工具统一接入可选 `hand_id` 与审批前目标冻结（canonical `args_digest` + 显式 `target_hand_id` 绑定）；纯服务模式禁静默回退宿主机；尾部增量 `<runtime_context>`（切 Hand / 断线感知）与预算受控的工作区 `AGENTS.md` 加载；收敛 `hand` 控制面工具、`use_hand` 降级兜底 | 真实进程 E2E：零 `use_hand` 套壳完成跨 Hand 读写与命令执行，审批卡准确绑定冻结 Hand，切换默认 Hand 仅在下一轮尾部增量注入一次 |
| **Phase 4 · Codex 风格 Unified Exec 交互终端** | ✅ 已完成 | Hand/Core 侧 `SessionManager`（有界 32 会话 LRU + 纯 Go Linux PTY 与跨平台 build tag）；`exec_command(tty, yield_time_ms, durable)` + `write_stdin` 闭环；与 `durable: true` 持久后台任务共用取消与审计链路；无沙箱过渡期 `tty` 强制审批 + `write_stdin` 黑名单拦截 | 集成与真实进程 E2E 覆盖：短命令直出、长命令超 `yield_time_ms` 返回 `session_id`、交互式 PTY `write_stdin` 与 `Ctrl-C`、空闲超时与 LRU 自动回收进程树无残留；Windows/macOS 交叉编译通过 |
| **Phase 5a · Shell Token 前缀策略升级** | ✅ 已完成 | `modules/half-pi-core/security/` 升级为纯 Go Shell Token 词法解析与 `Deny > Ask > Allow` 前缀匹配；命令替换（`$(...)`/反引号）、进程替换（`<(...)`）、花括号展开、复合链（`&&`/`||`/`;`/`|`）、重定向与未闭合引号自动禁用前缀放行并降级人工确认 | 越权绕过用例全部拦截，单引号字面量不误报，全 5 模块 `-race` 通过 |
| **Phase 5b · Hand OS 级沙箱与提权闭环** | ✅ 已完成 | Hand 侧落地 Linux `bwrap` / macOS Seatbelt / Windows 限权边界三档沙箱（默认 `mode=auto`、`allow_network=true`，显式模式 fail closed）；接入 `sandbox_escalate` + `justification` 强制人工单次提权审批与 WebUI 沙箱徽章/提权理由高亮 | 5 模块 `-race` 全绿、Linux 原生 `bwrap` 隔离单测通过、`darwin/arm64` & `windows/amd64` 交叉编译通过 |
