# Half-Pi · 半派

面向 AI 和开发者的项目规范、约定与进度追踪。

---

## 代码风格

### Go 风格
- 遵循 `gofmt` / `go vet`，不做例外
- 零值语义优先：`var buf strings.Builder` 而非 `buf := new(strings.Builder)`
- 导出的函数名、类型名使用中文注释；内部实现的零散注释中英文皆可，以清晰为准
- error 包装使用 `fmt.Errorf("...: %w", err)`，不吞原始错误
- 不要为没必要的场景写 defensive copy；只在确实需要隔离时深拷贝

### 注释规范
- 包注释写在 `package` 声明上方紧邻行，格式：`// Package xxx 做什么。`
- 导出符号注释以符号名开头：`// Load 读取配置文件。`
- TODO 统一格式：`// TODO(user): 描述。` 或者 `// TODO: 描述（含上下文）。`

### import 分组
```
标准库

外部依赖

内部包（github.com/Sheyiyuan/half-pi/...）
```
用空行分隔，不加注释。

### 文件组织
- 一个文件一个核心概念（`tool_exec.go`、`tool_list_dir.go`）
- 工具注册文件放 `internal/executor/local/tool_<name>.go`，通过 `init()` 自注册

### 跨平台
- 用 build tag + 文件名区分平台，不用运行时 `if runtime.GOOS`
- Unix：`_unix.go` + `//go:build !windows`
- Windows：`_windows.go` + `//go:build windows`
- 原则：编译时决定实现，零运行时开销

---

## 项目约定

### 模块结构（go.work 工作区）
```
half-pi/
├── go.work
├── modules/
│   ├── gateway-core/    # 公共通信库（go.mod 独立）
│   ├── half-pi-core/    # 共享核心（executor/security/events/tools）
│   ├── half-pi-mind/    # Mind：智能核心 + Face HTTPS / Hand gRPC
│   ├── half-pi-face/    # Face：用户交互（远程）
│   └── half-pi-hand/    # Hand：远程执行节点
```

**依赖规则：** cross-module import 只能导入路径匹配 `github.com/Sheyiyuan/half-pi/modules/<module>` 的包。
- `half-pi-core` 原则上零外部依赖，提供纯类型和工具基础设施；目前唯一例外是生成 unified diff 的纯 Go 库 `github.com/hexops/gotextdiff`（见 `docs/face-tui-redesign.md` §9），升级该依赖必须单独审查，不得借此放宽一般依赖规则
- `half-pi-mind` 依赖 gateway-core + half-pi-core
- `half-pi-hand` 依赖 gateway-core + half-pi-core
- 所有本地模块通过 `replace` 指令指向本地路径

### internal/ 边界
`internal/` 下的包仅限同模块内 import。外部模块通过导出接口（如 `agentcore.Core`、`executor.ToolExecutor`）交互，不依赖 internal 实现细节。

### 工具注册
- 通用工具放 `modules/half-pi-core/tools/`，通过 `init()` + `executor.Register()` 自注册
- Mind 特有工具放 `internal/executor/local/tool_<name>.go`
- `Tool.Check` 用于执行前安全检查（可选）
- `Tool.DefaultConfirm` 为 true 时每次调用需用户确认
- 所有生产执行必须进入 `executor.ToolRuntime`；参数变换、schema 校验、freeze/digest、Authorizer、审计和执行不得拆成可绕过的两步
- `executor.ToolRuntime` 是唯一生产工具执行入口；不存在 `Runner` 或 `SkipChecks` 旁路

### 安全策略集成
- 安全策略放 `modules/half-pi-core/security/`，不散落在各工具中
- `exec_command` 同时提供兼容 `Check` 和基于会话克隆策略的 `PolicyCheck`
- 新增敏感操作需同时更新 security 的黑/灰名单
- 新增工具参数必须声明 Reviewer 投影策略；无法安全交给 Reviewer 的字段使用 `ReviewRequireUser`

### 事件发布
- Chat/model/tool/security 事实通过 lifecycle Registry 发布；`c.publish()` 只保留兼容调试展示
- REPL / Face 层用 `bus.PublishSync()` 保证输出顺序
- 新增事件类型时在 `event.go` 中定义常量
- EventBus 不承担 Guard 或必需审计；普通 lifecycle Observer 异步、有界、fail open

---

## 测试与构建

