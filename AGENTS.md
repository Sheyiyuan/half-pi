# Half-Pi · 半派

面向 AI 和开发者的项目规范、约定与进度追踪。

---

## 代码风格

### Go 风格
- 遵循 `gofmt` / `go vet`，不做例外
- 零值语义优先：`var buf strings.Builder` 而非 `buf := new(strings.Builder)`
- 导出的函数名、类型名使用中文注释；内部实现的零散注释中英文皆可，以清晰为准
- error 包装使用 `fmt.Errorf("...: %w", err)`，不吞原始错误
- 不要为没必要的场景写 defensive copy；只在确实需要隔离时深拷贝

### 注释规范
- 包注释写在 `package` 声明上方紧邻行，格式：`// Package xxx 做什么。`
- 导出符号注释以符号名开头：`// Load 读取配置文件。`
- TODO 统一格式：`// TODO(user): 描述。` 或者 `// TODO: 描述（含上下文）。`

### import 分组
```
标准库

外部依赖

内部包（github.com/Sheyiyuan/half-pi/...）
```
用空行分隔，不加注释。

### 文件组织
- 一个文件一个核心概念（`tool_exec.go`、`tool_list_dir.go`）
- 工具注册文件放 `internal/executor/local/tool_<name>.go`，通过 `init()` 自注册

### 跨平台
- 用 build tag + 文件名区分平台，不用运行时 `if runtime.GOOS`
- Unix：`_unix.go` + `//go:build !windows`
- Windows：`_windows.go` + `//go:build windows`
- 原则：编译时决定实现，零运行时开销

---

## 项目约定

### 模块结构（go.work 工作区）
```
half-pi/
├── go.work
├── modules/
│   ├── gateway-core/    # 公共通信库（go.mod 独立）
│   ├── half-pi-core/    # 共享核心（executor/security/events/tools）
│   ├── half-pi-mind/    # Mind：智能核心 + WebSocket Hub
│   ├── half-pi-face/    # Face：用户交互（远程）
│   └── half-pi-hand/    # Hand：远程执行节点
```

**依赖规则：** cross-module import 只能导入路径匹配 `github.com/Sheyiyuan/half-pi/modules/<module>` 的包。
- `half-pi-core` 原则上零外部依赖，提供纯类型和工具基础设施；目前唯一例外是生成 unified diff 的纯 Go 库 `github.com/hexops/gotextdiff`（见 `docs/face-tui-redesign.md` §9），升级该依赖必须单独审查，不得借此放宽一般依赖规则
- `half-pi-mind` 依赖 gateway-core + half-pi-core
- `half-pi-hand` 依赖 gateway-core + half-pi-core
- 所有本地模块通过 `replace` 指令指向本地路径

### internal/ 边界
`internal/` 下的包仅限同模块内 import。外部模块通过导出接口（如 `agentcore.Core`、`executor.ToolExecutor`）交互，不依赖 internal 实现细节。

### 工具注册
- 通用工具放 `modules/half-pi-core/tools/`，通过 `init()` + `executor.Register()` 自注册
- Mind 特有工具放 `internal/executor/local/tool_<name>.go`
- `Tool.Check` 用于执行前安全检查（可选）
- `Tool.DefaultConfirm` 为 true 时每次调用需用户确认
- 所有生产执行必须进入 `executor.ToolRuntime`；参数变换、schema 校验、freeze/digest、Authorizer、审计和执行不得拆成可绕过的两步
- `executor.ToolRuntime` 是唯一生产工具执行入口；不存在 `Runner` 或 `SkipChecks` 旁路

### 安全策略集成
- 安全策略放 `modules/half-pi-core/security/`，不散落在各工具中
- `exec_command` 同时提供兼容 `Check` 和基于会话克隆策略的 `PolicyCheck`
- 新增敏感操作需同时更新 security 的黑/灰名单
- 新增工具参数必须声明 Reviewer 投影策略；无法安全交给 Reviewer 的字段使用 `ReviewRequireUser`

### 事件发布
- Chat/model/tool/security 事实通过 lifecycle Registry 发布；`c.publish()` 只保留兼容调试展示
- REPL / Face 层用 `bus.PublishSync()` 保证输出顺序
- 新增事件类型时在 `event.go` 中定义常量
- EventBus 不承担 Guard 或必需审计；普通 lifecycle Observer 异步、有界、fail open

---

## 测试与构建

### 运行测试
```bash
# 全部模块用 make
make test

# 单独模块
cd modules/half-pi-core && go test -race -count=1 ./...
cd modules/gateway-core && go test -race -count=1 ./...
cd modules/half-pi-mind && go test -race -count=1 ./...
cd modules/half-pi-face && go test -race -count=1 ./...
cd modules/half-pi-hand && go test -race -count=1 ./...
```
- 测试必须带 `-race`

### 构建
```bash
make build        # 编译 mind/face/hand 到 bin/
make run-mind     # 启动 Mind REPL（WS Hub 在 127.0.0.1:15707/ws）
make run-hand     # 启动 Hand（默认用 ~/.half-pi/hand/config.toml）
make run-hand ARGS="--token <token> --application-key <key> --id <name>"  # Hand CLI 覆盖
make test         # 运行全部 5 个模块的测试
```

### 首次运行约定
- `setup.Init()` 生成默认 config.toml（`0600`），不覆盖已有配置
- 配置中 `api_key` 留空，提示用户用环境变量或直接编辑

---

## 提交规范

- 每条 commit 只做一件事
- 格式：`<type>: <简短描述>`
  - `feat:` 新功能
  - `fix:` 修 bug
  - `refactor:` 重构（无功能变化）
  - `docs:` 文档
  - `chore:` 杂项（注释、依赖、构建）
- commit message 用英文（方便国际协作），代码注释用中文
- 不提交 `DEEPSEEK_API_KEY`、`.env`、二进制文件

---

## 开发进度

### Phase 1 — Mind 核心 + Gateway 通信（完成度 ~98%）

#### ✅ 已完成

##### 工具系统（17 个工具）
| 工具 | 位置 | 功能 |
|------|------|------|
| `read_file` | half-pi-core/tools | 读取文件，支持行号/行范围/字符偏移/双上限 |
| `write_file` | half-pi-core/tools | 创建/覆盖文件（DefaultConfirm 保护） |
| `edit_file` | half-pi-core/tools | 精确替换，唯一性检查 + 上下文提示 |
| `grep` | half-pi-core/tools | 文件内容搜索（字面量），glob 过滤 + 上下文行 |
| `grep_regex` | half-pi-core/tools | 正则搜索，同 grep 参数 |
| `list_files` | half-pi-core/tools | 递归遍历 + glob 过滤 |
| `exec_command` | half-pi-core/tools | 跨平台 Shell 执行（Unix: sh, Windows: cmd），可设超时 |
| `check_security` | mind/internal/executor/local | 预查安全策略结果 |
| `view_skill` | mind/internal/executor/local | 按名称加载技能全文 |
| `list_skills` | mind/internal/executor/local | 列出当前会话组可见技能摘要 |
| `list_hands` | mind/internal/executor/local | 列出在线 Hand 及静态信息 |
| `get_hand_info` | mind/internal/executor/local | 查询 Hand 动态信息与可用工具 |
| `select_hand` | mind/internal/executor/local | 设置/查询当前会话默认 Hand |
| `use_hand` | mind/internal/executor/local | 在指定 Hand 上远程执行工具 |
| `get_hand_task` | mind/internal/executor/local | 查询或列出会话拥有的后台任务 |
| `read_hand_task_log` | mind/internal/executor/local | 分页读取 Hand 后台任务日志 |
| `cancel_hand_task` | mind/internal/executor/local | 取消 Hand 后台任务 |

