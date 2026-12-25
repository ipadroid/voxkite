import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { cp, mkdir, readFile, readdir, writeFile } from 'node:fs/promises'
import { basename, join, resolve } from 'node:path'

const root = resolve(process.argv[2])
await mkdir(root)
const manifest = new Set()
const seen = new Set()
// These exact MIT npm tarballs omit their upstream LICENSE files.
const npmLicenseFallback = {
  '@wailsio/runtime@3.1.0': {
    file: 'third_party/licenses/github.com_wailsapp_wails_v3@v3.1.0.LICENSE',
    source: 'https://github.com/wailsapp/wails/blob/4b454e443f6f11ccb64679c5c3d3f3bf5e6fb440/LICENSE',
    sha256: 'cede95c28e6e9d67d1c1e49e8ba3c20250c7d4080c3faca1579b6732327ae40d',
  },
  '@vue/devtools-api@6.6.4': {
    file: 'third_party/licenses/npm_vue-devtools-api@6.6.4.LICENSE',
    source: 'https://github.com/vuejs/devtools-v6/blob/df6ab6bb7791a7a525a97990de73b3ea5e9a1941/LICENSE',
    sha256: '050bbca6960784db52ff387271bf2ecc5cbed7cf8581b415d528a6ecb6585015',
  },
}
const licenseNames = /^(?:licen[cs]e|copying|notice|copyright|patents|unlicense)(?:$|[._ -])/i
async function collect(kind, id, directory, fallback = null) {
  const safe = id.replace(/[^a-zA-Z0-9_.@-]/g, '_')
  const label = kind + '-' + safe
  if (seen.has(label)) return
  seen.add(label)
  const dest = join(root, label)
  const files = (await readdir(directory, { withFileTypes: true }))
    .filter(d => (d.isFile() || d.isSymbolicLink()) && licenseNames.test(d.name))
    .map(d => d.name).sort()
  assert.ok(files.length || fallback, 'Missing source license: ' + id)
  await mkdir(dest)
  if (!files.length) {
    const license = await readFile(fallback.file)
    assert.equal(createHash('sha256').update(license).digest('hex'), fallback.sha256, 'Upstream notice digest mismatch: ' + id)
    await writeFile(join(dest, 'LICENSE'), license)
    await writeFile(join(dest, 'SOURCE.txt'), fallback.source + '\n')
  }
  for (const file of files) {
    await cp(join(directory, file), join(dest, file), { dereference: true })
  }
  manifest.add(kind + ' ' + id + ' → ' + basename(dest))
}
const cmd = (bin, args, options = {}) => execFileSync(bin, args, { encoding: 'utf8', ...options })
const env = { ...process.env, CGO_ENABLED: '1' }
const goRoot = cmd('go', ['env', 'GOROOT'], { env }).trim()
const toolchain = cmd('go', ['env', 'GOVERSION'], { env }).trim()
await collect('go', 'stdlib-' + toolchain, goRoot)
const format = '{{if .Standard}}{{.ImportPath}}{{else}}{{with .Module}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}'
const products = [
  ['voxkite', ['-tags', 'native', './cmd/voxkite', './cmd/voxkite-worker']],
  ['voxkite/apps/desktop', ['.']],
]
const vendors = new Set()
for (const [cwd, targets] of products) {
  for (const line of cmd('go', ['list', '-deps', '-f', format, ...targets], { cwd, env }).split(/\r?\n/)) {
    if (line.startsWith('vendor/golang.org/x/')) {
      vendors.add(line.split('/').slice(0, 4).join('/'))
    }
    if (!line.includes('|')) continue
    const [id, release, directory] = line.split('|')
    if (id === 'github.com/ipadroid/voxkite' || id === 'github.com/ipadroid/voxkite/apps/desktop') continue
    assert.ok(id && release && directory, 'Incomplete module source path: ' + id)
    await collect('go', id + '@' + release, directory)
  }
}
for (const v of vendors) await collect('go', 'toolchain-' + v, join(goRoot, 'src', v))

const frontend = resolve('voxkite/apps/desktop/frontend')
const packages = JSON.parse(cmd('pnpm', ['list', '--prod', '--depth', 'Infinity', '--json'], { cwd: frontend }))
async function walk(deps, optional = new Set()) {
  for (const [key, item] of Object.entries(deps ?? {})) {
    if (!item.path) {
      if (optional.has(key)) continue
      throw new Error('Unresolved production dependency ' + key)
    }
    let pkg
    try {
      pkg = JSON.parse(await readFile(join(item.path, 'package.json'), 'utf8'))
    } catch (error) {
      // pnpm list includes optional packages for other OS/CPU targets even
      // when those packages were intentionally not installed.
      if (error.code === 'ENOENT' && optional.has(key)) continue
      throw error
    }
    const id = pkg.name + '@' + pkg.version
    const already = seen.has('npm-' + id.replace(/[^a-zA-Z0-9_.@-]/g, '_'))
    if (!already) {
      const fallback = pkg.license === 'MIT' ? npmLicenseFallback[id] : null
      await collect('npm', id, item.path, fallback)
      await walk(item.dependencies, new Set(Object.keys(pkg.optionalDependencies ?? {})))
      await walk(item.optionalDependencies, new Set(Object.keys(item.optionalDependencies ?? {})))
    }
  }
}
for (const p of packages) await walk(p.dependencies)
const vitePath = join(frontend, 'node_modules', 'vite')
const vite = JSON.parse(await readFile(join(vitePath, 'package.json'), 'utf8'))
await collect('npm', 'vite-build-runtime@' + vite.version, vitePath)
// This separately reviewed allowlist contains original licenses and notices
// for the native archives, including ONNX Runtime and static dependencies.
const native = 'third_party/voxkite-native-v2.0.3'
assert.ok((await readFile(join(native, 'SOURCES.tsv'), 'utf8')).includes('onnxruntime'))
await cp(native, join(root, 'native'), { recursive: true })
manifest.add('See native/SOURCES.tsv for pinned native licenses and corresponding source links.')
await writeFile(join(root, 'MANIFEST.txt'), [...manifest].sort().join('\n') + '\n')
