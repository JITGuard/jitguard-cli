#!/usr/bin/env bash
# Build, checksum, sign and stage the release assets for semantic-release.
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

[ -n "${GPG_FINGERPRINT:-}" ] || fail "GPG_FINGERPRINT is required"
[ -n "${GPG_PASSPHRASE_FILE:-}" ] || fail "GPG_PASSPHRASE_FILE is required"
[ -f "${GPG_PASSPHRASE_FILE}" ] || fail "passphrase file not found: ${GPG_PASSPHRASE_FILE}"

repo_root="$(cd "${script_dir}/.." && pwd)"
cd "$repo_root"

GORELEASER_CURRENT_TAG="$tag" goreleaser release --clean --skip=publish

checksums="dist/$(release_checksum_name "$version")"
signature="dist/$(release_signature_name "$version")"
[ -f "$checksums" ] || fail "expected GoReleaser checksums file ${checksums}"
[ -f "$signature" ] || fail "expected GoReleaser signature file ${signature}"

expected_fingerprint="$(release_normalize_fingerprint "$GPG_FINGERPRINT")"
[ -n "$expected_fingerprint" ] || fail "GPG_FINGERPRINT is empty after normalisation"
release_verify_gpg_signature "$signature" "$checksums" "$expected_fingerprint" "publish-release.sh" || exit 1

public_key="dist/${release_signing_key_asset}"
gpg --batch --armor --export "$expected_fingerprint" > "$public_key" ||
  fail "failed to export the public release signing key for ${expected_fingerprint}"
grep -q 'BEGIN PGP PUBLIC KEY BLOCK' "$public_key" ||
  fail "exported public key ${public_key} is not an armored PGP public key"

go run ./cmd/homebrew-formula \
  -version "$version" \
  -checksums "$checksums" \
  -output "dist/${release_formula_asset}"

if [ -n "${GITHUB_ENV:-}" ]; then
  printf 'JITGUARD_RELEASE_TAG=%s\n' "$tag" >> "$GITHUB_ENV"
fi
