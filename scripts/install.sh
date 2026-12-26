#!/usr/bin/env bash
# shellcheck disable=SC2016
# Install jitguard from a GitHub Release on macOS and Linux.
set -eu

release_archive_template='jitguard_${version}_${os}_${arch}.zip'
release_checksum_template='jitguard_${version}_SHA256SUMS'
release_version_pattern='^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?([+][0-9A-Za-z.-]+)?$'

fail() {
  printf 'install.sh: error: %s\n' "$*" >&2
  exit 1
}

usage() {
  cat <<'EOF'
Usage: install.sh [--version <version>] [--dir <directory>]

Downloads the matching jitguard release archive from GitHub Releases, verifies
its SHA-256 checksum against SHA256SUMS, and installs jitguard.

Options:
  --version <version>   Release tag or version to install (default: latest)
  --dir <directory>     Installation directory (default: $HOME/.local/bin,
                        or /usr/local/bin when run as root)
  -h, --help            Show this help

Environment:
  JITGUARD_VERSION                    Default version to install
  JITGUARD_INSTALL_DIR                Default installation directory
  JITGUARD_INSTALL_NO_PATH_UPDATE=1   Do not update shell profiles
  JITGUARD_INSTALL_BASE_URL           Release base URL override

Requirements: curl, unzip, and sha256sum or shasum.
EOF
}

require_command() {
  command -v "$1" >/dev/null 2>&1 || fail "required command '$1' not found; install it and retry"
}

fill_template() {
  local template="$1" version="$2" os="${3:-}" arch="${4:-}"
  printf '%s' "$template" | sed \
    -e "s|\${version}|${version}|g" \
    -e "s|\${os}|${os}|g" \
    -e "s|\${arch}|${arch}|g"
}

shell_quote() {
  printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"
}

fish_quote() {
  printf "'%s'" "$(printf '%s' "$1" | sed "s/\\\\/\\\\\\\\/g; s/'/\\\\'/g")"
}

parse_args() {
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --version)
        [ "$#" -ge 2 ] || fail "--version requires a value"
        version="$2"
        shift 2
        ;;
      --version=*)
        version="${1#*=}"
        shift
        ;;
      --dir|--install-dir)
        [ "$#" -ge 2 ] || fail "--dir requires a value"
        install_dir="$2"
        shift 2
        ;;
      --dir=*|--install-dir=*)
        install_dir="${1#*=}"
        shift
        ;;
      -h|--help)
        usage
        exit 0
        ;;
      *)
        fail "unknown argument: $1 (try --help)"
        ;;
    esac
  done
}

detect_platform() {
  os_name="${JITGUARD_INSTALL_OS:-$(uname -s)}"
  arch_name="${JITGUARD_INSTALL_ARCH:-$(uname -m)}"
  case "$os_name" in
    Linux|linux)
      os=linux
      ;;
    Darwin|darwin)
      os=darwin
      ;;
    *)
      fail "unsupported operating system '$os_name'; this installer supports macOS and Linux (on Windows use scripts/install.ps1 or download the release zip)"
      ;;
  esac
  case "$arch_name" in
    x86_64|amd64|X64)
      arch=amd64
      ;;
    arm64|aarch64|ARM64)
      arch=arm64
      ;;
    *)
      fail "unsupported architecture '$arch_name'; supported architectures are amd64 and arm64"
      ;;
  esac
}

resolve_install_dir() {
  if [ -n "$install_dir" ]; then
    return 0
  fi
  if [ "$(id -u)" = "0" ] && [ -w /usr/local/bin ]; then
    install_dir=/usr/local/bin
  else
    [ -n "${HOME:-}" ] || fail "HOME is not set; pass --dir or set JITGUARD_INSTALL_DIR"
    install_dir="$HOME/.local/bin"
  fi
}

validate_install_dir() {
  local dir="$1"
  if [ -z "$dir" ]; then
    fail "invalid installation directory: empty path"
  fi
  case "$dir" in
    -*)
      fail "invalid installation directory '${dir}': must not start with '-'"
      ;;
    *[[:cntrl:]]*)
      fail "invalid installation directory '${dir}': control characters are not allowed"
      ;;
    *'"'*|*'$'*|*'`'*|*'*'*|*'?'*|*'['*|*']'*|*':'*|*';'*)
      fail "invalid installation directory '${dir}': contains unsupported characters"
      ;;
  esac
}

