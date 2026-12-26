#!/usr/bin/env bash
# shellcheck disable=SC2016
# Install jitguard from a signed GitHub Release on macOS and Linux.
set -euo pipefail

release_signing_key_asset='jitguard-cli-signing-key.asc'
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
the GPG signature on SHA256SUMS with the published release signing key, verifies
the archive SHA-256 checksum, and installs jitguard.

Options:
  --version <version>   Release tag or version to install (default: latest)
  --dir <directory>     Installation directory (default: $HOME/.local/bin,
                        or /usr/local/bin when run as root)
  -h, --help            Show this help

Environment:
  JITGUARD_INSTALL_VERSION             Default version to install
  JITGUARD_INSTALL_DIR                 Default installation directory
  JITGUARD_INSTALL_NO_PATH_UPDATE=1    Do not update shell profiles
  JITGUARD_INSTALL_SIGNING_FINGERPRINT Optional expected GPG fingerprint
  JITGUARD_INSTALL_BASE_URL            Release base URL override

Requirements: curl, gpg, unzip, and sha256sum or shasum.
EOF
}

require_command() {
  command -v "$1" >/dev/null 2>&1 || fail "required command '$1' not found; install it and retry"
}

fill_template() {
  local template="$1" version="$2" os="${3:-}" arch="${4:-}"
  template="${template//'${version}'/$version}"
  template="${template//'${os}'/$os}"
  template="${template//'${arch}'/$arch}"
  printf '%s' "$template"
}

normalize_fingerprint() {
  printf '%s' "$1" | tr -d '[:space:]' | sed 's/^0[xX]//' | tr 'a-f' 'A-F'
}

shell_quote() {
  printf '%q' "$1"
}

fish_quote() {
  local value="$1"
  value="${value//\\/\\\\}"
  value="${value//\'/\\\'}"
  printf "'%s'" "$value"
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
      fail "unsupported operating system '$os_name'; this installer supports macOS and Linux (on Windows use scripts/install.ps1)"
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
  if [ -n "${XDG_BIN_HOME:-}" ]; then
    install_dir="$XDG_BIN_HOME"
  elif [ "$(id -u)" = "0" ] && [ -w /usr/local/bin ]; then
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
  if ! grep -Eq "$release_version_pattern" <<<"$version"; then
    fail "invalid release version '$version'"
  fi
  tag="v$version"
}

setup_workdir() {
  tmp_root="${TMPDIR:-/tmp}"
  tmp_root="${tmp_root%/}"
  tmp_dir="$(mktemp -d "${tmp_root}/jitguard-install.XXXXXX")" || fail "failed to create a temporary directory"
  gnupg_home="$tmp_dir/gnupg"
  mkdir -m 700 "$gnupg_home"
  export GNUPGHOME="$gnupg_home"
  trap cleanup EXIT
}

cleanup() {
  if command -v gpgconf >/dev/null 2>&1; then
    gpgconf --homedir "$gnupg_home" --kill all >/dev/null 2>&1 || true
  fi
  rm -rf "$tmp_dir" 2>/dev/null || true
}

download_file() {
  local url="$1"
  local output="$2"
  curl --fail --silent --show-error --location --retry 3 --retry-delay 1 --output "$output" "$url" ||
    fail "failed to download ${url}"
}