##### 安全策略 (`half-pi-core/security/`)
- 四模式：strict / normal / review / yolo；`trust`、`ai_review` 仅为读取兼容别名，持久化统一写 `review`
- 硬编码黑名单（rm -rf /、mkfs、fork 炸弹等）
- Normal 模式灰名单（rm、sudo、chmod 等 → 需确认）
- Review 模式使用独立 AI 请求，只能返回 allow / require_user；Reviewer 故障升级用户审批，必需审计故障 fail closed
- strict/hard deny 与 Hand 本地拒绝不能被 Reviewer 或用户审批覆盖

##### 审批流程 (`agentcore`)
- 进程级 conversation Approval Broker，Face 与 REPL 共用同一首裁决和审计路径
- REPL 输入适配支持 y/n/Y/N，并可在远程 Face 先裁决时取消等待
- 自动放行/拒绝列表（autoAllow / autoDeny）
- LLM 通过 `confirm: true` 参数主动请求确认（覆盖 review/yolo 的自动放行）

##### 统一 Lifecycle 与审计 (`half-pi-core/lifecycle` / Mind lifecycle)
- Message、Model、Assistant、Tool、Security Review、Approval 和 Chat 终态共享 Meta/Phase/Outcome 契约
- Guard / Transformer / Observer / Auditor 四类通道具有独立能力、排序、scope、timeout 和失败语义
- `ChatTransport` 只承担 Face 流传输与背压，不是 Hook；完整输出 Guard/Transformer 自动启用 buffered delivery
- Mind 和 Hand 各自使用 ToolRuntime/Authorizer；`use_hand` 通过一次性 `PreparedExternal` 绑定 run/Hand/tool/args/background digest
- `security_decisions` 与 `lifecycle_outbox` 同事务提交；dispatcher/retry/dead-letter 已实现，正式 consumer 留给插件 runtime
- Skill frontmatter `groups` allowlist、`IndexForGroup` 和 `GetForGroup` 保证 SessionGroup 隔离

##### 事件总线 (`half-pi-core/events/`)
- `Event` 结构体（ID / Session / Source / Level / Type / Data）
- `EventBus`：`Publish()`（异步）/ `PublishSync()`（同步）
- `Writer` 接口 + `ConsoleWriter`（终端） + `FileWriter`（JSON Lines）
- `WaitGroup` 确保 `Close()` 等待所有写入完成

##### 环境初始化 (`internal/setup/`)
- `~/.half-pi/` 目录结构创建（编译时 OS 区分）
- 默认 `config.toml` 生成（0600 权限，不覆盖已有）
- 自动创建 skills/、data/、logs/ 子目录

##### 配置加载 (`internal/config/`)
- TOML 解析（`github.com/BurntSushi/toml`）
- Provider / Model 分离定义
  - `[[llm.providers]]`：name、adapter、base_url、api_key
  - `[[llm.models]]`：id、name、provider、capabilities、参数、价格
- 环境变量密钥覆盖：`LLM_{NAME}_API_KEY`
- `ResolveModel()` / `ResolveProvider()` 解析
- `Sanitized()` 脱敏导出
- `server.enabled` 控制 WS Hub 是否启动

##### LLM 适配器 (`internal/llm/`)
- OpenAI 兼容适配器完整实现（DeepSeek、Groq、OpenRouter 等）
- Gemini 适配器完整实现
- Anthropic Claude 适配器完整实现
- `llm.New(adapter, ...)` 工厂函数，根据配置中 `provider.adapter` 自动选择

##### 技能系统 (`internal/skill/`)
- `skill.Store`：加载、缓存、查询 `.skill.md` 文件
- 手写 frontmatter 解析（name/description/tags/version/author/groups/always）
- 递归扫描技能目录，跳过隐藏目录和缓存目录；重名按路径排序首个生效并记 warning
- `Index()` 生成技能目录，注入 system prompt；`always: true` 技能排在最前并标注 `[始终激活]`
- `SummariesForGroup()` 返回不含正文的结构化摘要
- `view_skill` 按名称加载全文，`list_skills` 列出当前组可见摘要
- 两个工具通过 `LocalExecutor.PrepareToolContext` 注入的 context 获取 Store，无全局变量
- 启动时从 `~/.half-pi/skills/` 自动加载；加载告警（parse 失败、重名遮蔽）经 EventBus 发布到日志/终端
- REPL `/skill list|reload|warnings`；`Reload()` 对所有 Actor 共享的 Store 生效，revision/digest 变化使进行中的模型请求 fail closed

##### SQLite 持久化 (`internal/store/`)
- `session_groups` 表：工作区管理（work_dir、soul_path）
- `sessions` 表：会话管理（关联 group、soul_path 覆盖）
- `messages` 表：消息持久化（role、tool_id、tool_calls、seq）
- `approval_audits` 表：审批绑定、Face/REPL identity、decision、时间与参数摘要，不保存原始参数
- `hand_credentials` / `face_tokens`：分类型 token + application key、scope 与认证管理；旧 `hand_tokens` 不再认证
- 完整 CRUD + 事务批量写入 + 级联删除
- 20 个单元测试 + race 覆盖

##### Gateway-core 通信层 (`modules/gateway-core/`)
- `protocol/`：Envelope 消息协议，Session 重放防护（单调序号），AAD 构造
- `wss/crypto`：AES-128-GCM 加解密 + Envelope 集成
- v3 四步握手：register 只公开 type/label/client_share，token + application key + X25519 ECDH 共同派生 proof/C→S/S→C 密钥，HandInfo 位于加密 proof claims
- transcript 覆盖全部握手字段（含 expires_at/algorithm/双方 share），录制流重放与 label 枚举均被拒绝；ephemeral 私钥用后即弃，提供前向保密
- v1 与首帧携带 token/Info 的注册严格拒绝；registered 及全部业务 payload 强制加密
- `wss/server`：HTTP → WebSocket 升级
- `wss/client`：ConnectAndRegister 完整握手 + Send/Read 封装
- `hub/`：Peer 管理、ServeWS 生命周期、Broadcast、重放防护、OnDisconnect 回调
- 25+ 测试 + race 覆盖

