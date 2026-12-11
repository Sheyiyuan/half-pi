---
title: 17. Face 客户端：全屏 TUI、Headless 与 WebUI
description: 一套 HTTPS/SSE 协议支撑三种官方形态——全屏 TUI、Headless JSONL（含 report-follow）与纯静态 WebUI SPA，以及各自的渲染安全边界。
sidebar:
  order: 17
  label: 17 · Face 客户端
---

<p class="stage-marker">阶段 17 · 一个协议，三种交互形态</p>

<div class="bridge">
<p><strong>上一章的结论：</strong>审批可以从任意客户端异步处理，首裁决胜出且审计先行。</p>
<p><strong>本章要动的那一块：</strong>协议齐备了，但还没有真正的客户端。而三类使用场景的需求截然不同——终端开发者要全屏键盘工作台，自动化脚本与其他 Agent 要干净的机器可读流，图形桌面与移动端用户要开箱即用的浏览器界面。</p>
</div>

## 三种需求，三种官方形态

| | 全屏 TUI（`half-pi-face`） | Headless & `report-follow`（`half-pi-face`） | WebUI Face（`web-ui` + Web SDK） |
|---|---|---|---|
| **面向** | 终端交互用户 | 脚本、E2E 测试、其他 Agent | 桌面/移动端浏览器用户 |
| **输出** | Bubble Tea 全屏布局、Markdown 渲染 | 严格 JSONL，一行一条（stdout 零杂音） | React 19 SPA、虚拟滚动、图片/Diff 预览 |
| **最怕** | 控制字符注入、视口跳动、误触审批 | 混进一行提示日志导致管道崩溃 | XSS 注入、凭据泄露、跨标签页抢连 |

Half-Pi 因此在同一套 Mind Face HTTPS/SSE 协议之上提供三种官方客户端：**Bubble Tea 全屏 TUI**、**Headless JSONL（含 `report-follow` 持久游标消费）**，以及 **WebUI Face**（`@half-pi/face-web-sdk` + `web-ui` 纯静态 SPA）。

## 共享什么，各自负责什么

关键设计决策是划清这条线：

