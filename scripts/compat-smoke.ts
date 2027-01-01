import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { cli, host } from './dsh-cli.ts'

const { DSH_BIN, DSH_VERSION, DSH_PACKAGE, DSH_COMPAT_RECEIPT } = process.env
assert.ok(DSH_BIN && DSH_VERSION && DSH_PACKAGE && DSH_COMPAT_RECEIPT, 'Missing DSH probe inputs')
// Chrome creates a Unix-domain socket below TMPDIR. The nested GitHub runner
// path exceeds Linux's 108-byte limit even before Chrome finishes naming it.
const tempRoot = process.platform === 'linux' ? '/tmp' : tmpdir()
const work = await mkdtemp(join(tempRoot, 'coach-compat-'))
const file = join(work, 'profile.path')
const env = { ...process.env, DOTA_KEEP_SMOKE_HOME: file, TMPDIR: work }
try {
  const run = (script: string, ...args: string[]) =>
    execFileSync(process.execPath, ['--import', 'tsx', `scripts/${script}.ts`, ...args], {
      env,
      stdio: 'inherit',
    })
  run('installed-smoke', DSH_PACKAGE)
  run('host-browser-smoke')
  const home = (await readFile(file, 'utf8')).trim()
  const dsh = (...args: string[]) =>
    execFileSync(process.execPath, [cli, ...args], {
      env: { ...env, DSH_HOME: home },
      encoding: 'utf8',
      maxBuffer: 20_000_000,
    })
  dsh('plugin', '--profile', 'web', 'remove', '@qianhaoq/dsh-dota-coach')
  assert.doesNotMatch(dsh('--profile', 'web', '--dump-config'), /@qianhaoq\/dsh-dota-coach/)
  await writeFile(
    DSH_COMPAT_RECEIPT,
    JSON.stringify({
      host,
      checks: ['tools', 'memory', 'reload', 'extractor', 'browser', 'remove'],
    }),
    { flag: 'wx' },
  )
} finally {
  await rm(work, { recursive: true, force: true })
}
