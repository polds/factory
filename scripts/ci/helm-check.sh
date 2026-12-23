#!/usr/bin/env bash
# Lint the factory chart, fail an empty image tag, and diff helm template
# output against the committed goldens. Drift exits non-zero.
# UPDATE_GOLDENS=1 rewrites deploy/helm/factory/tests/golden.
# The proof-worker script runs in this same check. set -e propagates its
# nonzero status, including the setup and teardown render refusals.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# shellcheck source-path=SCRIPTDIR
# shellcheck source=helm-lib.sh
source "${root}/scripts/ci/helm-lib.sh"
install_helm
install_kubeconform

chart="${root}/deploy/helm/factory"
release=factory
namespace=factory
golden="${chart}/tests/golden"
upstream="${chart}/tests/upstream/role.yaml"

echo "helm lint ${chart}"
"${HELM}" lint "${chart}"

refuse_tag() {
  local label="$1"
  shift
  local err
  err="$(mktemp)"
  if "${HELM}" template "${release}" "${chart}" --namespace "${namespace}" "$@" >/dev/null 2>"${err}"; then
    echo "${label}: rendering succeeded" >&2
    rm -f "${err}"
    exit 1
  fi
  if ! grep -q "global.image.tag is required and must be pinned" "${err}"; then
    echo "${label}: unexpected render error" >&2
    cat "${err}" >&2
    rm -f "${err}"
    exit 1
  fi
  echo "${label}:"
  cat "${err}"
  rm -f "${err}"
}

refuse_tag "empty tag"
refuse_tag "latest tag" --set global.image.tag=latest

# The published chart default is ghcr.io/polds. An explicit empty registry
# is the dev overlay's local image names (values-dev.yaml). That render
# must not substitute ghcr.io/acme or the published registry.
assert_published_registry() {
  local out
  out="$(mktemp)"
  if ! "${HELM}" template "${release}" "${chart}" --namespace "${namespace}" \
    --set global.image.tag=test >"${out}"; then
    echo "published chart: render failed" >&2
    rm -f "${out}"
    exit 1
  fi
  if grep -F "ghcr.io/acme" "${out}"; then
    echo "published chart: ghcr.io/acme rendered" >&2
    rm -f "${out}"
    exit 1
  fi
  local image
  for image in \
    "ghcr.io/polds/factoryd:test" \
    "ghcr.io/polds/oz-agent-worker:test"; do
    if ! grep -F "${image}" "${out}" >/dev/null; then
      echo "published chart: missing ${image}" >&2
      rm -f "${out}"
      exit 1
    fi
  done
  echo "published chart registry is ghcr.io/polds"
  rm -f "${out}"

  out="$(mktemp)"
  if ! "${HELM}" template "${release}" "${chart}" --namespace "${namespace}" \
    --set global.image.tag=test \
    --set global.image.registry= >"${out}"; then
    echo "empty registry: render failed" >&2
    rm -f "${out}"
    exit 1
  fi
  if grep -F "ghcr.io/acme" "${out}" || grep -F "ghcr.io/polds" "${out}"; then
    echo "empty registry substituted a registry" >&2
    rm -f "${out}"
    exit 1
  fi
  if ! grep -F 'image: "factoryd:test"' "${out}" >/dev/null; then
    echo "empty registry: missing unscoped factoryd:test" >&2
    rm -f "${out}"
    exit 1
  fi
  echo "empty registry renders unscoped names"
  rm -f "${out}"

  local err
  err="$(mktemp)"
  if "${HELM}" template "${release}" "${chart}" --namespace "${namespace}" \
    --set global.image.tag=test \
    --set global.image.registry=null >/dev/null 2>"${err}"; then
    echo "null registry: rendering succeeded" >&2
    rm -f "${err}"
    exit 1
  fi
  if ! grep -q "global.image.registry is null" "${err}"; then
    echo "null registry: unexpected render error" >&2
    cat "${err}" >&2
    rm -f "${err}"
    exit 1
  fi
  echo "null registry: refused"
  rm -f "${err}"
}

