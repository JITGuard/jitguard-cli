import assert from 'node:assert/strict'
import test from 'node:test'

import { verifyRelease } from './semantic-release-initial-version.mjs'

function context(overrides = {}) {
  return {
    lastRelease: {},
    nextRelease: { version: '1.0.0', gitTag: 'v1.0.0', name: 'v1.0.0' },
    branch: { type: 'release', name: 'main' },
    options: { tagFormat: 'v${version}' },
    ...overrides,
  }
}

test('refuses an untagged first stable release computed as 1.0.0', async () => {
  await assert.rejects(() => verifyRelease({}, context()), /baseline tag v0\.0\.0/)
})

test('refuses an untagged first prerelease computed as 1.0.0-next.1', async () => {
  const ctx = context({
    nextRelease: { version: '1.0.0-next.1', gitTag: 'v1.0.0-next.1', name: 'v1.0.0-next.1' },
    branch: { type: 'prerelease', name: 'next', prerelease: true },
  })
  await assert.rejects(() => verifyRelease({}, ctx), /baseline tag v0\.0\.0/)
})

test('allows the first stable release at 0.1.0', async () => {
  const ctx = context({ nextRelease: { version: '0.1.0', gitTag: 'v0.1.0', name: 'v0.1.0' } })
  await verifyRelease({}, ctx)
})

test('allows the first prerelease at 0.1.0-next.1', async () => {
  const ctx = context({
    nextRelease: { version: '0.1.0-next.1', gitTag: 'v0.1.0-next.1', name: 'v0.1.0-next.1' },
    branch: { type: 'prerelease', name: 'next', prerelease: true },
  })
  await verifyRelease({}, ctx)
})

test('allows the first release after the v0.0.0 baseline tag', async () => {
  const ctx = context({
    lastRelease: { version: '0.0.0', gitTag: 'v0.0.0' },
    nextRelease: { version: '0.1.0', gitTag: 'v0.1.0', name: 'v0.1.0' },
  })
  await verifyRelease({}, ctx)
})

test('allows later releases', async () => {
  const ctx = context({
    lastRelease: { version: '0.1.0', gitTag: 'v0.1.0' },
    nextRelease: { version: '0.2.0', gitTag: 'v0.2.0', name: 'v0.2.0' },
  })
  await verifyRelease({}, ctx)
})
