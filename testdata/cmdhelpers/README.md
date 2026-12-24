# Command-helper parity fixtures

Golden fixtures for the Go ports of claude-supervisor's command-invoked helpers —
the `claude-wrapper <name>` subcommands, captured batch by batch.

**The oracle is the Python, captured before any deletion.** The Go tests are
asserted against these files; they are never regenerated from the Go's own output,
which would make the comparison self-referential.

## Provenance

| | |
|---|---|
| Source repo | `bborbe/claude-supervisor` |
| Source revision | `origin/master` at each batch's branch cut |
| Captured | 2026-12-08 (batches 1–2), 2026-12-09 (batches 3–6), 2026-12-10 (batches 7–8) |
| Generator | `capture.py`, `capture_batch2.py`, `capture_batch3.py`, `capture_batch4.py`, `capture_batch5.py`, `capture_batch6.py`, `capture_batch7.py`, `capture_batch8.py` in this directory. `capture_fleet_sessions.py` in this directory regenerates `fleet_sessions.json` alone: `python3 -I testdata/cmdhelpers/capture_fleet_sessions.py <checkout>/scripts testdata/cmdhelpers`, against `scripts/fleet-sessions.py` at `SOURCE_REVISION 9f5e8ca74`. |

## Regenerating

Against a checkout of claude-supervisor at a revision that still carries the Python:

```bash
python3 -I testdata/cmdhelpers/capture.py <checkout>/scripts testdata/cmdhelpers
```

`capture.py` generates fixtures for the whole group; a later batch commits only the
files it ports and re-runs the generator. It is the fixture generator, not a build
or test dependency: `make test` never runs it, and it is not shipped. Keep it so a
later reader can see exactly which inputs produced each expectation, and re-capture
deliberately — never to make a failing Go test pass.

## What each file pins

- `spawn_ledger.json`, `own_park_check.json` (`capture_batch2.py`) — the HTTP-backed
  pair. Each case serves a fixed ledger body at a fixed status from a local server;
  the Go test sets `ATTENTION_STORE_URL` to its own `httptest` server. Pinned:
  sorted-key JSON with Python's `", "` / `": "` separators, the `{}` / nil / 404
  distinction, the `OWN` / `REFUSE` verdict lines (both spawn-edge spellings), and
  the unparseable-body refusal. The read's elapsed milliseconds are normalised to
  `<MS>` on both sides — the shape is pinned, the timing is not.
- `stamp_check.json` — the task tree plus four runs: the text report (violation,
  suspect, permitted), the `--json` document, a missing directory, and an empty
  directory. Both error cases exit 2.
- `wake_misses.json` — the ledger tree, the fixed `--now` epoch, and the one run:
  `MISS`, `STALE`, and the `measured` / `unmeasured` counts.
- `undriven_plan.json` — one payload per branch (no change, open below cap, held at
  cap, talk-through, re-scope, dedup, card, card already open, one file per round,
  and malformed payloads). The `pending_never_approved`, `manager_ticks`,
  `closing_restatement*` and `manager_measurable_no_proof` cases were added after
  the Python was deleted, so no Python oracle exists for them: their expected
  output is written by hand from the `pkg/undrivenplan.go` rule, not captured.
- `closure_name_safe.json` — one `recordedRun` per name: `SAFE:` / `UNSAFE:` on
  stdout, the exit code (0 safe, 1 unsafe), and Python's `repr` of the name.
- `pane_less_report.json` — the round plan, each round's stdout and exit, and the
  final on-disk counter. Rounds 1–4 are pane-less (the line fires at round 3), round
  5 carries a pane (resets), round 6 counts again, round 7 is the empty-session usage
  error.
- `opened_recently.json` (`capture_batch3.py`) — the HTTP-backed read of the spawn
  ledger. Each case serves a fixed ledger body at a fixed status from a local server
  (or, for `unreadable_dead`, a port nothing listens on) and pins the tab-separated
  `<spawned_at>\t<session_id>\t<label>` row, the `--json` document, the exit codes
  (0 opened, 1 not opened, 2 unreadable), the `⚙` glyph / ` (2)` suffix fold, the
  resume row, and the newest-row rule. The read's elapsed milliseconds are normalised
  to `<MS>`; `--now` is pinned so the window never depends on the wall clock.
