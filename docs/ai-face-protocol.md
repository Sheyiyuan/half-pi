# AI Face 协议接入指南

## 状态

本文面向 Headless Agent Face、自动化客户端和其他 AI Agent。统一 wire protocol、独立凭据、四步挑战握手、强制加密、P1-P4 Face runtime、应用协议 revision 3 工具可见性、JSONL Headless 客户端和共用协议的全屏人类终端工作台已实现。当前可使用 capability、conversation/Hand/run/task 查询、快照、消息分页、订阅、可恢复 Chat 流、tool/run progress、Chat/cancel、异步审批和 run/task cancel。Headless 行为保持严格 JSONL；TUI 只消费相同的正式 `face.*` 协议，不存在 UI 专用旁路。工具详情和风险契约见 [`tool-visibility.md`](tool-visibility.md)。

v2 握手已在 WinBoat Windows 11 Pro AMD64 原生运行 gateway/Mind race 测试及 Mind/Hand/Face 进程链路，验证 encrypted `registered`、双 peer 在线、撤销断连和输出秘密扫描；Windows `386/amd64/arm64` 交叉编译同时通过。更新后的官方 `scripts/test-windows.ps1 -PrebuiltDir` 使用当前源码执行，11 组测试全部 PASS 且 stderr 为空。

架构和完整生命周期见 [`face-protocol.md`](face-protocol.md)。本文只说明客户端应依赖的正式协议契约。

## 接入原则

- AI Face 与人类 Face 使用相同的 `face.*` 消息，不存在测试后门。
- 所有消息由 `protocol.Envelope` 包装。
- `Envelope.SessionID` 是单次 WebSocket 连接的防重放标识。
- Face payload 使用 `conversation_id` 表示持久化对话，不得发送 `session_id`。
- `Envelope.MsgID` 标识一次传输，`request_id` 标识一次业务 command，两者不能互换。
- Face 不直接调用 Hand，也不自行裁决 run 终态；Chat、审批和取消由 Mind 权威处理。

## 鉴权假设

Face 注册使用 version 3 WebSocket 四步挑战握手，必须同时持有与 Hand 分离的 Face token 和 application key。第一步 `register` 只公开 protocol version、peer type、label 和客户端 X25519 ephemeral 公钥 `client_share`，不发送 token、application key 或设备信息；服务端据此从 Face 凭据表读取双秘密，并在 challenge 中回送自己的 `server_share`。客户端与服务端以 `token || application_key || ECDH(client_share, server_share)`、单次 challenge 和覆盖全部握手字段的完整 transcript 通过 HKDF-SHA-256 派生 proof、C→S、S→C 三把方向/用途隔离的 AES-128-GCM 密钥。ephemeral 私钥用后即弃，长期秘密事后泄露也无法解密此前录制的流量。Face proof 只加密 challenge 回显，禁止携带 HandInfo；`registered` 和后续全部业务 payload 强制加密。旧 v1/v2、携带秘密字段的注册帧，以及缺失或畸形的 share 一律 fail closed，不提供明文或旧握手兼容旁路。

连接成功后绑定认证时的稳定 principal ID。Gateway 按连接 label 解析不含秘密的 Face identity，并在每个 command 上重新校验 principal ID 与 scope，因此删除后同名重建凭据不会让旧连接继承新权限。

当前单用户 Alpha 采用以下访问模型：

- 有效 Face identity 默认可访问该 Mind 中全部 conversation。
- 写操作仍由 scope 控制。
- 默认 token 不包含 `face:approve`。
- Face token 不得注册为 Hand，Hand token 不得注册为 Face。

正式 scope：

| Scope | 能力 |
|---|---|
| `face:chat` | 发起和取消 Chat |
| `face:sessions:read` | 列出 conversation、读取快照 |
| `face:sessions:write` | 创建和重命名 conversation |
| `face:runs:read` | 查询远程执行 |
| `face:runs:cancel` | 取消远程执行 |
| `face:runs:output` | 订阅 foreground run stdout/stderr 增量 |
| `face:approve` | 裁决审批 |
| `face:hands:read` | 查看 Hand 和工具能力 |
| `face:tasks:read` | 查询后台任务和日志 |
| `face:tasks:cancel` | 取消后台任务；同时需要 `face:tasks:read` |

