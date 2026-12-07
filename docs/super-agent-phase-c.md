# Super-agent C 阶段落地计划

C 阶段让 Mind 在执行前固定设备和工具合约，在执行后把结果控制在模型预算内。用户可以按引用读回较大的工具输出，并在下一次主动发起 Chat 时继续处理 B 阶段留下的报告。单设备 Worker、委派队列与取消由 D 阶段承接。 [路线图](super-agent-roadmap.md#c--设备执行与上下文) [B 阶段](super-agent-phase-b.md)

Pandoc 和 Typst 的双 Hand 验收已跑通五种文档格式。该基线由部署侧声明设备分工，使用 Docker 共享卷交接 `.typ`。C 阶段复用这组用例检验选机、审批和证据关联，并新增互不共享目录的隔离用例。通用跨 Hand 文件传输与可执行程序发现各自需要独立契约。 [设备 Worker 提案](device-worker.md)

## 合并顺序

| 工作线 | 合并依赖 | 首个可验收结果 |
| --- | --- | --- |
| 设备执行 | C1 → C2 | 同一工具合约贯穿模型、审批和派发。一次绑定只指向一台 Hand |
| 工具结果 | C3 → C4 | 大输出以有界摘要进入模型，授权方可分页读回保留的正文 |
| 报告上下文 | A3 + B1 → C5 | 下一次 Chat 带上当前有权读取的报告，报告到达不会启动模型 |

先并行开发 C1、C3 和 C5 的报告选择与授权接口。C5 合并依赖 A3 的回执接纳事务和 B1 的报告存储，并与 C3 联合验收实际模型请求的预算与指纹。跨 Face 验收使用 B3 对账链路生成的报告及 B5 复用的只读入口。D3 依赖 C2 和 C4，E2 依赖 C5。 [回执接纳事务](../modules/half-pi-mind/internal/store/face_chat_receipt.go) [上下文与指纹](../modules/half-pi-mind/internal/agentcore/context.go)

## C1 统一会话工具合约

在 Core 和执行器的构造入口接入同一作用域目录。默认会话沿用 `DefaultCatalog`。裁剪会话从目录派生模型定义、运行时查找和确定性策略。冻结调用记录目录身份与版本，Reviewer 和 Face 展示使用对应版本的参数投影。目录身份覆盖 schema、确认语义及 Reviewer 和 Face 的投影版本。工具历史继续按接纳时生成的投影和当前权限读取。 [目录实现](../modules/half-pi-core/executor/catalog.go) [Core 初始化](../modules/half-pi-mind/internal/agentcore/core.go) [Mind Authorizer](../modules/half-pi-mind/internal/lifecycle/authorizer.go)

远端工具按设备和真实工具名解析。存在同名本地工具时，以已验证的远端定义识别目标。运行时执行确定性拦截、远端独有工具的显式审批和必需审计，由 Hand 最终授权。目录或投影版本在等待期间变化时拒绝原调用，显式重试按当前权限接纳。原摘要和旧放行只对应原调用。 [ToolRuntime](../modules/half-pi-core/executor/runtime.go) [现有远程入口](../modules/half-pi-mind/internal/executor/local/tool_use_hand.go)

修复双 Hand 实测发现的长提示问题。Chat 正文仍写入原会话，工具 `Purpose` 使用 UTF-8 安全、脱敏的有界投影，并保留请求关联。在 Reviewer 的更短字段限制下同样保持有效 UTF-8，并明确用途信息是否完整。审核信息不足时进入既有人工审批路径。 [Chat 工具调用](../modules/half-pi-mind/internal/agentcore/chat.go) [Reviewer 投影](../modules/half-pi-mind/internal/lifecycle/reviewer.go)

**验收**覆盖默认与裁剪目录、两会话并发、同名异契约工具、Reviewer 和 Face 参数裁剪、等待期间切换目录，以及超过 1 KiB 的中英文 Chat 经正式审批完成一次执行。

## C2 提取绑定设备的单次执行服务

把 `use_hand` 的单次执行提取为 Mind 内部共享服务。调用绑定稳定 Hand ID、已认证连接、经验证的工作区、真实工具名和动态 schema 摘要。通过 `Authority.GetHandInfo` 读取与连接关联的当前能力，缓存随连接替换失效。设备选中后，切换会话默认 Hand 只影响后续调用。 [远程查询与分流](../modules/half-pi-mind/internal/remoteexec/authority.go) [Hand 工具信息](../modules/half-pi-hand/internal/hand/hand_exec.go)

调用沿现有 `PreparedExternal`、审批、Authority 和 Hand 本地守门派发。在等待审批结束后、派发前校验连接、工作区和 schema。设备离线、连接变化、工作区不匹配、合约过期有各自的稳定结果。已接纳且去向未确认的动作继续走现有对账，重连不重放动作。前台 run 与后台任务继续沿各自的状态机收敛。 [RPC 审批绑定](../modules/gateway-core/protocol/rpc.go) [后台对账](../modules/half-pi-mind/internal/remoteexec/task_service.go)

以 `use_hand` 和现有 Face 路径补全接入同一服务。路径补全继续限制于经授权的工作区，单次已明确的查询无需模型轮次。首版沿用现有参数和 wire 摘要。若要把新增合约字段交给 Hand 验证，先单列应用层能力协商与混部测试。 [Face 路径补全](../modules/half-pi-mind/internal/facegateway/completion.go) [混部条件](super-agent-roadmap.md#独立发布项与兼容性)

**验收**覆盖默认设备切换、两个 Hand 的同名不同 schema、审批等待时旧连接断开、新连接换 schema、工作区不匹配、旧 Hand 兼容与本地策略拒绝。直通读取的审计显示零个新增模型请求，后台执行与 B 阶段报告保持一致。

## C3 限制进入模型历史的工具结果

工具结果写入历史前按单条和整批分配预算。载入模型的内容优先保留调用 ID、执行终态和证据引用，再按剩余空间加入脱敏摘要。沿实际请求的角色及序列化结构核算 token，并为工具批的最小回执和最终回复预留预算。初始配置可用单条 4 KiB、整批 16 KiB，均受当次剩余上下文收紧，按固定负载验收后定版。 [工具结果写入](../modules/half-pi-mind/internal/agentcore/chat.go) [Token 估算](../modules/half-pi-mind/internal/compact/estimator.go)

保留正文使用有界采集，首版覆盖 Mind 已取得的合规文本。产物记录稳定 ID、会话、来源调用和 run/task 引用、类型、保留字节数、内容摘要及保留期限。Hand 仍持有后台日志和结构化结果，引用继续走原有证据入口。模型短结果的摘要与保留正文的摘要各自校验。Face 展示仍按工具接纳时和当前权限生成。 [工具可见性](tool-visibility.md) [Compact 投影](../modules/half-pi-mind/internal/compact/projector.go)

首版用有配额的 SQLite 留存溢出文本。消息、产物引用与 Compact 投影在同一事务追加。存证失败时回滚该次提交，再保存准确的执行终态与证据不可用状态。原调用即使已产生副作用，也不因写入失败而重新执行。旧库消息和已有 Compact 节点保留原来读法。 [消息事务](../modules/half-pi-mind/internal/store/message.go) [Compact 事务](../modules/half-pi-mind/internal/store/compact.go)

**验收**覆盖近采集上限的大文本、同一批多工具、UTF-8 临界字节、存储故障、额度耗尽、取消、旧库与 Compact。验证先短后长的混合结果保留后续证据，并在引用预算不足时仍能通过证据列表查找正文。每项核对实际执行次数、模型序列化预算及引用内容摘要，另验证最小终态预算不足时会在进一步派发前停止。

## C4 按权限分页取回证据

提供模型侧 `read_tool_output`，并按 Face 能力协商接入同一只读服务。输入是不可猜测的产物 ID、字节位置和最大页长。调用方每页都接受当前身份、会话、工作区、来源归属和详情权限检查，接纳时的可见性继续限制正文。模型通过本轮发起者权限与会话策略的交集读取，Face 通过该连接的当前权限读取。 [Face 正式协议](face-protocol.md) [现有任务证据](../modules/half-pi-mind/internal/facegateway/completion.go)

返回不可变内容、实际下一字节位置和终止状态。非边界位置给出可识别错误，正常分页以 UTF-8 边界推进。未知与越权查询采用同形错误。对仍有权获知产物的调用方区分过期、存证失败和类型不支持。容量或期限回收正文后，保留最小审计元数据。后台 Hand 日志及结果继续使用现有读路径。C 阶段的证据读取以有界文本为主。 [产物召回提案](super-agent-alignment.md#43-工具输出溢出与召回)

**验收**覆盖重启后用同一引用继续分页、重复页一致、越界、撤权、跨会话、Observer、并行读和回收竞争。任务关联证据的列表和每页正文同时检查来源任务归属、详情模式与 `face:tasks:read`，覆盖仅有通用输出权限和任务权限在分页途中撤销的用例。新增 Face 能力时同步跑新旧客户端组合，并核对最终 JSON 仍在 A2 的页预算内。

## C5 把相关报告带入下一次主动 Chat

在用户 Chat 接纳时固定报告候选的持久序号上界，按待处理事项、与本次显式引用或设备相关的终态及稳定序号排序。复用 B 阶段会话归属和 `face:sessions:read` 检查，任务报告另需 `face:tasks:read`，审批报告另需 `face:approve`。证据读取独立授权。初始注入上限为 8 条和 4 KiB，并取当次模型剩余预算。超出部分保留授权查询入口。 [会话报告存储](../modules/half-pi-mind/internal/store/conversation_report.go) [B 报告授权](../modules/half-pi-mind/internal/facegateway/reports.go)

以独立于用户消息历史的结构化请求数据提供有界结论码、稳定 ID 和经授权的证据引用。原始日志和任意文本留在证据入口。把实际送给 provider 的报告投影纳入请求指纹与接纳审计，冻结 ID、摘要和投影版本。发送前复核当前权限，权限收紧时清除过期选集并重新计算，保持新的模型请求与审计一致。新到报告留待下一次用户 Chat。 [模型请求准备](../modules/half-pi-mind/internal/agentcore/context.go) [模型请求审计入口](../modules/half-pi-mind/internal/agentcore/chat.go)

模型使用记录表示某次已接纳请求携带哪些报告，独立于 Face 已读和报告投递游标。Compact 与断线恢复通过记录解释已发生的选择。仅提交报告或恢复连接时无需启动新的模型轮次。 [B 阶段报告语义](super-agent-phase-b.md)

**验收**覆盖有权与无权主体、发送前撤权、报告晚到、重连与 Mind 重启、超预算、相同消息不同报告集触发指纹变化及 Compact 后追溯。原 Chat 请求回执仍按 A 阶段路径处理。

## 集成验收与发布

Linux 的五模块 race 与真实进程用例已通过。双 Hand Docker 回归分别使用脚本化模型和 DeepSeek 官方 `deepseek-flash`，Markdown、HTML、DOCX、CSV 和 Org 五例均一次通过。验收核对了两台 Hand 的执行顺序、审批绑定和 PDF 内容，DOCX 用例使用 1,495 字节的中文任务提示。真实进程路径补全经正式 Face 入口返回设备工作区候选，并核对零个模型请求。 [路径补全用例](../modules/half-pi-mind/e2e/phase_c_device_test.go)

2026-12-04 修复后以本地 Alpine 测试镜像和脚本化模型重跑。Pandoc 3.7.0.2 与 Typst 0.13.1 在两个 Hand 容器中完成 Markdown、HTML、DOCX、CSV 和 Org 转换与渲染，五份 PDF 通过正文断言并计算 SHA-256。两台 Face 离线后补查到五条报告，十次实际远程执行与十次审批逐一对应。其中一项在 Hand 瞬时写入失败后补交终态。不同 Face 在同一会话使用同一个请求 ID 时分别恢复各自的流与工具记录。五个文档场景合计十五轮模型请求，双 Face 标识用例另用四轮。

| 场景 | 完成条件 |
| --- | --- |
| 确定性双 Hand | 一台转换、一台渲染。两条绑定、两次实际执行、两个授权摘要可核对。受控设备掉线或换 schema 后拒绝旧绑定，重复请求不重复执行 |
| 大输出与切换会话 | 执行产生超预算输出，当前模型能完成收尾。仍有权的 Face 或模型按 ID 取证，撤权连接无法续页 |
| B 到 C 的跨 Face 恢复 | Face 离开后 Hand 结束，Mind 生成一条报告。重新连接可读证据，只有下一次已接纳且有权的 Chat 带上结论，模型请求计数可对账 |
| 真实模型回归 | 复用 Markdown、HTML、DOCX、CSV 和 Org 五例。保留实际任务提示、两阶段审计、拒绝与重试记录、PDF 文本断言及哈希。分别记录设备选错、人工介入、模型请求数和实际执行次数 |

运行时代码 PR 对受影响模块运行 `go test -race -count=1 ./...` 和 `go vet ./...`，合并验收跑 `make test`。新存储采用增量迁移。`[server] disable_tool_output_capture` 和 `disable_report_context` 分别关闭新正文写入和报告注入。已有可授权证据和 B 阶段报告继续可读。 [测试入口](../Makefile) [工具输出证据协议](face-protocol.md#工具输出证据)