resolve_version() {
  if [ -z "$version" ]; then
    latest_url="$(curl --fail --silent --show-error --location --output /dev/null --write-out '%{url_effective}' "${base_url}/latest")" ||
      fail "failed to resolve the latest release from ${base_url}/latest"
    latest_url="${latest_url%/}"
    tag="${latest_url##*/}"
  else
    tag="$version"
  fi
  case "$tag" in
    v*) ;;
    *) tag="v$tag" ;;
  esac
  version="${tag#v}"
  printf '%s\n' "$version" | grep -Eq "$release_version_pattern" ||
    fail "invalid release version '$version'"
  tag="v$version"
}

setup_workdir() {
  tmp_root="${TMPDIR:-/tmp}"
  tmp_root="${tmp_root%/}"
  tmp_dir="$(mktemp -d "${tmp_root}/jitguard-install.XXXXXX")" || fail "failed to create a temporary directory"
  trap cleanup 0
}

cleanup() {
  rm -rf "$tmp_dir" 2>/dev/null || true
}

download_file() {
  local url="$1"
  local output="$2"
  curl --fail --silent --show-error --location --retry 3 --retry-delay 1 --output "$output" "$url" ||
    fail "failed to download ${url}"
}

verify_archive_checksum() {
  local checksum_path="$1" archive_path="$2" archive_name="$3"
  local checksum_matches match_count expected_hash actual_hash
  checksum_matches="$(awk -v name="$archive_name" '{
    candidate = $2
    sub(/^\*/, "", candidate)
    if (candidate == name) print $1
  }' "$checksum_path")"
  match_count="$(printf '%s\n' "$checksum_matches" | awk 'NF { count++ } END { print count + 0 }')"
  [ "$match_count" -eq 1 ] ||
    fail "expected exactly one checksum entry for ${archive_name} in ${checksum_file}, found ${match_count}"
  expected_hash="$(printf '%s\n' "$checksum_matches" | tr 'A-F' 'a-f')"
  printf '%s\n' "$expected_hash" | grep -Eq '^[0-9a-f]{64}$' ||
    fail "invalid SHA-256 digest for ${archive_name} in ${checksum_file}"
  actual_hash="$(hash_file "$archive_path" | tr 'A-F' 'a-f')"
  [ "$actual_hash" = "$expected_hash" ] ||
    fail "checksum mismatch for ${archive_name}: expected ${expected_hash}, got ${actual_hash}"
}

hash_file() {
  if [ "$sha_tool" = "sha256sum" ]; then
    "$sha_tool" "$1" | awk '{print $1}'
  else
    "$sha_tool" -a 256 "$1" | awk '{print $1}'
  fi
}

extract_and_install() {
  local archive_path="$1" archive_name="$2" extract_path="$tmp_dir/jitguard"
  unzip -p "$archive_path" jitguard >"$extract_path" ||
    fail "archive ${archive_name} does not contain a jitguard binary"
  [ -s "$extract_path" ] || fail "extracted jitguard binary is empty"

  mkdir -p "$install_dir" || fail "failed to create installation directory ${install_dir}"
  local staged="$install_dir/.jitguard.install.$$"
  cp "$extract_path" "$staged" || fail "failed to stage jitguard in ${install_dir}"
  chmod 0755 "$staged" || {
    rm -f "$staged"
    fail "failed to make staged jitguard executable"
  }
  mv -f "$staged" "$install_dir/jitguard" || {
    rm -f "$staged"
    fail "failed to install jitguard to ${install_dir}"
  }
}

path_contains_dir() {
  local dir="$1"
  case ":${PATH:-}:" in
    *":${dir}:"*) return 0 ;;
  esac
  return 1
}

path_syntax_for_shell() {
  local shell_name="${1:-}"
  shell_name="$(printf '%s' "${shell_name##*/}" | tr '[:upper:]' '[:lower:]')"
  if [ "$shell_name" = "fish" ]; then
    printf 'fish'
  else
    printf 'sh'
  fi
}

build_path_line() {
  local dir="$1" syntax="$2"
  if [ "$syntax" = "fish" ]; then
    printf 'set -gx PATH %s $PATH' "$(fish_quote "$dir")"
  else
    printf 'export PATH=%s:$PATH' "$(shell_quote "$dir")"
  fi
}

add_profile_line() {
  local profile="$1" line="$2"
  if [ -e "$profile" ] && grep -Fqx "$line" "$profile" 2>/dev/null; then
    return 2
  fi
  mkdir -p "$(dirname "$profile")" 2>/dev/null || return 1
  if [ -s "$profile" ]; then
    printf '\n' >>"$profile" || return 1
  fi
  printf '# Added by jitguard installer\n%s\n' "$line" >>"$profile" || return 1
}

profile_display_name() {
  local path="$1" home="$2" prefix
  prefix="${home}/"
  case "$path" in
    "${prefix}"*) printf '%s/%s' '~' "${path#"${prefix}"}" ;;
    *) printf '%s' "$path" ;;
  esac
}

