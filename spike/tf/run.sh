#!/usr/bin/env bash
# TF-4 and TF-5 install driver.
# MODE=offline runs the fixture tests. It does not install a cluster.
# MODE=live is the orchestrator run. Missing inputs, including TF_VALUES,
# exit non-zero before helm, and this script does not start a local cluster.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
mode="${MODE:-offline}"

case "${mode}" in
  offline)
    cd "${root}"
    go test -count=1 -race ./spike/tf/...
    ;;
  live)
    cd "${root}"
    # The driver installs with helm --wait, then waits for the rollout,
    # and only then opens a tree. A wait here would run before the install.
    go run ./spike/tf/cmd/tf-driver
    ;;
  *)
    printf 'MODE must be offline or live\n' >&2
    exit 2
    ;;
esac
