#!/usr/bin/env bash
# Fail when a scanned file contains a target-denylist token.
# Roots are internal/, cmd/, .github/workflows/, and deploy/helm/.
# examples/ and e2e/ stay unscanned. See docs/16.
#
# Symlinks under those roots are not followed and their target text is
# not read. Each symlink is reported as "<path>: symlink not allowed"
# and the script exits non-zero.
#
# internal/store/migrations/*.sql is skipped only for a file whose parent
# directory is that migrations directory. A nested SQL file is scanned.
set -euo pipefail

if [[ "$#" -gt 1 ]]; then
  printf 'usage: %s [root]\n' "$0" >&2
  exit 2
fi

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="${1:-${script_dir}/..}"
denylist="${script_dir}/target-denylist.txt"

if [[ ! -d "${root}" ]]; then
  printf 'not a directory: %s\n' "${root}" >&2
  exit 1
fi
root="$(cd "${root}" && pwd)"

if [[ ! -f "${denylist}" ]]; then
  printf 'missing denylist: %s\n' "${denylist}" >&2
  exit 1
fi

trim() {
  local value="$1"
  value="${value#"${value%%[![:space:]]*}"}"
  value="${value%"${value##*[![:space:]]}"}"
  printf '%s' "${value}"
}

needles=()
while IFS= read -r raw || [[ -n "${raw}" ]]; do
  token="$(trim "${raw%%#*}")"
  [[ -z "${token}" ]] && continue
  needles+=("${token}")
  # "Oskar" is not the token oskar-lindgren. Each segment is a needle so
  # the persona name still fails the scan (docs/16:458).
  if [[ "${token}" == *-* ]]; then
    IFS='-' read -r -a segments <<<"${token}"
    for segment in "${segments[@]}"; do
      [[ -n "${segment}" ]] && needles+=("${segment}")
    done
  fi
done <"${denylist}"

if [[ "${#needles[@]}" -eq 0 ]]; then
  printf 'denylist has no tokens: %s\n' "${denylist}" >&2
  exit 1
fi

# Every root is required. A missing directory is a broken tree, not an
# empty scan.
scan_roots=(internal cmd .github/workflows deploy/helm)
missing=0
for scan_root in "${scan_roots[@]}"; do
  if [[ ! -d "${root}/${scan_root}" ]]; then
    printf 'missing scan root: %s\n' "${root}/${scan_root}" >&2
    missing=1
  fi
done
if [[ "${missing}" -ne 0 ]]; then
  exit 2
fi

needle_file="$(mktemp)"
list_file="$(mktemp)"
sorted_file="$(mktemp)"
link_file="$(mktemp)"
hit_file="$(mktemp)"
trap 'rm -f "${needle_file}" "${list_file}" "${sorted_file}" "${link_file}" "${hit_file}"' EXIT
printf '%s\n' "${needles[@]}" >"${needle_file}"

# -prune stops testdata from being walked. find does not follow symlinks.
# Direct migrations SQL is skipped by its parent directory, not by -path,
# because a find '*' matches '/'.
status=0
find "${root}/internal" "${root}/cmd" "${root}/.github/workflows" "${root}/deploy/helm" \
  -type d -name testdata -prune -o \
  -type l -print0 >"${link_file}"
sort -z -o "${sorted_file}" "${link_file}"
while IFS= read -r -d '' link; do
  rel="${link#"${root}/"}"
  printf '%s: symlink not allowed\n' "${rel}"
  status=1
done <"${sorted_file}"

find "${root}/internal" "${root}/cmd" "${root}/.github/workflows" "${root}/deploy/helm" \
  -type d -name testdata -prune -o \
  -type f \
  ! -name '*_test.go' \
  -print0 >"${list_file}"
sort -z -o "${sorted_file}" "${list_file}"

while IFS= read -r -d '' file; do
  rel="${file#"${root}/"}"
  parent="${rel%/*}"
  if [[ "${rel}" == *.sql && "${parent}" == internal/store/migrations ]]; then
    continue
  fi
  rc=0
  # -a matches a file that contains a NUL. -I would skip it, and without
  # -a GNU grep reports "binary file matches" and leaves no path:line.
  grep -a -n -h -i -F -f "${needle_file}" -- "${file}" >"${hit_file}" || rc=$?
  if [[ "${rc}" -eq 0 ]]; then
    while IFS= read -r match || [[ -n "${match}" ]]; do
      [[ -z "${match}" ]] && continue
      printf '%s:%s\n' "${rel}" "${match%%:*}"
      status=1
    done <"${hit_file}"
  elif [[ "${rc}" -ne 1 ]]; then
    printf 'scan failed: %s\n' "${rel}" >&2
    exit 1
  fi
done <"${sorted_file}"

exit "${status}"
