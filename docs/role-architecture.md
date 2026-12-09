# Half-Pi Role 代码设计方案

> 2026-12-08 · 技术架构与实现规格 · 面向后端与协议实现团队  
> 配套产品规格见 [`role-product.md`](role-product.md)；本文严格遵循 [`AGENTS.md`](../AGENTS.md) 中的模块边界、`ToolRuntime` 唯一执行入口与测试约束。

## 1. 总体架构与模块边界

Role 系统的核心领域逻辑全部落在 `modules/half-pi-mind`，协议 DTO、scope 与 feature 常量落在 `modules/gateway-core`，`modules/half-pi-core` 仅做最小必要的纯类型扩展（保持零新增外部依赖）。

```mermaid
flowchart TB
    subgraph Clients["入口层"]
        Face["Face 客户端<br/>(TUI / WebUI / Headless)"]
        CLI["Mind CLI / REPL<br/>(management + adminipc)"]
    end

    subgraph Mind["modules/half-pi-mind"]
        GW["facegateway<br/>roles / functions / memory / group_chat"]
        Mgmt["management.Service<br/>Role & Workspace CRUD + Audit"]

        subgraph RoleDomain["新增核心领域包"]
            RolePkg["internal/role<br/>Resolver · ACL · EffectiveGrant"]
            MemPkg["internal/memory<br/>CuratedBank · Snapshot · FTS5 · Reviewer"]
            GroupPkg["internal/groupchat<br/>Moderator · TurnPlanner · Director 接口"]
        end

        subgraph ExistingRuntime["现有运行时（复用与扩展）"]
            Conv["conversation.Manager / Actor"]
            Core["agentcore.Core<br/>Preflight · System Assembly"]
            FuncRun["delegation / Function Scheduler<br/>统一读写 Worker 队列与审批挂起"]
            Runtime["half-pi-core/executor.ToolRuntime<br/>唯一生产执行入口"]
            Broker["approval.Broker"]
            Auth["remoteexec.Authority"]
            Store[("internal/store<br/>SQLite WAL + FTS5")]
        end
    end

    Hand["Hand Nodes<br/>(本地最终守门)"]

    Face <--> GW
    CLI <--> Mgmt
    GW --> RolePkg
    GW --> MemPkg
    GW --> GroupPkg
    GW --> Conv
    GW --> FuncRun
    Mgmt --> Store
    Conv --> Core
    Conv --> RolePkg
    Conv --> MemPkg
    GroupPkg --> Conv
    GroupPkg --> RolePkg
    GroupPkg --> MemPkg
    Core --> Runtime
    FuncRun --> Runtime
    FuncRun --> Broker
    Runtime --> Broker
    Runtime --> Auth
    Auth <--> Hand
    RolePkg --> Store
    MemPkg --> Store
    FuncRun --> Store
    GroupPkg --> Store
```

### 1.1 不变量与硬约束

1. **单一执行入口**：无论是 1v1 助理对话、读写型职能 Worker 还是多助理群聊发言，所有本地工具与 `use_hand` 远程调用**必须**进入 `half-pi-core/executor.ToolRuntime`，不存在任何跳过 schema 校验、freeze/digest、Authorizer、审批或审计的旁路。
2. **稳定主体绑定**：权限关系一律绑定数据库稳定主体的整数 ID（字符串化形式 `face_tokens.id`、`hand_credentials.id`），绝不以可重用的 `label` 作为授权主键。
3. **Fail-Closed**：权限查验失败、Hand 连接/工作区/工具契约失配、Role 配置修订失效或必需审计写入失败时，一律拒绝派发或终止模型提交。
4. **安全优先于缓存**：正常记忆写入采用冻结快照保护 Prompt Cache，但来源权限撤销或敏感条目强制删除必须即时使 `MemorySnapshot` 失效并在下一次模型预检前重算。

---

## 2. 包目录与改动清单

### 2.1 新增包

| 包路径 | 核心职责 |
| --- | --- |
| `modules/half-pi-mind/internal/role` | Role 定义领域模型、工作区成员与 ACL 校验、有效权限交集计算（`Resolver`）、Skill/Hand 过滤、`Catalog` 裁剪 |
| `modules/half-pi-mind/internal/memory` | Hermes 风格双槽位记忆服务（`agent_notes` / `user_profile`）、字符硬限与超限引导、冻结快照生成与缓存失效、后台反思整理协程、FTS5 情景检索、`memory_manage` / `session_search` 工具实现 |
| `modules/half-pi-mind/internal/groupchat` | 多助理群聊 `Moderator` 状态机、房间锁与水位冻结、点名/显式会商计划执行、记忆摘录分享投影、`Director` 可插拔接口 |

### 2.2 现有包扩展

