#!/usr/bin/env bash
# TF-4 and TF-5 install driver.
# MODE=offline runs the fixture tests. It does not install a cluster.
# MODE=live is the orchestrator run. Missing inputs exit non-zero
# before helm, and this script does not start a local cluster.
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
    go run ./spike/tf/cmd/tf-driver
    kubectl --context "${TF_CLUSTER}" --namespace factory rollout status deployment --timeout "${TF_DRAFT_WAIT}"
    ;;
  *)
    printf 'MODE must be offline or live\n' >&2
    exit 2
    ;;
esac
