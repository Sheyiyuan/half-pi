# Half-Pi 文件传输架构设计（Hand ↔ Mind ↔ Face Artifact 中转）

> 2026-12-11 · **Phase 1–3 已全部落地并完成验收**（含 Hand ↔ Mind ↔ Face 双向传输、跨 Hand 中转、多模态看图、UTF-8 文本格式审查、WebUI 侧栏/抽屉多格式预览、右侧活动栏集中文件面板、上传/下载进度条及 TUI `/artifact list|save`）  
> 关联现有契约：[`gateway-transport.md`](gateway-transport.md)、[`web-face-architecture.md`](web-face-architecture.md)、[`tool-suite-redesign.md`](tool-suite-redesign.md)

---

## 1. 背景、目标与非目标

### 1.1 现状缺口
当前 Half-Pi 仅支持面向文本与控制面的消息传输，尚无法原生在 Hand 与 Face 之间传递文件（如脚本生成的图表 PNG、CSV/Excel 数据表、PDF 报告、编译产物、日志归档等）：

| 链路 | 当前实现 | 文件传输限制 |
|---|---|---|
| **Hand ↔ Mind** | [`hand.proto`](../modules/gateway-core/handgrpc/internal/wire/hand.proto) 双向控制流 `Connect` | 仅含工具 RPC 与日志消息，无文件分块流；`ResultBlock` 仅允许 `diff` / `file_list` / `file_observation`（严格 UTF-8，单块上限 `1 MiB`） |
| **Mind ↔ Face** | [`contract.go`](../modules/gateway-core/facehttp/contract.go) `POST /api/v1/*` + SSE `/api/v1/events` | 仅支持 JSON 命令与 SSE 文本事件（上限 `7 MiB`），无二进制流端点 |
| **Core / 工具 / WebUI** | [`types.go`](../modules/half-pi-core/executor/types.go)、`web/` | 无 `publish_file` / `send_file` 工具，无 `artifact` 语义块与附件预览/下载组件 |

### 1.2 设计目标
1. **Phase 1（核心目标）**：支持 Agent 或后台任务在远程 **Hand** 上生成/选中工作区文件后，可靠发送给 **Face**（WebUI 图片预览 / 一键下载、TUI 本地保存）。
2. **Phase 2（对称扩展）**：预留同一套 Artifact 模型，支持 **Face 上传文件 → Mind → Hand**（例如在 WebUI 拖入数据表、截图或配置包供远程 Hand 执行分析）。
3. **零 Token 浪费**：文件字节**绝不**进入 LLM 上下文、SQLite `messages` 正文或 SSE JSON 事件流；模型与事件流只携带轻量 `ArtifactRef` 元数据（ID、文件名、MIME、大小、SHA-256）。
4. **保持现有拓扑与安全边界**：Hand 仍只主动连接 Mind（无需暴露任何监听端口）；Mind 统一承担身份鉴权、会话归属校验、审计与配额治理；Hand 始终保留本地工作区路径与大小红线。

### 1.3 非目标
- **不做 Hand ↔ Face P2P 直连**：避免 NAT/防火墙穿透、额外证书分发与绕过 Mind 审计的问题。
- **不做通用网盘或永久对象存储**：Artifact 是绑定会话生命周期的有界交付物，默认带 TTL 与全局磁盘配额回收。
- **不在 URL Query 中传递凭据**：严格遵循纯静态 Web Face 安全规范，禁止 `GET /api/v1/artifacts/xxx?token=...`。

---

## 2. 总体架构：控制面与数据面分离

核心思想是 **Mind Artifact 中转 + 控制面/数据面解耦**：
- **控制面**：走既有 `handgrpc.Connect`、`ToolRuntime`、`ResultBlock` 与 `facehttp` JSON/SSE，仅传递轻量的 `ArtifactRef` 元数据与一次性 `TransferTicket`。
- **数据面**：
  - Hand ↔ Mind 使用独立 gRPC 流式 RPC（`UploadArtifact` / `DownloadArtifact`），**不阻塞** `Connect` 控制流上的心跳、取消与并发工具 RPC。
  - Mind ↔ Face 使用鉴权后的独立二进制 HTTP 端点（`GET /api/v1/artifacts/{id}`，Phase 2 增加 `POST /api/v1/artifacts`），支持流式读写与 `Range`。