| 现有包 | 改动要点 |
| --- | --- |
| `modules/gateway-core/protocol` | 新增 `roles.v1` / `role_functions.v1` / `memory.v1` / `group_chat.v1` feature、新 scope 常量、command/event DTO 与严格校验器 |
| `modules/gateway-core/facehttp` | `openapi.go` 自动/显式暴露新增 `face.role.*`、`face.function.*`、`face.memory.*`、`face.group_chat.*` 路径 |
| `modules/half-pi-mind/internal/store` | SQLite schema 迁移与新表 CRUD（`role_*.go`、`memory_*.go`、`function_run*.go`、`group_chat*.go`、`workspace_member.go`） |
| `modules/half-pi-mind/internal/llm` | `Usage` 新增可选 `CachedInputTokens`、`CacheCreationTokens`、`CacheStatus` 字段；各 provider 适配器解析并回填缓存命中回执（缺失时记 `unknown`） |
| `modules/half-pi-mind/internal/agentcore` | 扩展 `modelEnvironmentToken`（含 `RoleRevision`、`MemorySnapshotDigest`）；重构 System Prompt 稳定前缀组装顺序；模型请求审计补充 `role_id` / `role_revision` / `memory_snapshot_digest` / `memory_entry_ids` |
| `modules/half-pi-mind/internal/conversation` | `Manager` 支持按 `session.GroupID` 与 `assistant_instance_id` 初始化隔离 `Actor`；`Actor` 持有 `MemorySnapshot` 与 Role 裁剪后的 `executor.Catalog` |
| `modules/half-pi-mind/internal/delegation` | 泛化现有调度器、配额、审批挂起与重启恢复能力，承载统一 `FunctionRun`（同时支持只读与读写 Hand 工具，保持旧 `delegations.v1` 兼容） |
| `modules/half-pi-mind/internal/executor/local` | `device_call.go` 派发前叠加 Role 有效授权与稳定 `hand_principal_id` 校验；注册 `invoke_function`、`memory_manage`、`session_search` Mind 本地工具 |
| `modules/half-pi-mind/internal/approval` | 审批对象与审计记录补充 `RoleID`、`RoleRevision`、`AssistantInstanceID`、`FunctionRunID`、`TurnID` 元数据 |
| `modules/half-pi-mind/internal/facegateway` | 新增 `role.go`、`function_run.go`、`memory.go`、`group_chat.go` 处理器与事件投影，快照/历史兼容扩展 |
| `modules/half-pi-mind/internal/management` & `adminipc` & `cmd/half-pi-mind` | 扩展本地管理 CLI/IPC：`role`、`workspace`、`memory` 子命令，所有变更同事务写入 `management_audits` |

---

## 3. SQLite 持久化与迁移设计

所有新增表纳入 `internal/store/store.go` 的幂等 `migrate()` 事务链路，并沿用 `PRAGMA foreign_keys=ON` 与 WAL 模式。

### 3.1 工作区成员与 Role 定义

```sql
-- 工作区（session_groups）成员归属，绑定稳定 face_tokens.id（整数字符串）
CREATE TABLE IF NOT EXISTS workspace_members (
    group_id          TEXT NOT NULL,
    face_principal_id TEXT NOT NULL,
    member_role       TEXT NOT NULL CHECK (member_role IN ('owner', 'admin', 'member', 'viewer')),
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL,
    PRIMARY KEY (group_id, face_principal_id),
    FOREIGN KEY (group_id) REFERENCES session_groups(id) ON DELETE CASCADE
);

-- Role 主记录（职能或助理）
CREATE TABLE IF NOT EXISTS roles (
    role_id           TEXT PRIMARY KEY,
    group_id          TEXT NOT NULL,
    kind              TEXT NOT NULL CHECK (kind IN ('assistant', 'function')),
    slug              TEXT NOT NULL,
    display_name      TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    current_revision  INTEGER NOT NULL DEFAULT 1,
    archived          INTEGER NOT NULL DEFAULT 0,
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL,
    UNIQUE (group_id, slug),
    FOREIGN KEY (group_id) REFERENCES session_groups(id) ON DELETE CASCADE
);

-- Role 不可变配置修订（供进行中的对话/职能/审计冻结引用）
CREATE TABLE IF NOT EXISTS role_revisions (
    role_id             TEXT NOT NULL,
    revision            INTEGER NOT NULL,
    persona_or_purpose  TEXT NOT NULL DEFAULT '',
    input_schema_json   TEXT NOT NULL DEFAULT '',   -- function 专用，可选
    output_schema_json  TEXT NOT NULL DEFAULT '',   -- function 专用，可选
    model_id            TEXT NOT NULL DEFAULT '',   -- 空表示继承全局默认模型（引用 llm_models.id）
    reasoning_effort    TEXT NOT NULL DEFAULT '' CHECK (reasoning_effort IN ('', 'none', 'low', 'medium', 'high', 'xhigh')),
    context_window      INTEGER NOT NULL DEFAULT 0 CHECK (context_window >= 0), -- 0 表示继承模型默认上下文上限
    max_security_mode   TEXT NOT NULL DEFAULT '' CHECK (max_security_mode IN ('', 'strict', 'normal', 'review', 'yolo')),
    memory_config_json  TEXT NOT NULL DEFAULT '',   -- assistant 专用：槽位上限、是否启用后台整理等
    config_digest       TEXT NOT NULL,
    created_by          TEXT NOT NULL DEFAULT 'local_admin',
    created_at          INTEGER NOT NULL,
    PRIMARY KEY (role_id, revision),
    FOREIGN KEY (role_id) REFERENCES roles(role_id) ON DELETE CASCADE
);

-- Role 可见 Skill 绑定（按修订冻结）
CREATE TABLE IF NOT EXISTS role_skill_bindings (
    role_id     TEXT NOT NULL,
    revision    INTEGER NOT NULL,
    skill_name  TEXT NOT NULL,
    PRIMARY KEY (role_id, revision, skill_name),
    FOREIGN KEY (role_id, revision) REFERENCES role_revisions(role_id, revision) ON DELETE CASCADE
);

-- Role Hand 能力授权（按修订冻结，绑定稳定 hand_credentials.id）
CREATE TABLE IF NOT EXISTS role_hand_grants (
    role_id            TEXT NOT NULL,
    revision           INTEGER NOT NULL,
    hand_principal_id  TEXT NOT NULL,       -- 对应 hand_credentials.id，非 label
    workspace_digest   TEXT NOT NULL,       -- 空或 '*' 表示需匹配登记工作区校验策略，默认填确切工作区摘要
    tool_name          TEXT NOT NULL,       -- 具体工具名，如 'exec_command' / 'edit_file' / 'read_file'
    action_scope       TEXT NOT NULL CHECK (action_scope IN ('direct', 'delegate', 'both')),
    access_level       TEXT NOT NULL CHECK (access_level IN ('read', 'write')),
    require_confirm    INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (role_id, revision, hand_principal_id, workspace_digest, tool_name),
    FOREIGN KEY (role_id, revision) REFERENCES role_revisions(role_id, revision) ON DELETE CASCADE
);

-- 助理允许委派的职能与可委派范围约束（按修订冻结）
CREATE TABLE IF NOT EXISTS role_delegate_targets (
    assistant_role_id    TEXT NOT NULL,
    revision             INTEGER NOT NULL,
    function_role_id     TEXT NOT NULL,
    scope_constraint_json TEXT NOT NULL DEFAULT '{}', -- 可选：限制该助理可向该职能转交的 hand_principal_id/tool 子集
    PRIMARY KEY (assistant_role_id, revision, function_role_id),
    FOREIGN KEY (assistant_role_id, revision) REFERENCES role_revisions(role_id, revision) ON DELETE CASCADE,
    FOREIGN KEY (function_role_id) REFERENCES roles(role_id) ON DELETE RESTRICT
);

-- Face 主体对具体 Role 的细粒度 ACL
CREATE TABLE IF NOT EXISTS role_principal_acls (
    role_id           TEXT NOT NULL,
    face_principal_id TEXT NOT NULL,
    can_discover      INTEGER NOT NULL DEFAULT 1,
    can_invoke        INTEGER NOT NULL DEFAULT 0,
    can_manage        INTEGER NOT NULL DEFAULT 0,
    can_memory_read   INTEGER NOT NULL DEFAULT 0,
    can_memory_write  INTEGER NOT NULL DEFAULT 0,
    updated_at        INTEGER NOT NULL,
    PRIMARY KEY (role_id, face_principal_id),
    FOREIGN KEY (role_id) REFERENCES roles(role_id) ON DELETE CASCADE
);
```

