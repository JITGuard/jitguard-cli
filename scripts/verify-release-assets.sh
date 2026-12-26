#!/usr/bin/env bash
# Verify downloaded GitHub Release archives against the published checksums.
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
[ -f "$checksums" ] || fail "missing release asset $(basename "$checksums")"

if command -v sha256sum >/dev/null 2>&1; then
  sha256check=(sha256sum --strict --check)
elif command -v shasum >/dev/null 2>&1; then
  sha256check=(shasum -a 256 --check)
else
  fail "required command 'sha256sum' or 'shasum' not found"
fi

for platform in "${release_platforms[@]}"; do
  read -r os arch <<<"$platform"
  archive="$(release_archive_name "$version" "$os" "$arch")"
  [ -f "${assets_dir}/${archive}" ] || fail "missing release asset ${archive}"
done

(cd "$assets_dir" && "${sha256check[@]}" "$(basename "$checksums")") ||
  fail "release archive checksum verification failed"

printf 'Verified release %s checksums in %s\n' "$tag" "$assets_dir"
