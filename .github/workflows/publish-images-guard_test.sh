#!/usr/bin/env bash
# Dry-run of the image publish tag guard. Empty and latest are refused.
# A 40-hex pin is accepted. The workflow does not publish latest, does not
# publish the scanner runner, and is not workflow_dispatch.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
guard="${root}/.github/workflows/publish-images-guard.sh"
workflow="${root}/.github/workflows/publish-images.yml"
values="${root}/deploy/helm/factory/values.yaml"

refuse() {
  local label="$1"
  local tag="$2"
  local err
  err="$(mktemp)"
  if "${guard}" "${tag}" >"${err}" 2>&1; then
    echo "${label}: guard accepted the tag" >&2
    cat "${err}" >&2
    rm -f "${err}"
    exit 1
  fi
  if ! grep -q "refusing publish tag" "${err}"; then
    echo "${label}: unexpected refusal" >&2
    cat "${err}" >&2
    rm -f "${err}"
    exit 1
  fi
  echo "${label}: refused"
  rm -f "${err}"
}

refuse "empty tag" ""
refuse "latest tag" "latest"
refuse "branch name" "main"
refuse "short sha" "abcdef0"

pin="0123456789abcdef0123456789abcdef01234567"
if ! "${guard}" "${pin}" | grep -q "publish tag pin ${pin}"; then
  echo "pin: guard rejected a 40-hex tag" >&2
  exit 1
fi
echo "pin: accepted"

if grep -q 'workflow_dispatch' "${workflow}"; then
  echo "workflow_dispatch is present" >&2
  exit 1
fi
if grep -E ':latest|tags:.*latest' "${workflow}"; then
  echo "workflow publishes latest" >&2
  exit 1
fi
if grep -q 'scanner-runner' "${workflow}"; then
  echo "workflow publishes scanner-runner" >&2
  exit 1
fi

image=""
for image in factoryd factory-operator oz-agent-worker; do
  if ! grep -q "repository: ${image}" "${values}"; then
    echo "chart is missing repository ${image}" >&2
    exit 1
  fi
  if ! grep -q "image: ${image}" "${workflow}"; then
    echo "workflow is missing image ${image}" >&2
    exit 1
  fi
done

if ! grep -q 'registry: ghcr.io/polds' "${values}"; then
  echo "chart registry is not ghcr.io/polds" >&2
  exit 1
fi
if grep -q 'ghcr.io/acme' "${values}"; then
  echo "chart values still name ghcr.io/acme" >&2
  exit 1
fi

# shellcheck source=.github/workflows/publish-images-visibility.sh
source "${root}/.github/workflows/publish-images-visibility.sh"
if ! require_public "polds" "factoryd" "public" >/dev/null; then
  echo "public: rejected" >&2
  exit 1
fi
echo "public: accepted"
err="$(mktemp)"
if require_public "polds" "factoryd" "private" >"${err}" 2>&1; then
  echo "visibility private: accepted" >&2
  rm -f "${err}"
  exit 1
fi
if ! grep -q "https://github.com/orgs/polds/packages/container/package/factoryd/settings" "${err}"; then
  echo "visibility private: missing settings URL" >&2
  cat "${err}" >&2
  rm -f "${err}"
  exit 1
fi
echo "visibility private: refused"
rm -f "${err}"
visibility=""
for visibility in internal ""; do
  err="$(mktemp)"
  if require_public "polds" "factoryd" "${visibility}" >"${err}" 2>&1; then
    echo "visibility ${visibility:-empty}: accepted" >&2
    rm -f "${err}"
    exit 1
  fi
  echo "visibility ${visibility:-empty}: refused"
  rm -f "${err}"
done

echo "publish-images guard PASS"