## 消息类型

AI Face 发送：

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

Mind 返回：

```text
face.accepted
face.result
face.error
face.snapshot
face.event
face.chat.delta
face.chat.stream.end
face.run.progress
```

客户端应使用 `protocol.ValidateFacePayload` 对收发测试夹具做严格结构验证。验证器拒绝未知字段、未知枚举、尾随 JSON 和在 Face payload 中出现的 `session_id`。权限、资源归属、幂等状态和审批是否过期属于运行时检查，不由协议验证器裁决。

## Command 生命周期

每个 command 必须带非空 `request_id`。当前 Chat 与 Chat cancel 按 `(Face principal, request_id)` 提供以下幂等语义；其他 command 的通用 registry 仍属于后续增强：

- 相同 ID 和相同 payload 返回已有 accepted 或最终结果，不重复副作用。
- 相同 ID 和不同 payload 返回 `request_conflict`。
- 已接受的异步操作先返回 `face.accepted`，完成后恰好返回一个 `face.result`。
- 鉴权、scope 或结构检查未通过时返回 `face.error`，不得先返回 accepted。

当前同步查询也先返回 `face.accepted`，随后返回一个 `face.result`；snapshot 返回 accepted 后跟一个 `face.snapshot`；subscribe 在安装过滤器后以 accepted 完成。`face.chat.delta` 与 `face.run.progress` 是可丢瞬时数据，`face.chat.stream.end` 是可靠屏障，它们都不替代最终 result/event。

Chat 示例 payload：

```json
{
  "request_id": "req-123",
  "conversation_id": "conv-1",
  "content": "在开发机上运行测试"
}
```

完整 envelope 示例：

```json
{
  "msg_id": "msg-1",
  "type": "face.chat",
  "session_id": "connection-session-1",
  "from": "agent-face-1",
  "to": "mind",
  "seq": 3,
  "payload": {
    "request_id": "req-123",
    "conversation_id": "conv-1",
    "content": "在开发机上运行测试"
  }
}
```

这里 envelope 的 `session_id` 合法；同名字段不得出现在 `payload`。

## 快照与订阅

AI Face 连接或重连后应以快照恢复，不把本地缓存视为权威：

```text
authenticate
  → face.subscribe
  → face.accepted(snapshot_version=N)
  → face.conversation.snapshot
  → face.snapshot(version>=N)
  → consume face.event
```

Gateway 必须先安装订阅再返回 accepted。`FaceEvent.EventSeq` 只在当前连接内递增；断线后不得用它推断遗漏状态，应重新获取 snapshot。

注册后先发送 `face.capabilities.get`。只有结果声明 `chat_stream.v1`、`chat_stream_resume.v1`、`run_progress.v1` 或 `message_pagination.v1` 后，客户端才使用对应消息；旧 Mind 返回 `invalid_request` 时继续使用原有非流式流程，不需要断开连接。

`face.subscribe.transient_types` 可包含 `chat.delta`、`chat.tool.progress` 和 `run.progress`。省略或传空数组表示不接收瞬时消息。`detail_mode` 选择 `transparent` 或 `summary`；observer 只能使用 summary。

活动 Chat 的恢复顺序：

```text
subscribe transient streams
  → accepted
  → conversation.snapshot
  → face.chat.stream.get for every pending Chat
  → install snapshot at last_seq=S
  → discard buffered seq<=S and append contiguous seq>S
```

delta 必须同时满足 Chat 内 `seq` 连续和当前 response 的 UTF-8 字节 `offset` 连续。遇到缺口时停止直接追加并重新执行 `stream.get`。完成后的长历史通过 `face.conversation.messages(before_seq, limit)` 向前分页，响应按 seq 升序，默认 100、最大 500，按响应字节预算进一步裁剪。

