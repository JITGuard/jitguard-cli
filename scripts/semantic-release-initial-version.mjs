// semantic-release starts untagged repositories at 1.0.0; guard the intended first release (see docs/RELEASING.md).

const initialVersion = '0.1.0'

export async function verifyRelease(_pluginConfig, context) {
  const { lastRelease, nextRelease } = context
  if (!nextRelease || (lastRelease && lastRelease.version)) {
    return
  }
  const version = nextRelease.version ?? ''
  const isInitialStable = version === initialVersion
  const isInitialPrerelease = version.startsWith(`${initialVersion}-`)
  if (isInitialStable || isInitialPrerelease) {
    return
  }
  throw new Error(
    `First release resolved to ${nextRelease.gitTag ?? version} instead of ${initialVersion}; ` +
      `the baseline tag v0.0.0 must exist on the initial commit so semantic-release computes ${initialVersion} (see docs/RELEASING.md).`
  )
}
