#!/usr/bin/env bash
# Fail when a Dockerfile golang stage is older than the go.mod toolchain.
#
# Official golang images set GOTOOLCHAIN=local, so a build in that image
# ignores go.mod's toolchain line and ships the image's stdlib. govulncheck
# on source can pass while the image is older.
#
# A stage counts when the image is the official golang image, with an
# optional registry host, an optional single extra path component, and an
# optional library/ namespace:
#   golang
#   library/golang
#   <registry-host>/golang
#   <registry-host>/library/golang
#   <registry-host>/<component>/library/golang
# The last form is the ECR Public mirror
# public.ecr.aws/docker/library/golang. A registry host contains "." or ":"
# or is "localhost" (Docker's registry grammar). "myteam/golang" and
# "<host>/<component>/golang" (no library/ namespace) are different images
# and are ignored. A digest with no tag (golang@sha256:...) has nothing to
# compare and fails closed. Continuations are joined the way BuildKit joins
# them: a leading parser directive `# escape=\`` selects backtick, otherwise
# the escape token is backslash. Heredoc bodies opened by RUN, COPY, or ADD
# are not instructions and are not joined. Scanned names: Dockerfile,
# Dockerfile.*, *.Dockerfile, Containerfile, Containerfile.*, *.Containerfile,
# in any case.
set -euo pipefail

