import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { appendFileSync, mkdirSync, mkdtempSync, renameSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'

import { runnerConfigClean } from './runner-config.mjs'

function repo(t) {
  const dir = mkdtempSync(join(tmpdir(), 'runner-config-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const git = (...args) => execFileSync('git', args, { cwd: dir, stdio: 'ignore' })
  git('init')
  mkdirSync(join(dir, 'server'))
  writeFileSync(join(dir, 'Makefile'), 'test:\n')
  writeFileSync(join(dir, 'server/package.json'), '{}\n')
  git('add', '-A')
  git('-c', 'user.name=t', '-c', 'user.email=t@example.com', 'commit', '--no-verify', '-m', 'init')
  return dir
}

test('a committed tree is clean', (t) => {
  assert.equal(runnerConfigClean(repo(t)), true)
})

test('an edited server/package.json is not clean', (t) => {
  const dir = repo(t)
  appendFileSync(join(dir, 'server/package.json'), ' ')
  assert.equal(runnerConfigClean(dir), false)
})

for (const file of ['server/.npmrc', 'server/package-lock.json', 'GNUmakefile']) {
  test(`an untracked ${file} is not clean, however git is told to hide it`, (t) => {
    const dir = repo(t)
    writeFileSync(join(dir, file), 'x\n')
    assert.equal(runnerConfigClean(dir), false)
    appendFileSync(join(dir, '.git/info/exclude'), `${file}\n`)
    assert.equal(runnerConfigClean(dir), false)
    execFileSync('git', ['config', 'status.showUntrackedFiles', 'no'], { cwd: dir })
    assert.equal(runnerConfigClean(dir), false)
  })
}

test('an edited Makefile is not clean when the index flags it unchanged', (t) => {
  const dir = repo(t)
  execFileSync('git', ['update-index', '--assume-unchanged', 'Makefile'], { cwd: dir })
  appendFileSync(join(dir, 'Makefile'), '\techo changed\n')
  assert.equal(runnerConfigClean(dir), false)
})

test('a deleted Makefile is not clean', (t) => {
  const dir = repo(t)
  rmSync(join(dir, 'Makefile'))
  assert.equal(runnerConfigClean(dir), false)
})

test('a Makefile replaced by a symlink is not clean, even with the same contents', (t) => {
  const dir = repo(t)
  renameSync(join(dir, 'Makefile'), join(dir, 'real'))
  symlinkSync('real', join(dir, 'Makefile'))
  assert.equal(runnerConfigClean(dir), false)
})

test('an unrelated edit does not matter', (t) => {
  const dir = repo(t)
  writeFileSync(join(dir, 'notes.txt'), 'x\n')
  assert.equal(runnerConfigClean(dir), true)
})

test('a directory outside a repository is not clean', (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'runner-config-none-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  assert.equal(runnerConfigClean(dir), false)
  assert.equal(runnerConfigClean(''), false)
})
