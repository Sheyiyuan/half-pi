#!/usr/bin/env bash
set -euo pipefail

if [[ $(uname -s) != Linux ]]; then
  echo 'The two-Hand pilot uses host networking on Linux Docker.' >&2
  exit 1
fi

image=${HALF_PI_PILOT_DOCKER_IMAGE:-alpine:3.21}
docker image inspect --format '{{.Id}}' -- "$image" >/dev/null

pilot_bin=$(mktemp -d)
export HALF_PI_PILOT_DOCKER_RUN_ID="${pilot_bin##*/}"
cleanup() {
  local container
  while IFS= read -r container; do
    docker rm --force "$container" >/dev/null 2>&1 || true
  done < <(docker ps --all --quiet --filter "label=dev.half-pi.pilot-run=$HALF_PI_PILOT_DOCKER_RUN_ID")
  rm -rf -- "$pilot_bin"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
go build -race -o "$pilot_bin/mind" ./modules/half-pi-mind/cmd/half-pi-mind
go build -race -o "$pilot_bin/face" ./modules/half-pi-face/cmd/half-pi-face
CGO_ENABLED=0 go build -o "$pilot_bin/hand" ./modules/half-pi-hand/cmd/half-pi-hand
go test -race -c -o "$pilot_bin/pilot.test" ./modules/half-pi-mind/e2e

export HALF_PI_E2E_PREBUILT_DIR="$pilot_bin"
export HALF_PI_PILOT_DOCKER_IMAGE="$image"
pilot=("$pilot_bin/pilot.test" -test.v -test.timeout=6m -test.run '^TestDelegationPilotComparisonRealProcessE2E$')
if [[ ${HALF_PI_PILOT_DEEPSEEK:-0} == 1 && -t 0 ]]; then
  (
    set +x
    IFS= read -rs -p 'DeepSeek API key: ' pilot_key
    printf '\n' >&2
    printf '%s\n' "$pilot_key"
  ) | "${pilot[@]}"
else
  "${pilot[@]}"
fi
