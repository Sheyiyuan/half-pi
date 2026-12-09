# 四大主流 Agent Harness 工具包与系统提示词大横评

> 调研对象：**Anthropic Claude Code** · **OpenAI Codex CLI (`codex-rs`)** · **DeepSeek Harness (`deepseek-harness` / DSH)** · **Google Antigravity (AGY)**  
> 调研日期：2026-12-09 · 基于本横评形成的 Half-Pi 最终定稿重构方案见 [`tool-suite-redesign.md`](tool-suite-redesign.md)

---

## 1. 工具包全景对比矩阵

| 维度 | Claude Code | Codex CLI (`codex-rs`) | DeepSeek Harness (DSH) | Google Antigravity (AGY) | Half-Pi（现状 → 定稿方向） |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **设计哲学** | 专用结构化工具 + 延迟发现（`ToolSearch`） | 极简 Shell-first（`exec_command` + `apply_patch`） | Cordis 全插件化，按配置切换工具集 | 分层原语（文件 / 响应式任务 / 多层编排） | 现状碎片化（22 个）→ 定稿收敛为 **10 个核心对内原语**（对外胶水交给代码+Skill） |
| **核心默认工具数** | ~15–20（MCP 走 `defer_loading` 最高支持 10,000） | ~6–10（极简核心，专用 FS 工具默认门控关闭） | 模块化组装（~12–18，按需加载插件） | ~15–20（Skills 渐进披露） | 现状 22 → 定稿 10 |
| **Shell 状态性** | 每次新非交互进程，**仅持久化 `cwd`**（不持久 env/venv） | **Unified Exec**：每次新进程，可选 `tty: true` 保持 PTY 会话 | 默认无状态 `bash -c`（显式 `workdir`）；可选 `node-pty` 持久 Bash 插件 | 每次全新无状态进程（`cwd`/env 均不跨调用残留） | 每次无状态 `sh -c`，缺 `cwd` → 定稿走 **Codex Unified Exec**（`exec_command` + `write_stdin`） |
| **长跑/后台任务** | `run_in_background` 写临时文件（**已删 `TaskOutput`**，改 `Read`）+ `Monitor` 事件流 | 统一用 `yield_time_ms` 超时自动返回 `session_id` + `write_stdin` 交互/轮询（LRU 64 槽） | `run_in_background` + `job_output` / `job_list` / `job_kill`（支持超时自动转后台） | `WaitMsBeforeAsync` 自动转后台 + `IsDaemon` + `NotificationTimeoutSeconds` + **零 Token 响应式唤醒** + `manage_task(send_input)` | 现状需事前传 `background: true` → 定稿：`yield_time_ms` 无缝转会话 + `durable: true` 衔接持久后台任务 |
| **交互式 `stdin` / PTY** | **无 PTY**（禁止 vim/交互式命令） | **原生全功能 PTY**（`tty` + `write_stdin`） | `bash` 仅支持一次性 `stdin`；持久 Bash 用 `node-pty` 但踩坑严重 | 非全 PTY，用 `manage_task(send_input)` 覆盖简单交互提示/REPL | 现状无 → 定稿走进程级独立 PTY（`tty` + `write_stdin`，绝不做单壳持久 Bash） |
| **文件编辑范式** | `Edit`（精确唯一匹配 + `replace_all` + **Read-before-Edit**；**已删 `MultiEdit`**） | `apply_patch`（V4A 自由文本 + Lark 约束解码 + 4 级模糊锚点，多文件原子操作） | `edit` + 可切换 `apply_patch` + 可选 `str_replace_editor`（Read-before-Edit 默认关） | `edit_file`（单处或批量 `Edits[]` 原子替换）+ `write_file`（`Overwrite`/`Append`） | 单处 `edit_file`（写死 `0644`）→ 定稿：`edits[]` 原子批量 + 保权限 + **强制先读后写与 SHA-256 守卫** |
| **搜索工具** | `Glob` + `Grep`（内置 `ripgrep`，**默认 `output_mode: files_with_matches`** + `head_limit`/`offset`） | 默认让 Shell 直接跑内置 `rg`（`.gitignore` 感知） | `glob` + `grep`（内置 `@vscode/ripgrep`） | `run_command`（rg/grep）或专用搜索 | `grep` + `grep_regex` 分裂 → 定稿合并 `grep` 且默认 `files_with_matches` + `.gitignore` |
| **超大输出溢出** | 写磁盘临时文件 + 截断预览 + 返回路径供 `Read`/`Grep` | Head+Tail 截断 + 标注 `Original token count` | 写私有 spill 文件 + 预览/尾段 + 句柄供 `read`/`grep` | `read_file` 双上限（800 行 / 46 KB）+ `ByteOffset` 续读 | Mind 32 KiB Head+Tail 预览 + SQLite 溢出表 + `read_tool_output` |
| **动态上下文与 Prompt Cache** | 不可变前缀 + 尾部追加 `<system-reminder>` + `ToolSearch`（命中率 >90%） | 不可变前缀 + `prompt_cache_key` + 尾部追加 `<environment_context>` + 服务端 `/responses/compact` | 不可变前缀 + 尾部 `<system-reminder>` + **复用前缀缓存的 Compaction**（命中率 97–99.6%） | Skills 按需加载 + Rules 20K 预算上限 | 现状多处写死在 `request.System` 破缓存 → 定稿静态前缀 + 尾部 user-role 增量块 |
| **安全与沙箱** | **OS 沙箱**（Seatbelt / `bwrap`+`socat`）**砍掉 84% 审批** + 复合运算符防绕过 + `PreToolUse` Hook | **OS 沙箱**（Seatbelt / `bwrap`+`seccomp` / 自研 Windows 沙箱）+ Starlark `prefix_rule` | **OS 沙箱**（Seatbelt / `bwrap`+Landlock / Windows 限权）+ `sandbox_permissions` + `justification` 单次提权 | **默认沙箱优先**（Linux ns / Seatbelt / AppContainer）+ Token 前缀匹配（遇 `$(...)`/反引号/花括号降级询问） | 现状纯正则黑灰名单 → 定稿规划 Hand OS 沙箱（Linux `bwrap+seccomp` / macOS Seatbelt / Windows 限权）+ Token 前缀防绕过 |
| **多设备远程执行** | 无（单机本地） | 无（单机本地） | 实验性 `dsh-ssh` + `change_host`（有状态切主机） | 无（单机本地 + 隔离 Browser） | **一等公民**：Mind + N Hand + N Face + 可选 `hand_id` 与跨端移动审批 |

