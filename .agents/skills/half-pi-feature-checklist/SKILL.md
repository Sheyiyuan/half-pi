---
name: half-pi-feature-checklist
description: 在 Half-Pi 中新增或修改工具原语、安全策略、Lifecycle 事件或 Face/Hand 协议能力时的架构边界与验收检查清单。
---

# Half-Pi 工具、安全与协议改动检查清单

在修改 `half-pi-core`、`gateway-core`、`half-pi-mind`、`half-pi-hand` 或 `half-pi-face` 的工具、安全策略或协议契约时，逐项核对以下红线：

## 1. 工具注册与 `ToolRuntime` 唯一入口
- **放置位置**：通用工具放 `modules/half-pi-core/tools/tool_<name>.go`（通过 `init()` + `executor.Register()` 自注册）；Mind 特有工具放 `modules/half-pi-mind/internal/executor/local/tool_<name>.go`。
- **保持 10 原语精简**：外部集成优先走 Skill + CLI；不要随意向默认顶层静态工具表追加新工具，避免破坏 Prompt Cache 前缀稳定性。
- **零旁路原则**：所有生产工具执行必须进入 `executor.ToolRuntime`；参数变换、schema 校验、freeze/digest、Authorizer、审批和审计不得拆成可绕过的两步，不存在 `Runner` 或 `SkipChecks` 旁路。
- **元数据注解**：显式声明 `ToolAnnotations`（`Group`、`WorkspaceBound`、`ReadOnly`、`Destructive`、`Idempotent`）；需要人工确认的工具设 `DefaultConfirm = true`。
- **Reviewer 投影**：每个新增工具参数必须声明 Reviewer 投影策略；无法安全交给 AI Reviewer 的字段必须使用 `ReviewRequireUser`。

## 2. 安全策略、沙箱与密钥边界
- **策略集中**：安全策略写在 `modules/half-pi-core/security/`，不散落在各工具实现中；新增敏感命令/操作需同步更新黑/灰名单与纯 Go Shell Token 解析规则。
- **不可覆盖拒绝**：`strict` / hard deny、Hand 本地拒绝、`sandbox_escalate` 与 `require_confirm` 密钥披露均不可被 Reviewer 或自动放行覆盖。
- **凭据与主体的稳定绑定**：权限、任务、审批与受限密钥一律绑定稳定主体 ID（`hand_credentials.id` / `face_tokens.id`）或连接实例，不以可重用 `label` 作为授权主键。
- **零明文泄漏**：明文密钥与工具原始敏感参数不得写入 `messages`、`remote_runs`、审计表或普通 Face 事件流。

## 3. Lifecycle 与事件发布
- Chat/model/tool/security 事实通过 `lifecycle` Registry 发布；`c.publish()` 仅保留兼容调试展示。
- REPL / Face 层使用 `bus.PublishSync()` 保证输出顺序；新增事件常量定义在 `event.go`。
- `EventBus` 不承担 Guard 或必需审计；普通 lifecycle Observer 保持异步、有界、fail open。

## 4. Face / Hand 协议扩展
- **模块依赖**：`half-pi-core` 保持零额外外部依赖（唯一已审查例外：`github.com/hexops/gotextdiff`）；跨模块 import 仅限公开路径，不越界导入 `internal/`。
- **能力协商**：新增 Face 能力必须在 `modules/gateway-core/protocol/face.go` 定义 `FaceFeature` 与细粒度 `FaceScope`，并在 `face.capabilities.get` 显式协商；未协商的旧 Face 不受影响。
- **OpenAPI 与前端对齐**：新增 Face HTTP/SSE 端点需同步更新 `modules/gateway-core/facehttp/` 与（如适用）`web/packages/face-web-sdk` + `web/apps/web-ui`。
- **跨平台**：用 build tag + 文件名区分平台（`_unix.go` `//go:build !windows` / `_windows.go` `//go:build windows`），不在热路径写运行时 `if runtime.GOOS`。

## 5. 最小验收门槛
- 受影响 Go 模块全部通过 `go vet ./...` 与 `go test -race -count=1 ./...`（全量用 `make test`）。
- 若涉及协议或 WebUI，追加 `pnpm --dir web typecheck && pnpm --dir web test && pnpm --dir web build`。