- `manager_coverage_gate.json` (`capture_batch4.py`) — the coverage gate's dispatch
  list. Each case materialises its own `--tracked` file (raw content recorded line by
  line) and pins the stdout owner lines, the exit code (0 no-change, 10 change, 2
  usage) and a stable stderr substring. Covered: the no-change token and the sweep
  reader's rendered line, the change token with names, the prose-change and
  `uncomputable` fail-open branches, a change whose prose mentions "no change", the
  long multi-word and comma-bearing names, the whitespace-separated refusal, the
  full-path match, the subject-page rule, the absent delta, and both usage errors.
- `parked_lever.json` (`capture_batch5.py`) — the lever row's CLI surface. Each case
  pins stdout, stderr and the exit code for one invocation: the headless and
  unresolved-tab pane states, the three owner kinds (including the case-normalising
  `machine: <watcher>` form), whitespace collapse, and every refusal — a rejected
  lever (`the fleet`, `CI`, `wait`), an empty waits/lever/owner, a `machine:` with no
  watcher, a `machine:` naming a non-watcher, an unknown owner, and an empty pane. The
  pane-id path is deliberately absent: it shells out to `jump-link.py`, so the Go specs
  cover it with a fake resolver.
- `check_spawn_ledger.json` (`capture_batch6.py`) — the spawn-ledger gate over HTTP.
  Each case serves a fixed ledger body at a fixed status and pins the whole report
  (stdout and stderr, timing normalised) plus the exit code: a decided new worker, a
  `config`-sourced one, a resume, an out-of-window row, a missing `mode_source`, an
  undated row, a non-object row, an unreadable store, both `role: agent` cases with
  their `role: human` / headless controls, an absent and a blank `role`, a resumed
  agent row, a row failing both classes, and two offenders in sorted order.
- `worker_sessions.json` (`capture_batch8.py`) — the live-worker count over HTTP, and
  the only fixture that serves **two** routes: `session-ledger` (identity) and
  `session-heartbeat` (liveness), each with its own status so a case failing one is
  distinguishable from a case failing the other. 15 cases pin `--count`, `--list` and
  `--populations`: a single worker, a ledger-only row, a ghost row (`live: true` with
  no `state`), an explicit `manager`, an absent `role`, a resumed worker, two workers,
  label sorting, an empty fleet, a `cluster` source, the four-mode split with its
  manager, an unknown mode reading as interactive, both unreadable endpoints, and the
  three accepted-and-ignored flags warning on stderr. Two capture settings are
  load-bearing: `XDG_STATE_HOME` is a **fresh directory per case** (the `--count`
  fallback to the last successful count would otherwise turn both `unreadable_*` cases
  into a stale success), and `SUPERVISOR_SESSIONS_DIR` is empty so the capturing host's
  own sessions never enter a fixture.

- `phase_precondition.json` (`capture_batch7.py`) — the phase precondition's verdict.
  Each case materialises its own page (raw content recorded line by line) and pins the
  one-line verdict, the exit code and stderr: `execution` arming (plain, quoted and with
  an inline comment), an operator-flagged `todo`/`planning` page running the gate, an
  agent-flagged and an unflagged page refusing, an absent `phase:`, a terminal phase, no
  frontmatter at all, the topic gate, and an unreadable page.

- `fleet_sessions.json` (`capture_fleet_sessions.py`) — the `fleet-sessions.py` parity
  fixture. One capture pins all five ambient inputs the helper reads: the transcript
  root and the vault root point at a tempdir, the spawn ledger is served from a local
  HTTP server, and `ps -axww -o args=` / `vault-cli config list` are shell shims on a
  prepended PATH. Three recorded runs: `bare` (the argv `agents/fleet-sweep-reader.md`
  uses — no arguments), `retired_flags` (`--all --minutes 5 --vault X`, which must be
  byte-identical to the legacy output), and `no_projects` (the `no ~/.claude/projects`
  early return). `time.time()` is frozen at 2026-12-11T13:00:00Z so every `LAST-ACTIVE`
  age is stable, the ledger's ephemeral port is normalised to `<STORE>` and the tempdir
  to `<DIR>`, and the payload carries the normalised tree snapshot alongside the runs.
  `SOURCE_REVISION` records the `scripts/fleet-sessions.py` the capture ran against.