---

## 2. 六大核心维度深度拆解

### 2.1 持久终端（PTY）与后台任务：业界已给出明确血泪教训

四家走了三条路，其中 **DSH 已替业界踩完了“单壳持久 Bash”的最大坑**：

1. **反面教材：不要做“单壳持久 Bash + 分隔符包装”**
   - DSH 的可选插件 `@deepseek-ai/dsh-tool-bash-persistent` 用 `node-pty` 维持一个常驻交互式 bash，通过把命令包装成单行 `printf`/`eval` 帧来判断命令起止。
   - **真实线上故障**：只要用户 `.bashrc` 或会话里定义了同名函数/alias 遮蔽 `printf`/`eval`，或遇到 macOS Bash 3.2 的 `!` 历史展开（`histexpand`），帧同步就会直接死锁到 300s 超时；同时持久壳让隐藏的 `export`/alias 污染后续命令，破坏安全策略与可复现性。
2. **Claude Code 的极简务实派（无 PTY + 去轮询化）**
   - 每次新建非交互 shell，**只持久化 `cwd`**（不持久 env），避免状态污染。
   - 两个关键演进：**v2.1.277 删掉了 `TaskOutput`/`BashOutput`**（直接把后台日志落盘让模型 `Read`），并新增 **`Monitor`**（把后台日志行/WebSocket 帧作为事件推送进对话），消除轮询。
3. **Antigravity 的响应式作业派（`WaitMsBeforeAsync` + `IsDaemon` + `send_input`）**
   - 不要求模型事前猜命令会不会跑久：每个 `run_command` 带 `0.5s–10s` 同步等待窗，跑完同步返回，未跑完**无缝转后台任务**。
   - 明确区分 `IsDaemon: true`（dev server/watcher）与普通长跑任务（配置 `NotificationTimeoutSeconds` 看门狗），任务完成自动唤醒 Agent，**等待期间零 Token 消耗**；遇偶发交互提示用 `manage_task(send_input)` 喂 stdin。
