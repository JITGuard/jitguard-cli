#!/usr/bin/env bash
# Build and checksum the release assets for semantic-release.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/release-common.sh
source "${script_dir}/release-common.sh"

fail() {
  printf 'publish-release.sh: error: %s\n' "$*" >&2
  exit 1
}

tag="${1:-}"
[ -n "$tag" ] || fail "usage: publish-release.sh <tag>"
version="$(release_normalize_version "$tag")"
release_validate_version "$version" || fail "invalid release version '${version}'"
tag="v${version}"

repo_root="$(cd "${script_dir}/.." && pwd)"
cd "$repo_root"

GORELEASER_CURRENT_TAG="$tag" goreleaser release --clean --skip=publish

checksums="dist/$(release_checksum_name "$version")"
[ -f "$checksums" ] || fail "expected GoReleaser checksums file ${checksums}"

if [ -n "${GITHUB_ENV:-}" ]; then
  printf 'JITGUARD_RELEASE_TAG=%s\n' "$tag" >> "$GITHUB_ENV"
fi
