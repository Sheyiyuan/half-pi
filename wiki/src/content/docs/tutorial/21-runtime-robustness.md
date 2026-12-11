---
title: 21. Prompt Cache 稳定性与运行时鲁棒性
description: 为什么长会话的成本和延迟会失控，以及如何在死循环、用户中途取消与流式卡死时守住状态与体验。
sidebar:
  order: 21
  label: 21 · Prompt Cache 与运行时鲁棒性
---

<p class="stage-marker">阶段 21 · 让长会话既省成本又扛得住异常</p>

<div class="bridge">
<p><strong>上一章的结论：</strong>上下文压缩用「原文不动、另建投影」守住了有限窗口。</p>
<p><strong>本章要动的那一块：</strong>窗口装得下，不代表 Agent 就能稳定跑完一个长任务。在真实生产里，四个问题很快会浮出水面：每轮重算前缀导致费用暴涨、模型陷入死循环、用户中途点取消把已做完的工作全丢掉、Provider 流式响应突然卡死把整个会话挂住。</p>
</div>

## 为什么「每次拼最新状态进 System Prompt」是个陷阱

做一个长对话 Agent 时，最直觉的写法是在每轮发请求前，把当前时间、安全模式、活跃 Hand、工作区 `AGENTS.md`、最新后台报告全都拼进 `request.System`。但现代 LLM Provider（OpenAI、Anthropic、Gemini）的 **Prompt Cache** 都按**字节前缀严格匹配**：只要 `request.System` 前部变动一个字符，整段缓存全部失效，每一轮都要重新按全价计费并重算首字延迟（TTFT）。

<div class="lenses" style="--cols:3">
<section>
<h3>动态状态全塞进 System</h3>
<p>实现最直观。但安全模式切换、Hand 变更、一条新报告到达都会打穿前缀缓存，长对话的输入费用和首字延迟呈平方级上升。</p>
<p class="verdict">缓存全灭</p>
</section>
<section>
<h3>完全不注入动态上下文</h3>
<p>前缀永远命中缓存。但模型不知道当前选中了哪台 Hand、有哪些可用密钥句柄或刚刚到达的后台任务报告，只能反复调工具盲查。</p>
<p class="verdict">信息失明</p>
</section>
<section class="is-chosen">
<h3>静态前缀 + 尾部增量 XML</h3>
<p><code>request.System</code> 保持 100% 字节不可变；所有动态与低信任数据下沉到消息流尾部，按轮次冻结。</p>
<p class="verdict">Half-Pi 的选择</p>
</section>
</div>

<div class="keypoint">
<p>核心原则：<b>把变化的东西推到上下文最尾部。</b>前缀负责稳定身份与能力契约，尾部负责本轮事实，绝不让低信任数据或瞬时状态污染前缀。</p>
</div>

## `PromptAssembler` 与 `chat_usage.v1`

Half-Pi 在 `agentcore/prompt.go` 中移除了硬编码人设，改由 `PromptAssembler` 按固定段序确定性拼装 `request.System`：

1. **静态前缀（会话期间 100% 字节不可变）**：依次包含 `soul.md`、信任层级说明、精简工具使用原则、静态 10 核心原语定义，以及当前 `SessionGroup` 可见的 Skill 索引。
2. **尾部增量 XML（随当轮历史投影冻结）**：
   - `<runtime_context>`：当前安全模式、默认 Hand、可用密钥元数据 `<available_secrets>`（只含句柄名称，绝无明文）；
   - 工作区 `AGENTS.md`（受字节预算约束）；
   - 本轮用户显式附带的 `@path` 与 `/skill` 引用；
   - `<session_reports trust="untrusted_data">`：明确标记为不可信数据的后台任务/规则报告，防止外部日志借机提示词注入。

为了把「缓存有没有真的命中」变成可观测事实而不是盲猜，Mind 通过 `chat_usage.v1` 协议将每轮的输入/输出 Token 与缓存命中率（Cache Hit）实时投影给 Face（WebUI 顶部以 Cache Hit Pill 展示），一旦某次改动破坏前缀稳定性，立刻暴露。

```mermaid
flowchart LR
    SYS["PromptAssembler 静态前缀 (100% 字节不可变)"] --> REQ["Provider 请求视图"]
    HIST["历史消息 / Context Summary (已冻结前缀)"] --> REQ
    TAIL["尾部增量 XML (runtime_context / AGENTS.md / session_reports)"] --> REQ
    REQ --> STREAM["LLM 流式响应 + Idle Watchdog"]
    STREAM --> GUARD["Doom-Loop Guard 进度指纹检查"]
    GUARD --> DELIV["Assistant Delivery / Abort Partial 提交"]
    DELIV --> USAGE["chat_usage.v1 用量与缓存命中反馈"]
```

## 运行时三道 P0 鲁棒性防线

前缀稳定解决了成本和延迟，但一个在真实网络和模型波动中运行的循环，还需要处理三类必然发生的运行时故障：

