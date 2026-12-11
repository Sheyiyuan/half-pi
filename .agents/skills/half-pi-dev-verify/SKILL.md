---
name: half-pi-dev-verify
description: 运行 Half-Pi 全量 Go/Web 回归测试、启动本地全栈联调环境（Mind + 原生沙箱 Hand + Docker Hand + WebUI）与核验模型目录的操作手册。
---

# Half-Pi 本地联调与回归验证手册

## 1. 全量自动化回归

```bash
# 1) Go 全部 5 个模块（必须带 -race）
make test

# 单独验证某个模块
cd modules/half-pi-core && go test -race -count=1 ./...
cd modules/gateway-core && go test -race -count=1 ./...
cd modules/half-pi-mind && go test -race -count=1 ./...
cd modules/half-pi-face && go test -race -count=1 ./...
cd modules/half-pi-hand && go test -race -count=1 ./...

# 2) Web SDK 与 WebUI SPA
pnpm --dir web typecheck && pnpm --dir web test && pnpm --dir web build

# 3) 编译三端二进制到 bin/
make build
```

## 2. 一键启动本地全栈联调环境

使用 [scripts/dev-live.sh](../../../scripts/dev-live.sh)（或 `make dev-live`）启动 Mind + 宿主机原生 OS 沙箱 Hand + 可选 Docker Hand + WebUI Vite 代理：

```bash
# 首次使用可参考模板生成本地配置（scripts/.env 已被 .gitignore 忽略）
cp scripts/.env.example scripts/.env

# 默认启动（按需自动编译缺失二进制）
make dev-live

# 强制重新编译三端二进制与 Docker 静态 Hand
make dev-live ARGS="--rebuild"

# 跳过 Docker Hand，仅启 Mind + host-sandbox-hand + WebUI
make dev-live ARGS="--no-docker"
```

- 默认 WebUI 代理地址：`http://127.0.0.1:5173/`（代理 `/api/v1` 至 Mind HTTPS，免自签证书弹窗）。
- 临时凭据与日志位于 `HALF_PI_LIVE_DIR`（默认 `/tmp/half-pi-live`，权限 `0700`）。
- 按 `Ctrl+C` 自动清理 WebUI、Host Hand、Docker 容器与 Mind 进程。

## 3. 模型目录与兼容性脚本

```bash
# 检查内置模型目录是否漂移
make check-model-catalog

# 同步模型目录
make update-model-catalog

# 发布兼容性与 Super-agent Docker 试点脚本
make test-release-compat
make test-super-agent-pilot-docker
```

## 4. 常见排查提示
- **`go.work` 依赖冲突**（如 `grpc` 与 `golang.org/x/net` 不兼容）：先查 `go mod graph | grep golang.org/x/net` 定位拉高版本的上游模块，升级对应依赖时保持 `go.work` 为 `go 1.25.0` 且 `half-pi-core/go.mod` 不引入新依赖。
- **Hand 沙箱验证**：在 `host-sandbox-hand` 验证 Linux `bwrap` / macOS Seatbelt 生效，以及 `sandbox_escalate: true` 是否强制弹出人工审批卡。