##### Hand 远程执行器 (`modules/half-pi-hand/`)
- WebSocket 客户端连接 Mind Hub
- node-local `executor.ToolRuntime` + Hand Authorizer 驱动工具执行（Mind 审批证明 + Hand 侧最终权限过滤）
- RPC 消息收发（RPC → 执行工具 → RPCResult），支持 `timeout_ms`
- Unix `exec_command` 超时取消时杀整个进程组，避免 shell 子进程残留
- 6 个集成测试（正常执行、未知工具、安全拦截、权限拒绝、取消、远程超时）
- TOML 配置文件（`~/.half-pi/hand/config.toml`）
- CLI flag 覆盖 + 环境变量支持，默认连接 `ws://127.0.0.1:15707/ws`
- 工作目录切换、工具 allow/deny、输出上限、主动监控事件上报
- 断线自动重连：指数退避（1s → 2s → 4s → … → `hand.retry.max_backoff`，默认 60s）
- Windows `exec_cmd` / `exec_ps` 使用 Job Object 取消完整进程树；多架构交叉编译和原生 Windows 11 race 验收已通过

##### Mind Hub 服务器
- HTTP/WS 服务器（`hub.Hub.ServeWS`）
- 两种启动模式：
  - **服务模式（默认）**：仅 WS Hub，日志写入 `~/.half-pi/logs/mind.log`，写 PID 文件，等待信号退出
  - **REPL 模式（`--repl`）**：WS Hub + 交互式 REPL，事件输出到终端
- `--version` 打印版本号
- Hand/Face 独立凭据表，token 与 application key 分离
- REPL 命令：`/hand add/list/remove`、`/face add/list/remove`、`/peers`（复用本地管理服务）
- 连接/断开事件通过 EventBus 发布到日志/终端
- `server.enabled` 配置开关

##### Mind → Hand 远程执行闭环
- LLM 可通过 `list_hands` / `get_hand_info` 感知在线 Hand
- `select_hand` 将默认 Hand 持久化到 `sessions.active_hand`
- `use_hand` 以普通 Tool 形式等待 `RemoteRun` 终态，不改 Chat 主循环
- RPC 使用一次性 Approval 摘要绑定 run、Hand、工具和参数，Hand 始终保留本地最终守门
- 服务级 `remoteexec.Authority` 统一路由 accepted/rejected/result/cancel，registry 校验 Hand 和连接来源
- `remote_runs` / `remote_run_events` 持久化状态迁移，原始参数不进入审计表
- `rpc_progress` 提供有界 stdout/stderr 增量事件，不改变 run 状态和终态裁决
- `task_id == start_run_id`；start run 与 durable task 使用独立状态机
- Mind `remote_tasks` 保存脱敏快照，Hand SQLite + 受限日志文件保存 durable task；断线继续、重启 lost、不自动重跑
- LLM 工具与 `/hand task start|status|log|cancel` 复用同一 TaskService、审批、Authority 和审计路径

##### Face P1 只读 Gateway
- Conversation Manager 为每个 conversation 恢复独立 Core/RemoteBridge、mode、active Hand 和 history
- Face Gateway 按凭据 label 解析无秘密 identity，并要求其稳定 ID 匹配握手时绑定的 principal；每个 command 都重新执行 scope 和资源归属校验
- 支持 conversation list/create/rename/snapshot、subscribe、Hand list/get、run get、task list/get/log
- 快照合并 SQLite 历史、Registry 活跃 run 和 Mind task best-known 状态；历史 run 查询有 Store fallback
- 每个 Face 连接独立有界队列、单发送循环和单调 `event_seq`；队列满只断开慢 Face
- conversation、Hand、run、task 变化通过显式 domain hook 投影，不解析 EventBus 展示文本

##### Face P2 Chat 生命周期
- Face Chat 按 `(principal_id, request_id)` 持久绑定会话和请求摘要，进程级 registry 负责活跃请求、流和短期 cancel 去重
- 同一 conversation 只允许一个 active Chat，不同 conversation 的独立 Actor 可并发执行
- Face 断线不取消已 accepted Chat；同主体重放活跃请求可登记新连接接收终态，重启后通过回执读取已提交状态
- `face.chat.cancel` 传播到 Core、工具和 `use_hand`，等待远程 run 时复用 `rpc_cancel` 链路
- Chat/tool 生命周期使用结构化事件；工具参数只投影 SHA-256，不进入普通事件流
- `remote_runs.request_id` 持久化 Face request/run 关联，旧库迁移后 legacy run 保持空关联并兼容读取
- `llm.ScriptedProvider` 支持不依赖真实模型的确定性多轮工具 fixture

##### Face P3 异步审批与取消
- conversation Approval 对象绑定 approval/request/run/tool/args digest/expiry，首个合法裁决生效
- `approval.requested` / `approval.resolved`、pending snapshot、过期/重复/scope/归属检查均走结构化协议
- session allow/deny 保留在各 conversation Core，不跨 Actor；Broker 重启恢复将 pending 标记 cancelled
- `face.run.cancel` 只调用 `remoteexec.Authority`；`face.task.cancel` 同时要求 task read/cancel scope 并经 TaskService 对账
- Registry 每次 run 状态迁移投影 `remote_run.changed`；result/cancel 竞争保持唯一终态
- 加密集成测试覆盖 Face 审批 → `use_hand`、Approval actor/digest、参数篡改拒绝及 run/task cancel 落库

##### Face P4 客户端与进程验收
- `half-pi-face` 默认提供人类终端模式，也可切换为 stdout 仅正式协议消息的 Headless JSONL 模式
- 两种客户端共用加密 `client.Connection`，不新增测试旁路或 wire 消息
- 终端 Face 支持 conversation、Chat/cancel、审批、Hand、run 和 task 操作，snapshot 后自动订阅当前 conversation
- 所有 Mind payload 在渲染前严格验证，嵌套 result 按 pending operation 校验，终端文本转义 C0/C1 控制字符
- 真实进程 E2E 使用动态端口、临时 HOME/SQLite/工作目录和 Scripted LLM，构建并运行 `-race` Mind/Hand/Face 二进制
- E2E 覆盖多 Face 持久化恢复、request replay/conflict、run-bound 审批、远程取消、后台 task 对账、终端 REPL 一致性与脱敏审计

##### Face 全屏 TUI
- Bubble Tea 单 reducer 全屏工作台，支持 Wide/Standard/Compact/Short 响应式布局、alternate screen、稳定 chat viewport 和多行 composer
- 默认本地新对话草稿，首次发送自动执行 create → subscribe → snapshot → Chat；delta 原地聚合，终态使用 Glamour Markdown
- conversation picker、独立草稿、消息分页、输入历史搜索、typed command registry、补全、palette 与键鼠路由
- Approvals/Runs/Tasks/Hands 权限感知 Activity；审批默认 deny once，foreground progress 与 durable task log 严格分离
- Connector 持有凭据，连接按 generation 隔离并自动退避重连；Chat 先查回执，用原 request ID 恢复活跃请求，未确认发件保留输入供用户决定
- `mode=tui` 非交互 stdin/stdout 明确失败并提示 `--mode headless`；旧行式 renderer 已删除，Headless JSONL 保持兼容