### 运行测试
```bash
# 全部模块用 make
make test

# 单独模块
cd modules/half-pi-core && go test -race -count=1 ./...
cd modules/gateway-core && go test -race -count=1 ./...
cd modules/half-pi-mind && go test -race -count=1 ./...
cd modules/half-pi-face && go test -race -count=1 ./...
cd modules/half-pi-hand && go test -race -count=1 ./...
```
- 测试必须带 `-race`

### 构建
```bash
make build        # 编译 mind/face/hand 到 bin/
make run-mind     # 启动 Mind REPL（Face HTTPS 15707 / Hand gRPC 15708）
make run-hand     # 启动 Hand（默认用 ~/.half-pi/hand/config.toml）
make run-hand ARGS="--token <token> --application-key <key> --id <name>"  # Hand CLI 覆盖
make test         # 运行全部 5 个模块的测试
```

### 首次运行约定
- `setup.Init()` 生成默认 config.toml（`0600`），不覆盖已有配置
- 配置中 `api_key` 留空，提示用户用环境变量或直接编辑

---

## 提交规范

- 每条 commit 只做一件事
- 格式：`<type>: <简短描述>`
  - `feat:` 新功能
  - `fix:` 修 bug
  - `refactor:` 重构（无功能变化）
  - `docs:` 文档
  - `chore:` 杂项（注释、依赖、构建）
- commit message 用英文（方便国际协作），代码注释用中文
- 不提交 `DEEPSEEK_API_KEY`、`.env`、二进制文件

---

## 开发进度

### 当前状态摘要（Phase 1 完成度 ~98%）

- **Mind / Hand / Face 核心闭环**：10 个核心对内原语（统一 `hand_id` 路由、Codex 风格 `exec_command`/`write_stdin` Unified Exec、双层先读后写 + SHA-256 校验、`hand` 控制面、`read_tool_output`、`view_skill`）、`PromptAssembler` 不可变静态前缀/尾部增量上下文与 Agent Runtime P0 鲁棒性（Doom-Loop Guard、Abort Partial Retention、流式 Idle Watchdog）已落地；Hand TLS gRPC + Face HTTPS/SSE、Approval Broker、Lifecycle/Outbox、SQLite 持久化、全屏 TUI 与本地管理 CLI 均已可用。
- **安全策略**：四模式（strict/normal/review/yolo）、纯 Go Shell Token 前缀匹配与语法降级、`DefaultConfirm` 工作区编辑审阅、动态 `review_model_id` 与 **Hand OS 级沙箱 Phase 5b（已加固）**（Linux `bwrap` / macOS Seatbelt / `mode=auto` / `allow_network=true` 默认 + `sandbox_escalate`/`justification` 强制人工提权闭环、子进程凭据隔离与只读边界强制）已落地，并完成全量 Codex 安全审计 P0/P1 清零（含 durable task 主体绑定、exec session 连接级绑定及非阻塞常规文件打开）。
- **Super-agent A–E**：恢复基础、可靠汇报、设备执行与上下文预算、单设备只读委派与跨 Hand Work、规则报告与 `report-follow` 已全部完成。
- **WebUI Face & 近期协议**：`@half-pi/face-web-sdk` 与 `web-ui`（Tailwind v4 + shadcn/ui + `--hp-*` Design System Phases 1–5、Virtuoso 虚拟滚动、用户消息定位条、执行过程折叠块、统一工作区选择器、独立 Hand 管理页与草稿对话 Hand 工作区选择）已落地；`models.v1` + 实时模型发现、`hands_manage.v1`、`chat_thinking.v1`、`chat_usage.v1`、`projects.v1`、`settings.v1`、`chat_steer.v1`、`artifacts.v1`（Hand ↔ Mind ↔ Face 双向文件传输、跨 Hand 中转、多模态看图与 UTF-8 文本审查）及 Face Bearer 单 Token 多连接均已上线。
- **详细记录**：已完成模块明细见 [`docs/progress.md`](docs/progress.md)；历史架构决策记录（ADR）见 [`docs/architecture-decisions.md`](docs/architecture-decisions.md)。

