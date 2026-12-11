# Half-Pi 密钥保险箱架构设计（Mind Secret Vault & Blind Hand Injection）

> 2026-12-10 · 演进规格（Phase 1–2 已落地加固，Phase 3 HTTP 本地代理注入待实施）  
> 关联现有契约：[`tool-suite-redesign.md`](tool-suite-redesign.md)、[`gateway-transport.md`](gateway-transport.md)、[`face-protocol.md`](face-protocol.md)、[`artifact-transfer-design.md`](artifact-transfer-design.md)

---

## 1. 背景、目标与非目标

### 1.1 现状痛点
在日常研发与运维场景中，Agent 经常需要在远程 Hand 上调用依赖凭据的命令（如 `gh`、`git push`、`docker login`、`psql`、`curl` 调内部 API、SSH/部署脚本）。如果让用户把密码或 API Key 直接发在对话里，或长期明文散落在 Hand 工作区的 `.env` 中，会带来四类风险：
1. **云端模型泄露**：明文密钥进入 LLM Prompt，随请求发送到第三方模型提供商并可能留存于服务端日志；
2. **持久化污染**：明文进入 SQLite `messages`、工具参数投影、审计表或 Face 前端缓存；
3. **多设备散落**：每台 Hand 宿主机/容器都要手工拷贝一份凭据，撤销和轮换成本高；
4. **回显泄露**：命令输出意外打印环境变量或报错堆栈时，密钥顺着工具结果回流给 LLM。

### 1.2 设计目标
1. **对 AI 不可见（Blind Injection）**：密钥明文集中加密保存在 **Mind 保险箱**；LLM 只能看到密钥元数据清单（名称、用途、允许范围），调用工具时仅传**逻辑句柄**（如 `vault:github_token`），明文绝不进入 LLM 请求、SQLite `messages`、工具历史或 Face 展示流。
2. **复用既有信任与审批边界**：所有密钥引用必须经过唯一入口 `executor.ToolRuntime`、审批卡与审计；Hand 仅在单次受权执行期间于内存中/受限临时文件持有明文，进程结束即销毁。
3. **分阶段渐进加固**：
   - **Phase 1（V1 · 句柄注入 + 输出脱敏）**：支持环境变量与 `0600` 临时文件注入 + 双向输出掩码，解决 90% 的日常防误泄与集中治理需求；
   - **Phase 2（V2 · 代理注入 + OS 沙箱联动）**：面向 HTTP API Token 提供本地 Credential-Injecting Proxy，配合 [`tool-suite-redesign.md`](tool-suite-redesign.md) Phase 5b 禁网沙箱，实现**明文永不进入子进程**。

### 1.3 非目标
- **不做通用密码管理器或团队 SSO 平台**：保险箱聚焦“Agent 执行期凭据中转”，定位轻量、自托管、零外部 Vault 服务依赖。
- **不向 Face 回读明文**：遵循与 `models.v1` LLM API Key 一致的 **Write-Only** 原则，Face 可新增/轮换/删除密钥，但永不提供明文读取端点。

---

## 2. 威胁模型与安全边界

设计上必须诚实区分**「防无意泄露」**与**「防恶意主动窃取」**两类威胁：

| 威胁场景 | Phase 1（进程注入 + 输出掩码） | Phase 2（代理注入 + OS 沙箱） | 说明 |
|---|---|---|---|
| 明文发给第三方 LLM API | ✅ 完全阻断 | ✅ 完全阻断 | 明文从不进入 Prompt / `messages` |
| 明文落盘到 Mind SQLite / 审计 / Face | ✅ 完全阻断 | ✅ 完全阻断 | 仅记录句柄名与操作审计 |
| 正常命令意外打印密钥到 stdout/stderr | ✅ 基本阻断 | ✅ 完全阻断 | Hand & Mind 双向实时掩码 |
| **被 Prompt Injection 劫持的命令主动窃取**（如 `echo $TOKEN \| rev`、逐字打印、`curl` 外带、写入工作区再 `read_file`） | ⚠️ **依赖审批/Reviewer 拦截，无法在内核层根治** | ✅ **完全阻断**（对 HTTP 凭据） | Phase 1 中子进程内存仍可见明文；Phase 2 代理模式让子进程只拿到占位符，仅发往白名单域名的请求才由代理替换真实 Header |

> **关键原则**：Phase 1 文档与 UI 必须明确告知用户其边界——“对 AI 上下文与日志不可见，防误泄；高危凭据仍需启用人工审批或等待 Phase 2 代理+沙箱模式”。

---

## 3. 总体架构与调用时序

核心思路与 Artifact 瞬时传输票据（`_artifact_transfer`）一致：**控制面只流转句柄名，明文走 TLS gRPC 独立瞬时字段，不入工具参数与审计表**。

