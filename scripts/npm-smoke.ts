// Serve the exact two unpublished tarballs to a fresh DSH profile. Only the
// @qianhaoq scope is redirected. Use real pnpm resolution for the SDK.
import { createServer } from 'node:http'
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { execFileSync, spawn } from 'node:child_process'
import { once } from 'node:events'
import assert from 'node:assert/strict'
import { target } from '../packages/coach/src/runtime.ts'

const entries = ['plugin', target].map((id) => {
  const path = `dist/${id}.tgz`
  const data = readFileSync(path)
  const manifest = JSON.parse(
    execFileSync('tar', ['-xOf', path, 'package/package.json'], { encoding: 'utf8' }),
  )
  return { id, data, manifest }
})
const served = new Set<string>()
const server = createServer((req, res) => {
  const path = decodeURIComponent(req.url!.slice(1))
  for (const { id, data, manifest } of entries) {
    const { name, version } = manifest
    if (path === id + '.tgz') {
      served.add(id)
      res.writeHead(200, { 'Content-Type': 'application/octet-stream' })
      return res.end(data)
    }
    if (path === name) {
      const dist = {
        integrity: 'sha512-' + createHash('sha512').update(data).digest('base64'),
        tarball: registry + id + '.tgz',
      }
      res.writeHead(200, { 'Content-Type': 'application/json' })
      return res.end(
        JSON.stringify({
          name,
          'dist-tags': { latest: version },
          versions: { [version]: { ...manifest, dist } },
          time: { [version]: new Date().toISOString() },
        }),
      )
    }
  }
  res.writeHead(404)
  res.end('{"error":"Not found"}')
})
server.listen(0, '127.0.0.1')
await once(server, 'listening')
const address = server.address()
assert.ok(address && typeof address !== 'string')
const registry = `http://127.0.0.1:${address.port}/`
try {
  const child = spawn(
    process.execPath,
    ['--import', 'tsx', 'scripts/installed-smoke.ts', '--registry', registry],
    {
      stdio: 'inherit',
    },
  )
  const [code] = await once(child, 'exit')
  assert.equal(code, 0)
  assert.deepEqual(served, new Set(['plugin', target]))
} finally {
  server.close()
}
