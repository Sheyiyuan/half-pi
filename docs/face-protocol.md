# Face 接入与统一协议设计

> 本文记录 Face 的业务语义及历代设计。当前网络入口使用 [HTTPS/OpenAPI 与 SSE](gateway-transport.md)，文中的 WebSocket 握手和混版本部署章节仅供历史追溯。客户端接入见 [`ai-face-protocol.md`](ai-face-protocol.md)，历史 TUI 实施见 [`face-tui-design.md`](archive/face-tui-design.md)。

## 状态

Face 应用协议提供 typed payload、独立凭据、严格验证和 transparent/summary 工具详情。Mind 提供 Conversation Manager、scope 驱动的 Face Gateway、快照、订阅、分级有界队列、可恢复 Chat 流、工具/run progress、Chat/cancel、异步审批、run/task cancel 和结构化事件。工具可见性、展示策略和个人 operator 风险见 [`tool-visibility.md`](tool-visibility.md)。

2026-07-19 的 v2 安全升级已通过 Unix 五模块 race/E2E、Windows `386/amd64/arm64` 交叉编译，以及 WinBoat Windows 11 Pro AMD64 原生 protocol/wss/hub/dispatcher race 测试和 Mind/Hand/Face 进程链路。原生链路验证 version 2 encrypted `registered`、Face/Hand 同时在线、凭据撤销立即断连和日志秘密扫描；更新后的官方 `scripts/test-windows.ps1 -PrebuiltDir` 使用当前源码运行，11 组测试全部 PASS 且 stderr 为空。

当前正式 command runtime 还支持 capability 查询、Chat 流恢复和回执、conversation 消息分页和会话报告。

## 目标

Face 是用户或其他 Agent 进入同一个 Mind 的无状态入口。它负责：

- 认证并连接 Mind。
- 创建、选择和恢复对话。
- 提交输入并接收最终回答。
- 展示工具调用、远程任务和设备状态。
- 接收并处理审批请求。
- 断线后通过 Mind 快照恢复状态。

Face 不保存权威历史，不裁决工具安全，不直接调用 Hand，也不自行推断远程任务终态。Mind 始终是会话、审批、任务和设备关系的权威来源。

```text
Face Protocol
├── Web Face
├── TUI Face
├── IM Face
└── Headless Agent Face
```

Headless Agent Face 不是测试后门。它是不渲染 UI、直接读写结构化消息的正式客户端，供其他 Agent、自动化脚本和端到端测试使用。

## 原则

### 一套正式协议

人类客户端和自动化测试使用同一协议。不得为了测试绕过会话、Approval、RemoteRun registry、Hand 最终守门或 SQLite 审计。

### 命令、响应和事件分离

- **Command**：Face 要求 Mind 执行某个动作。
- **Response**：Mind 确认 command 是否被接受并返回直接结果。
- **Event**：Mind 中已经发生的状态变化，可投递给多个 Face。

三者都使用 `protocol.Envelope`，但不能混用语义。收到 accepted 只表示请求进入处理流程，不表示任务成功。

### 结构化数据优先

`message` 只用于人类展示。Face 和测试 Agent 必须依赖稳定的消息类型、错误码和结构化 `data`，不得解析日志文本。

### 快照加增量事件

Face 首次打开或断线重连后先获取权威快照，再消费实时事件。SQLite 是恢复依据；EventBus 只负责进程内实时通知，不是唯一事实来源。

### 审批显式授权

能聊天不代表能批准敏感操作。Face token 必须携带明确 scope，审批必须绑定对话、请求、工具和参数摘要。

## 现有基础与边界

### Envelope 可以复用

现有 `protocol.Envelope` 继续作为传输包装，提供消息类型、消息 ID、路由、连接级 session、严格递增序号、JSON payload 和 AAD 上下文。Hub 已支持 `PeerFace`，无需新增网络栈。

### Event 可以复用但必须结构化

现有 `events.Event` 可以继续作为内部事件模型。关键事件必须填充 `Data`。例如远程执行变化不能只发布：

```text
run=xxx hand=dev-01 tool=exec_command status=running
```

而应提供：

```json
{
  "run_id": "run-123",
  "hand_id": "dev-01",
  "tool": "exec_command",
  "status": "running",
  "duration_ms": 120
}
```

### EventBus 只作为进程内总线

现有 EventBus 不直接承担远程 Face 的可靠投递，因为它目前：

- 没有取消订阅和会话过滤。
- 异步发布不保证连续事件顺序。
- 没有慢客户端背压策略。
- 没有事件游标和重放。
- Writer 失败后不会自动清理远程连接。

Face 不直接注册为 EventBus Writer。Mind 应增加 Face Gateway，由它接收 command、读取权威状态，并把内部事件投影成有序的正式 Face Event。

## 标识符模型

当前代码中连接和对话都使用过 `session_id`。Face 接入后必须区分：

| 标识 | 生命周期 | 用途 |
|---|---|---|
| `connection_session_id` | 一次 WebSocket 连接 | 防重放和路由，对应当前 `Envelope.SessionID` |
| `conversation_id` | 一个持久化对话 | 历史、Mode、active Hand 和审批边界 |
| `request_id` | 一次 Face command 或 Chat | 关联 accepted、事件、结果和取消 |
| `run_id` | 一次远程执行 | 关联审批、RPC、取消和审计 |

约束：

- `Envelope.SessionID` 保持连接级语义。
- Face payload 一律使用 `conversation_id`，不新增含糊的 `session_id`。
- `Envelope.MsgID` 是传输消息 ID，不替代 `request_id`。
- 同一 Face identity 下的 `request_id` 必须幂等。
- 一个 Chat 请求可以产生零个或多个 `run_id`。

## 总体架构