```mermaid
sequenceDiagram
    participant LLM as LLM / agentcore
    participant Mind as Mind (Vault + ToolRuntime + Approval)
    participant Hand as Hand (Executor + Redactor)

    Note over LLM,Mind: <runtime_context> 仅注入可用密钥清单 (name + description, 无明文)
    LLM->>Mind: exec_command(command="gh pr list", secrets={"GH_TOKEN":"vault:github_token"})
    Mind->>Mind: ToolRuntime 校验句柄存在性、Hand 授权范围与审批策略
    Mind->>Mind: 审批卡展示: 命令 + 目标 Hand + 句柄名 (args_digest 仅绑句柄)
    Mind->>Mind: 审批通过 → 从 Vault 解密明文 → 装入瞬时 RPC 秘钥载荷 (不落库)
    Mind->>Hand: TLS gRPC Run(RPC + transient secret payload)
    Hand->>Hand: 仅注入该子进程 Env (或 0600 临时文件)
    Hand->>Hand: 子进程执行 → stdout/stderr 实时掩码脱敏 → 进程退出销毁临时文件
    Hand-->>Mind: RunResult (已脱敏输出)
    Mind->>Mind: Mind 二次兜底掩码 → 丢弃内存明文
    Mind-->>LLM: 返回脱敏结果 (零明文回流)
```

---

## 4. Mind 侧保险箱存储与加密设计

### 4.1 加密与主密钥（Master Key）
- **加密算法**：AES-256-GCM，每条密钥独立随机 96-bit Nonce，AAD 绑定 `(secret_id, name, version)` 防跨行替换。
- **主密钥存放**：
  - 优先支持通过环境变量（`HALF_PI_VAULT_KEY`）或操作系统凭据库注入；
  - 默认降级为 `~/.half-pi/run/vault.key`（`0600` 权限，32 字节随机密钥，与现有网关密钥文件采用同等宿主 ACL 保护）；
  - Mind 打开保险箱时先校验 SQLite `vault_meta` 中的认证记录。首次迁移已有保险箱时，先认证全部旧密文，再写入认证记录。
  - 已配置主密钥或已有保险箱记录时，Mind 禁用未隔离的本机工具，命令通过远程 Hand 执行。空白配置可继续使用本机工具，设置 `server.allow_local_tools = false` 后即可在运行中的 Mind 管理保险箱。
  - 主密钥缺失或损坏时保险箱严格 **fail closed**（不影响 Mind 其余非密钥功能启动）。

### 4.2 SQLite 表：`vault_secrets`
在 `modules/half-pi-mind/internal/store/` 新增迁移表：

```sql
CREATE TABLE IF NOT EXISTS vault_secrets (
    id              TEXT PRIMARY KEY,          -- "sec_" + 随机 128-bit hex
    name            TEXT NOT NULL UNIQUE,      -- 规范句柄名: ^[a-z][a-z0-9_-]{1,63}$
    description     TEXT NOT NULL DEFAULT '',  -- 给人类和模型看的用途说明（不得含秘密）
    kind            TEXT NOT NULL,             -- "env" | "file" | "http_header" (Phase 2)
    ciphertext      BLOB NOT NULL,             -- AES-256-GCM 密文
    nonce           BLOB NOT NULL,             -- 12 字节随机 Nonce
    verify_salt     BLOB NOT NULL,             -- 16 字节独立随机盐（仅供管理员核验）
    verify_hash     BLOB NOT NULL,             -- salted-hash（scrypt/Argon2id），无需解密即可比对
    version         INTEGER NOT NULL DEFAULT 1,
    allowed_hands   TEXT NOT NULL DEFAULT '[]',-- JSON 数组；空表示允许任意已授权 Hand，非空仅限指定 Hand ID
    allowed_hosts   TEXT NOT NULL DEFAULT '[]',-- Phase 2 HTTP 代理域名白名单（如 ["api.github.com"]）
    require_confirm INTEGER NOT NULL DEFAULT 1,-- 默认每次调用强制人工确认
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL
);
```

### 4.3 管理入口（CLI + Face Write-Only）
- **Mind 本地 CLI / IPC**（复用 `internal/management` + `management_audits`，审计绝不记明文）：
  - `half-pi-mind secret set <name> [--kind env|file] [--desc "..."] [--hands h1,h2] [--confirm=true|false]`（从 stdin 静默读入明文，禁止命令行参数传明文防进入 `ps`/shell history）
  - `half-pi-mind secret list`（仅输出元数据，不输出值）
  - `half-pi-mind secret verify <name>`（从 stdin 静默读入候选值，按 `verify_salt`/`verify_hash` 恒定时间比对并返回是否匹配）
  - `half-pi-mind secret remove <name> --yes`