| 故障场景 | 朴素做法的问题 | Half-Pi 的 P0 保护机制 |
|---|---|---|
| **模型陷入死循环** | 靠最大轮数硬截断，白烧几十轮 Token 且只剩一条冰冷报错 | **Doom-Loop Guard**：基于稳定进度指纹检测重复无效工具调用，达到阈值后熔断，并经完整的 assistant delivery 管线输出结构化说明 |
| **用户中途取消 Chat** | 直接丢弃本轮内存状态，已跑完的工具结果和已输出的正文全部蒸发，下次重问还得重做 | **Abort Partial Retention**：保留本轮已完成的工具调用/结果与已投递的局部正文，将 partial 内容与 `cancelled` 回执同事务提交，按能力协商向 Face 投影 `aborted` |
| **Provider 流式响应卡死** | 只设总超时（太短会误杀长生成，太长会卡死会话十来分钟） | **Streaming Idle Watchdog**：覆盖 OpenAI / Anthropic / Gemini 流式适配器，仅在连续长时间无新 chunk 到达时触发空闲超时，既不误杀正常长输出，也避免 Actor 永久挂起 |

### 为什么 Doom-Loop 必须走完整的 Delivery 管线

一个容易忽略的细节：触发熔断时，不能直接 `return err` 跳过常规回复收尾。Half-Pi 将熔断说明送入正常的 assistant delivery 管线，这样它同样会经过消息持久化、Lifecycle 审计、回执提交和 Face 终态投影。用户和审计日志看到的是一次有据可查的「受控止损」，而不是一笔莫名其妙的未完成请求。

### 为什么 Abort Partial Retention 必须同事务提交

假设模型已经执行完 `read_file` 和 `grep`，正输出总结到一半，用户点了取消。如果先落盘局部正文、再单独写 `cancelled` 回执，进程一旦在两条写之间崩溃，Face 重连后就会看到一段「像已完成但没有终态回执」的残缺消息。

Half-Pi 把已完成的工具批次、已投递的局部 assistant 正文和 `cancelled` 回执**放在同一个 SQLite 事务中提交**。这样恢复逻辑只需看权威存储：要么整段部分成果与取消回执同时可见，要么干净回退，绝不出现半截孤儿消息。

<details class="checkpoint"><summary>检查点：把当前时间（精确到秒）写进 request.System，对长对话有什么影响？</summary>

会彻底打穿 Prompt Cache。因为每一轮请求的当前时间都不同，`request.System` 的字节前缀每轮都在变化，Provider 只能放弃缓存重新计算全部前置 Token。如果模型确实需要感知时间或动态环境，应该以增量 XML 块放在消息流尾部，让历史前缀保持完全不变。

</details>

<details class="checkpoint"><summary>检查点：为什么不用一个固定的 60 秒总超时来替代 Streaming Idle Watchdog？</summary>

总超时无法区分「模型正在稳定输出长代码」和「上游连接已经半开卡死」。把总超时设短会误杀正常的深度推理或长文件生成；设长则意味着上游断流后 Conversation Actor 的 mutation lease 会被白白占死十几分钟。Idle Watchdog 只计量「相邻两个有效数据块之间的静默间隔」，只要流还在持续吐字就不断重置计时器。

</details>

## 本章的代价

保持前缀字节不可变意味着任何想放进 System Prompt 的新字段都要经过严格审视；保留中断时的局部成果也增加了历史状态机与 Face 渲染对 `aborted` 状态的适配成本。换来的是长会话可预测的缓存命中率，以及在死循环、取消和网络静默下不丢事实、不挂死会话的运行时韧性。

Mind 侧的循环已经稳住了，但工具真正落到远端设备执行时，还有一道更硬的边界：如果一条被放行的命令（比如 `python3` 或 `make`）在子进程里偷偷读 `~/.ssh` 怎么办？下一章看 Hand 的 OS 级沙箱与受控提权。

## 实现证据地图

| 证据 | 证明什么 |
|---|---|
| [`agentcore/prompt.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/agentcore/prompt.go) | `PromptAssembler` 固定段序静态前缀与尾部增量 XML 组装 |
| [`agentcore/doom_loop.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/agentcore/doom_loop.go) | 基于稳定进度指纹的 Doom-Loop Guard 熔断逻辑 |
| [`agentcore/abort_partial_test.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/agentcore/abort_partial_test.go) | Abort Partial Retention 同事务提交与 `aborted` 投影验证 |
| [`llm/idle_watchdog.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/llm/idle_watchdog.go) | OpenAI / Anthropic / Gemini 共享的流式空闲超时守卫 |
| [`agentcore/chat_usage.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/agentcore/chat_usage.go) | `chat_usage.v1` 用量与缓存命中统计投影 |

<nav class="tutorial-progress"><a href="../20-context-compaction/">← 上一章</a><span>21 / 25</span><a href="../22-os-sandbox/">下一章 →</a></nav>