```mermaid
flowchart LR
    subgraph Hand["half-pi-hand（远程执行节点）"]
        Tool["publish_file 工具<br/>ToolRuntime · 工作区边界校验"]
        Uploader["gRPC UploadArtifact<br/>256 KiB 分块流 + SHA-256"]
        Tool --> Uploader
    end

    subgraph Mind["half-pi-mind（中心控制与中转）"]
        Runtime["agentcore / remoteexec<br/>签发一次性 TransferTicket"]
        Store["ArtifactStore<br/>SQLite 元数据 + ~/.half-pi/data/artifacts/"]
        FaceAPI["Face HTTPS<br/>JSON/SSE (ArtifactRef)<br/>GET /api/v1/artifacts/{id} (二进制流)"]
        Runtime --> Store
        Store --> FaceAPI
    end

    subgraph Face["half-pi-face / WebUI Face"]
        SDK["face-web-sdk<br/>fetch(Basic Auth) → Blob"]
        UI["WebUI 附件卡片<br/>安全图片预览 / 一键下载"]
        SDK --> UI
    end

    Runtime -->|"1. Connect RPC: Run(publish_file + ticket)"| Tool
    Uploader -->|"2. gRPC 流式上传 (TLS + Hand 认证)"| Store
    Tool -->|"3. RunResult: ResultBlock(artifact ref)"| Runtime
    FaceAPI -->|"4. SSE: tool/message 携带 ArtifactRef"| SDK
    SDK -->|"5. GET /api/v1/artifacts/{id}"| FaceAPI
```

### 2.1 Hand → Face 完整时序（Phase 1）

```mermaid
sequenceDiagram
    participant LLM as LLM / agentcore
    participant Mind as Mind (ArtifactService + Authority)
    participant Hand as Hand (ToolRuntime + publish_file)
    participant Face as WebUI / Face SDK

    LLM->>Mind: 调用 publish_file(path, hand_id, title?)
    Mind->>Mind: 安全策略 & AI Reviewer / 审批校验
    Mind->>Mind: 预登记 Artifact(status=uploading) + 签发短期 UploadTicket
    Mind->>Hand: gRPC Run(publish_file, args + ticket)
    Hand->>Hand: 复核工作区目录边界、常规文件、大小上限、计算流式 SHA-256
    Hand->>Mind: gRPC UploadArtifact(stream 256KiB chunks + ticket)
    Mind->>Mind: 校验 Hand 身份/ticket/大小/SHA-256 → 原子落盘 → status=ready
    Mind-->>Hand: UploadArtifactResult(artifact_id, sha256, size)
    Hand-->>Mind: RunResult(output摘要 + ResultBlock{kind:"artifact", ref})
    Mind->>Face: SSE 推送 tool 结果（含 ArtifactRef，无文件字节）
    Mind-->>LLM: 工具返回极简文本（artifact_id, filename, size, mime）
    Face->>Mind: GET /api/v1/artifacts/{id} (Basic Auth)
    Mind->>Mind: 校验主体、scope、conversation 归属与未过期
    Mind-->>Face: 200 OK (application/octet-stream 或安全媒体流 + nosniff)
    Face->>Face: 安全图片转 ObjectURL 预览 / 非图片触发浏览器保存
```

---

## 3. 数据模型与存储设计（Mind 侧）

### 3.1 SQLite 表：`artifacts`
在 `modules/half-pi-mind/internal/store/` 新增迁移表 `artifacts`（与现有 `sessions` / `remote_runs` 保持外键或逻辑关联）：

