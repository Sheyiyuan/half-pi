# Super-agent B 阶段落地计划

B 阶段交付跨设备的可靠汇报。用户在一台 Face 发起远程构建并离开，Hand 完成后，Mind 在原会话保存一条结果报告。用户从另一台 Face 回到会话即可看到结论，按权限打开结果或日志。审批在无人值守时过期，或因 Mind 重启中断，也留下可查询的待处理报告。 [Super-agent 路线图](super-agent-roadmap.md#b--可靠汇报)

## 合并顺序

| 工作线 | 合并依赖 | 可验收结果 |
| --- | --- | --- |
| 任务终态与对账 | B1 → B2 → B3 | 任务结束后由 Mind 自动对账，原会话只增加一条结果报告 |
| Face 读取与展示 | B1 → B4 → B5 | 两台 Face 看到同一个报告 ID，可恢复历史并按权限查证据 |
| 审批过期与中断 | B1 → B6 | 超时或重启后能查到一条待处理报告，用户可发起新审批 |

B1 先确定存储、结果语义和分页排序。之后三条线并行。B4、B5 可先使用已持久化的测试报告，首发验收要以 B3 和 B6 的真实生产路径生成报告。按路线图，首发门槛是 **A2、A6、B3、B5、B6**。A5 的 Windows 和 macOS 原生目录锁继续走已有 CI 门禁。 [A 阶段验收记录](super-agent-phase-a.md#阶段验收)

## B1 定义并持久化会话报告

- Mind 增量创建 `conversation_reports`。首版主体有后台 `task` 和 `approval`，分别使用 `task_terminal` 和 `approval_action_required`。记录包含宿主生成的 `report_id`、会话 ID、主体类型和 ID、结论、结构化 `needs_action`、受控证据引用和时间。报告以 `(subject_kind, subject_id, report_kind)` 去重，用持久序号排序，按会话和允许的主体类型读取分页。重复写入返回原报告。
- 报告正文由安全字段和固定结果码组成。任务报告记录对应任务与可用的证据入口，读取证据时再查询当前状态。审批报告记录原审批和可关联的 Chat 或 run。原始参数、工作目录、日志和内部错误继续通过既有授权边界处理。报告记录可由多个 Face 独立查询。用户已读状态、连接事件序号和后续模型消费记录各自管理。
- 初始化与旧库升级使用相同 schema。迁移时已有有效结束时间的终态保留原有历史路径，包括后来标为 stale 的旧快照。旧的非终态与缺少权威结束时间的暂存终态继续对账，首次确认后可以生成报告。验收覆盖空库、旧库、重复写入、跨会话查询和按主体筛选后翻页。 [任务快照存储](../modules/half-pi-mind/internal/store/remote_task.go) [当前 Store 迁移](../modules/half-pi-mind/internal/store/store.go)

## B2 原子提交任务终态与报告

当前 `ApplyStartResult` 可能写入只有状态、缺少 `finished_at` 的暂存终态，而 `UpdateRemoteTask` 会锁定任一终态。这会挡住随后到达的不同权威状态。B2 在提交时显式校验终态来源。 [TaskService](../modules/half-pi-mind/internal/remoteexec/task_service.go) [当前任务更新条件](../modules/half-pi-mind/internal/store/remote_task.go)

| 输入 | Mind 的处理 |
| --- | --- |
| 已验证的 Hand 状态响应带合法终态和结束时间 | 提交 Hand 权威终态。`lost` 表示 Hand 确认任务遗失 |
| Mind 明确知道调用在派发前失败，或收到已验证的拒绝 | 提交 `start_not_admitted` 结论，注明来源为 Mind |
| 启动回复只有终态枚举，或出现超时、离线、未知任务 | 保留待对账状态，通过同一状态查询继续确认 |

- 把手动查询、取消后查询、明确的启动拒绝和 B3 后台对账汇入同一提交路径。Store 在一个 SQLite 事务内核对任务归属、当前状态和终态来源，允许权威响应纠正暂存终态，提交终态快照并插入唯一报告。后续状态只能补充元数据或更新对账标记。提交成功后才更新进程内保护索引并发出变化提示。
- 分开判断取消命令和任务执行结果。取消确认无法成立时，已单独验真的任务终态仍可提交并汇报，命令保持未确认。清理日志和结构化结果后，报告仍能显示已确认的终态和证据状态。验收覆盖启动结果与状态响应竞争、取消与查询并发、重复对账，以及 SQLite 写入故障注入后快照和报告一并回滚。 [启动分支](../modules/half-pi-mind/internal/executor/local/tool_use_hand.go) [Hand 证据留存](../modules/half-pi-hand/internal/taskmanager/manager.go)

## B3 启用有界后台对账

- Mind 启动、Hand 上线和定时扫描负责唤醒调度。Hub 的上线回调先于该连接读循环启动，回调只做非阻塞唤醒。扫描按设备和下一次应查询时间取有限批次，候选包含活动、stale 和缺少权威终态的已知任务。有可用槽位时，已扫描设备的最早到期任务会单独唤醒调度。成功查询以本次开始时间计算下次轮询，失败则从失败时开始退避。已确认终态退出常规候选。唤醒队列满时由定时扫描补查。 [对账调度](../modules/half-pi-mind/internal/remoteexec/task_reconcile.go) [Hand 连接回调](../modules/half-pi-mind/internal/dispatcher/dispatcher.go) [Hub 连接顺序](../modules/gateway-core/hub/hub.go)
- 后台查询复用 `TaskService.queryStatus` 和 B2 提交路径，绑定当前 Hand 连接并核对 request、task 和 tool。每个任务合并重复工作，与手动查询、取消共用任务级仲裁。后台任务等待锁和响应都占用同一时间预算，避免阻塞设备槽位。`Result` 遇到待对账快照时先做同一查询，再读取证据。离线、超时和暂时找不到任务进入退避，Hand 重连可提前唤醒。 [TaskService](../modules/half-pi-mind/internal/remoteexec/task_service.go)
- 建议首发压测从 5 秒扫描周期、2 秒查询预算、每 Hand 1 个和全局 4 个并发槽、每轮最多 32 个候选开始。以 4 台在线 Hand 各有一个待确认任务的固定负载测量，建议目标为任务在 Hand 提交到报告可查询的 P95 不超过 8 秒。记录实际负载和测量结果，按数据定版。另测饱和时的设备公平性、积压上限、在线唤醒和退避恢复。
- Linux 真实进程回归在四台在线 Hand 各有一个运行任务时，于对账后释放执行。单轮四个样本的报告可查询延迟为 4.897 至 4.956 秒，P95 为 4.956 秒。每台 Hand 执行一次，另一台 Face 可查询四条报告。 [四 Hand 用例](../modules/half-pi-mind/e2e/phase_b_reports_test.go)

## B4 开放 Face 报告查询和变更提示

- 建议用 `reports.v1` 显式协商 `face.report.list` 与 `report.changed`。基础 v4 快照沿用现有格式。事件只携报告 ID 与主体类型，用于提示拉取。新 Face 连接旧 Mind 时仍使用原有任务和审批入口。 [能力协商入口](../modules/half-pi-mind/internal/facegateway/commands.go) [Face 协议](face-protocol.md)
- 查询和通知共用归属与权限谓词。会话须当前可访问且具有 `face:sessions:read`。任务报告还要求 `face:tasks:read`，审批报告还要求 `face:approve`。先按当前可见主体过滤，再确定页边界、游标和是否还有更多。检查订阅目标及实际入队权限，避免混合主体共用单一 scope 时暴露审批。结果和日志读取继续检查任务归属与透明模式。 [事件投影](../modules/half-pi-mind/internal/facegateway/events.go) [任务证据入口](../modules/half-pi-mind/internal/facegateway/completion.go)
- 默认查最近一页，支持向旧历史和向最新追赶的互斥游标。建议用当前会话里已授权的稳定 `report_id` 作游标锚点，服务端解析持久序号。Mind 重启后仍可使用有效锚点，被删除或失去访问权限时回到最近一页。按 A2 的 4 MiB 最终 JSON 预算和条数上限裁剪，从实际返回记录推进游标。验收覆盖插入期间分页、权限变化、跨会话游标，以及新旧 Face/Mind 组合。

## B5 在 Face 展示报告并跑通首发场景

- TUI 打开或重连会话时，先安装订阅再查询近期报告。按 `report_id` 合并分页和补查，重复提示只触发一次有界拉取。当前会话在通知缺口时可低频自动补查。代次或授权变化时重新校验缓存。展示结论、时间、是否需处理及可用的证据入口，证据离线、过期或无权时给出相应状态。Headless 按待处理 operation 校验 `face.result.data` 里的报告结构后再输出 JSONL。 [TUI 快照入口](../modules/half-pi-face/internal/tui/reducer.go) [Headless 收发](../modules/half-pi-face/internal/headless/runner.go)
- 扩展 `face_e2e_test.go` 的远程任务 fixture，在任务开始时写入可计数标记。第一台 Face 关闭后释放任务，第二台 Face 回到原会话，只用正式报告接口取得结论，再按需点击证据。等待报告期间避免调用会触发对账的 `task.get`。分别覆盖 Face 断线、同一 Hand 进程的链路断开与恢复、Hand 已提交而 Mind 尚未对账时重启、Mind 报告已提交但提示丢失。测试用固定地址的回环中继切换 Mind 的动态端口，使 Hand 可在原进程中重连。断言任务执行一次、数据库一条报告、两台 Face 同一 ID，报告读写和对账窗口的模型请求审计计数保持不变。 [真实进程测试](../modules/half-pi-mind/e2e/face_e2e_test.go) [模型接纳审计](../modules/half-pi-mind/internal/agentcore/chat.go)

## B6 持久呈现审批过期与重启中断

- 沿用 Broker 两分钟 TTL 和首裁决规则。定时器、迟到裁决与 pending 快照检查共用过期收束，在 Broker 锁内判定冻结的 `expires_at`。首次将 `pending` 更新为 `expired` 时，在同一 SQLite 事务写一条 `needs_action` 报告。正常关停和启动恢复用明确的进程中断原因收束 `pending`，并同事务写对应报告。用户主动取消保持原有语义。旧 pending 找不到归属会话时只收敛审计记录。 [Approval Broker](../modules/half-pi-mind/internal/approval/broker.go) [审批存储](../modules/half-pi-mind/internal/store/approval.go)
- 保持存储失败时的 fail-closed。待批工具结束等待，报告提示仅在提交成功后发布。提交失败记录可观察原因并对未落地的失效记录做有界补写，启动恢复负责兜底。已失效审批继续拒绝裁决。用户再次发起请求时，按当前设备、参数与策略重新冻结，获得新审批 ID。
- 用短 TTL 和可控时钟验证无人在线时的过期，以及定时器和裁决竞争。复用 A 阶段重启 fixture 验证强制退出和有序关停，覆盖重复启动、审计与报告事务回滚、scope 隔离和旧审批重复裁决。验收时新请求只在取得新授权后执行。 [Chat 重启进程用例](../modules/half-pi-mind/e2e/phase_a_receipt_test.go)

## 阶段验收与发布

Linux 已通过五模块 `make test`。报告真实进程回归覆盖 Face 离开、Hand 断线恢复、Mind 重启前后的提交窗口，以及审批在强制退出和有序关停后的报告恢复。两台 Face 读取同一报告 ID，TUI 可展示报告，证据可通过原任务日志接口读取。 [报告进程用例](../modules/half-pi-mind/e2e/phase_b_reports_test.go)

- 各 PR 对受影响模块运行 `go test -race -count=1 ./...` 和 `go vet ./...`。首发运行 `make test`，记录固定负载下的报告可读延迟、证据查询状态、实际任务执行次数、模型调用次数和报告 ID。 [测试入口](../Makefile)
- 发布前验证旧库增量升级与 Face 双向混部。首发通过现有 Hand 状态查询对账，使用 A6 验收过的 Hand 构建。需要暂停自动查询时，使用 `[server] reconcile_tasks = false`。已提交报告仍通过 `reports.v1` 查询，手动查询和审批失效继续通过同一事务写报告。
- 回退到旧 Mind 时，按 A 阶段流程先暂停新 Chat 接纳，保留 SQLite 并记录回退窗口。重新升级后恢复已提交报告，并继续核对待确认任务和未结算审批。旧 Mind 已结算的任务与审批保留原状态和审计查询路径。这些历史记录缺少报告生产端的终态提交依据，按旧库规则处理。发布演练覆盖新版提交报告、旧版结算任务与审批、再次升级后读取原报告和窗口内历史，以及待确认任务补查。 [A 阶段回退流程](super-agent-phase-a.md#阶段验收)
- 以跨设备构建场景和离线审批报告一同通过为阶段完成条件。报告进入模型上下文由 C5 承接，主动触发与自动分析由 E 阶段承接。 [后续路线图](super-agent-roadmap.md#c--设备执行与上下文)