- `open_items.json` (`capture_open_items.py`) — the open-items ledger CLI, 63 cases. Each
  case runs in a self-contained tree with `wezterm`, `vault-cli` and `python3` shims on
  PATH and a shell `attention-ask.py` fake driven by `FAKE_ATTENTION_CONFIG`; the fake
  also logs every argv it receives to `FAKE_ATTENTION_LOG`, pinning `--producer-kind
  manager`, the dedup key and the option/context order. Covered: add (all three kinds,
  task resolution/warnings, tick-summary refusals, card post success/failure), set,
  options, answer, note, withdraw, close, card-answer, card-sync (answered /
  not-answered / open / failed polls, post, reported), list (text and JSON, state
  filters, all three markers, forked-ledger warnings), classify (live/gone/unknown,
  readable and unreadable panes), migrate-on-read healing, find refusals, and the
  argparse usage exits. Timestamps, ages, the generated add id and the temp root are
  normalised on both sides; the fixture records input files, normalised `files_after`,
  stdout, stderr and exit.

- `propose_managers.json` (`capture_batch27.py`) — the manager-proposal helper. Every
  external instrument is a PATH shim (`vault-cli`, `node`, `python3` for
  `fleet-board.py` and `attention-ask.py`, and `CLAUDE_WRAPPER_BIN` for
  `manager-liveness`), and each case records the tree before and after. Covered: the
  qualifying threshold both ways, the slot gate at the cap and with the `hardLimit: null`
  off switch, the cap slice and live-manager count, `--json` (with the Python's
  `ensure_ascii` escaping), `--post` state writing and suppression, all four `--compare`
  arms plus the unrecorded-row suppression, corrupt-state and post-failure refusals,
  `--clear`, the `phase: todo` approve card, the abbreviated / tier-qualified / topic-hop
  / registration-liveness manager matches, shared dedup keys, unreadable cap and board,
  missing tasks dir, vault-cli failure shapes, `--tasks-dir` roots, priority ranking and
  the argparse usage errors.
- **`closer-gate-lint` (`capture_closer_gate_lint.py`, `closer_gate_lint.json`) — 120 fixture
  rows, 28 cases, 2 retry sequences, exits {0, 2}.** Every committed fixture under
  `scripts/tests/fixtures/closer-gate-lint/` runs under both the tab and the `sdk-cli`
  (`CLAUDE_CODE_ENTRYPOINT`) environments; the cases pin the allow-list, the manager-owned
  `pick` check, the unpollable-handle and absent-card probes (a deterministic injected
  probe), the ownerless `🔴 BLOCKED` check and the paneless pane-only ask; the sequences
  run through `Main` three times against one state dir to pin the bounded `blocked-retry`.
  Each row pins exit, stderr and the record fields (`decision`, `reason`, `verb`,
  `matched`, `closer`, `ends`, `class`, `phrase`); `ts` and `session_id` are excluded.

## Known, intentional deviations

- **`manager-predispatch`'s `live_digest` pins finished rows to 0.** The Python hashed the liveness-change term for every tracked row, so a `completed`/`aborted` task whose session reading flips between ABSENT and UNKNOWN moved the live digest and made `--predicate` read NOT-FROZEN although no actionable work changed. The Go `liveDigestOf` skips that term for finished rows only (`liveLivenessChangeTerm` in `pkg/managerpredispatch/digest.go`); `digestOf` and the actionable signature keep it. The `manager_predispatch_gate.json` expectations were re-baselined for that rule (three `live_digest` values: `fc9ca75d…` → `1042c17b…`, `ba81101c…` → `53531940…`, `41fbbd7c…` → `d734186a…`); the rest of every case is unchanged.
- **The usage line names the subcommand, not the script.** The Python printed
  `usage: closure-name-safe.py <name>` (its own `argv[0]` basename); the Go prints
  `usage: closure-name-safe <name>`. Only the exit code (2) is asserted for that case.
- **`opened-recently`'s unreachable-endpoint case pins the refusal line, not the
  cause.** The Python's reader prints `ECONNREFUSED ([Errno 61] Connection refused)`;
  the Go client prints its own `*url.Error: … connect: connection refused`. Both are
  exit 2 with the same final `the session ledger could not be read` line, and the Go
  test asserts that line plus the exit code, not the client's wording.
