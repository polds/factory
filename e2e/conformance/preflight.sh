#!/usr/bin/env bash
# Preflight for the conformance live run.
# Usage: e2e/conformance/preflight.sh offline|preflight|live
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${root}"

mode="${1:-}"
case "${mode}" in
  offline | preflight | live | chain | publish) ;;
  *)
    echo "usage: e2e/conformance/preflight.sh offline|preflight|live|chain|publish" >&2
    exit 2
    ;;
esac

bin="$(mktemp)"
trap 'rm -f "${bin}"' EXIT
go build -o "${bin}" ./e2e/conformance/cmd/conform
exec "${bin}" "${mode}"