### 3.2 助理实例、会话与消息扩展

```sql
-- 助理稳定实例：首版每个工作区内每个助理 Role 唯一
CREATE TABLE IF NOT EXISTS assistant_instances (
    instance_id   TEXT PRIMARY KEY,
    group_id      TEXT NOT NULL,
    role_id       TEXT NOT NULL,
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    UNIQUE (group_id, role_id),
    FOREIGN KEY (group_id) REFERENCES session_groups(id) ON DELETE CASCADE,
    FOREIGN KEY (role_id) REFERENCES roles(role_id) ON DELETE RESTRICT
);

-- sessions 表增量迁移列（通过 PRAGMA table_info 检查后安全 ALTER TABLE ADD COLUMN）：
-- conversation_kind        TEXT NOT NULL DEFAULT 'direct'   -- 'direct' | 'group'
-- assistant_instance_id    TEXT NOT NULL DEFAULT ''         -- 空表示旧无 Role 会话
-- default_assistant_id     TEXT NOT NULL DEFAULT ''         -- 群聊默认助理实例 ID
-- memory_snapshot_version  INTEGER NOT NULL DEFAULT 0       -- 当前会话冻结的记忆快照版本

-- messages 表增量迁移列：
-- sender_kind   TEXT NOT NULL DEFAULT ''   -- 'user' | 'assistant' | 'system' | 'function'
-- sender_id     TEXT NOT NULL DEFAULT ''   -- face_principal_id 或 assistant_instance_id
-- turn_id       TEXT NOT NULL DEFAULT ''   -- 群聊轮次 ID
-- step_index    INTEGER NOT NULL DEFAULT 0 -- 群聊步骤序号
```

### 3.3 统一职能执行表（`function_runs`）

```sql
CREATE TABLE IF NOT EXISTS function_runs (
    run_id                TEXT PRIMARY KEY,
    group_id              TEXT NOT NULL,
    conversation_id       TEXT NOT NULL DEFAULT '',
    origin_type           TEXT NOT NULL CHECK (origin_type IN ('user_direct', 'assistant_delegate')),
    idempotency_key       TEXT NOT NULL UNIQUE, -- user_direct: "direct:<principal>:<req>" | delegate: "delegate:<chat_id>:<call_seq>"
    intent_digest         TEXT NOT NULL,
    initiator_principal_id TEXT NOT NULL,
    parent_chat_id        TEXT NOT NULL DEFAULT '',
    parent_assistant_id   TEXT NOT NULL DEFAULT '',
    function_role_id      TEXT NOT NULL,
    function_revision     INTEGER NOT NULL,
    status                TEXT NOT NULL CHECK (status IN (
                              'queued', 'running', 'waiting_approval',
                              'cancel_requested', 'succeeded', 'failed',
                              'cancelled', 'interrupted'
                          )),
    version               INTEGER NOT NULL DEFAULT 1,
    grant_snapshot_json   TEXT NOT NULL,        -- 冻结的 EffectiveGrant（稳定 hand_principal_id + tools + budget）
    grant_digest          TEXT NOT NULL,
    input_summary_json    TEXT NOT NULL DEFAULT '{}', -- 有界脱敏输入简报
    detail_mode           TEXT NOT NULL DEFAULT 'summary',
    budget_json           TEXT NOT NULL,
    budget_consumed_ms    INTEGER NOT NULL DEFAULT 0,
    active_approval_id    TEXT NOT NULL DEFAULT '',
    result_summary_json   TEXT NOT NULL DEFAULT '',
    report_id             TEXT NOT NULL DEFAULT '',
    reason_code           TEXT NOT NULL DEFAULT '',
    created_at            INTEGER NOT NULL,
    started_at            INTEGER NOT NULL DEFAULT 0,
    finished_at           INTEGER NOT NULL DEFAULT 0,
    FOREIGN KEY (group_id) REFERENCES session_groups(id) ON DELETE CASCADE,
    FOREIGN KEY (function_role_id, function_revision) REFERENCES role_revisions(role_id, revision)
);
CREATE INDEX IF NOT EXISTS idx_function_runs_status ON function_runs(status, created_at);
CREATE INDEX IF NOT EXISTS idx_function_runs_conv ON function_runs(conversation_id, created_at DESC);
```

### 3.4 Hermes 风格长期记忆与 FTS5 索引表

