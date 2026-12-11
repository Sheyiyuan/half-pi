#!/usr/bin/env bash
# 本地全栈体验/联调环境一键启动脚本（Mind + 宿主机原生沙箱 Hand + Docker Hand + WebUI Face）
# 用法：
#   bash scripts/dev-live.sh [--rebuild] [--no-docker] [--env-file <path>]
# 默认会自动加载 scripts/.env（可参考 scripts/.env.example；已被 .gitignore 忽略）。
# 已导出的同名环境变量优先级高于 .env 文件中的默认值。
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd -- "$SCRIPT_DIR/.." && pwd)"
ENV_FILE="${HALF_PI_DEV_ENV_FILE:-$SCRIPT_DIR/.env}"

REBUILD=0
NO_DOCKER=0
MIND_PID=""
HOST_HAND_PID=""
WEB_PID=""

usage() {
  cat <<'EOF'
用法: bash scripts/dev-live.sh [选项]

选项:
  --env-file <path>  指定环境变量文件（默认 scripts/.env）
  --rebuild          强制重新编译 bin/half-pi-mind、bin/half-pi-hand 与 Docker 用静态 half-pi-hand
  --no-docker        跳过 Docker Hand，仅启动 Mind + 宿主机原生 Hand + WebUI Face
  -h, --help         显示本帮助
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --env-file)
      [[ $# -ge 2 ]] || { echo "--env-file 需要路径参数" >&2; exit 1; }
      ENV_FILE="$2"
      shift 2
      ;;
    --rebuild)
      REBUILD=1
      shift
      ;;
    --no-docker)
      NO_DOCKER=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "未知参数: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

