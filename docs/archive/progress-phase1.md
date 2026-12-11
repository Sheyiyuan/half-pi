# Half-Pi 开发进度明细

> 本文档记录 Half-Pi 各模块已落地的详细能力清单；精简状态摘要、待办与下一步见 [`../AGENTS.md`](../AGENTS.md)，全部文档索引见 [`README.md`](README.md)。

## Phase 1 — Mind 核心 + Gateway 通信（完成度 ~98%）

### ✅ 已完成

#### 工具系统（10 个核心对内原语 + 条件扩展）
| 工具 | 位置 | 功能 |
|------|------|------|
| `exec_command` | half-pi-core/tools | 跨平台统一命令与 Unified Exec 进程入口（`cwd`/`shell`/`tty` PTY/`yield_time_ms`/`durable`） |
| `write_stdin` | half-pi-core/tools | 向运行中的进程/PTY 会话写入输入、发送 `Ctrl-C` 或拉取增量输出 |
| `read_file` | half-pi-core/tools | 分段读取文件（默认 200 行、单行 2K 截断、二进制检测），返回 SHA-256 指纹供先读后写守卫登记 |
| `edit_file` | half-pi-core/tools | 精确替换或批量 `edits[]`、原子写保权限、生成 unified diff；强制先读后写 + SHA-256 校验 |
| `write_file` | half-pi-core/tools | 创建/覆盖/追加文件；覆盖或追加已有文件强制先读后写 + SHA-256 校验 |
| `grep` | half-pi-core/tools | 合并原 `grep` 与 `grep_regex`，默认 `files_with_matches`、遵循 `.gitignore` |
| `list_files` | half-pi-core/tools | 递归遍历、glob 过滤与路径补全统一入口（结构化 `file_list`） |
| `hand` | mind/internal/executor/local | 单一设备与后台任务控制面（`list`/`info`/`select`/`task_list`/`task_log`/`task_cancel`/`tool_schema`） |
| `read_tool_output` | mind/internal/executor/local | 分页取证被预算截断的工具溢出输出 |
| `view_skill` | mind/internal/executor/local | 按名称加载受 `SessionGroup` 隔离的 Skill 全文（已吸收 `list_skills`） |
| `delegate_task` | mind/internal/executor/local | 可选（委派启用时挂载）：发起隔离上下文委派 |
| `use_hand` / `web_*` | mind/internal/executor/local | 隐藏兜底（自定义 Hand 扩展工具）与按配置可选挂载的公网检索/抓取 |

- 工作环境工具（`exec_command`/`write_stdin`/`read_file`/`edit_file`/`write_file`/`grep`/`list_files`）统一支持可选 `hand_id` 路由并在审批前冻结 `target_hand_id`
- `ToolAnnotations` 元注解统一标记 `Group`、`WorkspaceBound`、`ReadOnly`、`Destructive`、`Idempotent`
- Mind 与 Hand 双层强制先读后写 + 写入前 SHA-256 新鲜度校验；Compact 折叠历史后自动清空 `observedFiles`

#### 安全策略 (`half-pi-core/security/`)
- 四模式：strict / normal / review / yolo；`trust`、`ai_review` 仅为读取兼容别名，持久化统一写 `review`
- 纯 Go Shell Token 词法解析与 `Deny > Ask > Allow` 前缀匹配；命令替换（`$(...)`/反引号）、进程替换（`<(...)`）、花括号展开、复合链（`&&`/`||`/`;`/`|`）、重定向与未闭合引号自动禁用前缀放行并降级人工确认
- 硬编码黑名单（rm -rf /、mkfs、fork 炸弹等）与 Normal 模式灰名单
- Review 模式使用独立无工具 AI 请求（支持工作区动态配置 `review_model_id`），只能返回 allow / require_user；`DefaultConfirm` 工作区编辑在 `review` 模式下同样经 AI Reviewer 裁决、`yolo` 下放行；Reviewer 故障升级用户审批，必需审计故障 fail closed
- strict/hard deny 与 Hand 本地拒绝不能被 Reviewer 或用户审批覆盖

#### 提示词与上下文工程 (`internal/agentcore/` / `internal/compact/`)
- `PromptAssembler` 按固定段序确定性组装静态前缀并接入 `soul.md`，保证整个会话期间 `request.System` 100% 字节不可变
- 动态与低信任数据（`<runtime_context>`、工作区 `AGENTS.md`、本轮 `@path`/`/skill`、`<session_reports trust="untrusted_data">`）移至消息流尾部增量 XML 块并随历史投影冻结，保障高 Prompt Cache 命中率
- `internal/compact` 支持 `/compact` 与自动压缩，并复用热前缀避免压缩冷启动重算

