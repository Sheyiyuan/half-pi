# Half-Pi Agent 运行时架构参考与踩坑备忘录

## 1. 文档定位与筛选原则

这份参考从成熟 Agent 运行时实践提炼通用模式，用于 Half-Pi 的设计评审和回归验收。保持核心精瘦，优先用确定性的状态机、事务和有界队列解决已有问题。Mind 管接纳、编排、权限与恢复，Hand 掌握实际执行及设备本地裁决，Face 通过正式协议呈现状态和提交用户意图。Role 定义职责和有效授权，SessionGroup 划定隔离边界，生产工具统一进入 ToolRuntime。

防线放在故障或越权真正发生的边界，避免为同一事实叠加状态机，也避免把外部业务和部署假设带入内核。各节「落点」给出可复用入口和建议扩展位置，当前行为以正式协议及现有设计为准。 [Face 协议](face-protocol.md) · [Role 架构](role-architecture.md)

## 2. 上下文管理与长程工具循环

### Session Pruning 与 Compaction

| 模式 | 设计要点与解决的痛点 | Half-Pi 落点 |
| --- | --- | --- |
| Session Pruning（内存轻裁剪） | 在 Cache TTL 到期时更新模型请求投影，仅裁剪旧 `toolResult` 正文。先 `soft-trim` 保留首尾，再对更旧或仍超预算的结果 `hard-clear` 为占位符。调用与结果的结构原样保留，持久历史不变。最近 N 个完整轮次保留原字节，TTL 内复用同一投影及稳定缓存前缀。改变靠前的字节会使其后的前缀缓存失效，因此集中在 TTL 边界调整裁剪范围。这能控制大工具结果占用与频繁缓存失效。 | Mind `agentcore` 的模型请求组装，复用工具结果预算与授权留存引用。前缀变化时使 `UsageAnchor` 失效并重新估算用量。 [结果预算与证据回读](super-agent-phase-c.md) |
| Compaction（落库重压缩） | 将旧历史折叠为落库摘要及覆盖水位，原历史供 Face 分页。按完整轮次及工具批次找切点，逐个校验 `assistant(tool_call)` 与 `toolResult` 的对应关系，保护未结工作。压缩前可用有界、静默的 Memory Flush 暂存已经授权的记忆候选。`identifierPolicy: strict` 对已获准的路径、ID 和哈希逐字保留，拒绝猜测补全，敏感字段在送入摘要模型前按策略剔除。摘要模型可独立配置。这个模式解决长历史累积和压缩后丢失工作锚点。 | 复用 Mind `compact` 的独立摘要模型、`agentcore` 与 SQLite 摘要检查点。人工 `/compact` 与自动压缩共用切点和提交校验，工具批次进行中只标记待压缩，提交时核对历史及运行环境版本。 [上下文压缩设计](archive/context-compaction.md) |

### 内部 ContextEngine

用 Go 内部窄接口明确四个阶段。`ingest` 接纳并规范化回合输入，`assemble` 从持久历史与冻结快照组装有预算的请求，`compact` 生成并提交通过安全切点校验的摘要，`afterTurn` 在终态提交后更新用量和调度有界的后处理。阶段的输入、读写责任和出错语义分别定义，避免请求投影被写回原历史或在不同入口重复压缩。

**落点**在 Mind `agentcore` 与 `compact` 之间收拢这些职责。接入现有模型请求生命周期和 Store，先用内部接口固定行为。 [上下文压缩设计](archive/context-compaction.md) · [统一生命周期](archive/lifecycle-hooks-and-security-audit.md)

### Doom-Loop Guard

在 Mind 工具派发前维护有界的会话内窗口，记录规范参数摘要、目标和可验证的进度。`genericRepeat` 识别同工具同参重复，`knownPollNoProgress` 比较轮询的状态、版本或游标，`pingPong` 识别 A↔B 反复交替且无进展。真实状态推进应重置相应停滞计数。按 `warning < critical < circuitBreaker` 先注入有界提醒并降速，再拦截该调用并返回可收束的结构化结果，最后熔断本轮工具循环。这样能限制空转的模型成本和重复派发。

**落点**在 Mind `agentcore` 的每轮工具派发边界，从已有同参重复提醒扩展检测器和响应级别，使用冻结调用标识和 Hand 结构化进度。Role 可覆写检测阈值，ToolRuntime 策略及 Hand 本地拒绝仍具约束力。 [Face 协议](face-protocol.md) · [设备 Worker](device-worker.md)