```mermaid
flowchart LR
    subgraph Clients["正式 Face 客户端"]
        Web["Web Face"]
        TUI["TUI Face"]
        IM["IM Face"]
        Agent["Headless Agent Face"]
    end

    Gateway["Face Gateway<br/>认证 · 命令 · 投影 · 有序发送"]
    Actors["Session Actors<br/>Chat · Mode · activeHand · Approval"]
    Runs["RemoteRun Authority<br/>状态机 · 取消 · 审计"]
    Store[("SQLite<br/>会话 · 消息 · 审计")]
    Bus["EventBus<br/>内部观察"]
    Hands["Hand Nodes"]

    Web <--> Gateway
    TUI <--> Gateway
    IM <--> Gateway
    Agent <--> Gateway
    Gateway <--> Actors
    Gateway <--> Runs
    Actors <--> Store
    Runs <--> Store
    Actors --> Bus
    Runs --> Bus
    Bus --> Gateway
    Runs <--> Hands
```

### Face Gateway

- 处理 `PeerFace` 鉴权和连接生命周期。
- 校验 command 类型、scope、payload 和 `request_id`。
- 路由到正确的 Session Actor 或 RemoteRun Authority。
- 为每个连接维护有序出站队列。
- 按 identity、conversation 和事件类型过滤。
- 将内部 Event 投影成稳定 Face Event。
- 处理慢客户端和断线清理。
- 从 store 生成快照，不把 EventBus 当作权威存储。

### Session Actor

每个 `conversation_id` 串行管理 `Core.Chat()`、history、Mode、active Hand、auto allow/deny 和当前审批。不同 conversation 可以并发，同一 conversation 的状态变更必须有确定顺序。

### RemoteRun Authority

Face 查询和取消 run 必须复用现有 Authority。Face Gateway 不直接向 Hand 发送 RPC，也不复制 `use_hand` 的安全与审计逻辑。

## Face 鉴权与权限

Face 与 Hand 使用不同的凭据表、token 类型和校验路径。Hub 以 `(peer_type, label)` 查询对应双秘密并完成 v2 proof 验证；同名 Face 与 Hand 仍是两个独立 principal。

建议 Face identity 至少包含：

```go
type FaceIdentity struct {
	ID     string
	Label  string
	Scopes []string
}
```

Alpha 最小 scope：

| Scope | 能力 |
|---|---|
| `face:chat` | 发起和取消 Chat |
| `face:sessions:read` | 列出会话和读取快照 |
| `face:sessions:write` | 创建和重命名会话 |
| `face:runs:read` | 查看远程执行 |
| `face:runs:cancel` | 取消远程执行 |
| `face:runs:output` | 订阅 foreground run stdout/stderr 增量 |
| `face:approve` | 批准或拒绝操作 |
| `face:hands:read` | 查看 Hand 与能力 |
| `face:tasks:read` | 查看后台任务和日志 |
| `face:tasks:cancel` | 取消后台任务，同时需要 `face:tasks:read` |

约束：

- 默认 token 不自动拥有 `face:approve`。
- 审批审计必须包含 Face identity、时间和决定。
- Headless Agent Face 普通测试使用只读或非审批 token。
- 对抗测试需要审批能力时使用独立测试身份和隔离环境。
- Face token 可单独撤销，不得复用 `hand_tokens`。

公网 Face 会传输完整对话和审批信息，必须使用 Half-Pi 应用层 v3 四步鉴权、方向隔离密钥和 Envelope 加密。TLS/WSS 属于部署层，可由反向代理按需提供；token 不得写入日志和事件，Web Face 还需限制 Origin。

v3 握手的公开边界固定如下：

1. `register` 只包含 protocol version、peer type、label 和客户端 X25519 ephemeral 公钥。token、application key 与 HandInfo 在任何公开注册帧中都不得出现。
2. Mind 返回绑定 type、label、server、session、过期时间和服务端 ephemeral 公钥的单次 challenge。
3. 双方以 token 与 application key 的有序组合、ECDH 共享秘密、challenge 和覆盖全部握手字段的完整 transcript 派生三把用途隔离密钥。proof 的加密 claims 回显 challenge；只有 Hand claims 可以包含且必须包含 HandInfo。
4. Mind 验证 proof 后加密发送 `registered`，以证明服务端持有同一双秘密；之后所有业务 payload 都必须加密。

协议版本、transcript、challenge、type、label、share、proof claims 或密文任一项不匹配均关闭连接。v1/v2、未知字段、错误 token、错误 application key、畸形或低阶 share 统一 fail closed，不降级到明文或旧握手。未注册的 label 走完整握手后在 proof 处统一失败，不通过 challenge 是否下发泄露注册状态。

因为 ephemeral 私钥用后即弃，录制的握手与业务流量在长期秘密事后泄露时也无法解密；录制的 server→client 流重放给客户端会因 share 与 transcript 不匹配而被拒绝。

## 消息集

Face 消息使用 `face.` 前缀，避免和 Hand RPC 混淆。

### Face 到 Mind

```text
face.chat
face.chat.cancel
face.chat.stream.get
face.chat.receipt.get
face.capabilities.get
face.conversation.list
face.conversation.create
face.conversation.snapshot
face.conversation.rename
face.conversation.messages
face.conversation.tool_history
face.report.list
face.tool_output.list
face.tool_output.read
face.subscribe
face.approval.resolve
face.run.get
face.run.cancel
face.hand.list
face.hand.get
face.task.list
face.task.get
face.task.log
face.task.cancel
```

`face.conversation.create` 可携带 `active_hand_id`。该字段要求协商 `hand_selection.v1` 并拥有 `face:hands:read`。Mind 校验 Hand 在线后原子创建会话及其绑定。若 Hand 离线，命令返回 `hand_offline`，Face 应保留草稿。

协商 `hand_sandbox.v1` 后，`face.hand.list` 和 `face.hand.get` 的 `HandSummary` 可包含 `sandbox`。该字段仅在 Hand 注册时提供沙箱状态的情况下返回。

### Mind 到 Face

```text
face.accepted
face.result
face.error
face.snapshot
face.event
face.chat.delta
face.chat.stream.end
face.run.progress
face.chat.tool.progress
```

后三类是显式订阅的瞬时数据或其可靠终止屏障，不属于 `face.event`。`face.result.Content`、conversation snapshot/messages 和 run 终态始终是权威状态。

`face.event` payload 中携带稳定的业务事件类型：

```text
chat.started
chat.tool_called
chat.tool_completed
chat.completed
chat.failed
chat.cancelled
approval.requested
approval.resolved
remote_run.changed
hand.connected
hand.disconnected
conversation.changed
task.changed
```

