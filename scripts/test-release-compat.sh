#!/usr/bin/env bash
set -euo pipefail

archive=${HALF_PI_D5_BASELINE_ARCHIVE:?Set HALF_PI_D5_BASELINE_ARCHIVE to the pinned D5 archive}
e2a_mind=${HALF_PI_E2E_PHASE_E2A_MIND:?Set HALF_PI_E2E_PHASE_E2A_MIND to the independent E2a Mind executable}
if [[ $(uname -s) != Linux || $(uname -m) != x86_64 ]]; then
  echo 'The pinned D5 archive requires Linux amd64.' >&2
  exit 1
fi
if [[ ! -f "$e2a_mind" || ! -x "$e2a_mind" ]]; then
  echo 'HALF_PI_E2E_PHASE_E2A_MIND must name an executable file.' >&2
  exit 1
fi

expected_sha256=26f7d0e76a606b1126316b20967e311bb876b4666223a312aa99d3136c37c12c
actual=$(sha256sum < "$archive")
if [[ ${actual%% *} != "$expected_sha256" ]]; then
  echo "D5 archive SHA-256 mismatch (expected $expected_sha256)." >&2
  exit 1
fi

baseline_dir=$(mktemp -d)
trap 'rm -rf -- "$baseline_dir"' EXIT
tar -xzf "$archive" -C "$baseline_dir" -- face hand mind
for binary in face hand mind; do
  if [[ ! -f "$baseline_dir/$binary" || ! -x "$baseline_dir/$binary" ]]; then
    echo "D5 baseline is missing executable $binary." >&2
    exit 1
  fi
done

export HALF_PI_E2E_PHASE_D_DIR="$baseline_dir"
e2a_mind=$(realpath -- "$e2a_mind")
export HALF_PI_E2E_PHASE_E2A_MIND="$e2a_mind"
unset HALF_PI_E2E_PREBUILT_DIR
go test -race -count=1 -timeout 5m -v ./modules/half-pi-mind/e2e \
  -run '^(TestPhaseED5CompatibilityAndMigration|TestRulesAndReportFollowRealProcessE2E)$'