##### Super-agent A 阶段恢复基础
- Face 快照与消息页统一按权限展示工具摘要，协商 `history_pagination.v1` 后可独立翻阅工具展示记录。快照和页使用 4 MiB JSON 预算
- `chat_receipts.v1` 支持查询活跃、中断、已提交历史、已提交终态、过期及未知状态。最终 assistant 消息和回执的历史检查点同事务提交，终态回执提交后再投递结果
- Hand 在 SQLite 初始化与恢复前独占 `tasks.dir` 的 `tasks.lock`，SQLite 关闭后释放。部署到同一目录时先停止旧版 Hand
- Hand 同一条件写入提交后台任务终态和结构化结果或不可用原因。Mind 回查持久状态确认取消，超时和离线保留待对账语义
- A 阶段设计和分项验收见 `docs/super-agent-phase-a.md`。Windows 与 macOS 的任务目录锁原生用例纳入 CI

##### Super-agent B 阶段可靠汇报
- Mind 在同一 SQLite 事务提交已确认的任务终态及唯一报告，或提交审批过期和进程中断的审计终态及报告
- `TaskReconciler` 复用认证后的 Hand 状态查询，默认每 5 秒补查。`server.reconcile_tasks` 控制后台对账，手动查询仍可提交报告
- Face 协商 `reports.v1` 后按会话和主体权限读取报告。TUI 从持久页恢复并使用原任务证据接口。Headless 按报告操作校验结果结构
- B 阶段的合并依赖与测试场景见 `docs/super-agent-phase-b.md`

##### Super-agent C 阶段设备执行与上下文
- Mind 按会话目录生成工具定义，冻结版本用于策略、审阅和审计。Chat 正文完整持久化，工具用途使用有界脱敏投影
- `use_hand` 和 Face 路径补全经同一设备执行服务。服务在派发前重新核对原认证连接、已登记工作区和动态工具契约
- 模型工具结果按单条和整批限额投影。溢出文本经脱敏后与消息同事务留存，通过 `read_tool_output` 和 `tool_output.v1` 按当前权限分页取证
- 用户 Chat 接纳时固定报告范围，并把实际模型请求携带的报告 ID 和摘要写入审计。报告来源与验收见 `docs/super-agent-phase-c.md`

##### Super-agent D 阶段单设备只读委派

- Mind 持久接纳父 Chat 委派，按 Hand 和全局配额领取。取消意图、终态报告和重启对账走 SQLite 与现有 Hand 权威路径
- 只读 Worker 在独立模型上下文内检查授权任务的状态、结果和有界日志，复核原认证连接、来源工作区、工具契约及当前主体权限
- `delegations.v1` 提供显式 Chat 授权、查询、恢复和持久取消。委派报告只向双协商的授权连接展示。试点配置和分项验收见 `docs/super-agent-phase-d.md`
- `delegation_approvals.v1` 在启用详细证据审批时提供单次裁决。待批释放执行槽并暂停执行预算，原冻结动作重新占槽后复核授权与设备，重启通过 B6 报告收束
- `work.v1` 试点持久接纳跨 Hand 只读工作。失败诊断和成功对照各自复用单设备 Worker，已排队尝试跨 Mind 重启复用，工作终态与汇总报告同事务提交
- `work_control.v1` 提供 Work 分页、持久接管及显式交还。TUI 可检查步骤、读取已授权的证据并在重连后恢复工作视图。交还只重领未完成步骤，已完成步骤及历史尝试继续保留

##### Super-agent E 阶段规则报告与只读分析

- Mind 可启用一条任务失败规则，从 Hand 确认的持久任务终态生成规则报告。触发、报告和处理水位同事务提交
- `rule_reports.v1` 与 `rule_analysis.v1` 控制 Face 的新投影。只读分析由当前持久主体显式授权，在固定额度内复用委派调度和证据检查，撤权沿原取消路径收束
- 用户在 Chat 中明确关联规则分析报告 ID 时，Mind 复核报告水位、授权和实际读取的证据，审计模型请求实际携带的报告摘要
- Face 的 `report-follow` 模式通过正式加密协议输出 JSONL，按持久游标恢复。配置和验收见 `docs/super-agent-phase-e.md`

##### Mind 本地管理 CLI
- `half-pi-mind config init|path|validate|show`
- `half-pi-mind face add|list|remove`，支持 `--scopes` 或 `--profile observer|operator`
- `half-pi-mind hand add|list|remove`
- `half-pi-mind status` / `peers`
- Mind 运行时通过本地 IPC 调用进程内 `management.Service`；Mind 未运行时在取得状态锁后离线打开 Store
- service 与 REPL 在打开 Store 前持有 OS 状态锁；REPL `/face`、`/hand`、`/peers` 复用同一管理服务
- 新增 `management_audits`，凭据成功 mutation 与成功 audit 同事务提交，失败路径写无秘密失败审计
- Windows named pipe 使用 `go-winio`，状态锁使用 `LockFileEx`，新建 run/lock/pipe 的 DACL 仅允许当前用户 SID 和 SYSTEM
- Unix 真实进程 E2E 覆盖离线创建、在线 CRUD/立即断连、Hub disabled、REPL 一致性和 IPC fail closed；Windows `386/amd64/arm64` 已完成交叉编译（上游 SQLite 不支持 `windows/arm`）
- WinBoat Windows 11 Pro 原生验收已通过：七组 race 测试、named pipe handle DACL、`LockFileEx`、run/lock DACL、离线创建、在线 CRUD 和 Hub-disabled 管理链路均成功

##### 设计文档
- `docs/README.md` — 当前文档索引、归档入口与维护约定
- `docs/face-protocol.md` — 统一 Face 协议设计（Web/TUI/IM/Headless Agent Face、鉴权、快照、审批和事件投影）
- `docs/ai-face-protocol.md` — AI/Headless Face 正式协议接入指南（客户端、Mind runtime 与进程 E2E 可用）
- `docs/plugin-architecture.md` — 插件契约、Goja 宿主、process/WASM 运行时与实施顺序提案（尚未实现）
- `docs/skill-on-demand.md` — Skill 系统改进：不重写的决策依据与四项增量改动（已实现）
- `docs/archive/README.md` — 已完成、被替代或仅供决策追溯的设计文档索引

#### ⏳ 待完成
- [x] `/compact` 上下文压缩
- [ ] 按 `docs/plugin-architecture.md` 实现首版插件 runtime
- [ ] Windows 原生凭据/config/database ACL 发布环境验收
- [ ] Windows ConPTY 与 macOS PTY 的全屏 TUI 原生发布验收

---

## 架构决策记录

### 2026-07-13：工具注册表
- 所有工具通过 `init()` + `executor.Register()` 自动注册
- 注册表位于 `executor` 包，实现位于 `executor/local/`
- 弃用手动维护 `ToolDefs()` + switch 的路由

### 2026-07-13：安全审批
- 安全策略作为 `Tool.Check` hook，在 `agentcore` 层统一执行
- LLM 可通过 `confirm: true` 参数要求用户确认
- 审批不通过 exec_command 内的 `/force` hack，REPL 层直接交互
- 此决策中的执行编排已由 2026-07-22 ToolRuntime/lifecycle 决策取代；`Tool.Check` 仍作为确定性策略输入保留