```sql
-- 助理实例级双槽位精炼记忆
CREATE TABLE IF NOT EXISTS assistant_memories (
    entry_id              TEXT PRIMARY KEY,
    assistant_instance_id TEXT NOT NULL,
    group_id              TEXT NOT NULL,
    bank                  TEXT NOT NULL CHECK (bank IN ('agent_notes', 'user_profile')),
    content               TEXT NOT NULL,
    char_count            INTEGER NOT NULL,       -- Unicode rune 计数，用于硬上限校验
    origin                TEXT NOT NULL CHECK (origin IN ('model_auto', 'model_review', 'user_manual')),
    user_locked           INTEGER NOT NULL DEFAULT 0, -- 1=模型不可修改或删除
    source_conversation_id TEXT NOT NULL DEFAULT '',
    source_grant_ref      TEXT NOT NULL DEFAULT '', -- 可选：依赖的权限/资源锚点，撤权时按此立即失效
    version               INTEGER NOT NULL DEFAULT 1,
    revoked_at            INTEGER NOT NULL DEFAULT 0,
    created_at            INTEGER NOT NULL,
    updated_at            INTEGER NOT NULL,
    FOREIGN KEY (assistant_instance_id) REFERENCES assistant_instances(instance_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_assistant_memories_active
    ON assistant_memories(assistant_instance_id, bank, revoked_at, created_at, entry_id);

-- 实例记忆快照版本头（任一活跃条目变动单调递增 bank_version）
CREATE TABLE IF NOT EXISTS assistant_memory_heads (
    assistant_instance_id TEXT PRIMARY KEY,
    bank_version          INTEGER NOT NULL DEFAULT 0,
    revocation_epoch      INTEGER NOT NULL DEFAULT 0, -- 撤权/强删递增，强制活跃会话立即失效快照
    updated_at            INTEGER NOT NULL,
    FOREIGN KEY (assistant_instance_id) REFERENCES assistant_instances(instance_id) ON DELETE CASCADE
);

-- 记忆变更审计与历史版本（支持回溯与恢复）
CREATE TABLE IF NOT EXISTS assistant_memory_audits (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    assistant_instance_id TEXT NOT NULL,
    entry_id              TEXT NOT NULL,
    action                TEXT NOT NULL CHECK (action IN ('add', 'replace', 'remove', 'consolidate', 'lock', 'unlock', 'revoke')),
    actor_kind            TEXT NOT NULL CHECK (actor_kind IN ('model', 'background_reviewer', 'face_user', 'local_admin', 'system_revoke')),
    actor_id              TEXT NOT NULL,
    prev_version          INTEGER NOT NULL DEFAULT 0,
    new_version           INTEGER NOT NULL DEFAULT 0,
    content_digest        TEXT NOT NULL,
    created_at            INTEGER NOT NULL
);

-- Layer 2 情景检索：SQLite FTS5 全文索引（仅索引可授权检索的会话摘要与脱敏片段）
CREATE VIRTUAL TABLE IF NOT EXISTS session_memory_fts USING fts5(
    chunk_id UNINDEXED,
    group_id UNINDEXED,
    assistant_instance_id UNINDEXED,
    session_id UNINDEXED,
    source_seq UNINDEXED,
    text,
    tokenize = 'unicode61'
);
```

### 3.5 多助理群聊持久化表

```sql
CREATE TABLE IF NOT EXISTS group_chat_members (
    conversation_id       TEXT NOT NULL,
    assistant_instance_id TEXT NOT NULL,
    share_policy_json     TEXT NOT NULL DEFAULT '{}', -- 入群允许发布范围
    joined_at             INTEGER NOT NULL,
    PRIMARY KEY (conversation_id, assistant_instance_id),
    FOREIGN KEY (conversation_id) REFERENCES sessions(id) ON DELETE CASCADE,
    FOREIGN KEY (assistant_instance_id) REFERENCES assistant_instances(instance_id) ON DELETE RESTRICT
);

CREATE TABLE IF NOT EXISTS group_chat_turns (
    turn_id               TEXT PRIMARY KEY,
    conversation_id       TEXT NOT NULL,
    request_id            TEXT NOT NULL,
    initiator_principal_id TEXT NOT NULL,
    mode                  TEXT NOT NULL CHECK (mode IN ('mention', 'roundtable')),
    independent_review    INTEGER NOT NULL DEFAULT 0,
    watermark_seq         INTEGER NOT NULL, -- 本轮冻结的公共时间线水位
    authorized_members_json TEXT NOT NULL,  -- 本轮授权可发言的 assistant_instance_id 列表
    summarizer_id         TEXT NOT NULL DEFAULT '',
    shared_memory_refs_json TEXT NOT NULL DEFAULT '[]', -- 用户显式分享入群的记忆摘录引用
    budget_json           TEXT NOT NULL,
    status                TEXT NOT NULL CHECK (status IN ('queued', 'running', 'completed', 'stopped', 'failed')),
    created_at            INTEGER NOT NULL,
    finished_at           INTEGER NOT NULL DEFAULT 0,
    UNIQUE (conversation_id, initiator_principal_id, request_id),
    FOREIGN KEY (conversation_id) REFERENCES sessions(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS group_chat_turn_steps (
    turn_id               TEXT NOT NULL,
    step_index            INTEGER NOT NULL,
    assistant_instance_id TEXT NOT NULL,
    step_kind             TEXT NOT NULL CHECK (step_kind IN ('reply', 'review', 'summary')),
    context_watermark_seq INTEGER NOT NULL, -- 独立评审模式下所有 review 步骤共享 turn.watermark_seq
    status                TEXT NOT NULL CHECK (status IN ('pending', 'running', 'completed', 'skipped', 'failed', 'stopped')),
    message_id            INTEGER NOT NULL DEFAULT 0,
    reason                TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (turn_id, step_index),
    FOREIGN KEY (turn_id) REFERENCES group_chat_turns(turn_id) ON DELETE CASCADE
);
```