```sql
CREATE TABLE IF NOT EXISTS artifacts (
    id                  TEXT PRIMARY KEY,          -- "art_" + 随机不可预测 128-bit hex/ulid
    direction           TEXT NOT NULL,             -- "hand_to_face" | "face_to_hand"
    status              TEXT NOT NULL,             -- "uploading" | "ready" | "deleted" | "expired" | "failed"
    conversation_id     TEXT NOT NULL,
    request_id          TEXT NOT NULL DEFAULT '',  -- 关联 Face chat request_id
    run_id              TEXT NOT NULL DEFAULT '',  -- 关联 Hand remote_run id
    hand_id             TEXT NOT NULL DEFAULT '',  -- 来源或目标 Hand ID
    principal_id        TEXT NOT NULL,             -- 创建/所属 Face 主体 ID（用于归属校验）
    filename            TEXT NOT NULL,             -- 经净化后的展示文件名（无路径分隔符/控制字符）
    title               TEXT NOT NULL DEFAULT '',  -- 可选人类可读标题
    media_type          TEXT NOT NULL,             -- 规范化 MIME（由 Mind 按内容嗅探 + 白名单校正）
    size_bytes          INTEGER NOT NULL DEFAULT 0,
    sha256              TEXT NOT NULL DEFAULT '',  -- 小写 hex，status=ready 时必填
    source_path_digest  TEXT NOT NULL DEFAULT '',  -- 来源相对路径的脱敏/摘要记录（遵循不落敏感原文原则）
    storage_relpath     TEXT NOT NULL DEFAULT '',  -- 相对 ~/.half-pi/data/artifacts/ 的固定安全路径
    created_at          TEXT NOT NULL,
    ready_at            TEXT NOT NULL DEFAULT '',
    expires_at          TEXT NOT NULL,             -- 默认 created_at + 7d
    deleted_at          TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_artifacts_conv_created
    ON artifacts (conversation_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_artifacts_status_expires
    ON artifacts (status, expires_at);
```

### 3.2 磁盘存储与生命周期治理
- **存储目录**：`~/.half-pi/data/artifacts/`（权限 `0700`），按前两字节分桶存放，例如 `<ab>/<artifact_id>.blob`（文件权限 `0600`），文件名**绝不使用用户提供的原始 `filename`**，彻底杜绝路径穿越。
- **原子写入**：上传流先写入 `~/.half-pi/data/artifacts/.tmp/<artifact_id>.part`，校验字节数上限与 SHA-256 一致后 `fsync` + `os.Rename` 至正式路径，再在同一 SQLite 事务内将状态更新为 `ready`。
- **清理与回收**：
  - **启动清扫**：Mind 启动时清理 `.tmp/` 下残留半成品，并将过期未完成的 `uploading` 记录标记 `failed`。
  - **定时 GC**：后台协程（可配置开关，类似 `TaskReconciler`）定期清理已过期（`expires_at < now`）或已删除（`deleted`）记录对应的 `.blob` 文件。
  - **磁盘配额保护**：当总占用超过 `artifacts.max_total_bytes` 时，优先拒绝新上传或按 LRU/最早过期策略回收已超期的产物，防止远程 Hand 撑爆 Mind 磁盘。

---

## 4. 协议与传输契约设计

### 4.1 Hand ↔ Mind：`handgrpc` 扩展
修改 [`hand.proto`](../modules/gateway-core/handgrpc/internal/wire/hand.proto)，在 `service HandGateway` 新增独立流式 RPC（保留 `Connect` 控制流零阻塞）：

```protobuf
service HandGateway {
  rpc Connect(stream HandMessage) returns (stream MindMessage);

  // Phase 1: Hand 将工作区文件流式上传到 Mind ArtifactStore。
  rpc UploadArtifact(stream ArtifactUploadChunk) returns (ArtifactUploadResult);

  // Phase 2: Hand 从 Mind 拉取 Face 上传的 Artifact 到工作区。
  rpc DownloadArtifact(ArtifactDownloadRequest) returns (stream ArtifactDownloadChunk);
}

message ArtifactUploadChunk {
  oneof part {
    ArtifactUploadHeader header = 1; // 首帧：携带 ticket、filename、declared_size
    bytes data = 2;                  // 后续帧：每块 <= 256 KiB
    ArtifactUploadCommit commit = 3; // 尾帧：携带客户端计算的 sha256 与 total_bytes
  }
}

message ArtifactUploadHeader {
  string hand_label = 1;
  string token = 2;
  string application_key = 3;
  string ticket = 4;        // Mind 签发的一次性短期上传凭据
  string filename = 5;
  int64 declared_size = 6;
}

message ArtifactUploadCommit {
  int64 total_bytes = 1;
  string sha256 = 2;
}

message ArtifactUploadResult {
  string artifact_id = 1;
  int64 size_bytes = 2;
  string sha256 = 3;
  string media_type = 4;
}
```