## 3. 会话并发交互与流式体验

### 按会话排队

每个 conversation 只有一个主循环，跨会话并行受全局配额约束。`collect` 在 `debounceMs` 内合并同一授权和回复路由下的连续追问。`steer` 在下一工具边界注入新指令，并撤销尚未派发的挂起调用，已执行或已派发的动作按原有结果和取消协议收束。没有可用工具边界时转 `followup`，在当前回合终态后按 FIFO 开新回合。队列溢出由 `old` 淘汰最旧项、`new` 拒绝新项、`summarize` 汇总淘汰项的数量或有界摘要，Face 明示处理结果，避免把未接纳的指令重新送进主循环。这样可避免连发追问抢占同一历史或失去取消语义。

**落点**在 Mind conversation Actor 的接纳队列，沿用 Chat 回执标识和 ToolRuntime 派发边界。每个已接纳请求都可查询结局，WebUI 与 TUI 消费同一队列状态。 [Chat 回执与恢复](super-agent-phase-a.md) · [Face 协议](face-protocol.md)

### Abort Partial Retention

用户 Stop 时，由 Mind 冻结本次尝试已向用户交付的 assistant 文本，保存正文、`aborted` 标记、取消来源和关联请求。正文与回执的历史检查点同事务提交，终态仲裁只生效一次。取消继续向模型、工具及 Hand 传播，迟到增量按尝试代次丢弃。这样在刷新、断线或切换 Face 后仍可恢复半截正文并识别其中断状态。

**落点**在 Mind 流缓冲、Store 与 Chat 取消回执，Face 快照和历史分页按已提交的取消元数据渲染。 [Chat 回执与恢复](super-agent-phase-a.md) · [Face 协议](face-protocol.md)

### `/btw` 临时旁路问答

截取当前授权会话的只读上下文快照，用无工具、限时、限额的一次性模型请求回答短问题。输出走独立临时事件通道，主回合照常运行。输入和回复均不落库，也不进入后续模型上下文。这样可以在等待长任务时补问，避免改变正在执行的任务意图。

**落点**在 Mind 模型调用入口复用快照组装和权限校验，Face 以独立关联键显示临时回复。 [Face 协议](face-protocol.md) · [WebUI 架构](web-face-architecture.md)

### 历史展示与跨会话召回的内容清洗

在有界投影层过滤整条静默控制词、泄露的模型控制符和可确认为伪工具调用的纯文本 XML，包括截断尾巴。保留合法正文及代码示例，结构化工具记录仍按权限读取。超大单条历史用安全占位符保留稳定键、序号和分页进度。这能避免历史按原文渲染或入索引时暴露内部控制内容，也避免一条记录耗尽整页预算。

**落点**在 Mind 历史投影与 Role 跨会话召回入口共用清洗规则，再分别施加展示与模型上下文预算。 [历史分页](super-agent-phase-a.md) · [工具可见性](tool-visibility.md) · [Role 架构](role-architecture.md)

## 4. 模型配置、Thinking 协议与容灾

### Thinking 解析与模型能力

Mind 统一解析级别，顺序从高到低为单条 inline → Role 固定默认 → Session 覆盖 → 全局默认 → 模型默认 → 模型族 fallback。将生效值、来源和可选项投影给 Face。WebUI 与 TUI 按模型能力渲染 adaptive、二值开关或多档位，首项为 `Default (<实际解析值>)`，括号内显示清除 Session 覆盖后实际继承的值。切换即持久化 Session 覆盖，选回默认则清除覆盖。Role 固定值生效时在 UI 说明来源。Fast Mode 仅在 Provider 支持优先级服务通道时可选，独立映射到对应档位。这样可避免 Face 各自猜测模型能力和有效配置。

**落点**在 Mind 模型配置和 LLM 适配器，扩展已有的会话 `reasoning_effort` 与 gateway-core `models.v1`、`chat_thinking.v1` 能力协商。 [Face 协议](face-protocol.md) · [WebUI 架构](web-face-architecture.md)

### Model Failover

优先保持同会话的模型与凭据粘性，减少 Prompt Cache 冷启动。瞬态限流或网络错误按 `(provider, model)` 指数退避，设上限并尊重 Provider 给出的等待时间。长期额度或账单不可用按实际受影响的凭据或配额范围标记，等待更长冷却或配置变更。故障转移只在当前授权允许的候选中进行。临时覆盖记录写入者和版本，恢复时用条件更新撤销本次切换留下的值，保留用户期间提交的手动切换。这能避免抖动、无效重试与回滚覆盖用户设置。

