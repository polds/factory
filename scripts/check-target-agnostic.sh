#!/usr/bin/env bash
# Fail when non-test internal/ or cmd/ contains a target-denylist token.
# Roots stay internal/ and cmd/ until TA-5. See docs/16.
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

# Both roots are required. A missing directory is a broken tree, not an
# empty scan: docs/16 scans every non-test file under internal/ and cmd/.
missing=0
for scan_root in internal cmd; do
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
hit_file="$(mktemp)"
trap 'rm -f "${needle_file}" "${list_file}" "${sorted_file}" "${hit_file}"' EXIT
printf '%s\n' "${needles[@]}" >"${needle_file}"

# -prune is an action, so testdata directories are not walked. find's
# default AND/OR precedence is the same as the grouped form.
find "${root}/internal" "${root}/cmd" \
  -type d -name testdata -prune -o \
  -type f \
  ! -name '*_test.go' \
  ! -path "${root}/internal/store/migrations/*.sql" \
  -print0 >"${list_file}"
sort -z -o "${sorted_file}" "${list_file}"

status=0
while IFS= read -r -d '' file; do
  rel="${file#"${root}/"}"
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
