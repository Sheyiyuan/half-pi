---
title: 五个 module 与 Web 工作区
description: go.work 工作区中五个 Go 模块与 web/ 前端工作区的公开职责、部署归属与依赖方向。
sidebar:
  order: 1
---

Module 与前端 workspace 是源码依赖边界，不要求教程读者熟悉 Go 或 TypeScript。核心原则只有两条：共享基础不反向依赖具体进程；进程之间只通过导出契约和线上协议交互，绝不导入彼此的 `internal/` 实现。

```mermaid
flowchart BT
    GC["gateway-core<br/>TLS gRPC / Face HTTP / Hub"]
    HC["half-pi-core<br/>ToolRuntime / 10 原语 / Sandbox / Security"]
    M["half-pi-mind"] --> GC
    M --> HC
    F["half-pi-face"] --> GC
    H["half-pi-hand"] --> GC
    H --> HC
    SDK["@half-pi/face-web-sdk<br/>纯 TS 协议与状态 SDK"] -. "HTTPS / SSE 契约" .-> M
    WUI["web-ui<br/>React 19 纯静态 SPA"] --> SDK
```

## Go 工作区（`go.work`）

| Module | 部署归属 | 公开职责 | 不负责 |
|---|---|---|---|
| `gateway-core` | 三端共享 | `handgrpc`（Hand TLS gRPC + Artifact 流）、`facehttp`（Face HTTPS/SSE/OpenAPI 与共用客户端）、`protocol`（业务 DTO 与能力协商）、`hub`（主体/连接/撤权） | Agent 循环、模型调度与业务持久化 |
| `half-pi-core` | Mind / Hand 共享 | `executor`（Catalog / `ToolRuntime` / `ToolAnnotations`）、`tools`（核心文件/搜索/Unified Exec 工具与先读后写守卫）、`sandbox`（OS 级沙箱）、`security`（四模式与 Shell Token 词法策略）、`lifecycle`、`events` | Provider、conversation 与网络路由 |
| `half-pi-mind` | Mind 进程 | `PromptAssembler`、Agent Core、SQLite Store、Actor、Approval Broker、Remote Authority、Super-agent A–E（报告/委派/Work/规则）、Artifact 中转、Secret Vault、Face Gateway、Compact、Management CLI/IPC | 设备本地最终许可和 Face 具体渲染 |
| `half-pi-hand` | Hand 进程 | TLS gRPC 客户端、node-local `ToolRuntime`、OS 沙箱执行、`TransientSecret` 盲注入与脱敏、Artifact 流式读写、Unified Exec 会话表、`TaskManager`（`tasks.lock` + Hand SQLite） | 用户对话与模型选择 |
| `half-pi-face` | Face 进程 | 共享 HTTPS/SSE 客户端、Headless JSONL、`report-follow` 与 Bubble Tea 全屏 TUI | conversation 权威状态 |

## Web 工作区（`web/`，pnpm workspace）

| Package / App | 部署归属 | 公开职责 | 不负责 |
|---|---|---|---|
| `web/packages/face-web-sdk`（`@half-pi/face-web-sdk`） | 浏览器 / 任意 TS 运行时 | 框架无关纯 TS SDK：`fetch()` SSE 解码、单连接串行 POST 队列、运行时协议校验、连接代际隔离、断线回执对账、`BroadcastChannel` 多标签页协调 | React / DOM 渲染与服务端状态托管 |
| `web/apps/web-ui` | 纯静态 `dist/`（独立托管或 Mind `server.web_dir` 同源挂载） | React 19 + Vite + Tailwind v4 + shadcn/ui + `--hp-*` Design System SPA，涵盖对话、审批、Diff/Artifact 预览、多 Hand 工作区、模型设置与密钥保险箱面板 | 后端 BFF、Cookie 会话或明文密钥持久化 |

## 依赖不变量

- 跨 module import 必须使用 `github.com/Sheyiyuan/half-pi/modules/<module>` 的公开路径。
- `internal/` 仅供同 module 内部使用；外部模块通过导出接口交互。
- `half-pi-core` 原则上保持零外部依赖，目前唯一经过审查的例外是用于生成 unified diff 的纯 Go 库 `github.com/hexops/gotextdiff`；该例外不得作为放宽一般外部依赖规则的先例。
- `web/` 目录保持 100% 纯 TypeScript / React，零 Go 代码、零额外 BFF 进程。
- 本地开发通过各 `go.mod` 的 `replace` 指向本地路径，发布时保持独立 module 身份。

## 按问题回查

- 想知道「线上传什么、怎么建连和鉴权」，看 [`gateway-core`](../gateway-core/) 与 [`web-face`](../web-face/)。
- 想知道「工具为何获准、沙箱和先读后写怎么工作」，看 [`half-pi-core`](../half-pi-core/) 与 [`half-pi-hand`](../half-pi-hand/)。
- 想知道「上下文、审批、委派、Work、Artifact 和密钥保险箱如何在中心协调」，看 [`half-pi-mind`](../half-pi-mind/)。
- 想知道「断线、取消和重启后状态如何收束」，看 [`关键状态机与失败语义`](../state-machines/)。