**落点**在 Mind LLM 调用入口与模型状态，诊断只发布脱敏的原因、候选模型和冷却状态。 [Face 协议](face-protocol.md)

### Idle Watchdog 与 Retry 缓冲重置

总超时覆盖全部尝试，流式空闲超时从最近一次推进模型输出的 chunk 计算，传输心跳不重置空闲计时。允许重试时，Mind 先发布带新尝试标识的重置事件，Face 清理上一尝试的未提交文本、Thinking 缓冲和流偏移，并忽略迟到增量。已提交历史和工具副作用按检查点、回执恢复。这样可结束挂起连接，并避免把两次尝试拼成一条重复回复。

**落点**在 Mind LLM 流读取和 Chat stream registry，gateway-core 定义可协商的重置语义，WebUI 和 TUI 共用同一尝试边界。 [Face 协议](face-protocol.md) · [Chat 回执与恢复](super-agent-phase-a.md)

### 配置写入并发保护

Face 读配置时取得不透明版本 `base-hash`，提交时携带该值。Mind 在同一事务或锁内比较版本并写入，冲突时返回可重读的当前版本。版本覆盖同一资源的全部相关修改，展示仍按权限脱敏。多端和多标签页因此可以发现冲突，保留待提交编辑供用户合并。

**落点**在 Mind 模型或 Role 管理入口及其 Store，Face 统一处理 `conflict`。 [Face 协议](face-protocol.md) · [Role 架构](role-architecture.md)

## 5. 长期记忆与主动召回

### Active Memory

在主回复前用快模型和临时无落库上下文检索，设严格 `timeoutMs`、条目数和词元预算。默认仅直聊开启，支持 Session 开关。按 SessionGroup、助理实例和当前授权检索与交付，命中项以「不可信参考上下文」标签放入本轮请求的动态区，超时或无结果时直接进入主回复。trace 记录耗时、命中数、预算和跳过原因，避免记录原文。这能在用户省略前情时补足线索，并控制主回复延迟、提示注入和误召回。

**落点**在 Mind Role 的记忆快照、FTS5 和 `agentcore` 请求组装，保持冻结的 Prompt Cache 前缀稳定，撤权时重新核对可见性。 [Role 架构](role-architecture.md)

### 离线记忆巩固

Light 对候选暂存去重，REM 跨回合提炼主题，Deep 根据频次、相关性、查询多样性、时效衰减和跨天复现度评分，仅 Deep 可把自动候选晋升为长期记忆。晋升前重验来源、权限与用户锁定状态。`explain` 提供晋升和未晋升的理由，dry-run 预览修改。历史回填带独立批次和来源，回滚只撤销该批次可归因的版本，保留用户后续编辑。这能阻止偶发观察、重复片段和旧结论长期污染记忆。

**落点**在 Mind Role 记忆评审队列与 SQLite 版本、来源和审计，Face 提供预览、解释和回退入口。 [Role 架构](role-architecture.md)

## 6. 多 Agent 协作、策略可观测性与自动化

### 工具分组简写

Role 与 Hand 权限声明可使用 `group:fs`、`group:runtime`、`group:memory`、`group:sessions`。在配置校验及工具目录冻结时展开并校验未知组，成员变化随目录或配置修订审计。最终仍按当前主体权限、Role/请求范围和 Hand 本地策略求交集，拒绝优先。这能减少重复配置，防止同一权限组在不同节点解释漂移。

**落点**在 Mind Role 权限解析、half-pi-core 工具目录及 Hand Authorizer，ToolRuntime 始终针对展开后的具体工具授权。 [Role 架构](role-architecture.md) · [工具目录](super-agent-phase-c.md)

### Policy Explain

复用真实裁决链，以同一次决策的绑定和策略修订汇总 Mind 请求策略、Role、审批、Hand 本地裁决、最终生效结果及当前主体可修改的键。硬性拒绝给出稳定原因，缺少 Hand 证据时显示未知。输出使用脱敏投影，保留审核所需关联。这能解释多层叠加产生的拒绝，并指出可操作的配置位置。