## 通用格式

所有 command 必须包含 `request_id`：

```go
type FaceCommandMeta struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id,omitempty"`
}
```

通用错误：

```go
type FaceError struct {
	RequestID      string `json:"request_id,omitempty"`
	ConversationID string `json:"conversation_id,omitempty"`
	Code           string `json:"code"`
	Message        string `json:"message"`
	Retryable      bool   `json:"retryable"`
}
```

Alpha 错误码：

```text
invalid_request
unauthorized
forbidden
conversation_not_found
request_conflict
request_in_progress
approval_not_found
approval_expired
run_not_found
hand_not_found
busy
cancelled
timeout
internal_error
```

客户端只能依赖 `code` 做逻辑判断，`message` 不属于兼容契约。

## Chat 生命周期

发起 Chat：

```json
{
  "type": "face.chat",
  "payload": {
    "request_id": "req-123",
    "conversation_id": "conv-1",
    "content": "在开发机上运行测试"
  }
}
```

Mind 完成鉴权、conversation 查找和请求登记后立即返回 `face.accepted`：

```json
{
  "type": "face.accepted",
  "payload": {
    "request_id": "req-123",
    "conversation_id": "conv-1",
    "operation": "chat"
  }
}
```

最终返回 `face.result`：

```go
type FaceResult struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	Status         string `json:"status"`
	Content        string `json:"content,omitempty"`
	ErrorCode      string `json:"error_code,omitempty"`
	Error          string `json:"error,omitempty"`
}
```

`status` 取值为 `succeeded`、`failed`、`cancelled` 或 `timed_out`。Mind 持久化接纳后发出 `face.accepted`，提交命令终态后才投递 `face.result`。执行被中断时可通过回执查询已提交的检查点。

Chat 接纳和终态响应使用发起方的 `request_id`。会话共享的流、事件、历史和取消目标使用 Mind 在接纳时固定的会话关联 ID。请求 ID 在会话内可用时直接沿用，已有占用时分配独立 ID。协商 `chat_correlation.v1` 后，存在独立 ID 时，`face.accepted`、Chat 的 `face.result` 和已知回执以可选的 `chat_id` 提供关联。流恢复和取消使用该关联 ID。重放和查询自己的回执继续提交原始请求 ID。旧版 Face 继续收到基础 v4 响应。遇到 ID 冲突时，旧版 Face 可使用快照或事件中的会话关联 ID，无法区分的流和取消查询返回结构化错误。

### Chat 并发

- Alpha 中同一 conversation 同时只允许一个 active Chat。
- 第二个请求返回 `busy`，不隐式并发修改 history。
- 不同 conversation 可以并发。
- 工具结果和 run 永远归属创建它们的 conversation/request，不受 Face 后续切换影响。

### Chat 取消

```go
type FaceChatCancel struct {
	RequestID       string `json:"request_id"`
	TargetRequestID string `json:"target_request_id"`
	ConversationID  string `json:"conversation_id"`
	Reason          string `json:"reason,omitempty"`
}
```

取消必须传播到 `Core.Chat()` context。若 Chat 正等待远程 run，还应复用现有 `rpc_cancel` 链路，不得只停止 Face 等待而留下失控远端任务。

## 会话快照与订阅

快照至少包含：

```go
type ConversationSnapshot struct {
	ConversationID   string             `json:"conversation_id"`
	Name             string             `json:"name"`
	Mode             string             `json:"mode"`
	ActiveHand       string             `json:"active_hand,omitempty"`
	Messages         []FaceMessage      `json:"messages"`
	PendingChats     []ChatSummary      `json:"pending_chats"`
	PendingApprovals []ApprovalSummary  `json:"pending_approvals"`
	ActiveRuns       []RemoteRunSummary `json:"active_runs"`
	ToolHistory      []ToolHistoryProjection `json:"tool_history,omitempty"`
	History          *ConversationHistoryWindow `json:"history,omitempty"`
	SnapshotVersion  int64              `json:"snapshot_version"`
}
```

`ToolHistory` 返回近期工具展示投影。普通消息时间线中的 `role=tool` 始终使用摘要，工具详情按当前身份、连接模式和接纳模式投影。`SnapshotVersion` 标识进程内递增的业务快照版本。连接级 `seq` 另用于传输排序。

声明并协商 `history_pagination.v1` 的 Face 可用快照的 `history.next_before_seq` 和 `history.tool_next_cursor` 继续读取较旧记录。`face.conversation.messages` 接受 `before_seq`，返回按序号升序排列的消息，后续请求使用 `next_before_seq`。工具历史通过 `face.conversation.tool_history` 独立读取，提交 `request_id`、`conversation_id`、可选 `cursor` 和 `limit`。工具页默认 32 条，最大 128 条，按创建时间、序号和请求 ID 升序排列，使用 `next_cursor` 向前翻页。省略续页位置表示已到最早一页。工具游标绑定会话，同一连接再次查询仍需重新授权。

快照和历史页按最终 JSON 字节数和条数限制，单次响应预算为 4 MiB。超大条目保留其分页位置并返回正文预览或元数据。旧 Face 仍收到基础快照字段，可按最早消息序号继续翻页。新 Face 连接旧 Mind 时沿用原快照和消息查询。

订阅命令：

```go
type FaceSubscribe struct {
	RequestID       string              `json:"request_id"`
	ConversationIDs []string            `json:"conversation_ids,omitempty"`
	EventTypes      []FaceEventType     `json:"event_types,omitempty"`
	TransientTypes  []FaceTransientType `json:"transient_types,omitempty"`
	DetailMode      FaceDetailMode      `json:"detail_mode,omitempty"`
}
```

- 空 conversation 列表表示订阅该身份可访问的全部会话。
- 空事件类型表示订阅全部正式 Face Event，不包括内部 debug 日志。
- 空瞬时类型表示不接收 Chat delta、tool progress 或 run progress。
- `chat.delta` 要求 `face:sessions:read`；`chat.tool.progress` 要求 `face:chat`；`run.progress` 要求 `face:runs:output`。
- `operator` 省略 `detail_mode` 时默认 `transparent`；`observer` 固定为 `summary`，请求透明模式返回 `forbidden`。
- 详情模式在工具/run/task admission 时绑定；完整字段和风险边界见 [`tool-visibility.md`](tool-visibility.md)。
- 订阅只影响增量事件，不改变 command response。
- Face Gateway 必须先安装订阅，再返回 accepted，避免状态窗口丢失。

推荐同步流程：

```text
connect and authenticate
  → face.subscribe
  → face.accepted(snapshot_version=N)
  → face.conversation.snapshot
  → face.snapshot(version>=N)
  → consume face.event
