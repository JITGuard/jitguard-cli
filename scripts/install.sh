#!/usr/bin/env bash
# Install the jitguard CLI from a GitHub Release after verifying the release
# checksum signature (GPG) and the archive checksum. Supports macOS and Linux
# on amd64 and arm64. Windows users should use scripts/install.ps1.
set -euo pipefail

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

version="${JITGUARD_INSTALL_VERSION:-${JITGUARD_VERSION:-}}"
install_dir="${JITGUARD_INSTALL_DIR:-}"
base_url="${JITGUARD_INSTALL_BASE_URL:-https://github.com/JITGuard/jitguard-cli/releases}"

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

hash_file() {
  if [ "$sha_tool" = "sha256sum" ]; then
    "$sha_tool" "$1" | awk '{print $1}'
  else
    "$sha_tool" -a 256 "$1" | awk '{print $1}'
  fi
}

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

if [ -z "$install_dir" ]; then
  if [ -n "${XDG_BIN_HOME:-}" ]; then
    install_dir="$XDG_BIN_HOME"
  elif [ "$(id -u)" = "0" ] && [ -w /usr/local/bin ]; then
    install_dir=/usr/local/bin
  else
    [ -n "${HOME:-}" ] || fail "HOME is not set; pass --dir or set JITGUARD_INSTALL_DIR"
    install_dir="$HOME/.local/bin"
  fi
fi

base_url="${base_url%/}"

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
if ! grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+([-.+][0-9A-Za-z.+-]+)?$' <<<"$version"; then
  fail "invalid release version '$version'"
fi
tag="v$version"

archive_file="jitguard_${version}_${os}_${arch}.zip"
checksum_file="jitguard_${version}_SHA256SUMS"
signature_file="${checksum_file}.sig"
public_key_file="jitguard-cli-signing-key.asc"

tmp_root="${TMPDIR:-/tmp}"
tmp_root="${tmp_root%/}"
tmp_dir="$(mktemp -d "${tmp_root}/jitguard-install.XXXXXX")" || fail "failed to create a temporary directory"
gnupg_home="$tmp_dir/gnupg"
mkdir -m 700 "$gnupg_home"
export GNUPGHOME="$gnupg_home"
cleanup() {
  if command -v gpgconf >/dev/null 2>&1; then
    gpgconf --homedir "$gnupg_home" --kill all >/dev/null 2>&1 || true
  fi
  rm -rf "$tmp_dir" 2>/dev/null || true
}
trap cleanup EXIT

download_file() {
  local url="$1"
  local output="$2"
  curl --fail --silent --show-error --location --retry 3 --retry-delay 1 --output "$output" "$url" ||
    fail "failed to download ${url}"
}

release_url="${base_url}/download/${tag}"
download_file "${release_url}/${checksum_file}" "$tmp_dir/$checksum_file"
download_file "${release_url}/${signature_file}" "$tmp_dir/$signature_file"
download_file "${release_url}/${public_key_file}" "$tmp_dir/$public_key_file"

gpg --batch --quiet --import "$tmp_dir/$public_key_file" >/dev/null 2>&1 ||
  fail "failed to import the release signing key from ${public_key_file}"
gpg --batch --quiet --status-fd 1 --verify "$tmp_dir/$signature_file" "$tmp_dir/$checksum_file" \
  >"$tmp_dir/gpg.status" 2>"$tmp_dir/gpg.stderr" || {
  cat "$tmp_dir/gpg.stderr" >&2 || true
  fail "GPG signature verification failed for ${checksum_file}"
}
grep -q '^\[GNUPG:\] VALIDSIG ' "$tmp_dir/gpg.status" ||
  fail "GPG did not report a valid signature for ${checksum_file}"

valid_fpr="$(awk '$1=="[GNUPG:]" && $2=="VALIDSIG" {print toupper($3); exit}' "$tmp_dir/gpg.status")"
primary_fpr="$(awk '$1=="[GNUPG:]" && $2=="VALIDSIG" {print toupper($NF); exit}' "$tmp_dir/gpg.status")"
[ -n "$valid_fpr" ] || fail "could not read the signing key fingerprint from GPG output"

