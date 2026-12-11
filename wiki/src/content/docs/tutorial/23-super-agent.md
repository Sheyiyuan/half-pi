---
title: 23. Super-agent：可靠汇报、委派与跨 Hand Work
description: 当任务超越单轮对话、日志超过上下文预算或需要跨多台设备排查时，如何避免静默丢失、上下文爆炸和失控扇出。
sidebar:
  order: 23
  label: 23 · Super-agent 与跨设备协作
---

<p class="stage-marker">阶段 23 · 从单轮工具循环走向可恢复的多设备编排</p>

<div class="bridge">
<p><strong>第 13 章与第 22 章的结论：</strong>后台任务可以跨断线存活，单台 Hand 上的执行也被 OS 沙箱锁住了。</p>
<p><strong>本章要动的那一块：</strong>一旦进入真实的长时间运维或研发场景，三个新问题会同时撞上来：后台任务跑完时 Face 已经离线导致「静默丢失」、一次构建日志几万行直接撑爆主会话上下文、需要同时查两台机器（故障机 vs 正常机）却不想把主对话搞乱或让子 Agent 失控乱改。</p>
</div>

## 为什么「直接开一堆子 Agent 并发跑」会失控

面对复杂排障，最诱人的方案是让主模型随意 spawn 一堆全权限子 Agent，各自去不同机器上翻日志、改配置，最后把全部聊天记录塞回主模型。但在生产环境里，这种做法会迅速撞墙：

<div class="lenses" style="--cols:3">
<section>
<h3>全塞进主循环硬扛</h3>
<p>结构最简单。但两台机器的完整日志一回来就撑爆上下文，后台任务完成时如果客户端掉线，结果也容易淹没在流事件里。</p>
<p class="verdict">上下文爆炸与丢失</p>
</section>
<section>
<h3>无约束多 Agent 自由扇出</h3>
<p>看起来很聪明。但多个子 Agent 并发写同一台设备会产生竞态，审批爆炸、配额失控，重启后更是无法恢复现场。</p>
<p class="verdict">状态与权限失控</p>
</section>
<section class="is-chosen">
<h3>五层递进的 Super-agent（A–E）</h3>
<p>先立住回执与独占锁，再做事务化唯一报告与溢出分页，最后开放受配额约束的只读委派、跨 Hand Work 与确定性规则分析。</p>
<p class="verdict">Half-Pi 的选择</p>
</section>
</div>

<div class="keypoint">
<p>核心设计：<b>先保证「不丢事实、不爆上下文」，再引入「受限只读委派与跨设备编排」。</b>所有跨轮、跨设备状态都落入 Mind SQLite 权威表，不靠内存记忆维持。</p>
</div>

## Super-agent A–E：五步把复杂性拆干净

Half-Pi 没有一次性堆出一个黑盒「超级大脑」，而是按依赖顺序分 A–E 五个阶段逐层落盘：

```mermaid
flowchart TD
    A["Phase A 恢复基础: chat_receipts.v1 + Hand tasks.lock"] --> B["Phase B 可靠汇报: TaskReconciler + 事务化 reports.v1"]
    B --> C["Phase C 设备执行与预算: 溢出脱敏落盘 + read_tool_output"]
    C --> D["Phase D 隔离编排: 单设备只读 Delegation + 跨 Hand Work"]
    D --> E["Phase E 自动化闭环: 失败规则 rule_reports.v1 + report-follow"]
```

### Phase A & B：回执、目录锁与事务化唯一报告

- **持久化回执（`chat_receipts.v1`）**：最终 assistant 消息与回执检查点在同一个 SQLite 事务中提交，并由 `history_pagination.v1` 按 4 MiB JSON 预算分页。客户端重连后不再靠猜，直接查回执就能区分活跃、中断、已提交终态或未知状态。
- **Hand `tasks.lock`**：Hand 在初始化和恢复本地 SQLite 前独占 `tasks.dir` 下的文件锁，彻底杜绝两个 Hand 进程误开同一目录损坏任务表；同时持久化 `hand_principal_id` 实现主体绑定。
- **可靠汇报（`TaskReconciler` + `reports.v1`）**：Mind 的 `TaskReconciler` 默认每 5 秒向在线 Hand 补查未终态后台任务。一旦确认终态（或审批过期、进程中断），**在同一个 SQLite 事务里同时提交任务终态与唯一报告**。即使当时没有任何 Face 在线，用户下次上线仍能按会话与主体权限稳定拉取完整报告，绝不静默丢失。

### Phase C：上下文预算与 `read_tool_output` 分页取证

为了防止单次 `exec_command` 或 `grep` 的几万行输出把主上下文瞬间打满，Mind 对返回给模型的工具结果施加**单条与整批预算截断**：

