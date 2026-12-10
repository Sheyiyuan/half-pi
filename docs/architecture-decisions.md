# Half-Pi 架构决策记录（ADR）

> 本文档保留 Half-Pi 演进过程中的历史架构决策记录（ADR）；项目当前规范、状态摘要与待办见 [`../AGENTS.md`](../AGENTS.md)，全部文档索引见 [`README.md`](README.md)。

## 2026-07-13：工具注册表
- 所有工具通过 `init()` + `executor.Register()` 自动注册
- 注册表位于 `executor` 包，实现位于 `executor/local/`
- 弃用手动维护 `ToolDefs()` + switch 的路由

## 2026-07-13：安全审批
- 安全策略作为 `Tool.Check` hook，在 `agentcore` 层统一执行
- LLM 可通过 `confirm: true` 参数要求用户确认
- 审批不通过 exec_command 内的 `/force` hack，REPL 层直接交互
- 此决策中的执行编排已由 2026-07-22 ToolRuntime/lifecycle 决策取代；`Tool.Check` 仍作为确定性策略输入保留

## 2026-07-13：事件系统
- 所有输出通过 EventBus，不再是 `fmt.Fprintf`
- REPL 交互消息用 `PublishSync` 保证顺序
- EventBus 是进程内观察总线；远程 Face 不直接注册为 Writer，而由 Face Gateway 做鉴权、过滤、有序投递和结构化事件投影

## 2026-07-14：配置设计
- `[[llm.providers]]` 数组，每个提供商独立配置
- `[[llm.models]]` 数组，模型关联到提供商
- API key 在 provider 层级，支持环境变量覆盖
- adapter 字段决定使用哪个 LLM 适配器

## 2026-07-14：Gateway 协议设计
- Envelope 统一消息格式（MsgID/Type/SessionID/From/To/Seq/Payload）
- AES-128-GCM 应用层加密，AAD 绑定消息头防挪用
- 单调序号防重放，SessionID 标识连接
- Hub 管理连接生命周期，callback 驱动消息处理

## 2026-07-14：Skill 系统
- 文件系统存储，frontmatter + markdown 格式
- 启动时扫描 → system prompt 索引 → LLM 按需 view_skill
- 无数据库、无版本控制；2026-07-22 增加 frontmatter `groups` SessionGroup 可见性过滤

## 2026-07-26：Skill 保持全量索引，不做按需匹配
- 全量 `name + description` 常驻 system prompt，由**模型做语义匹配**判断相关性；这是 Anthropic Agent Skills 的核心机制
- 明确否决「倒排索引 + 关键词匹配替代模型判断」方案：关键词匹配在语义任务上弱于模型；skill suffix 位于 messages 尾部不可缓存，30 个技能规模下 token 成本反而更高；active set 状态机会连带改造 `UsageAnchor` 和 compact 不变量
- 改为四项正交增量：递归扫描、context 注入替代全局 store、`list_skills`、`always` 确定性触发
- `coreModelContextTransformer`、compact、`UsageAnchor`、request fingerprint 均不变更
- 技能数增长到 50+ 时应走 `tool_only`（索引不常驻，模型主动 `list_skills`），而非关键词匹配
- 详见 [`skill-on-demand.md`](skill-on-demand.md)

## 2026-07-14：共享核心模块
- 提取 `executor`、`security`、`events`、`tools` 到 `half-pi-core`
- Mind 和 Hand 共同依赖，避免代码重复
- `executor.Runner` 封装工具查找 + Check + DefaultConfirm + 执行流程
- 注册表加 `sync.RWMutex`，线程安全
- Runner 的生产职责已由 2026-07-22 ToolRuntime 决策取代

## 2026-07-14：Hand 远程执行
- 基于 gateway-core `wss.Client` 连接 Mind Hub
- 使用 `executor.ToolRuntime` 执行工具，所有安全审批和生命周期 hook 均在统一入口完成
- RPC/RPCResult 协议：Mind 发 RPC，Hand 执行后回送 RPCResult
- 配置文件 `~/.half-pi/hand/config.toml`，优先级 CLI > 环境变量 > 文件
- 注：传输层后续已由 `handgrpc`（Hand TLS gRPC）与 `facehttp`（Face HTTPS/SSE）取代，见 [`gateway-transport.md`](gateway-transport.md)

