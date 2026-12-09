# Half-Pi WebUI Face 代码设计方案

> 2026-12-08 · 技术架构与实现规格 · 面向前端、SDK 与 Mind 协议实现团队  
> 配套产品规格见 [`web-face-product.md`](web-face-product.md)；Role 后端设计见 [`role-architecture.md`](role-architecture.md)；现行 Face HTTPS/SSE 传输契约见 [`gateway-transport.md`](gateway-transport.md)。

## 1. 总体架构：纯静态 Web App 直连 Mind

WebUI Face 采用 **零后端 BFF、纯前端静态 SPA 直连 Mind HTTPS/SSE** 的极简可扩展架构，彻底消除额外 Go Web 网关模块，前端目录 `web/` 下 100% 为纯 TypeScript / React 代码：

1. **框架无关 Web SDK 层（`web/packages/face-web-sdk`）**：纯 TypeScript、零 UI 框架依赖，直接消费 Mind 官方 Face HTTPS API（`GET /api/v1/events` + `POST /api/v1/*`），封装 `fetch()` SSE 流式解码、串行命令队列（吸收 Mind 并发 `503` 争用）、协议严格校验、连接代际隔离、断线回执与流恢复、同源 `BroadcastChannel` 多标签页协调与 Web 4 Role 扩展注册表。
2. **React UI 表现层（`web/apps/web-ui`）**：基于 React + TypeScript + Vite 构建，编译产物为纯静态 `dist/`（HTML/JS/CSS），通过 `useSyncExternalStore` 消费 Web SDK，专注桌面/移动端响应式布局、Design Tokens、安全渲染与无障碍交互。
3. **Mind 最小化接入适配（`modules/half-pi-mind`）**：不引入任何 BFF 会话态或 Cookie 秘密存储，仅在现有 Face HTTP 服务（[`face_server.go`](../modules/half-pi-mind/cmd/half-pi-mind/face_server.go)）中增加两项零状态配置：
   - **显式 CORS 白名单（`server.cors_allowed_origins`）**：支持独立静态托管的 WebUI 跨域直连 Mind。
   - **可选静态托管目录（`server.web_dir`）**：支持将编译后的 `web/apps/web-ui/dist` 直接挂载到 Mind 同源 HTTPS 端口（免额外 Web 服务器、同源免 CORS）。

```mermaid
flowchart LR
    subgraph Browser["浏览器（桌面 / 手机 / 未来桌面或移动壳层）"]
        UI["web/apps/web-ui<br/>React + TS + Vite 纯静态 SPA<br/>布局 · 渲染 · 无障碍 · Role UI 槽位"]
        SDK["web/packages/face-web-sdk<br/>框架无关纯 TS SDK · 凭据仅驻内存<br/>fetch SSE · 串行 POST 队列 · 协议校验<br/>断线对账 · BroadcastChannel 多标签页"]
        CredentialStorage["WebUI credentialStorage.ts<br/>localStorage · half-pi.face.credentials.v1"]
        UI <--> SDK
        UI <-->|"勾选后保存 · 启动时读取<br/>退出或凭据失效时清除"| CredentialStorage
    end

    subgraph DeployA["形态 A：独立静态托管（Nginx / Caddy / Vite / CDN）"]
        StaticHost["纯静态 dist/"]
    end

    subgraph Mind["modules/half-pi-mind (现有单二进制)"]
        FaceHTTP["Face HTTPS Gateway<br/>/api/v1/events (SSE) · /api/v1/* (POST)<br/>显式 CORS 白名单 · 可选 web_dir 静态挂载"]
        GW["Hub + facegateway.Gateway"]
        FaceHTTP --> GW
    end

    StaticHost -. "加载纯静态资源" .-> Browser
    SDK <-->|"直连 HTTPS<br/>Basic Auth + Half-Pi-Session-ID"| FaceHTTP
```

### 1.1 架构取舍与安全边界说明