1. 超出预算的完整输出先经过脱敏，再与消息同事务落盘；
2. 模型在主上下文里只看到有界摘要和溢出提示；
3. 需要深挖某一段报错时，模型调用 `read_tool_output`（Face 侧对应 `tool_output.v1`）按偏移量分页取证，并且每次取证仍复核当前主体权限。

### Phase D：单设备只读 Delegation 与跨 Hand Work

当排障需要翻阅多段长日志而又不想污染主对话时，Mind 引入两层受控编排：

| 机制 | 定位与协议 | 核心约束 |
|---|---|---|
| **Delegation（单设备只读委派）** | `delegations.v1` + `delegation_approvals.v1`；为父 Chat 启动隔离上下文的只读 Worker | 严格只读，按 Hand 与全局配额领取；需要查看敏感详细证据时触发单次审批，**待批期间释放执行槽并暂停执行预算**，获批重新占槽前再次复核设备与权限 |
| **Work（跨 Hand 只读编排）** | `work.v1`、`work_control.v1`、`work_cancel.v1`；跨多台 Hand 执行「失败诊断 + 成功对照」 | 每个步骤复用单设备只读 Worker；已排队尝试可跨 Mind 重启复用；支持持久接管与显式交还（交还只重领未完成步骤，保留已完成步骤与历史）；原发起主体、撤权或本地 CLI `work cancel` 均可永久取消并在同事务提交汇总报告与释放配额 |

### Phase E：确定性规则报告与 `report-follow`

有些故障不需要等用户打开界面才去查。Phase E 允许 Mind 启用任务失败规则：当 Hand 确认某条持久后台任务进入失败终态时，Mind **同事务写入触发记录、规则报告（`rule_reports.v1`）与处理水位**。

- 如需进一步归因，必须由当前持久主体显式授权发起固定额度的只读分析（`rule_analysis.v1`），复用委派调度器与证据复核；
- 当用户在后续 Chat 中显式引用某条规则报告 ID 时，Mind 会复核报告水位与权限，并把模型请求实际携带的报告摘要写入审计，同时以 `<session_reports trust="untrusted_data">` 隔离注入；
- 面向外部自动化或值守脚本，`half-pi-face` 提供 `report-follow` 模式，经加密协议按持久化游标持续输出 JSONL，断线重启后精确续传。

<details class="checkpoint"><summary>检查点：Delegation Worker 等待人工审批详细证据期间，为什么要释放执行槽并暂停执行预算？</summary>

如果不释放槽位，只要几个委派同时卡在「等人类点批准」，整台 Hand 或全局的并发配额就会被彻底占死，其他正常委派全部饿死；如果不暂停执行预算，人类去喝杯咖啡的时间就会把 Worker 的执行超时耗光。释放槽位并在获批重新占槽时再次复核连接、工作区和主体权限，既避免资源死锁，又堵住了审批等待期间权限被撤销的竞态。

</details>

<details class="checkpoint"><summary>检查点：在跨 Hand Work 中执行「交还（hand back）」操作时，已经跑完的步骤会重新跑一遍吗？</summary>

不会。`work_control.v1` 的交还语义明确只重领未完成步骤，已完成步骤的权威状态和历史尝试全部保留。这延续了第 8 章和第 13 章的保守恢复原则：不重复执行已经确认完成的步骤，所有状态推进以 SQLite 权威记录为准。

</details>

## 本章的代价

相比「一个函数调子模型」，Super-agent A–E 引入了回执、对账器、报告表、配额调度和规则水位等多套持久化状态机。换来的是可预测的资源边界：后台任务不丢汇报、大日志不炸窗口、跨设备排障可中断、可接管、可审计且绝不静默升级写权限。

到这里，控制流、长任务和跨设备协作都已经闭环。但还有两类特殊载荷**绝对不能**直接塞进 LLM 对话文本或 SQLite 消息历史：一是大体积二进制文件（图片、压缩包、日志产物），二是 API Key、数据库密码等明文密钥。下一章专门解决这两条数据面通道。

## 实现证据地图

| 证据 | 证明什么 |
|---|---|
| [`remoteexec/task_reconcile.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/remoteexec/task_reconcile.go) | `TaskReconciler` 定时补查与同事务终态/唯一报告提交 |
| [`agentcore/tool_output.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/agentcore/tool_output.go) | 工具结果预算截断、脱敏落盘与 `read_tool_output` 分页取证 |
| [`delegation/scheduler_approval.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/delegation/scheduler_approval.go) | Delegation 配额调度、待批释放执行槽与预算暂停 |
| [`work/types.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/work/types.go) | 跨 Hand Work 模型、接管/交还与取消收束结构 |
| [`rules/evaluator.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/rules/evaluator.go) | 任务失败规则评估、同事务水位推进与 `rule_analysis.v1` |

<nav class="tutorial-progress"><a href="../22-os-sandbox/">← 上一章</a><span>23 / 25</span><a href="../24-artifacts-and-vault/">下一章 →</a></nav>