**关键安全约束**：
- **一次性 `TransferTicket`**：由 Mind 在派发 `publish_file` 前生成（内存签发、5 分钟过期、绑定 `artifact_id` + `hand_id` + `run_id` + `max_bytes`），消费一次后立即作废。
- **双端鉴权**：`UploadArtifact` 必须核验 Hand 凭据且 `hand_id` 与 `ticket` 绑定的在线连接身份一致。
- **分块上限**：单帧 `data <= 256 KiB`，总大小不得超过 `ticket.max_bytes`；超限立刻中止流并删除临时文件。
- **MIME 权威校正**：Mind 在流式接收首 512 字节时调用标准库 `http.DetectContentType`，结合扩展名白名单确定 `media_type`，不盲信客户端声明。

### 4.2 Mind ↔ Face：`protocol` 与 `facehttp` 扩展

#### 能力协商与权限 Scope
- **Feature 标志**：在 [`face.go`](../modules/gateway-core/protocol/face.go) 新增 `FaceFeatureArtifacts FaceFeature = "artifacts.v1"`，在 `FaceHelloResult.Features` 宣告，并附带服务端上限（如 `max_artifact_bytes`）。
- **Scope 取舍（建议）**：
  - **推荐方案（复用最小认知成本）**：
    - 读取/下载会话内 Artifact 复用 `face:sessions:read` + 会话归属校验（与现有读消息、读工具输出一致，不增加旧 token 迁移负担）；
    - Phase 2 上传 Artifact 复用 `face:chat` + `face:sessions:write`。
  - **可选细粒度方案**：若需要禁止某些只读观察者下载大文件，可引入 `face:artifacts:read` / `face:artifacts:write`（并在 `operator`/`observer` profile 中配置默认授予）。

#### 控制面命令与事件（走既有 JSON/SSE）
1. **统一元数据结构体 `ArtifactRef`**（嵌入 `ResultBlock`、命令返回值与 SSE 事件）：
   ```go
   type ArtifactRef struct {
       ArtifactID     string `json:"artifact_id"`
       ConversationID string `json:"conversation_id"`
       Direction      string `json:"direction"`               // "hand_to_face" | "face_to_hand"
       Filename       string `json:"filename"`
       Title          string `json:"title,omitempty"`
       MediaType      string `json:"media_type"`
       SizeBytes      int64  `json:"size_bytes"`
       SHA256         string `json:"sha256"`
       HandID         string `json:"hand_id,omitempty"`
       RunID          string `json:"run_id,omitempty"`
       Previewable    bool   `json:"previewable"`             // 仅安全位图格式为 true
       CreatedAt      string `json:"created_at"`
       ExpiresAt      string `json:"expires_at"`
   }
   ```
2. **新增 Face 命令**：
   - `face.artifact.list`：按 `conversation_id` 分页列出本会话可用 Artifact（方便用户在侧边栏「文件/产物」标签统一回看和批量下载）。
   - `face.artifact.get`：查询单个 `ArtifactRef` 元数据及当前可用状态（`ready` / `expired` / `deleted`）。
   - `face.artifact.delete`：手动提前删除某个 Artifact（需要归属校验）。
3. **新增 SSE 事件**：
   - `artifact.ready`：当 Hand 上传完成并落盘提交后广播给订阅该会话的 Face，驱动时间线与「文件」面板即时刷新。

#### 数据面二进制 HTTP 端点
在 [`face_server.go`](../modules/half-pi-mind/cmd/half-pi-mind/face_server.go) 的 `mux` 上新增：
- **`GET /api/v1/artifacts/{artifact_id}`**（Phase 1）
  - **认证**：与 `GET /api/v1/events` 完全一致，强制使用 HTTP `Authorization: Basic`（`facehttp.ReadCredentials`），**拒绝任何 URL query 传参**；同时配置 CORS `Access-Control-Expose-Headers: Content-Disposition, Content-Length, ETag, X-Artifact-SHA256`。
  - **鉴权**：实时查库校验主体的有效性与未撤权状态、scope、以及目标 `artifact.conversation_id` 归属权；若已过期/删除返回 `410 Gone` 或 `404 Not Found`。
  - **响应头安全加固**：
    ```http
    Content-Type: application/octet-stream   (或白名单位图 image/png, image/jpeg, image/webp, image/gif)
    Content-Disposition: attachment; filename="<ascii-safe>"; filename*=UTF-8''<rfc5987>
    X-Content-Type-Options: nosniff
    Content-Security-Policy: default-src 'none'; sandbox
    Cache-Control: private, no-store
    ETag: "<sha256>"
    ```
  - **传输**：通过 `http.ServeContent` 流式输出，天然支持 `Range` 断点续传与低内存占用。
