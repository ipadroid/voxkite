import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { cp, mkdir, readFile, readdir, writeFile } from 'node:fs/promises'
import { basename, join, resolve } from 'node:path'

const root = resolve(process.argv[2])
await mkdir(root)
const manifest = new Set()
const seen = new Set()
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
    await cp(fallback, join(dest, 'LICENSE'))
    await writeFile(join(dest, 'SOURCE.txt'), 'https://github.com/wailsapp/wails/blob/v3.1.0/LICENSE\n')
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
async function walk(deps) {
  for (const [key, item] of Object.entries(deps ?? {})) {
    if (!item.path) throw new Error('Unresolved production dependency ' + key)
    const pkg = JSON.parse(await readFile(join(item.path, 'package.json'), 'utf8'))
    const id = pkg.name + '@' + pkg.version
    const already = seen.has('npm-' + id.replace(/[^a-zA-Z0-9_.@-]/g, '_'))
    if (!already) {
      const fallback = id === '@wailsio/runtime@3.1.0' && pkg.license === 'MIT'
        ? resolve('third_party/licenses/github.com_wailsapp_wails_v3@v3.1.0.LICENSE')
        : null
      await collect('npm', id, item.path, fallback)
      await walk(item.dependencies)
      await walk(item.optionalDependencies)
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