---

## 4. 核心领域接口与权限交集计算（`internal/role`）

### 4.1 核心结构体与 Resolver 接口

```go
package role

// EffectiveGrant 是运行时针对单次对话或职能调用计算并冻结的权限交集。
type EffectiveGrant struct {
    GroupID             string
    PrincipalID         string
    RoleID              string
    RoleKind            Kind   // "assistant" | "function"
    RoleRevision        int64
    AssistantInstanceID string // 仅 assistant 填充
    ModelID             string // 解析后的有效模型
    MaxSecurityMode     string // 有效安全模式上限（取会话模式与 Role 上限中更严格者）
    AllowedSkills       map[string]struct{}
    HandTools           map[HandToolKey]HandToolPermission
    DelegatableFuncs    map[string]DelegateConstraint
    Digest              string // 规范 JSON 的 sha256，供审计与预检比对
}

type HandToolKey struct {
    HandPrincipalID string // 对应 hand_credentials.id
    WorkspaceDigest string // sha256(WorkDir)
    ToolName        string
}

type HandToolPermission struct {
    AccessLevel    string // "read" | "write"
    RequireConfirm bool
}

type Resolver interface {
    // ResolveAssistant 计算用户与助理对话的有效权限交集。
    ResolveAssistant(ctx context.Context, req AssistantResolveRequest) (EffectiveGrant, error)
    // ResolveDirectFunction 计算用户直调职能的有效权限交集。
    ResolveDirectFunction(ctx context.Context, req DirectFunctionResolveRequest) (EffectiveGrant, error)
    // ResolveDelegatedFunction 计算助理委派职能的四方权限交集。
    ResolveDelegatedFunction(ctx context.Context, req DelegatedFunctionResolveRequest) (EffectiveGrant, error)
    // RevalidateDispatch 在真正派发远程工具前复核当前权限、原冻结上限与设备稳定主体。
    RevalidateDispatch(ctx context.Context, grant EffectiveGrant, target DispatchTarget) error
}
```

### 4.2 权限交集与安全模式收紧算法

1. **主体与工作区校验**：先核对 `face_principal_id` 仍存在于 `face_tokens` 且属于 `workspace_members(group_id, face_principal_id)`，并持有对应 Face scope 与 `role_principal_acls` 标志位。
2. **安全模式取严**：定义严格度顺序 `strict (3) > normal (2) > review (1) > yolo (0)`；最终有效模式 `effectiveMode = maxStrictness(sessionMode, roleRevision.MaxSecurityMode)`。
3. **Hand 工具交集**：
   - 用户与助理对话：`UserAllowed(session) ∩ RoleHandGrants(action_scope ∈ {direct, both}) ∩ RequestScope`。
   - 用户直调职能：`UserAllowed(session) ∩ FuncHandGrants ∩ ExplicitInputScope`。
   - 助理委派职能：`UserAllowed(session) ∩ AssistantHandGrants(action_scope ∈ {delegate, both}) ∩ AssistantDelegateTarget.ScopeConstraint ∩ FuncHandGrants ∩ ExplicitGrant`。
   - 派发前通过 `hub.Peer.PrincipalID`（即 `hand_credentials.id`）匹配 `HandToolKey.HandPrincipalID`，并复核 `remoteexec.Authority.RevalidateDeviceTool`。若设备以同名重建导致 `PrincipalID` 变化，立即返回 `ErrDevicePrincipalChanged` 并阻断。
4. **Skill 交集**：`skill.Store.IndexForGroup(groupID)` 与 `role_skill_bindings(role_id, revision)` 取交集，同时作用于系统提示词索引、`always` 自动注入、`view_skill`、`list_skills` 与 Face 手动 Skill 引用。
5. **Catalog 裁剪**：`conversation.Actor` 与 `FunctionWorker` 均根据 `EffectiveGrant` 构造会话/执行专属的 `executor.Catalog`（例如无 Hand 权限的纯角色扮演助理直接隐藏 `use_hand` / `select_hand` 等设备工具，不暴露给模型）。

---

## 5. 读写职能统一执行引擎（Function Runtime）

复用并泛化 `internal/delegation/` 现有的调度、配额、审批挂起与重启对账骨架，构建支持**只读与读写 Hand 工具**的统一职能执行引擎：

### 5.1 接纳与幂等流

```mermaid
sequenceDiagram
    participant Caller as 用户直调 / 助理 invoke_function
    participant Resolver as role.Resolver
    participant Store as SQLite (function_runs)
    participant Sched as Function Scheduler
    participant Worker as Isolated Function Worker
    participant Runtime as executor.ToolRuntime
    participant Broker as approval.Broker
    participant Hand as Hand Node

    Caller->>Resolver: 校验主体、Role 修订与权限交集
    Resolver-->>Caller: EffectiveGrant (含 Digest)
    Caller->>Store: 原子写入 function_runs (按 idempotency_key 去重)
    Note over Store: 同键同 intent_digest 返回原 run_id；意图变化返回 ErrConflict
    Store-->>Sched: 唤醒排队调度
    Sched->>Worker: 占用 Hand/全局配额槽位并启动隔离 Core
    Worker->>Runtime: 执行冻结 Catalog 中的工具（含读写 use_hand）
    alt 触发安全策略审批
        Runtime->>Broker: 提交绑定 function_run_id + role_rev + args_digest 的审批单
        Worker->>Store: 原子转态 waiting_approval，暂停预算计时，释放执行槽
        Note over Broker: Face/REPL 用户单次裁决
        Broker-->>Sched: 裁决落库并唤醒重领
        Sched->>Resolver: 重占槽前复核当前 ACL + Hand 主体/工作区/契约
        alt 复核通过且获批
            Worker->>Hand: 携带一次性 Approval 派发 RPC
            Hand-->>Worker: 返回结果
        else 拒绝/过期/撤权/契约变化
            Worker->>Store: 收束为 failed/cancelled 并同事务写唯一终态报告
        end
    end
    Worker->>Store: 同事务提交终态 + conversation_reports 唯一报告
```