# 加载 .env 文件：仅当对应变量在当前环境中未设置时才赋值（环境变量优先）
load_env_file() {
  local file="$1"
  [[ -f "$file" ]] || return 0
  local line key val
  while IFS= read -r line || [[ -n "$line" ]]; do
    line="${line%$'\r'}"
    [[ -z "$line" || "$line" =~ ^[[:space:]]*# ]] && continue
    [[ "$line" == *"="* ]] || continue
    key="${line%%=*}"
    val="${line#*=}"
    key="${key#"${key%%[![:space:]]*}"}"
    key="${key%"${key##*[![:space:]]}"}"
    [[ "$key" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] || continue
    if [[ -n "${!key+x}" ]]; then
      continue
    fi
    if [[ "$val" =~ ^\"(.*)\"$ ]]; then
      val="${BASH_REMATCH[1]}"
      val="${val//\$HOME/$HOME}"
    elif [[ "$val" =~ ^\'(.*)\'$ ]]; then
      val="${BASH_REMATCH[1]}"
    fi
    printf -v "$key" '%s' "$val"
  done <"$file"
}

load_env_file "$ENV_FILE"

LIVE_DIR="${HALF_PI_LIVE_DIR:-/tmp/half-pi-live}"
CA_FILE="${HALF_PI_CA_FILE:-$HOME/.half-pi/run/gateway-ca.pem}"
WEB_PORT="${HALF_PI_WEB_PORT:-5173}"
MIND_FACE_URL="${HALF_PI_MIND_FACE_URL:-https://127.0.0.1:15707}"
MIND_HAND_URL="${HALF_PI_MIND_HAND_URL:-grpcs://127.0.0.1:15708}"

HOST_HAND_LABEL="${HALF_PI_HOST_HAND_LABEL:-host-sandbox-hand}"
DOCKER_HAND_LABEL="${HALF_PI_DOCKER_HAND_LABEL:-docker-hand}"
CONTAINER_NAME="${HALF_PI_DOCKER_HAND_CONTAINER:-half-pi-hand-docker}"
HAND_IMAGE="${HALF_PI_DOCKER_HAND_IMAGE:-half-pi-hand-dev:alpine3.21}"

RUST_HAND_LABEL="${HALF_PI_RUST_HAND_LABEL:-rust-typst-hand}"
RUST_CONTAINER_NAME="${HALF_PI_RUST_HAND_CONTAINER:-half-pi-hand-rust-typst}"
RUST_IMAGE="${HALF_PI_RUST_HAND_IMAGE:-half-pi-hand-rust-typst:alpine3.21}"
RUST_HAND_MOUNT="${HALF_PI_RUST_HAND_MOUNT:-$HOME/Downloads}"

FACE_LABEL="${HALF_PI_FACE_LABEL:-web-operator}"
FACE_SCOPES="${HALF_PI_FACE_SCOPES:-face:chat,face:sessions:read,face:sessions:write,face:runs:read,face:runs:cancel,face:runs:output,face:approve,face:hands:read,face:hands:manage,face:secrets:manage,face:tasks:read,face:tasks:cancel,face:paths:complete,face:skills:use,face:rules:manage,face:models:manage}"
HAND_GOTOOLCHAIN="${HALF_PI_HAND_GOTOOLCHAIN:-}"

mkdir -p "$LIVE_DIR"
chmod 700 "$LIVE_DIR"
mkdir -p "$LIVE_DIR/docker-workspace" "$LIVE_DIR/host-sandbox-workspace"

USE_DOCKER=0
if [[ "$NO_DOCKER" -eq 0 ]]; then
  if command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1; then
    USE_DOCKER=1
  else
    echo "提示：未检测到可用 Docker daemon，将跳过 Docker Hand（仅启动宿主机原生 Hand）。"
  fi
fi

cleanup() {
  echo ""
  echo "正在停止 WebUI、Host Hand、Docker Hand 和 Mind..."
  if [[ -n "$WEB_PID" ]] && kill -0 "$WEB_PID" 2>/dev/null; then
    kill "$WEB_PID" 2>/dev/null || true
    wait "$WEB_PID" 2>/dev/null || true
  fi
  if [[ -n "$HOST_HAND_PID" ]] && kill -0 "$HOST_HAND_PID" 2>/dev/null; then
    kill "$HOST_HAND_PID" 2>/dev/null || true
    wait "$HOST_HAND_PID" 2>/dev/null || true
  fi
  if [[ "$USE_DOCKER" -eq 1 ]]; then
    docker rm -f "$CONTAINER_NAME" "$RUST_CONTAINER_NAME" >/dev/null 2>&1 || true
  fi
  if [[ -n "$MIND_PID" ]] && kill -0 "$MIND_PID" 2>/dev/null; then
    kill "$MIND_PID" 2>/dev/null || true
    wait "$MIND_PID" 2>/dev/null || true
  fi
  echo "已全部停止。"
}
trap cleanup EXIT INT TERM

# 0. 确保本机二进制、静态 Linux Hand 二进制与测试凭据就绪（重启 /tmp 清空后自动重建）
if [[ "$REBUILD" -eq 1 || ! -x "$REPO/bin/half-pi-mind" || ! -x "$REPO/bin/half-pi-hand" ]]; then
  echo "[0/4] 编译本机 half-pi-mind / half-pi-hand / half-pi-face..."
  make -C "$REPO" build
fi

if [[ "$USE_DOCKER" -eq 1 ]] && [[ "$REBUILD" -eq 1 || ! -x "$LIVE_DIR/half-pi-hand-linux-amd64" ]]; then
  echo "[0/4] 编译静态 Linux amd64 half-pi-hand（供 Docker Hand 使用）..."
  (
    cd "$REPO/modules/half-pi-hand"
    if [[ -n "$HAND_GOTOOLCHAIN" ]]; then
      GOTOOLCHAIN="$HAND_GOTOOLCHAIN" CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
        go build -o "$LIVE_DIR/half-pi-hand-linux-amd64" ./cmd/half-pi-hand/
    else
      CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
        go build -o "$LIVE_DIR/half-pi-hand-linux-amd64" ./cmd/half-pi-hand/
    fi
  )
fi

if [[ "$USE_DOCKER" -eq 1 && ! -s "$LIVE_DIR/docker-hand.toml" ]]; then
  "$REPO/bin/half-pi-mind" hand remove --label "$DOCKER_HAND_LABEL" --yes >/dev/null 2>&1 || true
  "$REPO/bin/half-pi-mind" hand add "$DOCKER_HAND_LABEL" --format toml >"$LIVE_DIR/docker-hand.toml.tmp"
  printf 'work_dir = "/workspace"\n' >>"$LIVE_DIR/docker-hand.toml.tmp"
  chmod 600 "$LIVE_DIR/docker-hand.toml.tmp"
  mv "$LIVE_DIR/docker-hand.toml.tmp" "$LIVE_DIR/docker-hand.toml"
fi

if [[ "$USE_DOCKER" -eq 1 && ! -s "$LIVE_DIR/rust-typst-hand.toml" ]]; then
  "$REPO/bin/half-pi-mind" hand remove --label "$RUST_HAND_LABEL" --yes >/dev/null 2>&1 || true
  "$REPO/bin/half-pi-mind" hand add "$RUST_HAND_LABEL" --format toml >"$LIVE_DIR/rust-typst-hand.toml.tmp"
  printf 'work_dir = "/home"\n' >>"$LIVE_DIR/rust-typst-hand.toml.tmp"
  chmod 600 "$LIVE_DIR/rust-typst-hand.toml.tmp"
  mv "$LIVE_DIR/rust-typst-hand.toml.tmp" "$LIVE_DIR/rust-typst-hand.toml"
fi

if [[ ! -s "$LIVE_DIR/host-sandbox-hand.toml" ]]; then
  "$REPO/bin/half-pi-mind" hand remove --label "$HOST_HAND_LABEL" --yes >/dev/null 2>&1 || true
  "$REPO/bin/half-pi-mind" hand add "$HOST_HAND_LABEL" --format toml >"$LIVE_DIR/host-sandbox-hand.toml.tmp"
  printf 'work_dir = "%s"\n' "$LIVE_DIR/host-sandbox-workspace" >>"$LIVE_DIR/host-sandbox-hand.toml.tmp"
  chmod 600 "$LIVE_DIR/host-sandbox-hand.toml.tmp"
  mv "$LIVE_DIR/host-sandbox-hand.toml.tmp" "$LIVE_DIR/host-sandbox-hand.toml"
fi

if [[ ! -s "$LIVE_DIR/face-web-operator.toml" ]]; then
  "$REPO/bin/half-pi-mind" face remove --label "$FACE_LABEL" --yes >/dev/null 2>&1 || true
  "$REPO/bin/half-pi-mind" face add "$FACE_LABEL" --scopes "$FACE_SCOPES" --format toml >"$LIVE_DIR/face-web-operator.toml.tmp"
  chmod 600 "$LIVE_DIR/face-web-operator.toml.tmp"
  mv "$LIVE_DIR/face-web-operator.toml.tmp" "$LIVE_DIR/face-web-operator.toml"
fi

# 1. 可选：从 stdio 读入 API Key（交互终端下静默不回显；直接回车可跳过，启动后在 WebUI「模型配置」中直接配置）
API_KEY="${LLM_DEEPSEEK_API_KEY:-}"
if [[ -z "$API_KEY" ]]; then
  if [[ -t 0 ]]; then
    read -r -s -p "请输入 DeepSeek API Key (输入不回显；直接回车跳过并在 WebUI 中配置): " API_KEY
    echo ""
  else
    IFS= read -r API_KEY || true
  fi
fi
API_KEY="${API_KEY//$'\r'/}"

# 2. 启动本机 Mind（API Key 仅注入 Mind 子进程环境，随后立即清除父进程变量）
echo "[1/4] 启动本机 half-pi-mind..."
(
  if [[ -n "$API_KEY" ]]; then
    export LLM_DEEPSEEK_API_KEY="$API_KEY"
  fi
  exec "$REPO/bin/half-pi-mind"
) >"$LIVE_DIR/mind.log" 2>&1 &
MIND_PID=$!
unset API_KEY

ready=0
for _ in $(seq 1 40); do
  if ! kill -0 "$MIND_PID" 2>/dev/null; then
    echo "Mind 启动失败，日志如下：" >&2
    cat "$LIVE_DIR/mind.log" >&2
    exit 1
  fi
  if [[ -f "$CA_FILE" ]] && "$REPO/bin/half-pi-mind" ready --ca-file "$CA_FILE" >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 0.25
done
if [[ "$ready" -ne 1 ]]; then
  echo "等待 Mind 就绪超时，日志如下：" >&2
  cat "$LIVE_DIR/mind.log" >&2
  exit 1
fi
echo "      Mind 已就绪：$MIND_FACE_URL (Face) / $MIND_HAND_URL (Hand)"
"$REPO/bin/half-pi-mind" face update --label "$FACE_LABEL" --scopes "$FACE_SCOPES" >/dev/null 2>&1 || true

# 3. 启动宿主机原生沙箱 Hand（Linux bwrap / macOS Seatbelt）
echo "[2/4] 启动宿主机原生 Hand ($HOST_HAND_LABEL, work_dir=$LIVE_DIR/host-sandbox-workspace)..."
(
  cd "$LIVE_DIR/host-sandbox-workspace"
  exec "$REPO/bin/half-pi-hand" \
    --config "$LIVE_DIR/host-sandbox-hand.toml" \
    --server "$MIND_HAND_URL" \
    --ca-file "$CA_FILE"
) >"$LIVE_DIR/host-sandbox-hand.log" 2>&1 &
HOST_HAND_PID=$!

host_hand_ok=0
for _ in $(seq 1 40); do
  if ! kill -0 "$HOST_HAND_PID" 2>/dev/null; then
    echo "警告：$HOST_HAND_LABEL 启动失败，日志如下：" >&2
    cat "$LIVE_DIR/host-sandbox-hand.log" >&2
    break
  fi
  if "$REPO/bin/half-pi-mind" peers 2>/dev/null | grep -q "$HOST_HAND_LABEL"; then
    host_hand_ok=1
    break
  fi
  sleep 0.25
done
if [[ "$host_hand_ok" -eq 1 ]]; then
  echo "      宿主机 Hand ($HOST_HAND_LABEL) 已连接至 Mind（OS 沙箱已就绪）！"
else
  echo "警告：$HOST_HAND_LABEL 尚未出现在 peers 中，请检查 $LIVE_DIR/host-sandbox-hand.log" >&2
fi

# 4. 可选：启动 Docker 容器 Hand
RUST_HAND_STARTED=0
if [[ "$USE_DOCKER" -eq 1 ]]; then
  if ! docker image inspect "$HAND_IMAGE" >/dev/null 2>&1; then
    echo "[3/4] 构建本地 Docker Hand 镜像 $HAND_IMAGE (Python3 + Node.js + Git + Bash + bubblewrap)..."
    docker build -t "$HAND_IMAGE" - <<'DOCKERFILE' >/dev/null
FROM mirror.gcr.io/library/alpine:3.21
RUN apk add --no-cache python3 py3-pip nodejs npm bash git curl jq bubblewrap
DOCKERFILE
  fi
  echo "[3/4] 启动 Docker 容器 $CONTAINER_NAME ($DOCKER_HAND_LABEL, $HAND_IMAGE, bwrap)..."
  docker rm -f "$CONTAINER_NAME" >/dev/null 2>&1 || true
  docker run -d --rm \
    --name "$CONTAINER_NAME" \
    --network host \
    --cap-add SYS_ADMIN \
    --security-opt seccomp=unconfined \
    --security-opt apparmor=unconfined \
    --security-opt systempaths=unconfined \
    -v "$LIVE_DIR/half-pi-hand-linux-amd64:/usr/local/bin/half-pi-hand:ro" \
    -v "$LIVE_DIR/docker-hand.toml:/mnt/hand.toml:ro" \
    -v "$CA_FILE:/etc/half-pi/gateway-ca.pem:ro" \
    -v "$LIVE_DIR/docker-workspace:/workspace" \
    "$HAND_IMAGE" \
    sh -c "cp /mnt/hand.toml /tmp/hand.toml && chmod 600 /tmp/hand.toml && exec /usr/local/bin/half-pi-hand --config /tmp/hand.toml --server '$MIND_HAND_URL' --ca-file /etc/half-pi/gateway-ca.pem" >/dev/null

  hand_ok=0
  for _ in $(seq 1 40); do
    if "$REPO/bin/half-pi-mind" peers 2>/dev/null | grep -q "$DOCKER_HAND_LABEL"; then
      hand_ok=1
      break
    fi
    sleep 0.25
  done
  if [[ "$hand_ok" -ne 1 ]]; then
    echo "警告：$DOCKER_HAND_LABEL 尚未出现在 peers 中，请检查 docker logs $CONTAINER_NAME" >&2
  else
    echo "      Docker Hand ($DOCKER_HAND_LABEL) 已连接至 Mind！"
  fi

  # 4b. 若本地存在 rust-typst 镜像，同时启动第二个 Docker Hand
  if docker image inspect "$RUST_IMAGE" >/dev/null 2>&1 && [[ -d "$RUST_HAND_MOUNT" ]]; then
    echo "[3b/4] 启动 Docker 容器 $RUST_CONTAINER_NAME ($RUST_HAND_LABEL, $RUST_IMAGE, bwrap)..."
    docker rm -f "$RUST_CONTAINER_NAME" >/dev/null 2>&1 || true
    docker run -d --rm \
      --name "$RUST_CONTAINER_NAME" \
      --network host \
      --cap-add SYS_ADMIN \
      --security-opt seccomp=unconfined \
      --security-opt apparmor=unconfined \
      --security-opt systempaths=unconfined \
      -v "$LIVE_DIR/half-pi-hand-linux-amd64:/usr/local/bin/half-pi-hand:ro" \
      -v "$LIVE_DIR/rust-typst-hand.toml:/mnt/hand.toml:ro" \
      -v "$CA_FILE:/etc/half-pi/gateway-ca.pem:ro" \
      -v "$RUST_HAND_MOUNT:/home/Downloads" \
      "$RUST_IMAGE" \
      sh -c "cp /mnt/hand.toml /tmp/hand.toml && chmod 600 /tmp/hand.toml && exec /usr/local/bin/half-pi-hand --config /tmp/hand.toml --server '$MIND_HAND_URL' --ca-file /etc/half-pi/gateway-ca.pem" >/dev/null
    rust_ok=0
    for _ in $(seq 1 40); do
      if "$REPO/bin/half-pi-mind" peers 2>/dev/null | grep -q "$RUST_HAND_LABEL"; then
        rust_ok=1
        break
      fi
      sleep 0.25
    done
    if [[ "$rust_ok" -ne 1 ]]; then
      echo "警告：$RUST_HAND_LABEL 尚未出现在 peers 中，请检查 docker logs $RUST_CONTAINER_NAME" >&2
    else
      RUST_HAND_STARTED=1
      echo "      Docker Hand ($RUST_HAND_LABEL) 已连接至 Mind！"
    fi
  fi
fi

# 5. 启动本地 WebUI Face（代理 /api/v1 到 Mind，浏览器访问免自签证书警告）
echo "[4/4] 启动 WebUI Face (http://127.0.0.1:$WEB_PORT)..."
VITE_MIND_PROXY_TARGET="$MIND_FACE_URL" \
  pnpm --dir "$REPO/web" --filter @half-pi/web-ui exec vite --host 127.0.0.1 --port "$WEB_PORT" --strictPort \
  >"$LIVE_DIR/web.log" 2>&1 &
WEB_PID=$!

for _ in $(seq 1 30); do
  if ! kill -0 "$WEB_PID" 2>/dev/null; then
    echo "WebUI 启动失败，日志如下：" >&2
    cat "$LIVE_DIR/web.log" >&2
    exit 1
  fi
  if grep -q "127.0.0.1:$WEB_PORT" "$LIVE_DIR/web.log" 2>/dev/null; then
    break
  fi
  sleep 0.2
done

FACE_TOKEN=$(awk -F'"' '/^token = / {print $2}' "$LIVE_DIR/face-web-operator.toml")

echo ""
echo "================================================================"
echo " Half-Pi 体验环境已全部启动！（按 Ctrl+C 一键停止所有组件）"
echo "================================================================"
echo " WebUI 地址（推荐，免自签证书弹窗）: http://127.0.0.1:$WEB_PORT/"
echo " Mind 同源直连地址（若已挂载 web_dir）: $MIND_FACE_URL/"
echo "----------------------------------------------------------------"
echo " Face 登录凭据（单 Token 多端并发，含 operator + approve + models + hands:manage + secrets:manage）："
echo "   Server URL : http://127.0.0.1:$WEB_PORT  (默认已预填)"
echo "   Token      : $FACE_TOKEN"
echo "----------------------------------------------------------------"
echo " 已启用的 Hand 节点（均开启 OS 沙箱）："
echo "   1. $HOST_HAND_LABEL  -> $LIVE_DIR/host-sandbox-workspace (宿主机原生 OS 沙箱)"
if [[ "$USE_DOCKER" -eq 1 ]]; then
  echo "   2. $DOCKER_HAND_LABEL        -> /workspace (容器 $CONTAINER_NAME, bwrap)"
  if [[ "$RUST_HAND_STARTED" -eq 1 ]]; then
    echo "   3. $RUST_HAND_LABEL    -> /home (容器 $RUST_CONTAINER_NAME, bwrap)"
  fi
fi
echo "================================================================"

wait "$MIND_PID" "$WEB_PID"
