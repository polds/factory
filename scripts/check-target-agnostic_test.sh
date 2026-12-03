#!/usr/bin/env bash
# Runs scripts/check-target-agnostic.sh against temp trees and this checkout.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "${script_dir}/.." && pwd)"
check="${script_dir}/check-target-agnostic.sh"

tmpdir=""

cleanup() {
  if [[ -n "${tmpdir}" && -d "${tmpdir}" ]]; then
    rm -rf "${tmpdir}"
  fi
}
trap cleanup EXIT

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

new_tree() {
  cleanup
  tmpdir="$(mktemp -d)"
  mkdir -p "${tmpdir}/internal" "${tmpdir}/cmd" "${tmpdir}/.github/workflows" "${tmpdir}/deploy/helm"
}

write_file() {
  local rel="$1"
  local body="$2"
  mkdir -p "${tmpdir}/$(dirname "${rel}")"
  printf '%s\n' "${body}" >"${tmpdir}/${rel}"
}

run_check() {
  local root="$1"
  check_out=""
  check_rc=0
  set +e
  check_out="$("${check}" "${root}")"
  check_rc=$?
  set -e
}

expect_exit() {
  local want="$1"
  local label="$2"
  if [[ "${check_rc}" -ne "${want}" ]]; then
    fail "${label}: exit ${check_rc}, want ${want}, stdout=${check_out}"
  fi
}

expect_exact() {
  local want="$1"
  local label="$2"
  if [[ "${check_out}" != "${want}" ]]; then
    fail "${label}: stdout=${check_out}"
  fi
}

expect_empty() {
  local label="$1"
  if [[ -n "${check_out}" ]]; then
    fail "${label}: expected empty stdout, got ${check_out}"
  fi
}

# Non-test internal file whose only target text is the given token.
expect_internal_hit() {
  local token="$1"
  local label="$2"
  new_tree
  write_file "internal/pkg/hit.go" "$(printf 'package pkg\n\nconst marker = "%s"\n' "${token}")"
  write_file "cmd/tool/main.go" "$(printf 'package main\n\nfunc main() {}\n')"
  run_check "${tmpdir}"
  expect_exit 1 "${label}"
  expect_exact "internal/pkg/hit.go:3" "${label}"
  printf 'ok %s\n' "${label}"
}

expect_internal_hit "dreaming" "internal dreaming"
expect_internal_hit "northstar" "internal northstar"
expect_internal_hit "Oskar" "internal Oskar"
expect_internal_hit "xNoRtHsTaRy" "internal northstar substring, any case"

new_tree
write_file "internal/pkg/ok.go" "$(printf 'package pkg\n')"
write_file "cmd/tool/main.go" "$(printf 'package main\n\n// northstar\n')"
run_check "${tmpdir}"
expect_exit 1 "cmd northstar"
expect_exact "cmd/tool/main.go:3" "cmd northstar"
printf 'ok %s\n' "cmd northstar"

new_tree
write_file "internal/pkg/ok.go" "$(printf 'package pkg\n\nfunc clean() {}\n')"
write_file "cmd/tool/main.go" "$(printf 'package main\n\nfunc main() {}\n')"
run_check "${tmpdir}"
expect_exit 0 "clean temp tree"
expect_empty "clean temp tree"
printf 'ok %s\n' "clean temp tree"

new_tree
write_file "internal/pkg/words.go" "$(printf 'package pkg\n\n// roster proof SOUL HEARTBEAT factoryEvidencePass\n')"
write_file "cmd/tool/main.go" "$(printf 'package main\n')"
run_check "${tmpdir}"
expect_exit 0 "non-tokens"
expect_empty "non-tokens"
printf 'ok %s\n' "non-tokens"

new_tree
write_file "internal/pkg/ok.go" "$(printf 'package pkg\n')"
write_file "internal/pkg/ok_test.go" "$(printf 'package pkg\n\nconst marker = "dreaming"\n')"
write_file "internal/pkg/testdata/note.go" "$(printf 'package note\n\nconst marker = "northstar"\n')"
write_file "internal/pkg/testdata/nested/deep.go" "$(printf 'package deep\n\nconst marker = "Oskar"\n')"
write_file "internal/store/migrations/0020_factory_scope.sql" "$(printf 'SELECT '"'"'dreamd_'"'"' ;\n')"
write_file "examples/dreaming-definition/keep.go" "$(printf 'package keep\n\nconst marker = "Oskar"\n')"
write_file "cmd/tool/main.go" "$(printf 'package main\n')"
run_check "${tmpdir}"
expect_exit 0 "skipped paths"
expect_empty "skipped paths"
printf 'ok %s\n' "skipped paths"

