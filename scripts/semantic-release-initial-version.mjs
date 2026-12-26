// semantic-release always starts a repository at 1.0.0. The CLI's first
// release, its built-in default version and the server's CLI_MINIMUM_VERSION /
// CLI_LATEST_VERSION defaults are 0.1.0, so pin only the first release on each
// branch to 0.1.0. Later releases derive from the created tags as usual.

export const INITIAL_VERSION = '0.1.0'

function makeTag(tagFormat, version) {
  return tagFormat.replace(/\$\{version\}/g, version)
}

export async function verifyRelease(_pluginConfig, context) {
  const { lastRelease, nextRelease, branch, options } = context
  if (!nextRelease || (lastRelease && lastRelease.version)) {
    return
  }
  const prerelease = branch?.type === 'prerelease'
  const preid = branch?.prerelease === true ? branch?.name : branch?.prerelease
  const version = prerelease && preid ? `${INITIAL_VERSION}-${preid}.1` : INITIAL_VERSION
  nextRelease.version = version
  nextRelease.gitTag = makeTag(options?.tagFormat ?? 'v${version}', version)
  nextRelease.name = nextRelease.gitTag
}