#### 审批流程 (`agentcore`)
- 进程级 conversation Approval Broker，Face 与 REPL 共用同一首裁决和审计路径
- REPL 输入适配支持 y/n/Y/N，并可在远程 Face 先裁决时取消等待
- 自动放行/拒绝列表（autoAllow / autoDeny）
- LLM 通过 `confirm: true` 参数主动请求确认（覆盖 review/yolo 的自动放行）

#### 统一 Lifecycle 与审计 (`half-pi-core/lifecycle` / Mind lifecycle)
- Message、Model、Assistant、Tool、Security Review、Approval 和 Chat 终态共享 Meta/Phase/Outcome 契约
- Guard / Transformer / Observer / Auditor 四类通道具有独立能力、排序、scope、timeout 和失败语义
- `ChatTransport` 只承担 Face 流传输与背压，不是 Hook；完整输出 Guard/Transformer 自动启用 buffered delivery
- Mind 和 Hand 各自使用 ToolRuntime/Authorizer；`use_hand` 通过一次性 `PreparedExternal` 绑定 run/Hand/tool/args/background digest
- `security_decisions` 与 `lifecycle_outbox` 同事务提交；dispatcher/retry/dead-letter 已实现，正式 consumer 留给插件 runtime
- Skill frontmatter `groups` allowlist、`IndexForGroup` 和 `GetForGroup` 保证 SessionGroup 隔离

#### 事件总线 (`half-pi-core/events/`)
- `Event` 结构体（ID / Session / Source / Level / Type / Data）
- `EventBus`：`Publish()`（异步）/ `PublishSync()`（同步）
- `Writer` 接口 + `ConsoleWriter`（终端） + `FileWriter`（JSON Lines）
- `WaitGroup` 确保 `Close()` 等待所有写入完成

#### 环境初始化 (`internal/setup/`)
- `~/.half-pi/` 目录结构创建（编译时 OS 区分）
- 默认 `config.toml` 生成（0600 权限，不覆盖已有）
- 自动创建 skills/、data/、logs/ 子目录

#### 配置加载 (`internal/config/`)
- TOML 解析（`github.com/BurntSushi/toml`）
- Provider / Model 分离定义
  - `[[llm.providers]]`：name、adapter、base_url、api_key
  - `[[llm.models]]`：id、name、provider、capabilities、参数、价格
- 环境变量密钥覆盖：`LLM_{NAME}_API_KEY`
- `ResolveModel()` / `ResolveProvider()` 解析
- `Sanitized()` 脱敏导出
- `server.enabled` 控制 Face HTTPS 和 Hand gRPC 是否启动

#### LLM 适配器 (`internal/llm/`)
- OpenAI 兼容适配器完整实现（DeepSeek、Groq、OpenRouter 等）
- Gemini 适配器完整实现
- Anthropic Claude 适配器完整实现
- `llm.New(adapter, ...)` 工厂函数，根据配置中 `provider.adapter` 自动选择

#### 技能系统 (`internal/skill/`)
- `skill.Store`：加载、缓存、查询 `.skill.md` 文件
- 手写 frontmatter 解析（name/description/tags/version/author/groups/always）
- 递归扫描技能目录，跳过隐藏目录和缓存目录；重名按路径排序首个生效并记 warning
- `Index()` 生成技能目录，注入 system prompt；`always: true` 技能排在最前并标注 `[始终激活]`
- `SummariesForGroup()` 返回不含正文的结构化摘要
- `view_skill` 按名称加载全文（已吸收 `list_skills`），通过 `LocalExecutor.PrepareToolContext` 注入的 context 获取 Store，无全局变量
- 启动时从 `~/.half-pi/skills/` 自动加载；加载告警（parse 失败、重名遮蔽）经 EventBus 发布到日志/终端
- REPL `/skill list|reload|warnings`；`Reload()` 对所有 Actor 共享的 Store 生效，revision/digest 变化使进行中的模型请求 fail closed

#### SQLite 持久化 (`internal/store/`)
- `session_groups` 表：工作区管理（work_dir、soul_path）
- `sessions` 表：会话管理（关联 group、soul_path 覆盖）
- `messages` 表：消息持久化（role、tool_id、tool_calls、seq）
- `approval_audits` 表：审批绑定、Face/REPL identity、decision、时间与参数摘要，不保存原始参数
- `hand_credentials` / `face_tokens`：分类型 token + application key、scope 与认证管理；旧 `hand_tokens` 不再认证
- 完整 CRUD + 事务批量写入 + 级联删除
- 20 个单元测试 + race 覆盖

