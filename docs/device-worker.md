# 设备 Worker：双层工具与上下文架构（提案）

> 状态：讨论稿（2026-11-08）。基于"每个 worker 负责单设备工作、远程工具对 worker 呈现为普通工具"的方向整理，未实施。
>
> 分阶段实施与依赖见 [Super-agent 演化路线图](archive/super-agent-roadmap.md)。首版单设备委派的实现范围、状态和验收见 [D 阶段落地计划](archive/super-agent-phase-d.md)。
>
> 相关：[`super-agent-alignment.md`](super-agent-alignment.md) 的事件报告与注意力语义；[`face-protocol.md`](face-protocol.md) 的审批与身份；[`tool-visibility.md`](tool-visibility.md) 的工具展示边界。

## 1. 摘要

把"设备"作为上下文与所有权的边界是合适的：设备天然对应一组工具、一个工作目录、一套平台语义和一条审批链。按设备切 worker 可以同时解决三件事：

1. 顶层 agent 不再需要 `list_hands → get_hand_info → use_hand` 地编排设备选择；
2. 单个设备的工作不污染其他设备和顶层对话的上下文；
3. 设备事件有了明确的归属者，事件驱动不必把原始事件灌进顶层。

但这不是"两层"，而是**三层**；而且"远程工具变普通工具"带来的主要是**隔离与正确性**，不是总 token 变少。下面把这两点说清楚。

## 2. 三层职责

| 层 | 职责 | 不做什么 |
|---|---|---|
| 顶层 agent（orchestrator） | 理解意图、拆任务、选设备、汇总报告、直接面对用户 | 不加载所有设备的工具 schema，不执行设备细节 |
| 设备 worker | 绑定一个设备，持有该设备的工具与上下文，完成一段工作，返回有界报告 | 不直接和用户说话，不跨设备，不持有设备凭据 |
| Hand | 执行工具、最终守门、持久化任务与日志 | 不做判断，不持有对话上下文，不运行模型 |

**Worker 不是 Hand 的替代。** Worker 是 Mind 内的上下文/所有权单元；Hand 仍然是执行与信任边界。首版不要把模型、凭据和对话状态部署到设备上——那会把升级、离线、密钥分发变成分布式问题，而 Half-Pi 现在的安全模型正是建立在中枢 Mind 之上。

如果未来真要做"设备本地 agent"，那是另一个产品形态（edge agent），需要单独讨论；本文的 worker 都运行在 Mind 进程内。

## 3. 快路径与慢路径

顶层 agent 只看到**设备摘要**（ID、平台、工作目录、工具名与一行描述、在线状态），以及两条调用路径：

| 路径 | 形态 | 适用 | 代价 |
|---|---|---|---|
| 快路径 | `device.run(device, tool, args)` | 单条命令、单次读取、短查询 | 无额外 LLM 轮次；schema 仍需按需获取 |
| 慢路径 | `delegate(device, brief, budget)` | 多步排查、构建修复、需要本地判断 | 一次 worker LLM 会话；上下文隔离 |

默认规则：

- 单工具能完成的事走快路径，不启 worker；
- 需要多步、需要读多处、需要根据结果改变计划，才走慢路径；
- 顶层不默认加载任何设备的完整工具集；只有显式 attach 的设备才在顶层可见（可选能力，见 §5）。

这样"远程工具对 worker 是普通工具"成立，但顶层不会被设备工具 schema 淹没。

## 4. Worker 的粒度

"一个设备一个 worker"是**逻辑归属**，不必是常驻进程或常驻上下文。

- 默认按任务创建 worker：一个 brief、一个设备、一个有界预算、一个报告；
- 需要连续性时复用同一个 worker（`continuedFrom`），保留该设备的对话与工具结果；
- 不建议一上来就给每台设备常驻一个 worker：空闲 worker 占内存与上下文，设备状态还会过期。

如果之后确实需要"设备常驻状态"（服务列表、已知路径、正在跑的任务），把它做成 device profile / skill / 摘要，而不是靠 worker 的历史累积。

## 5. 工具呈现与命名空间

### 5.1 命名

设备工具以 `<device>__<tool>` 暴露，例如 `server1__exec_command`。原因：

- 避免与本地工具同名（`exec_command`、`read_file` 在两边都存在）；
- 顶层与 worker 都能从名字直接看出设备归属；
- 审批、审计、日志可以用同一个稳定前缀归档。

工具描述里必须带平台与设备标签，例如 `[server1 · linux]`，避免模型把 Windows 语义套到 Unix 设备上。

### 5.2 目录与 schema

