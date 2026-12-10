# Super-agent A 阶段落地计划

A 阶段交付三项恢复能力。Face 能打开长会话并按当前权限翻阅历史。发起 Chat 的 Face 断线后能查询原请求，Mind 重启后也能说明请求已到达哪一步。Hand 的任务查询与取消确认以已提交的任务终态为准。这些能力支撑 B 阶段的跨设备结果报告。 [Super-agent 路线图](super-agent-roadmap.md#a--恢复基础)

## 合并顺序

| 工作线 | 首批 PR | 后续 PR | 可验收的结果 |
| --- | --- | --- | --- |
| Face 历史 | A1 统一历史投影 | A2 快照与分页预算 | 长会话可打开，历史详情符合权限 |
| Chat 恢复 | A3 持久化请求回执 | A4 重连接收终态 | 原请求可查，重连或重启后最多接纳一次 |
| Hand 任务 | A5 任务目录进程锁 | A6 原子提交与取消对账 | 同一目录只有一个写入进程，终态与取消确认一致 |

三条线可以并行开工，各自先合并首批 PR。A2 和 A4 都会更新 TUI 的快照处理，A2 负责历史数据、展示和游标，A4 负责 `PendingChats` 与发件状态。两项都合并后跑一次重连集成测试。B 阶段首发验收依赖 A2 和 A6，D1 的委派接纳依赖 A4。

## A1 统一 Face 历史投影

当前快照与消息分页直接投影 `Message.Content`。模型历史中的 `role=tool` 正文也会进入这个字段。已有工具展示记录的访问规则可以作为 Face 历史的统一规则。 [快照投影](../modules/half-pi-mind/internal/facegateway/projection.go) [消息分页](../modules/half-pi-mind/internal/facegateway/commands.go) [工具可见性](tool-visibility.md)

- 快照与消息页统一使用 Face 历史投影，输入包括当前凭据、连接详情模式和已冻结的工具展示记录。普通消息保留既有内容。`role=tool` 的消息条目保留序号、工具调用标识和安全摘要，结构化参数与结果经 `tool_history` 展示。仅当前身份、连接和调用接纳时的模式都允许透明展示时返回版本化详情。旧消息和缺失展示记录的调用使用固定摘要。
- 历史中的工具消息和工具展示记录拥有各自的存储标识。TUI 按稳定工具记录键合并卡片，取消按同一请求中第几条工具消息配第几个卡片的定位方式。重连或权限降级后，用当前投影覆盖缓存并清理旧详情。模型读取原有会话历史的路径沿用当前权限。
- 验收时用同一会话覆盖 observer、operator summary、operator transparent，以及两种接纳模式。检查快照、往前翻页和重连后的实际报文。旧库、缺失记录和详情降级用例植入可识别的原始工具正文，验证它只从授权的展示投影出现。 [工具记录存储](../modules/half-pi-mind/internal/store/tool_display.go) [TUI 历史渲染](../modules/half-pi-face/internal/tui/view.go)

## A2 给快照与分页设置字节预算

目前快照全量读取消息与工具展示记录，消息分页只限制条数。快照改为加载会话状态、近期消息和少量近期工具记录，历史按需分页。 [消息存储](../modules/half-pi-mind/internal/store/message.go) [传输上限](../modules/gateway-core/wss/crypto.go)

- 批量查询使用 SQL 行数上限和索引。消息沿 `before_seq` 向前查，保留按字节预算装得下的最新连续后缀，以实际返回的最小序号推进游标。`has_more` 同时反映数据库剩余记录和本页裁剪。工具历史独立分页，用 `(created_at, ordinal, request_id)` 提供稳定排序和严格边界，游标绑定会话，查询时重新授权。
- 以最终序列化的 `face.snapshot` 或 `face.result` 明文字节数计费，包含包装字段、JSON 转义和游标。建议以 4 MiB 为首版预算，先保留审批、进行中 Chat、活跃 run 和受限任务摘要，剩余空间用于历史。发送前校验 7 MiB 传输硬上限。单条超预算时保留稳定键及位置，工具记录退回元数据，普通消息返回合法 UTF-8 预览。状态本身仍超限时返回当前协议可解码的结构化错误，让同一连接可以继续发出查询。
- 新快照游标字段和工具历史查询使用 `face.capabilities.get` 显式协商。旧 Face 收到原 v4 结构和有界窗口，通过最早返回的消息序号继续分页。新 Face 连接旧 Mind 时使用既有快照和消息分页路径。TUI 合并消息与工具页时使用各自的排序键和游标。
- 验收覆盖长会话、大量工具记录、同时间戳、Unicode、JSON 转义和单条超预算。遍历两类分页的全部记录，比较稳定键集合及顺序。用真实加密连接检查响应字节数、超限后的后续查询，以及旧 Face 与新 Mind、新 Face 与旧 Mind 的组合。 [Face 命令入口](../modules/half-pi-mind/internal/facegateway/commands.go) [Face 协议校验](../modules/gateway-core/protocol/face_validate.go)

## A3 持久化 Chat 请求回执

当前请求表只在进程内保留，且 Core 提交最终消息早于 Gateway 决定并发送命令终态。持久回执需要分别记录接纳、历史提交和终态提交。 [请求登记](../modules/half-pi-mind/internal/facegateway/chat_registry.go) [Core 写入最终消息](../modules/half-pi-mind/internal/agentcore/chat.go)

- Mind Store 增量创建回执表，唯一键为 `(principal_id, request_id)`，绑定会话、规范化请求摘要、状态和时间。先校验当前权限，再检查已有绑定，然后取得 Actor lease 并提交唯一回执。回执提交后才发 `accepted` 和启动 Chat，发送失败或断线保留绑定和执行资格。首次提交失败则释放 lease。相同摘要复用已有回执，相同键绑定不同摘要返回 `request_conflict`。
- 最终 assistant 消息与回执的历史检查点在同一 SQLite 事务提交，检查点记录受主体绑定的消息序号。Gateway 按既有取消仲裁提交唯一终态，再发布终态事件和结果。终态提交失败时允许查询已提交的检查点，执行状态保持待对账。回执引用已持久化的正文或保存有界终态信息。旧消息只带 `request_id`，旧库升级从迁移后首次接纳起记录回执。
- Mind 启动时恢复两类未完成回执。只有接纳记录时显示执行状态待对账。最终历史已提交、命令终态尚未确认时返回历史引用和待确认状态。已提交终态可以直接查询或重放。详细回执可按保留期过期，轻量键和摘要绑定继续保留以阻止旧请求再次接纳。回执状态通过协商后的只读操作查询，重新校验 Chat scope、当前 principal 和会话归属，返回明确的过期或未知状态。
- 在接纳事务中固定会话内唯一的 Chat 关联 ID，供共享流、消息历史、工具记录和 TUI 使用。命令响应和回执绑定主体与原始请求 ID。同会话已有同名请求时由 Mind 分配另一个 ID，协商 `chat_correlation.v1` 后将该 ID 交给发起方。
- 验收覆盖并发同键、同会话跨主体同 ID、摘要冲突和存储错误。同 ID 用例核对各主体的回执、独立工具卡片和流恢复。用真实进程分别在接纳提交后、最终历史提交后、终态提交但尚未送达时重启，检查对应回执状态，并以 Scripted Provider 调用次数或工具副作用计数验证同一原请求最多接纳一次。 [会话写入](../modules/half-pi-mind/internal/agentcore/session.go) [终态路由](../modules/half-pi-mind/internal/facegateway/chat.go)

## A4 修正 Chat 重连与终态投递

目前命令终态只发给原始连接。TUI 快照会添加进行中的 Chat，却可能留住离线期间已结束的 Chat。 [终态路由](../modules/half-pi-mind/internal/facegateway/chat.go) [TUI 快照处理](../modules/half-pi-face/internal/tui/reducer.go)

- 活跃请求收到同一凭据和摘要的重放时，服务端在同一临界区判断状态并登记当前连接为终态等待者，保证本连接的 `accepted` 在终态结果之前。终态提交时冻结等待者集合，每个连接只登记一次。断连移除等待者，终态投递时复核连接身份与权限。慢连接继续走既有队列隔离，掉线后可再次查询回执。
- TUI 安装快照时用权威 `PendingChats` 对账订阅中的活跃 Chat。对本地未确认发件先查回执，活跃时用原 ID 和原载荷登记等待，已有终态时收敛本地状态。过期、未知或服务端缺少回执能力时，保留输入并显示待确认，用户可显式发起新请求。流缺口继续由 `stream.get` 恢复，命令终态由等待者或回执确认。
- 验收覆盖模型执行中重连、完成和登记同时发生、断连及权限撤销后的等待者清理，以及多 Face 的无工具 Chat。一台 Face 离线期间，另一台发起的无工具 Chat 结束，前一台重连后应能继续发送。过期和未知回执应有可见提示，用户文本应可恢复。 [TUI 请求处理](../modules/half-pi-face/internal/tui/requests.go) [加密 Face 进程用例](../modules/half-pi-mind/e2e/face_e2e_test.go)

## A5 为 Hand 任务目录建立独占所有权

Hand 的任务管理器在初始化时会迁移 SQLite、把遗留任务标为 `lost` 并清理文件。锁由任务管理器持有，覆盖这些写入及其后续生命周期。 [Hand 任务管理器](../modules/half-pi-hand/internal/taskmanager/manager.go) [Mind 状态锁](../modules/half-pi-mind/internal/statelock)

- 按实际 `tasks.dir` 锁定同一个目录内的固定文件。相对路径、绝对路径和父目录别名都归到同一个锁，继续校验任务目录末级和锁文件。使用 build tags 实现 Unix `flock` 与 Windows `LockFileEx`。Windows 锁文件沿用当前用户 SID 与 SYSTEM 的访问约束。实现放在 Hand 模块，复用 Hand 已间接使用的 `x/sys`。
- 锁先于数据库打开、迁移和恢复取得。正常关闭按任务与清理协程、SQLite、目录锁的顺序释放。关闭达到等待上限时把锁保留到异步清理真正结束，进程退出则由 OS 释放。上线前先停止该目录的旧版 Hand，再启动启用目录锁的版本。
- 验收使用两个真实进程指向同一目录，第二个在写入恢复状态前明确失败，首个的任务继续并提交结果。分别验证不同目录并行、路径别名、正常退出接管和强制退出后遗留任务恢复。原生验收覆盖 Linux、Windows 和 macOS。 [Hand 启动入口](../modules/half-pi-hand/cmd/half-pi-hand/main.go) [现有 Windows 验收脚本](../scripts/test-windows.ps1)

## A6 原子提交 Hand 终态并复核取消确认

Hand 目前分开写入结果与状态，取消也可能在任务协程退出后直接回复 `cancelled`。将持久状态作为查询和取消确认的共同依据。 [任务状态与取消](../modules/half-pi-hand/internal/taskmanager/manager.go) [结构化结果](../modules/half-pi-hand/internal/taskmanager/result.go)

- 预先投影、校验和序列化结果，在 750 毫秒预算内对同一份冻结终态执行条件写入与退避重试。状态、完成时间和结构化结果同步提交，证据不可用时写入原因并保留真实执行终态。预算耗尽后记录错误，保留已提交的状态供查询，进程重启时按遗留任务处理。结果查询只读取已提交终态的结果。启动恢复和关闭超时写入 `lost` 时清理旧库可能遗留的半写结果。
- 排队取消经同一条件写入落库。运行中取消等待后复读持久状态。已提交 `cancelled` 才确认取消，其他已提交终态返回 `already_done`，仍在运行或读写失败时表达未确认。Mind `TaskService` 同时校验 `cancelled` 与 `already_done` 的状态依据，超时、离线和无法复核时保留待对账状态。沿用当前 Hand 报文字段和状态枚举。
- 验收覆盖排队取消的零执行、完成与取消竞态、超时、重复取消、断线和重启。注入持续 SQLite 写入故障，确认状态和结果保持原样，取消继续待确认。注入一次性故障，确认同一 Hand 进程在恢复写入后只执行一次工具、提交一个终态，Mind 只生成一份报告。另测结果投影失败时的真实执行状态及证据不可用原因。 [Mind TaskService](../modules/half-pi-mind/internal/remoteexec/task_service.go) [Hand 任务协议](../modules/gateway-core/protocol/task.go)

## 阶段验收

Linux 已通过五个模块的 `make test`，覆盖加密历史分页、Chat 重启的三个提交节点、活跃 Chat 重连和真实 Hand 进程争用。Windows amd64 与 macOS arm64 的 Hand 任务管理器测试已交叉编译。Go CI 的 `task-directory-lock` 作业验证 Windows 与 macOS 上的目录锁和强制退出恢复。两平台的真实 Hand CLI 争用和原任务继续完成场景单独记录为原生发布验收。 [Go 工作流](../.github/workflows/go.yml)

- 各 PR 对受影响模块运行 `go test -race -count=1 ./...` 和 `go vet ./...`。阶段合并后运行 `make test`，并在现有真实进程用例中串起长会话分页、原 Chat 回执和远程任务终态读取。Chat 重启和 Hand 竞争分别由进程级用例覆盖。 [测试入口](../Makefile) [真实进程用例](../modules/half-pi-mind/e2e/face_e2e_test.go)
- 验证旧 SQLite 升级、Face 新旧组合和任务目录锁的三平台原生用例。新 Mind 对旧 Hand 可继续用现有接口复核取消，任务原子提交的验收以升级后的 Hand 为准。若需要回退 Mind，先暂停新 Chat 接纳并保留数据库，回退窗口内对未确认请求仅做状态检查或人工对账，升级回来的实例继续读取持久回执。
- 每个 PR 随行为更新对应正式协议或接入文档。A 阶段验收记录应包含协议组合、重启故障点、观察到的执行次数、最终状态和原生平台结果。报告持久化与跨设备报告展示在 B 阶段验收。 [Face 正式协议](face-protocol.md) [Headless 接入指南](ai-face-protocol.md) [B 阶段](super-agent-roadmap.md#b--可靠汇报)
