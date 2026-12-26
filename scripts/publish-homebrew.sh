#!/usr/bin/env bash
# Publish the rendered Homebrew formula to the JITGuard/homebrew-tap repository.
set -euo pipefail

fail() {
  printf 'publish-homebrew.sh: error: %s\n' "$*" >&2
  exit 1
}

version="${1:-}"
formula_file="${2:-}"
[ -n "$version" ] && [ -n "$formula_file" ] ||
  fail "usage: publish-homebrew.sh <version> <formula-file>"
version="${version#v}"

case "$version" in
  *-*)
    printf 'Skipping Homebrew tap update for prerelease version %s\n' "$version"
    exit 0
    ;;
esac

[ -f "$formula_file" ] || fail "formula file not found: ${formula_file}"

repo_url="${HOMEBREW_TAP_REPO_URL:-https://github.com/JITGuard/homebrew-tap.git}"
branch="${HOMEBREW_TAP_BRANCH:-main}"
token="${HOMEBREW_TAP_GITHUB_TOKEN:-}"

tmp_root="${TMPDIR:-/tmp}"
tmp_root="${tmp_root%/}"
tmp_dir="$(mktemp -d "${tmp_root}/jitguard-homebrew.XXXXXX")" || fail "failed to create a temporary directory"
cleanup() {
  rm -rf "$tmp_dir" 2>/dev/null || true
}
trap cleanup EXIT

if [ -z "${HOMEBREW_TAP_REPO_URL:-}" ] && [ -z "$token" ]; then
  fail "HOMEBREW_TAP_GITHUB_TOKEN is not set; create JITGuard/homebrew-tap and configure the token secret"
fi

if [ -n "$token" ]; then
  export HOMEBREW_TAP_GITHUB_TOKEN="$token"
  askpass="$tmp_dir/askpass.sh"
  cat >"$askpass" <<'EOF'
#!/bin/sh
case "$1" in
  Username*) printf '%s\n' 'x-access-token' ;;
  Password*) printf '%s\n' "$HOMEBREW_TAP_GITHUB_TOKEN" ;;
esac
EOF
  chmod 0700 "$askpass"
  export GIT_ASKPASS="$askpass"
  export GIT_TERMINAL_PROMPT=0
fi

tap_dir="$tmp_dir/tap"
git clone --quiet "$repo_url" "$tap_dir" >/dev/null 2>&1 ||
  fail "failed to clone Homebrew tap repository"

if git -C "$tap_dir" show-ref --verify --quiet "refs/remotes/origin/${branch}"; then
  git -C "$tap_dir" checkout --quiet -B "$branch" "origin/${branch}"
elif git -C "$tap_dir" show-ref --verify --quiet "refs/heads/${branch}"; then
  git -C "$tap_dir" checkout --quiet "$branch"
else
  git -C "$tap_dir" checkout --quiet -b "$branch"
fi

mkdir -p "$tap_dir/Formula"
cp "$formula_file" "$tap_dir/Formula/jitguard.rb"
git -C "$tap_dir" config user.name "jitguard-release-bot"
git -C "$tap_dir" config user.email "github-actions[bot]@users.noreply.github.com"
git -C "$tap_dir" add Formula/jitguard.rb

if git -C "$tap_dir" diff --cached --quiet; then
  printf 'Homebrew tap formula already up to date for v%s\n' "$version"
  exit 0
fi

git -C "$tap_dir" commit --quiet -m "chore(homebrew): update jitguard formula to v${version}"
git -C "$tap_dir" push --quiet origin "HEAD:refs/heads/${branch}" ||
  fail "failed to push Homebrew formula to JITGuard/homebrew-tap"

printf 'Published Homebrew formula for v%s to JITGuard/homebrew-tap\n' "$version"