verify_signature() {
  local signature="$1" checksum="$2" public_key="$3"
  local status_file="$tmp_dir/gpg.status" stderr_file="$tmp_dir/gpg.stderr"
  local valid_lines count valid_fpr primary_fpr expected_fpr

  gpg --batch --quiet --import "$public_key" >/dev/null 2>&1 ||
    fail "failed to import the release signing key from ${public_key_file}"
  if ! gpg --batch --quiet --status-fd 1 --verify "$signature" "$checksum" >"$status_file" 2>"$stderr_file"; then
    cat "$stderr_file" >&2 || true
    fail "GPG signature verification failed for ${checksum_file}"
  fi
  valid_lines="$(awk '$1=="[GNUPG:]" && $2=="VALIDSIG"' "$status_file")"
  count="$(printf '%s\n' "$valid_lines" | awk 'NF { count++ } END { print count + 0 }')"
  if [ "$count" -ne 1 ]; then
    fail "expected exactly one valid GPG signature for ${checksum_file}, found ${count}"
  fi
  valid_fpr="$(printf '%s\n' "$valid_lines" | awk '{ print toupper($3) }')"
  primary_fpr="$(printf '%s\n' "$valid_lines" | awk '{ print toupper($NF) }')"
  [ -n "$valid_fpr" ] || fail "could not read the signing key fingerprint from GPG output"

  expected_fpr="${JITGUARD_INSTALL_SIGNING_FINGERPRINT:-}"
  if [ -n "$expected_fpr" ]; then
    expected_fpr="$(normalize_fingerprint "$expected_fpr")"
    [ -n "$expected_fpr" ] || fail "JITGUARD_INSTALL_SIGNING_FINGERPRINT is empty after normalisation"
    if [ "$valid_fpr" != "$expected_fpr" ] && [ "$primary_fpr" != "$expected_fpr" ]; then
      fail "signing key fingerprint mismatch: expected ${expected_fpr}, got ${valid_fpr}"
    fi
  fi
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
  grep -Eq '^[0-9a-f]{64}$' <<<"$expected_hash" ||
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
  local dir="$1" entry
  local entries=()
  IFS=':' read -r -a entries <<<"${PATH:-}"
  for entry in "${entries[@]}"; do
    if [ "$entry" = "$dir" ]; then
      return 0
    fi
  done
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

select_profiles() {
  local shell_name="${1:-}" home="$2" name
  shell_name="$(printf '%s' "${shell_name##*/}" | tr '[:upper:]' '[:lower:]')"
  profiles=()
  case "$shell_name" in
    zsh)
      profiles+=("${home}/.zprofile")
      if [ -e "${home}/.zshrc" ]; then
        profiles+=("${home}/.zshrc")
      fi
      ;;
    bash)
      profiles+=("${home}/.profile")
      for name in .bashrc .bash_profile; do
        if [ -e "${home}/${name}" ]; then
          profiles+=("${home}/${name}")
        fi
      done
      ;;
    fish)
      profiles+=("${home}/.config/fish/config.fish")
      ;;
    *)
      profiles+=("${home}/.profile")
      ;;
  esac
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
  local path="$1" home="$2"
  if [ "${path#"${home}/"}" != "$path" ]; then
    printf '%s/%s' '~' "${path#"${home}/"}"
  else
    printf '%s' "$path"
  fi
}

join_by_comma() {
  local first=1 item
  for item in "$@"; do
    if [ "$first" -eq 1 ]; then
      first=0
    else
      printf ', '
    fi
    printf '%s' "$item"
  done
}

update_path() {
  local dir="$1"
  if path_contains_dir "$dir"; then
    return 0
  fi

  local syntax path_line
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

  select_profiles "${SHELL:-}" "$HOME"
  local added=() present=() profile status=0 display
  for profile in "${profiles[@]}"; do
    if add_profile_line "$profile" "$path_line"; then
      added+=("$(profile_display_name "$profile" "$HOME")")
    else
      status=$?
      if [ "$status" -eq 2 ]; then
        present+=("$(profile_display_name "$profile" "$HOME")")
      fi
    fi
  done

  if [ "${#added[@]}" -gt 0 ]; then
    display="$(join_by_comma "${added[@]}")"
    printf 'Added %s to your PATH in %s. Open a new shell or run:\n  %s\n' "$dir" "$display" "$path_line" >&2
  elif [ "${#present[@]}" -gt 0 ]; then
    display="$(join_by_comma "${present[@]}")"
    printf '%s is already configured on PATH in %s. Open a new shell or run:\n  %s\n' "$dir" "$display" "$path_line" >&2
  else
    printf 'Note: %s is not on your PATH and your shell profile could not be updated. Add it with:\n  %s\n' "$dir" "$path_line" >&2
  fi
}

main() {
  version="${JITGUARD_INSTALL_VERSION:-${JITGUARD_VERSION:-}}"
  install_dir="${JITGUARD_INSTALL_DIR:-}"
  base_url="${JITGUARD_INSTALL_BASE_URL:-https://github.com/JITGuard/jitguard-cli/releases}"

  parse_args "$@"

  require_command curl
  require_command gpg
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
  signature_file="${checksum_file}.sig"
  public_key_file="$release_signing_key_asset"

  setup_workdir
  release_url="${base_url}/download/${tag}"
  download_file "${release_url}/${checksum_file}" "$tmp_dir/$checksum_file"
  download_file "${release_url}/${signature_file}" "$tmp_dir/$signature_file"
  download_file "${release_url}/${public_key_file}" "$tmp_dir/$public_key_file"
  verify_signature "$tmp_dir/$signature_file" "$tmp_dir/$checksum_file" "$tmp_dir/$public_key_file"

  download_file "${release_url}/${archive_file}" "$tmp_dir/$archive_file"
  verify_archive_checksum "$tmp_dir/$checksum_file" "$tmp_dir/$archive_file" "$archive_file"
  extract_and_install "$tmp_dir/$archive_file" "$archive_file"

  installed_path="$install_dir/jitguard"
  update_path "$install_dir"

  printf 'Installed jitguard %s to %s\n' "$version" "$installed_path"
  printf 'Next: run "jitguard login" and confirm the code in Slack with /jit enroll <code>.\n'
}

main "$@"
