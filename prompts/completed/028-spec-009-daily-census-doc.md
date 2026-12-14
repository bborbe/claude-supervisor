---
status: completed
spec: [009-session-census-daily-tick]
created: "2026-12-10T20:40:00Z"
queued: "2026-12-10T19:38:38Z"
completed: "2026-12-10T23:27:31Z"
---

# docs/session-census-daily.md: the entry contract, the instruments, the schedule and the retirement

<summary>
- A tracked page states the day-end entry's contract: the frozen fixture, the three deliberate deltas and the placeholder rule
- The page names the two subprocess dependencies and every bound the run carries, so a slow instrument is distinguishable from a broken one
- The page states the schedule semantics, including the start-time catch-up and the fact that a missed past date is not backfilled
- The page states the placement and idempotence rules, including the compare-and-swap against the page's second writer
- The page states what is retired and the one condition for retiring it
- A test keeps the page honest against the code, so a new bound or a dropped dependency cannot ship undocumented
</summary>

<objective>
Write `docs/session-census-daily.md`, the tracked contract for the day-end idle census now that it is a daemon tick: the entry's frozen shape and its three deltas, the three instruments and their bounds, the wall-clock schedule with its catch-up, and the retirement of the launchd job. Then add one spec that fails when the page drifts from the code.
</objective>

<context>
Read:

- `docs/session-census.md` — the sibling page for the 60 s census: its header table, its "Why it lives here" section, its tables, its bounds table and its known-limits section are the house style to copy. **Do not edit it**; link to it and state the difference.
- `docs/sweep-gate.md` — the ported-tick contract page this repo already has: a header table naming the retired source, then the contracts as tables.
- `pkg/sessioncensus/testdata/daily-entry.md` — the fixture the page describes. Quote its shape, never regenerate it.
- `pkg/sessioncensus/daily.go`, `dailywriter.go`, `dailyinstruments.go`, `dailytick.go` as prompts 1–4 left them — the constants, the bounds and the two subprocess argv forms. Where the page and the code disagree, the code is right and the page is the bug.
- `pkg/sessioncensus/docs_test.go` — the shape of the page-versus-code spec to copy (`os.ReadFile` on a package-relative path, `gomega.ContainSubstring`).