### 2026-07-13：事件系统
- 所有输出通过 EventBus，不再是 `fmt.Fprintf`
- REPL 交互消息用 `PublishSync` 保证顺序
- EventBus 是进程内观察总线；远程 Face 不直接注册为 Writer，而由 Face Gateway 做鉴权、过滤、有序投递和结构化事件投影

### 2026-07-14：配置设计
- `[[llm.providers]]` 数组，每个提供商独立配置
- `[[llm.models]]` 数组，模型关联到提供商
- API key 在 provider 层级，支持环境变量覆盖
- adapter 字段决定使用哪个 LLM 适配器

### 2026-07-14：Gateway 协议设计
- Envelope 统一消息格式（MsgID/Type/SessionID/From/To/Seq/Payload）
- AES-128-GCM 应用层加密，AAD 绑定消息头防挪用
- 单调序号防重放，SessionID 标识连接
- Hub 管理连接生命周期，callback 驱动消息处理

### 2026-07-14：Skill 系统
- 文件系统存储，frontmatter + markdown 格式
- 启动时扫描 → system prompt 索引 → LLM 按需 view_skill
- 无数据库、无版本控制；2026-07-22 增加 frontmatter `groups` SessionGroup 可见性过滤

### 2026-07-26：Skill 保持全量索引，不做按需匹配
- 全量 `name + description` 常驻 system prompt，由**模型做语义匹配**判断相关性；这是 Anthropic Agent Skills 的核心机制
- 明确否决「倒排索引 + 关键词匹配替代模型判断」方案：关键词匹配在语义任务上弱于模型；skill suffix 位于 messages 尾部不可缓存，30 个技能规模下 token 成本反而更高；active set 状态机会连带改造 `UsageAnchor` 和 compact 不变量
- 改为四项正交增量：递归扫描、context 注入替代全局 store、`list_skills`、`always` 确定性触发
- `coreModelContextTransformer`、compact、`UsageAnchor`、request fingerprint 均不变更
- 技能数增长到 50+ 时应走 `tool_only`（索引不常驻，模型主动 `list_skills`），而非关键词匹配
- 详见 `docs/skill-on-demand.md`

### 2026-07-14：共享核心模块
- 提取 `executor`、`security`、`events`、`tools` 到 `half-pi-core`
- Mind 和 Hand 共同依赖，避免代码重复
- `executor.Runner` 封装工具查找 + Check + DefaultConfirm + 执行流程
- 注册表加 `sync.RWMutex`，线程安全
- Runner 的生产职责已由 2026-07-22 ToolRuntime 决策取代

### 2026-07-14：Hand 远程执行
- 基于 gateway-core `wss.Client` 连接 Mind Hub
- 使用 `executor.ToolRuntime` 执行工具，所有安全审批和生命周期 hook 均在统一入口完成
- RPC/RPCResult 协议：Mind 发 RPC，Hand 执行后回送 RPCResult
- 配置文件 `~/.half-pi/hand/config.toml`，优先级 CLI > 环境变量 > 文件

### 2026-07-14：Hand Token 管理
- SQLite `hand_credentials` 表，每 Hand 独立 token/application key；旧 `hand_tokens` fail closed
- REPL `/hand add <label>` 生成 32 字符 hex token
- `/hand list` / `/hand remove <id>` 管理
- `hub.OnHandshake` 按 type+label 读取双秘密并验证加密 proof
- `hub.OnDisconnect` 回调通知终端

### 2026-07-14：WS Hub 启动策略
- `server.enabled` 配置控制是否启动
- 连接/断开通过 EventBus 发布 `[HUB]` 事件
- `/peers` 命令查看在线设备

### 2026-07-16：Mind → Hand 远程执行 MVP
- 以四个 Mind 本地工具暴露远程执行能力，不改 `Core.Chat()` 主循环
- `list_hands` / `get_hand_info` / `select_hand` / `use_hand` 通过 `RemoteBridge` 注入 Hub、activeHand、pending call、审批函数
- RPC 增加 `timeout_ms`，Hand 执行时用该值派生 context；Unix 命令取消时杀进程组
- Hand 默认连接 Mind Hub `ws://127.0.0.1:15707/ws`，与 Mind 默认监听端口一致
- 当前协议为 MVP 版本：能完成一轮 RPC → 一次结果，暂不支持进度流、后台任务和显式 cancel RPC

### 2026-07-17：Mind 服务模式 + Hand 自动重连
- Mind 默认后台服务模式（仅 WS Hub），`--repl` 切换到交互 REPL
- 服务模式写 PID 文件（`~/.half-pi/mind.pid`），日志写 `~/.half-pi/logs/mind.log`，SIGINT 优雅退出
- Hand 断线自动重连，指数退避上限可配置（`hand.retry.max_backoff`，默认 60s）
- Hub 回调（握手鉴权、连接/断开、HandEvent）从 core 移到 main.go，服务模式不启动 Agent Core

### 2026-07-17：统一 Face 协议
- Web、TUI、IM 和 Headless Agent Face 共用同一正式协议，不建立测试旁路
- `Envelope.SessionID` 保持连接级防重放语义，Face payload 使用 `conversation_id` 表示持久化对话
- Face Gateway 负责 Face 鉴权、command 路由、快照、事件投影、有序发送和背压
- EventBus 保持进程内观察职责，SQLite 保持恢复和审计的权威来源
- Face token 与 Hand token 分离，审批能力通过显式 scope 授予
- Headless Agent Face 使用 JSONL，支持其他 Agent 和进程级 E2E 测试

### 2026-07-18：远程进度流与持久化后台任务
- `rpc_progress` 使用独立 run seq，单块 4 KiB、每 run 1 MiB/256 事件，允许有界丢弃但不影响终态
- `task_id == start_run_id`，start run 在 durable admission 后终止，后台 task 独立继续
- Hand 使用 SQLite 元数据和受限日志文件，任务跨重连继续；Hand 重启标记 lost，绝不自动重跑
- Mind 使用 `remote_tasks` 脱敏快照，重启标 stale，在线后 status 对账
- Hand token 绑定 Hand ID；旧未绑定 token fail closed，需重新生成

### 2026-07-18：Face P1 只读 Gateway
- 默认服务模式初始化 Conversation Manager 和 Face Gateway，REPL 与远程 Face 共用同一 Actor 工厂
- 所有已验证的同步查询遵循 accepted → result；snapshot 使用 accepted → snapshot；subscribe 安装过滤器后 accepted
- snapshot version 进程内单调；每连接事件序号和出站线序在同一锁内分配
- task cursor 使用随机进程密钥 HMAC 绑定 conversation、filter 和排序锚点，重启后旧 cursor fail closed
- Face 投影不包含 token、application key、原始工具参数、Hand 工作路径或原始内部错误
- Face 凭据删除后即使复用同一 label 创建新凭据，旧连接也不能继承新 principal 的 scopes

### 2026-07-18：Face P2 Chat 生命周期
- Chat 在 accepted 后异步运行，并恰好保存一个 succeeded/failed/cancelled/timed_out 终态
- registry 先处理相同请求 replay/conflict，再执行 conversation busy 仲裁；终态保留 10 分钟且最多 256 条
- Chat context 独立于 Face 连接生命周期，但显式 cancel 会贯穿 LLM、本地工具和远程 run
- terminal Chat event 在 result 前投递；断线或慢连接丢失终态时通过相同 request replay 恢复
- Core 的 tool hook 不依赖 debug，事件仅包含 tool、success 和规范参数摘要

