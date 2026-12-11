---
title: 关键状态机与失败语义
description: Chat 回执与中断保留、Approval、RemoteRun、Durable Task、Delegation / Work、Artifact 与 Secret Vault 的终态、竞争和恢复规则。
sidebar:
  order: 8
---

Half-Pi 不用「消息通常按顺序到达」或「连接不会中途断开」的假设处理并发与恢复，而是让每个领域对象明确界定合法状态转换、唯一终态和断线/重启收束规则。

## 状态关系总览

```mermaid
flowchart TD
    CHAT["Chat request<br/>accepted → terminal / partial+cancelled"] --> RUN["0..N RemoteRun"]
    CHAT --> DEL["0..N Delegation / Cross-Hand Work"]
    RUN --> APP["0..1 pending Approval<br/>(含提权 / 密钥句柄绑定)"]
    RUN --> TASK["可选 durable task (tasks.lock)"]
    RUN --> ART["可选 Artifact Transfer<br/>uploading → ready / failed"]
    RUN --> SEC["可选 TransientSecret<br/>内存注入 → 退出清零"]
    TASK --> REP["同事务唯一 Report / Rule Report"]
    DEL --> REP
    CHAT --> COMPACT["下一次请求前可触发 Compact (CAS)"]
    RUN -. "rpc_progress 不改变终态" .-> RUN
    TASK -. "task_log 不改变终态" .-> TASK
```

## 核心对象状态机

| 对象 | 主要非终态 | 终态 | 重启 / 断线收束规则 |
|---|---|---|---|
| **Chat request & Receipt** | `accepted` / `running`（可中途 `chat_steer.v1`） | `succeeded`、`failed`、`cancelled`（可含 partial retention）、`timed_out` | Face 断线不取消；最终 assistant 消息与回执检查点同事务提交，中断时保留已完成工具结果与局部正文并同事务写 `cancelled` 回执；重连经 `chat_receipts.v1` / replay 恢复 |
| **Approval** | `pending`（绑定 `request`/`run`/`target_hand_id`/`args_digest`/密钥版本） | `allowed`、`denied`、`expired`、`cancelled` | 首个合法裁决落库生效；Broker 重启恢复将未决 `pending` 收束为 `cancelled` 并写审计与报告 |
| **RemoteRun** | `admitted`、`sent`、`accepted`、`running`、`cancel_requested` | `succeeded`、`failed`、`rejected`、`cancelled`、`timed_out`、`lost` | 匹配 Hand 断线置 `lost`；结果与取消竞争只保留唯一终态；`write_stdin` 绑定精确连接实例，断线后旧会话失效 |
| **Durable task** | `queued`、`running`、`cancel_requested` | `succeeded`、`failed`、`cancelled`、`timed_out`、`lost` | Hand 持有 `tasks.lock`；网络断开本机继续，重连由 `TaskReconciler` 回查并对账提交唯一终态与报告；Hand 进程重启将遗留非终态标 `lost`，绝不自动重跑 |
| **Delegation & Cross-Hand Work** | `queued`、`claimed`、`running`、`waiting_approval`（释放执行槽） | `succeeded`、`failed`、`cancelled`、`timed_out` | 按 Hand 与全局配额领取；已排队尝试可跨 Mind 重启复用；`work_control.v1` 交还仅重领未完成步骤，保留已完成步骤与历史；撤权、原主体或本地管理 `work cancel` 永久收束并与汇总报告同事务提交 |
| **Artifact Transfer** | `uploading`（一次性内存 `TransferTicket`，5 分钟有效） | `ready`、`failed`、`expired`、`deleted` | 上传先写 `.tmp/<id>.part`，校验上限与 SHA-256 后原子 rename 并同事务置 `ready`；Mind 启动清扫残留 `.tmp` 并将超时 `uploading` 标 `failed`；后台 GC 按 TTL 与总配额回收 |
| **Secret Vault 盲注入执行** | 审批绑定 `(secret_id, version)` → 派发前解密装入 `TransientSecret` → Hand 注入 `Env`/`0600` 临时文件 | 进程退出/取消后覆写清零临时文件、Hand/Mind 双向掩码、内存明文清零 | `TransientSecret` 绝不落盘至 Mind 审计、Hand SQLite 或 `rpc_progress`；主密钥校验失败严格 fail closed；`tty: true` 交互会话禁止注入 |
| **Compact** | `requested`、`pending`、`started` | `completed`、`failed` | CAS 冲突不覆盖新上下文；提交成功后自动清空会话 `observedFiles` 观测表 |

## 失败类别

**接纳前拒绝：** 身份、scope、归属、Schema、先读后写缺失、`read-only` 沙箱红线、高危环境变量或 hard deny 不通过。无业务副作用。

**接纳后业务失败：** Provider 报错、Idle Watchdog 超时、Doom-Loop 熔断、工具或远程执行报错。产生唯一失败终态并保留可交付的脱敏原因。

**未知外部结果：** 连接断开或取消未确认，无法证明外部副作用是否完成。使用 `lost` / 待对账语义，而不是伪造 `succeeded` 或 `cancelled`。

**观察丢失：** 流式 delta、`rpc_progress` 或普通 Observer 事件可能丢弃。权威状态不变，通过 `chat_receipts.v1`、snapshot、Registry、Store 或 `read_tool_output` / `task_log` 恢复。

**必需记录失败：** admission audit、主密钥校验、显式沙箱初始化或同事务 outbox/报告提交失败时 fail closed；终态审计失败保留已发生的执行事实，并单独表达交付失败。

## 不变量速查

- 取消是状态转换请求，不是撤销现实世界副作用的证明；Chat 中断优先保留已完成工具结果与已投递局部正文。
- 任一 run、task、approval、delegation 或 work 只有一个合法终态。
- replay 与 receipt 查询返回已有事实，不重新执行已接纳副作用。
- 原始工具参数与密钥明文不进入普通事件流、任务快照或安全审计表；Artifact 字节不进入 LLM 上下文。
- 恢复时不自动重跑无法证明幂等的操作。