if [[ $# -gt 1 ]]; then
  echo "usage: scripts/ci/go-toolchain-match.sh [root]" >&2
  exit 2
fi

if [[ $# -eq 1 ]]; then
  root="$(cd "$1" && pwd)"
else
  root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
fi

gomod="${root}/go.mod"
if [[ ! -f "${gomod}" ]]; then
  echo "go-toolchain-match: no go.mod at ${gomod}" >&2
  exit 2
fi

# Tag is VERSION[-variant][@digest]. A missing patch (golang:1.26) compares
# as 1.26.0: the floating minor tag does not name the stdlib that
# GOTOOLCHAIN=local will compile with.
version_ok() {
  [[ "$1" =~ ^[0-9]+(\.[0-9]+){0,2}$ ]]
}

parse_version() {
  local tag="${1%%@*}"
  tag="${tag%%-*}"
  if ! version_ok "${tag}"; then
    return 1
  fi
  printf '%s\n' "${tag}"
}

version_less() {
  local a1 a2 a3 b1 b2 b3
  IFS=. read -r a1 a2 a3 <<<"$1"
  IFS=. read -r b1 b2 b3 <<<"$2"
  a1="${a1:-0}"
  a2="${a2:-0}"
  a3="${a3:-0}"
  b1="${b1:-0}"
  b2="${b2:-0}"
  b3="${b3:-0}"
  if ((10#$a1 < 10#$b1)); then
    return 0
  fi
  if ((10#$a1 > 10#$b1)); then
    return 1
  fi
  if ((10#$a2 < 10#$b2)); then
    return 0
  fi
  if ((10#$a2 > 10#$b2)); then
    return 1
  fi
  if ((10#$a3 < 10#$b3)); then
    return 0
  fi
  return 1
}

required_version() {
  local line key value toolchain="" gover=""
  while IFS= read -r line || [[ -n "${line}" ]]; do
    line="${line%$'\r'}"
    line="${line#"${line%%[![:space:]]*}"}"
    line="${line%%#*}"
    line="${line%"${line##*[![:space:]]}"}"
    [[ -z "${line}" ]] && continue
    read -r key value _ <<<"${line}"
    case "${key}" in
      toolchain)
        if [[ -z "${toolchain}" ]]; then
          toolchain="${value#go}"
        fi
        ;;
      go)
        if [[ -z "${gover}" && "${value}" =~ ^[0-9] ]]; then
          gover="${value}"
        fi
        ;;
    esac
  done <"$1"
  if [[ -n "${toolchain}" ]]; then
    printf '%s\n' "${toolchain}"
    return 0
  fi
  if [[ -n "${gover}" ]]; then
    printf '%s\n' "${gover}"
    return 0
  fi
  echo "go-toolchain-match: ${1} has no toolchain or go version" >&2
  return 1
}

if ! required="$(required_version "${gomod}")"; then
  exit 2
fi
if ! version_ok "${required}"; then
  echo "go-toolchain-match: unparseable go.mod version ${required}" >&2
  exit 2
fi

echo "go-toolchain-match: require >= ${required}"

fail=0
stages=0

# True when name is the official golang image. See the file header.
is_official_golang() {
  local name="$1" first rest extra
  case "${name}" in
    golang | library/golang)
      return 0
      ;;
  esac
  case "${name}" in
    */*) ;;
    *) return 1 ;;
  esac
  first="${name%%/*}"
  rest="${name#*/}"
  # Docker: the first component is a registry only when it is a host.
  case "${first}" in
    *.* | *:* | localhost) ;;
    *) return 1 ;;
  esac
  case "${rest}" in
    golang | library/golang)
      return 0
      ;;
    */library/golang)
      extra="${rest%/library/golang}"
      # Exactly one extra component: public.ecr.aws/docker/library/golang.
      case "${extra}" in
        */* | "") return 1 ;;
      esac
      return 0
      ;;
  esac
  return 1
}

# Print the tag of an official golang image. Empty means digest-only or
# untagged. Return 1 when image is not that official image.
golang_tag() {
  local ref="${1%%@*}" last name tag
  last="${ref##*/}"
  if [[ "${last}" == *:* ]]; then
    tag="${last#*:}"
    # %:* is the tag colon. A registry port colon sits in an earlier component.
    name="${ref%:*}"
  else
    tag=""
    name="${ref}"
  fi
  if ! is_official_golang "${name}"; then
    return 1
  fi
  printf '%s\n' "${tag}"
}

# Print line with a trailing continuation marker removed. Return 0 when the
# line continues. BuildKit continues on the escape token when it is the last
# non-blank character and is not itself escaped, then drops that token and
# any spaces or tabs after it. The token is backslash unless a leading
# `# escape=\`` parser directive selected backtick.
strip_continuation() {
  local line="$1" esc="$2" rest last prev
  rest="${line%"${line##*[![:blank:]]}"}"
  if [[ -z "${rest}" ]]; then
    printf '%s\n' "${line}"
    return 1
  fi
  last="${rest: -1}"
  if [[ "${last}" != "${esc}" ]]; then
    printf '%s\n' "${line}"
    return 1
  fi
  if [[ "${#rest}" -ge 2 ]]; then
    prev="${rest: -2:1}"
    if [[ "${prev}" == "${esc}" ]]; then
      printf '%s\n' "${line}"
      return 1
    fi
  fi
  printf '%s\n' "${rest%"${esc}"}"
  return 0
}

# Print "key<US>value" when line is a parser directive BuildKit would accept
# at the top of a Dockerfile (syntax, escape, or check). A non-directive
# ends that scan; the caller decides.
parse_directive_line() {
  local line="$1" trimmed key value
  trimmed="${line#"${line%%[![:space:]]*}"}"
  [[ "${trimmed}" == \#* ]] || return 1
  trimmed="${trimmed#\#}"
  trimmed="${trimmed#"${trimmed%%[![:space:]]*}"}"
  [[ "${trimmed}" =~ ^([a-zA-Z][a-zA-Z0-9]*)[[:space:]]*=[[:space:]]*(.+)$ ]] || return 1
  key="$(printf '%s' "${BASH_REMATCH[1]}" | tr '[:upper:]' '[:lower:]')"
  value="${BASH_REMATCH[2]}"
  value="${value%"${value##*[![:space:]]}"}"
  case "${key}" in
    syntax | escape | check) ;;
    *) return 1 ;;
  esac
  printf '%s\037%s\n' "${key}" "${value}"
}

# Append shell words of $1 to the named array. Quotes group a word and stay
# in it so a heredoc introducer still shows its quotation marks. A backslash
# outside single quotes escapes the next character.
append_shell_words() {
  local s="$1"
  local -n dest="$2"
  local i=0 n c state word backslash
  n="${#s}"
  state="normal"
  word=""
  backslash=$'\\'
  while [[ "${i}" -lt "${n}" ]]; do
    c="${s:i:1}"
    case "${state}" in
      normal)
        case "${c}" in
          [[:space:]])
            if [[ -n "${word}" ]]; then
              dest+=("${word}")
              word=""
            fi
            ;;
          "'")
            state="single"
            word+="${c}"
            ;;
          '"')
            state="double"
            word+="${c}"
            ;;
          "${backslash}")
            word+="${c}"
            i=$((i + 1))
            if [[ "${i}" -lt "${n}" ]]; then
              word+="${s:i:1}"
            fi
            ;;
          *)
            word+="${c}"
            ;;
        esac
        ;;
      single)
        word+="${c}"
        if [[ "${c}" == "'" ]]; then
          state="normal"
        fi
        ;;
      double)
        word+="${c}"
        if [[ "${c}" == "${backslash}" ]]; then
          i=$((i + 1))
          if [[ "${i}" -lt "${n}" ]]; then
            word+="${s:i:1}"
          fi
        elif [[ "${c}" == '"' ]]; then
          state="normal"
        fi
        ;;
    esac
    i=$((i + 1))
  done
  if [[ -n "${word}" ]]; then
    dest+=("${word}")
  fi
}