- **`POST /api/v1/artifacts`**（Phase 2 预留）
  - 支持 `multipart/form-data` 或 `application/octet-stream` + `X-Conversation-ID` / `X-Filename`，校验大小上限与会话归属，返回 `ArtifactRef` JSON，随后用户可在 `face.chat` 中携带 `artifact_ids: [...]` 引用给模型或下发至指定 Hand。

---

## 5. 工具与核心层集成（`half-pi-core` + `half-pi-hand` + `half-pi-mind`）

### 5.1 新增工具：`publish_file`（或 `send_file`）
- **定位**：归类为 `WorkspaceBound: true` 的通用工具（定义在 `modules/half-pi-core/tools/tool_publish_file.go`，通过 `init()` 自注册，不引入任何新外部依赖）。
- **入参 Schema**：
  | 参数 | 类型 | 必填 | Reviewer 投影策略 | 说明 |
  |---|---|---|---|---|
  | `path` | `string` | 是 | `ReviewKeep` | 工作区内相对路径（或工作区内绝对路径），供 AI Reviewer 与用户审查 |
  | `title` | `string` | 否 | `ReviewKeep` | 给用户展示的简短说明（如「蒙特卡洛 100 万次模拟结果 CSV」） |
  | `display_name` | `string` | 否 | `ReviewKeep` | 可选覆盖下载文件名（经严格净化） |
  | `hand_id` | `string` | 否 | `ReviewKeep` | 由 Mind 自动注入（同 `read_file` / `edit_file`），省略时走当前会话默认 Hand |
- **Hand 侧执行校验（不可绕过的本地守门）**：
  1. 通过现有工作区路径解析器校验 `path`，解析符号链接后必须严格位于 Hand 允许的 `work_dir` 内；
  2. `Lstat` + `Stat` 校验必须是普通文件（拒绝目录、FIFO、socket、设备文件）；
  3. 校验文件大小 `<= HandLocalMaxArtifactBytes` 且 `<= ticket.max_bytes`；
  4. 按 256 KiB 分块流式上传到 Mind `UploadArtifact`，同时实时计算 SHA-256；
  5. 若工具被取消（`ctx.Done()`），立即中止 gRPC 流，Mind 自动回滚清理 `.tmp` 文件。
- **Mind 本地直跑兼容**：当工具直接在 Mind 本地（无远程 Hand）执行时，复用同一套 `ArtifactService` 将本地工作区文件流式复制到 ArtifactStore，保持本地与远程体验 100% 一致。

### 5.2 安全策略与审批集成
从安全视角看，`publish_file` 属于**受控数据外发（从远程工作区传回用户 Face）**：
- **工具标注**：设置 `DefaultConfirm: true`：
  - **`strict`**：拒绝自动外发；
  - **`normal`**：弹窗询问用户（显示 `target_node`、`path`、`display_name`），支持「本会话允许」；
  - **`review`**：由 **AI Reviewer** 评审 `path` 与 `title`——对常规工作区产物（如 `report.pdf`、`chart.png`、`output.csv`）直接放行；对敏感文件（`.env`、`.pem`、`id_rsa`、`credentials`、`/etc/shadow` 等）强制升级人工审批；
  - **`yolo`**：自动放行工作区内文件（但 Hand 本地工作区越界红线、大小上限、敏感目录黑名单仍强制拦截）。

### 5.3 `ResultBlock` 与 LLM 上下文投影
- 在 [`types.go`](../modules/half-pi-core/executor/types.go) 新增：
  ```go
  // ResultBlockArtifact 表示已上传至 Mind ArtifactStore 的文件交付引用（仅含轻量 JSON 元数据）。
  ResultBlockArtifact ResultBlockKind = "artifact"
  ```
