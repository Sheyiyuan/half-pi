# 通信协议与 TLS 部署

Mind 的 `[server].enabled` 控制两个网络端点。Face 使用 `[server].port`，默认 `15707`。Hand 使用 `[server].hand_grpc_port`，默认 `15708`。`half-pi-mind status` 显示 `face_url` 和 `hand_url`。两个端点都使用 TLS。

## Hand

Hand 主动连接 Mind 的 `grpcs://主机:端口`，通过一条双向流注册、接收派发与取消，回传任务状态、日志和执行结果。Protobuf 契约及 Go 绑定保存在 `modules/gateway-core/handgrpc`。动态工具参数和 schema 使用该契约中的 JSON 字节字段，对参数的冻结、校验和审批摘要仍由执行链路处理。重连时 Mind 重新对账持久任务。Hand 进程重启将遗留的未完成后台任务收束为 `lost`。

Hand 配置信息使用 `[server].url`、`token`、`application_key` 和可选 `ca_file`。命令行可以用 `--server` 和 `--ca-file` 覆盖地址与 CA。

## Face

Face 使用 `https://主机:端口`。Mind 在 `/api/v1/openapi.json` 发布 OpenAPI 文档。客户端先为 `GET /api/v1/events` 提供 HTTP Basic 凭据。用户名为 Face label，口令为 `token.application_key`。Mind 在响应头 `Half-Pi-Session-ID` 及首条 `registered` 事件返回连接 ID。调用方携带同一组凭据和连接 ID 向 OpenAPI 中的对应路径发送 JSON POST。`202` 表示命令进入连接队列，操作的接纳、拒绝和结果经 SSE 返回。

SSE 的 `event` 是消息类型，`data` 是对应的 JSON 业务载荷。重连后重新订阅并读快照，通过 Chat 回执、聊天流快照或报告游标恢复。Face 的连接序号只在当前连接内有效。TUI、Headless JSONL 和 `report-follow` 共用同一 HTTPS 客户端。

Face 配置使用 `[server].url`、`token`、`application_key` 和可选 `tls_ca_file`。命令行可以用 `--server` 和 `--tls-ca-file` 覆盖地址与 CA。

## Docker Compose 本机演示

仓库自带的 Compose 配置将 Face HTTPS 和 Hand gRPC 发布到宿主的 `127.0.0.1`。通过 `HALF_PI_FACE_PORT` 和 `HALF_PI_HAND_PORT` 可修改宿主端口，容器内仍使用 `15707` 和 `15708`。Mind 数据卷持久保存配置、会话、凭据和演示证书。如果卷内已有模型密钥，启动时可省略环境变量。

```bash
LLM_DEEPSEEK_API_KEY='<key>' docker compose up --build --wait
umask 077
mkdir -p "$HOME/.half-pi/compose"
docker compose cp mind:/home/half-pi/.half-pi/run/gateway-ca.pem "$HOME/.half-pi/compose/gateway-ca.pem"
docker compose exec -T mind half-pi-mind hand add compose-hand --format toml > "$HOME/.half-pi/compose/hand.toml"
docker compose exec -T mind half-pi-mind face add compose-face --profile operator --format toml > "$HOME/.half-pi/compose/face.toml"
```

在宿主运行 Hand 和 Face，使用刚导出的公开证书验证 Mind。

```bash
half-pi-hand --config "$HOME/.half-pi/compose/hand.toml" \
  --server grpcs://127.0.0.1:15708 --ca-file "$HOME/.half-pi/compose/gateway-ca.pem"
half-pi-face --config "$HOME/.half-pi/compose/face.toml" \
  --server https://127.0.0.1:15707 --tls-ca-file "$HOME/.half-pi/compose/gateway-ca.pem"
```

Compose 健康检查通过 `half-pi-mind ready` 验证 TLS 后访问 Face OpenAPI，并查询 Hand 的标准 gRPC 健康服务。跨设备部署应按下文配置受信证书和监听地址。Linux 上的 `python3 scripts/test-compose-gateway.py` 使用临时 Compose 项目和自动分配的端口验证真实 Face、Hand，以及重建容器后的证书和会话恢复。

## TLS 与发布

默认回环部署会在 Mind 运行目录生成并保留 `gateway-ca.pem`，同机客户端用它验证 Mind。远程部署在 Mind 配置 `tls_cert_file` 和 `tls_key_file`，证书的名称必须与客户端配置地址一致。若证书由私有 CA 签发，再把 CA 文件放到 Hand 和 Face，按各自配置指定路径。

1. 暂停新调用，等待在途前台 run 和后台任务收束。记录待核对的 run 和 task ID，备份配置、Mind 数据和 Hand 任务目录。
2. 同一维护窗口部署新版 Mind、Hand 和 Face，更新端口、URL 和证书配置。Mind 启动后，逐台确认 Hand 注册和工具目录，再检查 Face 会话与报告查询、一次经审批的远程调用及历史任务读取。
3. 验收通过后恢复调度。回退时先暂停派发，再一并切回上一整套二进制与配置。保留已经提交的数据，超时或中断的写入先查原 run 或 task，再决定是否重试。

Work 永久取消会迁移 Mind 数据库。回退到尚不支持永久取消的 Mind 时，用升级前的数据库备份副本启动，并单独保留升级后的数据库以供对账。重新上线后按原 run、task 和 Work ID 核对回退窗口内的结果。

`report-follow` 的检查点绑定配置中的服务 URL。HTTPS 切换时可保留原检查点并使用一个新文件。采用新文件会从服务端保留的报告开始读取，消费者可以按 `report_id` 去重。