- **Face 协议扩展（可选 `secrets.v1` + `face:secrets:manage` scope，仅面向人类管理员）**：
  - `face.secret.list` / `face.secret.upsert`（Write-Only，只写与覆盖）/ `face.secret.delete`；
  - `face.secret.verify`：仅供管理员核对候选值是否与当前库中一致，服务端按 `verify_salt` + `verify_hash` 恒定时间比对后仅返回 `{ matched: true | false }`，永不回显明文；按 `(principal_id, secret_name)` 严格限流（防在线爆破 Oracle），且每次调用写入无秘密 `management_audits`；
  - **模型隔离红线**：上述所有管理与查验接口**绝不暴露为 LLM 工具**——模型对密钥仅有受权执行期的单次“借用”权，用完即还，无查验、修改或读取资格。
  - WebUI「设置 → 密钥保险箱」面板管理元数据、单向写入/覆盖与核验，与现有 Provider API Key 的 Write-Only 体验一致。

---

## 5. 工具契约、上下文投影与审批集成

### 5.1 模型侧可见性（`<runtime_context>`）
仅当当前会话/目标 Hand 存在可用密钥时，在尾部增量 `<runtime_context>` 中追加紧凑元数据（不污染静态 `request.System`，保护 Prompt Cache）：

```xml
<available_secrets>
  <secret name="github_token" kind="env" description="GitHub CLI / API read-write token" />
  <secret name="deploy_ssh_key" kind="file" description="Staging server SSH private key" />
</available_secrets>
```

### 5.2 `exec_command` 工具参数扩展
在 [`tool_exec.go`](../modules/half-pi-core/tools/) 的 `exec_command` 入参中新增两个可选映射字段（均标注 `Review: executor.ReviewInclude`，让 AI Reviewer 与用户清晰审阅句柄映射）：

| 参数 | 类型 | 说明 |
|---|---|---|
| `secrets` | `map<string, string>` | 环境变量名 → 句柄（如 `{"GH_TOKEN": "vault:github_token"}`），环境变量名校验 `^[A-Za-z_][A-Za-z0-9_]*$`，禁止覆盖 `PATH`/`LD_PRELOAD`/`LD_LIBRARY_PATH`/`DYLD_*` 等高危系统变量 |
| `secret_files` | `map<string, string>` | 环境变量名 → 句柄（如 `{"SSH_KEY_PATH": "vault:deploy_ssh_key"}`），Hand 落盘为 `0600` 临时文件后将该文件路径写入对应环境变量 |

### 5.3 安全策略与审批规则
- **强制确认默认值**：密钥默认 `require_confirm = true`；即使在 `normal` 或 `review` 模式下，涉及 `require_confirm = true` 的密钥也强制弹窗人工确认（显示完整命令、目标 Hand、注入的环境变量名与句柄名）。
- **目标身份和版本**：`--hands` 将每个 Hand 标签绑定到设置密钥时的凭据主体。凭据替换后须重新设置受限密钥，旧版仅保存标签的授权也须重新设置。审批期间绑定密钥 ID 和版本，派发时重新校验。
- **AI Reviewer 专项防窃取审查**（当密钥允许 `review` 模式放行时）：
  - 带密钥的调用必须经过 Reviewer 或人工审批。识别到 `env`、`printenv`、`set`、`echo`、`printf`、`base64`、`xxd`、`od`、`rev` 等披露操作时，确定性策略直接要求人工确认。
- **交互式终端（`tty: true`）与持久后台任务（`durable: true`）限制**：
  - Phase 1 中**禁止**向 `tty: true` 交互会话注入密钥（防止后续 `write_stdin` 绕过审批窃取）；
  - 注入密钥的前台进程以关闭的 stdin 启动。统一会话只允许用空 `chars` 轮询。
  - 向 `durable: true` 后台任务注入密钥时，Hand 仅在 `cmd.Env` 中传递，严禁将密钥写入 Hand SQLite `tasks` 表或恢复快照。
- **摘要口径**：`RPCApprovalDigest` 与审计表只覆盖 `secrets` / `secret_files` 的**句柄映射**，绝不包含解密后的瞬时明文。

---

## 6. Hand 侧注入、清理与双向输出脱敏

### 6.1 传输与生命周期（`hand.proto` 扩展）
在 `hand.proto` 的 `Run` 消息中新增独立瞬时字段（不进 `args` JSON，不写 Hand 日志）：

```protobuf
message TransientSecret {
  string env_name = 1;   // 注入目标环境变量名
  string secret_name = 2;// 逻辑句柄名（用于掩码标签）
  string kind = 3;       // "env" | "file"
  bytes value = 4;       // 明文字节（仅内存使用，执行后清零）
}
```