## 2026-07-14：Hand Token 管理
- SQLite `hand_credentials` 表，每 Hand 独立 token/application key；旧 `hand_tokens` fail closed
- REPL `/hand add <label>` 生成 32 字符 hex token
- `/hand list` / `/hand remove <id>` 管理
- `hub.OnHandshake` 按 type+label 读取双秘密并验证加密 proof
- `hub.OnDisconnect` 回调通知终端

## 2026-07-14：WS Hub 启动策略
- `server.enabled` 配置控制是否启动
- 连接/断开通过 EventBus 发布 `[HUB]` 事件
- `/peers` 命令查看在线设备

## 2026-07-16：Mind → Hand 远程执行 MVP
- 以四个 Mind 本地工具暴露远程执行能力，不改 `Core.Chat()` 主循环
- `list_hands` / `get_hand_info` / `select_hand` / `use_hand` 通过 `RemoteBridge` 注入 Hub、activeHand、pending call、审批函数
- RPC 增加 `timeout_ms`，Hand 执行时用该值派生 context；Unix 命令取消时杀进程组
- Hand 默认连接 Mind Hub `ws://127.0.0.1:15707/ws`，与 Mind 默认监听端口一致
- 当前协议为 MVP 版本：能完成一轮 RPC → 一次结果，暂不支持进度流、后台任务和显式 cancel RPC
- 注：此 4 工具 MVP 后续已被闭环 RemoteRun/持久任务取代，并进一步收敛为 10 原语工具套组中的统一 `hand_id` 路由与 `hand` 控制工具，见 [`tool-suite-redesign.md`](tool-suite-redesign.md)

## 2026-07-17：Mind 服务模式 + Hand 自动重连
- Mind 默认后台服务模式（仅 WS Hub），`--repl` 切换到交互 REPL
- 服务模式写 PID 文件（`~/.half-pi/mind.pid`），日志写 `~/.half-pi/logs/mind.log`，SIGINT 优雅退出
- Hand 断线自动重连，指数退避上限可配置（`hand.retry.max_backoff`，默认 60s）
- Hub 回调（握手鉴权、连接/断开、HandEvent）从 core 移到 main.go，服务模式不启动 Agent Core

## 2026-07-17：统一 Face 协议
- Web、TUI、IM 和 Headless Agent Face 共用同一正式协议，不建立测试旁路
- `Envelope.SessionID` 保持连接级防重放语义，Face payload 使用 `conversation_id` 表示持久化对话
- Face Gateway 负责 Face 鉴权、command 路由、快照、事件投影、有序发送和背压
- EventBus 保持进程内观察职责，SQLite 保持恢复和审计的权威来源
- Face token 与 Hand token 分离，审批能力通过显式 scope 授予
- Headless Agent Face 使用 JSONL，支持其他 Agent 和进程级 E2E 测试

## 2026-07-18：远程进度流与持久化后台任务
- `rpc_progress` 使用独立 run seq，单块 4 KiB、每 run 1 MiB/256 事件，允许有界丢弃但不影响终态
- `task_id == start_run_id`，start run 在 durable admission 后终止，后台 task 独立继续
- Hand 使用 SQLite 元数据和受限日志文件，任务跨重连继续；Hand 重启标记 lost，绝不自动重跑
- Mind 使用 `remote_tasks` 脱敏快照，重启标 stale，在线后 status 对账
- Hand token 绑定 Hand ID；旧未绑定 token fail closed，需重新生成