选择纯前端直连方案（无 BFF）意味着明确接受并落实以下安全契约：
- **SDK 凭据仅驻内存**。`@half-pi/face-web-sdk` 在运行时持有连接凭据。浏览器持久化由 `web/apps/web-ui/src/sdk/credentialStorage.ts` 负责。登录成功且勾选「在此浏览器记住凭据」时，WebUI 将 `serverUrl`、`label`、`token`、`applicationKey` 写入同源 `localStorage` 的 `half-pi.face.credentials.v1`，用于刷新或重开页面时自动重连。退出登录、`401 unauthorized` 或 `principal_changed` 等失效状态会立即清除该条目。禁止将秘密写入 `sessionStorage`、Cookie、IndexedDB、URL、控制台日志或诊断记录。
- **严格 XSS 防护与 CSP**：由于无 `HttpOnly` Cookie 隔离层，前端必须把防 XSS 当作最高优先级：Markdown 经 `DOMPurify` 白名单净化（仅放行 `http:`/`https:`/`mailto:`），工具参数/日志/Diff 全部以纯文本节点渲染，Mind 静态托管与推荐反代配置默认下发严格 `Content-Security-Policy`（禁止 inline script、禁止 `object-src`、`frame-ancestors 'none'`）。
- **严格 CORS 白名单**：Mind 仅在 `server.cors_allowed_origins` 显式配置精确 Origin 时返回 `Access-Control-Allow-Origin`（绝不使用通配符 `*`），并始终附带 `Vary: Origin`；同源由 Mind `web_dir` 托管时无需配置 CORS。
- **极佳扩展性**：任何第三方前端（Vue / Svelte / Electron / Tauri / React Native / CLI Node 工具）均可直接复用 `@half-pi/face-web-sdk`，天然支持登录时切换不同 Mind 实例地址。

---

## 2. 仓库目录规划

```text
web/                                    # 根目录纯前端 pnpm workspace（零 Go 代码）
├── package.json
├── pnpm-workspace.yaml
├── tsconfig.base.json
├── packages/
│   └── face-web-sdk/                   # 框架无关纯 TS SDK
│       ├── package.json
│       └── src/
│           ├── index.ts                # 公开 API 出口
│           ├── protocol/               # 对齐 gateway-core/protocol 的类型与严格运行时校验
│           ├── transport/              # DirectMindTransport (fetch SSE + 串行 POST 队列) & MockTransport
│           ├── engine/                 # ConnectionManager、CapabilityNegotiator、Reconciler、TabCoordinator
│           ├── stores/                 # 纯 Reducer 领域 Store（auth/conv/chat/draft/approval/hand/exec/work/report）
│           └── extensions/             # Web 4 Role 扩展注册表与插槽契约
└── apps/
    └── web-ui/                         # React + TypeScript + Vite 纯静态 SPA
        ├── package.json
        ├── vite.config.ts              # 输出至 apps/web-ui/dist/
        └── src/
            ├── main.tsx
            ├── tokens/                 # 对齐 wiki/src/styles/custom.css 的明暗 CSS 变量
            ├── sdk/                    # useSyncExternalStore 适配 hooks 与浏览器凭据存储
            ├── layouts/                # DesktopWorkbench / MobileShell / 断点与 visualViewport hook
            ├── components/             # 安全 Markdown、Diff/Log、焦点陷阱弹层、无障碍状态徽章
            ├── features/               # auth / conversations / chat / approvals / tools / activity / hands / work / reports
            └── extensions/             # Web 4 Role/Memory/GroupChat UI 扩展插槽位
```

---

## 3. Mind 侧最小化适配（`modules/half-pi-mind`）

在 [`modules/half-pi-mind/internal/config/config.go`](../modules/half-pi-mind/internal/config/config.go) 的 `ServerConfig` 仅新增两项可选配置（默认均为零值，不影响既有部署）：

```go
type ServerConfig struct {
    // ... 既有字段 ...
    CORSAllowedOrigins []string `toml:"cors_allowed_origins" json:"cors_allowed_origins"`
    WebDir             string   `toml:"web_dir" json:"web_dir"`
}
```

### 3.1 显式 CORS 适配（`face_server.go`）

- 对 `/api/v1/*` 请求检查 `Origin` 头：
  - 若 `Origin` 精确命中 `CORSAllowedOrigins` 规范化集合（`scheme://host[:port]`，无路径无尾部斜杠）：
    - 响应设置 `Access-Control-Allow-Origin: <origin>`、`Vary: Origin`。
    - 暴露头 `Access-Control-Expose-Headers: Half-Pi-Session-ID`（使浏览器 `fetch` 能读取响应头中的会话 ID，作为 `registered` SSE 载荷的双重校验基准）。
    - 对 `OPTIONS` 预检请求直接返回 `204 No Content`，附带 `Access-Control-Allow-Methods: GET, POST, OPTIONS`、`Access-Control-Allow-Headers: Authorization, Content-Type, Half-Pi-Session-ID, Accept`、`Access-Control-Max-Age: 600`。
  - 未命中白名单的跨源 `OPTIONS` 或普通请求不返回 `Access-Control-Allow-Origin`（由浏览器同源策略拦截）。
  - 严格禁止通配符 `*`。
