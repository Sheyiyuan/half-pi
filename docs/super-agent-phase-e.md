# Super-agent E 阶段规则驱动落地计划

操作方在 Mind 绑定一条规则，关注一个会话、一台 Hand 和一组指定的后台任务。Hand 确认其中一个任务失败后，Mind 根据 B2 已提交的终态报告生成一条可追溯的规则报告。用户可为这条规则单独开启有时限和预算的只读分析，并在原会话查看或取消委派。新的报告入口以本地只读跟随模式首发，沿用同一套 Face 权限和游标。 [Super-agent 路线图](super-agent-roadmap.md#e--规则驱动) [B 阶段](super-agent-phase-b.md) [D 阶段](super-agent-phase-d.md)

## 合并顺序

| PR | 合并依赖 | 完成条件 |
| --- | --- | --- |
| E1 任务失败规则与报告 | B5 | 可信任务失败每次逻辑匹配产生一条可由 Face 恢复的规则报告 |
| E2a 规则来源与显式授权 | E1、D4 | 规则可记录、撤回和复核自动分析授权，Face 可区分规则来源与父 Chat 来源 |
| E2b 自动分析与报告证据 | E2a、C5 | 一次匹配最多入队一个只读 Worker，其分析结论可作为后续用户 Chat 的有界证据 |
| E3 本地报告跟随入口 | B5、B6 | 用受限 Face 凭据跟随原会话报告，断线后从持久游标补读 |

E3 可与 E1、E2 并行，初版消费 B 阶段的任务和审批报告，能力协商通过后接收规则和委派报告。发布验收同时检查 TUI 和跟随入口。外部 IM 渠道按实际需求单独选型和授权。 [Face 协议](face-protocol.md#会话报告) [IM 适配场景](device-worker.md#12-im-场景worker-最合适的入口)

## 启用方式

在 Mind 的 `config.toml` 中添加以下配置并重启。把示例中的会话、Hand、主体和任务 ID 替换为当前 Mind 已有的记录。主体使用 `half-pi-mind face list --format json` 返回的持久 ID。更改规则范围或有效期时提高 `revision`。同修订重启会继承已提交的处理水位。

```toml
[rule]
enabled = true
id = "failed-builds"
revision = 1
conversation_id = "build-conversation"
hand_id = "build-hand"
principal_id = "42"
task_ids = ["existing-task-id"]
expires_at = 2030-01-01T00:00:00Z
auto_analysis = false
```

自动分析需要已配置的 `[delegation]` Worker 和 `rule.auto_analysis = true`。规则主体协商 `reports.v1`、`rule_reports.v1`、`delegations.v1` 和 `rule_analysis.v1` 后，通过 Headless 发送 `face.rule.analysis.set`。初次授权用 `expected_revision = 0`，续签或撤回使用上一次回执的修订。默认只读任务状态。需要读取结构化结果时，在透明模式请求 `allow_result = true`，Worker 仍遵守 D5 的人工裁决策略。

在 TUI 当前会话的 `/reports` 打开规则分析报告详情，按 `r` 将引用加入可编辑草稿。补充问题后按 Enter 发送。Mind 仍会按当前授权核对报告和已读取证据，并审计实际加入模型上下文的报告。 [TUI 报告详情](../modules/half-pi-face/internal/tui/reports.go)

本地跟随用单独的 Face 凭据读取报告。以下命令把报告摘要写到标准输出，并在每次写出后更新指定的游标文件。

```bash
half-pi-face --config /path/to/report-face.toml --mode report-follow \
  --conversation BUILD_CONVERSATION_ID --cursor-file /path/to/build-report.cursor
```

## E1 从可信任务失败生成报告

### 规则范围与输入

首发每个 Mind 实例启用一条由本地管理入口配置的报告规则。规则记录稳定 ID、修订版、会话及组、Hand ID、指定的已有任务 ID、授权主体、启用时间和有效期。试点只匹配所选任务的 `failed`。操作方启用规则时，Mind 核对各任务的会话与设备归属，以及所绑定持久 Face 主体当前的 `face:sessions:read` 和 `face:tasks:read`。规则期限和扫描参数的首发值在发布验收中确定。 [现有 Mind 管理入口](../modules/half-pi-mind/internal/management/service.go) [任务持久模型](../modules/half-pi-mind/internal/store/remote_task.go)

以 B2 在确认任务终态时同事务写入的 `task_terminal` 报告作为持久事件。`report_id` 是来源 ID，`sequence` 用于追赶顺序。评估只接收 `subject_kind=task`、`outcome=failed` 且来源任务的 `terminal_source=hand`、设备和会话均匹配的报告。判断窗口使用 Mind 保存的报告创建时间，Hand 的完成时间用于展示。首次启用和显式改版从当时的来源水位开始，Mind 重启从原水位续读。 [任务终态与报告事务](../modules/half-pi-mind/internal/store/remote_task.go) [报告存储](../modules/half-pi-mind/internal/store/conversation_report.go)

### 评估、去重与投影

- Mind 定期按序号升序有界扫描，从规则持久水位追赶。`SubscribeConversationReports` 可提前唤醒扫描，重启或通知丢失以持久查询补齐。扫描只消费已提交任务终态，可靠性不依赖 Face 在线。 [报告订阅](../modules/half-pi-mind/internal/store/conversation_report.go)
- 同一事务复核规则修订、期限、权限、会话和来源，写入由 `(rule_id, source_report_id)` 唯一约束的触发记录、独立规则报告和处理水位。普通不匹配只推进水位。事务失败从原位置重试。在来源仍可重放期间保留触发去重记录。批量大小建议先用 32 条，用固定负载测积压、追赶延迟和退避后定版。
- 规则报告建议采用 `rule_trigger` 主体与 `rule_match` 类型，`failed` 表示来源任务失败。报告携来源状态证据引用，触发记录可追溯到规则修订及 B2 来源报告。持久与出站数据只包含必要标识和状态，日志正文通过现有受控入口读取。E1 的规则评估、报告投影与追赶使用确定性逻辑，验收的新增模型和工具调用数均为零。 [报告契约](../modules/half-pi-mind/internal/reports/report.go)
- Face 增量协商 `rule_reports.v1` 与 `reports.v1` 后才可收到该主体的列表项及 `report.changed`。查询、订阅和游标锚点采用同一会话、组、主体和任务读取权限谓词，过滤在分页边界计算前完成。TUI 与 Headless 验证新主体、报告类型及引用。 [报告网关](../modules/half-pi-mind/internal/facegateway/reports.go) [报告协议类型](../modules/gateway-core/protocol/face_reports.go)

**验收**覆盖来源重复投递、Hand 先后完成顺序与 Mind 确认顺序不同、提交后提示丢失和 Mind 重启。用事务故障分别验证触发、报告和水位一起回滚，以及提交后重放只返回原触发。混入跨会话或跨设备任务、旧库缺来源的任务、已取消任务和规则及委派报告，检查仅合规任务失败命中。关闭 Face 后让任务完成，另一台 Face 可查到同一规则报告 ID。

## E2 为单条规则开放自动分析

### E2a 规则来源与授权

- 自动分析由具备显式规则管理权限的已认证 Face 开启，新增 `face:rules:manage` scope。`face.rule.analysis.set` 提交 `request_id`、规则 ID、预期修订、有效期和证据范围，也可撤回授权。预算由 Mind 固定为首发上限。当前身份需同时有会话读、任务读和 Chat scope。命令以持久主体和请求 ID 去重，并检查修订是否仍有效。Mind 保存稳定主体 ID 及授权修订。授权绑定会话、组、设备和工作区摘要。报告规则与自动分析有独立开关，自动分析默认关闭。 [现有 Face scope 校验](../modules/half-pi-mind/internal/store/face_token.go) [D 阶段当前权限复核](../modules/half-pi-mind/internal/store/delegation_evidence.go)
- D1 继续以真实父 Chat 和有效回执为接纳条件。规则委派使用内部接纳入口，以 `rule_trigger` 投影触发 ID 和来源报告，持久记录同时保存规则及授权修订。增量迁移保留既有委派、步骤、审批绑定、取消回执和序号。规则行通过保留的内部键复用原唯一约束，以独立接纳记录中的唯一触发 ID 去重。 [D1 接纳事务与现有约束](../modules/half-pi-mind/internal/store/delegation.go) [真实父 Chat 绑定](../modules/half-pi-mind/internal/delegation/admission.go)
- 建议通过 `rule_analysis.v1` 与 `delegations.v1` 协商开放规则分析授权、来源和复用的 D4 查询、取消接口。规则来源有自己的检索标识，父 Chat 过滤只匹配真实父 Chat 来源。规则委派及其终态报告在失去可见性或低版本连接上于分页前过滤。通过 E2a 兼容验收后，再启用 E2b 生产端。 [D4 网关](../modules/half-pi-mind/internal/facegateway/delegation.go) [D2 调度与取消](../modules/half-pi-mind/internal/delegation/scheduler.go)

### E2b 从触发入队并交付分析

- 自动分析复用已启用的 D Worker runtime，从授权启用时的触发水位开始消费。同一事务重新核对授权、触发来源及预算，写入唯一的分析接纳记录、预算预留、D2 队列项及必需审计。报告规则在 E1 已给出基础报告。权限、窗口、容量或额度不满足时，分析记录保存稳定原因，基础报告仍可读。存储暂时失败保留重试窗口，提交成功后才通知 Scheduler。 [D2 接纳额度](../modules/half-pi-mind/internal/store/delegation_execution.go) [D1 审计事务](../modules/half-pi-mind/internal/store/delegation.go)
- 共用 D2 的全局及每 Hand 槽位和主体配额。首发建议每规则最多一个未终态分析，固定间隔至少 15 分钟，每 UTC 日最多 4 次接纳。单次沿用 D3 上限，最多 4 轮模型、8 次证据查询、90 秒执行和 24,000 个累计 token。入队使用原子预算预留，拒绝入队的旧触发在额度恢复后保持原判定。上线前按固定负载校准首发值。 [Worker 模型与证据预算](../modules/half-pi-mind/internal/delegation/worker.go)
- Worker 的证据只来自触发的一个任务。首发工具目录以 `get_task_status` 为基线，显式授权透明模式且来源任务保留 C2 工作区与工具契约摘要时，可加入有界的结构化结果读取。每次请求模型、读取证据、交付模型和提交结论前，核对当前规则、原主体和来源任务，沿原认证 Hand 连接重新核对工作区及契约。需要人工裁决的读取以 `approval_required` 收束，用户可在原会话通过 D 阶段显式委派。规则授权只覆盖自身明示的只读动作。 [D3 证据适配](../modules/half-pi-mind/cmd/half-pi-mind/delegation_evidence.go) [D5 单次审批](../modules/half-pi-mind/internal/delegation/worker_approval.go)
- 关闭自动分析、撤权或过期后停止新接纳。已排队、正在运行的分析沿同一 D2 取消和对账路径收束，Mind 重启只领取原授权仍有效的 queued 记录，running 按 D2 生成中断报告。规则报告和 Worker 终态只供查询及后续 Chat 读取，E1 的来源谓词只接受原始任务失败报告。 [调度恢复](../modules/half-pi-mind/internal/delegation/scheduler.go) [D5 恢复与报告](../modules/half-pi-mind/internal/store/delegation_approval_recovery.go)
- 用 D 阶段的委派详情和终态报告交付分析。C5 只为用户显式关联的规则分析报告扩展候选，沿用 Chat 接纳水位和预算约束。显示或注入结论前复核实际读过的所有证据及当前可见性。权限不足时只给可读的状态摘要。模型请求审计记录实际附带的报告 ID 与摘要，保留 Chat 自身的触发身份。 [C5 上下文](../modules/half-pi-mind/internal/agentcore/report_context.go) [报告水位与筛选](../modules/half-pi-mind/internal/store/conversation_report.go) [D4 结论投影](../modules/half-pi-mind/internal/facegateway/delegation.go)

**验收**覆盖重复和并发事件、预算竞争、入队事务回滚、queued 宕机与 running 宕机。比较 SQLite 的触发记录、预留、委派 ID 和终态报告数，断言同次逻辑触发只入队一次。离线 Face 的有效授权继续生效，删除并重建同 label、撤权、禁用、过期及跨设备或工作区变化均按当前授权处理。断言需要 D5 审批的工具派发次数为零。运行期的原始任务、规则报告和已结束的 Worker 均可独立查询，派生报告回流后新入队计数保持不变。

## E3 增加本地只读报告跟随入口

首版在 Face 二进制提供报告跟随模式，建议以 `--mode report-follow --conversation <id>` 进入。沿用加密 Face 连接和单独的只读凭据，调用正式的 `face.capabilities.get`、`face.subscribe` 与 `face.report.list`。进程按已授权会话输出报告摘要和稳定 `report_id` 的 JSONL。证据通过原接口按需查询，聊天继续由同一会话的 TUI 或 Headless 交互。 [Face 客户端入口](../modules/half-pi-face/cmd/half-pi-face/main.go) [Face 加密客户端](../modules/half-pi-face/internal/client/client.go)

- 每次连接先协商能力并订阅，再按会话和当前持久主体读取报告。提示只唤醒拉取，游标以已输出的最后一条报告 ID 为准，按 `after` 继续。初次使用从最近可见页开始，恢复锚点失效时明确提示缺口并获取最近可见页。权限变更后按当前 scopes 查询，持久游标绑定服务端、主体和会话。
- 使用单独的本地游标文件保存检查点，完整写出每条报告后再推进。输出与检查点之间中断时允许重吐同一 `report_id`，下游据此去重。出站队列和重连退避有界，订阅漏提示由低频补查恢复。B6 审批过期作为报告摘要交付，裁决通过现有授权入口完成。 [B5 报告恢复](super-agent-phase-b.md#b5-在-face-展示报告并跑通首发场景) [B6 审批终态](super-agent-phase-b.md#b6-持久呈现审批过期与重启中断)

**验收**覆盖输出成功后检查点写入前崩溃、重复或迟到提示、丢提示、慢下游、权限撤销、错误游标、审批过期以及旧 Mind 提供的能力集。TUI 与跟随入口查询同一会话，读取到相同报告 ID，TUI 可继续聊天。规则与委派报告按各自的协商范围出现。

## 发布与回退验收

| 层级 | 验收条件 |
| --- | --- |
| 规则与权限 | 各 PR 跑受影响模块的 `go test -race -count=1 ./...` 和 `go vet ./...`。事务回滚、授权变化、并发额度扣减、重启、停用和游标隔离有确定性测试 |
| 真实进程与 Docker | 复用 Scripted Provider、临时 SQLite、双 Hand 独立工作目录与双 Face 场景。合并前跑 `make test`，记录来源结束到报告可查延迟、积压深度、规则及委派报告数、实际模型轮数和错误设备派发次数 |
| 协议兼容 | 覆盖旧 Face 与新 Mind、新 Face 与旧 Mind、追加能力协商及重复订阅。出站能力确认先于新类型事件，旧客户端只收到已协商的投影 |
| 增量升级 | 从 D5 数据库迁移后，继续查询历史委派、审批、B2/B6 报告和旧取消回执。规则启用的水位、额度与分析接纳记录跨重启保持稳定 |
| 停用与回退 | 先关自动分析，再按需停用规则评估，沿 D2 查询、取消或收束已有分析。发布前验证回退到可识别规则来源且生产端关闭的 E2a 兼容版本。需要退到 D 阶段二进制时使用升级前备份的独立副本，保留 E 阶段原库及回退窗口记录 |

### CI 发布门禁

`Release` 在生成跨平台发布包及推送容器镜像前，必须通过 `Release compatibility`。也可从 GitHub Actions 单独手动运行这一验收。它使用 D5 Mind、Face、Hand 创建真实旧库，验证新版 Face 可读取 D5 报告、D5 Face 在升级后仍可读、分页和跟随游标可恢复，以及未决审批在迁移期间保持收束。停产验收用候选版本产生一条规则分析后，关闭 `rule.auto_analysis` 并换用固定的 E2a Mind，检查旧报告和委派仍可查、离线期间的失败可补报、新匹配未触发新的分析入队和模型调用。 [发布门禁](../.github/workflows/release-compat.yml)

在 GitHub 仓库的 Actions variables 配置以下发布输入。输入缺失或归档校验失败时，发布作业会被阻断。

| 变量 | 取值 |
| --- | --- |
| `HALF_PI_D5_BASELINE_URL` | Linux amd64 的 `half-pi-d5-linux-amd64.tar.gz` 的 HTTPS 下载地址。归档根目录包含 `face`、`hand` 和 `mind`。归档由 D5 已验收产物生成，SHA-256 固定在验收脚本中。保留该归档原件 |
| `HALF_PI_E2A_COMMIT` | 本仓库可检出的独立 E2a 回退基线完整提交 SHA。该基线支持在关闭自动分析时查询已有规则来源和授权，并可打开候选写入的数据库。门禁从该提交重新构建 Mind |

本地 Linux amd64 可提供同一个 D5 归档和单独构建的 E2a Mind，运行相同的发布验收。

```bash
HALF_PI_D5_BASELINE_ARCHIVE=/path/to/half-pi-d5-linux-amd64.tar.gz \
HALF_PI_E2E_PHASE_E2A_MIND=/path/to/e2a/mind \
make test-release-compat
```

普通 `make test` 在未指定 E2a Mind 时以当前候选关闭自动分析，验证配置停产。Hand 独立升级的协议基线与顺序见 [Mind 与 Hand 的版本兼容和部署](face-protocol.md#mind-与-hand-的版本兼容和部署)。

首发通过后按固定负载记录 P95 报告延迟、自动分析费用和人工介入次数，再决定扩大规则规模。试点默认关闭，逐步开启一条报告规则与单条规则的自动分析。 [现有 B 阶段进程验收](../modules/half-pi-mind/e2e/phase_b_reports_test.go) [D 阶段进程验收](../modules/half-pi-mind/e2e/phase_d_delegation_test.go) [测试入口](../Makefile)
