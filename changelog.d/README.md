# Changelog fragments

Every PR that changes source adds **one file here** and touches nothing in
`CHANGELOG.md`. The post-merge fold concatenates the pending files into
`## Unreleased`, and the release cut promotes `## Unreleased` exactly as it always has.

Why: a shared `## Unreleased` block put every PR on the same lines, so every merge
re-conflicted every open PR and every release re-conflicted them again.

## Writing one

Name the file after the branch or the change, e.g. `feat-per-pr-changelog-fragments.md`.
The file holds the bullet(s) the release notes should carry:

```
- feat: **what changed and why it matters.** Measured evidence, then the change set.
```

Rules:

- Bullets start `- ` and carry a conventional prefix — `feat:`, `fix:`, `refactor:`,
  `test:`, `docs:`, `chore:`, `perf:`. `feat:` bumps minor; the rest bump patch.
- Prose above the bullet is allowed and is **not** copied into `CHANGELOG.md` — use it
  for a short rationale if the bullet needs one.
- Do not edit `CHANGELOG.md` in the same PR. The fold owns that file on master.

## Order

Fragments fold in **filename sort order** (C locale). When the order of two entries
matters, prefix the names `0001-`, `0002-`. mtime is deliberately not used: git does
not preserve it, so the order would differ between a fresh clone and the machine that
wrote the file.

## Lifecycle

`scripts/changelog-fold.py --write` folds the pending files into `## Unreleased` and
deletes them. `make changelog-fold` runs it locally; the post-merge job runs it on
master. `make check-changelog` validates that every pending fragment carries a
prefixed bullet.