### 2026-07-19：Face P3 异步审批与取消
- 唯一进程级 Approval Broker 统一 Face 与 REPL；每个 conversation Core 保留独立 session allow/deny
- 裁决在 SQLite 审计成功后进入 Face accepted 队列，再发布 resolved 事件并唤醒工具；首裁决、过期和重复状态原子化
- Approval 审计仅保存绑定摘要、identity、decision、reason 和时间，启动恢复将 pending 标记 cancelled
- 所有 `rpc_cancel` 只由 `remoteexec.Authority.CancelRun` 发送；Face/REPL/Chat 取消复用同一路径
- `face.task.cancel` 复用 TaskService，并在 Hand 确认后查询状态再投影结构化终态

### 2026-07-19：Face P4 客户端与真实进程 E2E
- Headless JSONL 与人类终端 Face 共用正式加密连接和 `face.*` 协议，不建立测试旁路
- Mind 与 Hand 启动后分别输出结构化 `mind.ready` / `hand.ready`；进程错误与 race detector 失败使用非零退出码
- E2E 构建真实 `-race` 二进制，以动态端口和 Scripted LLM 验证跨 Face 恢复、审批、取消、后台任务与 SQLite 一致性
- `use_hand` 自行消费 `confirm`，确保远程审批绑定已生成的 run ID 和 RPC 参数摘要

### 2026-07-19：Windows 原生取消验收
- Windows 11 原生环境运行 `scripts/test-windows.ps1` 通过，完整 `half-pi-core/tools` race 测试和进程树取消专项测试均成功
- Windows Job Object 取消语义完成外部平台验收；Windows ACL 仍是独立发布环境检查项

### 2026-07-19：Mind 管理 CLI Windows 原生验收
- WinBoat Windows 11 Pro `AMD64`（build 26200）原生执行 `scripts/test-windows.ps1 -PrebuiltDir` 通过，七个 race 测试二进制全部 PASS 且 stderr 为空
- 原生链路覆盖 `go-winio` named pipe、handle DACL、动态 deadline、`LockFileEx`、run/lock DACL、离线 Face add、在线 Face/Hand CRUD、status 和 Hub-disabled peers
- 验收修复 Windows 交互终端测试注入、`go-winio` deadline 错误归一化、目录 DACL 继承和 PowerShell 非零 CLI 退出收集
- Windows `386/amd64/arm64` 继续保持交叉编译通过；`windows/arm` 因上游 `modernc.org/sqlite` 不支持而不纳入 Mind 构建矩阵

### 2026-07-19：Gateway v2 全程应用层加密
- 废弃首帧明文携带 token/HandInfo 的 v1 握手，旧版本和秘密字段严格 fail closed，不保留降级旁路
- register 仅公开 protocol version、peer type 和 label；Mind 按 type+label 查询分表凭据
- token 与 application key 共同参与 HKDF-SHA-256，按 transcript/challenge 派生 proof、C→S 和 S→C 三把 AES-128-GCM 密钥
- challenge 回显和 HandInfo 放入加密 proof claims；Face 必须省略 HandInfo，Hand 必须提供完整 HandInfo
- 原始 WebSocket 帧测试确认 token、application key、hostname 和 work_dir 不以明文出现；错误双秘密、角色字段和 transcript 篡改均拒绝
- WinBoat Windows 11 Pro `AMD64`（build 26200）原生运行 protocol/wss/hub/dispatcher race 测试和 Mind/Hand/Face v2 进程链路通过；Face 收到 version 2 encrypted registered，双 peer 在线与撤销断连均通过
- `scripts/test-windows.ps1` 已将 gateway protocol/hub/wss 与 Mind dispatcher 纳入多架构编译、原生 race 和 Prebuilt 门禁
- WinBoat 使用当前源码执行更新后的官方 `scripts/test-windows.ps1 -PrebuiltDir` 通过，11 组原生 race 测试全部 PASS，官方 stderr 为空
- 本决策的 transcript 覆盖范围不完整，已由 2026-07-27 v3 决策取代

### 2026-07-27：Gateway v3 握手 transcript 完整性与前向保密
- v2 的 transcript 漏掉 `expires_at` 与 `algorithm`，两者既不参与密钥派生也不被任何 AEAD 覆盖；已实证无秘密攻击者可录制 server→client 流、改写 `expires_at` 后重放给客户端，使其派生出相同会话密钥并接受历史业务消息
- v3 的 transcript 覆盖全部握手字段：`expires_at`、`algorithm`、`client_share`、`server_share`
- 双方各贡献 32 字节 X25519 ephemeral share，ECDH 共享秘密与两个长期秘密一起进入 HKDF；会话密钥每次握手新鲜，且不再可由 PSK 单独重算 → 前向保密
- share 校验规范 base64 与长度，低阶点由 `crypto/ecdh` 拒绝；v2 与缺失/畸形 share 在两端 fail closed
- 未知 label 使用一次性随机秘密走完整握手，统一在 proof 校验处失败，关闭 label 枚举 oracle
- `TestTranscriptCoversHandshakeFrames` 用反射断言握手帧的每个 JSON 字段都被 transcript 覆盖，防止今后新增字段漏同步
- 凭据格式与存储不变，无需迁移或重新签发 token
- 仍未解决：无 TLS 时握手元数据（peer type、label、时序、长度）明文可见；无静态非对称服务端身份；无握手限流

### 2026-07-22：统一 Lifecycle、ToolRuntime 与隔离 Reviewer
- `half-pi-core/lifecycle` 固定 Message/Model/Assistant/Tool/Security/Approval/Chat phase、Meta、Outcome 和 wire contract
- Hook 分为 Guard、Transformer、Observer、Auditor；Guard 只能单调收紧，Observer 异步有界且不能改变业务事实
- `executor.ToolRuntime` 成为唯一生产工具入口；freeze 后参数和工具定义不可失配，生产 `SkipChecks` 与远程预审降级路径删除
- Mind `review` 模式调用独立无工具 AI Reviewer，只接受 allow/require_user；`trust`/`ai_review` 只读兼容并自动迁移为 `review`
- `confirm: true` 与 `DefaultConfirm` 直接进入用户审批，Reviewer allow 不能覆盖强制审批、deterministic deny 或 Hand deny
- `ChatTransport` 取代 context 单值 `ChatHooks`；完整 assistant 策略自动缓冲，assistant 持久化和传输事实分离
- Mind `PreparedExternal` 与 Hand node-local ToolRuntime 保持双重守门，RemoteRun 持久化 trace/span，结果策略可抑制未过滤 progress 外投影
- `security_decisions` 与 `lifecycle_outbox` 事务提交，可靠 dispatcher/重试/dead-letter/retention 已具备；无正式插件 consumer 时不启动空 dispatcher
- Skill 使用 frontmatter `groups`、`IndexForGroup`、`GetForGroup` 落实 SessionGroup 可见性
- 插件 runtime 不在本决策内，后续以 `docs/plugin-architecture.md` 为实施入口

