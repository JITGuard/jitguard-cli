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

test('pins the first stable release to 0.1.0', async () => {
  const ctx = context()
  await verifyRelease({}, ctx)
  assert.equal(ctx.nextRelease.version, '0.1.0')
  assert.equal(ctx.nextRelease.gitTag, 'v0.1.0')
  assert.equal(ctx.nextRelease.name, 'v0.1.0')
})

test('pins the first prerelease to 0.1.0-<channel>.1', async () => {
  const ctx = context({ branch: { type: 'prerelease', name: 'next', prerelease: true } })
  await verifyRelease({}, ctx)
  assert.equal(ctx.nextRelease.version, '0.1.0-next.1')
  assert.equal(ctx.nextRelease.gitTag, 'v0.1.0-next.1')
})

test('applies the configured tag format to the first release', async () => {
  const ctx = context({ options: { tagFormat: 'release-${version}' } })
  await verifyRelease({}, ctx)
  assert.equal(ctx.nextRelease.gitTag, 'release-0.1.0')
  assert.equal(ctx.nextRelease.name, 'release-0.1.0')
})

test('leaves later releases untouched', async () => {
  const ctx = context({
    lastRelease: { version: '0.1.0', gitTag: 'v0.1.0' },
    nextRelease: { version: '0.2.0', gitTag: 'v0.2.0', name: 'v0.2.0' },
  })
  await verifyRelease({}, ctx)
  assert.equal(ctx.nextRelease.version, '0.2.0')
  assert.equal(ctx.nextRelease.gitTag, 'v0.2.0')
})