<div class="lenses" style="--cols:2">
<section>
<h3>三者共享</h3>
<p>同一套 Mind Face HTTPS/SSE 传输（<code>GET /api/v1/events</code> + <code>POST /api/v1/*</code> + <code>/api/v1/artifacts</code>）、同一套 <code>face.*</code> 命令与事件契约、同样的 scope 检查、同样的能力协商与 <code>chat_receipts.v1</code> 恢复语义。</p>
<p class="verdict">身份与协议不分叉</p>
</section>
<section class="is-chosen">
<h3>各自负责</h3>
<p>怎么渲染、怎么组织本地状态、怎么响应输入。TUI 有 Bubble Tea 单 reducer，Headless / <code>report-follow</code> 直接透传 JSONL，WebUI 基于纯 TypeScript SDK 驱动浏览器视图。</p>
<p class="verdict">只有表现层不同</p>
</section>
</div>

```mermaid
flowchart TD
    GW["Mind Face HTTPS/SSE<br/>/api/v1/events · /api/v1/* · /api/v1/artifacts"] --> NATIVE["half-pi-face (Go 客户端)"]
    GW --> SDK["@half-pi/face-web-sdk (纯 TS)"]
    NATIVE --> H["Headless JSONL / report-follow"]
    NATIVE --> T["Bubble Tea 全屏 TUI"]
    SDK --> W["web-ui (React 19 纯静态 SPA)"]
    H --> AUTO["脚本 / 游标消费者 / 其他 Agent"]
    T --> HUMAN1["终端用户"]
    W --> HUMAN2["浏览器 / 移动端用户"]
```

为什么不给 Headless 开一条直接调用 Mind 内部函数的捷径，也不为 WebUI 单独写一个带 Cookie 的 Go BFF 网关？因为那样测出来和维护的**安全边界是分叉的**。真实 HTTPS/SSE 协议、凭据鉴权、scope 检查恰恰是最需要统一验收的部分——绕过它们的测试通过了，只说明绕过的那条路能用。这和 [第 3 章](../03-model-providers/) 的 ScriptedProvider、[第 5 章](../05-registration-is-not-safety/) 拒绝 `SkipChecks` 是同一条原则。

实际收益是：Headless Face 可以直接用于真实进程的端到端测试、让**另一个 Agent** 接入 Half-Pi，而 `report-follow` 模式通过持久本地游标持续拉取可靠报告与规则报告 JSONL（断线重启后从水位断点续读，按 `report_id` 幂等去重）。

## 终端要防的三件事

TUI 面对的问题和协议无关，但同样是安全问题。

**控制字符。** Mind 转发的内容里可能有 C0/C1 控制字符——它们可能来自被读取的文件，或者模型生成的文本。直接打到终端上，可以移动光标、清屏、改标题，甚至在某些终端里触发更严重的行为。所以渲染前要转义。这是**输出侧的注入攻击**，容易被忽略，因为大家习惯只防输入。

**旧连接的延迟事件。** 断线重连后，旧连接的事件可能晚到，把新连接的状态覆盖成过期数据。解法是给每次连接标一个 generation，忽略非当前 generation 的事件——和 [第 12 章](../12-hand-guard/) 用 connection generation 拒绝旧 run 结果是同一个模式。

**payload 严格校验。** 即使消息来自已认证的 Mind，渲染前也要验证结构。嵌套结果要按当前挂起的操作校验，而不是见到什么就渲染什么。

## TUI 的几个设计点

**首次发送要做四件事。** 用户打开 TUI 看到的是一个本地草稿，还没有对应的 conversation。第一次按发送时依次执行：create → subscribe → snapshot → chat。放在发送时而不是启动时，是为了让「打开看一眼就关掉」不产生空对话。

**delta 原地聚合，终态重新渲染。** 流式增量在原位累积（保持视口稳定，不跳动），拿到终态后用 Markdown 重新渲染一次。

**审批默认 deny once。** 审批框的默认选项是「拒绝这一次」而不是允许。理由是误触的代价不对称——误拒只是多一次操作，误允许可能是不可逆的。

**前台进度和后台任务日志严格分开。** 对应 [第 13 章](../13-remote-jobs/) 那两条通道，界面上不能混在一起，否则用户会把可丢的进度当成完整日志。

operator TUI 默认以 `transparent` 订阅：工具卡片展示经过投影的参数、实时 `chat.tool.progress`/`run.progress` 和可靠的工具终态结果；observer TUI 使用 `summary`，只展示状态、长度、digest 和告警。长参数、输出和日志由 viewport 滚动或折叠处理，不能用瞬时 progress 冒充终态结果。

**非交互环境明确失败。** 在管道里请求 TUI 模式会直接报错并提示用 `--mode headless`，而不是降级成一堆乱码。

## WebUI Face：零 BFF 的纯静态 SPA 与 Web SDK

浏览器端没有引入额外的 Go Web 后端或 Cookie 会话层，而是拆成两层纯 TypeScript 工程：

- **`@half-pi/face-web-sdk`（`web/packages/face-web-sdk`）**：框架无关、零 DOM / React 依赖的协议核心。直接用 `fetch()` 读取 `GET /api/v1/events` 的 SSE 流并核验 `Half-Pi-Session-ID` 与 `registered` 事件；通过单连接串行 `POST` 队列对齐 Mind 的命令互斥语义（遇偶发 `503` 做有界退避，切换 `connectionGeneration` 时立即取消旧队列）；并通过 `BroadcastChannel` 协调同源多标签页（仅按 `serverUrl + label` 探测占用，绝不广播凭据）。
- **`web-ui`（`web/apps/web-ui`）**：基于 React 19 + Vite + Tailwind v4 + shadcn/ui（`--hp-*` Design System）构建的纯静态 SPA，覆盖虚拟滚动对话、执行过程折叠块、草稿对话 Hand 工作区选择、独立 Hand 管理页、Artifact 图片/文本预览、Settings 模型发现与 Write-Only 密钥保险箱面板，以及针对 `sandbox_escalate` 和高危密钥披露命令的审批高亮警示。

部署上支持两种零 BFF 形态，安全边界同样严格：

- **形态 A · 独立静态托管**：将 `dist/` 放到 Nginx / Caddy / CDN，在 Mind 配置精确白名单 `server.cors_allowed_origins`（严禁通配符 `*`，暴露 `Half-Pi-Session-ID` 与 Artifact 响应头）。
- **形态 B · Mind 同源挂载**：配置 `server.web_dir` 直接由 Mind HTTPS 端口托管静态资源，免 CORS 且附带严格 CSP 与路径穿越防护。

与终端转义 C0/C1 控制字符同理，浏览器侧也必须防**输出侧注入**：Markdown 经 `DOMPurify` 白名单净化，Diff / Log / 工具参数始终作为纯文本节点渲染；凭据默认仅驻留内存，仅在用户勾选「记住凭据」时存入同源 `localStorage`（遇 `401`、`principal_changed` 或登出立即清空，禁止写入 Cookie 或 URL）。

## 重连时的克制

Connector 持有凭据，按 generation 隔离连接，断线自动退避重连。恢复行为遵循 [第 15 章](../15-face-protocol/) 的规则：

- Chat 用**原来的 request ID** 重放，拿到已有 accepted 或终态
- 非幂等 mutation **只对账，不自动重发**

界面上这意味着：重连后用户可能看到「正在确认之前的操作状态」而不是立刻恢复。这是诚实的代价。

Headless 始终输出经过严格校验的结构化 JSONL。summary 客户端即使通过 snapshot、event 或 task log 恢复，也不能取得透明 admission 的原文；它只能得到降级后的摘要元数据。透明客户端若把工具详情写入本地日志，应把日志当作可能包含用户秘密的数据并明确保留期。

<details class="checkpoint"><summary>检查点：为了方便测试，Headless 直接调 Mind 的本地函数、跳过 Gateway，可以吗？</summary>

不可以。HTTPS/SSE 鉴权、scope 检查、command 路由正是要验收的行为。绕过它们的测试只能证明「绕过后的路径能跑」，而生产环境走的是另一条路。Half-Pi 的进程 E2E 用真实的 `-race` 二进制、真实端口、真实 TLS 传输，理由就是这个。

</details>

<details class="checkpoint"><summary>检查点：重连后收到了旧连接的终态事件，应该更新界面吗？</summary>

不应该直接更新。TUI 按 connection generation 忽略旧连接的事件，然后通过当前连接的 snapshot 或 request replay 对账。旧事件可能已经过期——比如那个 run 后来又发生了状态变化。

</details>

<details class="checkpoint"><summary>检查点：模型输出的文字来自已认证的 Mind，直接打到终端上有什么风险？</summary>

有。文字内容本身可能来自不可信来源——被读取的文件、网页内容、模型生成。其中的控制字符能操纵终端行为。「消息来源可信」和「消息内容可信」是两件事，这和 <a href="../04-tools/">第 4 章</a>「模型输出是不可信输入」是同一个道理，只是发生在输出侧。

</details>

## 本章的代价

共享协议避免了后端分叉，但两个客户端各自要处理渲染安全、布局适配和本地恢复。TUI 尤其吃细节——响应式布局、视口稳定、键鼠路由都得自己管。

功能到这里齐了。但「代码能跑」和「能交给别人部署」之间还有距离：凭据怎么管、Mind 没启动时怎么操作、Windows 上那些 Unix 假设怎么办。下一章处理这些。

## 实现证据地图

| 证据 | 证明什么 |
|---|---|
| [`headless/runner.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-face/internal/headless/runner.go) | Headless JSONL 与 `report-follow` 走正式 HTTPS/SSE 协议循环 |
| [`tui/reducer_test.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-face/internal/tui/reducer_test.go) | 首次发送、gap 恢复与 generation 隔离 |
| [`web/packages/face-web-sdk`](https://github.com/Sheyiyuan/half-pi/tree/main/web/packages/face-web-sdk) | 纯 TypeScript SSE 客户端、串行命令队列与多标签页协调 |
| [`docs/web-face-architecture.md`](https://github.com/Sheyiyuan/half-pi/blob/main/docs/web-face-architecture.md) | WebUI 纯静态 SPA、CORS / `server.web_dir` 与前端安全边界 |
| [`docs/ai-face-protocol.md`](https://github.com/Sheyiyuan/half-pi/blob/main/docs/ai-face-protocol.md) | Headless Face 的接入约定 |
| [`docs/tool-visibility.md`](https://github.com/Sheyiyuan/half-pi/blob/main/docs/tool-visibility.md) | TUI/Headless/WebUI 详情模式与恢复边界 |

<nav class="tutorial-progress"><a href="../16-async-approval/">← 上一章</a><span>17 / 21</span><a href="../18-operations/">下一章 →</a></nav>
