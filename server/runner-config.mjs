import { spawnSync } from 'node:child_process'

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
  // `make test` installs missing dependencies from these two.
  'server/package.json',
  'server/.npmrc',
  'bunfig.toml',
  'bun.lock',
  'bun.lockb',
  'package-lock.json',
  'yarn.lock',
  'pnpm-lock.yaml',
]

// `--ignored`, because plain `git status` hides an ignored file: a worker could write
// `GNUmakefile` or `server/.npmrc`, name it in `.git/info/exclude`, and pass as clean.
//
// True only when git succeeds AND reports no change to those files. Every failure — no git, not
// a repository, a timeout, a non-string result — reads as NOT clean. The entry this gates grants
// arbitrary execution, so a check that could not run must not grant it.
export function runnerConfigClean(cwd) {
  if (!cwd) return false
  try {
    const out = spawnSync('git', ['status', '--porcelain', '--ignored', '--', ...RUNNER_CONFIG_FILES], {
      cwd,
      encoding: 'utf8',
      timeout: 5000,
    })
    if (out.status !== 0 || typeof out.stdout !== 'string') return false
    return out.stdout.trim() === ''
  } catch {
    return false
  }
}
