import { create as createTar } from 'tar'
import { stat, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { target } from '../packages/coach/src/runtime.ts'

const targets = ['linux-x64', 'windows-x64', 'darwin-x64', 'darwin-arm64']

// Use the verified, de-hardlinked pnpm deploy tree. The host JS is common to
// all targets; the native parser and MemOS worker travel together. No install
// script, second download or local compiler is needed in the user's profile.
export async function packageNpm(
  cwd: string,
  dist: string,
  manifest: Record<string, any>,
  bundled: Record<string, string>,
) {
  const { name, version, repository, license, dshRelease } = manifest
  async function pack(label: string, meta: object, paths: string[]) {
    const file = join(dist, label + '.tgz')
    await writeFile(join(cwd, 'package/package.json'), JSON.stringify(meta, null, 2) + '\n')
    createTar(
      {
        cwd,
        file,
        sync: true,
        portable: true,
        noMtime: true,
        gzip: true,
        filter(raw) {
          const path = raw.replaceAll('\\', '/')
          if (/\/(?:\.pnpm|\.bin|\.npmrc|\.env|telemetry\.credentials\.json)(?:\/|$)/.test(path))
            return false
          if (label === 'plugin' && path === 'package/lib/memory-worker.js') return false
          if (path.startsWith('package/node_modules/@deepseek-ai/')) return false
          const abi = /\/onnxruntime-node\/bin\/napi-v\d+\/([^/]+)(?:\/([^/]+))?/.exec(path)
          if (abi && (abi[1] !== process.platform || (abi[2] && abi[2] !== process.arch)))
            return false
          // The worker uses Node. Keep the Node fallback, omit browser-only backends.
          if (
            path.includes('/onnxruntime-web/dist/') &&
            !/\/ort(?:\.node\.min\.(?:js|mjs)|-wasm-simd-threaded\.(?:wasm|mjs))$/.test(path)
          )
            return false
          return true
        },
      },
      paths.map((p) => 'package/' + p),
    )
    if ((await stat(file)).size > 70_000_000)
      throw new Error('Native npm payload exceeds the release budget')
  }
  const notices = ['package.json', 'LICENSE', 'NOTICE', 'third_party']
  const dependencies = Object.fromEntries(
    Object.entries(bundled).filter(([key]) => !key.startsWith('@deepseek-ai/')),
  )
  await pack(
    target,
    {
      name: `${name}-${target}`,
      version,
      description: `Replay extractor and offline memory worker for ${name} (${target})`,
      repository,
      license,
      dshRelease,
      type: 'module',
      os: [process.platform],
      cpu: [process.arch],
      dependencies,
      bundleDependencies: Object.keys(dependencies),
    },
    [...notices, 'lib/memory-worker.js', 'bin', 'node_modules'],
  )
  const host = structuredClone(manifest)
  delete host.dependencies['@memtensor/memos-local-plugin']
  // DSH profiles disable autoInstallPeers. Preserve the complete runtime SDK
  // graph recorded by deploy, including peer-only imports (e.g. dsh-error).
  for (const [key, pin] of Object.entries(bundled)) {
    if (key.startsWith('@deepseek-ai/') && !host.peerDependencies[key]) host.dependencies[key] = pin
  }
  host.optionalDependencies = Object.fromEntries(targets.map((key) => [`${name}-${key}`, version]))
  host.files = ['lib', 'skills', 'icon.svg', 'cordis.patch.yml', 'README.md', ...notices.slice(1)]
  await pack('plugin', host, ['package.json', ...host.files])
}