### 6.2 Hand 侧执行红线
1. **环境变量白名单防劫持**：Hand 独立复核 `env_name`，硬拒绝 `PATH`、`LD_PRELOAD`、`LD_LIBRARY_PATH`、`DYLD_INSERT_LIBRARIES`、`NODE_OPTIONS`、`PYTHONPATH`、`BASH_ENV`、`ENV` 等可劫持进程执行的变量。
2. **`secret_files` 安全落盘与销毁**：
   - 优先创建在内存文件系统（Linux `/dev/shm`，不可用时退回 `os.MkdirTemp("", "hp-sec-*")` 权限 `0700`）；
   - 文件权限 `0600`。子进程退出或取消后，通过原始文件描述符覆写零字节，只删除仍指向原文件的目录项。原生文件工具屏蔽活跃的密钥目录和文件别名。
3. **不落盘原则**：`TransientSecret` 仅存在于单次 RPC 内存上下文中，进程结束后切片清零，绝不写入 `remote_runs`、Hand 日志文件或 `rpc_progress` 原始流。

### 6.3 双向输出脱敏（Output Redaction）
保险箱拒绝存储或派发少于 6 字节的密钥。单次命令最多注入 16 个映射，按每个映射计算的明文总大小上限为 1 MiB。

在 Hand（`rpc_progress` 与 `RunResult` 发出前）和 Mind（结果进入 `ToolOutput` 与 LLM 上下文前）各执行一次流式/缓冲脱敏：
- 针对本次注入的所有长度 `>= 6` 字节的密钥明文，构造脱敏集合：
  - 原文（及去掉首尾换行的 trimmed 值）
  - 标准 Base64 / URL-safe Base64 编码值
  - URL Query Percent-Encoding 值
- 命中后统一替换为 `***REDACTED:<secret_name>***`；
- 跨分块边界（`rpc_progress`）保留 `maxSecretLen - 1` 字节滑动尾缓冲，防止密钥正好被 chunk 边界劈成两半绕过掩码。

---

## 7. Phase 2 演进：HTTP 本地代理注入（零明文进子进程）

针对 GitHub、云厂商、内部微服务等 **HTTP Bearer / Header 密钥**，在 Phase 2 结合 [`tool-suite-redesign.md`](tool-suite-redesign.md) Phase 5b（Hand OS 级沙箱）实现终极形态：

1. **占位符替换**：Hand 启动一个绑定 `127.0.0.1:0` 的单次生命周期轻量代理（支持 HTTP / HTTPS CONNECT + 受控 MITM 或反向代理端点），给子进程注入的是随机占位符（如 `hp_placeholder_<random>`）与代理地址（如 `HTTP_PROXY` 或本地 Base URL）。
2. **域名白名单校验**：只有当出站请求的目标 Host 严格命中 `vault_secrets.allowed_hosts` 时，代理才把占位符替换为真实密钥；发往任意其他域名的请求**绝不替换**（或直接拦截并记录安全事件）。
3. **沙箱闭环**：配合 Phase 5b `bwrap` 网络命名空间禁直连，子进程只能通过该代理访问外网——即使命令被 Prompt Injection 完全控制，也**物理上无法拿到真实密钥明文**。

---

## 8. 分阶段实施路线与验收标准

| 阶段 | 核心交付 | 验收门槛 |
|---|---|---|
| **Phase 1 · Mind Vault + 句柄注入 + 双向脱敏** | `vault_secrets` 加密存储与主密钥管理；`half-pi-mind secret` CLI；`hand.proto` `TransientSecret`；`exec_command` `secrets`/`secret_files` 参数与审批绑定；Hand 进程注入/`0600` 临时文件清理/跨分块输出脱敏 | 真实进程 E2E：注入测试密钥执行命令成功；`messages`、`remote_runs`、审计表、LLM 请求与工具输出中均零明文出现；`echo $SECRET` 被掩码为 `***REDACTED:***`；`LD_PRELOAD`/`tty: true` 被强制拒绝；临时文件退出后无残留 |
| **Phase 2 · Face Write-Only 管理面板（`secrets.v1`）** | `face.secret.list/upsert/delete` 协议与 `face:secrets:manage` scope；WebUI 设置中心「密钥保险箱」页面 | WebUI 可增删改元数据与单向写入密钥，网络响应/存储/日志中永不回显明文；权限撤销即失权 |
| **Phase 3 · HTTP 本地代理注入（联动 OS 沙箱）** | `kind = "http_header"` + `allowed_hosts` 白名单代理；配合 Hand Phase 5b 禁网沙箱 | 子进程内 `env`/`echo` 仅见占位符；请求白名单域名自动认证成功，请求非白名单域名无法获取真实密钥 |
