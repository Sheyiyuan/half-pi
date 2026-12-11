---
name: half-pi-wiki-sync
description: 维护与重构 Half-Pi Astro/Starlight Wiki 站点（架构手册、渐进式教程、术语表与覆盖矩阵）的写作规范与构建验收流程。
---

# Half-Pi Wiki 维护与同步规范

当重要架构、协议、工具或安全能力落地并稳定后，按本规范同步 `wiki/`（站点源码位于 `wiki/`，基于 Astro + Starlight）。

## 1. 内容分层与权威边界
- **只写已落地、代码与测试可证明的能力**，不把未实现的提案写成现网事实（未实现方向仅可在「当前边界」或演进小节明确标注为后续规划）。
- **架构手册（`wiki/src/content/docs/architecture/`）**：按模块与系统边界组织，供快速回查权威状态、信任边界与状态机。
- **学习教程（`wiki/src/content/docs/tutorial/`）**：问题驱动、渐进演化，不写成 API 手册或文件树导览。
- **术语表（`wiki/src/content/docs/glossary.md`）**：保持术语口径与手册、教程一致。
- **双覆盖矩阵（`wiki/src/content/docs/architecture/coverage.md`）**：确保每个已实现核心子系统同时有教程入口与手册入口。

## 2. 教程章标准结构与样式约定
新增或修订教程章时沿用既有组件类，保持全站视觉统一：
- Frontmatter：`title`、`description`、`sidebar: { order: N, label: "N · 简短标题" }`（已有章节**不改文件名**，避免破坏既有 URL）。
- 阶段标记：`<p class="stage-marker">阶段 N · 一句话主题</p>`
- 承上启下：`<div class="bridge">...</div>`
- 方案对比：`<div class="lenses" style="--cols:3">...<p class="verdict">...</p></div>`
- 互动检查点：每章 1–2 个 `<details class="checkpoint"><summary>检查点：...</summary>...</details>`
- 证据地图：章末附表列出对应的真实源码目录、协议或设计文档。
- **Mermaid 规范**：节点标签含括号/方括号时用双引号包裹（如 `id["Label (Info)"]`），标签内不写 HTML 标签。

## 3. 本地构建、断链检查与预览

```bash
# 首次或依赖变更后安装（若 sharp 原生编译受限可加 --ignore-scripts）
pnpm --dir wiki install --frozen-lockfile

# 静态构建（必须 0 错误）
ASTRO_TELEMETRY_DISABLED=1 ./wiki/node_modules/.bin/astro build --root wiki

# 启动本地预览（默认 http://127.0.0.1:4321/）
cd wiki && ASTRO_TELEMETRY_DISABLED=1 ./node_modules/.bin/astro preview --host 127.0.0.1 --port 4321
```

交付前必须确认：
1. `astro build` 0 警告/0 错误；
2. `wiki/dist/` 内全部相对内部链接无断链；
3. 清理根目录意外生成的 `.pnpm-store/`（如有），不提交 `wiki/dist/` 或 `wiki/.astro/`。
