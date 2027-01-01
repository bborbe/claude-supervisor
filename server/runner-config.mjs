import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { lstatSync, readFileSync, readdirSync } from 'node:fs'
import { basename, dirname, join } from 'node:path'

// The files a test-run entry's confinement reads. A `clean-runner-config` entry means "run this
// repository's committed test suite", so none of these may carry an uncommitted change — the
// worker can already write in its cwd, and an edited Makefile turns `make test` into whatever
// the edit says.
// ⚠️ Every filename the runners will read, not just the canonical one. `make` prefers
// `GNUmakefile`, then `makefile`, then `Makefile`; `bun` reads `bunfig.toml` for preloads and
// test configuration. Checking only `Makefile` left a worker free to write `GNUmakefile` (which
// `make test` reads INSTEAD) and pass a clean-tree check.
const RUNNER_CONFIG_FILES = [
  'GNUmakefile',
  'makefile',
  'Makefile',
  'package.json',
  // `make test` installs missing dependencies in `server/`, which reads these.
  'server/package.json',
  'server/.npmrc',
  'server/package-lock.json',
  'server/npm-shrinkwrap.json',
  'server/bun.lock',
  'bunfig.toml',
  'bun.lock',
  'bun.lockb',
  'package-lock.json',
  'yarn.lock',
  'pnpm-lock.yaml',
]

// True when the directory entry exists under exactly this name. A case-insensitive filesystem
// opens `Makefile` for the name `makefile`, which is not a second file.
function exists(path) {
  try {
    return readdirSync(dirname(path)).includes(basename(path))
  } catch (error) {
    if (error.code === 'ENOENT') return false
    throw error
  }
}

// The git blob id of a regular file's bytes; anything else (a symlink, a directory) has none.
function blobId(path) {
  if (!lstatSync(path).isFile()) return null
  const body = readFileSync(path)
  return createHash('sha1').update(`blob ${body.length}\0`).update(body).digest('hex')
}

// True only when every file above is, byte for byte, what HEAD holds — or absent from both.
//
// It compares contents rather than asking `git status`, whose answer a worker can change without
// touching a tracked file: `.git/info/exclude` and `status.showUntrackedFiles` hide a new file,
// and an index flag hides an edited one.
//
// Every failure — no git, not a repository, a timeout, an unreadable file — reads as NOT clean.
// The entry this gates grants arbitrary execution, so a check that could not run must not grant it.
export function runnerConfigClean(cwd) {
  if (!cwd) return false
  try {
    const out = spawnSync('git', ['ls-tree', '-z', 'HEAD', '--', ...RUNNER_CONFIG_FILES], {
      cwd,
      encoding: 'utf8',
      timeout: 5000,
    })
    if (out.status !== 0 || typeof out.stdout !== 'string') return false
    const committed = new Map()
    for (const entry of out.stdout.split('\0').filter(Boolean)) {
      const [meta, name] = entry.split('\t')
      committed.set(name, meta.split(' ')[2])
    }
    return RUNNER_CONFIG_FILES.every((file) => {
      const path = join(cwd, file)
      if (!exists(path)) return !committed.has(file)
      return committed.has(file) && blobId(path) === committed.get(file)
    })
  } catch {
    return false
  }
}