- **返回给 LLM 的文本极简化**（几乎零 token 开销）：
  ```text
  已将文件发送给用户：simulation_result.png (image/png, 248.3 KiB, artifact_id=art_01j..., sha256=9f86d0...)
  ```
- **返回给 Face 的结构化块**：`ResultBlock{Kind: "artifact", Title: title, Content: "<ArtifactRef JSON>"}`，持久化在消息工具展示记录中，刷新页面和切换会话均可直接恢复文件卡片。

---

## 6. Web SDK 与 WebUI 展示设计

### 6.1 为什么浏览器不能直接用 `<img src>` / `<a href>`？
依据 [`web-face-architecture.md`](web-face-architecture.md)，Web Face 采用 **纯静态直连 + 内存/受控 Basic Auth，无 Cookie**，且严禁在 URL 中携带密钥。因此浏览器原生的 `<img src="/api/v1/artifacts/...">` 无法附带 `Authorization` 头。

### 6.2 `@half-pi/face-web-sdk` 封装
新增 `sdk.artifacts` 模块（与 `DirectMindTransport` 共享内存凭据与连接代际）：
- `sdk.artifacts.list(conversationId, cursor?)`：调用 `face.artifact.list`。
- `sdk.artifacts.fetchBlob(artifactId, signal?)`：使用 `fetch(serverUrl + "/api/v1/artifacts/" + encodeURIComponent(artifactId), { headers: { Authorization: basicAuth } })`，流式检查响应大小与状态码（处理 `401` 失效登出、`410` 已过期提示），返回 `{ blob, filename, mediaType, sha256 }`。
- `sdk.artifacts.download(artifactId)`：拉取 `Blob` 后创建临时 `ObjectURL` 触发 `<a download>` 下载并立即 `revokeObjectURL`。
- `sdk.artifacts.delete(artifactId)`：调用 `face.artifact.delete`。

### 6.3 `web/apps/web-ui` 渲染与防 XSS 红线
1. **消息流内联附件卡片（`ArtifactCard`）**：
   - 当工具结果包含 `kind === "artifact"` 的 `ResultBlock` 时，在对话时间线中直接渲染文件卡片（显示文件图标、文件名、大小、来源 Hand 徽章、`下载` 按钮与可折叠 SHA-256 校验值）。
   - **安全图片内联预览**：仅当 `previewable === true` 且 `media_type` 严格属于 `image/png`、`image/jpeg`、`image/webp`、`image/gif`（且大小 `<= 10 MiB`）时，自动或按需通过 `sdk.artifacts.fetchBlob` 生成 `blob:` URL 渲染缩略图与点击放大灯箱；组件卸载时务必 `URL.revokeObjectURL`。
   - **严禁内联渲染高危类型**：`image/svg+xml`、`text/html`、`application/javascript`、`application/xml` **一律视为 `previewable: false`**，只提供下载按钮（绝不放入 `<img src>`、`<object>`、`<iframe>` 或 `DOMPurify`），防止存储型 XSS。
2. **右侧活动栏「文件」列表**（可选增强）：
   - 汇总当前会话所有 `ArtifactRef`，支持按文件类型过滤、一键下载与过期状态标记。
3. **TUI Face 同步兼容**：
   - `half-pi-face` 终端客户端可增加 `/artifact list` 与 `/artifact save <artifact_id> [target_path]`，复用 `facehttp` 客户端直接流式落盘到用户本机。

---

## 7. 安全红线与默认配额建议

| 控制项 | 建议默认值 | 说明 |
|---|---|---|
| **单文件上传上限** (`artifacts.max_file_bytes`) | `50 MiB`（可配置至 `256 MiB`） | Hand 与 Mind 双端同时强校验 |
| **单会话总配额** (`artifacts.max_conversation_bytes`) | `500 MiB` | 防止单个失控循环反复上传大文件 |
| **全局磁盘配额** (`artifacts.max_total_bytes`) | `5 GiB` | Mind `data/artifacts` 总容量硬上限 |
| **默认保留期 (TTL)** (`artifacts.default_ttl`) | `7 天` | 到期自动 GC 清理，下载返回 `410 Gone` |
| **单次上传超时 / 并发** | `5 分钟` / 每 Hand 最多 `2` 并发 | 避免慢速流占满 Mind 连接或句柄 |
| **路径与文件名安全** | 解析 realpath 严格在 `work_dir` 内 | 拒绝 `..`、符号链接逃逸、FIFO/设备文件；文件名剥离路径与控制字符 |
| **浏览器防 XSS** | 仅白名单位图可预览 + `nosniff` + `CSP: sandbox` | 绝对禁止内联渲染 SVG/HTML |
| **凭据安全** | 仅 `Authorization: Basic` | 禁止 URL query token；登出或 `401` 立即清空并撤销活跃 `blob:` URL |

