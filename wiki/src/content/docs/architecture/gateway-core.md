---
title: gateway-core
description: Hand TLS gRPC、Face HTTPS/SSE、协议 DTO、能力协商与 Hub 语义。
sidebar:
  order: 2
---

`gateway-core` 是 Face、Mind、Hand 共用的通信与协议基础。它负责验证「哪个已认证主体通过哪一代连接发来了哪条完整消息」，不决定 conversation 归属、工具权限或审批裁决。

## 传输分层

```mermaid
flowchart TD
    subgraph HAND_PATH["Hand ↔ Mind (默认 TLS :15708)"]
      HAPP["RPC / Cancel / Progress / Task / TransientSecret"] --> HPROTO["handgrpc<br/>Connect 双向流 (Protobuf)"]
      HART["Artifact 256 KiB 分块流"] --> HSTREAM["handgrpc<br/>UploadArtifact / DownloadArtifact"]
    end

    subgraph FACE_PATH["Face ↔ Mind (默认 HTTPS :15707)"]
      FCMD["POST /api/v1/* (JSON 命令)"] --> FHTTP["facehttp<br/>OpenAPI + 串行命令队列"]
      FEVT["GET /api/v1/events (SSE 事件流)"] --> FHTTP
      FBIN["GET/POST /api/v1/artifacts"] --> FHTTP
    end

    DTO["protocol/<br/>业务 DTO · Feature 协商 · Headless Envelope"]
    HUB["hub/<br/>Principal · Connection Generation · 即时撤权"]

    HPROTO --> DTO
    FHTTP --> DTO
    HPROTO --> HUB
    FHTTP --> HUB
```

### `handgrpc/`（Hand ↔ Mind 生产传输）

Hand 主动向 Mind 的 `grpcs://<host>:15708` 发起 TLS gRPC 连接，包含两类解耦的 RPC：

- **控制面双向流 `Connect`**：承载 Hand 注册（认证凭据与 `HandInfo` / 工具能力）、工具 RPC 派发（携带独立瞬时字段 `TransientSecret`，不落入参数 JSON）、取消信号、有界 `rpc_progress`、执行结果（含 `ResultBlock`）以及持久任务状态与日志查询。
- **数据面流式 RPC `UploadArtifact` / `DownloadArtifact`**：用于 Hand ↔ Mind 的文件分块传输（每块 `<= 256 KiB` + 一次性 `TransferTicket` + SHA-256 校验），不阻塞 `Connect` 控制流上的心跳、取消与并发 RPC。

动态工具参数和 Schema 使用 Protobuf 中的 JSON 字节字段；参数的冻结、校验和审批摘要仍由上下游执行链路统一处理。Mind 同时暴露标准 gRPC 健康检查供容器/运维探针使用。

### `facehttp/`（Face ↔ Mind 生产传输）

Face（含 `half-pi-face` 与浏览器 `@half-pi/face-web-sdk`）通过 `https://<host>:15707` 与 Mind 通信：

- **事件流 `GET /api/v1/events`**：使用 HTTP Basic（`label:token.application_key`）或单 Token Bearer 鉴权，在响应头 `Half-Pi-Session-ID` 与首条 `registered` 事件中返回当前连接 ID；后续以 SSE `event` + `data` 推送结构化事件。
- **命令入口 `POST /api/v1/*`**：携带同一凭据与 `Half-Pi-Session-ID` 提交 JSON 命令；`202 Accepted` 表示进入连接队列，接纳、拒绝与结果经 SSE 返回。OpenAPI 契约发布于 `/api/v1/openapi.json`。
- **二进制数据面**：`GET /api/v1/artifacts/{id}` 与 `POST /api/v1/artifacts` 用于鉴权后的流式文件下载（支持 `Range`）与上传，禁止在 URL Query 中传递凭据。

### `protocol/`（业务 DTO 与能力协商）

定义跨进程共享的业务类型：`HandInfo`、工具 RPC / Result / `ResultBlock`、任务快照、Artifact 引用、`face.*` 命令/事件/结果，以及所有能力协商标志（如 `chat_receipts.v1`、`reports.v1`、`delegations.v1`、`work.v1`、`rule_reports.v1`、`models.v1`、`hands_manage.v1`、`secrets.v1`、`artifacts.v1`、`chat_steer.v1` 等）。`protocol.Envelope` 保留用于 Headless JSONL 协议帧封装。

### `hub/`（主体、连接与撤权）

Mind 侧 Hub 管理已认证的 Hand / Face peer 主体、活跃连接代际、消息定向分发、广播与断线回调。认证通过后才注册 peer；撤权时立即断开目标连接并触发业务收束。业务层在每条 Face 命令上仍重新检查 principal、scope 与资源归属。

### 关于 `wss/`（历史兼容层）

仓库仍保留 `wss/` 包（WebSocket + v3 X25519 / HKDF / AES-128-GCM 应用层加密握手）供历史协议测试与归档追溯；当前生产网络已全面切换至上述 `handgrpc/`（TLS gRPC）与 `facehttp/`（HTTPS/SSE）。

## 失败语义

| 情况 | 结果 |
|---|---|
| TLS 证书不匹配或不受 CA 信任 | 连接在传输层直接拒绝，不发送凭据 |
| 凭据错误或已撤权 | `401 Unauthorized` / gRPC 拒绝，在线旧连接被 Hub 立即踢出 |
| Face 命令并发碰撞（同连接 `readingBody` 忙） | 返回 `503`，客户端串行队列做有界退避重试 |
| 慢 Face 事件队列满 | 仅断开慢 Face 连接，不影响 Mind 内部执行与其他连接 |
| Hand 断线或重建连接 | Hub 移除旧 connection generation 并通知 Remote Authority / TaskReconciler |
| Artifact `TransferTicket` 过期、重放或超限 | 流立即中止并清理临时文件，不写 `ready` 记录 |

## 证据入口

- 源码：[`handgrpc/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/gateway-core/handgrpc)、[`facehttp/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/gateway-core/facehttp)、[`protocol/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/gateway-core/protocol)、[`hub/hub.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/gateway-core/hub/hub.go)
- 部署与协议契约：[`docs/gateway-transport.md`](https://github.com/Sheyiyuan/half-pi/blob/main/docs/gateway-transport.md)、[`docs/face-protocol.md`](https://github.com/Sheyiyuan/half-pi/blob/main/docs/face-protocol.md)