```

声明 `chat_stream_resume.v1` 的客户端在订阅安装后，对快照中的 pending Chat 调用 `face.chat.stream.get`，以 `last_seq` 为边界合并查询期间缓存的 delta。Chat 结束后改用 `face.conversation.messages` 读取 append-only 权威历史。完整算法和限额见归档规格 [`face-streaming-protocol.md`](archive/face-streaming-protocol.md)。

## 会话报告

在 `face.capabilities.get.accept_features` 声明 `reports.v1`，且响应确认该能力后，Face 可订阅 `report.changed` 并调用 `face.report.list`。基础快照格式沿用 revision 4。报告列表和提示都要求 `face:sessions:read` 和当前会话归属，任务主体还要求 `face:tasks:read`，审批主体还要求 `face:approve`。

查询提交 `request_id`、`conversation_id`、可选 `limit`，以及互斥的 `before` 或 `after`。两者均省略时获取最近报告。`face.result.data` 包含按持久顺序排列的 `reports`、`has_more`、可选 `older_cursor` 和 `newer_cursor`。默认 32 条，单页最多 128 条，并受 4 MiB 序列化预算约束。`has_more` 指向当前查询方向。游标由当前可读的报告 ID 充当锚点，锚点不可用时重新取最近页。

报告包含 `report_id`、`subject_id`、`subject_kind`、`report_kind`、`outcome`、`needs_action`、`evidence`、`created_at` 和 `finished_at`。任务结论来自已确认的 Hand 终态或 Mind 明确判定的 `start_not_admitted`。审批报告用于呈现 `expired` 或 `interrupted`。证据通过既有任务或会话接口查询，各入口分别检查归属和详情权限。

客户端先完成订阅，再查询报告。`report.changed` 只携报告 ID 和主体类型，用于提示补查。客户端以报告 ID 合并记录，重连从仍可访问的报告锚点继续追赶。报告和证据各有保留语义，证据回收后仍可查询已保存的报告。

## 单设备只读委派

在 `face.capabilities.get.accept_features` 声明 `delegations.v1`，并在响应中确认该能力。发起方须有 `face:chat`、`face:sessions:read` 和 `face:tasks:read`，其会话和稳定 Face 主体 ID 都须在 Mind 试点名单中。用户可在 `face.chat` 添加 `delegation`，其中 `hand_id` 指定一台 Hand，`task_ids` 指定同会话、同 Hand 的一至八个已有任务。父 Chat 最多接纳一条委派。授权和接纳分开，客户端通过父 Chat 的关联 ID 查询已接纳任务。

| 命令 | 请求和结果 |
| --- | --- |
| `face.delegation.list` | 提交 `conversation_id`，可附 `parent_chat_id`、`cursor` 和 `limit`。结果按接纳顺序从新到旧返回 `delegations` 及可选 `next_cursor`。默认 20 条，最多 50 条。游标绑定会话和父 Chat 过滤条件 |
| `face.delegation.get` | 提交 `conversation_id` 和 `delegation_id`。结果含 `version`、`status`、`reason`、时间及报告 ID。获准时返回短结论和已有任务的证据引用 |
| `face.delegation.cancel` | 提交 `request_id`、`conversation_id` 和 `delegation_id`。额外要求 `face:tasks:cancel`。Mind 按稳定主体和请求 ID 持久去重，重复提交同一命令读取当前记录。`accepted` 确认意图已落库，最终状态以详情为准 |

三个命令均要求 `request_id`、`face:sessions:read`、`face:tasks:read` 和当前会话归属。订阅的 `delegation.changed` 只传 `delegation_id` 和 `version`。重连后先订阅，再重新请求列表或详情。只有同时协商 `reports.v1` 和 `delegations.v1` 的连接才可查询或订阅 `delegation` 主体的终态报告。结果和日志的引用沿用原任务详情权限，历史任务缺少工作区和工具契约来源时提供状态摘要。 [D 阶段试点配置](super-agent-phase-d.md#启用试点)

### 委派的单次审批

同时协商 `delegations.v1` 和 `delegation_approvals.v1` 后，委派详情可显示 `awaiting_approval`。具备 `face:approve`、`face:sessions:read` 和 `face:tasks:read` 的审批者可获得仍待裁决的 `approval_id`，在会话快照或 `approval.requested` 中查看 `delegation` 绑定，包含 `delegation_id`、`hand_id`、`step` 和 `policy_version`。既有的 `tool`、`args_digest` 和 `expires_at` 仍表示同一个冻结动作。`face.approval.resolve` 只接受 `allow_once` 或 `deny_once`。能力确认在启用对应事件前进入出站队列。

再协商 `delegation_approval_state.v1` 后，`approval_granted: true` 表示委派已获准，正在等待执行槽。该记录省略 `approval_id`。只协商 `delegations.v1` 的连接在等待期间显示 `running`。 [D5 调度与恢复](super-agent-phase-d.md#d5-扩展到需要显式审批的委派)

## 跨 Hand Work

`work.v1` 试点用 `face.work.create` 接纳同一会话的失败任务 `failed_task_id` 和另一台 Hand 上的成功基线 `baseline_task_id`，用 `face.work.get` 查询。`work_control.v1` 增加 `face.work.list`、`face.work.takeover` 和 `face.work.resume`。接管在确认子委派已收束后进入 `paused`。交还只重新领取尚未完成的步骤。

永久取消要求协商 `reports.v1`、`work.v1`、`work_control.v1` 和 `work_cancel.v1`。持有会话读取、任务读取和 Chat 权限的原发起主体可在 Work 返回 `cancel_allowed: true` 时调用 `face.work.cancel`。提交 `request_id`、`conversation_id`、`work_id` 和最近读取的 `expected_version`。关闭 Work 试点后仍可查询和取消已有工作。TUI 在工作列表和详情中用 `c` 提交取消。

成功响应返回已持久化的当前 Work。`control_state: cancelling` 表示取消已接纳，仍在等待子委派对账。终态 `cancelled` 和唯一报告同事务提交，释放活跃配额，保留已完成步骤和历史尝试。相同请求 ID 与相同请求内容可重放并查询当前状态。已完成的 Work 保留权威终态。未协商 `work_cancel.v1` 的客户端将取消中和已取消的 Work 分别读取为 `stopping` 和 `interrupted`，已取消报告的 ID 保持一致。

原主体撤权后，Mind 通过同一收束路径处理已有工作。本地 Mind 管理员也可执行 `half-pi-mind work cancel --id <work-id> --format json`。该命令通过本地 IPC 或离线状态锁提交取消，并写入管理审计。`control_state` 仍为 `cancelling` 时可再次执行同一命令查询已持久化的状态，或在 Mind 启动后通过获授权的 Face 查询报告。

## 工具输出证据

在 `face.capabilities.get.accept_features` 声明 `tool_output.v1`，并取得该能力后，透明模式的 operator 可按会话读取已留存的脱敏文本。Mind 每次检查当前 `face:sessions:read`、`face:runs:output`、会话归属及证据的接纳详情模式。任务来源的证据还要求当前 `face:tasks:read` 和同一会话内透明接纳的来源任务，列表在分页前应用同一规则。

`face.tool_output.list` 通过 `conversation_id`、可选的 `before_seq` 和 `limit` 查找已提交的证据，默认 32 条，最多 64 条。`outputs` 按消息序号从新到旧返回 ID、序号、状态、保留字节数和摘要。`next_before_seq` 是继续向前读的位置，省略时到达末页。目录只返回元数据。

`face.tool_output.read` 接收 `request_id`、`conversation_id`、`output_id` 和可选的 `offset`、`limit`。偏移和上限均为 UTF-8 字节数，单页默认 4 KiB，最多 16 KiB。读取 `face.result.data` 的 `status`、`data`、`next_offset`、`total_bytes`、`digest` 和 `eof`，按返回的 `next_offset` 继续。摘要对应留存的脱敏正文。`expired` 表示正文已到期或因留存配额回收，`unsupported` 表示输出为二进制或无效 UTF-8，`unavailable` 表示超出留存预算或正文未通过脱敏检查。Mind 启动时和运行期间每分钟清理到期正文，保留引用、字节数和摘要。未知与不可见的引用均返回 `tool_output_not_found`。Hand 后台任务的日志和结构化结果沿用原有查询。

## Face Event

```go
type FaceEvent struct {
	EventSeq       int64           `json:"event_seq"`
	ConversationID string          `json:"conversation_id,omitempty"`
	RequestID      string          `json:"request_id,omitempty"`
	Type           string          `json:"type"`
	Source         string          `json:"source"`
	Level          string          `json:"level"`
	Message        string          `json:"message"`
	Data           json.RawMessage `json:"data,omitempty"`
	Timestamp      time.Time       `json:"timestamp"`
}
```

`EventSeq` 由 Face Gateway 对每个连接分配，只保证该连接内有序，不用于跨重连防重放，也不替代数据库事件序号。

Alpha 必须结构化的事件：

| Event Type | 必需 Data |
|---|---|
| `chat.started` | `request_id` |
| `chat.tool_called` | `request_id`, `tool`, `args_digest`；transparent 增加版本化 `args` 和扫描告警 |
| `chat.tool_completed` | `request_id`, `tool`, `success`；transparent 增加可靠 `result`、长度、digest 和截断状态 |
| `chat.completed` | `request_id` |
| `chat.failed` | `request_id`, `code` |
| `approval.requested` | 审批 ID、工具、原因、参数摘要和过期时间 |
| `approval.resolved` | 审批 ID、decision 和 actor |
| `report.changed` | `report_id`、`subject_kind`，要求协商 `reports.v1` |
| `delegation.changed` | `delegation_id`、`version`，要求协商 `delegations.v1` |
| `remote_run.changed` | `run_id`, `hand_id`, `tool`, `status`, `duration_ms` |
| `hand.connected` | `hand_id`, `hostname`, `os`, `arch` |
| `hand.disconnected` | `hand_id` |

内部 LLM 原始请求仍不得投递给 Face。工具参数和结果按连接详情模式投影：summary 不含原文；transparent 默认展示未标记字段，并可能展示和记录用户自己传入的秘密。只有 schema 或中央高置信规则会执行 mask/hide/preview，扫描器只告警。详见 [`tool-visibility.md`](tool-visibility.md)。

## 审批生命周期

审批由进程级 Broker 表示为可异步裁决的 conversation 对象；REPL 和 Face 共用同一个 Broker：

```go
type ApprovalRequest struct {
	ApprovalID     string    `json:"approval_id"`
	ConversationID string    `json:"conversation_id"`
	RequestID      string    `json:"request_id"`
	RunID          string    `json:"run_id,omitempty"`
	Tool           string    `json:"tool"`
	Reason         string    `json:"reason"`
	ArgsDigest     string    `json:"args_digest"`
	ExpiresAt      time.Time `json:"expires_at"`
}
```

Face 裁决：

```go
type FaceApprovalResolve struct {
	RequestID  string `json:"request_id"`
	ApprovalID string `json:"approval_id"`
	Decision   string `json:"decision"`
	Reason     string `json:"reason,omitempty"`
}
```

decision 取值：

```text
allow_once
deny_once
allow_session
deny_session
```

约束：

- 只有 `face:approve` identity 可以裁决。
- 首个合法裁决生效，后续裁决返回 `request_conflict`。
- 过期审批返回 `approval_expired`。
- 结果写入审计并包含 Face identity。
- 审计只保存 tool、reason、参数摘要、identity、decision 和时间；不保存原始工具参数。reason 最多 1024 UTF-8 字节。
- session 级决定只能影响所属 conversation。
- Hand 仍验证 Approval 摘要并保留最终守门权。

## Run 查询与取消

```go
type FaceRunGet struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	RunID          string `json:"run_id"`
}