- 保持 `/api/v1/*` 响应头携带 `Cache-Control: no-store`（事件流保持 `no-cache, no-store, no-transform`）与 `X-Content-Type-Options: nosniff`。

### 3.2 可选同源静态托管（`web_static.go`）

- 当 `cfg.WebDir != ""` 时，Mind HTTP 路由在保留 `/api/v1/*` 为 Face Gateway 的同时，将其他 `GET`/`HEAD` 请求交给轻量静态文件处理器：
  - 校验路径防目录穿越；存在对应文件则直接返回（`/assets/*` 带 `Cache-Control: public, max-age=31536000, immutable`）；不存在的非 API 路由回退至 `index.html`（`Cache-Control: no-cache`）以支持 SPA 路由（如 `/conversations/<id>`）。
  - HTML 响应附带严格 `Content-Security-Policy`（`default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' https: http://127.0.0.1:* http://localhost:*; font-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'self'`）、`X-Content-Type-Options: nosniff`、`Referrer-Policy: no-referrer`。

---

## 4. 框架无关 Web SDK 设计（`web/packages/face-web-sdk`）

Web SDK 是纯 TypeScript 业务与协议核心，**零 React/DOM/路由依赖**，直接对接 Mind 官方 HTTPS/SSE 协议。

### 4.1 公开接口与响应式订阅契约

```ts
export interface ConnectCredentials {
  serverUrl: string;      // Mind 根地址，如 "https://mind.local:15707" 或同源 "" (自动取当前 origin)
  label: string;
  token: string;          // 32 位十六进制，仅驻留内存
  applicationKey: string; // 32 位十六进制，仅驻留内存
}

export interface FaceWebSDK {
  connect(credentials: ConnectCredentials): Promise<SessionInfo>;
  disconnect(): Promise<void>;
  claimActiveTab(): Promise<void>;
  dispose(): void;

  conversations: ConversationActions;
  chat: Pick<ChatActions, "send" | "cancel" | "updateDraft" | "saveScrollAnchor">;
  approvals: ApprovalActions;
  hands: HandActions;
  executions: ExecutionActions;
  work: WorkActions;
  reports: ReportActions;
  models: ModelsActions;

  getState(): FaceSDKState;
  subscribe(listener: () => void): () => void;
  registerExtension(extension: FaceSDKExtension): () => void;
}
```

### 4.2 直连传输层（`src/transport/direct.ts`）

