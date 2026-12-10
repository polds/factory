#!/usr/bin/env bash
# A published user package must be public. GitHub creates it private, and the
# workflow token cannot change visibility. require_public prints the one-time
# settings URL and fails until the user sets the package public.
# polds is a user account, so the packages API is users/<owner>/packages.
set -euo pipefail

require_public() {
  local owner="$1"
  local name="$2"
  local visibility="$3"
  if [[ ! "${owner}" =~ ^[A-Za-z0-9][A-Za-z0-9-]+$ ]]; then
    echo "refusing package owner" >&2
    return 1
  fi
  if [[ ! "${name}" =~ ^[a-z0-9][a-z0-9.-]+$ ]]; then
    echo "refusing package name" >&2
    return 1
  fi
  if [[ "${visibility}" != "public" ]]; then
    echo "${name} visibility is ${visibility:-empty}; package must be public" >&2
    echo "one-time: set the package public at https://github.com/users/${owner}/packages/container/${name}/settings" >&2
    return 1
  fi
  echo "${name} visibility public"
}

fetch_visibility() {
  local owner="$1"
  local name="$2"
  gh api "users/${owner}/packages/container/${name}" --jq .visibility
}

main() {
  if [[ $# -lt 2 ]]; then
    echo "usage: publish-images-visibility.sh <owner> <package>..." >&2
    exit 2
  fi
  local attempts="${VISIBILITY_ATTEMPTS:-5}"
  local pause="${VISIBILITY_RETRY_SLEEP:-2}"
  if [[ ! "${attempts}" =~ ^[0-9]+$ || ! "${pause}" =~ ^[0-9]+$ ]]; then
    echo "refusing visibility retry settings" >&2
    exit 1
  fi
  local owner="$1"
  shift
  local name visibility attempt
  for name in "$@"; do
    visibility=""
    attempt=1
    while [[ "${attempt}" -le "${attempts}" ]]; do
      if visibility="$(fetch_visibility "${owner}" "${name}")"; then
        break
      fi
      echo "${name}: visibility read failed (attempt ${attempt})" >&2
      visibility=""
      if [[ "${attempt}" -lt "${attempts}" ]]; then
        sleep "${pause}"
      fi
      attempt=$((attempt + 1))
    done
    require_public "${owner}" "${name}" "${visibility}"
  done
}

if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  main "$@"
fi