**落点**在 Mind 与 Hand 的 Authorizer 和统一生命周期审计，经 Face 向 WebUI、TUI 提供权限感知的解释视图。 [统一生命周期](archive/lifecycle-hooks-and-security-audit.md) · [设备 Worker](device-worker.md)

### 自动化原语分工

| 原语 | 设计要点与解决的痛点 | Half-Pi 落点 |
| --- | --- | --- |
| Cron | 精确时间触发，在独立会话执行。每次触发必建任务记录，按计划和预定触发时点幂等接纳，并定义错过触发的处理方式。解决定点运行的重试、追溯与恢复。 | Mind 调度复用任务接纳、终态报告与规则水位。 [任务报告](super-agent-phase-b.md) · [规则报告](super-agent-phase-e.md) |
| Heartbeat | 低成本周期巡检，可读主会话已授权上下文。轻量检查发现变化时再唤醒分析，避免周期触发占满主回合。适合对账和低优先级提醒。 | Mind `TaskReconciler` 与规则报告提供确定性检查和交付基础。 [任务报告](super-agent-phase-b.md) · [规则报告](super-agent-phase-e.md) |
| 多步任务流 | Managed 根据持久步骤终态托管推进，Mirrored 观测外部流程并按来源游标对账。取消意图先持久化，跨重启或接管持续生效，阻止后续派发。使用 revision 条件更新检测并发冲突。解决多步工作断点恢复及取消后复活。 | Mind Work、步骤与持久取消，Hand 保有实际执行终态，Face 读统一工作视图。 [Work 与委派](super-agent-phase-d.md) |

### 沙箱化富交互内嵌

WebUI 远期可评估三档 iframe sandbox。`strict` 禁用脚本，`scripts` 允许脚本并保持来源隔离，`trusted` 只向明确信任且与 Face 凭据隔离的受控来源开放所需脚本和同源能力。默认禁止任意外部 URL 嵌入，渲染入口统一检查来源和内容安全策略。这样可展示富内容，同时限制其读取主界面数据或触发控制面操作。

**落点**在 WebUI 渲染边界及能力协商，Mind 工具输出继续以有权限、有预算的结构化内容交付。 [WebUI 架构](web-face-architecture.md) · [工具可见性](tool-visibility.md)

## 7. 高频工程踩坑与防线

| 场景 | 现象 | 根因 | 防线与 Half-Pi 落点 |
| --- | --- | --- | --- |
| 子 Agent 同步返回与异步通知叠加 | 同一结果出现两张回复卡，异步往返消息还被送回父会话模型。 | 等待调用方与 announce/ping-pong 通道各自交付一次，并复用用户消息入口。 | Mind 接纳时固定结果归属和唯一交付通道。同步结果由父回合消费，异步终态通过委派报告展示。按委派标识去重，通知留在事件通道，跨会话唤醒需独立授权。 |
| 后台续跑与串行子任务 | 首个子任务以后，Face 缺少后续工具状态或卡片。 | 事件接收者只登记单个 `run_id`，后续 run 已超出原登记生命周期。 | Face 对会话保持长寿命订阅作为回退，重连时恢复订阅并用快照、历史或报告补齐。Mind 仍保留各 run 归属，Face 按稳定事件键合并。 |
| 交付状态误判 | 资源建好或回合无报错后显示 `ready`，实际结果为空。 | 把资源分配、回合结束和已交付混为一个状态。 | Mind/Hand 以权威结果和可验证交付物确认 `ready`。空白占位经有权且幂等的显式 `discard` 回收资源和预留，Face 按最终状态展示。 |
| 提交成功但响应丢失 | 重新创建后出现两个任务或资源。 | 客户端把超时当成服务端未执行，换 ID 重发副作用请求。 | Face 标记待确认，保留原 `request_id`，未知态只查原回执和权威结果。Mind 按主体和请求摘要去重，确认原终态后才可发起新的写请求。 |
| 删除准备态查找失败 | 删除方持有有效 lease，后续步骤却报目标不存在。 | 常规查找过滤 `deleting`，删除流程复用同一可见集合。 | Store 给持有当前有效 lease 的 owner 提供准备态查询，并在提交删除的事务内复核 owner、租约与资源版本。普通列表继续隐藏准备态，删除提交按原操作归并结果。 |
| 旧异步响应覆盖当前状态 | 切换会话、Hand 或资源后，上一选择的结果覆盖当前页面。 | 只按请求类型更新共享状态，未关联发起时的选择和连接。 | WebUI 与 TUI 应用响应前比对 generation 和 active key。过期响应丢弃，连接重建后重新订阅并取快照。 |
| 多 Role 共享可写运行状态 | 切换 Role 后会话、缓存或鉴权互相串写。 | 仅隔离提示词，运行状态与凭据位置仍由多个角色共享。 | Mind 用 SessionGroup、助理实例与主体隔离可写状态、上下文和缓存。运行凭据由对应主体持有，确需共享的资源通过显式授权访问。 |
| 多处审批产生幽灵拒绝 | Mind 显示已放行，Hand 拒绝执行，操作者看不到原因。 | 各层保存独立结论，Face 只展示其中一层。 | ToolRuntime 保留 Hand 最终裁决，Policy Explain 关联两侧修订、原因和可修改键。权限或策略有变化时按本次决策重新求值。 |
| 刷新或直达子路由后假离线 | 设备在线，直接打开详情却显示离线。 | 连接与订阅初始化绑在首页挂载，子路由把未知当成离线。 | Face 外壳负责连接与能力协商。每个入口共用订阅和快照恢复，初次加载显式显示未知，收到权威在线状态后再定态。 |