expected_fpr="${JITGUARD_INSTALL_SIGNING_FINGERPRINT:-}"
if [ -n "$expected_fpr" ]; then
  expected_fpr="$(printf '%s' "$expected_fpr" | tr -d '[:space:]' | sed 's/^0[xX]//' | tr 'a-f' 'A-F')"
  if [ "$valid_fpr" != "$expected_fpr" ] && [ "$primary_fpr" != "$expected_fpr" ]; then
    fail "signing key fingerprint mismatch: expected ${expected_fpr}, got ${valid_fpr}"
  fi
fi

download_file "${release_url}/${archive_file}" "$tmp_dir/$archive_file"

checksum_matches="$(awk -v name="$archive_file" '{
  candidate = $2
  sub(/^\*/, "", candidate)
  if (candidate == name) print $1
}' "$tmp_dir/$checksum_file")"
match_count="$(printf '%s\n' "$checksum_matches" | awk 'NF { count++ } END { print count + 0 }')"
[ "$match_count" -eq 1 ] ||
  fail "expected exactly one checksum entry for ${archive_file} in ${checksum_file}, found ${match_count}"
expected_hash="$(printf '%s\n' "$checksum_matches" | tr 'A-F' 'a-f')"
grep -Eq '^[0-9a-f]{64}$' <<<"$expected_hash" ||
  fail "invalid SHA-256 digest for ${archive_file} in ${checksum_file}"

actual_hash="$(hash_file "$tmp_dir/$archive_file" | tr 'A-F' 'a-f')"
[ "$actual_hash" = "$expected_hash" ] ||
  fail "checksum mismatch for ${archive_file}: expected ${expected_hash}, got ${actual_hash}"

unzip -p "$tmp_dir/$archive_file" jitguard >"$tmp_dir/jitguard" ||
  fail "archive ${archive_file} does not contain a jitguard binary"
[ -s "$tmp_dir/jitguard" ] || fail "extracted jitguard binary is empty"

mkdir -p "$install_dir" || fail "failed to create installation directory ${install_dir}"
staged="$install_dir/.jitguard.install.$$"
cp "$tmp_dir/jitguard" "$staged" || fail "failed to stage jitguard in ${install_dir}"
chmod 0755 "$staged" || {
  rm -f "$staged"
  fail "failed to make staged jitguard executable"
}
mv -f "$staged" "$install_dir/jitguard" || {
  rm -f "$staged"
  fail "failed to install jitguard to ${install_dir}"
}

installed_path="$install_dir/jitguard"

case ":${PATH:-}:" in
  *":$install_dir:"*) ;;
  *)
    path_line="export PATH=\"$install_dir:\$PATH\""
    if [ "${JITGUARD_INSTALL_NO_PATH_UPDATE:-0}" = "1" ]; then
      printf 'Note: %s is not on your PATH. Add it with:\n  %s\n' "$install_dir" "$path_line" >&2
    elif [ -n "${HOME:-}" ]; then
      profile_updated=0
      for profile in "$HOME/.profile" "$HOME/.bashrc" "$HOME/.zshrc" "$HOME/.zprofile"; do
        if [ -e "$profile" ] || [ "$profile" = "$HOME/.profile" ]; then
          if ! grep -Fqx "$path_line" "$profile" 2>/dev/null; then
            if [ -s "$profile" ]; then
              printf '\n' >>"$profile" || true
            fi
            printf '# Added by jitguard installer\n%s\n' "$path_line" >>"$profile" || true
          fi
          profile_updated=1
        fi
      done
      if [ "$profile_updated" = 1 ]; then
        printf 'Added %s to your PATH in your shell profile. Open a new shell or run:\n  %s\n' "$install_dir" "$path_line" >&2
      fi
    fi
    ;;
esac

printf 'Installed jitguard %s to %s\n' "$version" "$installed_path"
printf 'Next: run "jitguard login" and confirm the code in Slack with /jit enroll <code>.\n'