## 2026-07-18：Face P1 只读 Gateway
- 默认服务模式初始化 Conversation Manager 和 Face Gateway，REPL 与远程 Face 共用同一 Actor 工厂
- 所有已验证的同步查询遵循 accepted → result；snapshot 使用 accepted → snapshot；subscribe 安装过滤器后 accepted
- snapshot version 进程内单调；每连接事件序号和出站线序在同一锁内分配
- task cursor 使用随机进程密钥 HMAC 绑定 conversation、filter 和排序锚点，重启后旧 cursor fail closed
- Face 投影不包含 token、application key、原始工具参数、Hand 工作路径或原始内部错误
- Face 凭据删除后即使复用同一 label 创建新凭据，旧连接也不能继承新 principal 的 scopes

## 2026-07-18：Face P2 Chat 生命周期
- Chat 在 accepted 后异步运行，并恰好保存一个 succeeded/failed/cancelled/timed_out 终态
- registry 先处理相同请求 replay/conflict，再执行 conversation busy 仲裁；终态保留 10 分钟且最多 256 条
- Chat context 独立于 Face 连接生命周期，但显式 cancel 会贯穿 LLM、本地工具和远程 run
- terminal Chat event 在 result 前投递；断线或慢连接丢失终态时通过相同 request replay 恢复
- Core 的 tool hook 不依赖 debug，事件仅包含 tool、success 和规范参数摘要

## 2026-07-19：Face P3 异步审批与取消
- 唯一进程级 Approval Broker 统一 Face 与 REPL；每个 conversation Core 保留独立 session allow/deny
- 裁决在 SQLite 审计成功后进入 Face accepted 队列，再发布 resolved 事件并唤醒工具；首裁决、过期和重复状态原子化
- Approval 审计仅保存绑定摘要、identity、decision、reason 和时间，启动恢复将 pending 标记 cancelled
- 所有 `rpc_cancel` 只由 `remoteexec.Authority.CancelRun` 发送；Face/REPL/Chat 取消复用同一路径
- `face.task.cancel` 复用 TaskService，并在 Hand 确认后查询状态再投影结构化终态

## 2026-07-19：Face P4 客户端与真实进程 E2E
- Headless JSONL 与人类终端 Face 共用正式加密连接和 `face.*` 协议，不建立测试旁路
- Mind 与 Hand 启动后分别输出结构化 `mind.ready` / `hand.ready`；进程错误与 race detector 失败使用非零退出码
- E2E 构建真实 `-race` 二进制，以动态端口和 Scripted LLM 验证跨 Face 恢复、审批、取消、后台任务与 SQLite 一致性
- `use_hand` 自行消费 `confirm`，确保远程审批绑定已生成的 run ID 和 RPC 参数摘要

## 2026-07-19：Windows 原生取消验收
- Windows 11 原生环境运行 `scripts/test-windows.ps1` 通过，完整 `half-pi-core/tools` race 测试和进程树取消专项测试均成功
- Windows Job Object 取消语义完成外部平台验收；Windows ACL 仍是独立发布环境检查项

## 2026-07-19：Mind 管理 CLI Windows 原生验收
- WinBoat Windows 11 Pro `AMD64`（build 26200）原生执行 `scripts/test-windows.ps1 -PrebuiltDir` 通过，七个 race 测试二进制全部 PASS 且 stderr 为空
- 原生链路覆盖 `go-winio` named pipe、handle DACL、动态 deadline、`LockFileEx`、run/lock DACL、离线 Face add、在线 Face/Hand CRUD、status 和 Hub-disabled peers
- 验收修复 Windows 交互终端测试注入、`go-winio` deadline 错误归一化、目录 DACL 继承和 PowerShell 非零 CLI 退出收集
- Windows `386/amd64/arm64` 继续保持交叉编译通过；`windows/arm` 因上游 `modernc.org/sqlite` 不支持而不纳入 Mind 构建矩阵