#### Gateway-core 通信层 (`modules/gateway-core/`)
- `handgrpc/`：Hand 主动建立 TLS gRPC 双向流，Protobuf 定义控制消息及动态工具数据字段
- `facehttp/`：HTTPS 命令、SSE 事件、OpenAPI 和共用客户端
- `protocol/` 保留业务 DTO 和 Headless JSONL 所用的 Envelope。生产网络直接传输各协议的消息
- `hub/` 复用主体、在线连接、撤权和消息分发逻辑。部署见 [`gateway-transport.md`](gateway-transport.md)

#### Hand 远程执行器 (`modules/half-pi-hand/`)
- TLS gRPC 客户端连接 Mind
- node-local `executor.ToolRuntime` + Hand Authorizer 驱动工具执行（Mind 审批证明 + Hand 侧最终权限过滤）
- RPC 消息收发（RPC → 执行工具 → RPCResult），支持 `timeout_ms`
- Unix `exec_command` 超时取消时杀整个进程组，避免 shell 子进程残留
- 6 个集成测试（正常执行、未知工具、安全拦截、权限拒绝、取消、远程超时）
- TOML 配置文件（`~/.half-pi/hand/config.toml`）
- CLI flag 覆盖 + 环境变量支持，默认连接 `grpcs://127.0.0.1:15708`
- 工作目录切换、工具 allow/deny、输出上限、主动监控事件上报
- 断线自动重连：指数退避（1s → 2s → 4s → … → `hand.retry.max_backoff`，默认 60s）
- Windows `exec_cmd` / `exec_ps` 使用 Job Object 取消完整进程树；多架构交叉编译和原生 Windows 11 race 验收已通过

#### Mind Hub 服务器
- Face HTTPS/OpenAPI + SSE 与 Hand TLS gRPC 各有监听端点
- 两种启动模式：
  - **服务模式（默认）**：网络服务，日志写入 `~/.half-pi/logs/mind.log`，写 PID 文件，等待信号退出
  - **REPL 模式（`--repl`）**：网络服务 + 交互式 REPL，事件输出到终端
- `--version` 打印版本号
- Hand/Face 独立凭据表，token 与 application key 分离
- REPL 命令：`/hand add/list/remove`、`/face add/list/remove`、`/peers`（复用本地管理服务）
- 连接/断开事件通过 EventBus 发布到日志/终端
- `server.enabled` 配置开关

#### Mind → Hand 远程执行闭环
- LLM 可通过 `hand(action="list"|"info")` 感知在线 Hand（`use_hand` 保留为自定义扩展工具隐藏兜底）
- `hand(action="select")` 将默认 Hand 持久化到 `sessions.active_hand`
- RPC 使用一次性 Approval 摘要绑定 run、Hand、工具和参数，Hand 始终保留本地最终守门
- 服务级 `remoteexec.Authority` 统一路由 accepted/rejected/result/cancel，registry 校验 Hand 和连接来源
- `remote_runs` / `remote_run_events` 持久化状态迁移，原始参数不进入审计表
- `rpc_progress` 提供有界 stdout/stderr 增量事件，不改变 run 状态和终态裁决
- `task_id == start_run_id`；start run 与 durable task 使用独立状态机
- Mind `remote_tasks` 保存脱敏快照，Hand SQLite + 受限日志文件保存 durable task；断线继续、重启 lost、不自动重跑
- LLM 工具与 `/hand task start|status|log|cancel` 复用同一 TaskService、审批、Authority 和审计路径

#### Face P1 只读 Gateway
- Conversation Manager 为每个 conversation 恢复独立 Core/RemoteBridge、mode、active Hand 和 history
- Face Gateway 按凭据 label 解析无秘密 identity，并要求其稳定 ID 匹配握手时绑定的 principal；每个 command 都重新执行 scope 和资源归属校验
- 支持 conversation list/create/rename/snapshot、subscribe、Hand list/get、run get、task list/get/log
- 快照合并 SQLite 历史、Registry 活跃 run 和 Mind task best-known 状态；历史 run 查询有 Store fallback
- 每个 Face 连接独立有界队列、单发送循环和单调 `event_seq`；队列满只断开慢 Face
- conversation、Hand、run、task 变化通过显式 domain hook 投影，不解析 EventBus 展示文本