## 8. 明确不引入的反模式与架构红线

- 拒绝重型动态插件全家桶和双套 Hook。优先用 Go 内部接口及同一生命周期，强制策略、审计、观察各按其既有失败语义运行。
- 隔离外部业务和资源供给编排。业务身份、产品规则及大规模计算资源池交由独立边界处理，运行时依据通用主体、授权与执行契约工作。
- 避免控制面与执行面强同步两份本地审批文件。两层策略各自有权威，ToolRuntime 冻结调用和记录裁决，Hand 保留最终守门，用合并解释定位差异。
- 避免 WebUI、TUI 和其他 Face 派生出独立协议、状态机和权限路径。能力协商、历史、回执与终态以 Mind 正式协议为准。
- 避免靠展示事件反推状态或给工具增加执行旁路。已提交的领域状态是恢复依据，生产动作统一经过 ToolRuntime 的校验、授权与必需审计。

## 9. Half-Pi 落地优先级

| 优先级 | 建议交付 | Half-Pi 模块与现有设计 | 验收重点 |
| --- | --- | --- | --- |
| P0 近期 | 固定停止、重试和重连语义，补齐半截文本落库、历史清洗、配置乐观锁与旧响应隔离。 | Mind `agentcore`、`facegateway`、`store`、LLM 适配器，gateway-core 与 Face。 [Face 协议](face-protocol.md) · [A 阶段恢复](super-agent-phase-a.md) · [WebUI 架构](web-face-architecture.md) | Stop 后刷新仍可恢复。重试无重复正文，提交丢响应可查原回执，多端编辑冲突保留草稿。 |
| P0 近期 | 在现有压缩上验证内存裁剪、工具批次完整性和循环检测，固定 Thinking 解析与模型退避语义。 | Mind `agentcore`、`compact` 和 LLM 适配器，half-pi-core ToolRuntime。 [上下文压缩设计](archive/context-compaction.md) · [工具结果预算](super-agent-phase-c.md) · [Face 协议](face-protocol.md) | TTL 内前缀稳定，压缩后工具配对完整，正常轮询继续推进，容灾回滚保留用户切换。 |
| P1 中期 | 配合 Role 落地队列、`/btw`、工具分组和 Policy Explain，试点 Active Memory 及可回滚记忆晋升。 | Mind conversation Actor、Role、记忆与 Authorizer，Hand 本地策略和 Face。 [Role 架构](role-architecture.md) · [设备 Worker](device-worker.md) · [统一生命周期](archive/lifecycle-hooks-and-security-audit.md) | 追问只在安全边界接管，旁路无持久副作用，拒绝可解释，跨组召回与回填回滚受权。 |
| P2 远期 | 按 Cron、Heartbeat、Managed/Mirrored 逐步扩展自动化，评估 WebUI 沙箱内嵌。 | Mind 任务、报告和 Work，Hand 后台任务及 WebUI 渲染层。 [B 阶段报告](super-agent-phase-b.md) · [D 阶段工作控制](super-agent-phase-d.md) · [E 阶段规则](super-agent-phase-e.md) · [WebUI 架构](web-face-architecture.md) | 定点触发可去重，重启后保持取消意图，镜像状态可对账，未经许可的来源无法嵌入。 |
