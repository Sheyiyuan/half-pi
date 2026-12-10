# Super-agent D 阶段落地计划

D 阶段试点单设备只读委派。用户指定一台 Hand 和该设备已有的构建任务，请 Worker 查看状态、结果和有限日志，给出带证据的结论。父 Chat 返回委派 ID 后，用户可以在原会话继续聊天，或用另一台 Face 查询、取消及查看报告。Worker 按任务创建，运行在 Mind 内。Hand 保留设备执行和最终授权，单次查询继续走现有快路径。 [Super-agent 路线图](super-agent-roadmap.md#d--单设备委派) [设备 Worker 提案](device-worker.md)

## 合并顺序

| PR | 合并依赖 | 完成条件 |
| --- | --- | --- |
| D1 持久接纳 | A4、B1 | 父 Chat 同一调用只产生一个委派 ID。回执丢失后能找回已接纳的任务 |
| D2 调度、取消与恢复 | D1 | 有界调度，取消与执行终态独立确认，重启后对账并生成唯一报告 |
| D3 单设备只读 Worker | D2、C2、C4 | 在明确的设备和证据范围内执行多步诊断，产出有界结论 |
| D4 Face 查询与取消 | D3、B5 | 两台 Face 可以独立恢复同一委派及报告，授权方可以取消 |
| D5 显式审批 | D4、B6 | 有实际需求时另行开放，审批等待释放执行槽，裁决后重新校验派发 |

D1 和 D2 用脚本化测试夹具验证存储与状态机。D3 加入真实 Worker，D4 完成面向用户的只读试点。D5 列为独立放量项。D 阶段的报告通过 B1 落库和 D4 对外读取，C5 的自动注入继续按其既有报告类型运行。 [A 阶段](super-agent-phase-a.md) [B 阶段](super-agent-phase-b.md) [C 阶段](super-agent-phase-c.md)

## D1 持久化委派接纳

- 首版以 Face Chat 为入口。用户显式选择 Hand 和已有任务，Face 在协商后随 Chat 提交 Hand ID 与授权的任务 ID，TUI 提供显式的 `/delegate` 入口。一次用户授权最多接纳一条委派。获准的父 Chat 才能调用 `delegate`，模型只提交有效 UTF-8 的 brief（建议上限 4 KiB）与所需预算，设备和证据范围由宿主从接纳上下文提供。D1 先完成内部契约，正式协议在 D4 开放。 [会话工具目录](super-agent-phase-c.md#c1-统一会话工具合约) [Chat 接纳](../modules/half-pi-mind/internal/facegateway/chat.go)
- Mind 生成独立 `delegation_id`。接纳键使用 `(conversation_id, parent_chat_id, call_seq)`。`parent_chat_id` 来自 A 阶段固定的会话关联 ID，`call_seq` 由宿主按父 Chat 中实际遇到的工具调用分配。保存原主体和原请求 ID 供回执与审计核对。用规范化意图摘要判断同键重试，使用独立快照保存 Hand ID、登记工作区摘要、证据 ID、授权上限、目录版本和预算。同键同摘要返回原 ID，同键异摘要返回冲突。首次接纳才扣额度，后续策略变化只影响能否继续执行。 [Chat 回执与关联 ID](super-agent-phase-a.md#a3-持久化-chat-请求回执) [模型工具派发](../modules/half-pi-mind/internal/agentcore/chat.go)
- 在同一 SQLite 事务提交委派记录、排队状态和必需的接纳审计，事务完成后再唤醒调度器。工具立即返回 ID 和排队状态，父 Chat 正常完成答复后释放 Actor lease。接纳成功后的委派独立于父 Chat 和 Face 连接。若父 Chat 取消或答复丢失，A4 查询原 Chat 回执，D4 按父关联 ID 找回已提交的委派。brief 按会话权限保存，审计使用摘要。 [Actor lease](../modules/half-pi-mind/internal/conversation/actor.go) [持久 Chat 回执](../modules/half-pi-mind/internal/store/face_chat_receipt.go)

**验收**覆盖并发重复接纳、摘要冲突、跨主体同请求 ID、接纳事务失败、提交后断线和 Mind 重启。断言接纳行、队列行、审计记录及实际领取次数一致，另一台 Face 能在 Worker 仍活跃时继续原会话。

D1 的内部接纳已落地。真实 Actor、Scripted Provider、ToolRuntime 和 SQLite 集成用例覆盖父 Chat 返回委派 ID、另一台 Face 继续对话，以及父命令终态未提交时重开数据库找回任务。Store 用例覆盖旧库迁移、并发重复接纳、当前权限撤销及审计故障回滚。接纳以持久的 `queued` 结束，再由 D2 调度器领取。 [接纳服务](../modules/half-pi-mind/internal/delegation/admission.go) [接纳事务](../modules/half-pi-mind/internal/store/delegation.go) [Actor 集成用例](../modules/half-pi-mind/internal/conversation/delegation_integration_test.go)

## D2 调度、取消与恢复

- SQLite 是队列与状态的权威来源。调度器以条件更新领取 `queued` 任务并推进状态版本，内存通知用于唤醒。每台 Hand 默认一个执行槽，全局四个执行槽，队列首发建议上限 32，每主体最多两个未终态委派。按设备轮转，同设备按接纳顺序领取。队列已满在接纳前返回可重试错误。建议排队期限 10 分钟，开跑后另计执行期限，临界值由固定负载验收定版。
- 每个即将派发的远程调用先获得稳定步骤序号，并持久保存对应的 run 或 Hand task ID。C2 服务需要在发送 RPC 前提交该关联与现有 run/task 接纳记录，提交失败结束本次派发。查询或取消 Hand 时用独立有界上下文，SQLite 事务在等待响应前结束。 [C2 设备服务](../modules/half-pi-mind/internal/executor/local/device_call.go) [Hand 任务状态服务](../modules/half-pi-mind/internal/remoteexec/task_service.go)
- 取消使用独立持久意图。排队取消与领取竞争，赢得条件更新的一方决定是否启动 Worker。运行中先提交取消意图，再中止 Worker 自身上下文，并通过 Authority 或 TaskService 处理其已绑定的 run/task。意图已接纳时可显示待确认。已有权威完成先获裁决时保留真实终态，确认已停止后才提交 `cancelled`。 [前台 run 取消](../modules/half-pi-mind/internal/remoteexec/cancel.go) [后台任务取消](../modules/half-pi-mind/internal/remoteexec/task_service.go)

| 情形 | 收敛方式 |
| --- | --- |
| `queued` 尚未领取 | 权限、设备和期限仍有效时可领取。过期或撤权后收束并记录原因 |
| `running` 已领取且 Mind 重启 | 按已持久化的子项对账。已接纳的 Hand task 继续使用现有状态、结果和日志接口 |
| 远程调用或 Worker 结论未能确认 | 委派进入 `interrupted`，报告带受限的已知证据。已派发的动作和 Worker 模型均由用户显式发起新任务才会再运行 |
| 可确认的正常完成、失败或取消 | 原子提交 `succeeded`、`failed` 或 `cancelled`，记录原因码和证据引用 |

终态和 B1 的唯一会话报告由同一 SQLite 事务提交，报告主体和类型分别为 `delegation` 与 `delegation_terminal`，去重键沿用主体类型、主体 ID 与报告类型。随后才发布变化提示。委派终态保持稳定，迟到的 Hand 状态仍可通过原证据路径查询。启动先恢复现有 run/task 和审批，再恢复委派。关停先停止接纳和领取，再收束 Worker 与取消路径，最后关闭共享存储。 [现有远程恢复](../modules/half-pi-mind/internal/store/remote_run.go) [事务报告范例](../modules/half-pi-mind/internal/store/remote_task.go)

**验收**覆盖设备槽位与公平性、排队取消零执行、运行取消、完成与取消竞争、事务回滚和重复恢复。在接纳后、领取后、关联提交前后、发送后和终态提交后注入进程中断，逐项核对执行次数、合法终态、报告唯一性和子项可查询性。

D2 的调度服务和 Mind 启动恢复已落地。SQLite 集成用例覆盖同 Hand 串行、跨 Hand 并行、取消先落库、关联与远程接纳同事务、取消后的发送门禁、旧任务重启对账，以及报告提交失败后补写唯一终态。Mind 启动时恢复遗留 `running` 记录，启用试点后领取新的 `queued` 任务。 [调度服务](../modules/half-pi-mind/internal/delegation/scheduler.go) [SQLite 集成用例](../modules/half-pi-mind/internal/store/delegation_scheduler_integration_test.go)

## D3 交付单设备只读 Worker

- 每条委派使用独立模型上下文和子 trace。输入由 brief、设备摘要、冻结的只读工具目录与授权证据组成。优先复用 C1 的 Catalog、C2 的设备验证与执行服务、C3/C4 的结果预算和证据读取。父会话历史和 Compact 保持原路径，父会话通过报告访问 Worker 的结论。Worker 的模型请求接纳、工具派发和结束均可按委派 ID 追溯。 [Core 聊天生命周期](../modules/half-pi-mind/internal/agentcore/chat.go) [ToolRuntime](../modules/half-pi-core/executor/runtime.go)
- 首批工具只提供所选构建任务的状态、结构化结果及有界日志页。薄适配器复用 TaskService 和证据授权，宿主注入固定任务及设备，模型只选择已授权的证据和页位置。日志作为数据处理，结论引用由宿主校验长度和来源。设备调用使用已认证连接和冻结契约，连接、登记工作区或合约变化时为原调用保留明确错误。工具若要求用户审批，本次只读委派停止，并在报告中说明原因。 [现有任务工具](../modules/half-pi-mind/internal/executor/local/tool_hand_task.go) [设备绑定](../modules/half-pi-mind/internal/remoteexec/device_binding.go) [工具证据授权](../modules/half-pi-mind/internal/tooloutput/recall.go)
- 在接纳、领取、派发和证据交付前，取初始授权上限、当前主体及会话/组策略、来源任务及 Hand 策略的交集。使用 Mind 持久主体 ID 重新查权限，Face 离线后仍可执行授权范围内的只读任务。试点为新接纳的 Hand task 增量记录 C2 验证过的工作区摘要，旧任务缺少可验证来源时仅提供获准的状态摘要。凭据撤销或目录变化时收窄可见证据，必要时终止。首版报告引用已有 Hand 证据，模型归因摘要随委派详情有界保存。 [当前 Face 授权上下文](../modules/half-pi-mind/internal/facegateway/chat_access.go) [现有任务存储](../modules/half-pi-mind/internal/store/remote_task.go)
- 起步值建议为最多四轮模型请求、八次证据读取、90 秒执行时间和 24,000 个累计输入输出 token。每次请求前预留本次输入输出和终态空间。Provider 用量缺失时，按估算输入与预留输出计入累计预算。到达预算时由宿主结束并返回稳定原因，保留已取得的引用。Face 委派详情显示短结论、结果码、证据和是否需用户处理，原文按 B/C 的受控路径读取。

**验收**使用两台 Hand 上预埋已知结论的构建结果，覆盖错误设备、互不共享工作区、撤权、版本变化、离线和预算耗尽。统计实际错设备派发与被拒绝尝试，测父 Chat 正常继续以及快路径零新增模型轮次。

D3 通过独立模型接纳审计和 ToolRuntime 执行只读证据查询。新接纳的 Hand task 随 C2 事务保存工作区与工具契约摘要，Worker 在原认证连接上核对授权及来源。结论最多 1024 UTF-8 字节，单次日志页最多 2048 字节。所有交付给模型的证据引用一并持久化，以便 D4 在权限变化后重新判断结论是否可见。 [只读 Worker](../modules/half-pi-mind/internal/delegation/worker.go) [证据适配](../modules/half-pi-mind/cmd/half-pi-mind/delegation_evidence.go)

## D4 开放 Face 委派查询与取消

- 建议协商 `delegations.v1`，开放 `face.delegation.list`、`face.delegation.get` 和 `face.delegation.cancel`。列表支持按父关联 ID 过滤与有界分页，排序和游标使用持久接纳序号。详情返回当前状态、版本、取消意图、终态原因和已授权证据入口。`delegation.changed` 只提供 ID 和版本，客户端据此补查，重连后以持久列表与详情恢复。 [Face 能力协商](face-protocol.md) [B 报告分页约定](super-agent-phase-b.md#b4-开放-face-报告查询和变更提示)
- 首版复用现有凭据 scope。查询要求 `face:sessions:read`、`face:tasks:read` 和当前会话归属，取消另需 `face:tasks:cancel`。发起还需 `face:chat`、试点配置对会话和发起主体开放，以及本次 Chat 的显式授权。任务证据继续核对来源 scope 和详情模式。取消命令按 `(principal_id, request_id)` 持久去重并绑定规范化请求摘要。先授权，再读取回执或提交意图。`accepted` 表示取消意图已落库，客户端用后续状态区分取消确认和其他终态。 [原有取消路径](../modules/half-pi-mind/internal/facegateway/cancel.go)
- 委派报告在 `reports.v1` 与 `delegations.v1` 都协商且有读取权限时进入报告列表和通知，先过滤再生成游标。基础 v4 客户端继续使用既有 Chat、Hand task 和报告类型。TUI 在 Activity 中显示委派状态，Headless 按待处理 operation 校验结果。协议和接入指南随 D4 更新。 [报告投影](../modules/half-pi-mind/internal/facegateway/reports.go) [Headless 校验入口](../modules/half-pi-face/internal/headless/runner.go)

**验收**覆盖两台 Face 接续查询和取消、同键重复取消、接纳已提交但回包丢失、游标和权限撤销。运行旧 Face 与新 Mind、新 Face 与旧 Mind 的真实二进制组合，验证基础操作和已协商响应各自可解码。

D4 已接入 TUI、Headless 与加密 Gateway。专项测试覆盖双 Face 查询和取消、回执重放、游标边界与撤权。真实进程使用两台 Hand 的独立工作区验证各自的状态、结果和日志，另一台 Face 重连后可恢复结论和报告。双 Hand、双 Face 用例已在本机 race 环境与断网 Alpine Docker 容器运行。旧版 `a8e304c` 与当前构建的 Mind、Face 双向搭配通过基础能力协商和 Chat 验收。 [加密 Gateway 用例](../modules/half-pi-mind/internal/facegateway/delegation_integration_test.go) [双 Hand 进程用例](../modules/half-pi-mind/e2e/phase_d_delegation_test.go) [兼容性用例](../modules/half-pi-mind/e2e/phase_d_compat_test.go)

### 启用试点

Mind 默认关闭新委派接纳和领取。为选定会话及 Face 主体配置只读 Worker 的模型，然后重启 Mind。主体 ID 可从 `face.capabilities.get` 的 `identity.id` 获取，会话 ID 使用正式会话列表返回的值。

```toml
[delegation]
enabled = true
approve_details = true
model = "worker-model"
conversation_ids = ["已存在的会话 ID"]
principal_ids = ["12"]
```

模型 ID 必须在 `[[llm.models]]` 中定义。TUI 使用 `/delegate <hand> <task_ids_csv> <brief>` 发起，使用 `/delegations [parent_chat_id]` 补查；具有权限的另一台 Face 可用 `/delegation <id>` 查询和 `/delegation-cancel <id>` 取消。Headless 使用相同的协议。停用后仍可按权限查询或取消已持久化委派。 [Face 协议](face-protocol.md#单设备只读委派) [Headless 接入](ai-face-protocol.md#单设备只读委派)

## D5 扩展到需要显式审批的委派

- 试点有具体工具需求后单列实现。审批沿用父会话 Broker，显示委派、设备和冻结动作。审批绑定主体、会话、委派、步骤、Hand、工具、冻结参数摘要及当前策略版本，首版仅支持单次裁决。待批审计和委派进入 `awaiting_approval` 同事务提交，随后释放执行槽。等待项沿用审批 TTL，并占用有界配额。 [Broker](../modules/half-pi-mind/internal/approval/broker.go) [现有审批事务](../modules/half-pi-mind/internal/store/approval.go)
- 允许的裁决进入有界重排。重新占槽后复核取消意图、审批期限、主体权限、已绑定连接和工具契约，再让原 ToolRuntime 调用继续。`PreparedExternal` 保持进程内一次性使用。Mind 重启时，待批或已获批但未派发的委派收束为 `interrupted`。过期和中断使用 B6 报告提示重新发起，显式继续时冻结新的动作和审批 ID。已派发但结果未知的步骤先按 D2 对账，再处理重复执行的请求。 [一次性执行授权](../modules/half-pi-core/executor/runtime.go) [B6 审批恢复](super-agent-phase-b.md#b6-持久呈现审批过期与重启中断)
- 若试点要开放工作区写工具，先让快路径、委派和已有后台任务共享同一设备工作区的并发写入约束。审批展示字段和等待状态按 D4 的能力边界投影。 [Worker 审批边界](device-worker.md#7-审批与安全不变量)

**验收**覆盖挂起事务失败、等待和执行槽位饱和、审批与取消竞争、过期、撤权、设备合约变化和进程中断。用真实进程确认恢复后只有当前有效的单次审批可以派发，过期及中断报告可在重连后查询。

`approve_details` 默认关闭。启用后，读取结构化结果和日志需要各自的单次审批，任务状态查询可直接执行。待批审计与委派挂起同事务提交，释放 Hand 和全局执行槽并暂停执行预算。最多同时持有 16 条待批委派，待批仍计入每主体两个未结束委派的配额。批准后由调度器重新领取原冻结动作，在读取前复查审批时限、主体权限、原连接与工具契约。重启时已有待批动作收束并保存报告。现有三种只读证据工具共用这条审批路径。 [审批和恢复事务](../modules/half-pi-mind/internal/store/delegation_approval.go) [调度续批](../modules/half-pi-mind/internal/delegation/scheduler_approval.go) [真实进程用例](../modules/half-pi-mind/e2e/phase_d_approval_test.go)

具备审批权限的 TUI 在委派详情按 `a` 打开当前审批，初始选中拒绝一次。真实进程用例在 Linux race 和断网 Alpine Docker 中通过，覆盖两次独立裁决、只协商 D4 的兼容视图和崩溃后的 B6 报告。Windows amd64 与 macOS arm64 的 Mind、Hand 和 Face 交叉编译通过。混合平台原生进程验收留给发布环境。 [Face 单次审批协议](face-protocol.md#委派的单次审批)

审批失效写入遇到暂时性故障时，调度器继续重试收束。审计、委派终态和报告在同一 SQLite 事务提交。已有成功工具终态审计的审批在后续委派中断时保留原裁决，只生成委派中断报告。 [终态提交](../modules/half-pi-mind/internal/store/delegation_execution.go)

## 集成验收与发布

| 场景 | 验收记录 |
| --- | --- |
| 真实进程可靠性 | 使用 Scripted Provider、临时 SQLite 和可计数工具，记录每个故障窗口的模型轮次、实际派发次数、状态版本和唯一报告。验证另一台 Face 能在委派运行时继续父会话 |
| 双 Hand Docker 与混合平台 | Docker 两台 Hand 各用独立工作目录，固定任务和证据来源。另在 Linux 与 Windows 或 macOS 的两台 Hand 上运行相同任务集，记录各自的平台和构建版本 |
| 与现有 `use_hand` 对照 | 固定任务集、模型版本、允许的设备和证据范围。记录任务成功率、实际误派发和被拒次数、人工介入、接纳到返回 ID 的 P95、接纳到报告可查的 P95、累计 token 和模型轮次 |
| 增量升级、停用与回退 | 先迁移旧 SQLite。停用试点时停止新接纳和领取，保留授权后的查询、报告和取消路径。回退前等待运行任务收束，取消剩余排队任务并保留数据库。再升级后验证历史和去重绑定仍可读 |

D4 放量前要求可靠性用例全部通过。成功按正确的设备、预埋的事实结论和可核对证据判定，记录样本数、输入及每轮结果后再定扩容阈值。试点默认关闭，先对选定会话开启。每个运行时代码 PR 跑受影响模块的 `go test -race -count=1 ./...` 和 `go vet ./...`，试点合并跑 `make test`。 [现有进程验收基础](../modules/half-pi-mind/e2e/phase_b_reports_test.go) [测试入口](../Makefile)

### 双 Hand 构建失败对照

在 Linux 上用 `make test-super-agent-pilot-docker` 运行本地试点。提前准备本地 `alpine:3.21` 镜像，也可用 `HALF_PI_PILOT_DOCKER_IMAGE` 选择已缓存的 Alpine 镜像。命令从当前源码构建 Mind、Face 和 Hand。两台 Hand 分别在只读容器中运行，各挂载独立工作区、生成的连接配置和可写任务目录。容器使用宿主网络连接临时 Mind 的回环端口。Mind、Face 和测试进程启用 race 检测。

每台 Hand 提供不同的已知失败日志。两条路径读取同一内容，测试端通过正式审批协议各提交一次单次裁决。`use_hand` 读取原文件，Worker 读取 Hand 已持久化的任务日志。每台设备内交换两条路径的先后顺序。测试为每次对照输出 `pilot_sample`，包含预期和实际归因、实际证据设备、审批和派发计数、接纳到结果可读的时间、模型轮次及 token 用量。Worker 另外记录接纳到持久报告可查的时间。两对样本用于核对链路和采样方法，先保留逐轮延迟，积累重复样本后再计算 P95。

默认使用本机确定性模型夹具。`model_rounds` 按实际请求到达顺序记录，`loop` 在每个试验的每个模型内从 1 开始。输入和输出 token 分别按请求 JSON 和响应消息的字节数除以 4 向上取整。准备失败样本的脚本请求在对照开始前运行。

`cache` 记录模拟前缀复用。每个试验的每个模型独立冷启动。从第二轮起，依次比较上一轮的工具定义和完整消息，在首个不同段处停止。命中数为相同段的字节数除以 4 向下取整，未命中数为输入 token 减去命中数。统计保留段摘要和长度，命中数用于夹具内对照。真实模型试点可启用以下命令，交互终端会隐藏输入，也可由调用方通过标准输入提供一行密钥。

```bash
HALF_PI_PILOT_DEEPSEEK=1 make test-super-agent-pilot-docker
```

真实对照使用 DeepSeek 官方 `deepseek-flash`，按 API 回执汇总输入和输出 token。发送的数据来自临时构建夹具。密钥只从标准输入读取一次，保留在试点进程内存，随 HTTPS 请求发给官方接口。连续订阅是否优先推进，待试点用相同模型和日志范围取得足够样本后再决定。 [试点入口](../scripts/test-super-agent-pilot-docker.sh) [DeepSeek 模型定价与名称](https://api-docs.deepseek.com/quick_start/pricing/)

## 双 Hand 只读工作单

工作单记录一次失败任务和另一台 Hand 上的成功对照任务。两项任务均须属于原会话并由 Hand 确认终态，来源任务在透明模式接纳且保留工作区和工具契约。Mind 按顺序交给两个独立的单设备 Worker。两个步骤各自读取并引用本设备的有界日志。工作终态和汇总报告同事务提交；汇总报告链接源任务状态，原发起主体可在工作详情查看已授权的结论和证据。

试点沿用 `[delegation]` 的模型、会话和主体名单，另设 `work_enabled = true`。提交时明确授权这两个来源任务的只读分析。配置须启用委派并设 `approve_details = false`。需要单次证据审批时仍可按 D5 发起单设备委派。

Headless Face 协商 `reports.v1` 与 `work.v1`。创建工作后，断线可用原请求 ID 重放，也可凭收到的 `work_id` 查询。汇总报告可通过 `face.report.list` 的会话游标补查。 [Work 协议](../modules/gateway-core/protocol/face_work.go)

```json
{"type":"face.work.create","payload":{"request_id":"diagnose-1","conversation_id":"CONVERSATION_ID","failed_task_id":"FAILED_TASK_ID","baseline_task_id":"BASELINE_TASK_ID"}}
{"type":"face.work.get","payload":{"request_id":"diagnose-query","conversation_id":"CONVERSATION_ID","work_id":"WORK_ID"}}
```

恢复验收让 A 完成诊断、B 离线排队后强制重启 Mind。B 上线后续跑原尝试。原凭据通过新连接读回两个结论，同会话其他授权主体可查看状态和汇总报告。 [双 Hand 恢复用例](../modules/half-pi-mind/e2e/work_recovery_test.go)

### 人工接管与交还

接管由启用试点的原发起主体从透明 Face 连接提交，绑定工作版本和独立请求 ID。Mind 先持久保存意图和审计，再阻止后续步骤派发。`stopping` 表示正在收束当前 Worker，`paused` 表示已停稳，Face 断线或 Mind 重启后仍保持暂停。已确认完成的步骤、来源任务和结论继续可查。取消确认缺失时，工作按 `interrupted` 收束，并生成一份终态报告。

交还同样要求原主体和当前工作版本。Mind 重新校验授权和冻结来源，为当前未完成步骤创建新尝试，已完成步骤沿用原尝试及证据。两次操作都支持用原请求 ID 重放，换版本、工作单或操作即构成不同意图。遇到版本冲突先查询最新状态。来源任务为既有终态任务，人工接管期间仍按原证据权限读取其日志和状态。

Headless Face 在 `reports.v1` 和 `work.v1` 的基础上协商 `work_control.v1`。列表按当前会话从新到旧分页，`next_before` 可作为下一页的 `before`。列表只返回摘要，用 `face.work.get` 获取许可范围内的证据。`control_allowed` 标识当前连接具备工作控制权限，具体操作还取决于 `control_state` 与工作状态。

```json
{"type":"face.work.list","payload":{"request_id":"work-list","conversation_id":"CONVERSATION_ID","limit":20}}
{"type":"face.work.takeover","payload":{"request_id":"takeover-1","conversation_id":"CONVERSATION_ID","work_id":"WORK_ID","expected_version":4}}
{"type":"face.work.resume","payload":{"request_id":"resume-1","conversation_id":"CONVERSATION_ID","work_id":"WORK_ID","expected_version":6}}
```

TUI 使用 `/works` 打开 Works 页，`/work <work_id>` 查看详情，`/work-create <failed_task_id> <baseline_task_id>` 创建工作。Works 页用 `Enter` 查看选中项，`t` 接管，`r` 交还，`e` 读取详情中的授权证据。Face 重连后会刷新列表和在看的工作单，控制操作结果可从持久状态确认。

验收在 A 已完成、B 离线排队时执行接管，关闭原 Face，再强制重启 Mind 并连接两台 Hand。确认 B 在暂停期间领取次数为零；交还后只运行 B 的新尝试，A 的旧证据及唯一汇总报告可读。 [接管恢复用例](../modules/half-pi-mind/e2e/work_control_test.go)

回退到只支持 `work.v1` 的旧 Mind 时，保持 `work_enabled = false`，直到升级回支持接管的版本或由新版完成在途工作。旧版 Work 调度器只识别原状态，无法识别持久暂停标记。
