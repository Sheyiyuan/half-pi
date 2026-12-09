# WebUI 设计系统与组件底座演进（TODO）

> 状态：**已完成 Phases 1–5 底座与模型配置迁移**（仅 Role 绑定视图待后端 `roles.v1` 落地后通过既有扩展槽位接入）

## 1. 背景与目标

当前 `web/apps/web-ui` 基于纯 `React 19` + 手写语义化 CSS（`theme.css` / `workbench.css`）构建，零框架包袱、体积极小。随着以下能力逐步进入 WebUI：

- 配置页：Provider / Model 管理、API Key 单向写入不可读、按 Role 绑定默认模型；
- 聊天交互：底部复合输入栏内即时切换模型、思考强度与上下文窗口；
- 协议增强：Thinking 折叠流、工具完整入参/出参展示、审批与后台任务卡片。

纯手写 Combobox、Dialog、Sheet、Popover、Tooltip、Command Palette 的无障碍与键盘焦点管理成本会显著上升。本 TODO 明确下一阶段 WebUI 的**单轨化组件底座方案**。

## 2. 核心架构原则（禁止双轨打架）

采用 **「`--hp-*` 统一 Token（借鉴 DSH 视觉规范）+ Tailwind v4 & shadcn/ui（通用交互骨架）+ Agent 专属高密组件」** 路线，严格避免 CSS Modules 与 Tailwind 双套变量并存：

1. **Token 单一真相源（`--hp-*`）**
   - 保留 Half-Pi 品牌色体系（浅色主强调/链接 `#006AE6`、悬停 `#0057C2`、浅蓝底 `#EEF5FF`；深色 `#66CCFF`），保持亮/暗色全量通过 WCAG AA。
   - 借鉴 DSH（`deepseek-ai/deepseek-harness`）`ui-theme` 的细腻层级设计：字号/行高阶梯、表面层级、边框与阴影层次、滚动条样式、同步主题初始化脚本（消除首屏 FOUC 闪烁）。
   - 在 Tailwind v4 中通过 `@theme inline` 将 shadcn 语义变量（`--background`、`--foreground`、`--card`、`--primary`、`--muted`、`--border`、`--ring` 等）**单向映射**到 `--hp-*`，让所有 shadcn 组件默认呈现 Half-Pi 工作台质感。

2. **通用交互原语全部使用 shadcn/ui（基于 Radix UI / Base UI）**
   - 源码拷入 `web/apps/web-ui/src/components/ui/`，完全归项目自有、便于 AI 与开发者修改。
   - 覆盖组件：`Button`、`Input`、`Textarea`、`Select`、`Combobox`、`Popover`、`Dialog`、`Sheet`、`Tabs`、`Switch`、`DropdownMenu`、`Tooltip`、`Badge`、`Command`。

3. **Agent 专属高密组件独立沉淀**
   - 放置于 `web/apps/web-ui/src/components/agent/`，参考 DSH `ui-primitives` 与 Vercel AI Elements 的结构拆分，统一消费 `--hp-*`：
     - `ReasoningBlock`：Thinking 思考过程流式折叠与耗时展示；
     - `ToolCallCard`：完整入参、流式输出、错误状态与审批确认；
     - `PromptComposer`：复合输入区（模型切换、思考强度、上下文容量指示、附件/快捷命令）；
     - `TerminalLogView` / `DiffPreview`：后台任务日志流与代码变更预览；
     - `WorkbenchDock`：响应式侧栏、主对话区与右侧 Inspector 分栏。

4. **开源协议与合规要求**
   - `deepseek-ai/deepseek-harness` 采用 **MIT License**，与 Half-Pi 的 **AGPL-3.0** 兼容。
   - 若直接复用其任何实质 CSS/组件代码片段，必须在对应文件或仓库 `THIRD_PARTY_NOTICES` 中保留原作者 MIT 版权与许可声明；优先吸收设计比例与结构思想并结合 Half-Pi 契约独立实现。

## 3. 分阶段实施清单

- [x] **Phase 1 — 底座与 Token 桥接**
  - [x] 在 `web/apps/web-ui` 接入 Tailwind v4（`@tailwindcss/vite`）与 shadcn/ui 配置（`components.json`、`cn()` 工具函数）。
  - [x] 完善 `src/tokens/theme.css` 的层级 token（表面、阴影、圆角、滚动条、动画），建立 `@theme inline` 到 shadcn 变量的单向映射。
  - [x] 在 `index.html` 加入轻量的同步主题初始化脚本（CSP `script-src 'self'` 合规外部脚本 `/theme-init.js`），消除浅/深色切换与首屏加载闪烁。

- [x] **Phase 2 — 通用 UI 原语迁移**
  - [x] 引入核心基础组件到 `src/components/ui/`（Button / Input / Textarea / Badge / Dialog / Sheet / Select / Popover / Tabs / Switch / Tooltip / DropdownMenu）。
  - [x] 迁移 `AuthView`、侧栏会话列表与顶部工具栏，验证键盘导航与焦点环（`--hp-focus-ring`）。

- [x] **Phase 3 — Agent 专属组件升级**
  - [x] 实现 `ReasoningBlock`（对接 Thinking 协议流式渲染）。
  - [x] 升级 `ToolCallCard` 与审批卡片（支持完整参数展示、折叠与复制、Diff 高亮）。
  - [x] 升级 `PromptComposer`（集成模型选择器、思考强度与上下文窗口选择器）。

- [x] **Phase 4 — 模型配置中心迁移**（Role 绑定随 `roles.v1` 后续接入）
  - [x] 实现并迁移模型管理页（Provider / Model CRUD、官方预设、上下文档位、连通性测试、API Key 单向写入不回显）。
  - [ ] 实现 Role 默认模型与策略绑定视图（待后端 `roles.v1` 协议落地）。

- [x] **Phase 5 — 清理与验收**
  - [x] 清理 `workbench.css` 中已被组件替代的冗余规则，确保无双套样式残留。
  - [x] 全量通过 `pnpm --dir web typecheck && pnpm --dir web test && pnpm --dir web build`（133 tests，零告警）。
  - [x] 完成桌面端（`1440×900`）/移动端（`390×844`）亮暗双主题真实浏览器抽检与 348 项 WCAG AA 对比度核对。
