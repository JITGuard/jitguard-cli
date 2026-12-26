#!/usr/bin/env bash
# Build, checksum, sign and stage the release assets for semantic-release.
#
# Run by @semantic-release/exec after semantic-release has created the release
# tag. GoReleaser builds and signs the archives; this script also exports the
# public half of the signing key and renders the Homebrew formula so both are
# uploaded with the GitHub Release.
set -euo pipefail

fail() {
  printf 'publish-release.sh: error: %s\n' "$*" >&2
  exit 1
}

tag="${1:-}"
[ -n "$tag" ] || fail "usage: publish-release.sh <tag>"
version="${tag#v}"

[ -n "${GPG_FINGERPRINT:-}" ] || fail "GPG_FINGERPRINT is required"
[ -n "${GPG_PASSPHRASE_FILE:-}" ] || fail "GPG_PASSPHRASE_FILE is required"
[ -f "${GPG_PASSPHRASE_FILE}" ] || fail "passphrase file not found: ${GPG_PASSPHRASE_FILE}"

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/.." && pwd)"
cd "$repo_root"

GORELEASER_CURRENT_TAG="$tag" goreleaser release --clean --skip=publish

checksums="dist/jitguard_${version}_SHA256SUMS"
signature="${checksums}.sig"
[ -f "$checksums" ] || fail "expected GoReleaser checksums file ${checksums}"
[ -f "$signature" ] || fail "expected GoReleaser signature file ${signature}"

gpg --batch --quiet --verify "$signature" "$checksums" ||
  fail "generated signature ${signature} did not verify"

public_key="dist/jitguard-cli-signing-key.asc"
gpg --batch --armor --export "$GPG_FINGERPRINT" > "$public_key"
grep -q 'BEGIN PGP PUBLIC KEY BLOCK' "$public_key" ||
  fail "failed to export the public release signing key for ${GPG_FINGERPRINT}"

go run ./cmd/homebrew-formula \
  -version "$version" \
  -checksums "$checksums" \
  -output dist/jitguard.rb

if [ -n "${GITHUB_ENV:-}" ]; then
  printf 'JITGUARD_RELEASE_TAG=%s\n' "$tag" >> "$GITHUB_ENV"
fi