- 每个 conversation / worker 有自己的 `executor.Catalog`；`Catalog.Derive` 已支持按 scope 裁剪，但 `agentcore.New` 目前固定使用 `DefaultCatalog`，`LocalExecutor.NewWithCatalog` 也没有接到 Core，需要先补这条接线。
- attach 时从 `HandInfo` 取工具快照，记录 revision/digest；执行前用冻结的 schema 校验；Hand 重连后刷新，schema 变化使进行中的调用 fail closed。
- 工具定义在请求前冻结，冻结后不允许被 attach/detach 改变（沿用 ToolRuntime 的 freeze/digest 语义）。

### 5.3 错误语义

"普通工具"不等于"本地工具"。远程失败必须保留远程语义：

- `device_offline`、`timeout`、`run_lost`、`task_lost`、`approval_expired`；
- 错误里带 device id 与 run/task id；
- 不自动重试有副作用的调用；由顶层或用户显式决定。

包装层不能把"设备掉线"变成"命令失败"，否则模型会用本地语义误判。

## 6. Worker 生命周期

建议的最小状态机：

```
queued → starting → running → (waiting | ready | failed | lost | cancelled)
```

- **queued**：已受理，等待该设备槽位；
- **starting**：建立 worker session / 取工具快照；
- **running**：执行中，可有 progress；
- **waiting**：等人回答（审批或澄清），见 §7；
- **ready**：有结果，等顶层/用户决定下一步；
- **failed / lost**：失败或失联，需人处理；
- **cancelled**：用户取消。

约束：

- 每设备默认 1 个执行槽位，队列有界；慢 worker 不阻塞顶层；
- 顶层取消传播到 worker、worker 的远程 run 和 Hand 任务；
- worker 重启/失联标 `lost`，写入一次恢复报告，**不自动重跑**；
- 报告有界：结论、改动、证据引用、是否需要人；全文留在 run/task 存储，按 id 读取；
- worker 不直接对用户说话，最终 assistant 文本就是给顶层的报告。

## 7. 审批与安全不变量

1. **单一执行入口**：worker 的远程调用仍走 `PreparedExternal` + run/hand/tool/args digest 绑定，不得新增旁路；`use_hand` 的审批路径可以复用，但不能绕开。
2. **审批归属**：worker 在设备上触发的审批，必须回到父 conversation 展示，并带 device/worker 标识；不能只显示一个匿名的工具名。
3. **审批 scope**：至少是 `(conversation, device, tool)`。父会话对某工具的 allow 不能自动继承到另一台设备；否则"一次放行"会变成跨设备放行。
4. **设备隔离默认开启**：worker 只能调用自己设备的工具；跨设备是顶层能力或显式临时授权，且必须审计。
5. **Worker 不持有设备凭据**：连接仍由 Hand 的 token/application key 建立；worker 只是 Mind 内的调用方。
6. **工具可见性 ≠ 授权**：命名空间和 profile 只是展示/选择，真正的 allowlist 在 ToolRuntime / Authorizer 执行。
7. **不递归**：worker 不提供 `delegate`、`use_hand`、`list_hands` 等编排工具，避免递归和越权；默认深度为 1。
8. **审批 TTL / 离线语义**：沿用 [`super-agent-alignment.md`](super-agent-alignment.md) §4.2 的待决项；后台 worker 等人时不能静默过期。

## 8. 事件驱动

设备事件（构建完成、服务掉线、任务终态）先经过确定性 gate，再决定去向：

```
device event → dedupe/owner/severity gate → 记录 | 唤醒对应 worker | 升级顶层报告
```

- 原始事件不进顶层上下文，只进有界报告；
- 事件到 worker 的投递幂等，断线可补；与执行终态报告共用同一条通道；
- 需要"常驻设备看护"时，再引入可选的 device supervisor（常驻 worker）；首版不做，避免每个设备一个空闲 LLM。

## 9. 顶层场景 profile

顶层 agent 的"不同场景不同工具"建议做成 profile：

```text
profile = 允许的设备集合
        + 跨设备能力（有/无）
        + 工具与技能子集
        + 系统提示词
        + 模型与预算
```

- profile 是**权限边界**，不是提示词约定；ToolRuntime 必须按 profile 过滤；
- 切换 profile 要重新冻结工具目录并记录 profile id/version；
- 同一 conversation 内保持 profile 稳定，否则会破坏 prompt cache 与审计可解释性。

## 10. 分阶段

| 阶段 | 内容 | 验证点 |
|---|---|---|
| P1 | per-conversation catalog + 设备工具命名空间 + 快路径 | 远程工具当普通工具调用；选错设备率下降；schema 漂移/离线/超时错误正确；审批仍绑定 digest |
| P2 | 厚 worker：child Core、队列、取消、报告、审批归属 | 多步任务上下文隔离；取消传播；断线恢复；报告去重；父子 trace 完整 |
| P3 | 事件 gate + 场景 profile +（可选）device supervisor | 事件不淹没顶层；profile 越权被拒；后台任务终态主动汇报 |

