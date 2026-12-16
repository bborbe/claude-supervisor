// Unit tests for the tab spawn's inner command.
//
// The Python exit-record observer is retired and the wrapper records exits itself, so the
// inner command carries no exit trap, start marker or observer. What remains to pin is the
// shape: no `exec`, the launcher as a child, the `cd` guarding the launcher, and the env
// exports before the `cd`.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { execSync } from 'node:child_process'
import { chmodSync, existsSync, mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

import { shellQuote } from './spawn-mode.mjs'
import { tabSpawnInner } from './tab-spawn.mjs'

const inner = (over = {}) =>
  tabSpawnInner({
    cwd: '/tmp/work',
    launcher: 'cc-worker',
    tabName: '⚙ label',
    prompt: 'do the thing',
    env: {},
    ...over,
  })

test('exec is absent from the whole command', () => {
  assert.equal(/\bexec\b/.test(inner()), false)
})

test('the exit trap and observer are gone with the retired Python writer', () => {
  const s = inner()
  assert.equal(s.includes('SESSION_EXIT_RECORD'), false)
  assert.equal(s.includes('trap _sx EXIT'), false)
  assert.equal(s.includes(' observe '), false)
  assert.equal(s.includes('--kind spawn'), false)
})

test('the launcher runs after the cd, and no exit status trap wraps it', () => {
  const s = inner()
  const cdAt = s.indexOf('cd ')
  const launcherAt = s.indexOf('cc-worker -n')
  assert.notEqual(cdAt, -1)
  assert.notEqual(launcherAt, -1)
  assert.ok(cdAt < launcherAt, 'the cd must come before the launcher runs')
})

// ⚠️ An ORDERING assertion passes on the broken form. This drives a REAL shell — the same
// round trip `spawnInteractiveAgent` makes — and asserts on what actually happened, with a
// positive control in the same test so a probe that can never fire cannot read as a pass.
function fixture() {
  const dir = mkdtempSync(join(tmpdir(), 'tab-spawn-'))
  const launched = join(dir, 'launched')
  const launcher = join(dir, 'launcher.sh')
  writeFileSync(launcher, `#!/bin/sh\ntouch ${shellQuote(launched)}\n`)
  chmodSync(launcher, 0o755)
  return { dir, launched, launcher }
}

function run({ dir, launcher }, cwd) {
  const script = tabSpawnInner({ cwd, launcher, tabName: 'tab', prompt: 'prompt', env: {} })
  try {
    execSync(`bash -lc ${shellQuote(script)}`, { encoding: 'utf8', stdio: 'pipe', cwd: dir })
  } catch {
    // A failed `cd` exits non-zero by design; the assertions below are the verdict.
  }
}

test('a failed cd aborts the spawn instead of launching in the wrong directory', () => {
  const fx = fixture()
  run(fx, join(fx.dir, 'does-not-exist'))
  assert.equal(existsSync(fx.launched), false, 'the launcher must not run after a failed cd')
})

test('a good cd launches — the positive control', () => {
  const fx = fixture()
  run(fx, fx.dir)
  assert.equal(existsSync(fx.launched), true, 'the launcher must run when the cd succeeds')
})

test('per-call env is exported before the cd so it survives profile files', () => {
  const s = inner({ env: { FOO: 'bar' } })
  assert.ok(s.indexOf('FOO') < s.indexOf('cd '))
})

test('the shape never resolves a writer path itself', () => {
  assert.equal(inner().includes('SESSION_EXIT_RECORD='), false)
})