### 5.2 关键工程设计

- **双入口统一队列**：
  - 用户直调经 `face.function.invoke`（或 CLI），幂等键为 `direct:<principal_id>:<request_id>`。
  - 助理委派经注册的 Mind 本地工具 `invoke_function`（与旧 `delegate` 兼容共存），宿主自动注入 `parent_chat_id` 与递增 `call_seq`，幂等键为 `delegate:<parent_chat_id>:<call_seq>`。
- **读写工具审批与槽位释放**：
  - 写操作（如 `write_file`、`edit_file`、`exec_command` 写命令或 `require_confirm = true` 的工具）进入 `executor.ToolRuntime` 时，如果策略或 `ForceUserApproval` 要求确认，不阻塞占住全局 Worker 并发槽：
  - 将冻结调用与 `approval_id` 持久化，把 `function_runs.status` 置为 `waiting_approval`，累加 `budget_consumed_ms` 后释放执行槽。
  - 审批单元数据携带 `role_id`、`role_revision`、`function_run_id`、`parent_assistant_id` 与冻结参数投影（`tool-display.v1`），推给有权限的 Face 订阅连接。
  - 获批后重新入队占槽，派发前再次执行 `role.Resolver.RevalidateDispatch` 与 `remoteexec.Authority.RevalidateDeviceTool`；若期间发生撤权或参数/设备变化，直接 fail closed。
- **取消与重启对账**：
  - 收到取消请求时：若处于 `queued` 或 `waiting_approval`，事务内直接转 `cancelled` 并同步取消未决审批单、提交终态报告；若处于 `running`，标记 `cancel_requested`，向在途 foreground run 发送 `rpc_cancel` 或通过 `TaskService` 对账后台任务，确认后再落 `cancelled` 终态。
  - Mind 启动恢复时扫描所有非终态 `function_runs`：未派发动作或失效审批收束为 `interrupted` 并补齐唯一报告；已派发后台任务转入 `TaskReconciler` 持续对账。

---

## 6. Hermes 风格长期记忆引擎（`internal/memory`）

### 6.1 核心设计与容量约束

参考 Hermes Agent 的分层记忆理念，针对 Half-Pi 的多助理 SQLite 架构落地为三层协作机制：

| 层级 | 模块与存储 | 约束与机制 |
| --- | --- | --- |
| **Layer 1：双槽位精炼记忆** | `assistant_memories`（`agent_notes` 默认 2,200 runes；`user_profile` 默认 1,375 runes） | 硬字符上限；写入超限直接拒绝并返回当前占用和条目列表，驱动模型合并精简；支持 `user_locked` 防止模型自动覆写 |
| **Layer 2：情景全文检索** | `session_memory_fts`（SQLite FTS5） | 会话 Compact 或回合归档时异步写入脱敏摘要切片；按 `(group_id, assistant_instance_id)` 强制隔离查询 |
| **Layer 3：冻结快照与缓存保护** | `MemorySnapshot`（内存缓存 + `sessions.memory_snapshot_version`） | 会话启动时冻结进 System Prompt 稳定前缀，中途写库不改当前前缀；仅在新会话、Compact、用户显式刷新或撤权时重建 |

### 6.2 模型记忆工具契约

在为助理构建专属 `executor.Catalog` 时自动挂载两个 Mind 本地工具（受统一 `ToolRuntime` 与审计管辖）：

1. `memory_manage`：
   - 参数：`bank ("agent_notes" | "user_profile")`、`action ("add" | "replace" | "remove" | "consolidate")`、`entry_id`（修改/删除时必填）、`content`、`replace_entry_ids`（`consolidate` 原子合并多条为一条）。
   - 校验规则：
     - 目标条目 `user_locked == 1` 时拒绝模型 `replace`/`remove`/`consolidate`，返回 `memory_entry_locked`。
     - 事务内重算该槽位活跃条目总 `char_count`，若超过上限，回滚并返回结构化 `MemoryLimitExceeded{Bank, UsedChars, MaxChars, Entries: [...]}`，由模型在同一轮内先调用 `consolidate` 或 `remove` 腾出空间。
     - 成功提交时递增 `assistant_memory_heads.bank_version`，写入 `assistant_memory_audits`，并通过 `observer.Hub` 通知 `facegateway` 推送 `memory.changed` 事件。
2. `session_search`：
   - 参数：`query`、`limit`（上限 10）。
   - 查询 `session_memory_fts` 时硬性附加 `WHERE group_id = ? AND assistant_instance_id = ?` 并过滤当前用户无权访问的会话，返回脱敏片段与 `session_id` / `seq` 锚点。

### 6.3 Prompt Cache 冻结快照与组装顺序

为最大化 Anthropic / DeepSeek / OpenAI 兼容网关的 Prefix Cache 命中率，`agentcore.Core` 严格按**稳定性从高到低**组装请求：

```text
[1. 稳定前缀区 — 尽量跨轮次字节级不变]
  ├── Role 基础人设与安全模式规则（来自冻结 role_revision）
  ├── 冻结长期记忆块（MemorySnapshot：按 bank → created_at → entry_id 确定性排序）
  ├── 冻结可见 Skill 目录索引（工作区可见 ∩ Role 绑定，按名称排序）
  └── 冻结工具定义列表（Tools，按工具名排序）

[2. 历史消息区]
  └── Compact 摘要（若有） + 增量持久化消息

[3. 易变上下文区 — 不污染前缀缓存]
  └── 本轮动态会话报告投影、显式引用的报告/证据摘录、当前用户输入
```

> 注：现有 [`report_context.go`](../modules/half-pi-mind/internal/agentcore/report_context.go) 将动态报告拼接到 `req.System` 末尾；接入 Role 与长期记忆后，需确保动态报告块始终位于冻结前缀之后（或按 provider 缓存断点规范标记缓存边界），避免动态报告变动导致前面的人设、记忆和工具目录一起缓存失效。