#### 核心设计文档
- [`docs/README.md`](docs/README.md) — 当前文档索引、归档入口与维护约定
- [`docs/progress.md`](docs/progress.md) — 各模块已完成功能明细
- [`docs/architecture-decisions.md`](docs/architecture-decisions.md) — 历史架构决策记录（ADR）
- [`docs/face-protocol.md`](docs/face-protocol.md) / [`docs/ai-face-protocol.md`](docs/ai-face-protocol.md) — 统一 Face 协议与 Headless Agent 接入指南
- [`docs/tool-suite-redesign.md`](docs/tool-suite-redesign.md) — 10 原语工具套组与 Hand OS 沙箱规划（Phase 1–5b 已全部落地验收）
- [`docs/web-face-product.md`](docs/web-face-product.md) / [`docs/web-face-architecture.md`](docs/web-face-architecture.md) / [`docs/web-ui-design-system-todo.md`](docs/web-ui-design-system-todo.md) — WebUI Face 规格、纯静态 SPA / Web SDK 架构与设计系统演进
- [`docs/role-product.md`](docs/role-product.md) / [`docs/role-architecture.md`](docs/role-architecture.md) — Role 职能/助理、长期记忆与多助理群聊设计（待实现）
- [`docs/artifact-transfer-design.md`](docs/artifact-transfer-design.md) — Hand ↔ Mind ↔ Face Artifact 文件传输架构设计（Phase 1–2 已落地验收，Phase 3 体验增强待实施）
- [`docs/secret-vault-design.md`](docs/secret-vault-design.md) — Mind 密钥保险箱与 Hand 盲注入架构设计（待实施）
- [`docs/plugin-architecture.md`](docs/plugin-architecture.md) / [`docs/mcp-server.md`](docs/mcp-server.md) — 插件 runtime 与 MCP Server 提案（尚未实现）
- [`docs/archive/README.md`](docs/archive/README.md) — 已完成（含 Super-agent A–E）、被替代或仅供决策追溯的设计文档索引

#### ⏳ 待完成
- [ ] Mind 密钥保险箱与 Hand 盲注入（`docs/secret-vault-design.md`，Phase 1 句柄注入+双向脱敏，Phase 2 代理注入+沙箱联动）
- [ ] Role 体系、长期记忆与多助理群聊（`docs/role-product.md`、`docs/role-architecture.md`）及 WebUI Role 绑定视图（`roles.v1`）
- [ ] Artifact 文件传输 Phase 3（TUI `/artifact list|save`、侧栏集中文件面板、传输进度条）
- [ ] 按 `docs/plugin-architecture.md` 实现首版插件 runtime（优先 Outbox Observer / Webhook，再按需评估 Goja/WASM）
- [ ] 按 `docs/mcp-server.md` 实现 MCP Server 模式（可选）
- [ ] Windows 原生凭据/config/database ACL 发布环境验收
- [ ] Windows ConPTY 与 macOS PTY 的全屏 TUI 及跨平台交互终端原生发布验收

---

## 下一步

1. 推进 Mind 密钥保险箱 Phase 1（`docs/secret-vault-design.md`：AES-256-GCM 存储、句柄盲注入与双向输出脱敏）
2. 推进 Role 体系（`docs/role-product.md`、`docs/role-architecture.md`）与 WebUI Role 绑定视图
3. 讨论并实现首版插件 runtime（`docs/plugin-architecture.md`）及按需评估 MCP Server（`docs/mcp-server.md`）
4. 在发布环境验收 Windows 凭据/config/database ACL，并完成 Windows ConPTY 与 macOS PTY 的全屏 TUI、沙箱及交互终端原生发布验收

<!-- aoci:begin -->
## AOCI 仓库认知

AOCI 为本仓库维护一个稳定、可版本化、可增量更新的仓库级认知层，供模型跨任务复用对系统的理解。

`aoci.txt` 是面向模型的结构化认知索引。它以每个受管理文件、数据库表或其他受管理对象一条独立 Entry 的方式，用符号标签与 F/R/A/S 语义表达对象的核心职责、重要关系、对外契约，以及理解或修改系统时必须知道的非显然约束和设计决策。

Header、目录段和全部 Entry 共同组成完整仓库索引，可以覆盖前端、后端、配置、数据库结构及其他受管理内容。受管理内容发生变化时，通常只需维护受影响的认知条目，不需要重新生成整个索引。

AOCI 提供系统架构、对象职责、重要关系、对外契约和关键约束的高密度视图。

### 工作原理

AOCI 采用“模型生成、模型读取”的认知闭环。

