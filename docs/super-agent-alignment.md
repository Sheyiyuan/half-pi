# Super-agent 理念引入：评估与取舍

> 状态：评估稿（2026-11-08）。本文只做取舍分析，不代表已立项或已排期。
>
> 分阶段实施、依赖和验收见 [Super-agent 演化路线图](archive/super-agent-roadmap.md)。
>
> 参照物：[官方原型](https://github.com/Tianyi0505/dsh-superagent-prototype)（Source/Trigger/Ticket 领域模型）与 [Router/Worker 控制面插件](https://github.com/TianzeLuo/dsh-super-agent)（DSH 宿主上的可运行实现）。两者共享同一套"主动式 agent"理念，但部署形态不同。

## 1. 结论

可以引入，但值得引入的不是 Router/Worker 拓扑，而是它背后的控制面纪律：

1. **事件先落盘，再交给模型判断**：事件可去重、可重放、可审计，模型只在批次边界做决定。
2. **执行终态变成结构化报告**：结果回到归属会话，而不是靠人轮询。
3. **进模型的内容有预算，全文按 id 召回**：上下文只放决策所需，原文留在存储里。
4. **安静守夜**：能确定性修复的先修，只有需要人时才升级；绝不自动重跑有副作用的操作。

再加一条产品原则：**只在人必须行动、或能用到结果时打扰**。

Half-Pi 的信任与执行层（Mind/Hand/Face、ToolRuntime、审批、审计、远程任务）已经覆盖了自己的威胁模型；真正缺的是"任务结束之后"这一段。引入应补这一段，不复制它的领域模型和部署形态。

## 2. 两个系统不在同一层

| 维度 | dsh-superagent | half-pi |
|---|---|---|
| 形态 | DSH 宿主上的控制面插件 | 自带 Mind / Hand / Face 的完整栈 |
| 使用者 | 一个团队、多来源事件（GitHub/Feishu） | 单个操作者、跨设备的个人助理 |
| 授权模型 | Policy / Mandate / Subscription | Face scope + 安全模式 + SessionGroup |
| 执行边界 | 宿主 Session 与目录 | Hand 节点本地 ToolRuntime + 最终守门 |
| 存储 | JSONL journal | SQLite + 事务审计 |
| 强项 | 事件编排、注意力管理、任务恢复 | 审批绑定、审计、加密链路、跨设备 |

因此不能整包照搬：它的许多不变量是 DSH 宿主 UI 与插件生命周期逼出来的；Half-Pi 需要的是其中与宿主无关的调度和上下文组织部分。

## 3. 逐条筛选

| 理念 | 参照实现 | Half-Pi 现状 | 取舍 |
|---|---|---|---|
| 注意力经济：只说必须说的 | 000-philosophy | 无显式原则；Face 已有审批/任务列表 | **采纳为原则**，落到报告分级 |
| 事件先落盘、去重、批量 | Trigger / Eval | Chat 是唯一入口；无事件收件箱 | **采纳（收窄）**：先接执行终态，不建通用 Source |
| 结构化报告与"等待人" | Report / Attention | 有 run/task 状态；无"需人处理"语义 | **采纳**：新增报告分级，不从自由文本推断 |
| 确定性守夜 | Watchdog | 仅断连/启动时收敛，无周期对账 | **采纳（只读版）** |
| 有界注入 + 按需召回 | Inline / Spill | 单块上限 1 MiB，结果原样进 history | **采纳** |
| 判断与执行分离 | Router / Worker | 单 conversation 单 Core；无子代理 | **改造后采纳**：先做设备维度 worker，见 [`device-worker.md`](device-worker.md)；通用子代理暂缓 |
| Ticket / Mandate / Policy / Subscription | 001-domain | 个人单操作者；Face scope 已覆盖授权 | **不采纳**，避免第二套策略语言 |
| 定时唤醒 / 目标自动续轮 | objective / cadence | 无 scheduler；请求驱动 | **暂缓**，需要先有授权与注意力策略 |
| 单写者、租约、append-only | journal / owner.json | SQLite 事务 + OS 状态锁，已更强 | **不采纳其实现**，保留现有存储 |
| 恢复矩阵、绝不自动重跑 | design.md §10 | 启动恢复已实现；语义一致 | **已对齐**，补一份显式矩阵与测试 |
| 多实例面板、通知回跳、DSH UI 适配 | client.js | Face TUI / Headless 已有自己的交互 | **不采纳**，属于宿主适配 |

## 4. 建议落地

### 4.1 执行终态成为报告（优先级最高）

**现状。** 后台任务的状态只存在 Hand 本地；Mind 的 `remote_tasks` 是快照。`remoteexec.TaskService` 只在 `Get` / `Cancel` / 启动确认这些路径上向 Hand 发 `task_status_req` 对账（`modules/half-pi-mind/internal/remoteexec/task_service.go`），`List` 直接读旧快照。Face 的 `task.changed` 又只由 `notify` 投影，所以没有查询就不会有终态事件。
结果：LLM 不调用 `get_hand_task` 就永远不知道任务已经结束；README 里"到公司结果已经在那里了"目前只在"她主动去问 Hand"时成立。

**目标。** 后台任务进入终态的瞬间产生一条持久报告；报告恰好被消费一次，断线可补，重复不重复。

**方案。**

1. Hand 在任务进入终态时，经现有加密连接发一条 `task.event`：`task_id`、`status`、`finished_at`、`log_bytes`、`error`、单调 `seq`（或 epoch + 状态迁移），不携带原始参数和日志正文。
2. Mind dispatcher 校验来源、Hand 归属、任务归属与合法状态迁移，以 `(task_id, status, finished_at)` 幂等落库；断线丢失的事件由重连或下一次查询的 `task_status_req` 补齐。
3. 终态生成 `TaskReport`：结论、耗时、结果引用（`task_result` 按需取）、是否需要人。报告写入独立表，不把正文塞进事件。
4. Face 投影 `task.changed` 与新的 `task.report`；Agent 在下一次 Chat 前收到一个有界摘要块。是否允许报告自身唤醒一轮新 Chat，见 §7。
5. 仍然只走既有 lifecycle / observer / 审计路径；不新增旁路，不让 Hand 直接写 Mind 的状态。

**不变量。**

- at-least-once + 幂等：重复事件不产生第二条报告；
- 不自动重跑：`lost` / `interrupted` 只报告，重试由人或模型显式决定；
- 有界：报告摘要与注入块都有字节上限；
- 审计只存摘要与 digest，不存原始参数、日志正文；
- 事件来源必须是已认证 Hand，且任务属于该 Hand 与该 conversation。

**验收。**

- 后台任务完成后不调用 `get_hand_task`，Face 在秒级看到终态；
- 断开 Hand 再重连，终态只补一条报告；
- 同一终态事件重复投递不产生第二条；
- 事件与报告都不含原始参数、日志正文、工作目录。

### 4.2 注意力语义

报告状态从参照实现的 Report（progress / waiting / ready / blocked / failed / dropped）合并为四类，避免 Half-Pi 多出一套同义状态：

| 级别 | 含义 | 是否打扰 |
|---|---|---|
| `progress` | 仍在跑，有阶段性输出 | 否，合并展示 |
| `ready` | 有结果可看，等人决定下一步 | 是，一次 |
| `waiting` | 卡在人必须回答的问题（含审批） | 是，且只问一个问题 |
| `failed` / `lost` | 失败或失联，需要人处理 | 是 |

要点：

- **"等待人"必须是结构化字段**，不能从报告自由文本里推断；参照实现把这一点列为明确拒绝的概念。
- 同类通知合并，不逐条推送；healthy 状态不占空间。
- 审批是 `waiting` 的特例，不是另一套语义。

**必须先解决的矛盾。** 当前审批默认 TTL 是 2 分钟（`modules/half-pi-mind/internal/approval/broker.go`），过期即 `expired`，等待方只能 fail closed；服务模式下如果没有任何 Face 在线，这个失败就没有人看见。对于"她替我盯一晚"的场景，这等于把后台审批判死。需要明确选择：延长/持久化等待并在人回来时补问，还是保持 fail-closed 但把过期升级为需要人处理的报告。两者都可接受，不能两者都不做。

### 4.3 工具输出溢出与召回

**现状。** `executor.MaxResultBlockBytes` 与 `maxChatMessageBytes` 都是 1 MiB，工具结果原样进入 history。一次 `exec_command` 就可能把上下文顶爆，而且超预算错误发生在副作用已经执行之后（`agentcore.enforceModelBudget`）。

**方案。**

- 进 history 的工具结果保留头尾与结构化摘要，超过 `inlineLimit`（建议 16–32 KiB）时替换为 `[output truncated: N bytes; recall <id>]`；
- 全文以 `output_id` 持久化（表或受限文件），保留期与容量上限明确；
- 新增 `read_tool_output(output_id, offset, limit)`，按 UTF-8 边界分页；
- UI 的 result blocks 不变，模型侧只走 spill 后的内容；
- 与 `compact.ProjectToolResult` 对齐，避免压缩路径再复制一份逻辑。

**不变量。** 模型可寻址、分页幂等、UTF-8 边界安全、审计不存正文、保留期可配置。历史里已有 1 MiB 上限，所以这不会扩大敏感数据的暴露面，只是把"全量进模型"改成"按需取"。

### 4.4 确定性对账（守夜人）

**现状。** 断连收敛、启动恢复（`RecoverRemoteRuns` / `RecoverRemoteTasks` / `RecoverApprovals`）已经存在；没有周期性对账。stale 任务、无 peer 的非终态 run、临近过期的审批、outbox 积压，只有被查询时才被发现。

**方案。** 一个 30–60 秒的只读 reconciler：

- 检测：非终态 run 无对应在线 peer、stale task 但 Hand 在线、审批临近过期、outbox 持续积压；
- **只生产报告/触发器，不直接改业务状态**；确定性修复动作仍由既有 service 执行；
- 同一问题按 `(kind, id, reason)` 去重，带重复抑制窗口；健康时不写库、不唤醒模型；
- 不调用 LLM，不自动重跑，不放过 fail-closed 的审批。

这一条与 4.1 共用报告通道，可以独立先行；它的价值是让"卡住"可见，而不是再造一个 Agent。

### 4.5 暂缓：通用 Router / Worker

通用的"任意子代理"仍然是这套理念里最显眼、但对 Half-Pi 最不划算的一部分。前置条件至少包括：

- agent/session 的父子模型与持久化；
- 子 Core 的生命周期、取消、容量与队列；
- 审批、run、任务在父子之间的归属与绑定；
- 有界报告与 steer 通道；
- 递归深度限制与工具子集。

当前是"单 conversation 单 Core、最多 10 步工具循环"。在这个结构上直接加通用子代理，会把审批/审计/远程绑定的表面积成倍放大，而这正是参照实现花了大量篇幅处理边界的地方。先用 4.3 解决上下文压力。

**但设备维度的 worker 是更合适的切分**：设备天然对应一组工具、一套平台语义和一条审批链，边界比"任意子代理"清楚得多。它仍然需要上述前置条件中的大部分，所以应当单独设计、分阶段落地，见 [`device-worker.md`](device-worker.md)。本节暂缓的只是"没有边界的通用子代理"。

也不建议照搬"Router 不执行"：Half-Pi 的 Mind 本来就要执行本地工具，硬拆会让主循环和工具所有权变复杂。

## 5. 与现有路线图的关系

- 4.1 需要一次 Gateway/Face 协议 revision（新消息类型与校验），但不动 Hand 的执行语义；
- 4.3 只动 Mind 与存储，可以独立做，也最容易被现有测试覆盖；
- 4.2 跟随 4.1，先有报告再谈通知；
- 4.4 可以独立做，也可以等 4.1 的报告通道就绪后复用；
- 设备 worker 的 P1（命名空间 + per-conversation catalog）不改变协议，可以独立先行，见 [`device-worker.md`](device-worker.md)；
- IM Face 是 4.1 / 4.2 的主要消费者：异步、低注意力、手机上无法盯终端，会把"执行终态报告"和"等待人"变成刚需；适配器本身仍是 Face 协议的非目标。
- 这些都不应该挤占插件 runtime；如果只能做一件，选 4.1，因为它直接兑现"她在替你盯着"的产品承诺。

## 6. 明确不做

- 不引入 `Ticket` / `Mandate` / `Policy` / `Subscription` / `Correlation` 全套领域模型：单操作者场景下，Face scope、安全模式和 SessionGroup 已经承担授权，再引入一套版本化策略会分裂事实来源。
- 不做 GitHub / Feishu Source 适配器：那是另一个产品形态。
- 不换 JSONL journal、`owner.json` 租约或多实例面板：现有 SQLite、状态锁和 Face 交互更合适。
- 不做目标自动续轮 / 定时自唤醒：token 成本与"未经明确授权就行动"的风险都不划算；需要定时能力时，先有显式的用户授权和注意力策略。
- 不先做"任意子代理"：设备维度的 worker 有明确边界，按 [`device-worker.md`](device-worker.md) 的阶段推进；没有设备/场景边界的通用子代理暂不引入。
- 不把正则脱敏当作安全边界：Half-Pi 的边界在 ToolRuntime、审批和 Hand 最终守门。

## 7. 待拍板

1. 后台报告是否允许**唤醒一轮新的 Chat**，还是只在下一次用户输入时注入？前者更"主动"，后者更省 token、也更容易解释。
2. 审批在无人值守时的语义：延长/持久化等待，还是 fail-closed 并把过期升级为报告？
3. 报告注入的表示：一条带标记的 user 消息、一个专用工具，还是请求上下文？这会影响 compact、fingerprint 和历史语义。
4. 工具全文的保留期、容量上限与敏感数据处理。
5. 是否接受一次协议 revision 来承载 `task.event` / `task.report`。

## 参考

- [dsh-superagent 官方原型](https://github.com/Tianyi0505/dsh-superagent-prototype)：`docs/000-philosophy.md` 的注意力原则，`docs/001-domain.md` 的 Trigger/Ticket/Report 模型，`docs/003-execution.md` 的 ticket stage 与注意力状态。
- [dsh-super-agent Router/Worker 插件](https://github.com/TianzeLuo/dsh-super-agent)：`docs/design.md` 的批处理、Worker 生命周期、Watchdog、恢复矩阵；`docs/approval.md` 的审批阻塞检测。
- 本仓库：`modules/half-pi-mind/internal/remoteexec/`、`internal/agentcore/`、`internal/approval/`、`modules/half-pi-core/executor/`。