# Print the heredoc terminator for the text after <<[-]. Return 1 when the
# word is not one plain or fully quoted token, so the caller does not skip
# later instructions on a guess.
heredoc_terminator() {
  local rest="$1" inner quote backslash
  backslash=$'\\'
  if [[ -n "${rest}" && "${rest}" != *[[:space:]]* && "${rest}" != *'"'* && "${rest}" != *"'"* && "${rest}" != *"${backslash}"* && "${rest}" != *'<'* ]]; then
    printf '%s\n' "${rest}"
    return 0
  fi
  if [[ "${rest}" == '"'*'"' ]]; then
    quote='"'
  elif [[ "${rest}" == "'"*'"' ]]; then
    quote="'"
  else
    return 1
  fi
  inner="${rest#"${quote}"}"
  inner="${inner%"${quote}"}"
  if [[ -z "${inner}" || "${inner}" == *"${quote}"* || "${inner}" == *"${backslash}"* ]]; then
    return 1
  fi
  if [[ "${rest}" != "${quote}${inner}${quote}" ]]; then
    return 1
  fi
  printf '%s\n' "${inner}"
}

# Print one "chomp<US>name" line per heredoc on a completed instruction.
# BuildKit only reads heredoc bodies from RUN, COPY, and ADD (and those
# commands under ONBUILD), and not from the JSON exec form.
extract_heredocs() {
  local line="$1"
  local -a words=()
  local cmd i w rest chomp name heredoc_re
  heredoc_re='^([0-9]*)<<(-?)[[:space:]]*(.*)$'
  append_shell_words "${line}" words
  if [[ "${#words[@]}" -eq 0 ]]; then
    return 0
  fi
  cmd="$(printf '%s' "${words[0]}" | tr '[:upper:]' '[:lower:]')"
  i=1
  if [[ "${cmd}" == "onbuild" ]]; then
    if [[ "${#words[@]}" -lt 2 ]]; then
      return 0
    fi
    cmd="$(printf '%s' "${words[1]}" | tr '[:upper:]' '[:lower:]')"
    i=2
  fi
  case "${cmd}" in
    run | copy | add) ;;
    *) return 0 ;;
  esac
  while [[ "${i}" -lt "${#words[@]}" && "${words[${i}]}" == --* ]]; do
    i=$((i + 1))
  done
  if [[ "${i}" -lt "${#words[@]}" && "${words[${i}]}" == '['* ]]; then
    return 0
  fi
  while [[ "${i}" -lt "${#words[@]}" ]]; do
    w="${words[${i}]}"
    i=$((i + 1))
    if [[ ! "${w}" =~ ${heredoc_re} ]]; then
      continue
    fi
    rest="${BASH_REMATCH[3]}"
    if [[ -z "${rest}" || "${rest}" == *'<'* ]]; then
      continue
    fi
    chomp=0
    if [[ "${BASH_REMATCH[2]}" == "-" ]]; then
      chomp=1
    fi
    if ! name="$(heredoc_terminator "${rest}")"; then
      continue
    fi
    printf '%s\037%s\n' "${chomp}" "${name}"
  done
}

# Return 0 when line is the terminator for a "chomp<US>name" spec.
# `<<-` allows leading tabs on the terminator line; other forms are exact.
heredoc_body_ends() {
  local line="$1" spec="$2" flag name candidate us
  us=$'\037'
  flag="${spec%%"${us}"*}"
  name="${spec#*"${us}"}"
  candidate="${line}"
  if [[ "${flag}" == "1" ]]; then
    candidate="${candidate#"${candidate%%[!$'\t']*}"}"
  fi
  [[ "${candidate}" == "${name}" ]]
}