assert_published_registry

refuse_operator_replicas() {
  local err
  err="$(mktemp)"
  # The shared store is the default, so the guard is the per-pod store.
  if "${HELM}" template "${release}" "${chart}" --namespace "${namespace}" \
    --set global.image.tag=test \
    --set operator.enabled=true \
    --set controlPlane.definitionStore=pod >/dev/null 2>"${err}"; then
    echo "operator replicas guard: rendering succeeded" >&2
    rm -f "${err}"
    exit 1
  fi
  if ! grep -q "operator.enabled needs controlPlane.replicas=1 (API-backed definitions are per pod)" "${err}"; then
    echo "operator replicas guard: unexpected render error" >&2
    cat "${err}" >&2
    rm -f "${err}"
    exit 1
  fi
  echo "operator replicas guard:"
  cat "${err}"
  rm -f "${err}"
  err="$(mktemp)"
  if "${HELM}" template "${release}" "${chart}" --namespace "${namespace}" \
    --set global.image.tag=test \
    --set operator.enabled=true \
    --set controlPlane.replicas=1 \
    --set controlPlane.autoscaling.enabled=true \
    --set controlPlane.definitionStore=pod >/dev/null 2>"${err}"; then
    echo "operator autoscaling guard: rendering succeeded" >&2
    rm -f "${err}"
    exit 1
  fi
  if ! grep -q "operator.enabled needs controlPlane.replicas=1 (API-backed definitions are per pod)" "${err}"; then
    echo "operator autoscaling guard: unexpected render error" >&2
    cat "${err}" >&2
    rm -f "${err}"
    exit 1
  fi
  echo "operator autoscaling guard:"
  cat "${err}"
  rm -f "${err}"
}

render_shared_operator_replicas() {
  local out
  out="$(mktemp)"
  if ! "${HELM}" template "${release}" "${chart}" --namespace "${namespace}" \
    --set global.image.tag=test \
    --set operator.enabled=true \
    --set controlPlane.replicas=2 >"${out}"; then
    echo "shared store operator replicas=2: render failed" >&2
    rm -f "${out}"
    exit 1
  fi
  if ! python3 - "${out}" <<'PY'
import sys
text = open(sys.argv[1], encoding="utf-8").read()
found = False
for doc in text.split("\n---\n"):
    if "kind: Deployment" not in doc:
        continue
    if "app.kubernetes.io/component: control-plane" not in doc:
        continue
    found = True
    if "replicas: 2\n" not in doc and not doc.endswith("replicas: 2"):
        sys.exit("control plane deployment is missing replicas: 2")
if not found:
    sys.exit("control plane deployment was not rendered")
PY
  then
    echo "shared store operator replicas=2: control plane replicas were not rendered" >&2
    rm -f "${out}"
    exit 1
  fi
  if ! grep -q "ghcr.io/polds/factory-operator:test" "${out}"; then
    echo "shared store operator replicas=2: factory-operator image missing" >&2
    rm -f "${out}"
    exit 1
  fi
  if grep -q "ghcr.io/acme" "${out}"; then
    echo "shared store operator replicas=2: ghcr.io/acme rendered" >&2
    rm -f "${out}"
    exit 1
  fi
  echo "shared store operator replicas=2 rendered"
  rm -f "${out}"
  out="$(mktemp)"
  if ! "${HELM}" template "${release}" "${chart}" --namespace "${namespace}" \
    --set global.image.tag=test \
    --set operator.enabled=true \
    --set controlPlane.replicas=1 \
    --set controlPlane.autoscaling.enabled=true >"${out}"; then
    echo "shared store operator autoscaling: render failed" >&2
    rm -f "${out}"
    exit 1
  fi
  echo "shared store operator autoscaling rendered"
  rm -f "${out}"
}