#### Face P2 Chat 生命周期
- Face Chat 按 `(principal_id, request_id)` 持久绑定会话和请求摘要，进程级 registry 负责活跃请求、流和短期 cancel 去重
- 同一 conversation 只允许一个 active Chat，不同 conversation 的独立 Actor 可并发执行
- Face 断线不取消已 accepted Chat；同主体重放活跃请求可登记新连接接收终态，重启后通过回执读取已提交状态
- `face.chat.cancel` 传播到 Core、工具和 `use_hand`，等待远程 run 时复用 `rpc_cancel` 链路
- Chat/tool 生命周期使用结构化事件；工具参数只投影 SHA-256，不进入普通事件流
- `remote_runs.request_id` 持久化 Face request/run 关联，旧库迁移后 legacy run 保持空关联并兼容读取
- `llm.ScriptedProvider` 支持不依赖真实模型的确定性多轮工具 fixture

#### Face P3 异步审批与取消
- conversation Approval 对象绑定 approval/request/run/tool/args digest/expiry，首个合法裁决生效
- `approval.requested` / `approval.resolved`、pending snapshot、过期/重复/scope/归属检查均走结构化协议
- session allow/deny 保留在各 conversation Core，不跨 Actor；Broker 重启恢复将 pending 标记 cancelled
- `face.run.cancel` 只调用 `remoteexec.Authority`；`face.task.cancel` 同时要求 task read/cancel scope 并经 TaskService 对账
- Registry 每次 run 状态迁移投影 `remote_run.changed`；result/cancel 竞争保持唯一终态
- 加密集成测试覆盖 Face 审批 → `use_hand`、Approval actor/digest、参数篡改拒绝及 run/task cancel 落库

#### Face P4 客户端与进程验收
- `half-pi-face` 默认提供人类终端模式，也可切换为 stdout 仅正式协议消息的 Headless JSONL 模式
- 两种客户端共用加密 `client.Connection`，不新增测试旁路或 wire 消息
- 终端 Face 支持 conversation、Chat/cancel、审批、Hand、run 和 task 操作，snapshot 后自动订阅当前 conversation
- 所有 Mind payload 在渲染前严格验证，嵌套 result 按 pending operation 校验，终端文本转义 C0/C1 控制字符
- 真实进程 E2E 使用动态端口、临时 HOME/SQLite/工作目录和 Scripted LLM，构建并运行 `-race` Mind/Hand/Face 二进制
- E2E 覆盖多 Face 持久化恢复、request replay/conflict、run-bound 审批、远程取消、后台 task 对账、终端 REPL 一致性与脱敏审计

#### Face 全屏 TUI
- Bubble Tea 单 reducer 全屏工作台，支持 Wide/Standard/Compact/Short 响应式布局、alternate screen、稳定 chat viewport 和多行 composer
- 默认本地新对话草稿，首次发送自动执行 create → subscribe → snapshot → Chat；delta 原地聚合，终态使用 Glamour Markdown
- conversation picker、独立草稿、消息分页、输入历史搜索、typed command registry、补全、palette 与键鼠路由
- Approvals/Runs/Tasks/Hands 权限感知 Activity；审批默认 deny once，foreground progress 与 durable task log 严格分离
- Connector 持有凭据，连接按 generation 隔离并自动退避重连；Chat 先查回执，用原 request ID 恢复活跃请求，未确认发件保留输入供用户决定
- `mode=tui` 非交互 stdin/stdout 明确失败并提示 `--mode headless`；旧行式 renderer 已删除，Headless JSONL 保持兼容

#### Super-agent A 阶段恢复基础
- Face 快照与消息页统一按权限展示工具摘要，协商 `history_pagination.v1` 后可独立翻阅工具展示记录。快照和页使用 4 MiB JSON 预算
- `chat_receipts.v1` 支持查询活跃、中断、已提交历史、已提交终态、过期及未知状态。最终 assistant 消息和回执的历史检查点同事务提交，终态回执提交后再投递结果
- Hand 在 SQLite 初始化与恢复前独占 `tasks.dir` 的 `tasks.lock`，SQLite 关闭后释放。部署到同一目录时先停止旧版 Hand
- Hand 同一条件写入提交后台任务终态和结构化结果或不可用原因。Mind 回查持久状态确认取消，超时和离线保留待对账语义
- A 阶段设计和分项验收见 [`archive/super-agent-phase-a.md`](archive/super-agent-phase-a.md)。Windows 与 macOS 的任务目录锁原生用例纳入 CI

