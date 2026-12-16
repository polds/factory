#!/usr/bin/env bash
# Locked worker render. securityProfile locked fails if setupCommand or
# teardownCommand is set. Absent commands leave both keys out of the config.
# A worker with no profile still renders a configured command.
# workers[].proof is not a chart field. The published registry is ghcr.io/polds.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../../.." && pwd)"
# shellcheck source-path=SCRIPTDIR
# shellcheck source=../../../../scripts/ci/helm-lib.sh
source "${root}/scripts/ci/helm-lib.sh"
install_helm

chart="${root}/deploy/helm/factory"
ns=(--namespace factory --set global.image.tag=test)

render() {
  "${HELM}" template factory "${chart}" "${ns[@]}" "$@"
}

locked_config() {
  awk '
    $0 ~ /worker_id: "locked-worker"/ {p=1}
    p && $0 ~ /worker_id: "/ && $0 !~ /worker_id: "locked-worker"/ {p=0}
    p {print}
  '
}

echo "registry is ghcr.io/polds"
render | grep -q 'ghcr.io/polds'
if render | grep -q 'ghcr.io/acme'; then
  echo "ghcr.io/acme rendered" >&2
  exit 1
fi
if render | grep -q 'workers\[\]\.proof\|proof: true\|worker_id: "proof-worker"'; then
  echo "workers[].proof is still rendered" >&2
  exit 1
fi

echo "locked worker omits setup and teardown"
cfg="$(render | locked_config)"
printf '%s\n' "${cfg}" | grep -q 'worker_id: "locked-worker"'
if printf '%s\n' "${cfg}" | grep -Eq 'setup_command:|teardown_command:'; then
  echo "locked worker rendered a setup or teardown command" >&2
  printf '%s\n' "${cfg}" >&2
  exit 1
fi

inject_values() {
  local key="$1"
  local value="$2"
  local which="$3"
  local dest="$4"
  python3 - "$root/deploy/helm/factory/values.yaml" "$key" "$value" "$which" "$dest" <<'PY'
import pathlib, sys
src, key, value, which, dest = sys.argv[1:]
text = pathlib.Path(src).read_text()
if which == "locked":
    start = text.index("  - name: locked\n")
else:
    start = text.index("  - name: standard\n")
rel = text[start:]
mark = "    kubernetesBackend:\n"
at = rel.index(mark) + len(mark)
line = f"      {key}: {value}\n"
pathlib.Path(dest).write_text(text[:start] + rel[:at] + line + rel[at:])
PY
}

refuse() {
  local label="$1"
  local key="$2"
  local err values
  err="$(mktemp)"
  values="$(mktemp)"
  inject_values "$key" "echo-${label}" locked "$values"
  if render -f "$values" >/dev/null 2>"${err}"; then
    echo "${label}: rendering succeeded" >&2
    rm -f "${err}" "$values"
    exit 1
  fi
  if ! grep -q "locked worker locked cannot set setupCommand or teardownCommand" "${err}"; then
    echo "${label}: unexpected render error" >&2
    cat "${err}" >&2
    rm -f "${err}" "$values"
    exit 1
  fi
  echo "${label}: refused"
  rm -f "${err}" "$values"
}

refuse "setupCommand" setupCommand
refuse "teardownCommand" teardownCommand

echo "workers[].proof fails the render"
proof_err="$(mktemp)"
proof_values="$(mktemp)"
python3 - "$root/deploy/helm/factory/values.yaml" "$proof_values" <<'PY'
import pathlib, sys
src, dest = sys.argv[1:]
text = pathlib.Path(src).read_text()
old = "  - name: locked\n    enabled: true\n    securityProfile: locked\n"
new = "  - name: locked\n    enabled: true\n    proof: true\n"
if old not in text:
    raise SystemExit("locked worker marker missing")
pathlib.Path(dest).write_text(text.replace(old, new, 1))
PY
if render -f "$proof_values" >/dev/null 2>"${proof_err}"; then
  echo "proof: true rendered" >&2
  rm -f "${proof_err}" "$proof_values"
  exit 1
fi
if ! grep -q "workers\[\]\.proof is gone" "${proof_err}"; then
  echo "proof: true unexpected render error" >&2
  cat "${proof_err}" >&2
  rm -f "${proof_err}" "$proof_values"
  exit 1
fi
rm -f "${proof_err}" "$proof_values"
echo "proof: true refused"

echo "worker with no profile still renders setup_command"
legacy_values="$(mktemp)"
inject_values setupCommand echo-legacy standard "$legacy_values"
legacy="$(render -f "$legacy_values")"
rm -f "$legacy_values"
printf '%s\n' "${legacy}" | awk '
  $0 ~ /worker_id: "k8s-standard"/ {p=1}
  p && $0 ~ /worker_id: "/ && $0 !~ /worker_id: "k8s-standard"/ {p=0}
  p {print}
' | grep -q 'setup_command: |-'
locked_after="$(printf '%s\n' "${legacy}" | locked_config)"
if printf '%s\n' "${locked_after}" | grep -Eq 'setup_command:|teardown_command:'; then
  echo "legacy setup leaked into the locked worker" >&2
  exit 1
fi
if printf '%s\n' "${legacy}" | grep -q 'ghcr.io/acme'; then
  echo "ghcr.io/acme rendered" >&2
  exit 1
fi
if ! printf '%s\n' "${legacy}" | grep -q 'ghcr.io/polds'; then
  echo "registry changed" >&2
  exit 1
fi

echo "locked worker render PASS"