refuse_operator_replicas
render_shared_operator_replicas

work="$(mktemp -d "${TMPDIR:-/tmp}/helm-check.XXXXXX")"
# shellcheck disable=SC2329 # invoked by the EXIT trap
cleanup() {
  rm -rf "${work}"
}
trap cleanup EXIT

render() {
  local dest="$1"
  shift
  "${HELM}" template "${release}" "${chart}" --namespace "${namespace}" "$@" >"${dest}"
}

render "${work}/default.yaml" --set global.image.tag=test
render "${work}/dev.yaml" -f "${chart}/values-dev.yaml"
render "${work}/multi-pool.yaml" -f "${chart}/values-multi-pool.yaml"
# operator.enabled with the shared store renders at replicas=2. The golden
# keeps replicas=1. cert-manager swaps the self-signed webhook ClusterRole
# for Issuer and Certificate. The per-pod store still refuses replicas above
# 1 and autoscaling.
render "${work}/operator.yaml" \
  --set global.image.tag=test \
  --set operator.enabled=true \
  --set controlPlane.replicas=1
render "${work}/operator-certmanager.yaml" \
  --set global.image.tag=test \
  --set operator.enabled=true \
  --set controlPlane.replicas=1 \
  --set operator.admissionWebhook.certManager=true

if [[ "${UPDATE_GOLDENS:-}" == "1" ]]; then
  mkdir -p "${golden}"
  cp "${work}/default.yaml" "${golden}/default.yaml"
  cp "${work}/dev.yaml" "${golden}/dev.yaml"
  cp "${work}/multi-pool.yaml" "${golden}/multi-pool.yaml"
  cp "${work}/operator.yaml" "${golden}/operator.yaml"
  cp "${work}/operator-certmanager.yaml" "${golden}/operator-certmanager.yaml"
  echo "rewrote ${golden}"
fi

for name in default dev multi-pool operator operator-certmanager; do
  if [[ ! -f "${golden}/${name}.yaml" ]]; then
    echo "missing golden ${golden}/${name}.yaml (run UPDATE_GOLDENS=1)" >&2
    exit 1
  fi
  if ! diff -u "${golden}/${name}.yaml" "${work}/${name}.yaml"; then
    echo "helm template drift: ${name}" >&2
    exit 1
  fi
  echo "golden ${name} matches"
done

python3 - "${upstream}" \
  "${work}/default.yaml" \
  "${work}/dev.yaml" \
  "${work}/multi-pool.yaml" \
  "${work}/operator.yaml" \
  "${work}/operator-certmanager.yaml" <<'PY'
import pathlib
import sys

banned = {
    "ClusterRole",
    "ClusterRoleBinding",
    "CustomResourceDefinition",
    "Namespace",
}
# Operator mode may render the webhook objects and, when the webhook cert is
# self-managed, the ClusterRole that patches that one ValidatingWebhookConfiguration.
# CRDs are allowed if a render includes them. Namespace stays banned.
operator_allowed = {
    "ValidatingWebhookConfiguration",
    "ClusterRole",
    "ClusterRoleBinding",
    "CustomResourceDefinition",
}


def docs(text):
    parts = text.split("\n---\n")
    out = []
    for part in parts:
        body = part.strip()
        if body.startswith("---\n"):
            body = body[4:].strip()
        if not body or body == "---":
            continue
        out.append(body)
    return out


def kinds_of(text):
    found = []
    for line in text.splitlines():
        if line.startswith("kind:"):
            found.append(line.split(":", 1)[1].strip())
    return found


def rules_of(doc):
    marker = "\nrules:\n"
    idx = doc.find(marker)
    if idx < 0 and doc.startswith("rules:\n"):
        return doc[len("rules:") + 1 :]
    if idx < 0:
        return None
    rules = doc[idx + 1 :]
    lines = []
    for line in rules.splitlines():
        if line.startswith("{{"):
            break
        lines.append(line.rstrip())
    while lines and lines[-1] == "":
        lines.pop()
    return "\n".join(lines) + "\n"