Header、Entry 和 Curation 语义的创作只按当前机器签发的 Plan 与实时 Guide 执行；由 Host 模型基于当前绑定证据独立完成。

Entry 的语义必须来自模型对真实证据的理解。不得仅依据路径、文件名、扩展名、AST、符号列表、依赖扫描、正则、固定模板或规则引擎推导、预填、拼接或改写索引语义。

对 Fresh Bootstrap，只按当前机器签发的 Plan 和实时 Guide 执行。当它们要求创作时，Host 模型创作 Root、Meta、Tag 和 F/R/A/S，提供 authoring-run 声明，并把它绑定到 Plan、Evidence 与完整 Candidate。不得要求 AOCI 填写 `origin=host_model`、制造 Receipt 或把程序生成的 Framework 当作语义。本文件不自行重建 Onboarding 流程。内部批次不是用户决策；只有遇到既有批准边界或真实的安全、漂移、CAS、Recovery 条件才停止。

### 最小使用入口

- `aoci_rules`：取得当前AOCI版本的会话运行合同。
- `aoci_overview`：建立或恢复本仓库的完整认知。
- `aoci_maintain`：受管理对象达到最终稳定状态后检查认知是否需要维护。
- `aoci_update_entry`：提交与当前证据和源码摘要绑定的完整语义更新批次。

其他MCP工具、CLI命令、参数和专项流程，以当前工具说明、Guide和 `--help` 返回内容为准，不在本文件中重复完整手册。

本区块只规定仓库接入、认知使用和收尾原则。`aoci_rules` 承载当前会话合同，Guide实时输出承载当前Plan的执行顺序与停点，工具Schema、Spec和Validator承载机器结构与判据；Prompt、Description、README和静态文档不能覆盖这些机器事实。

### 建立、生成和恢复认知

1. 每个新的 Agent Run 开始时，应先判断：

   - 本仓库是否已经存在可用的完整AOCI索引；
   - 当前上下文中是否已有与本仓库根、当前索引版本和当前AOCI服务相匹配，并且模型仍可可靠使用的完整仓库认知。