- **`opened-recently` emits non-ASCII as UTF-8, not `\uXXXX`.** As with
  `spawn-ledger`, the `--json` document writes a `⚙` label as the raw character where
  Python's `json.dump` escapes it. The text row is raw in both.
- **`manager-coverage-gate`'s absent-delta diagnostic names `''`, not `None`.** The
  Python printed `unrecognised delta None — …` because `argparse` leaves the default as
  `None`; the Go flag default is the empty string, so the line reads
  `unrecognised delta '' — …`. Both are exit 10 with every owner on stdout, and the
  fixture pins that exit code plus the `unrecognised delta` substring, not the
  diagnostic's rendering of the absent value.
- **`parked-lever`'s missing-flag case is a refusal, not an argparse usage line.** The
  Python required `--pane`/`--waits`/`--lever`/`--owner` at parse time, so a missing
  flag exited 2 with `usage: parked-lever.py …`; the Go flag default is the empty
  string and the same invocation exits 2 with the field's own `REFUSED: … is empty`
  line. Exit code and the refusal direction are identical; the fixtures pin empty
  values (which behave the same in both) rather than absent flags.
- **`session-ids`'s unreadable-file message keeps the Python's shape, not its text.** The
  Python wrote `UNREADABLE: cannot read <path>: [Errno 2] No such file or directory:
  '<path>'`; `[Errno N]` is the interpreter's own formatting and is not reproducible from
  Go, so the port emits `UNREADABLE: cannot read <path>: <os error>`. Exit code (2) and the
  message's prefix are pinned by the fixture; the OS text is not.
- **`open-items`'s retired-script hints name the subcommand.** The Python's refusal hints
  printed `python3 ${CLAUDE_PLUGIN_ROOT}/scripts/open-items <verb>`; the Go emits
  `claude-wrapper open-items <verb>` because the script is deleted. The parity test
  scrubs the retired path to the subcommand on both sides; every other stderr byte is
  compared verbatim, and the argparse usage line names `open-items` where the Python
  printed `open-items`.
- **`open-items`'s `-h/--help` prints the usage line, not argparse's wrapped help text.**
  The exit code (0) and the usage shape are preserved; the long option descriptions are
  not reproduced. The parity fixture covers the usage-error exits (2) and every
  subcommand's behaviour, not the help prose.

- **`propose-managers` normalises two runtime artifacts and ignores state-file modes.**
  The argparse usage block differs (program name and wrapping) and the unreadable-state
  refusal's decoder prose differs (`Expecting value: …` vs Go's JSON error), so both sides
  normalise those two spans; the exit codes, the refusal prefixes and the message tails
  are pinned. State files written by the Go use 0600/0700 (the Python's `open` left 0644
  and default dirs), so the fixture compares file contents and sets, not modes.
- **`takeover-leg` (`capture_batch35.py`, `takeover_leg.json`) — 17 cases, exits {0, 2},
  one held out (index 3, the `report` branch).** Each case pins the resolver answer
  (`outcome.tier` + `outcome.own`), argv, stdout, stderr and exit code. The Python's two
  interpreter-only fail-closed branches — `resolver unavailable` (owner.py fails to load)
  and `resolver error` (the resolver raises) — have no Go analogue because the resolver is
  compiled in (`pkg.KeeperDetail`), so they are a recorded deviation: the Go still fails
  closed on every reachable unresolved path (`cannot-tell`, missing `--vault`, nonexistent
  vault, missing subject, argparse errors).
- **`goal-finish-report` (`capture_batch36.py`, `goal_finish_report.json`) — 14 cases,
  exits {0, 1, 2}, one held out (index 8, the failing stand-down refusal).** Each case pins
  the resolver answer (`keeper` + `declaring`), the subprocess responses (`subs`), the argv
  the script ran (`commands`), stdout, stderr and exit code. The resolver and the two
  subprocess calls (`manager-liveness --stop`, `vault-cli`) are stubbed exactly as the
  Python suite does. Recorded deviation: the unreadable-page error's parenthetical is the
  interpreter's `[Errno N] …` text in Python and the Go `os` error in Go, so both sides
  normalise that parenthetical to `<ERR>`; the prefix, path and exit code are pinned.
