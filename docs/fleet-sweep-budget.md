# The fleet sweep budget

The single home for the fleet sweep leg's share of the round's time bound: why it exists,
why it is a share rather than an absolute, and what its three branches mean.
`agents/fleet-sweep-reader.md` step 0 states the rule and points here; the helper is
`claude-wrapper fleet-sweep-budget` (`pkg/fleetsweepbudget`).

## The defect

The fleet round delegates its machine half to `supervisor:fleet-round`, which dispatches
`supervisor:fleet-sweep-reader` and then runs the drive leg (row 5) and own-parks (row 5d).
The round has a bound — `period + SLACK`, from `manager-receipt`'s `window()` — but the
delegate consults it only **between legs** (`agents/fleet-round.md`), so a sweep that runs
long spends the whole round and the drive leg never starts.

Measured 2026-12-13 on the fleet manager session `f36feabd`:

| Round | Sweep | Hand-back |
|---|---|---|
| `1797195026.149572` | — | `revived/blocked/reaped = not-run` |
| `1797195967.837298` | — | `not-run` |
| `1797196949.659549` | **784 s** | `not-run` — its render: *"the sweep took 784s and the round's bound was spent before it could run"* |
| `1797199848.290610` | ~11 min | drive leg ran, but rows 15/16/16b ran reduced and **no UNVERIFIABLE escalation cards were posted** |

The shape is intermittent — round `1797198854.222754` ran both legs fully at lower fleet
load — so load is a contributing variable, not a fix. The bound is the fix.

## Why a share, and not an absolute

The round's limit is `period + SLACK`, which follows the manager's **observed** cadence: it
is 1080 s at the default 15-minute tick and grows when the cadence is clamped up. An
absolute cap tuned at one cadence starves the sweep on a longer tick and starves the drive
leg on a shorter one. A share of the round's own limit tracks it.

This is the one place the fleet tier deliberately diverges from the topic tier.
`claude-wrapper check topic-sweep-budget --value` uses an absolute
(`topicSweepBudgetDefaultSeconds`) because its act leg loops over goals with **no round
limit to take a share of**. The fleet sweep has one, so
it takes a share. The divergence is a fit decision, not an inconsistency.

**The bound can only ever shorten a sweep.** It admits no pass the reader would have
skipped, and it licenses no act on a section it did not read — a section the share left is
reported `UNKNOWN (pass not run)`, never rendered as a count.

## The contract

Read the sweep leg's own start **once** (`date -u +%Y-%m-%dT%H:%M:%SZ`) and, **before every
pass**, run:

```bash
claude-wrapper fleet-sweep-budget \
  --subject "Fleet Manager" --branch fleet \
  --started-at "<that stamp>" --completed <n> --total <m> --remaining "<section>"
```

The verdict is the leading token:

| token | exit | act |
|---|---|---|
| `CONTINUE` | 0 | run the next pass |
| `TERMINAL:` | 3 | **stop** — print the line verbatim, mark every section it names `UNKNOWN (pass not run)` |
| `REFUSED` | 2 | the read failed, so there is **no** bound — say so, and take **neither** branch |

⚠️ **`REFUSED` is a third state, not a flavour of the other two.** A caller that reads a
refused clock as `CONTINUE` has no bound at all while every check reads green — the exact
unbounded state the fix exists to end. A caller that reads it as `TERMINAL` stops a sweep
on a typo.

⚠️ **One clock for the whole sweep, never one per pass.** A clock restarted per pass would
bound the sweep at `passes x the constant`, which is no bound at all.

⚠️ **One `--remaining` per unread section, always.** The count (`total − completed`) and the
names are two halves of one report, and a single name for a larger remainder reads as
complete while hiding the rest. When `--total` is given and the names do not match the
remainder, the helper answers `REFUSED` rather than print a half-named line.

⚠️ **An unread section is reported, never acted on.** A section the bound left gets no
verdict and no row — it is named on the `TERMINAL:` line so the next round picks it up.

## The measurement

`sweep_seconds` is the sweep leg's **dispatch-to-return** wall clock, never a single pass's
duration. `agents/fleet-round.md` measures it around the dispatch, persists it with
`manager-receipt --sweep-seconds <n>`, and carries it on the round's hand-back. A reading
composed from the last pass rather than the dispatch would satisfy the cap on a sweep that
still overran.

## Single homes

- **The share's value** is the `DefaultSweepSharePercent` constant in
  `pkg/fleetsweepbudget/fleetsweepbudget.go`, and nowhere else. A second copy in prose is
  one a `grep` cannot tell from a real one.
- **The round's limit** is `manager-receipt`'s `window()`, mirrored by the helper with the
  same receipt, liveness and cadence fallback — never a different arithmetic, so the brake
  and the share cannot disagree about how long a round may run.
- **The rule** is `agents/fleet-sweep-reader.md` step 0.
- **This page** is the rationale. `claude-wrapper check fleet-sweep-budget` keeps the clause
  wired to the helper — the callee exists, the helper is named at least twice, the verdict
  read precedes the classification pass, all three branch tokens survive, and the value is
  stated nowhere in the prose.
- **The tests** are `pkg/fleetsweepbudget/fleetsweepbudget_test.go`, which replays the
  Python-captured parity fixture (`testdata/fleetsweepbudget/fixtures.json`) — all three
  verdicts, the at-the-bound case, and the relative cap (a clamped-up cadence moves it).