## 2026-07-19：Gateway v2 全程应用层加密
- 废弃首帧明文携带 token/HandInfo 的 v1 握手，旧版本和秘密字段严格 fail closed，不保留降级旁路
- register 仅公开 protocol version、peer type 和 label；Mind 按 type+label 查询分表凭据
- token 与 application key 共同参与 HKDF-SHA-256，按 transcript/challenge 派生 proof、C→S 和 S→C 三把 AES-128-GCM 密钥
- challenge 回显和 HandInfo 放入加密 proof claims；Face 必须省略 HandInfo，Hand 必须提供完整 HandInfo
- 原始 WebSocket 帧测试确认 token、application key、hostname 和 work_dir 不以明文出现；错误双秘密、角色字段和 transcript 篡改均拒绝
- WinBoat Windows 11 Pro `AMD64`（build 26200）原生运行 protocol/wss/hub/dispatcher race 测试和 Mind/Hand/Face v2 进程链路通过；Face 收到 version 2 encrypted registered，双 peer 在线与撤销断连均通过
- `scripts/test-windows.ps1` 已将 gateway protocol/hub/wss 与 Mind dispatcher 纳入多架构编译、原生 race 和 Prebuilt 门禁
- WinBoat 使用当前源码执行更新后的官方 `scripts/test-windows.ps1 -PrebuiltDir` 通过，11 组原生 race 测试全部 PASS，官方 stderr 为空
- 本决策的 transcript 覆盖范围不完整，已由 2026-07-27 v3 决策取代

## 2026-07-27：Gateway v3 握手 transcript 完整性与前向保密
- v2 的 transcript 漏掉 `expires_at` 与 `algorithm`，两者既不参与密钥派生也不被任何 AEAD 覆盖；已实证无秘密攻击者可录制 server→client 流、改写 `expires_at` 后重放给客户端，使其派生出相同会话密钥并接受历史业务消息
- v3 的 transcript 覆盖全部握手字段：`expires_at`、`algorithm`、`client_share`、`server_share`
- 双方各贡献 32 字节 X25519 ephemeral share，ECDH 共享秘密与两个长期秘密一起进入 HKDF；会话密钥每次握手新鲜，且不再可由 PSK 单独重算 → 前向保密
- share 校验规范 base64 与长度，低阶点由 `crypto/ecdh` 拒绝；v2 与缺失/畸形 share 在两端 fail closed
- 未知 label 使用一次性随机秘密走完整握手，统一在 proof 校验处失败，关闭 label 枚举 oracle
- `TestTranscriptCoversHandshakeFrames` 用反射断言握手帧的每个 JSON 字段都被 transcript 覆盖，防止今后新增字段漏同步
- 凭据格式与存储不变，无需迁移或重新签发 token
- 仍未解决：无 TLS 时握手元数据（peer type、label、时序、长度）明文可见；无静态非对称服务端身份；无握手限流

## 2026-07-22：统一 Lifecycle、ToolRuntime 与隔离 Reviewer
- `half-pi-core/lifecycle` 固定 Message/Model/Assistant/Tool/Security/Approval/Chat phase、Meta、Outcome 和 wire contract
- Hook 分为 Guard、Transformer、Observer、Auditor；Guard 只能单调收紧，Observer 异步有界且不能改变业务事实
- `executor.ToolRuntime` 成为唯一生产工具入口；freeze 后参数和工具定义不可失配，生产 `SkipChecks` 与远程预审降级路径删除
- Mind `review` 模式调用独立无工具 AI Reviewer，只接受 allow/require_user；`trust`/`ai_review` 只读兼容并自动迁移为 `review`
- `confirm: true` 与 `DefaultConfirm` 直接进入用户审批，Reviewer allow 不能覆盖强制审批、deterministic deny 或 Hand deny
- `ChatTransport` 取代 context 单值 `ChatHooks`；完整 assistant 策略自动缓冲，assistant 持久化和传输事实分离
- Mind `PreparedExternal` 与 Hand node-local ToolRuntime 保持双重守门，RemoteRun 持久化 trace/span，结果策略可抑制未过滤 progress 外投影
- `security_decisions` 与 `lifecycle_outbox` 事务提交，可靠 dispatcher/重试/dead-letter/retention 已具备；无正式插件 consumer 时不启动空 dispatcher
- Skill 使用 frontmatter `groups`、`IndexForGroup`、`GetForGroup` 落实 SessionGroup 可见性
- 插件 runtime 不在本决策内，后续以 [`plugin-architecture.md`](plugin-architecture.md) 为实施入口