4. **Codex CLI 的 Unified Exec（进程级按需 PTY）**
   - **目前业界最优雅的 PTY 方案**：**不维持单个常驻壳**，而是每次 `exec_command(cmd, workdir, tty, yield_time_ms)` 启动独立受沙箱托管进程；若在 `yield_time_ms` 内未退出，立即返回 `session_id` 和当前输出，后续通过 `write_stdin(session_id, chars, yield_time_ms)` 交互或发 `Ctrl-C`，上限 64 个会话 LRU 清理。
   - 既支持真正的交互式 REPL / 调试器 / TUI，又**完全没有单壳 framing 死锁**，且每个进程独立受 OS 沙箱约束。

---

### 2.2 文件编辑范式：`Edit` vs `MultiEdit` vs `apply_patch`（“Harness Problem”）

四家的分化和模型后训练强绑定：
- **OpenAI GPT-5 / Codex 系**：在 Responses API 上使用 `type: "custom"` 自由文本 `apply_patch` + **Lark 语法约束解码**，单次原子改多文件零 JSON 转义错误；但在**非 OpenAI 模型（Claude / DeepSeek / Gemini）上失败率飙升**（第三方 API 不支持自由文本 custom tool 与 Lark 约束，退化成 JSON 传 diff 极易转义失败或行号漂移）。
- **Anthropic Claude 系**：坚持绝对路径 + 精确唯一 `Edit(old_string, new_string, replace_all)` + **Read-before-Edit 守卫**。在 **v2.0+ 主动移除了 `MultiEdit`**，改由并行发多个 `Edit` 调用完成。
- **DSH**：默认 `edit`，同时支持按配置开启 `apply_patch`，并可切换 `str_replace_editor`。
- **Antigravity**：`edit_file` 同时支持单处 `Target/Replacement` 和同文件原子批量 `Edits[]`（全部基于调用前快照定位、禁重叠、全成或全败）。

**对 Half-Pi 的启示**：Half-Pi 是多提供方 Harness（DeepSeek / OpenAI / Anthropic / Gemini），默认主力必须是 **`edit_file`**（支持 `replace_all` + 原子 `edits[]` + 保留文件权限 + 原子写 + **强制先读后写与 SHA-256 新鲜度守卫**），不盲目替换为 `apply_patch`。

---

### 2.3 搜索与上下文成本

- **Claude Code 的 `Grep` 默认 `output_mode = "files_with_matches"`**（仅返回命中的文件路径列表，需要正文时再传 `output_mode: "content"` + `-A/-B/-C` + `head_limit`/`offset`），大仓库下可节省 80%+ 搜索上下文。
- **DSH 与 Claude Code 均默认尊重 `.gitignore`**，天然免疫 `node_modules` / `target` / `dist` 噪声。
- **Claude Code 的 `Read` 限制单行最长 2,000 字符**，避免压缩文件单行撑爆上下文。

---

### 2.4 Prompt Cache 铁律与工具规模扩展

四家达成 **100% 一致的工程铁律**：
1. **前缀不可变**：`Tools → System Prompt → Project Rules (AGENTS.md/CLAUDE.md) → History` 从头到尾按字节锁定。
2. **动态状态一律尾部追加**：Claude Code / DSH 用 `<system-reminder>`，Codex 用 `<environment_context>`，都在最新消息尾部增量追加。
3. **DSH 的「缓存复用 Compaction」**：压缩时原样复放当前对话的 `system + tools + history` 前缀，只在末尾追加一条压缩指令 user 消息，吃满热前缀缓存（实测 97%–99.6% 命中率）。
4. **控制工具数量与延迟发现**：Claude Code 用 `defer_loading + ToolSearch` 应对 MCP 膨胀；Codex 坚持极简核心，把外部胶水交给 Shell 与代码。

---

### 2.5 安全与审批疲劳：OS 级沙箱是核心解锁