#### Super-agent B 阶段可靠汇报
- Mind 在同一 SQLite 事务提交已确认的任务终态及唯一报告，或提交审批过期和进程中断的审计终态及报告
- `TaskReconciler` 复用认证后的 Hand 状态查询，默认每 5 秒补查。`server.reconcile_tasks` 控制后台对账，手动查询仍可提交报告
- Face 协商 `reports.v1` 后按会话和主体权限读取报告。TUI 从持久页恢复并使用原任务证据接口。Headless 按报告操作校验结果结构
- B 阶段的合并依赖与测试场景见 [`archive/super-agent-phase-b.md`](archive/super-agent-phase-b.md)

#### Super-agent C 阶段设备执行与上下文
- Mind 按会话目录生成工具定义，冻结版本用于策略、审阅和审计。Chat 正文完整持久化，工具用途使用有界脱敏投影
- `use_hand` 和 Face 路径补全经同一设备执行服务。服务在派发前重新核对原认证连接、已登记工作区和动态工具契约
- 模型工具结果按单条和整批限额投影。溢出文本经脱敏后与消息同事务留存，通过 `read_tool_output` 和 `tool_output.v1` 按当前权限分页取证
- 用户 Chat 接纳时固定报告范围，并把实际模型请求携带的报告 ID 和摘要写入审计。报告来源与验收见 [`archive/super-agent-phase-c.md`](archive/super-agent-phase-c.md)

#### Super-agent D 阶段单设备只读委派
- Mind 持久接纳父 Chat 委派，按 Hand 和全局配额领取。取消意图、终态报告和重启对账走 SQLite 与现有 Hand 权威路径
- 只读 Worker 在独立模型上下文内检查授权任务的状态、结果和有界日志，复核原认证连接、来源工作区、工具契约及当前主体权限
- `delegations.v1` 提供显式 Chat 授权、查询、恢复和持久取消。委派报告只向双协商的授权连接展示。试点配置和分项验收见 [`archive/super-agent-phase-d.md`](archive/super-agent-phase-d.md)
- `delegation_approvals.v1` 在启用详细证据审批时提供单次裁决。待批释放执行槽并暂停执行预算，原冻结动作重新占槽后复核授权与设备，重启通过 B6 报告收束
- `work.v1` 试点持久接纳跨 Hand 只读工作。失败诊断和成功对照各自复用单设备 Worker，已排队尝试跨 Mind 重启复用，工作终态与汇总报告同事务提交
- `work_control.v1` 提供 Work 分页、持久接管及显式交还。TUI 可检查步骤、读取已授权的证据并在重连后恢复工作视图。交还只重领未完成步骤，已完成步骤及历史尝试继续保留
- `work_cancel.v1` 支持原发起主体永久取消。试点停用后仍可取消已有工作。撤权与本地管理取消复用持久收束，已取消终态与报告同事务提交并释放活跃配额

#### Super-agent E 阶段规则报告与只读分析
- Mind 可启用一条任务失败规则，从 Hand 确认的持久任务终态生成规则报告。触发、报告和处理水位同事务提交
- `rule_reports.v1` 与 `rule_analysis.v1` 控制 Face 的新投影。只读分析由当前持久主体显式授权，在固定额度内复用委派调度和证据检查，撤权沿原取消路径收束
- 用户在 Chat 中明确关联规则分析报告 ID 时，Mind 复核报告水位、授权和实际读取的证据，审计模型请求实际携带的报告摘要
- Face 的 `report-follow` 模式通过正式加密协议输出 JSONL，按持久游标恢复。配置和验收见 [`archive/super-agent-phase-e.md`](archive/super-agent-phase-e.md)

#### WebUI Face & Web SDK (`web/`)
- `@half-pi/face-web-sdk`（`web/packages/face-web-sdk`）：框架无关纯 TypeScript SDK，直连 Mind Face HTTPS/SSE，封装 `fetch()` SSE 流解码、串行命令队列、连接代际隔离、断线回执与流恢复、`BroadcastChannel` 多标签页协调与 Role 扩展槽位
- `web-ui`（`web/apps/web-ui`）：基于 React 19 + TypeScript + Vite 的纯静态 SPA；Tailwind v4 + shadcn/ui + `--hp-*` 单一 Token 源（Design System Phases 1–5 已完成，133 tests + WCAG AA 核对通过）
- 支持 Codex 风格模型与安全设置中心（含官方模型预设、实时 Provider 模型发现与目录更新脚本 `scripts/`、动态 `review_model_id`、API Key 单向写入）、多 Hand 项目工作区、实时 Cache Hit Pill、Busy-Send / Chat Steer、可选浏览器凭据缓存及自动重连
- Mind `server.cors_allowed_origins` 与可选 `server.web_dir` 支持独立静态托管或同源静态挂载