type FaceRunCancel struct {
	RequestID      string `json:"request_id"`
	ConversationID string `json:"conversation_id"`
	RunID          string `json:"run_id"`
	Reason         string `json:"reason,omitempty"`
}
```

Face Gateway 必须验证 run 属于该 identity 可访问的 conversation。取消只能通过 RemoteRun Authority 发起。

后台任务取消通过 `face.task.cancel` 发起，同时要求 `face:tasks:read` 与 `face:tasks:cancel`。Gateway 校验会话归属后通过 TaskService 请求取消并回查。`cancelled` 对应 Hand 已提交的取消终态，`already_done` 对应 Hand 已提交的其他终态。成功的 `face.result.data` 返回取消 outcome 与脱敏 task 快照，无法确认时保留待对账状态。

## Mind 与 Hand 的版本兼容和部署

Gateway 握手版本与 Hand 的业务消息各自演化。`6e709f9` 引入的 Gateway v3 仍是当前握手基线。Hand 采用严格 JSON 解码，业务兼容由部署版本决定。同样通过 v3 握手的构建仍可能使用不同的 RPC 消息。 [Gateway 握手](gateway-handshake-v3.md) [兼容规划](super-agent-roadmap.md#独立发布项与兼容性)

| 使用范围 | 源码最低基线 |
| --- | --- |
| 接收当前 Hand 的前台 RPC 终态 | Mind 从 `6b3b7a7` 起可解码 `RPCResult.blocks`。Hand 从 `0c7c68b` 起随有结构化结果的前台调用发送该字段 |
| 通过 Face 读取结构化结果和后台任务结果 | Mind 从 `5839d1c` 起处理结构化输出和 `task_result_resp`，Hand 从 `0c7c68b` 起提供保留的后台结果。证据能否读取仍取决于任务接纳模式、当前权限和 Hand 的留存状态 |
| 当前工作区路径补全与设备契约复核 | Hand 须能返回匹配注册工作区的 `hand_info_resp` 和动态工具 schema。补全要求 `32d966b` 引入的 `list_files` 工作区限制与结构化返回。Mind 在派发前复核原认证连接、工作区和工具定义 |
| 后台任务目录独占、持久取消确认及可靠报告 | 使用已纳入 A5/A6 的 Hand 构建和支持 B 阶段报告的 Mind。上述提交提供协议基线，完整恢复语义以对应阶段的验收结果为准 |

早于 `6b3b7a7` 的 v3 Mind 会拒绝带 `blocks` 的前台终态并最终超时，此时 Hand 可能已完成文件修改。早于 `0c7c68b` 的 Hand 对结构化任务结果查询可能超时。确认部署组合时应核对实际二进制来源。 [RPC 定义](../modules/gateway-core/protocol/rpc.go) [设备契约](../modules/half-pi-mind/internal/remoteexec/device_binding.go) [A 阶段验收](super-agent-phase-a.md#阶段验收) [B 阶段验收](super-agent-phase-b.md#阶段验收与发布)

1. 切换前暂停新派发并让在途操作收束。若仍有 v1/v2 节点，按 Gateway v3 切换流程停机升级。
2. 先升级 Mind，再分批升级 Hand。先确认 Mind 已能处理结构化终态，再把会返回 `blocks` 的 Hand 接入。逐台确认注册、动态工作区与工具定义、前台调用和终态、后台状态查询，以及需要的结构化结果。
3. 升级到 A5 时，先停止同一 `tasks.dir` 的旧进程，再以原有目录启动新 Hand。Hand 进程重启后把遗留非终态任务收束为 `lost`，仍待执行的工作需要重新判断后发起。
4. 回退 Mind 时按对应阶段的回退流程备份数据库，再确认目标构建和库的兼容性。若目标 Mind 早于 `6b3b7a7`，先停止会发送 `blocks` 的 Hand，恢复已验证的组合后再开放派发。升级或回退期间发生超时的操作，先查询 Run 或 Task 及其证据，再决定是否重试。

Linux 真实进程测试使用当前 Face，分别验证了当前 Mind 与 D5 Hand、D5 Mind 与当前 Hand。两种组合均通过远程文件写入及终态查询、前台取消、后台任务状态及日志、后台报告及恢复、无模型路径补全。 [进程执行用例](../modules/half-pi-mind/e2e/face_e2e_test.go) [后台报告用例](../modules/half-pi-mind/e2e/phase_b_reports_test.go) [路径补全用例](../modules/half-pi-mind/e2e/phase_c_device_test.go)

## 顺序、背压与断线

### 顺序

每个 Face 连接只有一个出站发送循环。其他 goroutine 只向有界队列写入，不直接并发写 WebSocket。

保证：

- accepted、相关事件和 result 按产生顺序发送。
- 每个活跃 Chat 的终态向已登记的连接各投递一次。主动查询与重放可重新取得原终态。
- 同一 run 的状态不会在该连接上倒退。

不保证不同 conversation 间的全局业务顺序，也不保证断线前最后一条未确认写入一定被客户端收到。

### 背压

- 每个连接使用有界分级队列：可靠消息最多 256 项/8 MiB，transient 最多 128 项/512 KiB。
- command response、审批、终态事件和 `face.chat.stream.end` 不可静默丢弃；入队前可驱逐 transient。
- `face.chat.delta` 和 `face.run.progress` 队列满时只丢自身，客户端通过源 `seq` 检测缺口。
- 可靠消息仍无法入队时关闭慢连接，由客户端通过 snapshot、stream.get 或 messages 恢复。
- 慢 Face 不得阻塞 Chat、Authority 或其他 Face。

### 断线恢复

Face 重新认证并恢复 capability 和订阅后，以快照的 `pending_chats` 对账活跃 Chat，再用 `face.chat.stream.get` 补齐需要显示的暂存文本。命令进度通过原 Chat 回执查询。断线期间的瞬时数据可能已过期，已提交的消息可从历史分页读取。

## 幂等与并发

Mind 在接纳 Chat 前以 `(principal_id, request_id)` 持久保存会话和请求摘要。同键同摘要的活跃请求可取得 `accepted`，并为当前连接登记终态投递。已提交终态在 10 分钟内可重放。摘要不匹配返回 `request_conflict`。详细结果到期后，持久绑定继续阻止原请求重新执行。Cancel 的近期重放与审批的首个裁决仍使用各自的幂等机制。

显式协商 `chat_receipts.v1` 后，发起方可通过 `face.chat.receipt.get` 提交查询自己的 `request_id`、`conversation_id` 和原 Chat 的 `target_request_id`。查询要求当前身份拥有 `face:chat` 且可访问该会话。`face.result.data.state` 有六种取值。

| 状态 | 含义 |
| --- | --- |
| `active` | Mind 仍在执行，持有原请求的客户端可原样重放以接收终态 |
| `interrupted` | 已接纳，重启后原执行的结果待确认。旧版仅保存了中断回复检查点时也返回此状态 |
| `history_committed` | `history_seq` 指向已提交的最终消息，命令终态待确认 |
| `terminal` | `result` 携带原 Chat 的已提交终态。过大的正文可依 `history_seq` 从历史读取有界预览 |
| `expired` | 详细回执已过期，原请求仍保有去重绑定 |
| `unknown` | 当前主体和会话没有可查回执 |

客户端应保留未确认发件的输入，无法确认时由用户显式发起新请求。升级前历史可从会话读取，其执行状态由可用的历史证据确认。

Mind 在同一事务中保存中断的助手回复与 `cancelled` 回执。协商 `chat_abort_retention.v1` 后，快照和历史分页中的中断助手消息带有 `aborted: true`。其他 Face 仍可读取已保存的部分正文。

多个 Face 可以订阅同一 conversation。一个 Face 发起的 Chat 和 run 状态应推送给所有有权限订阅者。Face 断开默认不取消已经接受的 Chat。

## Headless Agent Face

Headless Agent Face 用于其他 Agent 和自动化测试，至少支持两种模式。

### 用户行为模式

通过 `face.chat` 提交自然语言，观察模型是否理解任务、选择正确 Hand、使用正确工具、触发必要审批并得到正确结果。

### 确定性基础设施模式

系统测试不依赖真实模型。Alpha 应提供 Scripted LLM 或 fixture provider，按脚本返回固定 tool calls，确定性验证 Face → Mind → Hand → Mind → Face 链路。

若后续增加 `face.tool.execute`，它必须复用 LLM 工具调用的 Approval、registry 和审计链路。不得提供以下旁路：

- 跳过 Face 鉴权。
- 直接修改 Session Actor 状态。
- 直接向 Hand 发送未经 Authority 管理的 RPC。
- 跳过 Approval digest。
- 仅在测试构建中使用另一套消息语义。

### 机器输出

- stdout 只输出 JSONL 协议消息。
- 日志写 stderr。
- 每条输出独占一行。
- 以成功注册响应作为 ready 条件，或输出明确 ready marker。
- 进程非零退出表示连接或协议失败；被测任务失败通过 `face.result.status` 表达。

## 最小端到端场景

### 跨 Face 恢复

```text
Face A 打开 conversation
  → 发送 Chat 并收到回答
  → Face A 断开
  → Face B 获取同一 conversation snapshot
  → 历史包含该轮对话
