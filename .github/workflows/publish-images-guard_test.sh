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

user_settings="https://github.com/users/polds/packages/container/"
org_hit="$(grep -n -E 'github.com/orgs/|orgs/[^[:space:]]*/packages' \
  "${root}/.github/workflows/publish-images-visibility.sh" \
  "${workflow}" \
  "${root}/docs/10-kubernetes-and-helm.md" || true)"
if [[ -n "${org_hit}" ]]; then
  echo "org packages URL or API path remains" >&2
  printf '%s\n' "${org_hit}" >&2
  exit 1
fi
echo "org packages path: absent"

if ! grep -F "cancel-in-progress: \${{ github.event_name == 'pull_request' }}" "${workflow}" >/dev/null; then
  echo "cancel-in-progress is not limited to pull_request" >&2
  exit 1
fi
if grep -F 'cancel-in-progress: true' "${workflow}" >/dev/null; then
  echo "cancel-in-progress true would cancel a main publish" >&2
  exit 1
fi
echo "cancel-in-progress is pull_request only"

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
if ! grep -F "${user_settings}" "${err}" >/dev/null; then
  echo "visibility private: missing user settings URL" >&2
  cat "${err}" >&2
  rm -f "${err}"
  exit 1
fi
echo "visibility private: refused"
rm -f "${err}"
visibility=""
for visibility in internal "" null; do
  err="$(mktemp)"
  if require_public "polds" "factoryd" "${visibility}" >"${err}" 2>&1; then
    echo "visibility ${visibility:-empty}: accepted" >&2
    rm -f "${err}"
    exit 1
  fi
  if ! grep -F "${user_settings}" "${err}" >/dev/null; then
    echo "visibility ${visibility:-empty}: missing user settings URL" >&2
    cat "${err}" >&2
    rm -f "${err}"
    exit 1
  fi
  echo "visibility ${visibility:-empty}: refused"
  rm -f "${err}"
done

run_visibility() {
  local label="$1"
  local want="$2"
  local map="$3"
  shift 3
  local dir log err code
  dir="$(mktemp -d)"
  log="$(mktemp)"
  err="$(mktemp)"
  cat >"${dir}/gh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "${FAKE_GH_LOG}"
if [[ "${1:-}" != "api" ]]; then
  echo "fake gh: expected api" >&2
  exit 2
fi
path="${2:-}"
case "${path}" in
  users/*/packages/container/*) ;;
  *)
    echo "fake gh: refusing ${path}" >&2
    exit 1
    ;;
esac
name="${path##*/}"
while IFS= read -r line; do
  case "${line}" in
    "${name}="*)
      value="${line#*=}"
      case "${value}" in
        error|404)
          echo "fake gh: ${name} ${value}" >&2
          exit 1
          ;;
        null)
          printf '%s\n' "null"
          exit 0
          ;;
        *)
          printf '%s\n' "${value}"
          exit 0
          ;;
      esac
      ;;
  esac
done <<MAP
${FAKE_GH_MAP}
MAP
echo "fake gh: no result for ${name}" >&2
exit 1
EOF
  chmod 755 "${dir}/gh"
  code=0
  PATH="${dir}:${PATH}" FAKE_GH_LOG="${log}" FAKE_GH_MAP="${map}" \
    VISIBILITY_ATTEMPTS=1 VISIBILITY_RETRY_SLEEP=0 \
    bash "${root}/.github/workflows/publish-images-visibility.sh" "$@" >"${err}" 2>&1 || code=$?
  if grep -q 'orgs/' "${log}" "${err}"; then
    echo "${label}: used the org packages API" >&2
    cat "${log}" "${err}" >&2
    rm -rf "${dir}"
    rm -f "${log}" "${err}"
    exit 1
  fi
  if [[ "${code}" -ne "${want}" ]]; then
    echo "${label}: exit ${code}, want ${want}" >&2
    cat "${log}" "${err}" >&2
    rm -rf "${dir}"
    rm -f "${log}" "${err}"
    exit 1
  fi
  if [[ "${want}" -ne 0 ]] && ! grep -F "${user_settings}" "${err}" >/dev/null; then
    echo "${label}: missing user settings URL" >&2
    cat "${err}" >&2
    rm -rf "${dir}"
    rm -f "${log}" "${err}"
    exit 1
  fi
  if ! grep -q 'users/polds/packages/container/' "${log}"; then
    echo "${label}: did not call the user packages API" >&2
    cat "${log}" >&2
    rm -rf "${dir}"
    rm -f "${log}" "${err}"
    exit 1
  fi
  rm -rf "${dir}"
  rm -f "${log}" "${err}"
  if [[ "${want}" -eq 0 ]]; then
    echo "${label}: accepted"
  else
    echo "${label}: refused"
  fi
}

public_map=$'factoryd=public\nfactory-operator=public\noz-agent-worker=public'
run_visibility "visibility three public" 0 "${public_map}" \
  polds factoryd factory-operator oz-agent-worker
run_visibility "visibility 404" 1 $'factoryd=404' polds factoryd
run_visibility "visibility null" 1 $'factoryd=null' polds factoryd
run_visibility "visibility api error" 1 $'factoryd=error' polds factoryd
run_visibility "visibility private api" 1 $'factoryd=private' polds factoryd
run_visibility "visibility internal api" 1 $'factoryd=internal' polds factoryd
mixed_map=$'factoryd=public\nfactory-operator=private\noz-agent-worker=public'
run_visibility "visibility mixed" 1 "${mixed_map}" \
  polds factoryd factory-operator oz-agent-worker

echo "publish-images guard PASS"
