# Half-Pi 文档导航

`docs/` 根目录只保存当前协议、接入指南和仍在推进的设计提案。已经完成的实施计划、已落地规格、被后续设计替代的方案及仅用于决策追溯的文档统一放入 [`archive/`](archive/README.md)。

面向学习者的项目介绍、代码地图、端到端调用链和设计取舍见 [Half Pi Wiki](https://sheyiyuan.github.io/half-pi/)；站点源码位于 [`../wiki/`](../wiki/)。

## 当前文档

| 文档 | 定位 |
|---|---|
| [`architecture-decisions.md`](architecture-decisions.md) | 历史架构决策记录（ADR）；现网能力以 AOCI（`aoci.code.txt`）与 [Wiki](../wiki/) 为准，早期 Phase 1 明细已归档至 [`archive/progress-phase1.md`](archive/progress-phase1.md) |
| [`face-protocol.md`](face-protocol.md) | Face 正式协议、身份、鉴权、快照、审批和事件投影 |
| [`tool-visibility.md`](tool-visibility.md) | Face revision 3 工具透明/摘要模式、展示策略、风险、恢复和客户端契约 |
| [`face-tui-redesign.md`](face-tui-redesign.md) | Face TUI 已确认的信息架构、ASCII 线框、快捷键和交互契约 |
| [`web-face-product.md`](web-face-product.md) | WebUI Face 目标实现效果（产品与体验规格），包含桌面/移动端交互、Web 4 Role 扩展位与验收标准 |
| [`web-face-architecture.md`](web-face-architecture.md) | WebUI Face 代码设计方案，纯静态 SPA 直连 Mind HTTPS/SSE、框架无关 Web SDK、Mind CORS 与可选静态托管 |
| [`web-ui-design-system-todo.md`](web-ui-design-system-todo.md) | 演进追踪：WebUI 设计系统 Phases 1–5 已落地，余下 Role 绑定视图待后端 `roles.v1` 落地后接入 |
| [`role-product.md`](role-product.md) | Role 目标实现效果（产品与体验规格），包含读写职能、助理实例、Hermes 式长期记忆与多助理群聊 |
| [`role-architecture.md`](role-architecture.md) | Role 代码设计方案，包含 SQLite Schema、权限交集、统一读写职能引擎、记忆快照与群聊主持器 |
| [`ai-face-protocol.md`](ai-face-protocol.md) | AI、Headless Agent 和自动化客户端接入指南 |
| [`plugin-architecture.md`](plugin-architecture.md) | 尚未实现的插件契约、Goja 宿主、process/WASM 运行时和实施顺序提案 |
| [`gateway-transport.md`](gateway-transport.md) | 当前 Hand gRPC 和 Face HTTPS/SSE 端点、TLS 配置、部署与回退 |
| [`gateway-handshake-v3.md`](gateway-handshake-v3.md) | 历史 WebSocket v3 握手设计，用于旧部署追溯 |
| [`mcp-server.md`](mcp-server.md) | 尚未实现的 MCP server 提案：关闭 Agent 后向外部 Agent 暴露工具执行的信任模型与接入形态 |
| [`super-agent-alignment.md`](super-agent-alignment.md) | 评估稿：从 dsh-superagent 引入执行终态报告、注意力语义、输出溢出与对账的取舍（A–E 实施计划已归档） |
| [`device-worker.md`](device-worker.md) | 讨论稿：顶层 agent / 设备 worker / Hand 三层，设备工具命名空间、快慢路径、审批归属与事件归属 |
| [`tool-suite-redesign.md`](tool-suite-redesign.md) | 演进规格：10 原语精简工具套组、先读后写守卫、Codex 风格交互终端、提示词重构与 Hand OS 沙箱（Phase 1–5b 已全部落地验收） |
| [`agent-toolkit-benchmark.md`](agent-toolkit-benchmark.md) | 横评调研：Claude Code、Codex CLI、DSH 与 Antigravity 工具包及系统提示词深度对比与 Half-Pi 体检 |
| [`agent-runtime-reference.md`](agent-runtime-reference.md) | Agent 运行时工程模式、常见故障与 Half-Pi 落地优先级 |
| [`artifact-transfer-design.md`](artifact-transfer-design.md) | 演进规格：Hand ↔ Mind ↔ Face 文件传输（Artifact 中转）架构、gRPC 分块流、鉴权二进制下载、安全预览、TUI `/artifact` 与进度条（Phase 1–3 已全部落地） |
| [`secret-vault-design.md`](secret-vault-design.md) | 演进规格：Mind 密钥保险箱（Secret Vault）、句柄盲注入、双向输出脱敏、`secrets.v1` Write-Only 管理（Phase 1–2 已落地加固，Phase 3 HTTP 代理注入待实施） |

## 维护约定

- 当前 wire contract、用户可见行为或运维入口发生变化时，更新根目录中的对应文档。
- 阶段性实施计划完成后移入 `archive/`，并在归档索引中写明替代文档或当前权威来源。
- 归档文档保留历史时间点的限制与未来时态，不再作为当前能力声明。
- 项目进度和待办以 [`../AGENTS.md`](../AGENTS.md) 为准。
