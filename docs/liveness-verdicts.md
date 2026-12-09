# Liveness verdicts

The contract for the three liveness verdicts the daemon decides in-process. This
page exists so the contract survives independently of the Python scripts that
still implement their model-facing verbs, and of the frozen reference copy under
`testdata/liveness/reference/`.

The port is spec 008 (`specs/in-progress/008-liveness-verdicts-in-go.md`). Its
scope is deliberately only the verbs the daemon itself invoked; the scripts stay
in `scripts/` for `--arm`, `--sleep`, `--clear-standdown` and `--state`, which 54
command and agent steps call.

## `manager-liveness.py --check`

Prints one line per owed lapse:

```
{STATE} {subject} {detail} crossing={ISO8601}[ retry=1]
```

**`retry=1` is a trailing token, never a prefix.** The daemon matches the state in
field 1 and the subject in field 2. A `RETRY STALE …` spelling satisfies every
Python test and silently drops every retry from delivery.

The state words a lapse is reported under are `STALE`, `INVALID`,
`RECOVERED-PENDING` and `STOPPED`. The full classifier vocabulary — `OK`,
`WORKING`, `IDLE`, `STALE`, `STOPPED`, `SLEEPING`, `UNARMED`, `INVALID`, `EXITED`,
`WRONG-BRANCH` — is what `--state` answers; only the four above are emitted here.

Exit `10` when at least one lapse is owed, `0` otherwise.

Two ledger files, not one field: `liveness-notified.json` answers "which lapses has
the operator been told about" and `liveness-pending.json` answers "which are still
owed a report". Collapsing them is the defect the retry exists to fix.

## `--delivered <slug>`

The only thing that stops a re-emit, and it acks one slug without touching any
other. **A failed send is never consumed**: the lapse is re-emitted on every poll
until this acks it. Measured 2026-11-07 — 43 failed sends sat in the ledger, none
retried, because the old tick marked the lapse reported at *detection* time and
every later poll was silent.

A pending entry older than the subject's last re-arm is superseded and dropped: a
lapse the manager has already come back from must not keep re-announcing the old
crossing.

## `--stood-down-past <minutes>`

Prints `{age-seconds}\t{slug}` for every `.stopped` marker older than the bound,
oldest first. Exit `0` whenever the scan completed — an empty list is a real
answer — and `2` when the state directory cannot be read.

A `.sleeping` marker is **never** a candidate: a sleep writes `.sleeping`, not
`.stopped`, so a date-gated subject is excluded structurally rather than by a
filter a caller must remember to apply.

An unreadable marker is reported on stderr and skipped. The marker's *existence*
is not the population — measured 2026-11-09, of 83 `.stopped` markers 41 sat on
pages still holding a `claude_session_id` and only 2 had a session that read LIVE.
The caller must still join to session liveness and to the page.

## `--stop`

Writes the stand-down for one subject, in three writes the reference performs as
one function:

1. `<branch>--<base>.stopped` holding `%Y-%m-%dT%H:%M:%S%z` — the format
   `--stood-down-past` parses.
2. `<branch>--<base>.reset` holding the epoch, which an arm consumes to start a
   fresh cadence sample. It is written here rather than derived from the marker's
   mtime because the marker now outlives the arm: "when did this subject stop" and
   "has the history been reset" are two questions.
3. The legacy-record migration.

Exit table:

| Outcome | stdout | stderr | exit |
|---|---|---|---|
| Stand-down written | — | — | 0 |
| Caller still has live spawned workers | — | `refused: live-workers …` | 1 |
| Liveness join unreadable — marker still written | — | `warning: liveness-unknown …` | 0 |

## `fleet-keeper.py`

Prints a two-line verdict pair: the verdict word, then the sentence. **The exit
code is not the contract** — exit `1` covers `reported`, `cannot-tell` and `dead`,
so a handler mapping "exit 1" to "card raised" logs two failures as successes.

It takes no action on its own judgement: no kill, no re-arm, no spawn until the
operator answers that condition's card. It holds exactly two card-gated spawn
routes:

- `claude-wrapper --restart-session <sid> --restart-absent --restart-prompt <prompt>`
  — resumes a dead session, kills nothing.
- `claude-wrapper --restart-session <sid> --restart-prompt <prompt> --restart-reason lapse --restart-allow-busy`
  — **the only kill path the keeper holds**, behind the operator's `restart fresh`
  answer, and the only place `--restart-allow-busy` is legal.

The lapse threshold is `REPORT_AFTER` = 40 minutes of continuous `stale`, about 58
minutes of digest age (the keepalive turns `stale` at 18 min). The 18/38/51-minute
figures are the arm→digest measurement the report-only ruling was made against —
never the threshold.

## The manager wake

Types nothing on an unchanged verdict. Resolves the manager from the union of
`~/.claude/state/worker-manager/<sid>.json` and the sweep-gate
`<branch>--<slug>.session` marker, and treats a candidate as live only when its pid
is running. The hold check runs first.

Resolution words: `session=<sid8> live=…` (including `live=unknown`),
`NO-MANAGER subject=… session=- live=no`, `NO-PANE reason=…`, and `HEADLESS`.

## Parity

`testdata/liveness/` holds the frozen reference closure, the recipe materialiser
and the goldens. Every golden's **stdout** carries `# generated by <script>@<sha8>`
on its first line and that line is excluded from comparison; the stderr and exit
goldens carry no provenance line and are compared in full — stripping their first
line would delete the `refused: live-workers …` assertion.

Cases are compared byte for byte with **no clock normalisation**, because each
recipe's files are materialised at an age relative to the run's own clock, so a
verdict computed from an age is identical on every host.

Two divergences from the reference are deliberate and named where they occur:

- `--stood-down-past` with an unreadable state directory: the exit code matches
  (`2`), the stderr wording is Go's rather than Python's `OSError` text.
- Warnings are sorted for reproducibility; the reference emits them in
  `os.listdir` order, which is not reproducible anyway.