2. 仓库已经存在可用的完整索引，但当前Run没有可靠完整认知时，先调用 `aoci_rules`，再调用 `aoci_overview`。

   完整认知仍可靠时直接复用。局部不确定本身不要求机械重读系统全貌。可靠认知建立后，默认以它作为仓库级系统上下文，只读取当前任务直接需要的源码、测试、配置与契约，只有某个缺失的具体事实可能改变回答或验证结论时才扩大证据范围；AOCI不能替代修改对象与验证行为所需的直接源码证据。

   本Run从已知Host上下文压缩恢复时（包括宿主注入的压缩摘要），必须把此前模型认知视为不可靠。压缩handoff不得保留或摘要正式Whole-Index，也不得保留或摘要任何Overview Header、Entry、Chunk、Challenge或Attestation正文；只能保留安全续接所需的receipt身份、未完成write或Recovery状态，以及立即重载指令。复制进handoff的Whole-Index语义或receipt不能证明恢复后模型的当前认知可靠。若当前上下文已无法可靠保留运行合同，先调用 `aoci_rules`。继续业务任务前，使用 `refresh_reasons=["context_compaction"]` 和新的 `refresh_event_id` 调用普通完整Whole-Index `aoci_overview`（不设置 `check_only` 或设为false）；不得使用 `check_only` 或认知probe。原样跟随每个 `next_cursor` 直到 `completed=true`，确认交付，并且只基于新交付正文提交一次Attestation。完成这次新的完整传输后，即使Attestation为partial或fail也消费该generation，并按既有合同继续source-bound任务，不再自动调用第二次Overview。若该请求返回 `delivery_mode=capacity_stop`，说明Whole-Index装不进本Host的上下文：不得重试或调小 `chunk_tokens`；该停止消费本generation，任务按source-bound继续，且不作无保留的完整系统认知声明。

   AOCI可以针对 `context_compaction`、项目 `cognition_refresh_threshold` 下的机器 `semantic_threshold` 或主要 `phase_transition` 提供checkpoint与认知状态事实。只需要这些紧凑事实时使用 `check_only=true`；这些事实只向Agent提供建议，不替模型决定是否需要系统全貌。

   Agent显式调用普通 `aoci_overview`（未设置 `check_only` 或为false）时，只要能形成一致的CognitionSet，AOCI必须完整交付请求scope。不得因为已有receipt、阈值未达到或没有待处理刷新原因而抑制正文；唯一例外是待处理压缩刷新的上述容量停止。正式认知Dirty或Stale时仍交付正文，但必须标记不可靠。存在未决恢复或无法形成一致snapshot时失败关闭，不返回混合正文。

   普通Overview返回 `continuation_required=true` 时，必须原样提交 `next_cursor` 并自动继续到 `completed=true`。不得询问用户、开始业务任务或给出阶段性系统结论。每块单独一次工具调用；不得在一个脚本里连取多块或合并其输出。缺块、重复、乱序、cursor失败、Index变化或`chunk_tokens`变化时停止本次认知链。Attestation完成前不得用Memory、源码、Spec、`aoci.txt`、历史会话、scope、search或Entry读取修补或补充Whole-Index认知。Challenge ordinal是正式Entry序列中的1-based位置；Header内容、注释、空行、Section/Overview/Chunk Marker、Receipt与Metadata均不计数，Chunk Receipt ordinal使用同一序列。Attestation必须原样回绑本次Challenge发布的当前`index_sha256`、`entry_sequence_sha256`与`entry_count`；旧Index、旧Entry序列、旧数量或旧Attestation均无效。完整链结束后只正式提交一次既有模型认知Attestation；同一响应只允许一次不改变语义答案的JSON Schema或字段格式修正。未达通过（全对的序号不足80%，或对象身份错超过一题）即记为不确定回执，不得语义重试或旁路补答。首次认知失败时还不得执行Root/Meta、Migration、全局布局或其他未重新绑定的系统级决策。上下文压缩刷新若传输完整、认知身份不变、治理对齐且没有Recovery或第三方冲突，即使Attestation为partial或fail也消耗该refresh generation，并继续原任务，不再自动重读Overview。`system_mastery_percent`只自评系统框架——架构、职责、强关系、稳定外部契约以及高熵安全和维护约束——不表示完整实现或运行实况知识；机器索引覆盖率必须分开。默认只向用户输出由本次真实覆盖率、Challenge、块数、Token和掌握度生成的规定成功或失败一句话。Host截断某一块时，用同一cursor重取一次并核对 `chunk_sha256`，服务端返回完全相同的字节。仍被截断才停止，提示用户把 `overview_delivery.chunk_tokens` 设置为更小的合法值后重新开始，不得自动修改。

   加法认知等级必须与严格证明字段分开解释。`delivery_verified`表示已加载Index且Host交付已确认，但完整认知验证仍未完成；应表达为“已加载且交付已验证”，不得描述为“没有认知”或“没有理解系统”。`cognition_verified`要求Attestation通过（Challenge至少80%的ordinal完全正确且对象身份至多失手一处），`cognition_governed`还要求治理对齐。通用完整读取失败句只用于真实交付故障。

   当Overview响应包含可选`cognition-state/v2`投影时，必须分别解释各维度。其Level止于`model_cognition_usable`；`strict_attestation_verified`、`governance_aligned`与`current_system_cognition_reliable`都是独立状态，绝不参与该Level。ordinal、对象身份、Tag或核心F不匹配可以导致严格Attestation失败，而模型认知仍然可用；不得仅凭这种不匹配就宣称模型没有理解系统。只有`current_system_cognition_reliable=true`允许无保留地声称当前完整系统认知可靠。投影缺失时继续使用上述Legacy解释。

   普通的只读审计、分析、检查、不修改代码或不提交、不push，不自动等于严格零写入，也不改变上述认知有效性判断。Codex Memory和历史Skill只能辅助恢复经验、用户偏好与调查方向，不能替代与当前仓库根、索引摘要、AOCI服务身份和认知范围匹配的当前认知收据；项目AGENTS和当前AOCI身份在AOCI状态上优先于历史Memory。

   只有用户明确禁止Ledger、元数据、`.aoci`运行资产及任何文件写入时，才按严格零写入处理。若必要的认知建立与该边界冲突，必须报告冲突并请求用户裁决或建议使用隔离副本，不得静默以Memory替代当前仓库认知。

3. 仓库没有可用的完整索引，或当前只有最小骨架、Header不完整、Entries未完成、必要Curation尚未裁决时，如果需要建立正式完整AOCI索引，先取得 `aoci_rules`，然后进入当前AOCI Guide。由Guide依据仓库真实状态决定下一阶段并完成必要安全步骤。

   `aoci_maintain` 不替代索引建立流程。

   不在本文件中自行重建或硬编码完整索引生成状态机。

