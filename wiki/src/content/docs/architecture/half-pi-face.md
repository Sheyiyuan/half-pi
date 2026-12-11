---
title: half-pi-face
description: HTTPS/SSE 共享客户端、Headless JSONL、report-follow 与 Bubble Tea 全屏 TUI。
sidebar:
  order: 6
---

`half-pi-face` 是原生终端与自动化 Face 进程。与浏览器端的 [WebUI Face](../web-face/) 一样，它只持有凭据和临时界面状态，不拥有 conversation、run、task、report 或 approval 的权威事实。

```mermaid
flowchart LR
    CFG["TOML 配置 / CLI Flags"] --> C["HTTPS / SSE Client<br/>Basic Auth + Half-Pi-Session-ID"]
    C --> H["Headless JSONL<br/>stdin/stdout 协议帧"]
    C --> RF["report-follow<br/>持久游标消费 JSONL"]
    C --> N["TUI Connector<br/>代际隔离 + 自动退避重连"] --> R["Bubble Tea 单 Reducer"] --> V["响应式 View"]
    R --> D["本地 draft / 历史 / 布局"]
    C <-->|"GET /api/v1/events · POST /api/v1/*"| M["Mind Face Gateway"]
```

## 共享 HTTPS/SSE 客户端

- 默认连接 `https://127.0.0.1:15707`（支持 `--server` 与 `--tls-ca-file` 覆盖），以 HTTP Basic（`label:token.application_key`）建立 `GET /api/v1/events` SSE 事件流并核验 `Half-Pi-Session-ID` 与首条 `registered` 事件。
- Connector 按连接 `generation` 隔离断线重连与旧事件，凭据仅由连接层持有，不进入渲染消息流。所有 Mind 载荷在渲染前严格校验结构，嵌套 `face.result` 按 pending operation 核对。

## 连接详情模式与能力协商

- `face.subscribe` 协商连接级 `detail_mode`：`operator` 默认 `transparent`，`observer` 默认 `summary`（显式请求 `transparent` 返回 `forbidden`）。模式在工具、前台 run 和后台 task admission 时冻结，断线重连或换端订阅不会把 `summary` 历史升级为原文。
- 协商 `history_pagination.v1`、`chat_receipts.v1`、`reports.v1`、`tool_output.v1`、`delegations.v1`、`work.v1`、`work_control.v1`、`rule_reports.v1` 等特性后，终端可完整恢复分页消息、回执、报告与跨 Hand Work 视图。

## Headless JSONL 与 `report-follow`

- **Headless 模式（`--mode headless`）**：通过 stdin / stdout 收发标准 JSONL 协议消息，stdout 仅输出正式协议帧，供脚本、真实进程 E2E 测试与其他 Headless Agent 接入，不走 Mind 内部旁路。
- **`report-follow` 模式**：通过正式 HTTPS/SSE 协议按持久本地游标文件持续拉取并输出可靠报告与规则报告 JSONL；游标绑定目标服务 URL，断线重启后从水位断点续读，消费者可按 `report_id` 幂等去重。

## Bubble Tea 全屏 TUI

- 单 reducer 全屏工作台，提供 Wide / Standard / Compact / Short 四档响应式布局、alternate screen、稳定 chat viewport 与多行 composer。
- 默认打开本地新对话草稿，首次发送自动串联 `create → subscribe → snapshot → Chat`；流式 delta 原地聚合，终态经 Glamour Markdown 渲染；所有终端文本在渲染前转义 C0 / C1 控制字符。
- 内置 conversation picker、独立草稿、消息分页、输入历史搜索、typed command registry、补全、command palette 与键鼠路由。
- Activity 面板按 scope 展示 Approvals、Runs、Tasks、Hands、Reports 与 Work 步骤；审批默认聚焦 `deny once` 防误触；foreground progress 与 durable task log 严格分离。
- 重连后优先通过 `chat_receipts.v1` 查询原 `request_id` 状态以恢复活跃请求或已提交终态，未确认发件保留输入供用户决定。

## 与 WebUI Face 的关系

浏览器图形工作台由独立的纯静态 SPA 与框架无关 TypeScript SDK 实现，复用同一套 Mind Face HTTPS/SSE 协议与能力协商体系，详见 [WebUI Face 与 Web SDK](../web-face/)。

## 失败语义

| 情况 | 客户端行为 |
|---|---|
| 非交互 stdin / stdout 启动 `mode=tui` | 明确失败，提示切换 `--mode headless` |
| Mind payload 结构无效 | 拒绝渲染，不信任嵌套 result |
| transient delta 丢失或连接中断 | 标记不完整，经回执 / snapshot 权威恢复，丢弃旧 generation 事件 |
| 凭据撤销 | 连接立即断开，新凭据不继承旧 principal |

证据入口：[`headless/`](https://github.com/Sheyiyuan/half-pi/tree/main/modules/half-pi-face/internal/headless)、[`tui/reducer.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-face/internal/tui/reducer.go)、[`tui/layout_test.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-face/internal/tui/layout_test.go)。
