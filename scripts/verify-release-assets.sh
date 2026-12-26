#!/usr/bin/env bash
# Verify downloaded GitHub Release assets against the published signature and checksums.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/release-common.sh
source "${script_dir}/release-common.sh"

fail() {
  printf 'verify-release-assets.sh: error: %s\n' "$*" >&2
  exit 1
}

tag="${1:-}"
assets_dir="${2:-}"
[ -n "$tag" ] && [ -n "$assets_dir" ] || fail "usage: verify-release-assets.sh <tag> <assets-dir>"
[ -d "$assets_dir" ] || fail "assets directory not found: ${assets_dir}"
version="$(release_normalize_version "$tag")"
release_validate_version "$version" || fail "invalid release version '${version}'"
tag="v${version}"

checksums="${assets_dir}/$(release_checksum_name "$version")"
signature="${assets_dir}/$(release_signature_name "$version")"
public_key="${assets_dir}/${release_signing_key_asset}"
for asset in "$checksums" "$signature" "$public_key"; do
  [ -f "$asset" ] || fail "missing release asset $(basename "$asset")"
done

if command -v sha256sum >/dev/null 2>&1; then
  sha256check=(sha256sum --strict --check)
elif command -v shasum >/dev/null 2>&1; then
  sha256check=(shasum -a 256 --check)
else
  fail "required command 'sha256sum' or 'shasum' not found"
fi

gnupg_home="$(mktemp -d "${TMPDIR:-/tmp}/jitguard-verify.XXXXXX")" || fail "failed to create a temporary GNUPGHOME"
cleanup() {
  if command -v gpgconf >/dev/null 2>&1; then
    gpgconf --homedir "$gnupg_home" --kill all >/dev/null 2>&1 || true
  fi
  rm -rf "$gnupg_home" 2>/dev/null || true
}
trap cleanup EXIT
export GNUPGHOME="$gnupg_home"

gpg --batch --quiet --import "$public_key" >/dev/null 2>&1 ||
  fail "failed to import release signing key $(basename "$public_key")"
fingerprint="$(gpg --batch --with-colons --list-keys | awk -F: '$1=="fpr" { print $10; exit }')"
[ -n "$fingerprint" ] || fail "could not read fingerprint from released signing key"
release_verify_gpg_signature "$signature" "$checksums" "$fingerprint" "verify-release-assets.sh" || exit 1

(cd "$assets_dir" && "${sha256check[@]}" "$(basename "$checksums")") ||
  fail "release archive checksum verification failed"

for platform in "${release_platforms[@]}"; do
  read -r os arch <<<"$platform"
  archive="$(release_archive_name "$version" "$os" "$arch")"
  [ -f "${assets_dir}/${archive}" ] || fail "missing release asset ${archive}"
done

printf 'Verified release %s signature and checksums in %s\n' "$tag" "$assets_dir"