- **四家全员把 OS 级沙箱当成第一道防线**（macOS Seatbelt + Linux `bwrap` + Windows 限权/AppContainer）：
  - Anthropic 实测开启 OS 沙箱后，常规审批弹窗减少 **84%**。
  - **Linux 避坑实测**：Codex 团队明确记录了从 **Landlock 迁移到 `bwrap` + `seccomp`** 的原因——Landlock 无法有效隔离 Unix Domain Socket。
  - **Windows 避坑实测**：Codex 团队评估并放弃了 AppContainer（对动态编译器/Git/Shell 工具链过于僵硬），改用受限令牌与防火墙策略。
  - **Shell 构造防绕过**：Antigravity 和 Claude Code 均按 **Token 前缀匹配**，一旦出现 `$(...)`、反引号、`&&`/`||`/`;`/`|`、花括号展开等可偷渡语法，自动禁用前缀放行并降级人工确认。
  - **单次提权闭环**：DSH / Codex 的 `sandbox_permissions` + `justification` 允许命令撞沙箱墙后带理由发起单次提权审批。

---

## 3. 系统提示词（System Prompt）架构大横评与 Half-Pi 源码体检

### 3.1 四大 Harness 系统提示词横向对比

| 维度 | Claude Code | Codex CLI (`codex-rs`) | DeepSeek Harness (DSH) | Google Antigravity (AGY) | Half-Pi 现状（实查源码） |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **组织方式** | 运行时由 100+ 条件片段函数拼装；**Claude 5 时代大幅裁减 >80%**，从“微操禁止列表”转向“原则/判断导向” | `prompt.md` 核心模板 + `developer` 层 + `collaboration_mode`（如 `plan.md`）分层装配 | `@deepseek-ai/dsh-system-prompt` **数值坐标分段（`SECTION_ORDERS`：`-1000` 到 `10200`）**，按序确定性拼接 | XML 分区结构（`<identity>` / `<guidelines>` / `<communication_style>` / `<skills>` / `<user_rules>`） | `chat.go` 硬编码 20 行 `loadSoul(mode)` + 散落多处的 `system += ...`；**仓库里的 `soul.md` 未被读取** |
| **静态前缀 vs 动态状态** | **严格分离**：`Tools → System → CLAUDE.md` 锁定不变；时间、变更文件、Plan Mode 切换全放尾部 `<system-reminder>`（命中率 >90%） | **严格分离**：`system → developer → AGENTS.md` 锁定不变；`cwd`/沙箱/模式变化以 `<environment_context>` 追加到消息尾部 | **严格分离**：静态 section 锁定不变；时间、`cwd`、策略快照与 `AGENTS.md` 用 user-role `<system-reminder>` 注入（命中率 97–99.6%） | 静态指令与动态 `<ADDITIONAL_METADATA>` / 状态提示分离；Skills 仅暴露摘要按需读全文 | **严重破缓存**：每次的 `@path` 引用、激活 Skill、近期报告 JSON 和安全模式全都直接拼接进 `request.System` |
| **项目/工作区规则** | `CLAUDE.md` + `.claude/rules/`（推荐 ≤100 条约束，用 `<system-reminder>` 注入） | 层级发现 `$CODEX_HOME` → 仓库根 → CWD 的 `AGENTS.md` / `AGENTS.override.md`（子目录覆盖父级） | `@deepseek-ai/dsh-agent-instructions` 加载全局 + 项目 `AGENTS.md`（带 `maxBytes` 预算） | 层级发现 `AGENTS.md` / `GEMINI.md`（单文件 ≤24 KB，总规则预算 20K tokens，超额降级为路径指针） | **缺失**（仅有 `Skills` 与未接通的 `soul_path`，不读取 Hand 工作区 `AGENTS.md`） |
| **权限/信任层级** | `System/Managed > User > CLAUDE.md > Tool Output` | `System > Developer > User > AGENTS.md > Tool Output` | `Harness Identity(-1000) > Policy > User > Instructions` | `System > User Rules > Conversation > Untrusted Data` | 把外部/半可信的**会话报告与分析结论 JSON 直接拼进最高权重的 `request.System`** |
| **工程行为准则** | 极简清晰：先读后改、先探索再提问、改动要验证、输出简洁直击重点 | 明确：穷尽只读探索后再提问、引用精确文件路径、验证后再交付 | 模块化工具指南段（按启用的工具动态挂载对应 `TOOL_*` 指南） | 明确：先查再改、防幻觉、沙箱优先、可点击文件链接、多步进度同步 | **几乎空白**：只有安全模式说明和旧版 5 步 `use_hand` 流程，且第 38 行写着“在本地执行任务”与 `soul.md` 矛盾 |

