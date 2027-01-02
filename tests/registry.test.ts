import assert from 'node:assert/strict'
import { test } from 'node:test'
import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { binary, runtimeRoot, target } from '../packages/coach/src/runtime.ts'
import { extractor } from '../packages/coach/src/replay.ts'
import { Config } from '../packages/coach/src/config.ts'

test('local bundles keep their extractor. npm needs a complete, matching native runtime', (t) => {
  // Node resolves the native package to a physical path, including macOS /var → /private/var.
  const root = mkdtempSync(join(realpathSync(tmpdir()), 'coach-registry-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const manifest = join(root, 'package.json')
  const version = '1.2.3'
  writeFileSync(manifest, JSON.stringify({ version }))
  assert.equal(runtimeRoot(root), root)
  assert.equal(extractor(Config({}), root), join(root, 'bin', binary))
  const name = `@qianhaoq/dsh-dota-coach-${target}`
  const native = join(root, 'node_modules', name)
  writeFileSync(
    manifest,
    JSON.stringify({
      version,
      optionalDependencies: {
        '@qianhaoq/dsh-dota-coach-linux-x64': version,
        [name]: version,
      },
    }),
  )
  assert.throws(() => runtimeRoot(root))
  mkdirSync(join(native, 'bin'), { recursive: true })
  mkdirSync(join(native, 'lib'))
  const write = (override: object) =>
    writeFileSync(
      join(native, 'package.json'),
      JSON.stringify({ name, version, os: [process.platform], cpu: [process.arch], ...override }),
    )
  write({})
  writeFileSync(join(native, 'bin', binary), '')
  assert.throws(() => runtimeRoot(root))
  writeFileSync(join(native, 'lib', 'memory-worker.js'), '')
  for (const patch of [{ name: 'other' }, { version: '1.2.2' }, { os: ['x'] }, { cpu: ['x'] }]) {
    write(patch)
    assert.throws(() => runtimeRoot(root))
  }
  write({})
  assert.equal(runtimeRoot(root), native)
  assert.equal(extractor(Config({}), root), join(native, 'bin', binary))
  assert.equal(extractor(Config({ extractBin: '/explicit/bin' }), root), '/explicit/bin')
})