is_comment_line() {
  local line="$1" trimmed
  trimmed="${line#"${line%%[![:space:]]*}"}"
  [[ "${trimmed}" == \#* ]]
}

is_blank_line() {
  [[ -z "${1//[[:space:]]/}" ]]
}

check_instruction() {
  local rel="$1" start="$2" logical="$3"
  local trimmed head rest image image_lc image_tag ver
  trimmed="${logical#"${logical%%[![:space:]]*}"}"
  [[ -z "${trimmed}" || "${trimmed}" == \#* ]] && return 0
  head="${trimmed%%[[:space:]]*}"
  head="$(printf '%s' "${head}" | tr '[:upper:]' '[:lower:]')"
  [[ "${head}" == "from" ]] || return 0
  rest="${trimmed#[Ff][Rr][Oo][Mm]}"
  rest="${rest#"${rest%%[![:space:]]*}"}"
  while [[ "${rest}" == --* ]]; do
    if [[ "${rest}" != *[[:space:]]* ]]; then
      rest=""
      break
    fi
    rest="${rest#*[[:space:]]}"
    rest="${rest#"${rest%%[![:space:]]*}"}"
  done
  [[ -z "${rest}" ]] && return 0
  image="${rest%%[[:space:]]*}"
  image_lc="$(printf '%s' "${image}" | tr '[:upper:]' '[:lower:]')"
  if ! image_tag="$(golang_tag "${image_lc}")"; then
    return 0
  fi
  stages=$((stages + 1))
  # latest, a build-arg, a digest with no tag, or any non-numeric tag does
  # not name the stdlib GOTOOLCHAIN=local will compile with.
  if [[ -z "${image_tag}" ]] || ! ver="$(parse_version "${image_tag}")"; then
    echo "go-toolchain-match: FAIL ${rel}:${start}: unparseable golang image ${image}" >&2
    fail=1
    return 0
  fi
  if version_less "${ver}" "${required}"; then
    echo "go-toolchain-match: FAIL ${rel}:${start}: ${image} (${ver}) is older than ${required}" >&2
    fail=1
    return 0
  fi
  echo "go-toolchain-match: ${rel}:${start}: ${image} (${ver}) >= ${required}"
}

check_file() {
  local file="$1"
  local rel n=0 line start=0 continued=0 logical="" stripped=""
  local directives_done=0 escape_set=0 spec key value
  local backslash backtick escape
  local -a heredocs=()
  backslash=$'\\'
  backtick='`'
  escape="${backslash}"
  rel="${file#"${root}/"}"
  while IFS= read -r line || [[ -n "${line}" ]]; do
    n=$((n + 1))
    line="${line%$'\r'}"
    # Parser directives are only recognized before the first comment, blank
    # line, or instruction. A later `# escape=` is an ordinary comment.
    if [[ "${directives_done}" -eq 0 ]]; then
      if spec="$(parse_directive_line "${line}")"; then
        key="${spec%%$'\037'*}"
        value="${spec#*$'\037'}"
        if [[ "${key}" == "escape" && "${escape_set}" -eq 0 ]]; then
          if [[ "${value}" == "${backslash}" || "${value}" == "${backtick}" ]]; then
            escape="${value}"
          fi
          escape_set=1
        fi
        continue
      fi
      directives_done=1
    fi
    # A heredoc body is not instructions. Do not join continuations inside
    # it, and do not classify a FROM there as a stage.
    if [[ "${#heredocs[@]}" -gt 0 ]]; then
      if heredoc_body_ends "${line}" "${heredocs[0]}"; then
        heredocs=("${heredocs[@]:1}")
      fi
      continue
    fi
    # A full-line comment is discarded before continuation detection, so an
    # escape token on a comment does not swallow the next instruction. A
    # comment in the middle of a continued instruction is skipped and the
    # continuation stays open.
    if is_comment_line "${line}"; then
      continue
    fi
    if stripped="$(strip_continuation "${line}" "${escape}")"; then
      if [[ "${continued}" -eq 0 ]]; then
        start="${n}"
        logical=""
      fi
      logical="${logical}${stripped}"
      continued=1
      continue
    fi
    # Blank lines are not instructions. An empty continuation line stays
    # open; BuildKit warns and keeps reading.
    if is_blank_line "${stripped}"; then
      continue
    fi
    if [[ "${continued}" -eq 0 ]]; then
      start="${n}"
      logical="${stripped}"
    else
      logical="${logical}${stripped}"
    fi
    continued=0
    check_instruction "${rel}" "${start}" "${logical}"
    heredocs=()
    while IFS= read -r spec; do
      [[ -z "${spec}" ]] && continue
      heredocs+=("${spec}")
    done < <(extract_heredocs "${logical}")
    logical=""
  done <"${file}"
  if [[ "${continued}" -eq 1 ]]; then
    check_instruction "${rel}" "${start}" "${logical}"
  fi
}

list="$(mktemp)"
trap 'rm -f "${list}"' EXIT
if ! (
  cd "${root}"
  find . \( -path './.git' -o -path '*/.work' \) -prune \
    -o \( -type f \( \
    -iname 'dockerfile' -o -iname 'dockerfile.*' -o -iname '*.dockerfile' \
    -o -iname 'containerfile' -o -iname 'containerfile.*' -o -iname '*.containerfile' \
    \) \) -print0 >"${list}"
); then
  echo "go-toolchain-match: find failed under ${root}" >&2
  exit 2
fi

while IFS= read -r -d '' file; do
  check_file "${root}/${file#./}"
done <"${list}"

if [[ "${stages}" -eq 0 ]]; then
  echo "go-toolchain-match: no FROM golang stages"
fi
if [[ "${fail}" -ne 0 ]]; then
  exit 1
fi
echo "go-toolchain-match: PASS"