---

## 8. 分阶段实施路线

### Phase 1：Hand → Mind → Face 单向文件交付（MVP 闭环）
1. **Protocol & Transport (`modules/gateway-core`)**：
   - `hand.proto` 新增 `UploadArtifact` 流式 RPC 并重新生成 pb 代码；
   - `protocol/face.go` 新增 `FaceFeatureArtifacts`、`ArtifactRef`、`ToolResultBlockArtifact`、`face.artifact.list/get/delete` 与 `artifact.ready`；更新 `facehttp/openapi.go`。
2. **Core & Hand (`modules/half-pi-core` + `modules/half-pi-hand`)**：
   - 新增 `ResultBlockArtifact` 与 `publish_file` 工具；
   - Hand 侧实现工作区文件安全校验与 `UploadArtifact` 分块客户端。
3. **Mind (`modules/half-pi-mind`)**：
   - SQLite `artifacts` 表迁移 + `internal/artifact/` 存储/配额/GC/Ticket 服务；
   - `face_server.go` 新增鉴权 `GET /api/v1/artifacts/{id}` 流式下载端点；
   - `facegateway` 接入 `face.artifact.*` 与 `artifact.ready`，`lifecycle/reviewer.go` 补充 `publish_file` 评审规则。
4. **Web SDK & WebUI (`web/`)**：
   - `face-web-sdk` 实现 `artifacts` 协议校验与 `fetchBlob`/`download`；
   - `web-ui` 实现 `ArtifactCard`（安全位图预览 + 通用文件下载）与过期态提示。
5. **验收标准**：
   - 在 Docker Hand 中用 Python 生成一张 `matplotlib` 图表（PNG）和一份 `.csv`，Agent 调用 `publish_file` 后，WebUI 对话中直接展示图片缩略图与 CSV 下载按钮；点击下载文件 SHA-256 与容器内原文件完全一致；跨会话/无权限 Face 请求 `GET /api/v1/artifacts/{id}` 返回 `403/404`；尝试 `publish_file("/etc/passwd")` 或符号链接逃逸被 Hand 本地直接拒绝。

### Phase 2：Face → Mind → Hand 反向文件投递（对称闭环）
- Mind 开放 `POST /api/v1/artifacts`（含 WebUI 拖拽/粘贴上传按钮）；
- `face.chat` 支持附带 `artifact_ids`：
  - 若模型具备多模态视觉能力（`capabilities.vision`）且附件为安全图片，Mind 可将其编码投喂给 LLM；
  - 同时通过 `hand.proto` 的 `DownloadArtifact`（或新增 `fetch_artifact` 工具）让 Hand 按需将用户上传的数据文件/代码包拉取到工作区目录中处理。

### Phase 3：体验增强
- TUI Face (`/artifact list|save`) 支持；
- WebUI 右侧活动栏集中式「本会话文件」面板；
- 大文件上传/下载进度条（复用 `rpc_progress` / `ReadableStream` 进度回调）。

---

## 9. 落地前待确认决策
1. **默认单文件上限与保留期**：`50 MiB` + `7 天 TTL` 是否符合日常跑脚本/导数据/看图的使用习惯？
2. **权限模型**：是否倾向 Phase 1 直接复用现有 `face:sessions:read` + 会话归属（零旧凭据迁移成本），还是需要单独的 `face:artifacts:read` scope？
3. **Phase 1 / Phase 2 节奏**：先优先交付 **Hand → Face**（让远程容器把图和结果文件发回来），还是希望 **WebUI 上传文件给 Hand** 一起排期？
