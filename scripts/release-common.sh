# shellcheck shell=bash
# shellcheck disable=SC2034,SC2016
# Shared release asset names, version rule and GPG verification for release scripts.

release_repository="JITGuard/jitguard-cli"
release_project="jitguard"
release_download_base_url="https://github.com/JITGuard/jitguard-cli/releases/download"
release_signing_key_asset="jitguard-cli-signing-key.asc"
release_formula_asset="jitguard.rb"
release_archive_template='jitguard_${version}_${os}_${arch}.zip'
release_checksum_template='jitguard_${version}_SHA256SUMS'
release_version_pattern='^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?([+][0-9A-Za-z.-]+)?$'
release_platforms=(
  "darwin amd64"
  "darwin arm64"
  "linux amd64"
  "linux arm64"
  "windows amd64"
  "windows arm64"
)

release_fill_template() {
  local template="$1" version="$2" os="${3:-}" arch="${4:-}"
  template="${template//'${version}'/$version}"
  template="${template//'${os}'/$os}"
  template="${template//'${arch}'/$arch}"
  printf '%s' "$template"
}

release_normalize_version() {
  printf '%s' "${1#v}"
}

release_validate_version() {
  local version="$1"
  [[ "$version" =~ $release_version_pattern ]]
}

release_checksum_name() {
  release_fill_template "$release_checksum_template" "$1"
}

release_signature_name() {
  printf '%s.sig' "$(release_checksum_name "$1")"
}

release_archive_name() {
  release_fill_template "$release_archive_template" "$1" "$2" "$3"
}

release_normalize_fingerprint() {
  printf '%s' "$1" | tr -d '[:space:]' | sed 's/^0[xX]//' | tr 'a-f' 'A-F'
}

release_verify_gpg_signature() {
  local signature="$1" data="$2" expected_fingerprint="$3" label="$4"
  local expected valid primary status_file stderr_file tmp_dir valid_lines count
  expected="$(release_normalize_fingerprint "$expected_fingerprint")"
  if [ -z "$expected" ]; then
    printf '%s: error: expected signing fingerprint is empty\n' "$label" >&2
    return 1
  fi
  tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/jitguard-gpg.XXXXXX")" || {
    printf '%s: error: failed to create a temporary directory for GPG verification\n' "$label" >&2
    return 1
  }
  status_file="${tmp_dir}/status"
  stderr_file="${tmp_dir}/stderr"
  if ! gpg --batch --quiet --status-fd 1 --verify "$signature" "$data" >"$status_file" 2>"$stderr_file"; then
    cat "$stderr_file" >&2 || true
    rm -rf "$tmp_dir"
    printf '%s: error: GPG signature verification failed for %s\n' "$label" "$(basename "$data")" >&2
    return 1
  fi
  valid_lines="$(awk '$1=="[GNUPG:]" && $2=="VALIDSIG"' "$status_file")"
  count="$(printf '%s\n' "$valid_lines" | awk 'NF { count++ } END { print count + 0 }')"
  if [ "$count" -ne 1 ]; then
    rm -rf "$tmp_dir"
    printf '%s: error: expected exactly one valid GPG signature for %s, found %s\n' "$label" "$(basename "$data")" "$count" >&2
    return 1
  fi
  valid="$(printf '%s\n' "$valid_lines" | awk '{ print toupper($3) }')"
  primary="$(printf '%s\n' "$valid_lines" | awk '{ print toupper($NF) }')"
  rm -rf "$tmp_dir"
  if [ "$valid" != "$expected" ] && [ "$primary" != "$expected" ]; then
    printf '%s: error: signing key fingerprint mismatch: expected %s, got %s\n' "$label" "$expected" "$valid" >&2
    return 1
  fi
  return 0
}
