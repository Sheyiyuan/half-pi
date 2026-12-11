---
title: 24. Artifact 文件传输与密钥保险箱
description: 为什么大二进制文件和明文密钥绝不能进入 LLM 文本与消息表，以及 Half-Pi 如何用独立数据面流传输和盲注入守住这两条红线。
sidebar:
  order: 24
  label: 24 · Artifact 与密钥保险箱
---

<p class="stage-marker">阶段 24 · 把不该进对话的两类数据彻底请出上下文</p>

<div class="bridge">
<p><strong>上一章的结论：</strong>Super-agent 用回执、分页和受控委派稳住了长任务与跨设备协作。</p>
<p><strong>本章要动的那一块：</strong>生产中还有两类载荷天然与「LLM 文本消息流」格格不入——<strong>大二进制文件</strong>（截图、图表、编译产物、上传附件）和<strong>明文密钥</strong>（API Token、SSH 密钥、数据库密码）。把前者塞进 Prompt 会瞬间撑爆窗口和数据库；把后者塞进 Prompt 则意味着明文直发第三方模型厂商并永久留痕在历史里。</p>
</div>

## 为什么「直接放进工具 JSON 或聊天消息」行不通

<div class="lenses" style="--cols:3">
<section>
<h3>Base64 / 明文直接走消息流</h3>
<p>不用加新通道。但几 MB 的文件编码后直接打穿上下文与 SQLite 4 MiB 分页预算；明文密钥发给云端 LLM 后立刻彻底失控。</p>
<p class="verdict">窗口爆炸 + 密钥泄漏</p>
</section>
<section>
<h3>让 Hand 直接连公网或共享网盘</h3>
<p>绕开了 Mind。但破坏了 Hand「无需入站端口、受控出站」的网络模型，且绕过了 Mind 的会话归属与审批审计。</p>
<p class="verdict">破坏安全拓扑</p>
</section>
<section class="is-chosen">
<h3>控制面只传引用，数据面独立中转</h3>
<p>文件走 <code>artifacts.v1</code> 一次性票据 + gRPC/HTTP 流式落盘；密钥走 <code>secrets.v1</code> 加密保险箱 + Hand 盲注入与双向脱敏。</p>
<p class="verdict">Half-Pi 的选择</p>
</section>
</div>

<div class="keypoint">
<p>两条铁律：<b>Artifact 字节永不进入 SQLite <code>messages</code> 或普通 LLM 文本；密钥明文永不进入 LLM 上下文、模型厂商 API、审批日志或 Hand SQLite。</b></p>
</div>

## 一、Artifact 双向文件传输（`artifacts.v1`，Phase 1–2）

Artifact 子系统把「元数据控制面」和「二进制数据面」彻底分离：

```mermaid
flowchart LR
    H1["Hand A (publish_file)"] -- "gRPC UploadArtifact (<=256 KiB 分块)" --> M["Mind Artifact Store (~/.half-pi/data/artifacts)"]
    M -- "ArtifactRef + artifact.ready (仅轻量引用)" --> F["Face (WebUI / TUI)"]
    F -- "HTTP 二进制下载 / 上传 (安全响应头)" --> M
    M -- "gRPC DownloadArtifact (跨 Hand 中转 / 落盘)" --> H2["Hand B (fetch_artifact)"]
    M -. "多模态看图 / UTF-8 文本受限审查" .-> LLM["LLM Provider (按需按预算)"]
```

一次完整的 `publish_file` 传输如何防止孤儿文件与伪造上传：