直接实现 [`gateway-transport.md`](gateway-transport.md#face) 规定的官方 Face HTTP 协议：

1. **SSE 事件流（`fetch` 流式解码）**：
   - 使用 `fetch(serverUrl + "/api/v1/events", { method: "GET", headers: { Authorization: "Basic " + base64(label + ":" + token + "." + applicationKey), Accept: "text/event-stream" }, cache: "no-store", signal })`。
   - 从响应头 `Half-Pi-Session-ID` 与首条 `event: registered` 事件双向校验 `session_id`、`client_id == label`、`server_id != ""`。
   - 增量解析 UTF-8 SSE 帧（处理多行 `data:`、`: keepalive` 注释与跨 chunk 边界），将每条 `face.*` 事件送入严格校验器。
   - HTTP 状态码精确映射：`401` → `unauthorized`（立即断连并清空内存凭据）、`409` → `client_occupied`（另一客户端占用）、`503`/网络错误 → 触发指数退避自动重连。
2. **单连接严格串行 POST 发送队列**：
   - 核查 [`face_server.go`](../modules/half-pi-mind/cmd/half-pi-mind/face_server.go) 可知，Mind 侧同一 Face 流对 `POST /api/v1/*` 使用 `readingBody` 原子互斥，并发 POST 会返回 `503 Face command reader busy`。
   - SDK 内置按连接绑定的串行发送队列（严格逐条提交 `POST /api/v1/<commandPath>`，携带 `Authorization`、`Content-Type: application/json`、`Half-Pi-Session-ID`、`cache: "no-store"`），并在偶发 `503` 时做有界短退避重试（最多 3 次），彻底避免并发查询互相碰撞。
   - 连接代际切换或断开时立即取消旧队列中的待发请求，不串发到新连接。

### 4.3 同源多标签页协调（`src/engine/tabs.ts`）

在无 BFF 的前提下，SDK 使用浏览器标准 `BroadcastChannel("half-pi-face-tabs:" + scopeKey)`（按 `serverUrl + label` 隔离，不传输任何秘密）协调同一浏览器的多个标签页：
- 每个标签页持有内存随机 `tabId` 与单调 `leaseEpoch`。
- 当新标签页尝试连接同一 `(serverUrl, label)` 或收到外部 `409 client_occupied` 时，通过 `BroadcastChannel` 探测是否由本浏览器另一标签页持有活跃连接：
  - 若是本浏览器另一标签页持有：进入 `standby` 态，展示「另一个标签页正在使用当前会话，点击『在此接管』」。
  - 点击「在此接管」后广播 `claim`（附更高 `leaseEpoch`），原活跃标签页收到后立即 `AbortController.abort()` 释放 Mind SSE 连接并切入 `superseded` 态，新标签页等待释放确认后立即建连并执行完整快照对账！
  - 若无本浏览器标签页应答且 Mind 仍返回 `409`：明确提示「该凭据正在另一设备或外部客户端（如 TUI）使用」。

### 4.4 协议校验、能力协商与断线对账

1. **渲染前严格运行时校验（`protocol/validators.ts`）**：所有 `face.*` 载荷与按 `pendingRequests.get(request_id).operation` 匹配的 `face.result.data` 在入库前严格校验；畸形载荷只计入脱敏诊断统计（类型、错误码、字节数），绝不进入 UI。
2. **精确的能力协商（对齐 [`commands.go`](../modules/half-pi-mind/internal/facegateway/commands.go#L121-L184)）**：
   - Mind 默认常开：`chat_stream.v1`、`chat_stream_resume.v1`、`run_progress.v1`、`message_pagination.v1`。
   - SDK 按需协商：`models.v1`、`chat_thinking.v1`、`history_pagination.v1`、`chat_receipts.v1`、`chat_correlation.v1`、`context_compaction.v1`、`tool_visibility.v1`、`hand_selection.v1`、`path_completion.v1`、`skill_refs.v1`、`tool_result_blocks.v1`、`task_results.v1`、`reports.v1`、`tool_output.v1`、`delegations.v1`、`delegation_approvals.v1`、`delegation_approval_state.v1`、`work.v1`、`work_control.v1`、`work_cancel.v1` 及已注册的 Web 4 扩展特性。
3. **代际隔离与对账流水线（`engine/reconciler.ts`）**：
   - 每次重建连接递增 `connectionGeneration`，丢弃旧代际的延迟增量与响应。
   - 重连后依次执行：协商能力与 `principal_id` 漂移检测（变化则立刻清零退出；scope 收窄或降级为 `observer` 立即裁剪透明详情）→ `face.subscribe`（缓冲增量）→ 拉取会话/Hand/快照并按水位合并 → 对 `202` 后未确认或流式中断的 Chat 通过 `chat_receipts.v1` / `chat_correlation.v1` / `face.chat.stream.get` / `face.conversation.messages` 对账 → 按游标补齐 `face.report.list` 并刷新审批与 Work。
4. **Web 4 扩展注册表（`extensions/registry.ts`）**：`FaceSDKExtension` 支持无侵入接入 `roles.v1`、`role_functions.v1`、`memory.v1`、`group_chat.v1`。

---

## 5. React WebUI 应用架构（`web/apps/web-ui`）

- **登录页（`AuthView`）**
  - 优先以已保存凭据或 `half-pi.face.last-login.v1` 的非秘密地址和标签预填表单。没有地址提示时默认使用当前 HTTP(S) 源。独立静态部署时可改填 `https://<mind-host>:15707`。
  - 「在此浏览器记住凭据」默认勾选。手动登录成功后，选中时保存凭据及地址和标签提示，取消勾选时清除两个存储条目。失败时清空两项秘密输入，且本次提交的凭据不会被保存。
  - 启动时使用已保存凭据自动连接，表单在连接期间锁定，秘密输入框保持空白。用户可取消连接并清除凭据。离线或连接占用等临时失败保留凭据，界面提供重试和清除操作。
  - `SDKProvider` 在显式断开连接前清除已保存凭据，并订阅 SDK 状态，在未认证且凭据失效时同步清除。`AuthView` 在启动时已有失效通知或连接因 `unauthorized`、`principal_changed`、`principal_drift`、`invalid_credentials` 失败时跳过自动重试。地址与标签提示保留供下次登录使用。
- **响应式布局与视口管理**：
  - `wide`（`>= 1200 px`）：左栏 `248 px` + 主对话区最大 `760 px`（左右 `24 px`）+ 按需右栏 `352 px`。
  - `medium`（`768–1199 px`）：可折叠左栏 + 主对话区 + 右侧 Overlay 抽屉。
  - `mobile`（`< 768 px`）：单列（左右 `16 px`）+ 底部三导航（软键盘展开通过 `visualViewport` 自动隐藏）+ Bottom Sheet（短详情）/ Full-Screen Detail（长详情返回恢复滚动锚点）+ `>= 44×44 px` 触控热区 + `>= 16 px` 正文与输入框。
- **Design Tokens、安全渲染与无障碍**：
  - 明暗双主题对齐 [`wiki/src/styles/custom.css`](../wiki/src/styles/custom.css)，WCAG 2.2 AA 对比度。
  - Markdown 经 `marked` + `DOMPurify` 严格净化；Diff/Log/参数纯文本渲染；审批卡焦点默认落标题或「拒绝本次」；中文 IME 组词防误发；`aria-live="polite"` 仅播报关键状态迁移。
- **Web 4 UI 扩展插槽（`src/extensions/slots.tsx`）**：预留 `conversation-header-role`、`composer-above`、`activity-tabs`、`approval-card-role-context`、`new-conversation-role` 五处锚点。

---

## 6. 构建、部署与测试验收方案

### 6.1 构建与部署

- **构建纯静态产物**：`make web-build` 执行 `pnpm --dir web build`，产出纯静态文件至 `web/apps/web-ui/dist/`。
- **独立部署**：将 `web/apps/web-ui/dist/` 托管至任意静态 Web 服务器（Nginx / Caddy / Cloudflare Pages / Vite preview），并在 Mind 配置 `server.cors_allowed_origins = ["https://web.example.com"]`。
- **Mind 同源托管**：在 `~/.half-pi/config.toml` 配置 `[server] web_dir = "/path/to/web/apps/web-ui/dist"`，直接通过 Mind 的 `https://<mind-host>:15707/` 访问，免额外进程且同源免 CORS。
- **开发期**：`pnpm --dir web dev` 启动 Vite 热更新，在 Mind 配置 `cors_allowed_origins = ["http://127.0.0.1:5173"]` 或使用 Vite 代理直连 Mind。

### 6.2 分层测试矩阵

| 测试层级 | 工具链 | 核心覆盖点 |
| --- | --- | --- |
| **Mind HTTP CORS & 静态托管测试** | `go test -race -count=1 ./cmd/half-pi-mind/... ./internal/config/...` | 精确 Origin 白名单命中/拒止、禁止 `*`、OPTIONS 预检、`Half-Pi-Session-ID` 暴露头、`web_dir` SPA fallback、路径穿越防御、严格 CSP 头、`/api/v1/*` 不受静态路由干扰 |
| **Web SDK 纯逻辑单测** | Vitest（Mock `fetch` / `BroadcastChannel`） | `fetch` SSE 分块解码与多行 data、Basic Auth + `Half-Pi-Session-ID` 校验、单连接串行 POST 队列与 `503` 退避重试、连接代际隔离、断网回执/流恢复、scope 收窄清详情、`BroadcastChannel` 多标签页接管、Work 版本冲突与报告去重、Web 4 Extension |
| **React 组件与无障碍测试** | Vitest + Testing Library + jsdom | 凭据缓存校验与存储异常、勾选后保存和启动重连、取消勾选后清除两项存储、连接取消、失效和退出清理、临时失败后重试、秘密输入框在自动重连时保持空白、Markdown XSS 净化、IME 组词防误发、审批卡焦点防误触、Diff/Log 安全渲染、Hand `busy` 回滚、Work 全状态流转 |
| **真实进程浏览器 E2E** | 真实 `half-pi-mind`（启用 `web_dir` 或 `cors_allowed_origins`）+ `half-pi-hand` + 浏览器实机验证 | 桌面 `1440px` / 手机 `390px`、明暗双主题、登录→流式 Chat→单次审批→工具展开/Diff→Hand 切换、重新打开页面自动重连、退出登录与凭据失效时清除缓存、零横向溢出、零控制台报错、`sessionStorage` / Cookie / IndexedDB / URL / 控制台日志 / 诊断记录中无凭据秘密 |