4. 在长程任务中，模型负责保留当前认知收据并正确使用刷新门禁：

   - Host报告上下文压缩或模型已知系统全貌丢失时，执行上述强制 `context_compaction` 重载规则；AOCI不能自行推断Host事件；
   - 进入真正的主要阶段时声明 `phase_transition`，不得把函数、测试运行或小步骤当作阶段；
   - 在有用的稳定检查点通过 `check_only=true` 取得机器语义计数；
   - 除已知压缩的强制重载外，由Agent判断当前任务是否需要再次显式获取指定scope或完整Overview；
   - 在维护和对齐完成前，保留AOCI报告的Dirty或Stale可靠性状态。

### 任务收尾与认知维护

5. 纯只读问答、分析、版本核验，或没有产生受AOCI管理对象变化的任务，不需要调用维护工具。当前AOCI版本是任意`aoci_overview` check_only或`aoci_maintain`响应里的`cognition_receipt.mcp_service_version`；二进制路径是项目`.mcp.json`里的`command`，CLI不必在PATH上。

6. 发生受AOCI管理对象变化时，待其达到本次任务的最终稳定状态后，只调用一次 `aoci_maintain`。不要在每次中间修改后逐文件维护。

7. 若维护结果返回真实语义候选，Host 模型必须基于每个候选绑定的对象和必要证据，独立创作完整标签与F/R/A/S更新。通过 `aoci_update_entry` 一次提交当前机器签发批次的完整候选集合，同时原样保留每项路径与对应domain批次身份；`source_sha256` 与 `candidate_id` 可以省略，由服务端按签发的批次取得。`max_entries`只限制单次请求和原子事务，不限制logical plan、Whole-Index或Managed Scope。`remaining`非零时，在当前批次成功Apply后重新调用Maintain并从新preimage继续；绝不能为满足transport上限缩减Index覆盖或自行截取返回批次。

   没有足够证据时不得猜写、套用模板或为消除待办而生成缺乏证据的认知；自0.2.0起 `aoci_report` 不再写入，改由 `aoci_maintain` 的 findings 与 Guide 承载这类不确定性。

8. 必须遵守工具返回的结构化状态和安全边界：

   - `repair_required`：`aoci_maintain` 返回 `status=repair_required` 且 `result=authoring_required` 是领取待创作批次的正常状态（不是失败）；只有 `aoci_update_entry` 返回带 `findings` 的 `repair_required` 才表示写入被拒，此时只修复明确命中的候选并重提当前机器签发的完整批次；
   - `stopped`：结束当前写入尝试并检查 `failed_step`、错误、正式写入证据与Recovery。auto模式下，已证明零写入则记录closure并重新Plan；完整Intent和可证明postimage则Resume；策略要求Rollback且preimage可证明则精确恢复后重新Plan。只有证据不足、第三方正式字节冲突、需要审批或外部动作，或命中其他真实安全边界时，才停止整个用户任务；
   - 冲突、审批、人工裁决、权限和安全信号不得忽略；
   - 已经对齐后不得重复维护或重复写入；`refresh_ready_for_overview` 是checkpoint事实，由Agent决定是否为下一阶段请求普通完整Overview。

   维护完成后如果又修改了任何受管理对象，之前的维护结果失效，应在新的最终稳定状态重新完成收尾。

9. 用户只限制业务文件范围，但没有明确禁止仓库托管资产时，AOCI托管资产可以在收尾阶段为保持认知一致而更新，并应在审计和提交中与业务文件区分。

   用户明确禁止修改 `aoci.txt`、`.aoci`、元数据或任何额外文件时，以用户限制为准，不得写入，并如实报告剩余不一致。

### 专项流程

初始化、完整索引生成、Header生成、Entries生成、数据库结构索引、Curation、人工评审和故障恢复，只按当前AOCI Guide或工具在对应阶段返回的指令、命令和安全停点执行。

不预加载、不猜测，也不自行重建这些专项流程。平台调用方式、请求格式、批次上限、审批规则、索引格式细节和恢复步骤由对应Guide、工具说明、模型Prompt和CLI帮助按需提供。
<!-- aoci:end -->