new_tree
write_file "internal/store/migrations/name.go" "$(printf 'package migrations\n\nconst marker = "dreamd"\n')"
run_check "${tmpdir}"
expect_exit 1 "migration go file is scanned"
expect_exact "internal/store/migrations/name.go:3" "migration go file is scanned"
printf 'ok %s\n' "migration go file is scanned"

new_tree
write_file "internal/store/note.sql" "$(printf 'SELECT '"'"'dreamd'"'"' ;\n')"
run_check "${tmpdir}"
expect_exit 1 "sql outside migrations is scanned"
expect_exact "internal/store/note.sql:1" "sql outside migrations is scanned"
printf 'ok %s\n' "sql outside migrations is scanned"

new_tree
mkdir -p "${tmpdir}/internal/pkg"
printf 'northstar\0\n' >"${tmpdir}/internal/pkg/blob.bin"
run_check "${tmpdir}"
expect_exit 1 "NUL northstar"
expect_exact "internal/pkg/blob.bin:1" "NUL northstar"
printf 'ok %s\n' "NUL northstar"

new_tree
mkdir -p "${tmpdir}/internal/pkg"
printf 'Oskar\0\n' >"${tmpdir}/internal/pkg/blob.bin"
run_check "${tmpdir}"
expect_exit 1 "NUL Oskar"
expect_exact "internal/pkg/blob.bin:1" "NUL Oskar"
printf 'ok %s\n' "NUL Oskar"

new_tree
write_file "internal/store/migrations/nested/hidden.sql" "$(printf 'SELECT '"'"'dreamd'"'"' ;\n')"
run_check "${tmpdir}"
expect_exit 1 "nested migrations sql is scanned"
expect_exact "internal/store/migrations/nested/hidden.sql:1" "nested migrations sql is scanned"
printf 'ok %s\n' "nested migrations sql is scanned"

new_tree
ln -s northstar "${tmpdir}/internal/link.go"
run_check "${tmpdir}"
expect_exit 1 "symlink"
expect_exact "internal/link.go: symlink not allowed" "symlink"
printf 'ok %s\n' "symlink"

new_tree
run_check "${tmpdir}"
expect_exit 0 "empty roots present"
expect_empty "empty roots present"
printf 'ok %s\n' "empty roots present"

expect_missing_root() {
  local label="$1"
  local which="$2"
  local err rc
  cleanup
  tmpdir="$(mktemp -d)"
  case "${which}" in
    none) ;;
    internal)
      mkdir -p "${tmpdir}/internal"
      ;;
    cmd)
      mkdir -p "${tmpdir}/cmd"
      ;;
    *)
      fail "bad missing-root case ${which}"
      ;;
  esac
  err="$(mktemp)"
  set +e
  "${check}" "${tmpdir}" >/dev/null 2>"${err}"
  rc=$?
  set -e
  if [[ "${rc}" -ne 2 ]]; then
    fail "${label}: exit ${rc}, want 2, stderr=$(cat "${err}")"
  fi
  case "${which}" in
    none)
      grep -q -F "${tmpdir}/internal" "${err}" || fail "${label}: stderr=$(cat "${err}")"
      grep -q -F "${tmpdir}/cmd" "${err}" || fail "${label}: stderr=$(cat "${err}")"
      ;;
    internal)
      grep -q -F "${tmpdir}/cmd" "${err}" || fail "${label}: stderr=$(cat "${err}")"
      ;;
    cmd)
      grep -q -F "${tmpdir}/internal" "${err}" || fail "${label}: stderr=$(cat "${err}")"
      ;;
  esac
  rm -f "${err}"
  printf 'ok %s\n' "${label}"
}

expect_missing_root "neither scan root" none
expect_missing_root "only internal" internal
expect_missing_root "only cmd" cmd

new_tree
write_file "internal/pkg/ok.go" "$(printf 'package pkg\n')"
write_file "cmd/tool/main.go" "$(printf 'package main\n')"
write_file ".github/workflows/bad.yml" "$(printf 'name: bad\n# dreaming\n')"
run_check "${tmpdir}"
expect_exit 1 "workflow dreaming"
expect_exact ".github/workflows/bad.yml:2" "workflow dreaming"
printf 'ok %s\n' "workflow dreaming"

new_tree
write_file "internal/pkg/ok.go" "$(printf 'package pkg\n')"
write_file "cmd/tool/main.go" "$(printf 'package main\n')"
write_file "deploy/helm/bad.yaml" "$(printf 'marker: dreaming\n')"
run_check "${tmpdir}"
expect_exit 1 "helm dreaming"
expect_exact "deploy/helm/bad.yaml:1" "helm dreaming"
printf 'ok %s\n' "helm dreaming"

run_check "${repo}"
expect_exit 0 "real tree"
expect_empty "real tree"
printf 'ok %s\n' "real tree"