1. **派发前预登记 + 一次性票据**：Mind 在派发 `publish_file` 前先在 `artifacts` 表插入 `status = uploading` 记录，并签发一个 **5 分钟有效的一次性内存 `TransferTicket`**。
2. **独立 gRPC 流式上传**：Hand 校验路径在工作区内、是常规文件且未超大小上限，流式计算 SHA-256 并通过独立 gRPC `UploadArtifact`（每块 `<= 256 KiB`）传给 Mind。
3. **原子落盘 + MIME 嗅探**：Mind 先写入 `.tmp/<id>.part`，校验上限与 SHA-256，**按文件内容嗅探校正 MIME**（不轻信扩展名），原子 `rename` 到 `~/.half-pi/data/artifacts/<ab>/<artifact_id>.blob`（目录 `0700`、文件 `0600`），并同事务置为 `ready`。
4. **安全下发与受控消费**：
   - 控制面只返回轻量 `ResultBlock{kind:"artifact"}` 与 `artifact.ready` 事件；
   - Face 下载时附带安全沙箱响应头（防止恶意 HTML/SVG 在同源执行脚本）；
   - 支持 **Face → Mind → Hand** 上传落盘（`fetch_artifact`，在 Hand `read-only` 沙箱下直接拒绝）以及**跨 Hand 中转**；
   - 支持模型对图片附件进行多模态看图，以及对小体积 UTF-8 文本附件进行受限审查；后台 GC 按 TTL 与总配额自动回收过期文件。

## 二、密钥保险箱与 Hand 盲注入（`secrets.v1`，Phase 1–2）

密钥保险箱要解决的问题更苛刻：**让 Agent 能用你的密钥去调接口或部署脚本，但模型全程连一个字节的明文都看不到。**

```mermaid
sequenceDiagram
    actor U as 用户 (CLI / WebUI Settings)
    participant M as Mind Secret Vault (AES-256-GCM)
    participant L as LLM
    participant H as Hand (OS 沙箱 + 注入器)
    U->>M: secret set / face.secret.upsert (Write-Only)
    M->>L: runtime_context 仅暴露句柄名 <available_secrets>
    L-->>M: exec_command(secrets={API_KEY: "prod_token"})
    M->>U: 强制审批 (绑定 secret_id + version + 高危披露高亮)
    U-->>M: 允许
    M->>H: gRPC RPC + TransientSecret (瞬时明文, 不进参数 JSON)
    H->>H: 注入 env 或 0600 临时文件 + 执行命令
    H->>H: 双向流式脱敏 (原文/Base64/URL编码) + 覆写清零临时文件
    H-->>M: 脱敏后的 stdout/stderr
    M->>M: Mind 二次兜底脱敏 + 清零内存明文
    M-->>L: 仅含 ***REDACTED:prod_token*** 的观察结果
```

### 关键安全不变量

| 环节 | 防护措施 |
|---|---|
| **静态加密与主密钥校验** | 密文存于 `vault_secrets`，使用 **AES-256-GCM**（每条独立 96-bit Nonce，AAD 绑定 `(secret_id, name, version)`）；主密钥来自 `HALF_PI_VAULT_KEY` 或 `0600` `~/.half-pi/run/vault.key`，启动时通过 `vault_meta` 校验，不匹配严格 **fail closed** |
| **强制禁用未隔离本机工具** | 一旦配置了主密钥或存在保险箱记录，Mind 自动禁用未隔离的本机工具，强制经远程 Hand 执行 |
| **Write-Only 管理入口** | 仅通过 `half-pi-mind secret set\|list\|verify\|remove`（stdin 静默写入）或 Face `secrets.v1`（`face:secrets:manage` scope + 限流恒定时间 `verify`）管理，**绝不暴露为 LLM 工具，也绝不提供回读明文接口** |
| **句柄盲注入与高危变量阻断** | 模型在 `<available_secrets>` 中只看到句柄名，调用 `exec_command` 时通过 `secrets` / `secret_files` 引用句柄；Mind 审批绑定 `(secret_id, version)` 并对高危外泄模式做审批高亮；派发时通过 gRPC 独立瞬时字段 `TransientSecret` 下发，Hand 复核 `env_name` 白名单并硬拒绝 `PATH`、`LD_PRELOAD`、`DYLD_INSERT_LIBRARIES`、`NODE_OPTIONS`、`PYTHONPATH` |
| **临时文件清零与交互限制** | `secret_files` 优先落入内存文件系统（如 Linux `/dev/shm`）或 `0700` 目录下的 `0600` 文件，原生文件工具自动屏蔽该目录；进程退出后通过原 fd 覆写零字节再删除；注入密钥的命令禁止 `tty: true` 并关闭 stdin，`durable` 任务仅经 `cmd.Env` 注入且绝不写入 Hand SQLite |
| **双向流式脱敏** | Hand 在发出 `rpc_progress` 与 `RunResult` 前，对原文、trimmed、Base64 / URL-safe Base64 与 Percent-Encoding 执行跨分块滑动窗口掩码（替换为 `***REDACTED:<name>***`）；Mind 收到结果后再做一次兜底脱敏并清零内存切片 |