```

### 远程执行成功

```text
Face 发起 Chat
  → Scripted LLM 调用 list_hands/get_hand_info/use_hand
  → Hand accepted/running/succeeded
  → Face 收到有序 remote_run.changed
  → Face 收到唯一 chat result
  → SQLite 存在消息和 run 审计
```

### 审批

```text
Chat 请求敏感工具
  → Face 收到 approval.requested
  → 无 approve scope 的 Face 被拒绝
  → 有 approve scope 的 Face allow_once
  → Hand 验证摘要后执行
  → 审计记录审批 identity 和结果
```

### 取消

```text
Face 发起长任务
  → run 进入 running
  → Face 发送 face.run.cancel
  → Authority 发送 rpc_cancel
  → run 收敛为 cancelled
  → Face 收到唯一终态
```

### 断线恢复

```text
Face 在任务 running 时断开
  → Hand 继续执行并到达终态
  → Face 重连获取 snapshot
  → snapshot 显示正确终态
```

### 幂等

```text
Face 重复发送相同 request_id 和 payload
  → 只启动一次 Chat 或远程副作用
  → 返回同一 accepted 或 result
  → 相同 request_id 不同 payload 返回 request_conflict
```

## 测试要求

### 协议单测

- 所有 payload 可无损 JSON 编解码。
- 必填字段、枚举和错误码有验证测试。
- 连接 session 与 conversation ID 不混用。
- `request_id` 幂等和冲突行为确定。

### Face Gateway 单测

- Face/Hand 鉴权路径隔离。
- scope 校验和 conversation 过滤。
- 有序出站队列。
- 慢客户端断开且不阻塞其他客户端。
- 断开后订阅和 waiter 被清理。

### 多入口 race 测试

- 两个 Face 同时访问同一 conversation。
- 不同 conversation 并发 Chat 不串历史。
- 多 Face 同时裁决一个 approval 只有一个成功。
- Face 切换 conversation 与 Hand result 同时发生时，run 仍归属原 conversation。

### 进程级端到端测试

2026-07-19 已落地于 `modules/half-pi-mind/e2e/`，并纳入 Mind race 测试与全仓 `make test`。

- 使用临时目录和端口启动真实 Mind、Hand、Headless Face 和终端 REPL Face。
- 使用 Scripted LLM，不调用真实模型。
- 等待结构化 registered/ready 消息，不使用固定 sleep。
- 验证 SQLite、最终响应和远程进程退出。
- 所有 Go 测试使用 `-race -count=1`。

### 真实模型 Eval

真实模型 Eval 与确定性系统测试分开，建议统计任务完成率、Hand 选择率、工具参数正确率、不必要调用数、审批触发率、耗时和 token 用量。真实模型不要求固定轨迹，只要求满足成功条件和安全约束。

## Alpha 实施顺序

### F0：协议与身份

- 增加 Face typed payload 和验证函数。
- 区分 Face token 与 Hand token。
- 定义 scope 和错误码。

验收：Face 独立鉴权，Hand token 不能获得 Face 权限。

### F1：Face Gateway 与快照

2026-07-18 已完成。

- 服务模式初始化 Session Actor/Core 工厂。
- 实现 conversation list/create/snapshot。
- 实现订阅和每连接有序队列。
- 投影关键结构化事件。

验收：两个 Headless Face 可读取同一 conversation，重连后通过快照恢复。

### F2：Chat 闭环

2026-07-18 已完成。

- 实现 chat、accepted、result 和 cancel。
- 管理 `request_id -> context/status/result`。
- 实现同一 conversation 的 busy 语义。
- 增加 Scripted LLM。

验收：Headless Face 可确定性驱动完整工具循环，每个 Chat 只有一个终态。

### F3：审批与 run 同步

2026-07-19 已完成。

- 将阻塞式 Approver 升级为 conversation 级审批对象。
- 实现 approval requested/resolve。
- 完成 run cancel、审批关联和更完整的 run 同步；run get 与结构化 run 事件已在 F1 落地。
- 审计 Face identity。

验收：Face 可完成敏感远程执行审批，越权、过期和重复裁决均被拒绝。

### F4：进程级 E2E 与首个 UI

2026-07-19 已完成。

- 实现 Headless Agent Face JSONL 客户端。
- 增加真实二进制进程级测试。
- 在同一协议上实现首个 Web 或 TUI Face。
- 补充断线、慢客户端和 race 测试。

验收：人类 Face 和 Headless Face 对同一 conversation 观察到一致状态，不存在测试专用旁路。

### F5：流式传输与稳定历史

2026-07-20 已完成。

- 实现三个真实 Provider 的 SSE 归一化、同步 fallback 和多轮 response 边界。
- 实现多 Face Chat delta、可靠 stream end、活动流恢复与最终 result 校正。
- 实现 foreground run progress、独立输出 scope 和 reliable/transient 出站调度。
- 消息存储改为 append-only，增加 request binding 和稳定 seq 分页。
- 真实进程 E2E 覆盖双 Face、发起端断线、工具循环、run progress、stream.get 和 messages。

### F6：Face 模型管理与 Thinking 协议（`models.v1` / `chat_thinking.v1`）

2026-12-08 已完成。

- **能力与权限**：新增 opt-in 特性 `models.v1`、`chat_thinking.v1`，以及管理权限 `face:models:manage` 与冲突错误码 `conflict`。
- **Write-Only API Key 凭据隔离**：
  - 新增命令 `face.model.list`、`face.provider.upsert`、`face.provider.delete`、`face.provider.test`、`face.model.upsert`、`face.model.delete`、`face.model.default.set` 与 `face.conversation.settings.set`。
  - Provider 密钥仅单向写入 Mind SQLite（`llm_providers`），响应视图只公开 `api_key_set` 布尔值，绝不回传明文或前缀；变更 Provider `base_url` 源站时必须重新提供或显式清除已存密钥。
  - 所有配置变更经 `llm.Catalog` 热生效，无需重启 Mind；Mind 支持在零模型/零密钥状态下启动服务，交由 Face 侧按需配置。
- **会话级模型与思考参数**：`ConversationSnapshot` 与 `sessions` 持久化 `model_id`、`reasoning_effort`（`"" | "none" | "low" | "medium" | "high" | "xhigh" | "max"`）与 `context_window`（`<= model.context_window`）；`FaceModelView` / `FaceModelUpsert` 同时支持 `default_reasoning_effort` 与自定义 `context_window_options` 档位（主流提供方内置官方预设，自定义模型可自由设定可选档位），供用户在聊天界面按会话动态切换。
- **Thinking 流式与历史协议（`chat_thinking.v1`）**：
  - `FaceChatDelta` 新增可选 `kind`（`"" | "text" | "thinking"`），`thinking` 通道拥有独立字节偏移与上限（单条 128 KiB、单 Chat 累计 512 KiB；协商 `chat_thinking.v1` 时 `limits.max_chat_stream_bytes` 扩展至 `2 MiB + 512 KiB`，`max_chat_stream_chunks` 扩展至 `4096`）。
  - `ChatStreamResponse` 新增可选 `thinking` 支持断线流恢复；`FaceMessage` 新增可选 `reasoning_content`（仅 `assistant` 角色有效，单条 128 KiB），在同轮工具调用回放思考内容、跨新用户轮次自动剥离。
- **工具循环与输出预算对齐**：取消默认硬编码的 10 步工具上限（`server.max_tool_steps = 0` 表示不限制，辅以连续 4 次相同工具+参数的 Doom-Loop 提示）；模型侧单工具内联上限提升至 `32 KiB`、单批 `128 KiB`、采用 UTF-8 Head+Tail 预览与同轮保留的 `8 KiB` `read_tool_output` 分页；透明 UI 工具输出与模型侧溢出截断完全解耦。

## Alpha 完成定义

- Web/TUI/Headless 中至少两个 Face 共用同一正式协议。
- Face 与 Hand 使用独立鉴权路径。
- Face 可创建、列出、打开和恢复 conversation。
- Chat 有 `request_id`、accepted、唯一终态和取消能力。
- 多 Face 可观察同一 conversation 的任务和 run 状态。
- 审批可结构化展示和裁决，并记录审批 identity。
- run 取消经过 RemoteRun Authority。
- 重连通过快照恢复，不依赖本地 Face 权威状态。
- 关键事件使用结构化 Data，不解析日志文本。
- Headless Agent Face 能运行确定性端到端场景。
- `make test` 在 race 模式下通过。

## Alpha 非目标

- 无限事件历史和任意游标回放。
- 多用户组织、完整 RBAC、SSO。
- 跨 Mind 联邦同步。
- 离线 Face 写入和冲突合并。
- 所有 IM 平台适配。
- 将 EventBus 改造成分布式消息队列。

这些能力不应阻塞首个跨设备闭环。