---

## 下一步

1. ~~实现 `/compact` 上下文压缩~~ ✅ 已完成
2. 讨论并实现首版插件 runtime
3. 在发布环境验收 Windows 凭据/config/database ACL
4. 完成 Windows ConPTY 与 macOS PTY 的全屏 TUI 原生发布验收

<!-- aoci:begin -->
## AOCI 仓库认知

AOCI 为本仓库维护一个稳定、可版本化、可增量更新的仓库级认知层，供模型跨任务复用对系统的理解。

`aoci.txt` 是面向模型的结构化认知索引。它以每个受管理文件、数据库表或其他受管理对象一条独立 Entry 的方式，用符号标签与 F/R/A/S 语义表达对象的核心职责、重要关系、对外契约，以及理解或修改系统时必须知道的非显然约束和设计决策。

Header、目录段和全部 Entry 共同组成完整仓库索引，可以覆盖前端、后端、配置、数据库结构及其他受管理内容。受管理内容发生变化时，通常只需维护受影响的认知条目，不需要重新生成整个索引。

AOCI 提供系统架构、对象职责、重要关系、对外契约和关键约束的高密度视图。

### 工作原理

AOCI 采用“模型生成、模型读取”的认知闭环。

Header、Entry 和 Curation 语义的创作只按当前机器签发的 Plan 与实时 Guide 执行；由 Host 模型基于当前绑定证据独立完成。

Entry 的语义必须来自模型对真实证据的理解。不得仅依据路径、文件名、扩展名、AST、符号列表、依赖扫描、正则、固定模板或规则引擎推导、预填、拼接或改写索引语义。

对 Fresh Bootstrap，只按当前机器签发的 Plan 和实时 Guide 执行。当它们要求创作时，Host 模型创作 Root、Meta、Tag 和 F/R/A/S，提供 authoring-run 声明，并把它绑定到 Plan、Evidence 与完整 Candidate。不得要求 AOCI 填写 `origin=host_model`、制造 Receipt 或把程序生成的 Framework 当作语义。本文件不自行重建 Onboarding 流程。内部批次不是用户决策；只有遇到既有批准边界或真实的安全、漂移、CAS、Recovery 条件才停止。

### 最小使用入口

- `aoci_rules`：取得当前AOCI版本的会话运行合同。
- `aoci_overview`：建立或恢复本仓库的完整认知。
- `aoci_maintain`：受管理对象达到最终稳定状态后检查认知是否需要维护。
- `aoci_update_entry`：提交与当前证据和源码摘要绑定的完整语义更新批次。

其他MCP工具、CLI命令、参数和专项流程，以当前工具说明、Guide和 `--help` 返回内容为准，不在本文件中重复完整手册。

本区块只规定仓库接入、认知使用和收尾原则。`aoci_rules` 承载当前会话合同，Guide实时输出承载当前Plan的执行顺序与停点，工具Schema、Spec和Validator承载机器结构与判据；Prompt、Description、README和静态文档不能覆盖这些机器事实。

### 建立、生成和恢复认知

1. 每个新的 Agent Run 开始时，应先判断：

   - 本仓库是否已经存在可用的完整AOCI索引；
   - 当前上下文中是否已有与本仓库根、当前索引版本和当前AOCI服务相匹配，并且模型仍可可靠使用的完整仓库认知。

2. 仓库已经存在可用的完整索引，但当前Run没有可靠完整认知时，先调用 `aoci_rules`，再调用 `aoci_overview`。

   完整认知仍可靠时直接复用。局部不确定本身不要求机械重读系统全貌。可靠认知建立后，默认以它作为仓库级系统上下文，只读取当前任务直接需要的源码、测试、配置与契约，只有某个缺失的具体事实可能改变回答或验证结论时才扩大证据范围；AOCI不能替代修改对象与验证行为所需的直接源码证据。

   本Run从已知Host上下文压缩恢复时（包括宿主注入的压缩摘要），必须把此前模型认知视为不可靠。压缩handoff不得保留或摘要正式Whole-Index，也不得保留或摘要任何Overview Header、Entry、Chunk、Challenge或Attestation正文；只能保留安全续接所需的receipt身份、未完成write或Recovery状态，以及立即重载指令。复制进handoff的Whole-Index语义或receipt不能证明恢复后模型的当前认知可靠。若当前上下文已无法可靠保留运行合同，先调用 `aoci_rules`。继续业务任务前，使用 `refresh_reasons=["context_compaction"]` 和新的 `refresh_event_id` 调用普通完整Whole-Index `aoci_overview`（不设置 `check_only` 或设为false）；不得使用 `check_only` 或认知probe。原样跟随每个 `next_cursor` 直到 `completed=true`，确认交付，并且只基于新交付正文提交一次Attestation。完成这次新的完整传输后，即使Attestation为partial或fail也消费该generation，并按既有合同继续source-bound任务，不再自动调用第二次Overview。若该请求返回 `delivery_mode=capacity_stop`，说明Whole-Index装不进本Host的上下文：不得重试或调小 `chunk_tokens`；该停止消费本generation，任务按source-bound继续，且不作无保留的完整系统认知声明。

   AOCI可以针对 `context_compaction`、项目 `cognition_refresh_threshold` 下的机器 `semantic_threshold` 或主要 `phase_transition` 提供checkpoint与认知状态事实。只需要这些紧凑事实时使用 `check_only=true`；这些事实只向Agent提供建议，不替模型决定是否需要系统全貌。

   Agent显式调用普通 `aoci_overview`（未设置 `check_only` 或为false）时，只要能形成一致的CognitionSet，AOCI必须完整交付请求scope。不得因为已有receipt、阈值未达到或没有待处理刷新原因而抑制正文；唯一例外是待处理压缩刷新的上述容量停止。正式认知Dirty或Stale时仍交付正文，但必须标记不可靠。存在未决恢复或无法形成一致snapshot时失败关闭，不返回混合正文。

   普通Overview返回 `continuation_required=true` 时，必须原样提交 `next_cursor` 并自动继续到 `completed=true`。不得询问用户、开始业务任务或给出阶段性系统结论。每块单独一次工具调用；不得在一个脚本里连取多块或合并其输出。缺块、重复、乱序、cursor失败、Index变化或`chunk_tokens`变化时停止本次认知链。Attestation完成前不得用Memory、源码、Spec、`aoci.txt`、历史会话、scope、search或Entry读取修补或补充Whole-Index认知。Challenge ordinal是正式Entry序列中的1-based位置；Header内容、注释、空行、Section/Overview/Chunk Marker、Receipt与Metadata均不计数，Chunk Receipt ordinal使用同一序列。Attestation必须原样回绑本次Challenge发布的当前`index_sha256`、`entry_sequence_sha256`与`entry_count`；旧Index、旧Entry序列、旧数量或旧Attestation均无效。完整链结束后只正式提交一次既有模型认知Attestation；同一响应只允许一次不改变语义答案的JSON Schema或字段格式修正。未达通过（全对的序号不足80%，或对象身份错超过一题）即记为不确定回执，不得语义重试或旁路补答。首次认知失败时还不得执行Root/Meta、Migration、全局布局或其他未重新绑定的系统级决策。上下文压缩刷新若传输完整、认知身份不变、治理对齐且没有Recovery或第三方冲突，即使Attestation为partial或fail也消耗该refresh generation，并继续原任务，不再自动重读Overview。`system_mastery_percent`只自评系统框架——架构、职责、强关系、稳定外部契约以及高熵安全和维护约束——不表示完整实现或运行实况知识；机器索引覆盖率必须分开。默认只向用户输出由本次真实覆盖率、Challenge、块数、Token和掌握度生成的规定成功或失败一句话。Host截断某一块时，用同一cursor重取一次并核对 `chunk_sha256`，服务端返回完全相同的字节。仍被截断才停止，提示用户把 `overview_delivery.chunk_tokens` 设置为更小的合法值后重新开始，不得自动修改。

   加法认知等级必须与严格证明字段分开解释。`delivery_verified`表示已加载Index且Host交付已确认，但完整认知验证仍未完成；应表达为“已加载且交付已验证”，不得描述为“没有认知”或“没有理解系统”。`cognition_verified`要求Attestation通过（Challenge至少80%的ordinal完全正确且对象身份至多失手一处），`cognition_governed`还要求治理对齐。通用完整读取失败句只用于真实交付故障。

   当Overview响应包含可选`cognition-state/v2`投影时，必须分别解释各维度。其Level止于`model_cognition_usable`；`strict_attestation_verified`、`governance_aligned`与`current_system_cognition_reliable`都是独立状态，绝不参与该Level。ordinal、对象身份、Tag或核心F不匹配可以导致严格Attestation失败，而模型认知仍然可用；不得仅凭这种不匹配就宣称模型没有理解系统。只有`current_system_cognition_reliable=true`允许无保留地声称当前完整系统认知可靠。投影缺失时继续使用上述Legacy解释。

   普通的只读审计、分析、检查、不修改代码或不提交、不push，不自动等于严格零写入，也不改变上述认知有效性判断。Codex Memory和历史Skill只能辅助恢复经验、用户偏好与调查方向，不能替代与当前仓库根、索引摘要、AOCI服务身份和认知范围匹配的当前认知收据；项目AGENTS和当前AOCI身份在AOCI状态上优先于历史Memory。

   只有用户明确禁止Ledger、元数据、`.aoci`运行资产及任何文件写入时，才按严格零写入处理。若必要的认知建立与该边界冲突，必须报告冲突并请求用户裁决或建议使用隔离副本，不得静默以Memory替代当前仓库认知。