### 诚实说明 Phase 1–2 与 Phase 3 的威胁边界

Phase 1–2 已经彻底阻止了密钥明文进入 LLM、历史数据库、审批审计和常规日志，但我们要诚实指出它的边界：**因为 Phase 1–2 仍把环境变量或临时文件交给了 Hand 上被审批的子进程，如果该子进程本身是恶意的（且沙箱允许联网），它理论上仍可能把密钥外发到外部服务器，或做定制变换绕过输出脱敏。**

这就是审批阶段必须人工核验命令与高危披露高亮的原因，也是规划中 **Phase 3（HTTP 本地代理注入 + 禁网沙箱联动）** 要解决的下一层问题：届时沙箱内彻底断网，子进程只拿到一个占位符，由沙箱外的本地 HTTP 代理在白名单域名出站时实时替换真实密钥——连子进程自己都碰不到明文。

<details class="checkpoint"><summary>检查点：为什么 Face 的 secrets.v1 提供 verify 接口，而不是直接提供一个 get 接口让用户在网页上点「小眼睛」看明文？</summary>

因为「能回读明文」意味着只要一个持有管理 scope 的客户端会话被劫持，或网页端发生 XSS，保险箱里的所有密钥都能被一键导出。Write-Only 设计只允许写入、覆盖、删除和限流恒定时间 `verify`（输入猜测值返回是否匹配），从接口层面消除了明文回读面。

</details>

<details class="checkpoint"><summary>检查点：如果命令输出恰好把一个 32 字节密钥拆在两个相邻的 stdout 分块里，输出脱敏会漏掉吗？</summary>

如果只对单个分块做简单 `strings.ReplaceAll`，确实会漏掉跨分块边界的密钥。Half-Pi 的流式脱敏器使用跨分块滑动窗口缓冲，保留足以覆盖最长敏感变体长度的尾部窗口，等下一块到来拼接检查后再吐出安全前缀，同时覆盖原文、Base64 和 URL 编码变体，避免分块切割绕过。

</details>

## 本章的代价

为文件和密钥分别建设独立的数据面、票据表、加密存储和流式脱敏器，比把所有东西塞进 JSON 复杂得多。换来的是两条硬底线：大文件不再拖垮模型与历史存储，密钥不再裸奔在第三方模型 API 和明文日志里。

到这里，24 章已经把 Half-Pi 从单次问答一路演进到生产级安全、长程协作与数据面隔离的完整架构。最后一章（第 25 章），我们把全部模块串回一次端到端请求，并逐条走完它所有主要的异常与恢复路径。

## 实现证据地图

| 证据 | 证明什么 |
|---|---|
| [`artifact/service.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/artifact/service.go) | Artifact 预登记、`TransferTicket`、原子落盘、MIME 嗅探与 GC |
| [`hand/hand_artifact.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-hand/internal/hand/hand_artifact.go) | Hand 侧 `publish_file` / `UploadArtifact` 分块流式上传 |
| [`vault/vault.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/vault/vault.go) | AES-256-GCM 加密保险箱、`vault_meta` 主密钥校验与 Write-Only 接口 |
| [`vault/dispatch_authorization.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-mind/internal/vault/dispatch_authorization.go) | 审批句柄版本绑定、派发解密与高危披露检查 |
| [`hand/hand_secrets_test.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-hand/internal/hand/hand_secrets_test.go) | Hand `TransientSecret` 盲注入、`0600` 临时文件清零与跨分块脱敏验证 |

<nav class="tutorial-progress"><a href="../23-super-agent/">← 上一章</a><span>24 / 25</span><a href="../21-graduation/">毕业章 →</a></nav>
