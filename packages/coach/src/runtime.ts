import { existsSync, readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'

export const target = `${process.platform === 'win32' ? 'windows' : process.platform}-${process.arch}`
export const binary = `dota-extract-${target}${process.platform === 'win32' ? '.exe' : ''}`

// Sources and GitHub archives carry the worker and parser locally. Only the
// registry build declares native packages. pnpm may omit an optional dependency,
// so check both identity and version before spawning anything from that package.
export function runtimeRoot(pkg: string): string {
  const file = join(pkg, 'package.json')
  const manifest = JSON.parse(readFileSync(file, 'utf8'))
  if (!manifest.optionalDependencies?.['@qianhaoq/dsh-dota-coach-linux-x64']) return pkg
  const name = `@qianhaoq/dsh-dota-coach-${target}`
  if (manifest.optionalDependencies[name] === manifest.version) {
    const path = createRequire(file).resolve(`${name}/package.json`)
    const native = JSON.parse(readFileSync(path, 'utf8'))
    const root = dirname(path)
    if (
      native.name === name &&
      native.version === manifest.version &&
      native.os?.[0] === process.platform &&
      native.cpu?.[0] === process.arch &&
      existsSync(join(root, 'bin', binary)) &&
      existsSync(join(root, 'lib', 'memory-worker.js'))
    )
      return root
  }
  throw new Error(
    `Expected ${name}@${manifest.version}. Install Coach with optional packages enabled on a supported platform.`,
  )
}
