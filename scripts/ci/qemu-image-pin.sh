#!/usr/bin/env bash
# Fail when docker/setup-qemu-action leaves its privileged binfmt image unpinned.
#
# The action's default image is docker.io/tonistiigi/binfmt:latest, and the
# action runs that image with --privileged. Every use under .github must set
# image to tonistiigi/binfmt:<tag>@sha256:<digest>. The tag must not be
# latest. The digest is the OCI index digest (not one platform manifest) so
# every runner architecture stays inside the pin.
set -euo pipefail

if [[ $# -gt 1 ]]; then
  echo "usage: scripts/ci/qemu-image-pin.sh [root]" >&2
  exit 2
fi

if [[ $# -eq 1 ]]; then
  root="$(cd "$1" && pwd)"
else
  root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
fi

github_dir="${root}/.github"
if [[ ! -d "${github_dir}" ]]; then
  echo "qemu-image-pin: no ${github_dir}" >&2
  exit 2
fi

list="$(mktemp)"
trap 'rm -f "${list}"' EXIT
if ! find "${github_dir}" -type f \( -name '*.yml' -o -name '*.yaml' \) | sort >"${list}"; then
  echo "qemu-image-pin: find failed under ${github_dir}" >&2
  exit 2
fi

fail=0
resolved=""
step_end=0
key=""
val=""

note_fail() {
  printf 'qemu-image-pin: FAIL %s\n' "$1" >&2
  fail=1
}

indent_of() {
  local s="$1" trimmed
  s="${s%$'\r'}"
  if [[ -z "${s}" || "${s}" =~ ^[[:space:]]*$ ]]; then
    printf '%s\n' "-1"
    return 0
  fi
  trimmed="${s#"${s%%[![:space:]]*}"}"
  printf '%s\n' "$((${#s} - ${#trimmed}))"
}

left_trim() {
  local s="$1"
  s="${s%$'\r'}"
  s="${s#"${s%%[![:space:]]*}"}"
  printf '%s' "${s}"
}

strip_item_marker() {
  local body="$1" re='^-[[:space:]]+(.*)$'
  if [[ "${body}" =~ ${re} ]]; then
    printf '%s' "${BASH_REMATCH[1]}"
    return 0
  fi
  printf '%s' "${body}"
}

# Sets key and val. Returns 1 when the line is not a YAML key.
split_key() {
  local trimmed="$1" body re='^([A-Za-z][A-Za-z0-9_-]*):(.*)$'
  body="$(strip_item_marker "${trimmed}")"
  if [[ ! "${body}" =~ ${re} ]]; then
    return 1
  fi
  key="${BASH_REMATCH[1]}"
  val="${BASH_REMATCH[2]}"
  return 0
}

is_qemu_use() {
  local body
  body="$(strip_item_marker "$1")"
  [[ "${body}" == uses:* ]] || return 1
  body="$(left_trim "${body#uses:}")"
  if [[ "${body}" == \"* || "${body}" == \'* ]]; then
    body="${body:1}"
  fi
  [[ "${body}" == docker/setup-qemu-action@* ]]
}

is_block_scalar() {
  local raw
  raw="$(left_trim "$1")"
  case "${raw}" in
    '|' | '|-' | '|+' | '>' | '>-' | '>+')
      return 0
      ;;
    *)
      return 1
      ;;
  esac
}

# Read the image scalar at lines[idx]. val_raw is the text after the colon.
# Continuation may not cross step_end. Sets resolved.
read_image() {
  local idx="$1" raw="$2" body k nxt
  raw="$(left_trim "${raw}")"
  resolved=""
  if [[ -z "${raw}" ]]; then
    return 1
  fi
  case "${raw}" in
    '>'* | '|'*)
      return 1
      ;;
    '{'* | '['*)
      return 1
      ;;
  esac
  if [[ "${raw}" == \"* ]]; then
    body="${raw:1}"
    k="${idx}"
    while [[ "${body}" != *\"* ]]; do
      if [[ "${body}" != *\\ ]]; then
        return 1
      fi
      body="${body%\\}"
      k=$((k + 1))
      if ((k >= step_end)); then
        return 1
      fi
      nxt="$(left_trim "${lines[${k}]}")"
      body="${body}${nxt}"
    done
    resolved="${body%%\"*}"
    return 0
  fi
  if [[ "${raw}" == \'* ]]; then
    body="${raw:1}"
    if [[ "${body}" != *\'* ]]; then
      return 1
    fi
    resolved="${body%%\'*}"
    return 0
  fi
  if [[ "${raw}" == *" #"* ]]; then
    raw="${raw%% #*}"
  fi
  raw="${raw%"${raw##*[![:space:]]}"}"
  if [[ -z "${raw}" || "${raw}" == *" "* || "${raw}" == *$'\t'* ]]; then
    return 1
  fi
  resolved="${raw}"
  return 0
}

image_is_pinned() {
  local ref="$1" tag re
  re='^tonistiigi/binfmt:([A-Za-z0-9_][A-Za-z0-9_.-]{0,127})@sha256:([0-9a-f]{64})$'
  if [[ ! "${ref}" =~ ${re} ]]; then
    return 1
  fi
  tag="${BASH_REMATCH[1]}"
  [[ "${tag,,}" != "latest" ]]
}

check_use() {
  local rel="$1" uses_idx="$2"
  local n uses_line uses_trim uses_indent item_at item_indent j t ind
  local seen_with with_indent found
  n="${#lines[@]}"
  uses_line="${lines[${uses_idx}]}"
  uses_trim="$(left_trim "${uses_line}")"
  uses_indent="$(indent_of "${uses_line}")"
  item_at=-1
  item_indent=-1
  if [[ "${uses_trim}" == "- "* ]]; then
    item_at="${uses_idx}"
    item_indent="${uses_indent}"
  else
    j="${uses_idx}"
    while ((j > 0)); do
      j=$((j - 1))
      t="$(left_trim "${lines[${j}]}")"
      [[ -z "${t}" || "${t}" == \#* ]] && continue
      ind="$(indent_of "${lines[${j}]}")"
      if [[ "${t}" == "- "* ]] && ((ind < uses_indent)); then
        item_at="${j}"
        item_indent="${ind}"
        break
      fi
      if ((ind < uses_indent)); then
        break
      fi
    done
  fi
  if ((item_at < 0)); then
    note_fail "${rel}:$((uses_idx + 1)): setup-qemu-action is not a workflow step"
    return 0
  fi

  step_end="${n}"
  j=$((item_at + 1))
  while ((j < n)); do
    t="$(left_trim "${lines[${j}]}")"
    if [[ -n "${t}" && "${t}" != \#* ]]; then
      ind="$(indent_of "${lines[${j}]}")"
      if ((ind <= item_indent)); then
        step_end="${j}"
        break
      fi
    fi
    j=$((j + 1))
  done

  seen_with=0
  with_indent=-1
  found=0
  j="${item_at}"
  while ((j < step_end)); do
    t="$(left_trim "${lines[${j}]}")"
    if [[ -z "${t}" || "${t}" == \#* ]]; then
      j=$((j + 1))
      continue
    fi
    if ! split_key "${t}"; then
      j=$((j + 1))
      continue
    fi
    ind="$(indent_of "${lines[${j}]}")"
    if [[ "${key}" == "with" ]]; then
      if [[ -n "$(left_trim "${val}")" ]]; then
        note_fail "${rel}:$((j + 1)): could not parse image input"
        found=1
        break
      fi
      seen_with=1
      with_indent="${ind}"
    elif [[ "${key}" == "image" && "${seen_with}" -eq 1 ]] && ((ind > with_indent)); then
      if [[ "${found}" -eq 1 ]]; then
        note_fail "${rel}:$((j + 1)): more than one image input"
      else
        found=1
        if ! read_image "${j}" "${val}"; then
          note_fail "${rel}:$((j + 1)): could not parse image input"
        elif ! image_is_pinned "${resolved}"; then
          note_fail "${rel}:$((j + 1)): image ${resolved} is not tonistiigi/binfmt:<tag>@sha256:<digest> (tag must not be latest)"
        else
          printf 'qemu-image-pin: %s:%s: %s\n' "${rel}" "$((j + 1))" "${resolved}"
        fi
      fi
    fi
    j=$((j + 1))
  done
  if [[ "${found}" -eq 0 ]]; then
    note_fail "${rel}:$((uses_idx + 1)): setup-qemu-action image input is unset; the default docker.io/tonistiigi/binfmt:latest floats"
  fi
}

check_file() {
  local file="$1" rel i trimmed block_indent ind
  rel="${file#"${root}/"}"
  mapfile -t lines <"${file}"
  block_indent=-1
  for i in "${!lines[@]}"; do
    trimmed="$(left_trim "${lines[${i}]}")"
    if ((block_indent >= 0)); then
      if [[ -z "${trimmed}" ]]; then
        continue
      fi
      ind="$(indent_of "${lines[${i}]}")"
      if ((ind > block_indent)); then
        continue
      fi
      block_indent=-1
    fi
    [[ -z "${trimmed}" || "${trimmed}" == \#* ]] && continue
    if split_key "${trimmed}" && is_block_scalar "${val}"; then
      block_indent="$(indent_of "${lines[${i}]}")"
    fi
    if is_qemu_use "${trimmed}"; then
      check_use "${rel}" "${i}"
    fi
  done
}

while IFS= read -r file; do
  [[ -n "${file}" ]] || continue
  check_file "${file}"
done <"${list}"

if [[ "${fail}" -ne 0 ]]; then
  exit 1
fi
echo "qemu-image-pin: PASS"