在 `face.capabilities.get.accept_features` 中请求 `history_pagination.v1` 和 `chat_receipts.v1`，并以响应中的交集为准。历史能力提供快照中的 `history.next_before_seq` 和 `history.tool_next_cursor`，工具历史可通过 `face.conversation.tool_history` 使用后一个游标独立读取。旧 Mind 继续使用既有消息分页。 [历史协议](face-protocol.md#会话快照与订阅)

拥有回执能力时，对未确认的原 Chat 先以 `face.chat.receipt.get` 查询状态。`active` 可携原 ID 和原载荷重放以登记终态接收，`terminal` 直接提供已提交的结果。`history_committed` 可按历史位置查询，状态未确认或回执能力缺失时应保留输入，等待用户决定是否发起新请求。`stream.end` 用于校正流状态。 [回执状态与幂等语义](face-protocol.md#幂等与并发)

协商 `chat_correlation.v1` 后，命令响应和已知回执中的可选 `chat_id` 用于关联共享流及历史。缺少该字段时使用原 Chat 的 `request_id`。查询和重放原命令仍使用原始 ID。 [Chat 命令协议](face-protocol.md#chat)

快照中的数组必须显式编码为空数组而不是 `null`：

- `messages`
- `pending_chats`
- `pending_approvals`
- `active_runs`

AI Face 只能依赖结构化 `data` 和稳定枚举，不得解析 `message` 展示文本。

## 跨设备报告恢复

协商 `reports.v1` 后，先订阅当前会话的 `report.changed`，再发送 `face.report.list` 获取最近的可见报告。用 `before` 向前查历史，用 `after` 补查更新。收到重复提示时可合并补查，通过 `report_id` 去重。按 `report.list` 校验响应中的 `face.result.data`，并在重连及权限变化时重新按会话查询。证据按 `evidence` 引用走各自的既有查询。连接较旧 Mind 时继续使用任务与审批接口。 [会话报告协议](face-protocol.md#会话报告)

## 单设备只读委派

请求 `delegations.v1`、`reports.v1` 和 `chat_correlation.v1`。确认 `delegations.v1` 后，可按用户明确授权把 `{"hand_id":"hand-a","task_ids":["task-id"]}` 放入 `face.chat` 的 `delegation` 字段。记录 `face.accepted.chat_id`。省略时沿用该 Chat 的 `request_id`。父 Chat 返回后可用 `face.delegation.list` 的 `parent_chat_id` 找回任务，包括接纳已提交但响应未收到的情况。

订阅 `delegation.changed` 并按 ID 与版本补查 `face.delegation.get`。获准的取消方使用 `face.delegation.cancel`，断线重试时沿用原请求 ID。再次查询状态以确认是 `cancelled`、已有结论或需要人工确认的 `interrupted`。在报告列表中，`task_status`、`task_result` 和 `task_log` 分别指向既有任务查询、结构化结果和日志接口。 [单设备只读委派协议](face-protocol.md#单设备只读委派)

需要处理委派审批时，再协商 `delegation_approvals.v1`。按审批事件或快照中的 `delegation`、`tool`、`args_digest` 和 `expires_at` 明示本次动作，只提交单次允许或拒绝。等待状态及终态随后可用 `face.delegation.get` 查询，重启后从委派终态和会话报告恢复。 [委派单次审批协议](face-protocol.md#委派的单次审批)

## 工具输出证据分页

协商 `tool_output.v1` 后，具备 `face:sessions:read` 和 `face:runs:output` 的 operator 可在透明模式用 `face.tool_output.list` 找到证据 ID，再用 `face.tool_output.read` 从 `offset=0` 开始读取。任务来源的证据还需 `face:tasks:read`，每页按当前权限检查。按挂起的列表或读取操作校验嵌套结果。读取时沿用返回的 `next_offset`，到达 `eof` 时停止。以 `digest` 验证已完整读回的脱敏 UTF-8 正文。 [工具输出证据协议](face-protocol.md#工具输出证据)

## 审批与远程执行

- `approval.requested` 提供 `approval_id`、conversation、Chat request、工具、参数摘要和过期时间。
- 只有 `face:approve` identity 可以发送 `face.approval.resolve`。
- 决策值为 `allow_once`、`deny_once`、`allow_session` 或 `deny_session`。
- session 级决策只影响所属 conversation。
- Face 看到的批准不取代 Hand 最终守门；Hand 仍验证 Approval digest。
- `face.run.cancel` 只能请求 Mind 的 RemoteRun Authority 取消，不得直接向 Hand 发送 `rpc_cancel`。
- `face.task.cancel` 同时需要 `face:tasks:read` 和 `face:tasks:cancel`，成功响应包含 Hand outcome 与对账后的 task 快照。
- 裁决 reason 最多 1024 UTF-8 字节；transparent 审批事件可携带与冻结调用绑定的展示投影，但审批审计和 run 审计仍不保存原始工具参数。

## 正式事件

当前协议冻结以下业务事件：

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

每种事件的 `data` 都有对应 Go DTO 和严格校验。summary 工具事件只暴露摘要；transparent 事件携带版本化参数/结果投影，未标记字段默认可见且秘密扫描只告警。内部 debug 日志不属于正式事件流。

## JSONL 客户端约定

`half-pi-face --mode headless` 已实现以下约定：

- stdin 每行一个 command JSON 对象。
- stdout 每行一个正式协议消息，不能混入日志。
- stderr 输出连接和诊断日志。
- 完成注册后首先输出已解密的正式 `registered` envelope，作为结构化 ready 状态。
- 连接或协议失败使用非零进程退出码。
- 任务失败通过 `face.result.status` 和稳定错误码表达，不因普通任务失败退出客户端进程。

stdin command 使用尚未 stamp 的 `protocol.Envelope`；客户端负责生成缺省 `msg_id`，并填充、绑定和加密连接字段：

```json
{"type":"face.conversation.list","payload":{"request_id":"req-list-1"}}
```

调用方可以显式提供 `msg_id`，但不得提供 `session_id`、`from`、`to` 或 `seq`。客户端会在发送前调用正式 payload 验证器，并拒绝服务端消息类型、未知字段和超限输入。stdout 返回的 envelope 已解密但保留 Mind 签发的连接字段，可直接按 `type` 和 typed payload 解码。

默认配置位于 `~/.half-pi/face/config.toml`，权限在 Unix 上收紧为目录 `0700`、文件 `0600`。凭据也可通过 `FACE_TOKEN`、`HALF_PI_FACE_APPLICATION_KEY`、`HALF_PI_FACE_ID` 和 `HALF_PI_FACE_SERVER` 注入。跨设备地址可以使用 `ws://` 或 `wss://`；Half-Pi 始终执行应用层双向鉴权、方向隔离密钥派生和 Envelope 加密，TLS/WSS 由反向代理等部署层按需提供。

## 安全要求

- 所有 Face 连接必须完成应用层四步鉴权和加密；禁止增加远程明文兼容旁路。
- token 不得进入日志、事件或 `face.result.data`。
- AI Face 默认使用最小 scope；执行审批测试时使用独立身份和隔离 Hand。
- 不发送模型内部请求。工具参数和结果必须遵守订阅协商的 transparent/summary 投影，不得把 summary 当作可恢复原文。
- 客户端必须限制消息和本地缓存大小，不能把事件流当作无限历史。
- summary 客户端诊断只记录稳定类型、序号、长度、digest 和缺口状态。transparent 客户端若记录工具详情，必须把日志视为可能包含用户秘密的数据并明确控制位置与保留期。

## 验收状态与后续清单

异步审批 Broker、run/task cancel 和 Face identity 审计已作为 P3 runtime 基线完成。2026-07-20 的真实进程 E2E 使用动态端口、临时 HOME/SQLite/工作目录和带 delta 的 Scripted LLM，验证同 principal replay/conflict、双 Face 流、发起端断线、stream.get、消息分页、foreground progress、run-bound 审批、远程取消、后台 task 对账、终端 REPL 与 SQLite 脱敏审计。

后续协议增强项是 conversation 写命令等非 Chat command 的通用幂等 registry。

以上运行时能力全部复用当前 wire protocol，不新增 AI 专用消息语义。