Coding guides (in container):
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-doc-best-practices.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-testing-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/changelog-guide.md`
</context>

<requirements>
1. **Create `docs/session-census-daily.md`.** Start with a header table, then `##` sections — no `# H1` stub. It must contain, in this order:
   a. **Header table** with the same rows as `docs/session-census.md`: the source it replaces (the vault-side `claude-session-census-daily.py` and its launchd job `de.bborbe.claude-session-census-daily`, `StartCalendarInterval 23:55`, both retired once the Go tick has written one real entry), ported date `2026-12-10`, package `pkg/sessioncensus`, owner `claude-wrapper`, and the schedule: local wall-clock `23:55` (`--session-census-daily-at`), one entry per local date.
   b. **Why it lives here**: this repo owns "spawn/control **and periodic fleet ticks**", and the day-end census is a fleet tick that writes a vault page. One or two sentences, then the difference from `docs/session-census.md`: that page is the per-minute label census pushed to a pushgateway and writes nothing; this page is one dated markdown entry per day and pushes nothing. Neither replaces the other.
   c. **The entry contract** — the frozen shape:
      - the fixture path `pkg/sessioncensus/testdata/daily-entry.md` is the oracle, a real capture of the Python's `--dry-run`; it is never regenerated from the Go renderer, and its sha256 is pinned at `d3ece0fbffb654e1c03b435c7370e1c38dc2a36d965fcde87f1ef8a86dbc4c77`;
      - the heading is `## <YYYY-MM-DD HH:MM> — day-end idle census (<carrier>)`, so a date-scoped grep finds exactly one entry per day;
      - a table of the entry's lines: the schedule line, the four instrument bullets, the two lists, and what each bullet's number is measured over;
      - the **three deliberate deltas** from the Python capture, enumerated: (1) the heading carrier names the daemon tick instead of the plist label; (2) the `Schedule:` line names the daemon tick, `--session-census-daily-at` and the daemon pid instead of the installed plist and its `launchctl` state; (3) the census bullet reads ``- in-process snapshot → `claude_sessions_total <n>` ``, dropping the `claude-session-census.py` source and the trailing `— (dry run …)` / `— <census line>` segment. Every other line, including both lists and the parked reasons, is byte-identical to the capture;
      - the **placeholder rule**: each 8-character session id is `0000000N`, each session name `Placeholder Task One` … `Placeholder Task Six`, the anchor page `Placeholder Goal Five`, and the two option texts `Placeholder option one` / `Placeholder option two`, because the repository is public. No live identifier or session name may appear in the fixture.
   d. **The three instruments**, as a table with one row each: the in-process snapshot (the total is `len(Snapshot.Sessions)`; the status split is the live registry entries' `status`, an entry with no status counting as `unknown`); `session-activity.py --json` (the buckets, `idle_total`, `idle_excluding_test_sessions` and the test-session rule; the population SC1 is measured over is `idle_excluding_test_sessions`, and the raw `idle` is quoted only beside it); `reap-closer.py <sid>` (the parked verdict per idle session; exits 0 closed, 1 open, 2 unreadable, 3 parked). State the two reasons both stay subprocesses: a second derivation drifts from the one the fleet reaps on, and porting the idle-bucket computation is its own change.
   e. **Bounds**, a table: `session-activity.py` 120 s, `reap-closer.py` 30 s per session, the goal-page read 45 s, the compare-and-swap 3 attempts, with one sentence per bound saying what happens when it is exceeded (the run fails with `FAIL <reason>` and no entry; the next day's tick is unaffected).
   f. **Placement and idempotence**: the entry lands directly below `# Results` and above the newest existing `## ` entry, so the page stays newest-first; a page with no `# Results` heading fails and is left byte-identical; a date that already carries an entry is a `skip` with the page unchanged; the write is an optimistic compare-and-swap on the page's `(mtime, size, inode)` taken before the read and re-taken before the replace, because the goal page has a second live writer (its own manager session appends `# Results` entries), and the new page is staged under `~/.claude/state/idle-census` and renamed into place so no `.tmp` sibling ever appears in the vault.
   g. **The schedule**: a local wall-clock time, not an interval; a daemon that starts after it on a date with no entry runs once immediately (the catch-up a missed `StartCalendarInterval` job used to give); a daemon that starts before it does not fire early; a daemon down across midnight does not backfill a past date — recover it by hand with `--session-census-daily-once`, which renders and writes the current date's entry and exits, obeying the same skip; a DST change day yields one entry because 23:55 occurs once in both directions and the date key, not the gap, decides.
   h. **The run line**: one line per run in the daemon log, prefixed `claude-session-census-daily: ` — `ok total=<n> idle=<idle_total> idle_excluding_test=<n> closable=<n> entry=<date> (inserted)`, `skip entry for <date> already present`, or `FAIL <reason>`. State that the failure line is the only signal a retired launchd job leaves behind, and that a denied vault write is a `FAIL`, never a silent skip.
   i. **Retirement**: the four paths (`~/Library/LaunchAgents/de.bborbe.claude-session-census-daily.plist`, `~/.claude/scripts/de.bborbe.claude-session-census-daily.plist`, `~/.local/bin/claude-session-census-daily.py`, `~/.claude/scripts/claude-session-census-daily.py`), the `install-session-census-daily` Makefile target and its plist install lines, and the Python test `~/.claude/scripts/test_claude_session_census_daily.py`. State the one condition: they are removed only after the Go tick has written one real entry, so a port that never lands cannot leave the fleet without a census.
   j. **Known limits**: the two subprocesses remain Python and their own install step keeps `session-activity.py` in sync; an unreadable registry entry is not counted as a session; the goal page must be readable and writable by the daemon's own uid, and a denial is a `FAIL` rather than a code change; a session named only in a task's `metrics_sessions` list reads as unanchored for the parked test.
2. **`pkg/sessioncensus/daily_docs_test.go` — keep the page honest.** `Describe("daily-docs: the entry contract names its instruments and bounds", …)`: read `../../docs/session-census-daily.md` and assert the document contains, as literals:
   - `session-activity.py` and `reap-closer.py` (AC8's two required greps);
   - `pkg/sessioncensus/testdata/daily-entry.md`;
   - `--session-census-daily-at` and `--session-census-daily-once`;
   - `# Results`;
   - `120 s`, `30 s`, `45 s`, `3 attempts`;
   - `in-process snapshot` and `daemon pid`;
   - `d3ece0fbffb654e1c03b435c7370e1c38dc2a36d965fcde87f1ef8a86dbc4c77`;
   - `docs/session-census.md` (the sibling page it must distinguish itself from);
   - `de.bborbe.claude-session-census-daily`.
   A page that drops a dependency or a bound fails here. Follow `pkg/sessioncensus/docs_test.go`'s shape exactly: a package-relative path constant, `os.ReadFile`, `gomega.Expect(...).To(gomega.ContainSubstring(...))` with a message naming what is missing.
3. **`CHANGELOG.md`.** Add one bullet under `## Unreleased`:
   `- docs: docs/session-census-daily.md states the day-end entry's frozen shape and its three deltas, the three instruments and their bounds, the wall-clock schedule with its catch-up, and the launchd retirement`
   Never edit a released section.
4. **Self-check before finishing.** Re-run `<verification>`; walk requirements 1–3; confirm every constant, bound and path on the page exists in the code, that no claim on the page contradicts `pkg/sessioncensus`, and that `docs/session-census.md` was not edited.
</requirements>

<constraints>
- The page states the contract; it does not restate the 60 s census' classification matrix, the sweep gate's rules or the fleet pusher's. Link to `docs/session-census.md`; never edit it.
- The entry's shape is frozen to the committed fixture; the page lists the three deltas and no fourth.
- The page documents no knob, flag or env override the code does not have: the flags are `--session-census-daily-at`, `--session-census-daily-once` and `--session-census-daily-goal`, and nothing else.
- Bounds are named, not "reasonable": 120 s, 30 s, 45 s, 3 attempts. A page that rounds them is a contract gap.
- The repo is **public**: the page may quote the fixture's placeholder ids and names, never a live one.
- `github.com/bborbe/errors` only in code; no `fmt.Errorf`. Ginkgo v2 + Gomega, in-package, qualified imports, one suite.
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
</constraints>

<verification>
- `make precommit` is NOT runnable in this container (its suite shells out to host tools and reports ~183 failures / 867 errors against a host baseline of zero). Run these instead, and each must exit 0:
  - `go build ./...`
  - `go test ./pkg/sessioncensus/... -count=1`
  - `golangci-lint run ./pkg/sessioncensus/`
- `test -f docs/session-census-daily.md` — the contract page exists (AC8).
- `grep -c 'session-activity.py' docs/session-census-daily.md` — prints a number greater than or equal to `1` (AC8).
- `grep -c 'reap-closer.py' docs/session-census-daily.md` — prints a number greater than or equal to `1` (AC8).
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.fail-on-empty -ginkgo.focus='daily-docs'` — exits 0.
- `grep -c '^## Unreleased' CHANGELOG.md` — prints `1`.
</verification>