**快照生命周期与失效规则**：
- `Actor` 初始化时调用 `memory.Service.LoadSnapshot(ctx, instanceID, access)`，记录 `(bank_version, revocation_epoch, snapshot_digest, entry_ids)`。
- 正常对话中 `memory_manage` 或用户编辑只递增 `bank_version`，**不改变**当前 `Actor` 持有的 `MemorySnapshot`（前端收到 `memory.changed` 后对比 `actor.memory_snapshot_version < head.bank_version`，提示用户可点击「立即应用」）。
- **强制失效**：
  1. 发生权限撤销或用户勾选「立即清除」时，事务递增 `revocation_epoch`；
  2. `agentcore.modelEnvironmentToken` 增加 `RoleRevision`、`MemoryRevocationEpoch` 与 `MemorySnapshotDigest`；
  3. 每次模型请求 `preflightModelRequest` 核对 `revocation_epoch`，一旦变化立即重算 `MemorySnapshot` 并停止注入已撤权条目；
  4. 用户通过 `face.memory.apply_snapshot` 显式刷新，或会话执行 Compact 重建上下文时，同步更新 `Actor` 的 `MemorySnapshot` 到最新 `bank_version`。
- **审计与缓存统计**：
  - 每次模型请求审计记录实际携带的 `memory_snapshot_digest` 与 `memory_entry_ids`。
  - 扩展 `internal/llm/provider.go` 的 `Usage` 结构：
    ```go
    type Usage struct {
        InputTokens         int
        OutputTokens        int
        CachedInputTokens   int
        CacheCreationTokens int
        CacheStatus         string // "hit" | "miss" | "unknown"
    }
    ```
  - 统计维度按 `(role_kind, role_id, assistant_instance_id)` 聚合上报至 lifecycle observer，适配器未返回缓存字段时一律记 `unknown`。

### 6.4 后台自动反思整理（Background Memory Reviewer）

- 在助理的一轮 `Chat` 成功提交后，若 Role 的 `memory_config.auto_review` 开启且满足最小消息增量与冷却时间（避免每轮重复跑），提交一条低优先级异步任务到受限单协程队列。
- Reviewer 在独立只读上下文读取本轮新增消息与当前双槽位记忆内容，仅开放 `memory_manage` 工具，受严格 token/步数预算（如 1–2 步）限制，且无法改动 `user_locked == 1` 条目。
- 所有写操作记录 `origin = 'model_review'` 与审计日志，对用户完全可见、可回退、可锁定。

### 6.5 Face 快捷管理接口

`facegateway/memory.go` 暴露完整结构化命令（需协商 `memory.v1`）：
- `face.memory.list`：按 `assistant_instance_id` 返回两个槽位的容量使用、条目列表、`bank_version` 及当前会话已应用快照版本。
- `face.memory.upsert` / `face.memory.delete` / `face.memory.set_lock`：带 `expected_version` 乐观锁校验（冲突返回 `conflict` 与最新版本），写入 `origin = 'user_manual'`。
- `face.memory.apply_snapshot`：主动把指定会话的 `Actor` 冻结快照刷新到最新 `bank_version`（仅在会话空闲时执行，忙时返回 `busy`）。

---

## 7. 多助理群聊编排（`internal/groupchat`）

### 7.1 `Moderator` 确定性状态机

群聊复用 `sessions`（`conversation_kind = 'group'`）与 `conversation.Manager` 的单房间并发控制，由 `internal/groupchat/moderator.go` 驱动一轮完整编排：

1. **接纳与锁**：获取该群聊房间独占操作锁，校验发起者权限与目标助理成员资格，按 `(conversation_id, principal_id, request_id)` 事务幂等写入 `group_chat_turns` 与 `group_chat_turn_steps`，冻结公共消息水位 `watermark_seq` 与用户显式分享的 `shared_memory_refs`。
2. **计划生成**：
   - `mode = "mention"`：校验客户端提交的结构化 `target_assistant_instance_id`（必须属于 `group_chat_members` 且发起者有调用权）；未传时取房间 `default_assistant_id`，仍为空则返回 `invalid_request` 要求用户选择。**严格忽略任何消息正文中的 `@` 文本。**
   - `mode = "roundtable"`：按用户授权的有序名单生成串行 `reply` 步骤；若 `independent_review = true`，所有 `review` 步骤绑定相同的 `context_watermark_seq = turn.watermark_seq`，全部落库后再执行 `summary` 步骤（水位推进至所有 review 消息之后）。
3. **单步执行与上下文隔离**：
   - 为每位发言助理构造受限上下文视图：公共时间线（`seq <= step.context_watermark_seq` 且 `visible_scope = 'group'`）+ 该助理自身 Role 人设与技能 + 用户显式附带的 `shared_memory_refs`（**不注入该助理的私人 `assistant_memories`**）。
   - 该助理的工具调用经过其自身 `role.Resolver` 权限交集与群聊共享策略双重收紧，审批绑定 `(conversation_id, turn_id, step_index, assistant_instance_id)`。
   - 每步回复以 `(turn_id, step_index)` 幂等落入 `messages`（携带 `sender_kind = 'assistant'`、`sender_id = assistant_instance_id`），并投影为 `face.event`（`group_chat.turn.changed` / `group_chat.step.changed`）。
4. **中断与恢复**：
   - 轮次预算耗尽、用户发送 `face.group_chat.turn.stop` 或成员/用户权限撤销时，取消当前活跃步骤、将后续 `pending` 步骤标记 `stopped`、保留已落库发言。
   - 断线重连或同 `request_id` 重放时，查询 `group_chat_turns` 与 `group_chat_turn_steps`，直接恢复进度与已落库消息，确保单步发言绝不重复写入。

### 7.2 可插拔 `Director` 接口预留

