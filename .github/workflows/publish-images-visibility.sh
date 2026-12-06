#!/usr/bin/env bash
# A published org package must be public. GitHub creates it private, and the
# workflow token cannot change visibility. require_public prints the one-time
# settings URL and fails until an org admin sets the package public.
set -euo pipefail

require_public() {
  local org="$1"
  local name="$2"
  local visibility="$3"
  if [[ ! "${org}" =~ ^[A-Za-z0-9][A-Za-z0-9-]+$ ]]; then
    echo "refusing package org" >&2
    return 1
  fi
  if [[ ! "${name}" =~ ^[a-z0-9][a-z0-9.-]+$ ]]; then
    echo "refusing package name" >&2
    return 1
  fi
  if [[ "${visibility}" != "public" ]]; then
    echo "${name} visibility is ${visibility:-empty}; package must be public" >&2
    echo "one-time: set the package public at https://github.com/orgs/${org}/packages/container/package/${name}/settings" >&2
    return 1
  fi
  echo "${name} visibility public"
}

fetch_visibility() {
  local org="$1"
  local name="$2"
  gh api "orgs/${org}/packages/container/${name}" --jq .visibility
}

main() {
  if [[ $# -lt 2 ]]; then
    echo "usage: publish-images-visibility.sh <org> <package>..." >&2
    exit 2
  fi
  local org="$1"
  shift
  local name visibility attempt
  for name in "$@"; do
    visibility=""
    for attempt in 1 2 3 4 5; do
      if visibility="$(fetch_visibility "${org}" "${name}")"; then
        break
      fi
      echo "${name}: visibility read failed (attempt ${attempt})" >&2
      visibility=""
      sleep 2
    done
    require_public "${org}" "${name}" "${visibility}"
  done
}

if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  main "$@"
fi