- **`subject-reap` (`capture_batch38.py`, `subject_reap.json`) — 14 cases, exits {0, 2},
  one held out (index 7, the `--post-cards` ack post).** Each case pins the vault files,
  argv, the stubbed vault-cli config / liveness-oracle `--check` exit codes / roster /
  attention-ask post, stdout, stderr and exit code; `reap.stamp` is pinned to a fixed
  instant and the Go parity test normalises the home directory in the re-check path.
- **`orphan-candidates` (`capture_batch37.py`, `orphan_candidates.json`) — 14 cases, exits
  {0, 2}, one held out (index 7, the Hold-window pane exclusion).** Each case pins the task
  files (frontmatter + age), the fake `fleet-sessions` stdout (or failure), the hold store,
  role map, pane/registry read, argv, stdout, stderr and exit code. `leaf_port.as_now` is
  pinned to a fixed instant; the Go parity test sets each file's mtime to reproduce the
  recorded ages.
- **`deliver-message` (`capture_batch39.py`, `deliver_message.json`) — 26 cases, exits
  {0, 1, 2}, one held out (index 15, `--answer --behavior deny --message`).** Each case pins
  the stubbed liveness answer, roster row (or read failure), REST post result, ordered MCP
  responses, pane lookup/delivery result, argv, stdout, stderr and exit code. The Go parity
  test injects the same stubs; stdout is asserted byte-for-byte including Python's
  `json.dumps` spacing and key order.
- **`round-detectors` (`capture_batch40.py`, `round_detectors.json`) — 17 cases, exits
  {0, 2}, one held out (index 8, the `⏰ Ends:` owner).** Each case pins the transcript
  files, stdin session map, operator-ask-card stub answer, manager-chain result or error,
  argv, stdout, stderr and exit code. The Go parity test injects the same chain and runs
  the same ask-card stub binary.
- **`who-needs-me`'s unreachable-wrapper case pins the prefix, not the cause.** The
  Python prints `<urlopen error [Errno 61] Connection refused>`; the Go client prints its
  own transport error. Both are exit 1 with `❌ activate pane 5 failed: ` — the parity
  test normalises the cause on both sides to `<ERR>`.
- **`who-needs-me`'s argparse cases pin the error line, not the usage block.** The Python
  usage block lists all seven flags; the Go port kept only `--jump`, so its usage line
  lists that one. Both exit 2 with the same `who-needs-me: error: …` last line, which is
  what the parity test compares; stdout is empty in both.
- **`goal-condition` (`capture_goal_condition.py`, `goal_condition.json`) — 14 cases, exits
  {0, 1, 3, 4}.** Captured from `scripts/goal-condition.py` before its deletion with the
  clock pinned to `2026-12-19T12:00:00+00:00` and `TZ=UTC`, the task written as `Task.md`
  in the working directory, so the emitted stamp and the disk-probe path are constants.
  Pins the `goal_loop: true` fixture in `full` / `compact` / `probe`, the `/goal ` prefix,
  unnumbered criterion ids, the abbreviation and `?` sentence cuts, the shell-hostile
  name/vault quoting, and the exit-1 / exit-3 / exit-4 refusals. The Go parity test sets
  `Emitter.Now` to the same instant and compares stdout, stderr and exit byte for byte.
  Re-baselined 2026-12-20: the disk-probe clause is now the gating-section `jq` probe
  (`# Success Criteria`, `# Definition of Done`, `# Completion Gate`) instead of the
  whole-file `grep -cE`, so the expected stdout and char counts reflect that change
  (`jq` is allowlisted by the shipped approval policy; `awk` is refused).
- **`who-needs-me` (`capture_who_needs_me.py`, `who_needs_me.json`) — 8 cases, exits
  {0, 1, 2}, one held out (index 3, `jump-server-error`).** Captured from
  `scripts/who-needs-me.py` at the reference blob `2fe50491…` (identical at `bda4163ae`,
  `694d790d1`, `d4a236884`). The only live-caller argument form is `--jump <PANE>`; each
  case serves the wrapper's `POST /api/1.0/panes/<pane>/activate` response and pins the
  recorded request path, stdout, stderr and exit code. Covered: 200 with and without a
  body, 404, 500 (body trimmed), a non-numeric pane id (`--jump abc`), an unreachable
  wrapper, and the argparse errors `--jump` missing a value and an unknown flag.