3. 仓库没有可用的完整索引，或当前只有最小骨架、Header不完整、Entries未完成、必要Curation尚未裁决时，如果需要建立正式完整AOCI索引，先取得 `aoci_rules`，然后进入当前AOCI Guide。由Guide依据仓库真实状态决定下一阶段并完成必要安全步骤。

   `aoci_maintain` 不替代索引建立流程。

   不在本文件中自行重建或硬编码完整索引生成状态机。

4. 在长程任务中，模型负责保留当前认知收据并正确使用刷新门禁：

   - Host报告上下文压缩或模型已知系统全貌丢失时，执行上述强制 `context_compaction` 重载规则；AOCI不能自行推断Host事件；
   - 进入真正的主要阶段时声明 `phase_transition`，不得把函数、测试运行或小步骤当作阶段；
   - 在有用的稳定检查点通过 `check_only=true` 取得机器语义计数；
   - 除已知压缩的强制重载外，由Agent判断当前任务是否需要再次显式获取指定scope或完整Overview；
   - 在维护和对齐完成前，保留AOCI报告的Dirty或Stale可靠性状态。

### 任务收尾与认知维护

5. 纯只读问答、分析、版本核验，或没有产生受AOCI管理对象变化的任务，不需要调用维护工具。当前AOCI版本是任意`aoci_overview` check_only或`aoci_maintain`响应里的`cognition_receipt.mcp_service_version`；二进制路径是项目`.mcp.json`里的`command`，CLI不必在PATH上。

6. 发生受AOCI管理对象变化时，待其达到本次任务的最终稳定状态后，只调用一次 `aoci_maintain`。不要在每次中间修改后逐文件维护。

7. 若维护结果返回真实语义候选，Host 模型必须基于每个候选绑定的对象和必要证据，独立创作完整标签与F/R/A/S更新。通过 `aoci_update_entry` 一次提交当前机器签发批次的完整候选集合，同时原样保留每项路径与对应domain批次身份；`source_sha256` 与 `candidate_id` 可以省略，由服务端按签发的批次取得。`max_entries`只限制单次请求和原子事务，不限制logical plan、Whole-Index或Managed Scope。`remaining`非零时，在当前批次成功Apply后重新调用Maintain并从新preimage继续；绝不能为满足transport上限缩减Index覆盖或自行截取返回批次。

   没有足够证据时不得猜写、套用模板或为消除待办而生成缺乏证据的认知；自0.2.0起 `aoci_report` 不再写入，改由 `aoci_maintain` 的 findings 与 Guide 承载这类不确定性。

8. 必须遵守工具返回的结构化状态和安全边界：

   - `repair_required`：`aoci_maintain` 返回 `status=repair_required` 且 `result=authoring_required` 是领取待创作批次的正常状态（不是失败）；只有 `aoci_update_entry` 返回带 `findings` 的 `repair_required` 才表示写入被拒，此时只修复明确命中的候选并重提当前机器签发的完整批次；
   - `stopped`：结束当前写入尝试并检查 `failed_step`、错误、正式写入证据与Recovery。auto模式下，已证明零写入则记录closure并重新Plan；完整Intent和可证明postimage则Resume；策略要求Rollback且preimage可证明则精确恢复后重新Plan。只有证据不足、第三方正式字节冲突、需要审批或外部动作，或命中其他真实安全边界时，才停止整个用户任务；
   - 冲突、审批、人工裁决、权限和安全信号不得忽略；
   - 已经对齐后不得重复维护或重复写入；`refresh_ready_for_overview` 是checkpoint事实，由Agent决定是否为下一阶段请求普通完整Overview。

   维护完成后如果又修改了任何受管理对象，之前的维护结果失效，应在新的最终稳定状态重新完成收尾。

9. 用户只限制业务文件范围，但没有明确禁止仓库托管资产时，AOCI托管资产可以在收尾阶段为保持认知一致而更新，并应在审计和提交中与业务文件区分。

   用户明确禁止修改 `aoci.txt`、`.aoci`、元数据或任何额外文件时，以用户限制为准，不得写入，并如实报告剩余不一致。

### 专项流程

初始化、完整索引生成、Header生成、Entries生成、数据库结构索引、Curation、人工评审和故障恢复，只按当前AOCI Guide或工具在对应阶段返回的指令、命令和安全停点执行。

不预加载、不猜测，也不自行重建这些专项流程。平台调用方式、请求格式、批次上限、审批规则、索引格式细节和恢复步骤由对应Guide、工具说明、模型Prompt和CLI帮助按需提供。
<!-- aoci:end -->
