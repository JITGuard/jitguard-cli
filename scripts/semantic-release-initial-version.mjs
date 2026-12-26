// semantic-release starts repositories at 1.0.0; pin the first release to 0.1.0 (see docs/RELEASING.md).

const initialVersion = '0.1.0'

function makeTag(tagFormat, version) {
  return tagFormat.replace(/\$\{version\}/g, version)
}

export async function verifyRelease(_pluginConfig, context) {
  const { lastRelease, nextRelease, branch, options } = context
  if (!nextRelease || (lastRelease && lastRelease.version)) {
    return
  }
  const prerelease = branch?.type === 'prerelease'
  const prereleaseChannel = branch?.prerelease === true ? branch?.name : branch?.prerelease
  const version = prerelease && prereleaseChannel ? `${initialVersion}-${prereleaseChannel}.1` : initialVersion
  nextRelease.version = version
  nextRelease.gitTag = makeTag(options?.tagFormat ?? 'v${version}', version)
  nextRelease.name = nextRelease.gitTag
}