upstream = pathlib.Path(sys.argv[1]).read_text()
want = rules_of(upstream)
if want is None or not want.startswith("rules:\n"):
    sys.exit("upstream role has no rules block")

def webhook_cluster_role(doc):
    if "\nkind: ClusterRole\n" not in f"\n{doc}\n":
        return True
    resources = [
        line.strip()
        for line in doc.splitlines()
        if line.strip().startswith("resources:")
    ]
    return bool(resources) and all(
        line == 'resources: ["validatingwebhookconfigurations"]' for line in resources
    )


for path in sys.argv[2:]:
    text = pathlib.Path(path).read_text()
    kinds = kinds_of(text)
    print(f"{path} kinds: {' '.join(sorted(set(kinds)))}")
    operator_render = pathlib.Path(path).name.startswith("operator")
    if operator_render:
        bad = sorted(set(kinds) & banned - operator_allowed)
        if bad:
            sys.exit(f"{path} rendered cluster-scoped kinds: {' '.join(bad)}")
        for doc in docs(text):
            if not webhook_cluster_role(doc):
                sys.exit(f"{path} ClusterRole is not the webhook-cert role")
    else:
        bad = sorted(set(kinds) & banned)
        if bad:
            sys.exit(f"{path} rendered cluster-scoped kinds: {' '.join(bad)}")
    roles = []
    for doc in docs(text):
        if "\nkind: Role\n" not in f"\n{doc}\n":
            continue
        rules = rules_of(doc)
        if rules is None:
            sys.exit(f"{path} Role has no rules")
        # The operator Role is chart RBAC, not the upstream worker Role.
        if "app.kubernetes.io/component: operator" in doc:
            continue
        roles.append(rules)
    if not roles:
        sys.exit(f"{path} rendered no Role")
    for rules in roles:
        if rules != want:
            sys.exit(f"{path} Role rules differ from upstream\n--- upstream\n{want}--- rendered\n{rules}")
    print(f"{path} roles: {len(roles)} match upstream")
PY

echo "kubeconform kubernetes ${KUBERNETES_SCHEMA_VERSION}"
"${KUBECONFORM}" \
  -kubernetes-version "${KUBERNETES_SCHEMA_VERSION}" \
  -strict \
  -summary \
  -schema-location "${KUBECONFORM_SCHEMA_LOCATION}" \
  "${golden}/default.yaml" \
  "${golden}/dev.yaml" \
  "${golden}/multi-pool.yaml" \
  "${golden}/operator.yaml"

# cert-manager.io/v1 Issuer and Certificate are not in the Kubernetes
# standalone schema set, so this file uses -ignore-missing-schemas.
# The other renders stay strict.
echo "kubeconform operator-certmanager (-ignore-missing-schemas: cert-manager Issuer, Certificate)"
"${KUBECONFORM}" \
  -kubernetes-version "${KUBERNETES_SCHEMA_VERSION}" \
  -strict \
  -ignore-missing-schemas \
  -summary \
  -schema-location "${KUBECONFORM_SCHEMA_LOCATION}" \
  "${golden}/operator-certmanager.yaml"

regen="${root}/internal/operator/workerpool/testdata/regen.sh"
if [[ -f "${regen}" ]]; then
  echo "workerpool regen --check"
  bash "${regen}" --check
else
  echo "workerpool regen.sh absent; skip"
fi

# Proof-pool render refusals. Goldens do not catch deletion of the template
# fail. This script's nonzero status exits the check before "helm-check ok".
echo "proof worker render"
bash "${chart}/tests/proof-worker.sh"

echo "factory secret keys"
bash "${chart}/tests/factory-secrets.sh"

echo "helm-check ok"