#### 近期 Face 协议与运行时扩展
- `models.v1`：Provider/Model 查询、连通性测试、实时模型发现与目录同步
- `hands_manage.v1`：远程 Hand 凭据管理协议、独立 Hand 管理页与草稿对话 Hand 工作区选择（含 `activeHandId` 绑定与并发撤权二次校验）
- `chat_thinking.v1` / `chat_usage.v1`：思考流折叠投影与上下文用量/缓存命中实时回执
- `projects.v1` / `settings.v1`：多 Hand 项目切换与工作区 `default_mode` / `review_model_id` 管理
- `chat_steer.v1`：全栈活跃 Chat 轮次中途插话（Mid-turn Steer）
- `secrets.v1`：Mind 密钥保险箱 Phase 1–2（AES-256-GCM 存储与 `vault_meta` 主密钥校验、CLI/IPC 二进制管理、Hand `TransientSecret` 句柄盲注入与 1:1 映射、`0600` 临时文件守卫隔离与单主清零、双向流式输出脱敏、`<available_secrets>` 在 `hand info/select` 及未选中 `runtime_context` 暴露、`face.secret.list/upsert/verify/delete` Write-Only 管理、WebUI Settings 保险箱面板与 `ApprovalCard` 高危披露审批高亮）
- `artifacts.v1`：Hand ↔ Mind ↔ Face 双向文件传输、跨 Hand 中转、多模态看图与 UTF-8 文本审查（Phase 1–2）
- **Agent Runtime P0 鲁棒性**：Doom-Loop Guard（基于稳定进度指纹的重复调用熔断，经完整 assistant delivery 管线输出）、Abort Partial Retention（保留已完成工具结果与已投递正文，partial 与 cancelled 回执同事务提交，按能力协商投影 `aborted`）与流式 Idle Watchdog（OpenAI/Anthropic/Gemini 流式空闲超时保护）
- **Hand OS 级沙箱 Phase 5b 与全量安全审计 P0/P1 清零**：Linux `bwrap` / macOS Seatbelt 沙箱加固（显式子进程环境变量隔离、敏感子目录遮蔽、Unix socket 隔离、macOS `extra_ro_paths` 写保护、只读模式原生文件写入阻断、提权会话交互限制），并完成全量 Codex 安全审计 P0/P1 清零（含 durable task `hand_principal_id` 持久化与主体绑定、`write_stdin` 精确连接实例绑定防旧会话泄漏输入、跨平台非阻塞常规文件打开防 FIFO 竞争阻塞）

#### Mind 本地管理 CLI
- `half-pi-mind config init|path|validate|show`
- `half-pi-mind face add|list|remove`，支持 `--scopes` 或 `--profile observer|operator`
- `half-pi-mind hand add|list|remove`
- `half-pi-mind secret set|list|verify|remove`（stdin 静默写入与恒定时间核验，无明文审计）
- `half-pi-mind work cancel --id <work-id>` 按本地管理权限永久取消，在线与离线模式均写管理审计
- `half-pi-mind status` / `peers`
- Mind 运行时通过本地 IPC 调用进程内 `management.Service`；Mind 未运行时在取得状态锁后离线打开 Store
- service 与 REPL 在打开 Store 前持有 OS 状态锁；REPL `/face`、`/hand`、`/peers` 复用同一管理服务
- 新增 `management_audits`，凭据成功 mutation 与成功 audit 同事务提交，失败路径写无秘密失败审计
- Windows named pipe 使用 `go-winio`，状态锁使用 `LockFileEx`，新建 run/lock/pipe 的 DACL 仅允许当前用户 SID 和 SYSTEM
- Unix 真实进程 E2E 覆盖离线创建、在线 CRUD/立即断连、Hub disabled、REPL 一致性和 IPC fail closed；Windows `386/amd64/arm64` 已完成交叉编译（上游 SQLite 不支持 `windows/arm`）
- WinBoat Windows 11 Pro 原生验收已通过：七组 race 测试、named pipe handle DACL、`LockFileEx`、run/lock DACL、离线创建、在线 CRUD 和 Hub-disabled 管理链路均成功
