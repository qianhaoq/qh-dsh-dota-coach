import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { readFileSync, realpathSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'

const require = createRequire(import.meta.url)
const manifest = require.resolve('@deepseek-ai/dsh/package.json')
const installed = JSON.parse(readFileSync(manifest, 'utf8'))
const expected = JSON.parse(readFileSync('packages/coach/package.json', 'utf8')).engines.dsh
export const cli = realpathSync(process.env.DSH_BIN || join(dirname(manifest), installed.bin.dsh))
export const host = execFileSync(process.execPath, [cli, '--version'], { encoding: 'utf8' }).trim()
assert.equal(installed.version, expected, 'SDK used for the mounted Host')
assert.equal(host, expected, 'DSH CLI must match the exact Coach pin')
if (process.env.DSH_VERSION) assert.equal(host, process.env.DSH_VERSION, 'compatibility target')
