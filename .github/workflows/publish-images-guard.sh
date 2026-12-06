#!/usr/bin/env bash
# Refuse an empty publish tag, "latest", or any tag that is not a 40-hex pin.
set -euo pipefail

if [[ $# -ne 1 ]]; then
  echo "usage: publish-images-guard.sh <tag>" >&2
  exit 2
fi

tag="$1"
if [[ -z "${tag}" || "${tag}" == "latest" ]]; then
  echo "refusing publish tag: empty or latest" >&2
  exit 1
fi
if [[ ! "${tag}" =~ ^[0-9a-f]{40}$ ]]; then
  echo "refusing publish tag: not a 40-hex pin" >&2
  exit 1
fi
echo "publish tag pin ${tag}"
