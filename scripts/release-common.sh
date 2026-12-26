# shellcheck shell=bash
# shellcheck disable=SC2034,SC2016
# Shared release asset names and version rule for release scripts.

release_repository="JITGuard/jitguard-cli"
release_project="jitguard"
release_download_base_url="https://github.com/JITGuard/jitguard-cli/releases/download"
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

release_archive_name() {
  release_fill_template "$release_archive_template" "$1" "$2" "$3"
}