add_profile() {
  local profile="$1" line="$2" display status=0
  display="$(profile_display_name "$profile" "$HOME")"
  add_profile_line "$profile" "$line" || status=$?
  if [ "$status" -eq 0 ]; then
    if [ -n "$added_names" ]; then
      added_names="${added_names}, "
    fi
    added_names="${added_names}${display}"
  elif [ "$status" -eq 2 ]; then
    if [ -n "$present_names" ]; then
      present_names="${present_names}, "
    fi
    present_names="${present_names}${display}"
  fi
}

add_profile_for_shell() {
  local shell_name="$1" home="$2" path_line="$3" name
  shell_name="$(printf '%s' "${shell_name##*/}" | tr '[:upper:]' '[:lower:]')"
  case "$shell_name" in
    zsh)
      add_profile "${home}/.zprofile" "$path_line"
      if [ -e "${home}/.zshrc" ]; then
        add_profile "${home}/.zshrc" "$path_line"
      fi
      ;;
    bash)
      add_profile "${home}/.profile" "$path_line"
      for name in .bashrc .bash_profile; do
        if [ -e "${home}/${name}" ]; then
          add_profile "${home}/${name}" "$path_line"
        fi
      done
      ;;
    fish)
      add_profile "${home}/.config/fish/config.fish" "$path_line"
      ;;
    *)
      add_profile "${home}/.profile" "$path_line"
      ;;
  esac
}

update_path() {
  local dir="$1" syntax path_line
  if path_contains_dir "$dir"; then
    return 0
  fi

  syntax="$(path_syntax_for_shell "${SHELL:-}")"
  path_line="$(build_path_line "$dir" "$syntax")"

  if [ "${JITGUARD_INSTALL_NO_PATH_UPDATE:-0}" = "1" ]; then
    printf 'Note: %s is not on your PATH. Add it with:\n  %s\n' "$dir" "$path_line" >&2
    return 0
  fi
  if [ -z "${HOME:-}" ]; then
    printf 'Note: %s is not on your PATH. Set HOME or add it manually:\n  %s\n' "$dir" "$path_line" >&2
    return 0
  fi

  added_names=''
  present_names=''
  add_profile_for_shell "${SHELL:-}" "$HOME" "$path_line"

  if [ -n "$added_names" ]; then
    printf 'Added %s to your PATH in %s. Open a new shell or run:\n  %s\n' "$dir" "$added_names" "$path_line" >&2
  elif [ -n "$present_names" ]; then
    printf '%s is already configured on PATH in %s. Open a new shell or run:\n  %s\n' "$dir" "$present_names" "$path_line" >&2
  else
    printf 'Note: %s is not on your PATH and your shell profile could not be updated. Add it with:\n  %s\n' "$dir" "$path_line" >&2
  fi
}

main() {
  version="${JITGUARD_VERSION:-}"
  install_dir="${JITGUARD_INSTALL_DIR:-}"
  base_url="${JITGUARD_INSTALL_BASE_URL:-https://github.com/JITGuard/jitguard-cli/releases}"

  parse_args "$@"

  require_command curl
  require_command unzip

  if command -v sha256sum >/dev/null 2>&1; then
    sha_tool=sha256sum
  elif command -v shasum >/dev/null 2>&1; then
    sha_tool=shasum
  else
    fail "required command 'sha256sum' or 'shasum' not found; install one and retry"
  fi

  detect_platform
  resolve_install_dir
  validate_install_dir "$install_dir"
  base_url="${base_url%/}"
  resolve_version

  archive_file="$(fill_template "$release_archive_template" "$version" "$os" "$arch")"
  checksum_file="$(fill_template "$release_checksum_template" "$version")"

  setup_workdir
  release_url="${base_url}/download/${tag}"
  download_file "${release_url}/${checksum_file}" "$tmp_dir/$checksum_file"
  download_file "${release_url}/${archive_file}" "$tmp_dir/$archive_file"
  verify_archive_checksum "$tmp_dir/$checksum_file" "$tmp_dir/$archive_file" "$archive_file"
  extract_and_install "$tmp_dir/$archive_file" "$archive_file"

  installed_path="$install_dir/jitguard"
  update_path "$install_dir"

  printf 'Installed jitguard %s to %s\n' "$version" "$installed_path"
  printf 'Next: run "jitguard login" and confirm the code in Slack with /jit enroll <code>.\n'
}

main "$@"
