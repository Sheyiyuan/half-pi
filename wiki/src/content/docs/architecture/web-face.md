---
title: WebUI Face 与 Web SDK
description: 纯静态 React 19 SPA（web-ui）与框架无关纯 TypeScript SDK（@half-pi/face-web-sdk）的直连架构、能力协商与部署安全。
sidebar:
  order: 7
---

WebUI Face 采用**零后端 BFF、纯静态 SPA 直连 Mind Face HTTPS/SSE** 的架构。`web/` 工作区 100% 为 TypeScript / React 代码，不引入额外 Go Web 网关进程或 Cookie 会话层。

```mermaid
flowchart LR
    subgraph BROWSER["浏览器（桌面 / 移动端）"]
      UI["web/apps/web-ui<br/>React 19 + Vite + Tailwind v4<br/>shadcn/ui + --hp-* Design System"]
      SDK["@half-pi/face-web-sdk<br/>fetch SSE · 串行 POST 队列<br/>协议校验 · 代际隔离 · BroadcastChannel"]
      CRED["credentialStorage.ts<br/>可选 localStorage (失权即清)"]
      UI <--> SDK
      UI <--> CRED
    end

    subgraph HOST["部署形态"]
      STATIC["形态 A：独立静态托管<br/>Nginx / Caddy / CDN + CORS 白名单"]
      SAME["形态 B：Mind 同源挂载<br/>server.web_dir (免 CORS)"]
    end

    subgraph MIND["half-pi-mind"]
      FHTTP["Face HTTPS Gateway<br/>/api/v1/events · /api/v1/* · /api/v1/artifacts"]
    end

    STATIC -. "加载 dist/" .-> BROWSER
    SAME -. "加载 dist/" .-> BROWSER
    SDK <-->|"HTTPS Basic / Bearer + Half-Pi-Session-ID"| FHTTP
```

## `@half-pi/face-web-sdk`（`web/packages/face-web-sdk`）

框架无关、零 DOM / React 依赖的纯 TypeScript 协议与状态核心，可被任意前端（React / Vue / Electron / Tauri / Node CLI）复用：

- **直连 `fetch()` SSE 流解码**：以 `Authorization` 与 `Accept: text/event-stream` 连接 `GET /api/v1/events`，双向校验响应头 `Half-Pi-Session-ID` 与首条 `registered` 载荷；增量解析跨 chunk UTF-8 SSE 帧并严格校验所有业务消息。
- **单连接串行 POST 队列**：对齐 Mind 单 Face 流对 `POST /api/v1/*` 的原子互斥，逐条派发命令并对偶发 `503` 做有界退避重试；连接代际切换时立即取消旧队列，杜绝跨代际串发。
- **连接代际隔离与断线对账**：每次重连递增 `connectionGeneration` 丢弃旧增量；检测 `principal_id` 漂移（变化即清零退出）与 scope 收窄（立即裁剪透明详情）；结合 `chat_receipts.v1`、`face.chat.stream.get` 与快照完成权威恢复。
- **同源多标签页协调**：通过 `BroadcastChannel`（仅按 `serverUrl + label` 隔离，绝不广播秘密）探测同浏览器其他标签页占用，支持 standby 提示与「在此接管」平滑释放重连。
- **Role 扩展注册表**：预留扩展注册表与 UI 插槽契约，供后续 Role / 长期记忆 / 群聊特性无侵入接入。

## `web-ui`（`web/apps/web-ui`）

基于 React 19 + TypeScript + Vite 构建的纯静态 SPA（输出至 `web/apps/web-ui/dist/`）：

- **Design System**：Tailwind v4 + shadcn/ui + `--hp-*` 单一 Token 源，明暗双主题并满足 WCAG AA 对比度；支持桌面宽屏三栏、中屏折叠抽屉与移动端单列自适应布局。
- **交互与渲染**：Virtuoso 虚拟滚动、用户消息定位条、执行过程折叠块、统一工作区选择器、草稿对话 Hand 选择器、独立 Hand 管理页、实时 Cache Hit Pill、Busy-Send / 中途插话（Steer）、Artifact 图片预览与下载/上传、Settings 模型中心（实时 Provider 发现、动态 `review_model_id`）与 Write-Only 密钥保险箱面板。
- **审批安全增强**：`ApprovalCard` 展示冻结的目标 Hand、命令与密钥句柄，针对 `sandbox_escalate` 提权理由与高危密钥披露命令提供明确高亮警示，焦点默认不落「允许」按钮。

## 能力协商矩阵

Mind 默认常开 `chat_stream.v1`、`chat_stream_resume.v1`、`run_progress.v1`、`message_pagination.v1`。Web SDK 按需协商以下扩展特性：

| 协商特性 | 支撑能力 |
|---|---|
| `models.v1` | Provider / Model 查询、连通性测试、实时模型发现与 API Key 单向写入 |
| `hands_manage.v1` | 远程 Hand 凭据管理、独立 Hand 管理页与草稿对话 Hand 工作区绑定 |
| `secrets.v1` | Settings 密钥保险箱 Write-Only 管理（`list` / `upsert` / `verify` / `delete`） |
| `artifacts.v1` | Hand ↔ Mind ↔ Face 双向文件传输、多模态图片预览与 UTF-8 文本审查 |
| `chat_thinking.v1` / `chat_usage.v1` | 思考过程折叠流与上下文用量 / Prompt Cache 命中实时回执 |
| `chat_steer.v1` | 活跃 Chat 轮次中途插话（Mid-turn Steer） |
| `projects.v1` / `settings.v1` | 多 Hand 项目切换、工作区 `default_mode` 与 `review_model_id` 配置 |
| `chat_receipts.v1` / `history_pagination.v1` / `reports.v1` / `tool_output.v1` / `delegations.v1` / `work.v1` 等 | 断线回执对账、4 MiB 预算分页、可靠报告、溢出取证与 Super-agent 委派/Work 视图 |

## 部署与安全边界

- **两种零 BFF 部署形态**：
  - **独立静态托管**：将 `dist/` 部署到 Nginx / Caddy / CDN，并在 Mind 配置精确白名单 `server.cors_allowed_origins = ["https://web.example.com"]`（严格禁止通配符 `*`，始终返回 `Vary: Origin` 并暴露 `Half-Pi-Session-ID` 与 Artifact 响应头）。
  - **Mind 同源静态托管**：在 Mind 配置 `server.web_dir = "/path/to/web/apps/web-ui/dist"`，直接通过 Mind HTTPS 端口访问；非 `/api/v1/*` 路由回退至 `index.html`，免 CORS 且附带严格 CSP 与路径穿越防护。
- **前端凭据与 XSS 防护**：SDK 仅在内存持有凭据；WebUI 仅在用户勾选「记住凭据」时写入同源 `localStorage`（`401` / `principal_changed` / 显式登出立即清除），禁止写入 Cookie、`sessionStorage`、IndexedDB、URL 或日志。Markdown 经 `DOMPurify` 白名单净化，Diff / Log / 工具参数均按纯文本节点渲染。

## 证据入口

- 架构与产品规格：[`docs/web-face-architecture.md`](https://github.com/Sheyiyuan/half-pi/blob/main/docs/web-face-architecture.md)、[`docs/web-face-product.md`](https://github.com/Sheyiyuan/half-pi/blob/main/docs/web-face-product.md)
- 前端工作区：[`web/packages/face-web-sdk`](https://github.com/Sheyiyuan/half-pi/tree/main/web/packages/face-web-sdk)、[`web/apps/web-ui`](https://github.com/Sheyiyuan/half-pi/tree/main/web/apps/web-ui)