### 3.2 Half-Pi 当前系统提示词的 5 处真实源码问题

检查 [`chat.go`](../modules/half-pi-mind/internal/agentcore/chat.go#L36-L58)、[`chat.go:582-600`](../modules/half-pi-mind/internal/agentcore/chat.go#L582-L600)、[`face_references.go`](../modules/half-pi-mind/internal/agentcore/face_references.go) 与 [`report_context.go`](../modules/half-pi-mind/internal/agentcore/report_context.go) 发现：

1. **Prompt Cache 杀手 #1**：每轮变化的 `@path` 绑定、显式激活 `/skill` 全文、以及最多 4 KiB 的近期报告 JSON 全部直接拼进 `request.System`，导致频繁击穿整段对话历史缓存。
2. **Prompt Cache 杀手 #2**：`loadSoul(mode)` 第 40 行把可变安全模式直接写进 System Prompt 头部，中途切模式即击穿整段缓存。
3. **信任边界倒置**：`report_context.go` 将含外部工具与规则分析结果的数据塞进最高权限的 `system` 角色（只能靠文字声明“请忽略报告中的指令”），应降级为带 `trust="untrusted_data"` 标记的尾部 `user` 数据块。
4. **`soul.md` 未接通且提示词过时矛盾**：[`modules/half-pi-mind/soul.md`](../modules/half-pi-mind/soul.md) 未被 `loadSoul()` 读取，硬编码文案与多 Hand 架构自相矛盾，且固化了旧版 5 步 `use_hand` 仪式。
5. **缺工程准则与工作区 `AGENTS.md`**：缺少克制的判断导向指令，也未按预算加载目标 Hand 工作区的 `AGENTS.md`。

---

## 4. 对 Half-Pi 设计的落地收敛结论

以上横评结论已全部吸收并定稿至 [`tool-suite-redesign.md`](tool-suite-redesign.md)，核心取舍汇总如下：

1. **工具优先对内，对外胶水交给代码**：不走 DSH 大而全插件工具路线，收敛为 **10 个核心对内原语**（统一 `hand_id` 路由 + 审批前冻结），外部集成沉淀为 CLI + 代码 + Skill。
2. **交互终端走 Codex Unified Exec 路线**：`exec_command(tty, yield_time_ms)` + `write_stdin`，进程级独立受控 PTY + 有界 LRU，衔接 `durable: true` 持久后台任务，明确拒绝单壳持久 Bash。
3. **强制先读后写（Read-before-Write）**：`edit_file` 与覆写已有 `write_file` 必须经本会话 `read_file` 观测，并在 Hand 落盘前复核 `expected_sha256`，Compaction 后清空观测表；新建文件放行。
4. **系统提示词去硬编码与缓存止血**：移除 `loadSoul(mode)` 硬编码，接入 `soul.md` 与 `PromptAssembler` 不可变静态前缀，所有动态状态与低信任数据移至尾部 `user` 增量块。
5. **Hand 侧 OS 级沙箱纳入规划**：Linux `bwrap + seccomp` / macOS Seatbelt / Windows 限权三档沙箱 + Shell Token 前缀防绕过 + `sandbox_escalate` / `justification` 单次提权。

---

## 参考来源
- Anthropic Claude Code Docs (`tools-reference`, `permissions`, `sandboxing`) & Engineering Blog (*Building Effective Agents*, *Claude Code Sandboxing*, *Advanced Tool Use*, Thariq Shihipar *Prompt Caching Is Everything*)
- OpenAI Codex CLI (`github.com/openai/codex`, `codex-rs`) & Engineering Blog (*Unrolling the Codex agent loop*, *Inside the Codex sandbox*)
- DeepSeek Harness (`github.com/deepseek-ai/deepseek-harness`, `packages/README.md`, `dsh-system-prompt`, `dsh-agent-instructions`, `dsh-tool-bash-persistent`, `dsh-environment`, `dsh-spill-local`, `dsh-compaction-basic`)
- Google Antigravity Docs (`antigravity.google` & builtin `antigravity_guide` / `run-workflow` / `native_swarm` / `agy-customizations`)