```go
package groupchat

// DirectorSuggestion 是模型导演输出的纯调度建议，必须经 Moderator 校验后才可执行。
type DirectorSuggestion struct {
    NextAssistantIDs []string
    ShouldStop       bool
    Reason           string
}

// Director 仅读取本轮获授权的公共上下文与参与者简介，不持有任何 Hand、审批或私人记忆权限。
type Director interface {
    Suggest(ctx context.Context, input DirectorInput) (DirectorSuggestion, error)
}
```

`Moderator` 校验 `DirectorSuggestion` 中的所有 ID 必须属于本轮 `authorized_members` 且未超预算；任一校验失败或调用超时即安全降级为确定性顺序或结束本轮。

---

## 8. Face 协议扩展与 CLI 管理入口

### 8.1 Face 能力协商与 Scope

新增可选 `FaceFeature`（遵循现有 `face.capabilities.get` 显式协商机制，未协商的旧 Face 不受任何影响）：

| Feature | 依赖 | 涵盖命令与事件 |
| --- | --- | --- |
| `roles.v1` | 无 | `face.role.list`、`face.role.get`；`face.conversation.create` 可选传 `assistant_instance_id`；快照携带 `role_binding` |
| `role_functions.v1` | `roles.v1`、`reports.v1` | `face.function.invoke`、`face.function.get`、`face.function.list`、`face.function.cancel`；事件 `function_run.changed`；审批载荷补充 `role_context` |
| `memory.v1` | `roles.v1` | `face.memory.list`、`face.memory.upsert`、`face.memory.delete`、`face.memory.set_lock`、`face.memory.apply_snapshot`；事件 `memory.changed` |
| `group_chat.v1` | `roles.v1` | `face.group_chat.create`、`face.group_chat.turn.start`、`face.group_chat.turn.stop`、`face.group_chat.turn.get`；事件 `group_chat.turn.changed` |

新增细粒度 Face Scopes（纳入 `store/face_token.go` 的 `validFaceScopes` 校验）：
- `face:roles:read`、`face:roles:invoke`、`face:roles:manage`
- `face:memory:read`、`face:memory:write`
- `face:group_chat:write`

### 8.2 Mind 本地管理 CLI / IPC

沿用 `internal/management` + `internal/adminipc` + OS 状态锁路径（在线走 IPC，离线持锁开 Store，所有变更同事务写入 `management_audits`）：

```bash
half-pi-mind workspace member add|list|remove --group <id> --face <label> [--role member|admin|viewer]
half-pi-mind role create|update|get|list|archive|clone --group <id> --kind assistant|function ...
half-pi-mind role grant-hand --role <id> --hand <label> --workspace <dir> --tool <name> --scope direct|delegate|both --access read|write
half-pi-mind role grant-face --role <id> --face <label> [--discover] [--invoke] [--manage] [--memory-read] [--memory-write]
half-pi-mind memory list|export|lock|delete --instance <assistant_instance_id>
```

注：CLI 中传入 `--hand <label>` / `--face <label>` 仅作运维输入便捷解析，入库时立即解析并固化为对应的稳定数字主体 ID（`hand_credentials.id` / `face_tokens.id`）。

---

## 9. 实施顺序与测试验收矩阵

### 9.1 实施顺序（与产品阶段 R1–R4 对齐）

1. **R1（配置、ACL 与会话绑定）**：落地 `workspace_members`、`roles`、`role_revisions`、`role_*` 绑定表、`assistant_instances`、`sessions` 增量迁移、`internal/role.Resolver`、CLI/IPC 管理命令、`roles.v1` Face 能力及 `agentcore` 权限交集与 Catalog 裁剪。
2. **R2（读写职能执行引擎）**：落地 `function_runs`、统一接纳与幂等、读写工具审批挂起/重占槽/复核、`invoke_function` 与 `face.function.*`、`role_functions.v1` 及唯一终态报告。
3. **R3（Hermes 长期记忆与缓存统计）**：落地 `assistant_memories`、`assistant_memory_heads`、`session_memory_fts`、`internal/memory` 工具与超限整合、Prompt Cache 冻结快照与撤权即时失效、后台反思整理、`llm.Usage` 缓存回执统计与 `memory.v1` Face 快捷管理。
4. **R4（多助理群聊）**：落地 `group_chat_*` 表、`internal/groupchat.Moderator`、点名与显式会商（串行 + 同水位独立评审 + 汇总）、`group_chat.v1` 及后续 `Director` 评估。

### 9.2 测试与发布验收基线

- **单元与并发测试**：所有受影响模块（`half-pi-core`、`gateway-core`、`half-pi-mind`、`half-pi-face`）必须通过 `go vet ./...` 与 `go test -race -count=1 ./...`。
- **重点单测覆盖**：
  - 权限交集矩阵（含同名重建 Face/Hand 导致 `PrincipalID` 变化阻断、安全模式取严、`Skill` 交集）。
  - 读写职能审批全路径（挂起释放槽位、预算暂停、获批后复核设备契约、参数篡改与撤权 fail closed、Mind 重启对账）。
  - Hermes 记忆边界（rune 精确上限拒写返回条目清单、`consolidate` 原子合并、`user_locked` 拒绝模型改写、并发编辑 `expected_version` 冲突、冻结快照跨轮字节级不变、撤权触发 `revocation_epoch` 立即失效）。
  - 群聊状态机（正文 `@` 无副作用、独立评审同水位隔离、私人记忆默认不泄漏、同 `request_id` 重放不重复落库）。
- **真实进程 E2E 验收**：使用临时 HOME/SQLite、动态端口、真实 `-race` 编译的 `half-pi-mind` + `half-pi-hand` + `half-pi-face`（Headless）与 `llm.ScriptedProvider`，验证旧库平滑升级、缺少新能力的旧 Face 兼容、跨设备读写职能审批、凭据撤销即时断连及脱敏审计表检查。