P1 可以独立交付，不需要新的 agent 运行时；它也是 P2 的地基。P2 的前置是 child session/actor 模型与审批归属，建议单独写实施规格。

## 11. 代价与度量

**代价。**

- 顶层上下文变小，但每个 worker 自己要付系统提示 + 工具 schema + 历史；如果 worker 常驻且数量多，总 token 会上升。
- 多一层 LLM 调用意味着延迟与失败点增加；快路径必须保留，不能所有事都启 worker。
- 审批归属、队列、取消、恢复都会增加实现与测试面积。

**因此验收指标不应是"总 token 变少"**，而应是：

- 错误设备调用率；
- 多步任务成功率与人工介入率；
- 顶层上下文峰值；
- 审批等待时间与误批率；
- worker 队列长度、取消传播成功率；
- 断线后的恢复正确率。

如果目标纯粹是省 token，现有的 `use_hand` 元工具比 worker 更便宜；worker 的收益是隔离、正确性、并行和可解释性。

## 12. IM 场景：worker 最合适的入口

IM 是这套结构最强的落地场景，因为它把约束放到了最大：手机、碎片时间、不能盯着终端、消息可能延迟或重复。用户不可能在 IM 里看工具调用和长日志，助理必须薄，worker 必须能自己把活干完并汇报。

**助理不是一个新的 IM bot。** 它仍然是同一个 Mind conversation，只是换了一个 Face 适配器和一份 channel profile。否则"在手机上聊到一半，坐到电脑前继续"这条产品主线就断了；IM 适配器只负责鉴权、线程映射和消息翻译，编排与 worker 都在 Mind 里，这样 TUI、Web、IM 共用同一套会话、审批和审计。

```text
IM 消息
  → Face 适配器：验发件人 / 映射 thread / 去重 / 短批次合并
  → conversation（channel profile：只有 status / delegate / cancel / approve，没有设备工具）
  → 快路径 device.run，或慢路径 delegate(device, brief)
  → 设备 worker（只有该设备的工具）
  → 有界报告
  → 助理汇总成一条 IM 回复
```

IM 会把三件事从"可选"变成"必须"：

1. **入口的 trigger 处理**：按平台 message id 去重、thread → conversation 映射、1–3 秒的短批次合并（用户常把一句话拆成三条）、allowlist / mention 规则、忽略自己和其它 bot。没有这一层，助理会被碎片消息淹没。
2. **审批推送与裁决**：审批必须带 approval id、以消息形式推到同一 thread、可等待、可重复提醒；不能把自由文本 "yes" 当裁决，也不能用 2 分钟 TTL 把等人的审批判死。IM 的审批是结构化的，不是聊天里的语气词。
3. **报告策略**：收到时 ack 一条，完成或阻塞时各一条，中间不刷进度；只发摘要，完整日志留在 Face/存储里按需看。IM 的噪声成本比 TUI 高得多。

安全边界：

- 发件人身份必须由适配器验证并映射到 Face principal，不能信显示名；
- 转发内容、群聊里的他人消息都按不可信数据处理；
- IM 账号被接管等于设备控制权，敏感操作要有额外确认或二次认证；
- 发到 IM 的只应是摘要，不应该是原始日志、路径和凭据。

**不要在 IM 适配器里编排 worker。** 适配器一旦开始决定"派给哪台设备"，TUI 和 IM 就会长出两套逻辑；编排必须留在 Mind。直接和 worker 对话/steer（回复某条 worker 线程直接进入 worker 上下文）是 v2，首版由助理中转。

如果 IM 是先发场景，适配器、conversation/thread 映射、审批推送可以先于厚 worker 落地；它们和 worker 的 P1 可以并行，但审批与报告的协议要先定。注意 [`face-protocol.md`](face-protocol.md) 目前把"所有 IM 平台适配"列为 Alpha 非目标，这是一个产品排序决定，不是架构阻塞。

## 13. 待决策

1. Worker 默认按任务创建，还是按设备常驻？本文建议按任务 + 按需复用。
2. 跨设备能力给顶层，还是允许 lead worker 临时持有？本文建议默认只给顶层。
3. 快路径是否保留 `use_hand` 作为底层实现，还是完全隐藏？建议保留为内部机制，不暴露给 worker。
4. Worker 用哪个模型与预算？是否允许每设备 profile 指定更便宜的模型？
5. 审批 scope 与离线策略：`(conversation, device, tool)` 是否足够？后台等待是否延长 TTL？
6. 命名：代码里已有 `pending worker`，新概念建议用 `device agent` 或 `node agent`，避免 grep 混淆。
